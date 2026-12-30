/*
MIT License

Copyright (c) 2026 Kazumasa Kohtaka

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

package cluster

import (
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
)

// These unit tests claim the rows of the table of CLUSTER-142, the messages of CLUSTER-143, and the time of
// CLUSTER-144, on the pure functions of status.go.

const (
	etcdCertificates = kubernetesimalv1alpha1.EtcdConditionTypeCertificatesUpToDate
	cpCertificate    = kubernetesimalv1alpha1.ControlPlaneConditionTypeEtcdClientCertificateUpToDate

	etcdOverdueMessage = "The condition CertificatesUpToDate of the Etcd object web is False with the reason " +
		"MemberCertificatesOverdue, and its message names the certificates and the end of their validity."
	cpOverdueMessage = "The condition EtcdClientCertificateUpToDate of the ControlPlane object web is False with " +
		"the reason CertificateOverdue, and its message names the certificate and the end of its validity."
	bothOverdueMessage = "The condition CertificatesUpToDate of the Etcd object web is False with the reason " +
		"MemberCertificatesOverdue, and the condition EtcdClientCertificateUpToDate of the ControlPlane object web " +
		"is False with the reason CertificateOverdue. Their messages name the certificates and the end of their " +
		"validity."
	certificatesUpToDateTestMessage = "No certificate that the operator replaces is overdue."
)

// certificateChildren returns an Etcd and a ControlPlane object that both exist, are owned, and report that no
// certificate is overdue, with conditions that are not current: whether a certificate is overdue does not depend on
// the spec of a child (CLUSTER-142).
func certificateChildren() children {
	return children{
		etcd: owned(etcdObject(),
			condition(etcdCertificates, metav1.ConditionTrue, "UpToDate", statusTestGeneration-1)),
		controlPlane: owned(controlPlaneObject(),
			condition(cpCertificate, metav1.ConditionTrue, "UpToDate", statusTestGeneration-1)),
		etcdCreated:         true,
		controlPlaneCreated: true,
	}
}

func etcdOverdue(c children) children {
	c.etcd.existing.(*kubernetesimalv1alpha1.Etcd).Status.Conditions = []metav1.Condition{
		condition(etcdCertificates, metav1.ConditionFalse, "MemberCertificatesOverdue", statusTestGeneration),
	}
	return c
}

func controlPlaneOverdue(c children) children {
	return withControlPlaneCondition(c,
		condition(cpCertificate, metav1.ConditionFalse, "CertificateOverdue", statusTestGeneration))
}

func TestCertificatesCondition(t *testing.T) {
	for _, tc := range []conditionCase{
		{"[CLUSTER-142] UpToDate while both conditions are true, also when they are not current",
			certificateChildren, metav1.ConditionTrue, "UpToDate", certificatesUpToDateTestMessage},
		{"[CLUSTER-142] Deleting comes first", func() children {
			c := controlPlaneOverdue(etcdOverdue(certificateChildren()))
			c.deleting = true
			return c
		}, metav1.ConditionFalse, "Deleting", "The Cluster object is being deleted."},
		{"[CLUSTER-142] [CLUSTER-143] EtcdCertificatesOverdue while the condition of the Etcd object is false",
			func() children { return etcdOverdue(certificateChildren()) },
			metav1.ConditionFalse, "EtcdCertificatesOverdue", etcdOverdueMessage},
		{"[CLUSTER-142] [CLUSTER-143] ControlPlaneCertificateOverdue while the condition of the ControlPlane object " +
			"is false", func() children { return controlPlaneOverdue(certificateChildren()) },
			metav1.ConditionFalse, "ControlPlaneCertificateOverdue", cpOverdueMessage},
		{"[CLUSTER-142] [CLUSTER-143] EtcdCertificatesOverdue naming both children, the Etcd object first, while " +
			"both conditions are false", func() children {
			return controlPlaneOverdue(etcdOverdue(certificateChildren()))
		}, metav1.ConditionFalse, "EtcdCertificatesOverdue", bothOverdueMessage},
		{"[CLUSTER-142] an overdue certificate of the Etcd object comes before a lost ControlPlane object",
			func() children {
				c := etcdOverdue(certificateChildren())
				c.controlPlane = missing(controlPlaneObject())
				return c
			}, metav1.ConditionFalse, "EtcdCertificatesOverdue", etcdOverdueMessage},
		{"[CLUSTER-142] an overdue certificate of the ControlPlane object comes before a lost Etcd object",
			func() children {
				c := controlPlaneOverdue(certificateChildren())
				c.etcd = notOwned(etcdObject())
				return c
			}, metav1.ConditionFalse, "ControlPlaneCertificateOverdue", cpOverdueMessage},
		{"[CLUSTER-142] EtcdLost while the Etcd object is lost", func() children {
			c := certificateChildren()
			c.etcd = missing(etcdObject())
			return c
		}, metav1.ConditionFalse, "EtcdLost", "The Etcd object web is lost: it does not exist anymore."},
		{"[CLUSTER-142] EtcdLost before ControlPlaneLost", func() children {
			c := certificateChildren()
			deleting(c.etcd)
			c.controlPlane = missing(controlPlaneObject())
			return c
		}, metav1.ConditionFalse, "EtcdLost", "The Etcd object web is lost: it is being deleted."},
		{"[CLUSTER-142] a condition of a child that is being deleted is not false", func() children {
			c := etcdOverdue(certificateChildren())
			deleting(c.etcd)
			return c
		}, metav1.ConditionFalse, "EtcdLost", "The Etcd object web is lost: it is being deleted."},
		{"[CLUSTER-142] ControlPlaneLost while the ControlPlane object is lost", func() children {
			c := certificateChildren()
			c.controlPlane = notOwned(controlPlaneObject())
			return c
		}, metav1.ConditionFalse, "ControlPlaneLost",
			"The ControlPlane object web is lost: it exists and is not owned by the Cluster object."},
		{"[CLUSTER-142] NotReported while the Etcd object does not exist yet", func() children {
			c := certificateChildren()
			c.etcd = missing(etcdObject())
			c.controlPlane = missing(controlPlaneObject())
			c.etcdCreated, c.controlPlaneCreated = false, false
			return c
		}, metav1.ConditionFalse, "NotReported", "The Etcd object web does not exist yet."},
		{"[CLUSTER-142] NotReported while the Etcd object is not owned and was never created", func() children {
			c := certificateChildren()
			c.etcd = notOwned(etcdObject())
			c.etcdCreated = false
			return c
		}, metav1.ConditionFalse, "NotReported",
			"The Etcd object web exists and is not owned by the Cluster object."},
		{"[CLUSTER-142] NotReported while the Etcd object does not have its condition", func() children {
			c := certificateChildren()
			c.etcd.existing.(*kubernetesimalv1alpha1.Etcd).Status.Conditions = nil
			return c
		}, metav1.ConditionFalse, "NotReported",
			"The Etcd object web does not have the condition CertificatesUpToDate yet."},
		{"[CLUSTER-142] NotReported names the Etcd object first", func() children {
			c := certificateChildren()
			c.etcd.existing.(*kubernetesimalv1alpha1.Etcd).Status.Conditions = nil
			c.controlPlane = missing(controlPlaneObject())
			c.controlPlaneCreated = false
			return c
		}, metav1.ConditionFalse, "NotReported",
			"The Etcd object web does not have the condition CertificatesUpToDate yet."},
		{"[CLUSTER-142] NotReported while the ControlPlane object does not exist yet", func() children {
			c := certificateChildren()
			c.controlPlane = missing(controlPlaneObject())
			c.controlPlaneCreated = false
			return c
		}, metav1.ConditionFalse, "NotReported", "The ControlPlane object web does not exist yet."},
		{"[CLUSTER-142] NotReported while the ControlPlane object does not have its condition", func() children {
			return withoutControlPlaneCondition(certificateChildren(), cpCertificate)
		}, metav1.ConditionFalse, "NotReported",
			"The ControlPlane object web does not have the condition EtcdClientCertificateUpToDate yet."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			checkCondition(t, certificatesCondition(tc.children()),
				kubernetesimalv1alpha1.ClusterConditionTypeCertificatesUpToDate, tc)
		})
	}
}

// TestTheMessageOfCertificatesIsStable checks that the message of the condition holds nothing that differs between
// two rounds while the cases and the reasons of the children stay the same, such as the messages of the children,
// which name times (CLUSTER-143).
func TestTheMessageOfCertificatesIsStable(t *testing.T) {
	t.Run("[CLUSTER-143] the messages of the children are not repeated", func(t *testing.T) {
		first := controlPlaneOverdue(etcdOverdue(certificateChildren()))
		second := controlPlaneOverdue(etcdOverdue(certificateChildren()))
		e := second.etcd.existing.(*kubernetesimalv1alpha1.Etcd)
		e.Status.Conditions[0].Message = "the certificates of the member web-0 have not been replaced: the first of " +
			"them expires at 2027-01-01T00:00:00Z"
		got, want := certificatesCondition(second).Message, certificatesCondition(first).Message
		if got != want {
			t.Errorf("the message changed with the message of a child: %q, then %q", want, got)
		}
		if got != bothOverdueMessage {
			t.Errorf("got %q, want %q", got, bothOverdueMessage)
		}
	})
}

func TestCertificatesExpirationTime(t *testing.T) {
	early := metav1.NewTime(time.Date(2027, 3, 1, 0, 0, 0, 0, time.UTC))
	late := metav1.NewTime(time.Date(2027, 9, 1, 0, 0, 0, 0, time.UTC))
	withTimes := func(etcdTime, cpTime *metav1.Time) children {
		c := certificateChildren()
		c.etcd.existing.(*kubernetesimalv1alpha1.Etcd).Status.CertificatesExpirationTime = etcdTime
		c.controlPlane.existing.(*kubernetesimalv1alpha1.ControlPlane).Status.EtcdClientCertificateExpirationTime =
			cpTime
		return c
	}
	for _, tc := range []struct {
		name     string
		children func() children
		want     *metav1.Time
	}{
		{"[CLUSTER-144] the earlier of the two, from the Etcd object",
			func() children { return withTimes(&early, &late) }, &early},
		{"[CLUSTER-144] the earlier of the two, from the ControlPlane object",
			func() children { return withTimes(&late, &early) }, &early},
		{"[CLUSTER-144] the Etcd object alone", func() children { return withTimes(&late, nil) }, &late},
		{"[CLUSTER-144] the ControlPlane object alone", func() children { return withTimes(nil, &early) }, &early},
		{"[CLUSTER-144] absent while neither child has its field", func() children { return withTimes(nil, nil) },
			nil},
		{"[CLUSTER-144] a child that is not owned does not count", func() children {
			c := withTimes(&early, &late)
			c.etcd = notOwned(etcdObject())
			c.etcd.existing.(*kubernetesimalv1alpha1.Etcd).Status.CertificatesExpirationTime = &early
			return c
		}, &late},
		{"[CLUSTER-144] a child that does not exist does not count", func() children {
			c := withTimes(&early, &late)
			c.controlPlane = missing(controlPlaneObject())
			return c
		}, &early},
		{"[CLUSTER-144] absent while neither child counts", func() children {
			c := certificateChildren()
			c.etcd = missing(etcdObject())
			c.controlPlane = notOwned(controlPlaneObject())
			c.controlPlane.existing.(*kubernetesimalv1alpha1.ControlPlane).Status.
				EtcdClientCertificateExpirationTime = &early
			return c
		}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := tc.children()
			got := certificatesExpirationTime(c.etcd, c.controlPlane)
			switch {
			case tc.want == nil && got != nil:
				t.Errorf("got %v, want none", got)
			case tc.want != nil && (got == nil || !got.Equal(tc.want)):
				t.Errorf("got %v, want %v", got, tc.want)
			}
		})
	}
}

// TestSetStatusKeepsTheTimeWhileTheClusterIsDeleted checks that status.certificatesExpirationTime is set from the
// children, and keeps its value while the Cluster object is being deleted and its children go (CLUSTER-144).
func TestSetStatusKeepsTheTimeWhileTheClusterIsDeleted(t *testing.T) {
	early := metav1.NewTime(time.Date(2027, 3, 1, 0, 0, 0, 0, time.UTC))
	late := metav1.NewTime(time.Date(2027, 9, 1, 0, 0, 0, 0, time.UTC))
	c := certificateChildren()
	c.etcd.existing.(*kubernetesimalv1alpha1.Etcd).Status.CertificatesExpirationTime = &early
	c.controlPlane.existing.(*kubernetesimalv1alpha1.ControlPlane).Status.EtcdClientCertificateExpirationTime = &late

	t.Run("[CLUSTER-144] the earlier of the two while the Cluster object is not being deleted", func(t *testing.T) {
		var status kubernetesimalv1alpha1.ClusterStatus
		setStatus(&status, statusTestGeneration, c)
		if status.CertificatesExpirationTime == nil || !status.CertificatesExpirationTime.Equal(&early) {
			t.Errorf("got %v, want %v", status.CertificatesExpirationTime, early)
		}
	})
	t.Run("[CLUSTER-144] kept while the Cluster object is being deleted and the Etcd object is gone",
		func(t *testing.T) {
			status := kubernetesimalv1alpha1.ClusterStatus{CertificatesExpirationTime: early.DeepCopy()}
			deleted := certificateChildren()
			deleted.etcd = missing(etcdObject())
			deleted.controlPlane.existing.(*kubernetesimalv1alpha1.ControlPlane).Status.
				EtcdClientCertificateExpirationTime = &late
			deleted.deleting = true
			setStatus(&status, statusTestGeneration, deleted)
			if status.CertificatesExpirationTime == nil || !status.CertificatesExpirationTime.Equal(&early) {
				t.Errorf("got %v, want %v", status.CertificatesExpirationTime, early)
			}
		})
}
