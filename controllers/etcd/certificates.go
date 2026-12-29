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
	"bytes"
	"context"
	"crypto/x509"
	"encoding/pem"
	"slices"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	kubevirtv1 "kubevirt.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/controllers/membership"
	k8s_object "github.com/kkohtaka/kubernetesimal/k8s/object"
	"github.com/kkohtaka/kubernetesimal/pki"
)

const (
	// CertificatesOverdueEventReason is the reason of the event that the prober records for an Etcd object when a
	// reported certificate becomes overdue (ETCD-219).
	CertificatesOverdueEventReason = "CertificatesOverdue"

	// certificatesUpToDateMessage is the message of the condition CertificatesUpToDate when it is True.
	certificatesUpToDateMessage = "no certificate that the operator replaces is overdue"

	// The parts of the message of the condition CertificatesUpToDate when it is False (ETCD-218). overdueNames reads
	// the names back from them, so the message has this form and no other.
	overdueClientPrefix  = "the client certificate in the Secret "
	overdueMemberPrefix  = "the certificates of the member "
	overdueMembersPrefix = "the certificates of the members "
	overdueVerb          = " not been replaced: "
	overdueSuffix        = "; the operator keeps trying, and its log has the cause"
)

// reportedCertificates are the ends of the validity of the reported certificates of a cluster (ETCD-216): the client
// certificate, when clientSecret names its Secret, and the certificates that each member uses, by the name of the
// member.
type reportedCertificates struct {
	clientSecret   string
	clientNotAfter time.Time
	members        map[string]time.Time
}

// certificateReport is what the prober reports of the certificates of a cluster.
type certificateReport struct {
	// reason and message are those of the condition CertificatesUpToDate.
	reason, message string
	// expiration is status.certificatesExpirationTime, nil when there is no reported certificate (ETCD-221).
	expiration *metav1.Time
	// nextOverdue is when the next reported certificate that is not overdue becomes overdue, zero when there is none.
	nextOverdue time.Time
}

// report returns the report of the certificates for a validity at a time (ETCD-216 to ETCD-218, ETCD-221).
func (c reportedCertificates) report(validity time.Duration, now time.Time) certificateReport {
	var earliest, earliestOverdue, next time.Time
	isOverdue := func(end time.Time) bool {
		if earliest.IsZero() || end.Before(earliest) {
			earliest = end
		}
		certificate := &x509.Certificate{NotAfter: end}
		if pki.IsOverdue(certificate, validity, now) {
			if earliestOverdue.IsZero() || end.Before(earliestOverdue) {
				earliestOverdue = end
			}
			return true
		}
		if at := pki.OverdueAt(certificate, validity); next.IsZero() || at.Before(next) {
			next = at
		}
		return false
	}

	clientOverdue := c.clientSecret != "" && isOverdue(c.clientNotAfter)
	var overdueMembers []string
	for name, end := range c.members {
		if isOverdue(end) {
			overdueMembers = append(overdueMembers, name)
		}
	}

	report := certificateReport{nextOverdue: next}
	if !earliest.IsZero() {
		report.expiration = &metav1.Time{Time: earliest}
	}
	switch {
	case clientOverdue:
		report.reason = kubernetesimalv1alpha1.EtcdReasonClientCertificateOverdue
		report.message = overdueMessage(c.clientSecret, overdueMembers, earliestOverdue)
	case len(overdueMembers) > 0:
		report.reason = kubernetesimalv1alpha1.EtcdReasonMemberCertificatesOverdue
		report.message = overdueMessage("", overdueMembers, earliestOverdue)
	default:
		report.reason = kubernetesimalv1alpha1.EtcdReasonUpToDate
		report.message = certificatesUpToDateMessage
	}
	return report
}

// overdueMessage returns the message of the condition CertificatesUpToDate when it is False (ETCD-218): it names the
// client certificate by its Secret, when client is not empty, and the members in the byte order of their names, and
// gives the earliest end of the validity among them in UTC. It holds nothing else that changes from one check to the
// next.
func overdueMessage(client string, members []string, end time.Time) string {
	sorted := slices.Clone(members)
	slices.Sort(sorted)
	var subjects []string
	if client != "" {
		subjects = append(subjects, overdueClientPrefix+client)
	}
	switch len(sorted) {
	case 0:
	case 1:
		subjects = append(subjects, overdueMemberPrefix+sorted[0])
	case 2:
		subjects = append(subjects, overdueMembersPrefix+sorted[0]+" and "+sorted[1])
	default:
		subjects = append(subjects, overdueMembersPrefix+strings.Join(sorted[:len(sorted)-1], ", ")+", and "+
			sorted[len(sorted)-1])
	}
	verb, expires := "have", "the first of them expires at "
	if client != "" && len(sorted) == 0 {
		verb, expires = "has", "it expires at "
	}
	return strings.Join(subjects, " and ") + " " + verb + overdueVerb + expires + end.UTC().Format(time.RFC3339) +
		overdueSuffix
}

// overdueNames returns the certificates that a message of overdueMessage names: "Secret/<name>" for the client
// certificate, and "member/<name>" for the certificates of a member. A message of another form names none.
func overdueNames(message string) []string {
	subject, _, ok := strings.Cut(message, overdueVerb)
	if !ok {
		return nil
	}
	subject = strings.TrimSuffix(strings.TrimSuffix(subject, " have"), " has")
	var names []string
	if rest, ok := strings.CutPrefix(subject, overdueClientPrefix); ok {
		name, more, _ := strings.Cut(rest, " ")
		names = append(names, "Secret/"+name)
		subject = strings.TrimPrefix(more, "and ")
	}
	list, ok := strings.CutPrefix(subject, overdueMembersPrefix)
	if !ok {
		list, ok = strings.CutPrefix(subject, overdueMemberPrefix)
	}
	if !ok {
		return names
	}
	for _, field := range strings.Fields(list) {
		field = strings.TrimSuffix(field, ",")
		if field == "" || field == "and" {
			continue
		}
		names = append(names, "member/"+field)
	}
	return names
}

// notifiesOverdue reports whether a change of the condition CertificatesUpToDate records the event of ETCD-219: when
// it becomes False, and when it names a certificate that it did not name before.
func notifiesOverdue(old, current *metav1.Condition) bool {
	if current == nil || current.Status != metav1.ConditionFalse {
		return false
	}
	if old == nil || old.Status != metav1.ConditionFalse {
		return true
	}
	before := overdueNames(old.Message)
	for _, name := range overdueNames(current.Message) {
		if !slices.Contains(before, name) {
			return true
		}
	}
	return false
}

// reportCertificates sets the condition CertificatesUpToDate and status.certificatesExpirationTime of a status from the
// reported certificates of an Etcd object, as they are now (ETCD-216 to ETCD-218, ETCD-221). It reads only the cache,
// and needs neither etcd nor SSH. It returns whether the event of ETCD-219 is to be recorded once the status is
// written, and when the next reported certificate becomes overdue, which is zero when none will. It leaves the status
// as it is when the members cannot be listed.
func (r *Prober) reportCertificates(
	ctx context.Context,
	e *kubernetesimalv1alpha1.Etcd,
	status *kubernetesimalv1alpha1.EtcdStatus,
) (bool, time.Time) {
	logger := log.FromContext(ctx)
	certificates := reportedCertificates{members: map[string]time.Time{}}
	if ref := status.ClientCertificateRef; ref != nil {
		var secret corev1.Secret
		err := r.Get(ctx, types.NamespacedName{Namespace: e.Namespace, Name: ref.Name}, &secret)
		if err == nil && k8s_object.CheckOwned("Secret", &secret, e) == nil {
			if certificate := parseCertificatePEM(secret.Data[ref.Key]); certificate != nil {
				certificates.clientSecret = ref.Name
				certificates.clientNotAfter = certificate.NotAfter
			}
		}
	}

	nodes, err := getComponentEtcdNodes(ctx, r.Client, e)
	if err != nil {
		logger.Error(err, "Unable to list the members to report their certificates.")
		return false, time.Time{}
	}
	for _, node := range nodes {
		if end, ok := r.installedEnd(ctx, node); ok {
			certificates.members[node.Name] = end
		}
	}

	conditionType := kubernetesimalv1alpha1.EtcdConditionTypeCertificatesUpToDate
	old := meta.FindStatusCondition(e.Status.Conditions, conditionType)
	if certificates.clientSecret == "" && old == nil {
		// The condition comes with the client certificate (ETCD-216).
		status.CertificatesExpirationTime = nil
		return false, time.Time{}
	}
	report := certificates.report(r.certificateValidity(), time.Now())
	status.WithCertificatesUpToDate(e.Generation, report.reason, report.message).DeepCopyInto(status)
	status.CertificatesExpirationTime = report.expiration
	return notifiesOverdue(old, meta.FindStatusCondition(status.Conditions, conditionType)), report.nextOverdue
}

// installedEnd returns the end of the validity of the certificates that a member uses, and false when the member has
// no reported certificates: it is being removed, is not set up, its virtual machine is not the one that it was set up
// in (ETCD-198), or the end of its certificates is not known.
func (r *Prober) installedEnd(ctx context.Context, node *kubernetesimalv1alpha1.EtcdNode) (time.Time, bool) {
	if !node.DeletionTimestamp.IsZero() || !node.Status.IsProvisioned() ||
		node.Status.InstalledCertificateNotAfter == nil || node.Status.VirtualMachineInstanceRef == nil {
		return time.Time{}, false
	}
	var vmi kubevirtv1.VirtualMachineInstance
	if err := r.Get(ctx, types.NamespacedName{
		Namespace: node.Namespace, Name: node.Status.VirtualMachineInstanceRef.Name,
	}, &vmi); err != nil {
		return time.Time{}, false
	}
	if vmi.UID != node.Status.ProvisionedVirtualMachineInstanceUID {
		return time.Time{}, false
	}
	return node.Status.InstalledCertificateNotAfter.Time, true
}

// certificateValidity returns the validity of the certificates of the cluster (ETCD-190).
func (r *Prober) certificateValidity() time.Duration {
	if r.CertificateValidity > 0 {
		return r.CertificateValidity
	}
	return pki.DefaultEtcdCertificateValidity
}

// parseCertificatePEM returns the first certificate of PEM data, or nil when it holds none that parses.
func parseCertificatePEM(data []byte) *x509.Certificate {
	block, _ := pem.Decode(data)
	if block == nil || block.Type != "CERTIFICATE" {
		return nil
	}
	certificate, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return nil
	}
	return certificate
}

// etcdOfMember returns the Etcd object that a member belongs to.
func etcdOfMember(_ context.Context, obj client.Object) []reconcile.Request {
	name, ok := membership.EtcdName(obj)
	if !ok {
		return nil
	}
	return []reconcile.Request{{NamespacedName: types.NamespacedName{Namespace: obj.GetNamespace(), Name: name}}}
}

// installedCertificatesChanged passes a change of a member that changes whether it has reported certificates or their
// end, so that the report follows within the minute of ETCD-217 also while certificates are replaced more often than
// the cluster is probed.
func installedCertificatesChanged() predicate.Predicate {
	return predicate.Funcs{
		CreateFunc:  func(event.CreateEvent) bool { return false },
		DeleteFunc:  func(event.DeleteEvent) bool { return false },
		GenericFunc: func(event.GenericEvent) bool { return false },
		UpdateFunc: func(e event.UpdateEvent) bool {
			oldNode, okOld := e.ObjectOld.(*kubernetesimalv1alpha1.EtcdNode)
			newNode, okNew := e.ObjectNew.(*kubernetesimalv1alpha1.EtcdNode)
			if !okOld || !okNew {
				return false
			}
			return !oldNode.Status.InstalledCertificateNotAfter.Equal(newNode.Status.InstalledCertificateNotAfter) ||
				oldNode.Status.IsProvisioned() != newNode.Status.IsProvisioned() ||
				oldNode.Status.ProvisionedVirtualMachineInstanceUID != newNode.Status.ProvisionedVirtualMachineInstanceUID ||
				oldNode.DeletionTimestamp.IsZero() != newNode.DeletionTimestamp.IsZero()
		},
	}
}

// clientCertificateChanged passes a change of a Secret of an Etcd object that changes its certificate, such as the
// replacement of the client certificate.
func clientCertificateChanged() predicate.Predicate {
	return predicate.Funcs{
		CreateFunc:  func(event.CreateEvent) bool { return false },
		DeleteFunc:  func(event.DeleteEvent) bool { return false },
		GenericFunc: func(event.GenericEvent) bool { return false },
		UpdateFunc: func(e event.UpdateEvent) bool {
			oldSecret, okOld := e.ObjectOld.(*corev1.Secret)
			newSecret, okNew := e.ObjectNew.(*corev1.Secret)
			if !okOld || !okNew {
				return false
			}
			return !bytes.Equal(oldSecret.Data[corev1.TLSCertKey], newSecret.Data[corev1.TLSCertKey])
		},
	}
}
