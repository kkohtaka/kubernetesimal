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
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
)

// The tests in this file claim the parts of ETCD-216 to ETCD-221 that do not need an API server: which certificates
// are overdue, the message of the condition CertificatesUpToDate and the names that are read back from it, when an
// event is recorded, and status.certificatesExpirationTime.

var overdueEnd = time.Date(2027, 12, 29, 9, 0, 0, 0, time.UTC)

const overdueTail = "; the operator keeps trying, and its log has the cause"

func TestTheMessageOfOverdueCertificates(t *testing.T) {
	// A time in another zone is given in UTC.
	tokyo := time.FixedZone("JST", 9*60*60)
	for _, tc := range []struct {
		name    string
		client  string
		members []string
		want    string
		names   []string
	}{
		{
			name:   "the client certificate",
			client: "api-client-example",
			want: "the client certificate in the Secret api-client-example has not been replaced: it expires at " +
				"2027-12-29T09:00:00Z" + overdueTail,
			names: []string{"Secret/api-client-example"},
		},
		{
			name:    "one member",
			members: []string{"example-a"},
			want: "the certificates of the member example-a have not been replaced: the first of them expires at " +
				"2027-12-29T09:00:00Z" + overdueTail,
			names: []string{"member/example-a"},
		},
		{
			name:    "two members, given out of order",
			members: []string{"example-ab", "example-a"},
			want: "the certificates of the members example-a and example-ab have not been replaced: the first of " +
				"them expires at 2027-12-29T09:00:00Z" + overdueTail,
			names: []string{"member/example-a", "member/example-ab"},
		},
		{
			name:    "three members whose names contain each other, in byte order",
			members: []string{"example-ab", "a", "example-a"},
			want: "the certificates of the members a, example-a, and example-ab have not been replaced: the first " +
				"of them expires at 2027-12-29T09:00:00Z" + overdueTail,
			names: []string{"member/a", "member/example-a", "member/example-ab"},
		},
		{
			name:    "the client certificate and a member",
			client:  "api-client-example",
			members: []string{"example-a"},
			want: "the client certificate in the Secret api-client-example and the certificates of the member " +
				"example-a have not been replaced: the first of them expires at 2027-12-29T09:00:00Z" + overdueTail,
			names: []string{"Secret/api-client-example", "member/example-a"},
		},
		{
			name:    "the client certificate and two members",
			client:  "api-client-example",
			members: []string{"example-b", "example-a"},
			want: "the client certificate in the Secret api-client-example and the certificates of the members " +
				"example-a and example-b have not been replaced: the first of them expires at " +
				"2027-12-29T09:00:00Z" + overdueTail,
			names: []string{"Secret/api-client-example", "member/example-a", "member/example-b"},
		},
	} {
		t.Run("[ETCD-218] "+tc.name, func(t *testing.T) {
			message := overdueMessage(tc.client, tc.members, overdueEnd.In(tokyo))
			assert.Equal(t, tc.want, message)
			assert.NotContains(t, message, "PRIVATE KEY")
			assert.Equal(t, message, overdueMessage(tc.client, tc.members, overdueEnd),
				"the message differs between two checks of the same certificates")
			assert.ElementsMatch(t, tc.names, overdueNames(message))
		})
	}
}

func TestNoNamesAreReadFromAnotherMessage(t *testing.T) {
	for _, message := range []string{
		"",
		"no reported certificate is overdue",
		"the certificates have not been replaced",
	} {
		assert.Empty(t, overdueNames(message), "%q", message)
	}
}

// condition returns a condition CertificatesUpToDate with a status and a message.
func certificatesCondition(status metav1.ConditionStatus, message string) *metav1.Condition {
	reason := kubernetesimalv1alpha1.EtcdReasonMemberCertificatesOverdue
	if status == metav1.ConditionTrue {
		reason = kubernetesimalv1alpha1.EtcdReasonUpToDate
	}
	return &metav1.Condition{
		Type:    kubernetesimalv1alpha1.EtcdConditionTypeCertificatesUpToDate,
		Status:  status,
		Reason:  reason,
		Message: message,
	}
}

func TestAnEventIsRecordedWhenTheMessageNamesANewCertificate(t *testing.T) {
	a := overdueMessage("", []string{"example-a"}, overdueEnd)
	ab := overdueMessage("", []string{"example-a", "example-ab"}, overdueEnd)
	b := overdueMessage("", []string{"example-ab"}, overdueEnd)
	client := overdueMessage("api-client-example", []string{"example-a"}, overdueEnd)
	later := overdueMessage("", []string{"example-a"}, overdueEnd.Add(time.Hour))
	for _, tc := range []struct {
		name     string
		old, new *metav1.Condition
		want     bool
	}{
		{name: "no condition before", new: certificatesCondition(metav1.ConditionFalse, a), want: true},
		{name: "True before", old: certificatesCondition(metav1.ConditionTrue, "all is well"),
			new: certificatesCondition(metav1.ConditionFalse, a), want: true},
		{name: "the same certificates", old: certificatesCondition(metav1.ConditionFalse, a),
			new: certificatesCondition(metav1.ConditionFalse, a)},
		{name: "the same certificates with another end", old: certificatesCondition(metav1.ConditionFalse, a),
			new: certificatesCondition(metav1.ConditionFalse, later)},
		{name: "fewer certificates", old: certificatesCondition(metav1.ConditionFalse, ab),
			new: certificatesCondition(metav1.ConditionFalse, a)},
		{name: "one more member, whose name contains the other", old: certificatesCondition(metav1.ConditionFalse, a),
			new: certificatesCondition(metav1.ConditionFalse, ab), want: true},
		{name: "another member", old: certificatesCondition(metav1.ConditionFalse, a),
			new: certificatesCondition(metav1.ConditionFalse, b), want: true},
		{name: "the client certificate as well", old: certificatesCondition(metav1.ConditionFalse, a),
			new: certificatesCondition(metav1.ConditionFalse, client), want: true},
		{name: "True again", old: certificatesCondition(metav1.ConditionFalse, a),
			new: certificatesCondition(metav1.ConditionTrue, "all is well")},
		{name: "True from the start", new: certificatesCondition(metav1.ConditionTrue, "all is well")},
	} {
		t.Run("[ETCD-219] "+tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, notifiesOverdue(tc.old, tc.new))
		})
	}
}

func TestTheReportOfTheCertificatesOfACluster(t *testing.T) {
	const validity = 365 * 24 * time.Hour
	// overdueAt is when a certificate that ends at overdueEnd becomes overdue under the validity.
	overdueAt := overdueEnd.Add(-(121*24 + 15) * time.Hour)
	before, after := overdueAt.Add(-time.Minute), overdueAt.Add(time.Minute)
	later := overdueEnd.Add(24 * time.Hour)
	for _, tc := range []struct {
		name       string
		certs      reportedCertificates
		now        time.Time
		reason     string
		names      []string
		expiration *time.Time
		// end is the time that the message gives, when the condition is False.
		end time.Time
		// next is when the next reported certificate becomes overdue, zero when none will.
		next time.Time
	}{
		{
			name:   "nothing overdue",
			certs:  reportedCertificates{clientSecret: "api-client-x", clientNotAfter: later, members: map[string]time.Time{"x-a": overdueEnd}},
			now:    before,
			reason: kubernetesimalv1alpha1.EtcdReasonUpToDate, expiration: &overdueEnd, next: overdueAt,
		},
		{
			name: "an overdue member",
			certs: reportedCertificates{clientSecret: "api-client-x", clientNotAfter: later,
				members: map[string]time.Time{"x-a": overdueEnd, "x-b": later}},
			now:    after,
			reason: kubernetesimalv1alpha1.EtcdReasonMemberCertificatesOverdue, names: []string{"member/x-a"},
			expiration: &overdueEnd, end: overdueEnd, next: overdueAt.Add(24 * time.Hour),
		},
		{
			name: "the client certificate comes before the members",
			certs: reportedCertificates{clientSecret: "api-client-x", clientNotAfter: later,
				members: map[string]time.Time{"x-a": overdueEnd}},
			now:    overdueAt.Add(24*time.Hour + time.Minute),
			reason: kubernetesimalv1alpha1.EtcdReasonClientCertificateOverdue,
			names:  []string{"Secret/api-client-x", "member/x-a"}, expiration: &overdueEnd, end: overdueEnd,
		},
		{
			name:   "no client certificate and no member",
			certs:  reportedCertificates{},
			now:    after,
			reason: kubernetesimalv1alpha1.EtcdReasonUpToDate,
		},
		{
			name:   "a member alone",
			certs:  reportedCertificates{members: map[string]time.Time{"x-a": overdueEnd}},
			now:    after,
			reason: kubernetesimalv1alpha1.EtcdReasonMemberCertificatesOverdue, names: []string{"member/x-a"},
			expiration: &overdueEnd, end: overdueEnd,
		},
	} {
		t.Run("[ETCD-217] [ETCD-221] "+tc.name, func(t *testing.T) {
			report := tc.certs.report(validity, tc.now)
			assert.Equal(t, tc.reason, report.reason)
			assert.ElementsMatch(t, tc.names, overdueNames(report.message))
			if tc.expiration == nil {
				assert.Nil(t, report.expiration)
			} else if assert.NotNil(t, report.expiration) {
				assert.True(t, tc.expiration.Equal(report.expiration.Time), "%v", report.expiration)
			}
			if tc.reason != kubernetesimalv1alpha1.EtcdReasonUpToDate {
				assert.Contains(t, report.message, tc.end.UTC().Format(time.RFC3339))
			} else {
				assert.False(t, strings.Contains(report.message, "not been replaced"), report.message)
			}
			assert.True(t, tc.next.Equal(report.nextOverdue), "next overdue %v, want %v", report.nextOverdue, tc.next)
			assert.Equal(t, report, tc.certs.report(validity, tc.now.Add(time.Second)),
				"the report differs between two checks of the same certificates")
		})
	}
}
