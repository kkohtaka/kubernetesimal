/*
MIT License

Copyright (c) 2022 Kazumasa Kohtaka

Permission is hereby granted, free of charge, to any person obtaining a copy
of this software and associated documentation files (the "Software"), to deal
in the Software without restriction, including without limitation the rights
to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
copies of the Software, and to permit persons to whom the Software is
furnished to do so, subject to the following conditions:

The above copyright notice and this permission notice shall be included in all
copies or substantial portions of the Software.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
SOFTWARE.
*/

package controlplane

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"time"

	"go.opentelemetry.io/otel/trace"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/clientcmd"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	k8s_object "github.com/kkohtaka/kubernetesimal/k8s/object"
	"github.com/kkohtaka/kubernetesimal/observability/tracing"
	"github.com/kkohtaka/kubernetesimal/pki"
)

const (
	// adminKubeconfigSuffix is the suffix of the name of the Secret with the administrator's kubeconfig.
	adminKubeconfigSuffix = "-kubeconfig"
	// adminName is the common name of the administrator's client certificate.
	adminName = "kubernetes-admin"
	// adminGroup is the organization of the administrator's client certificate, which the API server lets do
	// everything.
	adminGroup = "system:masters"
	// adminValidity is how long the administrator's client certificate is valid.
	adminValidity = 365 * 24 * time.Hour
	// adminRenewBefore is how much of the validity of the administrator's client certificate is left when the
	// operator replaces it (CP-054).
	adminRenewBefore = 180 * 24 * time.Hour
)

// endpointURL returns the URL of an endpoint.
func endpointURL(endpoint *kubernetesimalv1alpha1.APIEndpoint) string {
	return fmt.Sprintf("https://%s:%d", endpoint.Host, endpoint.Port)
}

// reconcileAdminKubeconfig creates the Secret with the administrator's kubeconfig of a control plane once its endpoint
// is written (CP-052). When the client certificate of a Secret that exists has fewer than 180 days left on the clock of
// the reconciler, it replaces the kubeconfig with one with a new certificate and key (CP-054). Nothing else of the
// control plane changes for it. A kubeconfig whose client certificate cannot be read is left as it is, as it was
// before the operator renewed certificates.
func (r *Reconciler) reconcileAdminKubeconfig(
	ctx context.Context,
	obj client.Object,
	spec *kubernetesimalv1alpha1.ControlPlaneSpec,
) error {
	var span trace.Span
	ctx, span = tracing.FromContext(ctx).Start(ctx, "reconcileAdminKubeconfig")
	defer span.End()

	if spec.ControlPlaneEndpoint == nil {
		return errors.New("spec.controlPlaneEndpoint has not been written")
	}
	name := obj.GetName()
	clusterAuthority, caCert, caKey, err := r.ensureAuthority(
		ctx, obj, name+clusterAuthoritySuffix, clusterAuthorityName)
	if err != nil {
		return err
	}
	newKubeconfig := func() ([]byte, error) {
		opts := append(r.keyOptions(), pki.WithValidity(adminValidity), pki.WithClock(r.now))
		certificate, key, err := pki.IssueClientCertificate(adminName, []string{adminGroup}, caCert, caKey, opts...)
		if err != nil {
			return nil, err
		}
		return pki.CreateKubeconfig(name, adminName, endpointURL(spec.ControlPlaneEndpoint),
			clusterAuthority.Data[corev1.TLSCertKey], certificate, key)
	}
	secret, err := r.ensureSecret(ctx, obj, name+adminKubeconfigSuffix, corev1.SecretTypeOpaque,
		func() (map[string][]byte, error) {
			kubeconfig, err := newKubeconfig()
			if err != nil {
				return nil, err
			}
			return map[string][]byte{kubeconfigKey: kubeconfig}, nil
		})
	if err != nil {
		return err
	}

	certificate, err := clientCertificateOfKubeconfig(secret.Data[kubeconfigKey])
	if err != nil {
		log.FromContext(ctx).Info("The client certificate of the administrator's kubeconfig is not renewed.",
			"secret", secret.Name, "reason", err.Error())
		return nil
	}
	if certificate.NotAfter.Sub(r.now()) >= adminRenewBefore {
		return nil
	}
	kubeconfig, err := newKubeconfig()
	if err != nil {
		return fmt.Errorf("unable to create the contents of the Secret %s: %w", secret.Name, err)
	}
	renewed := secret.DeepCopy()
	renewed.Data[kubeconfigKey] = kubeconfig
	if err := r.Update(ctx, renewed); err != nil {
		return fmt.Errorf("unable to update the Secret %s: %w", secret.Name, err)
	}
	log.FromContext(ctx).Info("The client certificate of the administrator's kubeconfig was replaced.",
		"secret", secret.Name, "notAfter", certificate.NotAfter)
	return nil
}

// now returns the current time on the clock of the reconciler.
func (r *Reconciler) now() time.Time {
	if r.Clock == nil {
		return time.Now()
	}
	return r.Clock.Now()
}

// clientCertificateOfKubeconfig parses the client certificate of the current context of a kubeconfig.
func clientCertificateOfKubeconfig(kubeconfig []byte) (*x509.Certificate, error) {
	config, err := clientcmd.Load(kubeconfig)
	if err != nil {
		return nil, fmt.Errorf("unable to read the administrator's kubeconfig: %w", err)
	}
	current, ok := config.Contexts[config.CurrentContext]
	if !ok {
		return nil, errors.New("the administrator's kubeconfig has no current context")
	}
	user, ok := config.AuthInfos[current.AuthInfo]
	if !ok {
		return nil, errors.New("the administrator's kubeconfig has no user for its current context")
	}
	block, _ := pem.Decode(user.ClientCertificateData)
	if block == nil {
		return nil, errors.New("the administrator's kubeconfig has no client certificate")
	}
	certificate, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("unable to read the client certificate of the administrator's kubeconfig: %w", err)
	}
	return certificate, nil
}

// adminTLSConfig returns the TLS configuration of a request to the endpoint of a control plane with the credentials of
// the administrator's kubeconfig: the client certificate of the kubeconfig, and a server that only the authority of
// the kubeconfig, the cluster authority, may have signed, for the name of the endpoint (CP-031, CP-062).
func (r *Reconciler) adminTLSConfig(
	ctx context.Context,
	obj client.Object,
	endpoint *kubernetesimalv1alpha1.APIEndpoint,
) (*tls.Config, error) {
	name := obj.GetName() + adminKubeconfigSuffix
	var secret corev1.Secret
	if err := r.Get(ctx, types.NamespacedName{Namespace: obj.GetNamespace(), Name: name}, &secret); err != nil {
		if apierrors.IsNotFound(err) {
			return nil, fmt.Errorf("the Secret %s does not exist", name)
		}
		return nil, fmt.Errorf("unable to get the Secret %s: %w", name, err)
	}
	if err := k8s_object.CheckOwned("Secret", &secret, obj); err != nil {
		return nil, err
	}
	return tlsConfigOfKubeconfig(secret.Data[kubeconfigKey], endpoint.Host)
}

// tlsConfigOfKubeconfig returns a TLS configuration with the client certificate and the authority of the current
// context of a kubeconfig, which accepts a server only under a name.
func tlsConfigOfKubeconfig(kubeconfig []byte, serverName string) (*tls.Config, error) {
	config, err := clientcmd.Load(kubeconfig)
	if err != nil {
		return nil, fmt.Errorf("unable to read the administrator's kubeconfig: %w", err)
	}
	current, ok := config.Contexts[config.CurrentContext]
	if !ok {
		return nil, errors.New("the administrator's kubeconfig has no current context")
	}
	cluster, ok := config.Clusters[current.Cluster]
	if !ok {
		return nil, errors.New("the administrator's kubeconfig has no cluster for its current context")
	}
	user, ok := config.AuthInfos[current.AuthInfo]
	if !ok {
		return nil, errors.New("the administrator's kubeconfig has no user for its current context")
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(cluster.CertificateAuthorityData) {
		return nil, errors.New("the administrator's kubeconfig has no certificate of an authority")
	}
	certificate, err := tls.X509KeyPair(user.ClientCertificateData, user.ClientKeyData)
	if err != nil {
		return nil, fmt.Errorf("unable to read the client certificate of the administrator's kubeconfig: %w", err)
	}
	return &tls.Config{
		RootCAs:      roots,
		ServerName:   serverName,
		Certificates: []tls.Certificate{certificate},
		MinVersion:   tls.VersionTLS12,
	}, nil
}
