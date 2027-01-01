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

package etcd

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	stderrors "errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"go.opentelemetry.io/otel/trace"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	kubevirtv1 "kubevirt.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/etcdclient"
	k8s_secret "github.com/kkohtaka/kubernetesimal/k8s/secret"
	k8s_service "github.com/kkohtaka/kubernetesimal/k8s/service"
	"github.com/kkohtaka/kubernetesimal/observability/tracing"
)

// serviceServerName is the name under which a Service of the namespace of an object is reached, and under which the
// certificate of the server behind it is verified.
func serviceServerName(obj client.Object, service string) string {
	return fmt.Sprintf("%s.%s.svc", service, obj.GetNamespace())
}

// getEtcdTLSConfig returns the TLS configuration with which the operator talks to the etcd cluster of an Etcd object
// or to one of its members: the client certificate, and the verification of the server's certificate against the
// certificate authority of the cluster alone, under a server name. It returns nil while a Secret is not prepared yet.
func getEtcdTLSConfig(
	ctx context.Context,
	c client.Client,
	obj client.Object,
	status *kubernetesimalv1alpha1.EtcdStatus,
	serverName string,
) (*tls.Config, error) {
	var span trace.Span
	ctx, span = tracing.FromContext(ctx).Start(ctx, "getEtcdTLSConfig")
	defer span.End()
	logger := log.FromContext(ctx)

	if status.CACertificateRef == nil {
		logger.V(4).Info("a CA certificate for an etcd Service is not prepared yet")
		return nil, nil
	}
	caCertificate, err := k8s_secret.GetValueFromSecretKeySelector(
		ctx,
		c,
		obj.GetNamespace(),
		status.CACertificateRef,
	)
	if err != nil {
		if apierrors.IsNotFound(err) {
			logger.V(4).Info("Skip probing an etcd since CA certificate isn't prepared yet.")
			return nil, nil
		}
		return nil, &certificateError{cause: "the CA certificate of the cluster cannot be read",
			err: fmt.Errorf("unable to get a CA certificate: %w", err)}
	}

	// The authorities that the operating system trusts do not sign the certificates of members.
	rootCAs := x509.NewCertPool()
	if ok := rootCAs.AppendCertsFromPEM(caCertificate); !ok {
		return nil, &certificateError{cause: "the CA certificate of the cluster cannot be loaded",
			err: fmt.Errorf("unable to load a client CA certificate from Secret")}
	}

	if status.ClientCertificateRef == nil {
		return nil, &certificateError{cause: "the client certificate of the cluster is not prepared yet",
			err: fmt.Errorf("a client certificate for an etcd Service is not prepared yet")}
	}
	clientCertificate, err := k8s_secret.GetValueFromSecretKeySelector(
		ctx,
		c,
		obj.GetNamespace(),
		status.ClientCertificateRef,
	)
	if err != nil {
		if apierrors.IsNotFound(err) {
			logger.Info("Skip probing an etcd since a client certificate isn't prepared yet.")
			return nil, nil
		}
		return nil, &certificateError{cause: "the client certificate of the cluster cannot be read",
			err: fmt.Errorf("unable to get a client certificate: %w", err)}
	}

	if status.ClientPrivateKeyRef == nil {
		return nil, &certificateError{cause: "the client private key of the cluster is not prepared yet",
			err: fmt.Errorf("a client private key for an etcd Service is not prepared yet")}
	}
	clientPrivateKey, err := k8s_secret.GetValueFromSecretKeySelector(
		ctx,
		c,
		obj.GetNamespace(),
		status.ClientPrivateKeyRef,
	)
	if err != nil {
		if apierrors.IsNotFound(err) {
			logger.V(4).Info("Skip probing an etcd since a client private key isn't prepared yet.")
			return nil, nil
		}
		return nil, &certificateError{cause: "the client private key of the cluster cannot be read",
			err: fmt.Errorf("unable to get a client private key: %w", err)}
	}

	certificate, err := tls.X509KeyPair(clientCertificate, clientPrivateKey)
	if err != nil {
		return nil, &certificateError{
			cause: "the client certificate and the client private key of the cluster cannot be loaded as a pair",
			err:   fmt.Errorf("unable to load a client certificate: %w", err),
		}
	}

	return &tls.Config{
		Certificates: []tls.Certificate{
			certificate,
		},
		RootCAs:    rootCAs,
		ServerName: serverName,
		MinVersion: tls.VersionTLS12,
	}, nil
}

func probeEtcd(
	ctx context.Context,
	c client.Client,
	etcd etcdclient.Interface,
	obj client.Object,
	_ *kubernetesimalv1alpha1.EtcdSpec,
	status *kubernetesimalv1alpha1.EtcdStatus,
) (bool, string, error) {
	var span trace.Span
	ctx, span = tracing.FromContext(ctx).Start(ctx, "probeEtcd")
	defer span.End()
	logger := log.FromContext(ctx)

	if status.ServiceRef == nil {
		logger.V(4).Info("a Service for an etcd is not prepared yet")
		return false, "a Service is not prepared yet", nil
	}
	address, err := k8s_service.GetAddressFromServiceRef(ctx, c, obj.GetNamespace(), "etcd", status.ServiceRef)
	if err != nil {
		if apierrors.IsNotFound(err) {
			logger.V(4).Info("Skip probing an etcd since an etcd Service isn't prepared yet.")
			return false, "a Service is not prepared yet", nil
		}
		return false, whyNoClusterAddress(err, status.ServiceRef.Name),
			fmt.Errorf("unable to get an etcd address from an etcd Service: %w", err)
	}

	tlsConfig, err := getEtcdTLSConfig(ctx, c, obj, status, serviceServerName(obj, status.ServiceRef.Name))
	if err != nil {
		return false, whyNoClusterTLSConfig(err),
			fmt.Errorf("unable to get a TLS config for an etcd cluster: %w", err)
	}

	// The message of Ready names the cause of a failed health check, in words that stay the same while the cause
	// stays the same (ETCD-041, decision 75 of the plan).
	probed, why, err := etcd.Health(ctx, address, tlsConfig)
	if err != nil {
		// The client fails only to make the request for /health from the address of the Service, and says so in
		// words that hold that address alone, which stay the same from one check to the next.
		return false, "", err
	}
	if probed {
		return true, "", nil
	}
	if tlsConfig == nil {
		// Without a client certificate, the cluster does not accept the health check whatever its state.
		return false, "the certificates of the cluster are not prepared yet", nil
	}
	return false, fmt.Sprintf("the health check through the Service %s failed: %s", status.ServiceRef.Name, why), nil
}

// whyNoClusterAddress says why the address of a cluster cannot be read from its Service, without the error of the API
// server, whose text may change from one check to the next (ETCD-041).
func whyNoClusterAddress(err error, service string) string {
	var apiStatus apierrors.APIStatus
	if stderrors.As(err, &apiStatus) {
		return fmt.Sprintf("the Service %s of the cluster cannot be read", service)
	}
	return fmt.Sprintf("the Service %s of the cluster has no port named etcd", service)
}

// whyNoClusterTLSConfig says why the TLS configuration for the health check of a cluster cannot be made, in the fixed
// words of the step of getEtcdTLSConfig that failed, without the error of the API server, and without anything that
// the Secrets hold (ETCD-041).
func whyNoClusterTLSConfig(err error) string {
	var certificateErr *certificateError
	if stderrors.As(err, &certificateErr) {
		return certificateErr.cause
	}
	return "the certificates of the cluster cannot be read"
}

// certificateError is an error of getEtcdTLSConfig, with the step that failed in fixed words for the message of the
// condition Ready (ETCD-041).
type certificateError struct {
	cause string
	err   error
}

func (e *certificateError) Error() string { return e.err.Error() }

func (e *certificateError) Unwrap() error { return e.err }

// memberListTimeoutWhileNotReady is how long the member list of a cluster whose condition Ready is False is waited
// for (ETCD-049).
const memberListTimeoutWhileNotReady = time.Second

// membersProbe is what probeEtcdMembers found: the reason of the condition MembersHealthy and its message, and what
// the condition DatabaseSizeWithinLimit is computed from.
type membersProbe struct {
	reason, message string
	// counted holds the answers of the counted members (ETCD-233).
	counted []memberDatabase
	// runs holds the names of the members that the operator runs, by the member IDs that their EtcdNode objects
	// record.
	runs map[uint64]string
}

// probeEtcdMembers checks the members of a cluster for the condition MembersHealthy, and returns the reason of the
// condition and its message (ETCD-042, ETCD-113), with the answers of the counted members. The reason MembersHealthy
// means that the condition is True. An error means that the member list was not obtained. Every member in the member
// list is asked, and the reason and the message are those of the first one that fails.
func probeEtcdMembers(
	ctx context.Context,
	c client.Client,
	etcd etcdclient.Interface,
	obj client.Object,
	_ *kubernetesimalv1alpha1.EtcdSpec,
	status *kubernetesimalv1alpha1.EtcdStatus,
) (membersProbe, error) {
	var span trace.Span
	ctx, span = tracing.FromContext(ctx).Start(ctx, "probeEtcdMembers")
	defer span.End()
	logger := log.FromContext(ctx)

	if status.ServiceRef == nil {
		logger.V(4).Info("a Service for an etcd is not prepared yet")
		return membersProbe{reason: kubernetesimalv1alpha1.EtcdReasonMemberListUnavailable,
			message: "a Service is not prepared yet"}, nil
	}
	address, err := k8s_service.GetAddressFromServiceRef(ctx, c, obj.GetNamespace(), "etcd", status.ServiceRef)
	if err != nil {
		if apierrors.IsNotFound(err) {
			logger.V(4).Info("Skip probing an etcd since an etcd Service isn't prepared yet.")
			return membersProbe{reason: kubernetesimalv1alpha1.EtcdReasonMemberListUnavailable,
				message: "a Service is not prepared yet"}, nil
		}
		return membersProbe{}, fmt.Errorf("unable to get an etcd address from an etcd Service: %w", err)
	}

	tlsConfig, err := getEtcdTLSConfig(ctx, c, obj, status, serviceServerName(obj, status.ServiceRef.Name))
	if err != nil {
		return membersProbe{}, fmt.Errorf("unable to get a TLS config for an etcd cluster: %w", err)
	}

	// A cluster whose health check failed usually does not list its members either. Its member list is waited for
	// only briefly, and one that does not come is a result of the probe, not an error of the operator (ETCD-049).
	ready := status.IsReady()
	listCtx := ctx
	if !ready {
		var cancel context.CancelFunc
		listCtx, cancel = context.WithTimeout(ctx, memberListTimeoutWhileNotReady)
		defer cancel()
	}
	// The etcd client words its own errors, so that the message in the status says which step failed.
	members, err := etcd.MemberList(listCtx, address, tlsConfig)
	if err != nil {
		if !ready {
			logger.V(4).Info("Skip probing etcd members since the member list is not answered.", "reason", err)
			return membersProbe{reason: kubernetesimalv1alpha1.EtcdReasonMemberListUnavailable, message: err.Error()},
				nil
		}
		return membersProbe{}, err
	}

	nodes, err := getComponentEtcdNodes(ctx, c, obj)
	if err != nil {
		return membersProbe{}, fmt.Errorf("unable to list component EtcdNodes: %w", err)
	}

	result := membersProbe{runs: map[uint64]string{}}
	fail := func(reason, message string) {
		if result.reason == "" {
			result.reason, result.message = reason, message
		}
	}
	probed := map[string]bool{}
	byName := map[string]*kubernetesimalv1alpha1.EtcdNode{}
	for _, node := range nodes {
		probed[node.GetName()] = false
		byName[node.GetName()] = node
		if id, err := strconv.ParseUint(node.Status.MemberID, 16, 64); err == nil {
			result.runs[id] = node.GetName()
		}
	}

	for _, member := range members {
		if _, ok := probed[member.Name]; !ok {
			fail(kubernetesimalv1alpha1.EtcdReasonMemberUnexpected,
				fmt.Sprintf("a member %q is not listed", member.Name))
			continue
		}

		// A member is asked at its own client URLs, so its certificate is verified under its own name, which is
		// the name of its Service.
		memberTLSConfig := tlsConfig.Clone()
		if memberTLSConfig != nil {
			memberTLSConfig.ServerName = serviceServerName(obj, member.Name)
		}
		answer, ok := askMember(ctx, etcd, member.ClientURLs, memberTLSConfig)
		if !ok {
			fail(kubernetesimalv1alpha1.EtcdReasonMemberNotAnswering,
				fmt.Sprintf("a member %q was not probed", member.Name))
			continue
		}
		probed[member.Name] = true
		if node := byName[member.Name]; memberSetUp(ctx, c, node) {
			result.counted = append(result.counted, memberDatabase{
				name: member.Name, memory: node.Spec.VirtualMachine.Size().Memory, status: answer,
			})
		}
	}
	if result.reason != "" {
		return result, nil
	}

	if missing := missingMembers(probed); len(missing) > 0 {
		fail(kubernetesimalv1alpha1.EtcdReasonMemberMissing,
			fmt.Sprintf("[%s] are not members", strings.Join(missing, ", ")))
		return result, nil
	}
	result.reason = kubernetesimalv1alpha1.EtcdReasonMembersHealthy
	return result, nil
}

// missingMembers returns the members that the operator runs and that did not answer as members, quoted, in order.
func missingMembers(probed map[string]bool) []string {
	var missing []string
	for name, ok := range probed {
		if !ok {
			missing = append(missing, fmt.Sprintf("%q", name))
		}
	}
	sort.Strings(missing)
	return missing
}

// askMember asks a member for its status at each of its client URLs in turn, and returns the first answer, or false
// when it answers at none of them.
func askMember(
	ctx context.Context,
	etcd etcdclient.Interface,
	clientURLs []string,
	tlsConfig *tls.Config,
) (etcdclient.Status, bool) {
	logger := log.FromContext(ctx)
	for _, url := range clientURLs {
		answer, err := etcd.MemberStatus(ctx, url, tlsConfig)
		if err != nil {
			logger.V(4).Info("Failed probing an URL", "url", url)
			continue
		}
		logger.V(4).Info("Succeeded in probing an URL", "url", url)
		return answer, true
	}
	return etcdclient.Status{}, false
}

// memberSetUp reports whether a member is set up, as a counted member is (ETCD-233): it is not being removed, it is
// set up, and its virtual machine is the one that it was set up in (ETCD-198).
func memberSetUp(ctx context.Context, c client.Client, node *kubernetesimalv1alpha1.EtcdNode) bool {
	if !node.DeletionTimestamp.IsZero() || !node.Status.IsProvisioned() || node.Status.VirtualMachineInstanceRef == nil {
		return false
	}
	var vmi kubevirtv1.VirtualMachineInstance
	if err := c.Get(ctx, types.NamespacedName{
		Namespace: node.Namespace, Name: node.Status.VirtualMachineInstanceRef.Name,
	}, &vmi); err != nil {
		return false
	}
	return vmi.UID == node.Status.ProvisionedVirtualMachineInstanceUID
}
