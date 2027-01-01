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
	"errors"
	"fmt"
	"net"
	"strconv"

	"go.opentelemetry.io/otel/trace"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/encryptionconfig"
	"github.com/kkohtaka/kubernetesimal/etcdclient"
	k8s_endpointslice "github.com/kkohtaka/kubernetesimal/k8s/endpointslice"
	k8s_secret "github.com/kkohtaka/kubernetesimal/k8s/secret"
	"github.com/kkohtaka/kubernetesimal/observability/tracing"
)

// checks returns what the reconciler remembers of the checks of the control planes.
func (r *Reconciler) checks() *encryptionChecks {
	r.checksOnce.Do(func() {
		if r.encryptionChecks == nil {
			r.encryptionChecks = &encryptionChecks{}
		}
	})
	return r.encryptionChecks
}

// reconcileEncryptionStep takes the next step of the encryption configuration of a control plane whose API server
// reads the Secret of CP-210, when there is one to take: from the form WriteKey to the form Encrypted, once every
// replica has loaded WriteKey (CP-214) and a check of the etcd cluster that began after that found every value
// written with the write key (CP-220, CP-224). The step is decided by the form that the Secret holds, so that a
// restart goes on from it (CP-217). Waiting is no error: the reconciler comes back every observeInterval.
func (r *Reconciler) reconcileEncryptionStep(
	ctx context.Context,
	obj client.Object,
	spec *kubernetesimalv1alpha1.ControlPlaneSpec,
	etcdAuthority *corev1.SecretKeySelector,
	secretName string,
) error {
	if r.EtcdClient == nil {
		return nil
	}
	var span trace.Span
	ctx, span = tracing.FromContext(ctx).Start(ctx, "reconcileEncryptionStep")
	defer span.End()

	key := client.ObjectKeyFromObject(obj)
	var secret corev1.Secret
	if err := r.Get(ctx, types.NamespacedName{Namespace: obj.GetNamespace(), Name: secretName}, &secret); err != nil {
		return fmt.Errorf("unable to get the Secret %s: %w", secretName, err)
	}
	data := secret.Data[encryptionconfig.ConfigKey]
	config, err := encryptionconfig.Parse(data)
	if err != nil {
		// reconcileEncryptionConfig holds a configuration that cannot be parsed back, and the next pass sees it.
		return nil
	}
	if config.Form() != encryptionconfig.FormWriteKey {
		r.checks().forget(key)
		return nil
	}

	hash := encryptionconfig.Hash(data)
	loaded, why, err := r.everyReplicaLoaded(ctx, obj, spec, hash)
	if err != nil {
		return err
	}
	logger := log.FromContext(ctx).WithValues("secret", secretName)
	since := r.checks().observeLoaded(key, hash, loaded, r.now())
	if !loaded {
		logger.V(1).Info("The encryption configuration waits for the replicas.", "reason", why)
		return nil
	}

	of := checkOf{uid: obj.GetUID(), etcd: spec.EtcdRef.Name, hash: hash}
	check := r.checks().get(key)
	switch {
	case check == nil || check.checkOf != of || (check.done && check.began.Before(since)):
		// A check counts only when it began after every replica had loaded the configuration (CP-224).
		r.startCheck(ctx, obj, spec, etcdAuthority, key, of, config)
		return nil
	case !check.done:
		return nil
	case !check.result.passed():
		logger.Info("The check found values that are not written with the write key.",
			"stale", check.result.stale(), "began", check.began)
		if r.now().Sub(check.ended) >= checkAgainDelay {
			r.startCheck(ctx, obj, spec, etcdAuthority, key, of, config)
		}
		return nil
	}

	next, err := config.WithoutIdentity()
	if err != nil {
		return fmt.Errorf("unable to take identity out of the encryption configuration: %w", err)
	}
	if err := encryptionconfig.CheckStep(config, next); err != nil {
		return fmt.Errorf("unable to change the encryption configuration: %w", err)
	}
	nextData, err := next.Marshal()
	if err != nil {
		return fmt.Errorf("unable to write the encryption configuration: %w", err)
	}
	// An update with the resourceVersion that was read, so that two passes cannot both take a step.
	secret.Data = map[string][]byte{encryptionconfig.ConfigKey: nextData}
	if err := r.Update(ctx, &secret); err != nil {
		return fmt.Errorf("unable to update the Secret %s: %w", secretName, err)
	}
	r.checks().forget(key)
	logger.Info("Changed the encryption configuration to the form Encrypted.",
		"writeKey", next.KeyNames()[0], "checkBegan", check.began)
	return nil
}

// startCheck begins a check of the etcd cluster of a control plane in the background.
func (r *Reconciler) startCheck(
	ctx context.Context,
	obj client.Object,
	spec *kubernetesimalv1alpha1.ControlPlaneSpec,
	etcdAuthority *corev1.SecretKeySelector,
	key types.NamespacedName,
	of checkOf,
	config encryptionconfig.Configuration,
) {
	logger := log.FromContext(ctx)
	writeKey, ok := config.WriteKey()
	if !ok {
		return
	}
	tlsConfig, err := r.etcdTLSConfig(ctx, obj, spec, etcdAuthority)
	if err != nil {
		logger.Error(err, "The etcd cluster cannot be checked.")
		return
	}
	address := net.JoinHostPort(etcdHost(obj, spec), strconv.Itoa(etcdClientPort))
	etcd := r.EtcdClient
	values := func(ctx context.Context, tlsConfig *tls.Config, prefix, from string, limit int64) (
		etcdclient.ValuesPage, error,
	) {
		return etcd.Values(ctx, address, tlsConfig, prefix, from, limit)
	}
	// The check outlives this pass, so it keeps copies of what it loads its TLS configuration again from.
	objCopy, specCopy, authorityCopy := obj.DeepCopyObject().(client.Object), spec.DeepCopy(), etcdAuthority.DeepCopy()
	load := func(ctx context.Context) (*tls.Config, error) {
		return r.etcdTLSConfig(ctx, objCopy, specCopy, authorityCopy)
	}
	read := reloadingReader(values, load, tlsConfig)
	if r.checks().start(key, of, r.now(), func(ctx context.Context) (checkResult, error) {
		return runCheck(ctx, read, sleep, writeKey.Name())
	}, r.now) {
		logger.Info("Began a check of the values of the etcd cluster.", "address", address)
	}
}

// etcdHost returns the name of the cluster Service of the Etcd object of a control plane, under which the API server
// reaches etcd (CP-021).
func etcdHost(obj client.Object, spec *kubernetesimalv1alpha1.ControlPlaneSpec) string {
	return fmt.Sprintf("%s.%s.svc", spec.EtcdRef.Name, obj.GetNamespace())
}

// etcdTLSConfig returns the TLS configuration of a check: the etcd client certificate of CP-015, and a server that
// the etcd authority signed for the name of the cluster Service (CP-220).
func (r *Reconciler) etcdTLSConfig(
	ctx context.Context,
	obj client.Object,
	spec *kubernetesimalv1alpha1.ControlPlaneSpec,
	etcdAuthority *corev1.SecretKeySelector,
) (*tls.Config, error) {
	secret, err := r.ownedSecret(ctx, obj, obj.GetName()+etcdClientSuffix)
	if err != nil {
		return nil, err
	}
	certificate, err := tls.X509KeyPair(secret.Data[corev1.TLSCertKey], secret.Data[corev1.TLSPrivateKeyKey])
	if err != nil {
		return nil, fmt.Errorf("unable to read the etcd client certificate: %w", err)
	}
	authority, err := k8s_secret.GetValueFromSecretKeySelector(ctx, r.Client, obj.GetNamespace(), etcdAuthority)
	if err != nil {
		return nil, fmt.Errorf("unable to read the certificate of the etcd authority: %w", err)
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(authority) {
		return nil, errors.New("the certificate of the etcd authority cannot be read")
	}
	return &tls.Config{
		RootCAs:      roots,
		ServerName:   etcdHost(obj, spec),
		Certificates: []tls.Certificate{certificate},
		MinVersion:   tls.VersionTLS12,
	}, nil
}

// everyReplicaLoaded reports whether every replica of the API server of a control plane has loaded the configuration
// of a hash, and why not when it has not (CP-214). Every replica is every Pod that the EndpointSlices of the Service
// <name>-apiserver list, a stopping one included, and they have to be as many as the Deployment counts, so that a Pod
// without an address yet holds the step back too (decision 133). Each is asked at the address of its Pod.
func (r *Reconciler) everyReplicaLoaded(
	ctx context.Context,
	obj client.Object,
	spec *kubernetesimalv1alpha1.ControlPlaneSpec,
	hash string,
) (bool, string, error) {
	var deployment appsv1.Deployment
	if err := r.Get(ctx, types.NamespacedName{Namespace: obj.GetNamespace(), Name: obj.GetName() + apiServerServiceSuffix},
		&deployment); err != nil {
		return false, "", fmt.Errorf("unable to get the Deployment of the API server: %w", err)
	}
	if deployment.Status.ObservedGeneration < deployment.Generation || deployment.Status.Replicas < 1 {
		return false, "the Deployment of the API server counts no replica yet", nil
	}
	var slices discoveryv1.EndpointSliceList
	if err := r.List(ctx, &slices, client.InNamespace(obj.GetNamespace()),
		client.MatchingLabels{discoveryv1.LabelServiceName: obj.GetName() + apiServerServiceSuffix}); err != nil {
		return false, "", fmt.Errorf("unable to list the EndpointSlices of the API server: %w", err)
	}
	replicas := k8s_endpointslice.Replicas(slices.Items)
	if !k8s_endpointslice.AllListed(replicas, deployment.Status.Replicas) {
		return false, fmt.Sprintf("the EndpointSlices list %d replicas, and the Deployment counts %d", len(replicas),
			deployment.Status.Replicas), nil
	}
	if spec.ControlPlaneEndpoint == nil {
		return false, "the control plane has no endpoint yet", nil
	}
	tlsConfig, err := r.adminTLSConfig(ctx, obj, spec.ControlPlaneEndpoint)
	if err != nil {
		return false, "", err
	}
	for _, replica := range replicas {
		address := net.JoinHostPort(replica.Address, strconv.Itoa(apiServerPort))
		got, err := r.APIServerClient.LoadedEncryptionConfig(ctx, address, spec.ControlPlaneEndpoint.Host, tlsConfig)
		if err != nil {
			return false, fmt.Sprintf("the replica %s does not answer: %v", replica.Pod, err), nil
		}
		if got != hash {
			return false, fmt.Sprintf("the replica %s has loaded another configuration", replica.Pod), nil
		}
	}
	return true, "", nil
}
