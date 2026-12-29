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

package certreport

import (
	"context"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	corev1 "k8s.io/api/core/v1"
	eventsv1 "k8s.io/api/events/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ktypes "k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
)

const (
	// validity is the validity of the certificates of the etcd layer that the tests of overdue certificates run the
	// operator with. A certificate is due two minutes after it was issued, overdue a grace period of 15 seconds later,
	// and expires after three minutes.
	validity = 3 * time.Minute
	// gracePeriod is the grace period of the specification for the validity: a twelfth of it, since it is shorter
	// than twelve hours.
	gracePeriod = validity / 12
	// reportWithin is the time within which ETCD-217 says that an overdue certificate is reported.
	reportWithin = time.Minute
	// clearWithin is the time within which ETCD-220 and ETCD-221 say that the report follows a replacement.
	clearWithin = 5 * time.Minute
	// eventReason is the reason of the event of ETCD-219.
	eventReason = "CertificatesOverdue"
	// day is a day.
	day = 24 * time.Hour
)

// overdueAt returns when a certificate that ends at a time becomes overdue under validity: when less than a third of
// the validity minus the grace period is left.
func overdueAt(notAfter time.Time) time.Time {
	return notAfter.Add(-validity/3 + gracePeriod)
}

// parseCertificate reads the first certificate of PEM data.
func parseCertificate(data []byte) *x509.Certificate {
	block, _ := pem.Decode(data)
	ExpectWithOffset(1, block).NotTo(BeNil(), "the data is not PEM")
	certificate, err := x509.ParseCertificate(block.Bytes)
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
	return certificate
}

// secretOf returns a Secret of a namespace.
func secretOf(ctx context.Context, namespace, name string) (*corev1.Secret, error) {
	var secret corev1.Secret
	err := harness.K8sClient.Get(ctx, ktypes.NamespacedName{Namespace: namespace, Name: name}, &secret)
	return &secret, err
}

// clientSecretName returns the name of the Secret of the client certificate of an Etcd object.
func clientSecretName(e *kubernetesimalv1alpha1.Etcd) string {
	return "api-client-" + e.Name
}

// clientEnd returns the end of the validity of the client certificate of an Etcd object, as its Secret holds it now.
func clientEnd(ctx context.Context, e *kubernetesimalv1alpha1.Etcd) (time.Time, error) {
	secret, err := secretOf(ctx, e.Namespace, clientSecretName(e))
	if err != nil {
		return time.Time{}, err
	}
	return parseCertificate(secret.Data[corev1.TLSCertKey]).NotAfter, nil
}

// memberSecretEnd returns the earlier end of the validity of the serving and the peer certificate in the Secret
// member-tls-<member> of a member, and the serial number of its serving certificate in hexadecimal.
func memberSecretEnd(ctx context.Context, namespace, member string) (time.Time, string, error) {
	secret, err := secretOf(ctx, namespace, "member-tls-"+member)
	if err != nil {
		return time.Time{}, "", err
	}
	server := parseCertificate(secret.Data["server.crt"])
	peer := parseCertificate(secret.Data["peer.crt"])
	end := server.NotAfter
	if peer.NotAfter.Before(end) {
		end = peer.NotAfter
	}
	return end, server.SerialNumber.Text(16), nil
}

// installedEnd returns the end of the validity of the certificates that a member uses, from its Secret while the
// serial number of its serving certificate is the one that the operator recorded as installed, and an error while it
// is not.
func installedEnd(ctx context.Context, namespace, member string) (time.Time, error) {
	node, err := harness.GetNodeOf(ctx, namespace, member)
	if err != nil {
		return time.Time{}, err
	}
	end, serial, err := memberSecretEnd(ctx, namespace, member)
	if err != nil {
		return time.Time{}, err
	}
	if serial != node.Status.InstalledCertificateSerial {
		return time.Time{}, fmt.Errorf("the Secret of %s holds %s, and %s is installed", member, serial,
			node.Status.InstalledCertificateSerial)
	}
	return end, nil
}

// certificatesCondition returns the condition CertificatesUpToDate of an Etcd object, or nil while it has none.
func certificatesCondition(ctx context.Context, e *kubernetesimalv1alpha1.Etcd) func() (*metav1.Condition, error) {
	return func() (*metav1.Condition, error) {
		status, err := harness.EtcdStatus(ctx, e)()
		if err != nil {
			return nil, err
		}
		return meta.FindStatusCondition(status.Conditions, kubernetesimalv1alpha1.EtcdConditionTypeCertificatesUpToDate),
			nil
	}
}

// formatEnd formats an end of the validity as the message gives it: in UTC, in the format of RFC 3339.
func formatEnd(end time.Time) string {
	return end.UTC().Format(time.RFC3339)
}

// beOverdue matches a condition CertificatesUpToDate that is False with a reason, whose message names exactly some
// certificates, by the name of the Secret of the client certificate or by the name of a member, gives an end of the
// validity, and says that the operator keeps trying and that the cause is in its log.
func beOverdue(reason string, end time.Time, names []string, others []string) types.GomegaMatcher {
	message := []types.GomegaMatcher{
		ContainSubstring(formatEnd(end)),
		ContainSubstring("the operator keeps trying"),
		ContainSubstring("its log has the cause"),
		Not(ContainSubstring("PRIVATE KEY")),
	}
	for _, name := range names {
		message = append(message, MatchRegexp(`(^|[ ,])`+name+`([ ,:]|$)`))
	}
	for _, name := range others {
		message = append(message, Not(MatchRegexp(`(^|[ ,])`+name+`([ ,:]|$)`)))
	}
	return And(
		Not(BeNil()),
		HaveField("Status", metav1.ConditionFalse),
		HaveField("Reason", reason),
		HaveField("Message", SatisfyAll(message...)),
	)
}

// beUpToDate matches a condition CertificatesUpToDate that is True with the reason UpToDate.
func beUpToDate() types.GomegaMatcher {
	return And(
		Not(BeNil()),
		HaveField("Status", metav1.ConditionTrue),
		HaveField("Reason", kubernetesimalv1alpha1.EtcdReasonUpToDate),
	)
}

// overdueEvents returns the notes of the events of the type Warning with the reason CertificatesOverdue that were
// recorded for an Etcd object, a note once for each time that the event was recorded.
func overdueEvents(ctx context.Context, e *kubernetesimalv1alpha1.Etcd) func() ([]string, error) {
	return func() ([]string, error) {
		var events eventsv1.EventList
		if err := harness.K8sClient.List(ctx, &events, client.InNamespace(e.Namespace)); err != nil {
			return nil, err
		}
		var notes []string
		for i := range events.Items {
			event := &events.Items[i]
			if event.Regarding.Kind != "Etcd" || event.Regarding.Name != e.Name || event.Regarding.UID != e.UID {
				continue
			}
			if event.Type != corev1.EventTypeWarning || event.Reason != eventReason {
				continue
			}
			count := 1
			if event.Series != nil && int(event.Series.Count) > count {
				count = int(event.Series.Count)
			}
			for range count {
				notes = append(notes, event.Note)
			}
		}
		sort.Strings(notes)
		return notes, nil
	}
}

// membershipCalls returns how many requests to add, promote, or remove a member the operator has made to the
// cluster of an Etcd object.
func membershipCalls(ctx context.Context, e *kubernetesimalv1alpha1.Etcd) int {
	cluster := harness.GetClusterAddress(ctx, e)
	count := 0
	for _, method := range []string{
		harness.EtcdMethodAddLearner, harness.EtcdMethodPromote, harness.EtcdMethodMemberRemove,
	} {
		count += len(harness.EtcdCluster.CallsTo(method, cluster))
	}
	return count
}

// conditionSampler records every value of the condition CertificatesUpToDate of an Etcd object that it sees, every
// quarter of a second, until it is stopped.
type conditionSampler struct {
	mu   sync.Mutex
	seen []metav1.ConditionStatus
	stop chan struct{}
	done chan struct{}
}

func sampleCondition(ctx context.Context, e *kubernetesimalv1alpha1.Etcd) *conditionSampler {
	s := &conditionSampler{stop: make(chan struct{}), done: make(chan struct{})}
	go func() {
		defer GinkgoRecover()
		defer close(s.done)
		for {
			if condition, err := certificatesCondition(ctx, e)(); err == nil && condition != nil {
				s.mu.Lock()
				s.seen = append(s.seen, condition.Status)
				s.mu.Unlock()
			}
			select {
			case <-s.stop:
				return
			case <-time.After(harness.Interval):
			}
		}
	}()
	return s
}

// Stop stops the sampler, and returns the values that it saw.
func (s *conditionSampler) Stop() []metav1.ConditionStatus {
	close(s.stop)
	<-s.done
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.seen
}

// joinNames returns names as a string for a message of a test.
func joinNames(names []string) string {
	return strings.Join(names, ", ")
}
