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
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/netip"

	"go.opentelemetry.io/otel/trace"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	k8s_object "github.com/kkohtaka/kubernetesimal/k8s/object"
	k8s_secret "github.com/kkohtaka/kubernetesimal/k8s/secret"
	"github.com/kkohtaka/kubernetesimal/observability/tracing"
	"github.com/kkohtaka/kubernetesimal/pki"
)

// The suffixes of the names of the objects of a control plane, after the name of the ControlPlane object.
const (
	clusterAuthoritySuffix            = "-ca"
	frontProxyAuthoritySuffix         = "-proxy"
	serviceAccountKeySuffix           = "-sa"
	apiServerCertificateSuffix        = "-apiserver-tls"
	frontProxyClientSuffix            = "-front-proxy-client"
	kubeletClientSuffix               = "-apiserver-kubelet-client"
	controllerManagerKubeconfigSuffix = "-controller-manager"
	schedulerKubeconfigSuffix         = "-scheduler"
	konnectivityServerSuffix          = "-konnectivity-server"
	egressSelectorSuffix              = "-egress-selector"
	apiServerServiceSuffix            = "-apiserver"
)

const (
	// apiServerPort is the port at which the API server of a control plane is reached.
	apiServerPort = 6443
	// kubeconfigKey is the key of the kubeconfig in the data of a Secret.
	kubeconfigKey = "value"
)

// The common names of the certificates of a control plane.
const (
	clusterAuthorityName    = "kubernetes"
	frontProxyAuthorityName = "front-proxy-ca"
	apiServerName           = "kube-apiserver"
	frontProxyClientName    = "front-proxy-client"
	kubeletClientName       = "kube-apiserver-kubelet-client"
	controllerManagerName   = "system:kube-controller-manager"
	schedulerName           = "system:kube-scheduler"
	konnectivityServerName  = "system:konnectivity-server"
)

// endpointHost returns the name of the Service of the API server of a control plane in the management cluster.
func endpointHost(obj client.Object) string {
	return obj.GetName() + apiServerServiceSuffix + "." + obj.GetNamespace() + ".svc"
}

// serverURL returns the URL at which the components of a control plane reach its API server.
func serverURL(obj client.Object) string {
	return fmt.Sprintf("https://%s:%d", endpointHost(obj), apiServerPort)
}

// apiServerDNSNames returns the names under which the API server of a control plane is reached, in the management
// cluster and in the workload cluster.
func apiServerDNSNames(obj client.Object) []string {
	service := obj.GetName() + apiServerServiceSuffix
	return []string{
		service,
		service + "." + obj.GetNamespace(),
		service + "." + obj.GetNamespace() + ".svc",
		"kubernetes",
		"kubernetes.default",
		"kubernetes.default.svc",
		"kubernetes.default.svc.cluster.local",
	}
}

// firstServiceAddress returns the first address of a network after the network address, which the Service
// kubernetes of the workload cluster gets.
func firstServiceAddress(serviceCIDR string) (net.IP, error) {
	prefix, err := netip.ParsePrefix(serviceCIDR)
	if err != nil {
		return nil, fmt.Errorf("unable to parse spec.network.serviceCIDR: %w", err)
	}
	return net.IP(prefix.Masked().Addr().Next().AsSlice()), nil
}

// keyOptions returns the options of the keys that the reconciler creates.
func (r *Reconciler) keyOptions() []pki.Option {
	return []pki.Option{pki.WithKeySize(r.KeySize)}
}

// reconcileSecrets creates the Secrets of a control plane that need nothing but the ControlPlane object: the two
// authorities, the key pair of the service accounts, the certificates of the API server and of the front proxy, the
// kubeconfigs of the controller manager, of the scheduler, and of the konnectivity servers, and the API server's
// client certificate for kubelets (CP-010 to CP-014, CP-016, CP-017, CP-140, CP-170). A Secret that exists is left as
// it is (CP-019, CP-141, CP-170).
func (r *Reconciler) reconcileSecrets(
	ctx context.Context,
	obj client.Object,
	spec *kubernetesimalv1alpha1.ControlPlaneSpec,
) error {
	var span trace.Span
	ctx, span = tracing.FromContext(ctx).Start(ctx, "reconcileSecrets")
	defer span.End()

	name := obj.GetName()

	clusterAuthority, caCert, caKey, err := r.ensureAuthority(ctx, obj, name+clusterAuthoritySuffix, clusterAuthorityName)
	if err != nil {
		return err
	}
	_, proxyCert, proxyKey, err := r.ensureAuthority(ctx, obj, name+frontProxyAuthoritySuffix, frontProxyAuthorityName)
	if err != nil {
		return err
	}

	// The public key is kept under tls.crt and the private key under tls.key, although the Secret holds no
	// certificate, as Cluster API keeps them.
	if _, err := r.ensureSecret(ctx, obj, name+serviceAccountKeySuffix, corev1.SecretTypeOpaque,
		func() (map[string][]byte, error) {
			privateKey, publicKey, err := pki.CreateKeyPair(r.keyOptions()...)
			if err != nil {
				return nil, err
			}
			return map[string][]byte{corev1.TLSCertKey: publicKey, corev1.TLSPrivateKeyKey: privateKey}, nil
		}); err != nil {
		return err
	}

	address, err := firstServiceAddress(spec.Network.ServiceCIDR)
	if err != nil {
		return err
	}
	if _, err := r.ensureSecret(ctx, obj, name+apiServerCertificateSuffix, corev1.SecretTypeTLS,
		func() (map[string][]byte, error) {
			return tlsData(pki.IssueServerCertificate(
				apiServerName, apiServerDNSNames(obj), []net.IP{address}, caCert, caKey, r.keyOptions()...))
		}); err != nil {
		return err
	}

	if _, err := r.ensureSecret(ctx, obj, name+frontProxyClientSuffix, corev1.SecretTypeTLS,
		func() (map[string][]byte, error) {
			return tlsData(pki.IssueClientCertificate(frontProxyClientName, nil, proxyCert, proxyKey,
				r.keyOptions()...))
		}); err != nil {
		return err
	}

	// The certificate has no organization, so that it gets no permission from a group: a ClusterRoleBinding of the
	// workload cluster gives its user the API of kubelets (CP-153).
	if _, err := r.ensureSecret(ctx, obj, name+kubeletClientSuffix, corev1.SecretTypeTLS,
		func() (map[string][]byte, error) {
			return tlsData(pki.IssueClientCertificate(kubeletClientName, nil, caCert, caKey, r.keyOptions()...))
		}); err != nil {
		return err
	}

	caPEM := clusterAuthority.Data[corev1.TLSCertKey]
	// The certificate of the konnectivity servers has no organization either: a ClusterRoleBinding and a RoleBinding
	// of the workload cluster give its user what the servers need (CP-172).
	for suffix, user := range map[string]string{
		controllerManagerKubeconfigSuffix: controllerManagerName,
		schedulerKubeconfigSuffix:         schedulerName,
		konnectivityServerSuffix:          konnectivityServerName,
	} {
		if _, err := r.ensureSecret(ctx, obj, name+suffix, corev1.SecretTypeOpaque,
			func() (map[string][]byte, error) {
				certificate, key, err := pki.IssueClientCertificate(user, nil, caCert, caKey, r.keyOptions()...)
				if err != nil {
					return nil, err
				}
				kubeconfig, err := pki.CreateKubeconfig(name, user, serverURL(obj), caPEM, certificate, key)
				if err != nil {
					return nil, err
				}
				return map[string][]byte{kubeconfigKey: kubeconfig}, nil
			}); err != nil {
			return err
		}
	}
	return nil
}

// ensureAuthority returns the Secret of an authority of a control plane, which it creates as ensureSecret does, with
// the certificate and the private key of the authority.
func (r *Reconciler) ensureAuthority(
	ctx context.Context,
	obj client.Object,
	name, commonName string,
) (*corev1.Secret, *x509.Certificate, *rsa.PrivateKey, error) {
	secret, err := r.ensureSecret(ctx, obj, name, corev1.SecretTypeTLS, func() (map[string][]byte, error) {
		return tlsData(pki.CreateCertificateAuthority(commonName, r.keyOptions()...))
	})
	if err != nil {
		return nil, nil, nil, err
	}
	certificate, key, err := authorityOf(secret)
	if err != nil {
		return nil, nil, nil, err
	}
	return secret, certificate, key, nil
}

// ensureSecret returns the Secret of a control plane with a name. When there is none, it creates one with the type and
// the data that newData returns, which is called only then, because a new key takes time to create. A Secret that
// exists is returned as it is, and a k8s_object.NotOwnedError when the ControlPlane object does not own it.
func (r *Reconciler) ensureSecret(
	ctx context.Context,
	obj client.Object,
	name string,
	typ corev1.SecretType,
	newData func() (map[string][]byte, error),
) (*corev1.Secret, error) {
	var secret corev1.Secret
	err := r.Get(ctx, types.NamespacedName{Namespace: obj.GetNamespace(), Name: name}, &secret)
	if err == nil {
		if err := k8s_object.CheckOwned("Secret", &secret, obj); err != nil {
			return nil, err
		}
		return &secret, nil
	}
	if !apierrors.IsNotFound(err) {
		return nil, fmt.Errorf("unable to get the Secret %s: %w", name, err)
	}

	data, err := newData()
	if err != nil {
		return nil, fmt.Errorf("unable to create the contents of the Secret %s: %w", name, err)
	}
	opts := []k8s_object.ObjectOption{k8s_object.WithOwner(obj, r.Scheme), k8s_secret.WithType(typ)}
	for key, value := range data {
		opts = append(opts, k8s_secret.WithDataWithKey(key, value))
	}
	// The Secret may have been created since it was read from the cache. Then the one that exists is returned.
	return k8s_secret.CreateOnlyIfNotExist(ctx, obj, r.Client, name, obj.GetNamespace(), opts...)
}

// tlsData returns the data of a Secret of the type kubernetes.io/tls from what creates a certificate and its key.
func tlsData(certificate, key []byte, err error) (map[string][]byte, error) {
	if err != nil {
		return nil, err
	}
	return map[string][]byte{corev1.TLSCertKey: certificate, corev1.TLSPrivateKeyKey: key}, nil
}

// authorityOf parses the certificate and the private key of the Secret of an authority.
func authorityOf(secret *corev1.Secret) (*x509.Certificate, *rsa.PrivateKey, error) {
	return parseAuthority(secret.Data[corev1.TLSCertKey], secret.Data[corev1.TLSPrivateKeyKey],
		"the authority in the Secret "+secret.Name)
}

// parseAuthority parses the certificate and the private key of an authority in PEM. what names the authority in an
// error.
func parseAuthority(certificatePEM, keyPEM []byte, what string) (*x509.Certificate, *rsa.PrivateKey, error) {
	keyPair, err := tls.X509KeyPair(certificatePEM, keyPEM)
	if err != nil {
		return nil, nil, fmt.Errorf("unable to read %s: %w", what, err)
	}
	certificate, err := x509.ParseCertificate(keyPair.Certificate[0])
	if err != nil {
		return nil, nil, fmt.Errorf("unable to read %s: %w", what, err)
	}
	key, ok := keyPair.PrivateKey.(*rsa.PrivateKey)
	if !ok {
		return nil, nil, errors.New("the key of " + what + " is not an RSA key")
	}
	return certificate, key, nil
}
