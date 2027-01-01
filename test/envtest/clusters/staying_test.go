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

package clusters

import (
	"context"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
)

// These tests claim the requirements of docs/specs/cluster/spec.md about staying in operation, CLUSTER-120 to
// CLUSTER-122, for the creation of the children.

// failingFor is how long a test keeps the writes of a child failing. It is short, so that the backoff of the
// operator, which doubles with every failure, stays well below the bound in which a test waits for the child after.
const failingFor = 4 * time.Second

// settledIdentities waits until the identity of every child of a Cluster object has stayed the same for a while, and
// returns it. The layers write the spec of their own objects once after they are created, such as
// spec.controlPlaneEndpoint of a ControlPlane object (CP-051), which changes its generation. That write waits for the
// Secrets of the control plane, which can take longer than the quiet time below on a busy machine, so it is waited
// for first.
func settledIdentities(ctx context.Context, cluster *kubernetesimalv1alpha1.Cluster) map[string]identity {
	waitForEndpoint(ctx, cluster)
	var last map[string]identity
	stableSince := time.Now()
	EventuallyWithOffset(1, func() (time.Duration, error) {
		current, err := identities(ctx, cluster)()
		if err != nil {
			return 0, err
		}
		if !equalIdentities(current, last) {
			last, stableSince = current, time.Now()
		}
		return time.Since(stableSince), nil
	}, 2*within, harness.Interval).Should(BeNumerically(">=", 5*time.Second))
	return last
}

func equalIdentities(a, b map[string]identity) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

// waitForEndpoint waits until the ControlPlane object of a Cluster object has spec.controlPlaneEndpoint, which the
// operator writes once after it is created.
func waitForEndpoint(ctx context.Context, cluster *kubernetesimalv1alpha1.Cluster) {
	EventuallyWithOffset(1, func() (*kubernetesimalv1alpha1.APIEndpoint, error) {
		var cp kubernetesimalv1alpha1.ControlPlane
		err := harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(cluster), &cp)
		return cp.Spec.ControlPlaneEndpoint, err
	}, within, harness.Interval).ShouldNot(BeNil())
}

var _ = Describe("A Cluster object whose children the operator cannot write", func() {
	var (
		ctx       context.Context
		namespace string
	)

	BeforeEach(func() {
		ctx = context.Background()
		namespace = setUp(ctx)
	})

	It("[CLUSTER-120] gets a node pool that cannot be created once it can, and its other children and another "+
		"Cluster object meanwhile", func() {
		other := harness.NewNamespace(ctx)
		harness.Writes.FailNamed(namespace, "NodePool", func(name string) bool { return name == "retried-a" })
		cluster := newCluster(ctx, namespace, "retried", withPools(pool("a", 0), pool("b", 0)))
		elsewhere := newCluster(ctx, other, "elsewhere")

		for _, c := range []child{{"Etcd", "retried"}, {"ControlPlane", "retried"}, {"NodePool", "retried-b"}} {
			Eventually(ownedChild(ctx, cluster, c), within, harness.Interval).ShouldNot(BeNil(), "%s", c)
		}
		waitForChildren(ctx, elsewhere)
		Eventually(func() int { return harness.Writes.Attempts(namespace, "NodePool") }, within, harness.Interval).
			Should(BeNumerically(">=", 2), "the operator did not try again")
		time.Sleep(failingFor)
		Expect(exists(ctx, namespace, child{"NodePool", "retried-a"})()).To(BeFalse())

		harness.Writes.Reset()
		Eventually(ownedChild(ctx, cluster, child{"NodePool", "retried-a"}), within+retryDelayCap, harness.Interval).
			ShouldNot(BeNil())
		waitForChildren(ctx, cluster)
	})

	It("[CLUSTER-120] gets an Etcd object that cannot be created once it can, and another Cluster object meanwhile",
		func() {
			other := harness.NewNamespace(ctx)
			harness.Writes.Fail(namespace, "Etcd")
			cluster := newCluster(ctx, namespace, "retried")
			elsewhere := newCluster(ctx, other, "elsewhere")

			waitForChildren(ctx, elsewhere)
			Eventually(func() int { return harness.Writes.Attempts(namespace, "Etcd") }, within, harness.Interval).
				Should(BeNumerically(">=", 2), "the operator did not try again")
			time.Sleep(failingFor)
			Expect(exists(ctx, namespace, child{"Etcd", "retried"})()).To(BeFalse())

			harness.Writes.Reset()
			Eventually(ownedChild(ctx, cluster, child{"Etcd", "retried"}), within+retryDelayCap, harness.Interval).
				ShouldNot(BeNil())
			waitForChildren(ctx, cluster)
		})

	It("[CLUSTER-120] gets a ControlPlane object that cannot be created once it can", func() {
		harness.Writes.Fail(namespace, "ControlPlane")
		cluster := newCluster(ctx, namespace, "retried")

		Eventually(ownedChild(ctx, cluster, child{"Etcd", "retried"}), within, harness.Interval).ShouldNot(BeNil())
		Eventually(func() int { return harness.Writes.Attempts(namespace, "ControlPlane") }, within,
			harness.Interval).Should(BeNumerically(">=", 2), "the operator did not try again")
		time.Sleep(failingFor)

		harness.Writes.Reset()
		Eventually(ownedChild(ctx, cluster, child{"ControlPlane", "retried"}), within+retryDelayCap,
			harness.Interval).ShouldNot(BeNil())
		waitForChildren(ctx, cluster)
	})
})

var _ = Describe("The children of a Cluster object across a restart of the operator", Serial, func() {
	var (
		ctx       context.Context
		namespace string
	)

	BeforeEach(func() {
		ctx = context.Background()
		namespace = setUp(ctx)
	})

	It("[CLUSTER-121] are not created again, changed, or deleted while the operator is stopped, and after it "+
		"starts again", func() {
		cluster := newCluster(ctx, namespace, "restarted", withPools(pool("a", 0), pool("b", 1)))
		waitForChildren(ctx, cluster)
		waitForEndpoint(ctx, cluster)
		before := settledIdentities(ctx, cluster)

		harness.StopManager()
		stopped := true
		DeferCleanup(func() {
			if stopped {
				harness.StartManager()
			}
		})
		Consistently(identities(ctx, cluster), noProgressFor/2, harness.Interval).Should(Equal(before))

		harness.StartManager()
		stopped = false
		Consistently(identities(ctx, cluster), noProgressFor, harness.Interval).Should(Equal(before))

		harness.RestartManager()
		Consistently(identities(ctx, cluster), noProgressFor, harness.Interval).Should(Equal(before))
	})
})

var _ = Describe("A Cluster object whose children do not come", func() {
	var (
		ctx       context.Context
		namespace string
	)

	BeforeEach(func() {
		ctx = context.Background()
		namespace = setUp(ctx)
	})

	It("[CLUSTER-122] does not hold up another Cluster object, nor objects of the layers that no Cluster object owns",
		func() {
			other := harness.NewNamespace(ctx)
			harness.Writes.FailNamed(namespace, "Etcd", func(name string) bool { return name == "stuck" })
			stuck := newCluster(ctx, namespace, "stuck")
			conflicted := foreignChild(ctx, namespace, child{"Etcd", "conflicted"})
			held := newCluster(ctx, namespace, "conflicted")

			free := newCluster(ctx, other, "free")
			alone := &kubernetesimalv1alpha1.ControlPlane{}
			alone.Namespace, alone.Name = other, "alone"
			alone.Spec = kubernetesimalv1alpha1.ControlPlaneSpec{
				Version:  "v1.37.0",
				Replicas: ptr.To[int32](1),
				EtcdRef:  kubernetesimalv1alpha1.LocalEtcdReference{Name: "alone"},
				Network: kubernetesimalv1alpha1.ControlPlaneNetworkSpec{
					ServiceCIDR: "10.112.48.0/20",
					PodCIDR:     "10.246.0.0/16",
					Plugin:      kubernetesimalv1alpha1.NetworkPluginNone,
				},
			}
			Expect(harness.K8sClient.Create(ctx, alone)).To(Succeed())

			waitForChildren(ctx, free)
			// The controller of control planes writes the endpoint of a ControlPlane object that no Cluster object owns.
			Eventually(func() (*kubernetesimalv1alpha1.APIEndpoint, error) {
				var cp kubernetesimalv1alpha1.ControlPlane
				err := harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(alone), &cp)
				return cp.Spec.ControlPlaneEndpoint, err
			}, within, harness.Interval).ShouldNot(BeNil())
			// The controller of etcd clusters creates the Service of an Etcd object that no Cluster object owns.
			harness.GetClusterAddress(ctx, conflicted.(*kubernetesimalv1alpha1.Etcd))

			// Neither of the Cluster objects that are held up has got further meanwhile.
			Expect(exists(ctx, namespace, child{"Etcd", stuck.Name})()).To(BeFalse())
			Expect(exists(ctx, namespace, child{"ControlPlane", held.Name})()).To(BeFalse())
			Eventually(clusterStatus(ctx, held), within, harness.Interval).
				Should(haveNameConflict(metav1.ConditionTrue, Not(BeEmpty())))
		})
})
