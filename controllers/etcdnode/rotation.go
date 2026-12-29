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

package etcdnode

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"time"

	"go.opentelemetry.io/otel/trace"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	kubevirtv1 "kubevirt.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/controller/errors"
	k8s_object "github.com/kkohtaka/kubernetesimal/k8s/object"
	k8s_service "github.com/kkohtaka/kubernetesimal/k8s/service"
	"github.com/kkohtaka/kubernetesimal/observability/tracing"
	"github.com/kkohtaka/kubernetesimal/pki"
)

const (
	// maxCertificateCheckDelay is the longest that the reconciler waits before it looks at the certificates of a
	// member again, against jumps of the clock.
	maxCertificateCheckDelay = time.Hour
	// unansweredCertificateDelay is how long the reconciler waits before it asks again for the certificate of an
	// etcdadm member that did not answer.
	unansweredCertificateDelay = time.Minute
	// failedInstallationDelay is how long the reconciler waits before it installs certificates again after an
	// installation failed (ETCD-193).
	failedInstallationDelay = 30 * time.Second
)

// certificateValidity returns the validity of the certificates of members (ETCD-190).
func (r *Reconciler) certificateValidity() time.Duration {
	if r.CertificateValidity > 0 {
		return r.CertificateValidity
	}
	return pki.DefaultEtcdCertificateValidity
}

// untilDue returns how long to wait until a time at which a certificate becomes due, at least a second and at most
// maxCertificateCheckDelay.
func untilDue(dueAt time.Time) time.Duration {
	return min(max(time.Until(dueAt), time.Second), maxCertificateCheckDelay)
}

// serialOf returns the serial number of a certificate in PEM in hexadecimal, or nothing when it does not parse.
func serialOf(certificate []byte) string {
	block, _ := pem.Decode(certificate)
	if block == nil {
		return ""
	}
	parsed, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return ""
	}
	return parsed.SerialNumber.Text(16)
}

// notAfterOf returns the earliest end of the validity of the certificates in PEM that parse, or nil when none does.
func notAfterOf(certificates ...[]byte) *metav1.Time {
	var earliest *metav1.Time
	for _, certificate := range certificates {
		block, _ := pem.Decode(certificate)
		if block == nil {
			continue
		}
		parsed, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			continue
		}
		if earliest == nil || parsed.NotAfter.Before(earliest.Time) {
			earliest = &metav1.Time{Time: parsed.NotAfter}
		}
	}
	return earliest
}

// recordInstalled records the certificates of a member as the ones that were installed last: the serial number of the
// serving certificate, and the earlier end of the validity of the serving and the peer certificate (ETCD-217).
func recordInstalled(status *kubernetesimalv1alpha1.EtcdNodeStatus, tls *memberTLS) {
	status.InstalledCertificateSerial = serialOf(tls.serverCertificate)
	status.InstalledCertificateNotAfter = notAfterOf(tls.serverCertificate, tls.peerCertificate)
}

// newWaitForDueError returns the RequeueError with which the reconciler looks at the certificates of a member again
// when they become due.
func newWaitForDueError(dueAt time.Time) *errors.RequeueError {
	return errors.NewRequeueError("waiting for the certificates of the etcd member to become due").
		WithDelay(untilDue(dueAt))
}

// rotateMemberCertificates replaces the serving and peer certificates of a member that is set up in its virtual
// machine, before they expire (ETCD-193). When they are due, it issues new ones and writes them into the Secret
// member-tls-<member>, which it creates for an etcdadm member that has none. Whenever the Secret holds a serving
// certificate other than the one that was installed last, it installs the certificates over SSH. It is not called for
// a member that is not set up, that is being removed, or whose virtual machine was created again and is not set up
// again, and does nothing while the Etcd object is being deleted (ETCD-198).
//
// It returns a RequeueError that makes the reconciler look again when the certificates become due.
func (r *Reconciler) rotateMemberCertificates(
	ctx context.Context,
	obj client.Object,
	spec *kubernetesimalv1alpha1.EtcdNodeSpec,
	status *kubernetesimalv1alpha1.EtcdNodeStatus,
	vmi *kubevirtv1.VirtualMachineInstance,
) (*kubernetesimalv1alpha1.EtcdNodeStatus, error) {
	var span trace.Span
	ctx, span = tracing.FromContext(ctx).Start(ctx, "rotateMemberCertificates")
	defer span.End()
	logger := log.FromContext(ctx)

	if deleted, err := isClusterDeleted(ctx, r.Client, obj); err != nil || deleted {
		return status, err
	}
	validity := r.certificateValidity()
	now := time.Now()
	address := memberAddressOf(vmi)
	if address == "" {
		return status, errors.NewRequeueError("waiting for an address of the VirtualMachineInstance")
	}

	name := newMemberTLSSecretName(obj)
	var secret corev1.Secret
	err := r.Get(ctx, types.NamespacedName{Namespace: obj.GetNamespace(), Name: name}, &secret)
	switch {
	case err == nil:
		if err := k8s_object.CheckOwned("Secret", &secret, obj); err != nil {
			return status, err
		}
		switch {
		case status.InstalledCertificateSerial == "":
			// A member that a version before this one set up has the certificates of its Secret, which its setup
			// installed (decision 56).
			recordInstalled(status, memberTLSOfSecret(&secret))
		case status.InstalledCertificateNotAfter == nil:
			// A member that a version before the report of ETCD-216 set up has the serial number of its installed
			// certificates and not their end (ETCD-223).
			r.recordInstalledEnd(ctx, obj, spec, status, &secret)
		}
		if memberTLSOfSecret(&secret).isDue(validity, now) && secret.DeletionTimestamp.IsZero() {
			updated, err := reissueMemberCertificates(ctx, r.Client, obj, spec, &secret, address, r.KeySize,
				validity)
			if err != nil {
				return status, fmt.Errorf("unable to replace the certificates of an etcd member: %w", err)
			}
			secret = *updated
			logger.Info("The certificates of an etcd member were due, and were issued again.", "name", name)
		}
	case apierrors.IsNotFound(err):
		// Only an etcdadm member that the operator has not replaced the certificates of yet has no Secret
		// (decision 63). Whether its certificates are due is read from what it presents.
		presented, err := r.presentedCertificate(ctx, obj, spec, status)
		if err != nil {
			return status, errors.NewRequeueError("waiting for the etcd member to present its certificate").
				Wrap(err).WithDelay(unansweredCertificateDelay)
		}
		// The certificate that it presents is the one that it uses (ETCD-217).
		status.InstalledCertificateNotAfter = &metav1.Time{Time: presented.NotAfter}
		if !pki.IsDue(presented, validity, now) {
			return status, newWaitForDueError(pki.DueAt(presented, validity))
		}
		if serial := presented.SerialNumber.Text(16); status.InstalledCertificateSerial != serial {
			// The status records the certificate that etcdadm installed before the Secret exists, so that an
			// installation that fails is tried again rather than taken for done (ETCD-193).
			status.InstalledCertificateSerial = serial
			return status, errors.NewRequeueError("recording the certificate of an etcdadm member before replacing it")
		}
		created, err := createMemberCertificates(ctx, r.Client, r.Scheme, obj, spec, address, r.KeySize, validity)
		if err != nil {
			return status, fmt.Errorf("unable to replace the certificates of an etcd member: %w", err)
		}
		if err := k8s_object.CheckOwned("Secret", created, obj); err != nil {
			return status, err
		}
		secret = *created
		logger.Info("The certificates that etcdadm issued for an etcd member were due, and were issued again.",
			"name", name)
	default:
		return status, fmt.Errorf("unable to get the Secret %s: %w", name, err)
	}

	tls := memberTLSOfSecret(&secret)
	if serial := serialOf(tls.serverCertificate); serial != status.InstalledCertificateSerial {
		if err := r.installMemberCertificates(ctx, obj, spec, status, tls); err != nil {
			logger.Error(err, "Unable to install the new certificates of an etcd member.", "name", name)
			return status, errors.NewRequeueError("waiting to install the certificates of the etcd member again").
				Wrap(err).WithDelay(failedInstallationDelay)
		}
		recordInstalled(status, tls)
		logger.Info("The new certificates of an etcd member were installed.", "serial", serial)
	}
	return status, newWaitForDueError(tls.dueAt(validity, time.Now()))
}

// recordInstalledEnd records the end of the validity of the certificates that were recorded as installed in a member
// whose status has their serial number and not their end, as a version before the report of ETCD-216 left it
// (ETCD-223). They are those of the Secret member-tls-<member> when its serving certificate has the recorded serial
// number. Otherwise an installation was failing when the operator was upgraded, and they are read from what the member
// presents, when its serial number is the recorded one. A member that does not answer is looked at again on the next
// pass, and is not reported until then.
func (r *Reconciler) recordInstalledEnd(
	ctx context.Context,
	obj client.Object,
	spec *kubernetesimalv1alpha1.EtcdNodeSpec,
	status *kubernetesimalv1alpha1.EtcdNodeStatus,
	secret *corev1.Secret,
) {
	tls := memberTLSOfSecret(secret)
	if serialOf(tls.serverCertificate) == status.InstalledCertificateSerial {
		status.InstalledCertificateNotAfter = notAfterOf(tls.serverCertificate, tls.peerCertificate)
		return
	}
	presented, err := r.presentedCertificate(ctx, obj, spec, status)
	if err != nil {
		log.FromContext(ctx).V(2).Info("The certificate that an etcd member uses is not known yet.", "reason", err)
		return
	}
	if presented.SerialNumber.Text(16) == status.InstalledCertificateSerial {
		status.InstalledCertificateNotAfter = &metav1.Time{Time: presented.NotAfter}
	}
}

// presentedCertificate returns the serving certificate that a member presents on port 2379, verified against the
// authority of the cluster under the name of the member.
func (r *Reconciler) presentedCertificate(
	ctx context.Context,
	obj client.Object,
	spec *kubernetesimalv1alpha1.EtcdNodeSpec,
	status *kubernetesimalv1alpha1.EtcdNodeStatus,
) (*x509.Certificate, error) {
	address, err := k8s_service.GetAddressFromServiceRef(ctx, r.Client, obj.GetNamespace(), "etcd",
		status.PeerServiceRef)
	if err != nil {
		return nil, fmt.Errorf("unable to get an etcd address from a peer Service: %w", err)
	}
	tlsConfig, err := clientTLSConfig(ctx, r.Client, obj, spec, serviceServerName(obj, status.PeerServiceRef.Name))
	if err != nil {
		return nil, err
	}
	return r.EtcdClient.ServingCertificate(ctx, address, tlsConfig)
}

// installMemberCertificates writes the serving and peer certificates of a member and their private keys into its
// virtual machine over SSH, as the user that the member is set up as, with the script of renderRotationScript on the
// standard input, so that the private keys are never on a command line (ETCD-146).
func (r *Reconciler) installMemberCertificates(
	ctx context.Context,
	obj client.Object,
	spec *kubernetesimalv1alpha1.EtcdNodeSpec,
	status *kubernetesimalv1alpha1.EtcdNodeStatus,
	tls *memberTLS,
) error {
	target, err := sshTargetOf(ctx, r.Client, obj, spec, status)
	if err != nil {
		return err
	}
	script, err := renderRotationScript(tls)
	if err != nil {
		return err
	}
	return r.CommandRunner.Run(ctx, target.user, target.privateKey, target.hostKey, target.address, target.port,
		setupCommand, bytes.NewReader(script))
}
