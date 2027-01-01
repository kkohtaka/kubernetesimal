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
	"fmt"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/util/retry"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
)

// These tests claim the requirements of docs/specs/cluster/spec.md about changing a cluster, CLUSTER-030 and
// CLUSTER-031, and the update part of CLUSTER-120.

// claimedImage is a boot image from a PersistentVolumeClaim.
func claimedImage(name string) kubernetesimalv1alpha1.BootImage {
	return kubernetesimalv1alpha1.BootImage{
		PersistentVolumeClaim: &kubernetesimalv1alpha1.LocalPersistentVolumeClaimReference{Name: name},
	}
}

// loginPassword returns a selector of a key of a Secret.
func loginPassword(name, key string) *corev1.SecretKeySelector {
	return &corev1.SecretKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: name}, Key: key}
}

var _ = Describe("A change of a Cluster object", func() {
	var (
		ctx       context.Context
		namespace string
	)

	BeforeEach(func() {
		ctx = context.Background()
		namespace = setUp(ctx)
	})

	withEncryption := func(c *kubernetesimalv1alpha1.Cluster) {
		c.Spec.ControlPlane.Encryption = &kubernetesimalv1alpha1.ControlPlaneEncryption{
			RotationInterval:    &metav1.Duration{Duration: 720 * time.Hour},
			RotateKeysOlderThan: ptr.To(metav1.Date(2026, time.December, 31, 0, 0, 0, 0, time.UTC)),
		}
	}

	// Each entry starts from the Cluster object of clusterObject, with an optional field set by start, and changes
	// one field of the table of CLUSTER-021.
	entries := []struct {
		field  string
		start  func(*kubernetesimalv1alpha1.Cluster)
		change func(*kubernetesimalv1alpha1.Cluster)
	}{
		{"spec.etcd.version", nil, func(c *kubernetesimalv1alpha1.Cluster) { c.Spec.Etcd.Version = "3.7.4" }},
		{"spec.etcd.replicas", nil, func(c *kubernetesimalv1alpha1.Cluster) { c.Spec.Etcd.Replicas = ptr.To[int32](3) }},
		{"spec.etcd.bootImage", nil, func(c *kubernetesimalv1alpha1.Cluster) {
			c.Spec.Etcd.BootImage = claimedImage("etcd-image")
		}},
		{"spec.etcd.dataDisk, set", nil, func(c *kubernetesimalv1alpha1.Cluster) {
			c.Spec.Etcd.DataDisk = &kubernetesimalv1alpha1.DataDisk{Size: resourceQuantity("4Gi")}
		}},
		{"spec.etcd.dataDisk, changed", func(c *kubernetesimalv1alpha1.Cluster) {
			c.Spec.Etcd.DataDisk = &kubernetesimalv1alpha1.DataDisk{Size: resourceQuantity("4Gi")}
		}, func(c *kubernetesimalv1alpha1.Cluster) {
			c.Spec.Etcd.DataDisk = &kubernetesimalv1alpha1.DataDisk{
				Size: resourceQuantity("8Gi"), StorageClassName: ptr.To("fast"),
			}
		}},
		{"spec.etcd.dataDisk, removed", func(c *kubernetesimalv1alpha1.Cluster) {
			c.Spec.Etcd.DataDisk = &kubernetesimalv1alpha1.DataDisk{Size: resourceQuantity("4Gi")}
		}, func(c *kubernetesimalv1alpha1.Cluster) { c.Spec.Etcd.DataDisk = nil }},
		{"spec.etcd.virtualMachine, set", nil, func(c *kubernetesimalv1alpha1.Cluster) {
			c.Spec.Etcd.VirtualMachine = &kubernetesimalv1alpha1.VirtualMachine{Memory: ptr.To(resourceQuantity("3Gi"))}
		}},
		{"spec.etcd.virtualMachine, changed", func(c *kubernetesimalv1alpha1.Cluster) {
			c.Spec.Etcd.VirtualMachine = &kubernetesimalv1alpha1.VirtualMachine{Memory: ptr.To(resourceQuantity("3Gi"))}
		}, func(c *kubernetesimalv1alpha1.Cluster) {
			c.Spec.Etcd.VirtualMachine = &kubernetesimalv1alpha1.VirtualMachine{
				CPUs: ptr.To[int32](2), Memory: ptr.To(resourceQuantity("4Gi")),
			}
		}},
		{"spec.etcd.virtualMachine, removed", func(c *kubernetesimalv1alpha1.Cluster) {
			c.Spec.Etcd.VirtualMachine = &kubernetesimalv1alpha1.VirtualMachine{CPUs: ptr.To[int32](2)}
		}, func(c *kubernetesimalv1alpha1.Cluster) { c.Spec.Etcd.VirtualMachine = nil }},
		{"spec.etcd.loginPasswordSecretKeySelector, set", nil, func(c *kubernetesimalv1alpha1.Cluster) {
			c.Spec.Etcd.LoginPasswordSecretKeySelector = loginPassword("login", "password")
		}},
		{"spec.etcd.loginPasswordSecretKeySelector, changed", func(c *kubernetesimalv1alpha1.Cluster) {
			c.Spec.Etcd.LoginPasswordSecretKeySelector = loginPassword("login", "password")
		}, func(c *kubernetesimalv1alpha1.Cluster) {
			c.Spec.Etcd.LoginPasswordSecretKeySelector = loginPassword("other", "secret")
		}},
		{"spec.etcd.loginPasswordSecretKeySelector, removed", func(c *kubernetesimalv1alpha1.Cluster) {
			c.Spec.Etcd.LoginPasswordSecretKeySelector = loginPassword("login", "password")
		}, func(c *kubernetesimalv1alpha1.Cluster) { c.Spec.Etcd.LoginPasswordSecretKeySelector = nil }},
		{"spec.controlPlane.replicas", nil, func(c *kubernetesimalv1alpha1.Cluster) {
			c.Spec.ControlPlane.Replicas = ptr.To[int32](3)
		}},
		{"[CLUSTER-140] [CLUSTER-021] spec.controlPlane.encryption, set", nil, func(c *kubernetesimalv1alpha1.Cluster) {
			c.Spec.ControlPlane.Encryption = &kubernetesimalv1alpha1.ControlPlaneEncryption{}
		}},
		{"[CLUSTER-140] [CLUSTER-021] spec.controlPlane.encryption, changed", withEncryption, func(c *kubernetesimalv1alpha1.Cluster) {
			c.Spec.ControlPlane.Encryption = &kubernetesimalv1alpha1.ControlPlaneEncryption{
				RotationInterval:    &metav1.Duration{Duration: 168 * time.Hour},
				RotateKeysOlderThan: ptr.To(metav1.Date(2027, time.January, 1, 12, 0, 0, 0, time.UTC)),
			}
		}},
		{"[CLUSTER-140] [CLUSTER-021] spec.controlPlane.encryption.rotateKeysOlderThan, removed", withEncryption,
			func(c *kubernetesimalv1alpha1.Cluster) { c.Spec.ControlPlane.Encryption.RotateKeysOlderThan = nil }},
		{"[CLUSTER-140] [CLUSTER-021] spec.controlPlane.encryption, removed", withEncryption, func(c *kubernetesimalv1alpha1.Cluster) {
			c.Spec.ControlPlane.Encryption = nil
		}},
		{"replicas of an entry of spec.nodePools", nil, func(c *kubernetesimalv1alpha1.Cluster) {
			c.Spec.NodePools[0].Replicas = ptr.To[int32](0)
		}},
		{"bootImage of an entry of spec.nodePools", nil, func(c *kubernetesimalv1alpha1.Cluster) {
			c.Spec.NodePools[0].BootImage = claimedImage("node-image")
		}},
	}

	for _, entry := range entries {
		It(fmt.Sprintf("[CLUSTER-030] reaches the child within one minute: %s", entry.field), func() {
			changes := []func(*kubernetesimalv1alpha1.Cluster){withPools(pool("workers", 1), pool("other", 0))}
			if entry.start != nil {
				changes = append(changes, entry.start)
			}
			cluster := newCluster(ctx, namespace, "changed", changes...)
			waitForChildren(ctx, cluster)
			expectSpecsOfTheTable(ctx, cluster)

			changeCluster(ctx, cluster, entry.change)
			expectSpecsOfTheTable(ctx, cluster)
		})
	}

	It("[CLUSTER-030] reaches every child when several fields change at once", func() {
		cluster := newCluster(ctx, namespace, "several")
		waitForChildren(ctx, cluster)
		expectSpecsOfTheTable(ctx, cluster)

		changeCluster(ctx, cluster, func(c *kubernetesimalv1alpha1.Cluster) {
			c.Spec.Etcd.Replicas = ptr.To[int32](3)
			c.Spec.Etcd.DataDisk = &kubernetesimalv1alpha1.DataDisk{Size: resourceQuantity("2Gi")}
			c.Spec.ControlPlane.Replicas = ptr.To[int32](2)
			c.Spec.NodePools[0].Replicas = ptr.To[int32](3)
		})
		expectSpecsOfTheTable(ctx, cluster)
	})

	It("[CLUSTER-120] reaches a child whose writes fail once they go through, and the other children meanwhile",
		func() {
			cluster := newCluster(ctx, namespace, "retried")
			waitForChildren(ctx, cluster)
			expectSpecsOfTheTable(ctx, cluster)

			harness.Writes.Fail(namespace, "NodePool")
			changeCluster(ctx, cluster, func(c *kubernetesimalv1alpha1.Cluster) {
				c.Spec.Etcd.Replicas = ptr.To[int32](3)
				c.Spec.NodePools[0].Replicas = ptr.To[int32](4)
			})
			Eventually(specOf(ctx, namespace, child{"Etcd", cluster.Name}), within, harness.Interval).
				Should(HaveKeyWithValue("replicas", BeEquivalentTo(3)))
			Eventually(func() int { return harness.Writes.Attempts(namespace, "NodePool") }, within, harness.Interval).
				Should(BeNumerically(">=", 2), "the operator did not try again")
			time.Sleep(failingFor)
			Expect(specOf(ctx, namespace, child{"NodePool", "retried-workers"})()).
				To(HaveKeyWithValue("replicas", BeEquivalentTo(1)))

			harness.Writes.Reset()
			Eventually(specOf(ctx, namespace, child{"NodePool", "retried-workers"}), within+retryDelayCap,
				harness.Interval).Should(HaveKeyWithValue("replicas", BeEquivalentTo(4)))
			expectSpecsOfTheTable(ctx, cluster)
		})
})

var _ = Describe("A Cluster object that does not change", Serial, func() {
	var (
		ctx       context.Context
		namespace string
	)

	BeforeEach(func() {
		ctx = context.Background()
		namespace = setUp(ctx)
	})

	It("[CLUSTER-031] changes no child when the same manifest is applied again, also across a restart", func() {
		cluster := newCluster(ctx, namespace, "same", withPools(pool("a", 1), pool("b", 0)))
		waitForChildren(ctx, cluster)
		waitForEndpoint(ctx, cluster)
		before := settledIdentities(ctx, cluster)
		writes, err := clusterWrites(ctx, cluster)()
		Expect(err).NotTo(HaveOccurred())

		// The same spec again, as kubectl apply of the same manifest with a new label does.
		changeCluster(ctx, cluster, func(c *kubernetesimalv1alpha1.Cluster) {
			c.Labels = map[string]string{"applied": "again"}
			c.Spec = clusterObject(namespace, "same", withPools(pool("a", 1), pool("b", 0))).Spec
		})
		// A restart makes the controller look at every Cluster object again.
		harness.RestartManager()

		Consistently(identities(ctx, cluster), noProgressFor, harness.Interval).Should(Equal(before))
		Expect(clusterWrites(ctx, cluster)()).To(Equal(writes))
	})

	It("[CLUSTER-031] [CLUSTER-140] changes no child when the encryption settings are in another form than the "+
		"one that the operator writes, also across a restart", func() {
		cluster := newCluster(ctx, namespace, "forms", withPools(pool("a", 1)))
		// A duration without minutes and seconds, and a time with a fraction of a second and an offset. The operator
		// writes them as 2160h0m0s and in UTC, to the second, as every client of Go does.
		patch := []byte(`{"spec":{"controlPlane":{"encryption":{"rotationInterval":"2160h",` +
			`"rotateKeysOlderThan":"2026-12-31T09:00:00.5+09:00"}}}}`)
		Expect(harness.K8sClient.Patch(ctx, cluster, client.RawPatch(types.MergePatchType, patch))).To(Succeed())
		Eventually(specOf(ctx, namespace, child{"ControlPlane", cluster.Name}), within, harness.Interval).
			Should(HaveKeyWithValue("encryption", map[string]any{
				"rotationInterval":    "2160h0m0s",
				"rotateKeysOlderThan": "2026-12-31T00:00:00Z",
			}))
		waitForChildren(ctx, cluster)
		waitForEndpoint(ctx, cluster)
		before := settledIdentities(ctx, cluster)
		writes, err := clusterWrites(ctx, cluster)()
		Expect(err).NotTo(HaveOccurred())

		harness.RestartManager()

		Consistently(identities(ctx, cluster), noProgressFor, harness.Interval).Should(Equal(before))
		Expect(clusterWrites(ctx, cluster)()).To(Equal(writes))
	})

	It("leads to no write when the status of a child changes, and its rounds come to rest", func() {
		// The count of rounds is shared by every Cluster object of the suite, and a Cluster object of another test
		// that waits for a name conflict to go is looked at again every 30 seconds. The test runs alone, so it
		// deletes the Cluster objects of the other tests, and waits until no round is made.
		var others kubernetesimalv1alpha1.ClusterList
		Expect(harness.K8sClient.List(ctx, &others)).To(Succeed())
		for i := range others.Items {
			Expect(client.IgnoreNotFound(harness.K8sClient.Delete(ctx, &others.Items[i]))).To(Succeed())
		}
		cluster := newCluster(ctx, namespace, "quiet")
		waitForChildren(ctx, cluster)
		waitForEndpoint(ctx, cluster)
		settledIdentities(ctx, cluster)
		writes, err := clusterWrites(ctx, cluster)()
		Expect(err).NotTo(HaveOccurred())
		rounds := quietRounds()
		version, err := resourceVersionOf(ctx, cluster)()
		Expect(err).NotTo(HaveOccurred())

		// Conditions of a type that no controller writes, so that each write changes the status.
		for i := range 5 {
			Expect(retry.RetryOnConflict(retry.DefaultRetry, func() error {
				obj, err := child{"NodePool", "quiet-workers"}.get(ctx, namespace)
				if err != nil {
					return err
				}
				pool := obj.(*kubernetesimalv1alpha1.NodePool)
				meta.SetStatusCondition(&pool.Status.Conditions, metav1.Condition{
					Type: "TestStatusChange", Status: metav1.ConditionTrue, Reason: "Test",
					Message: fmt.Sprintf("change %d", i), ObservedGeneration: pool.Generation,
				})
				return harness.K8sClient.Status().Update(ctx, pool, client.FieldOwner("test"))
			})).To(Succeed())
			time.Sleep(time.Second)
		}

		// The conditions of a Cluster object follow the status of its children (CLUSTER-075), so a change of the status
		// of a child starts a round. The round changes nothing here, so it writes nothing, and the rounds come to rest.
		Eventually(clusterRounds, within, harness.Interval).Should(BeNumerically(">", rounds),
			"the status of a child starts a round")
		quietRounds()
		Expect(clusterWrites(ctx, cluster)()).To(Equal(writes))
		Expect(resourceVersionOf(ctx, cluster)()).To(Equal(version), "a round that changes nothing wrote the Cluster object")
	})
})
