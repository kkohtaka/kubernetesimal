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
	autoscalingv1 "k8s.io/api/autoscaling/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
)

// These tests claim the requirements of docs/specs/cluster/spec.md about direct changes and direct deletions of a
// child, CLUSTER-040, CLUSTER-041, and CLUSTER-060. A direct change is an update of the child under a field manager
// of its own, as kubectl edit makes it.

var _ = Describe("A child of a Cluster object that is changed directly", func() {
	var (
		ctx       context.Context
		namespace string
	)

	BeforeEach(func() {
		ctx = context.Background()
		namespace = setUp(ctx)
	})

	withDataDisk := func(c *kubernetesimalv1alpha1.Cluster) {
		c.Spec.Etcd.DataDisk = &kubernetesimalv1alpha1.DataDisk{Size: resourceQuantity("4Gi")}
	}
	withSize := func(c *kubernetesimalv1alpha1.Cluster) {
		c.Spec.Etcd.VirtualMachine = &kubernetesimalv1alpha1.VirtualMachine{
			CPUs: ptr.To[int32](2), Memory: ptr.To(resourceQuantity("3Gi")),
		}
	}
	withLogin := func(c *kubernetesimalv1alpha1.Cluster) {
		c.Spec.Etcd.LoginPasswordSecretKeySelector = loginPassword("login", "password")
	}
	withEncryption := func(c *kubernetesimalv1alpha1.Cluster) {
		c.Spec.ControlPlane.Encryption = &kubernetesimalv1alpha1.ControlPlaneEncryption{
			RotationInterval:    &metav1.Duration{Duration: 720 * time.Hour},
			RotateKeysOlderThan: ptr.To(metav1.Date(2026, time.December, 31, 0, 0, 0, 0, time.UTC)),
		}
	}
	controlPlaneOf := func(obj client.Object) *kubernetesimalv1alpha1.ControlPlane {
		return obj.(*kubernetesimalv1alpha1.ControlPlane)
	}
	etcdOf := func(obj client.Object) *kubernetesimalv1alpha1.Etcd { return obj.(*kubernetesimalv1alpha1.Etcd) }

	// Each entry changes one field of the table of CLUSTER-021 on one child, of a Cluster object that start changes.
	entries := []struct {
		field  string
		kind   string
		start  func(*kubernetesimalv1alpha1.Cluster)
		change func(client.Object)
	}{
		{"spec.version of the Etcd object", "Etcd", nil, func(o client.Object) {
			etcdOf(o).Spec.Version = ptr.To("3.7.4")
		}},
		{"spec.replicas of the Etcd object", "Etcd", nil, func(o client.Object) {
			etcdOf(o).Spec.Replicas = ptr.To[int32](3)
		}},
		{"spec.bootImage of the Etcd object", "Etcd", nil, func(o client.Object) {
			etcdOf(o).Spec.BootImage = ptr.To(claimedImage("etcd-image"))
		}},
		{"spec.dataDisk of the Etcd object, set while the Cluster object has none", "Etcd", nil, func(o client.Object) {
			etcdOf(o).Spec.DataDisk = &kubernetesimalv1alpha1.DataDisk{Size: resourceQuantity("4Gi")}
		}},
		{"spec.dataDisk of the Etcd object, changed", "Etcd", withDataDisk, func(o client.Object) {
			etcdOf(o).Spec.DataDisk = &kubernetesimalv1alpha1.DataDisk{Size: resourceQuantity("8Gi")}
		}},
		{"spec.dataDisk of the Etcd object, removed", "Etcd", withDataDisk, func(o client.Object) {
			etcdOf(o).Spec.DataDisk = nil
		}},
		{"spec.virtualMachine of the Etcd object, set while the Cluster object has none", "Etcd", nil,
			func(o client.Object) {
				etcdOf(o).Spec.VirtualMachine = &kubernetesimalv1alpha1.VirtualMachine{
					Memory: ptr.To(resourceQuantity("4Gi")),
				}
			}},
		{"spec.virtualMachine of the Etcd object, changed", "Etcd", withSize, func(o client.Object) {
			etcdOf(o).Spec.VirtualMachine = &kubernetesimalv1alpha1.VirtualMachine{
				CPUs: ptr.To[int32](1), Memory: ptr.To(resourceQuantity("3Gi")),
			}
		}},
		{"spec.virtualMachine of the Etcd object, removed", "Etcd", withSize, func(o client.Object) {
			etcdOf(o).Spec.VirtualMachine = nil
		}},
		{"spec.loginPasswordSecretKeySelector of the Etcd object, set while the Cluster object has none", "Etcd", nil,
			func(o client.Object) { etcdOf(o).Spec.LoginPasswordSecretKeySelector = loginPassword("mine", "key") }},
		{"spec.loginPasswordSecretKeySelector of the Etcd object, changed", "Etcd", withLogin, func(o client.Object) {
			etcdOf(o).Spec.LoginPasswordSecretKeySelector = loginPassword("mine", "key")
		}},
		{"spec.loginPasswordSecretKeySelector of the Etcd object, removed", "Etcd", withLogin, func(o client.Object) {
			etcdOf(o).Spec.LoginPasswordSecretKeySelector = nil
		}},
		{"spec.replicas of the ControlPlane object", "ControlPlane", nil, func(o client.Object) {
			o.(*kubernetesimalv1alpha1.ControlPlane).Spec.Replicas = ptr.To[int32](3)
		}},
		{"[CLUSTER-140] [CLUSTER-021] spec.encryption of the ControlPlane object, set while the Cluster object has none",
			"ControlPlane", nil, func(o client.Object) {
				controlPlaneOf(o).Spec.Encryption = &kubernetesimalv1alpha1.ControlPlaneEncryption{
					RotationInterval: &metav1.Duration{Duration: 168 * time.Hour},
				}
			}},
		{"[CLUSTER-140] [CLUSTER-021] spec.encryption.rotationInterval of the ControlPlane object, changed",
			"ControlPlane", withEncryption, func(o client.Object) {
				controlPlaneOf(o).Spec.Encryption.RotationInterval = &metav1.Duration{Duration: 8760 * time.Hour}
			}},
		{"[CLUSTER-140] [CLUSTER-021] spec.encryption.rotateKeysOlderThan of the ControlPlane object, changed",
			"ControlPlane", withEncryption, func(o client.Object) {
				controlPlaneOf(o).Spec.Encryption.RotateKeysOlderThan = ptr.To(metav1.Now())
			}},
		{"[CLUSTER-140] [CLUSTER-021] spec.encryption.rotateKeysOlderThan of the ControlPlane object, removed",
			"ControlPlane", withEncryption, func(o client.Object) {
				controlPlaneOf(o).Spec.Encryption.RotateKeysOlderThan = nil
			}},
		{"[CLUSTER-140] [CLUSTER-021] spec.encryption of the ControlPlane object, removed", "ControlPlane",
			withEncryption, func(o client.Object) { controlPlaneOf(o).Spec.Encryption = nil }},
		{"spec.replicas of a NodePool object", "NodePool", nil, func(o client.Object) {
			o.(*kubernetesimalv1alpha1.NodePool).Spec.Replicas = ptr.To[int32](5)
		}},
		{"spec.bootImage of a NodePool object", "NodePool", nil, func(o client.Object) {
			o.(*kubernetesimalv1alpha1.NodePool).Spec.BootImage = claimedImage("node-image")
		}},
	}

	for _, entry := range entries {
		It(fmt.Sprintf("[CLUSTER-040] is put back within one minute: %s", entry.field), func() {
			var changes []func(*kubernetesimalv1alpha1.Cluster)
			if entry.start != nil {
				changes = append(changes, entry.start)
			}
			cluster := newCluster(ctx, namespace, "direct", changes...)
			waitForChildren(ctx, cluster)
			expectSpecsOfTheTable(ctx, cluster)

			name := cluster.Name
			if entry.kind == "NodePool" {
				name = cluster.Name + "-workers"
			}
			c := child{entry.kind, name}
			changed := changeChild(ctx, namespace, c, entry.change)
			Expect(changed.GetGeneration()).To(BeNumerically(">", 1), "the direct change did not change the spec")

			expectSpecsOfTheTable(ctx, cluster)
			// The child that was put back is the same object.
			Expect(ownedChild(ctx, cluster, c)()).To(HaveField("ObjectMeta.UID", changed.GetUID()))
		})
	}

	It("[CLUSTER-040] is put back after kubectl scale of the Etcd object", func() {
		cluster := newCluster(ctx, namespace, "scaled")
		waitForChildren(ctx, cluster)
		expectSpecsOfTheTable(ctx, cluster)

		obj, err := child{"Etcd", cluster.Name}.get(ctx, namespace)
		Expect(err).NotTo(HaveOccurred())
		scale := &autoscalingv1.Scale{Spec: autoscalingv1.ScaleSpec{Replicas: 5}}
		Expect(harness.K8sClient.SubResource("scale").Update(ctx, obj, client.WithSubResourceBody(scale))).
			To(Succeed())
		// The answer to the write of the scale, not a read after it, shows that the write changed the spec: the
		// operator may have put the value back before any read.
		Expect(scale.Spec.Replicas).To(BeEquivalentTo(5))
		Expect(scale.ResourceVersion).NotTo(Equal(obj.GetResourceVersion()), "the write of the scale changed nothing")

		expectSpecsOfTheTable(ctx, cluster)
	})

	It("[CLUSTER-041] keeps the fields that the Cluster object does not set, through a direct change and a change "+
		"of the Cluster object", func() {
		cluster := newCluster(ctx, namespace, "kept")
		waitForChildren(ctx, cluster)
		waitForEndpoint(ctx, cluster)
		kubeconfig := harness.WaitForSecret(ctx, namespace, "kept-kubeconfig")

		other := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: "another-owner"}}
		Expect(harness.K8sClient.Create(ctx, other)).To(Succeed())
		otherOwner := metav1.OwnerReference{APIVersion: "v1", Kind: "ConfigMap", Name: other.Name, UID: other.UID}

		kept := map[string]client.Object{}
		for _, c := range expectedChildren(cluster) {
			kept[c.String()] = changeChild(ctx, namespace, c, func(o client.Object) {
				o.SetLabels(map[string]string{"user": "label"})
				o.SetAnnotations(map[string]string{"user": "annotation"})
				o.SetFinalizers(append(o.GetFinalizers(), holdFinalizer))
				o.SetOwnerReferences(append(o.GetOwnerReferences(), otherOwner))
			})
			DeferCleanup(func(obj client.Object) func() { return func() { releaseObject(ctx, obj) } }(kept[c.String()]))
		}
		var cp kubernetesimalv1alpha1.ControlPlane
		Expect(harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(cluster), &cp)).To(Succeed())
		endpoint := *cp.Spec.ControlPlaneEndpoint

		By("changing every child directly")
		changeChild(ctx, namespace, child{"ControlPlane", cluster.Name}, func(o client.Object) {
			o.(*kubernetesimalv1alpha1.ControlPlane).Spec.Replicas = ptr.To[int32](4)
		})
		changeChild(ctx, namespace, child{"Etcd", cluster.Name}, func(o client.Object) {
			etcdOf(o).Spec.DataDisk = &kubernetesimalv1alpha1.DataDisk{Size: resourceQuantity("4Gi")}
		})
		changeChild(ctx, namespace, child{"NodePool", "kept-workers"}, func(o client.Object) {
			o.(*kubernetesimalv1alpha1.NodePool).Spec.Replicas = ptr.To[int32](2)
		})
		expectSpecsOfTheTable(ctx, cluster)

		By("changing the Cluster object")
		changeCluster(ctx, cluster, func(c *kubernetesimalv1alpha1.Cluster) {
			c.Spec.Etcd.Replicas = ptr.To[int32](3)
			c.Spec.ControlPlane.Replicas = ptr.To[int32](2)
			c.Spec.NodePools[0].Replicas = ptr.To[int32](0)
		})
		expectSpecsOfTheTable(ctx, cluster)

		for _, c := range expectedChildren(cluster) {
			obj, err := c.get(ctx, namespace)
			Expect(err).NotTo(HaveOccurred())
			Expect(obj.GetLabels()).To(Equal(map[string]string{"user": "label"}), "%s", c)
			Expect(obj.GetAnnotations()).To(Equal(map[string]string{"user": "annotation"}), "%s", c)
			Expect(obj.GetFinalizers()).To(ContainElement(holdFinalizer), "%s", c)
			Expect(obj.GetOwnerReferences()).To(ContainElement(otherOwner), "%s", c)
			Expect(ownedBy(obj, cluster)).To(Succeed(), "%s", c)
		}
		Expect(harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(cluster), &cp)).To(Succeed())
		Expect(cp.Spec.ControlPlaneEndpoint).To(HaveValue(Equal(endpoint)))
		Expect(cp.Status.Conditions).NotTo(BeEmpty(), "the status of the ControlPlane object was lost")

		var after corev1.Secret
		Expect(harness.K8sClient.Get(ctx, types.NamespacedName{Namespace: namespace, Name: "kept-kubeconfig"},
			&after)).To(Succeed())
		Expect(after.Data).To(Equal(kubeconfig.Data))
	})
})

var _ = Describe("A node pool of a Cluster object that is deleted directly", func() {
	var (
		ctx       context.Context
		namespace string
	)

	BeforeEach(func() {
		ctx = context.Background()
		namespace = setUp(ctx)
	})

	It("[CLUSTER-060] is created again within one minute after the old NodePool object is gone", func() {
		cluster := newCluster(ctx, namespace, "recreated", withPools(pool("workers", 0), pool("other", 0)))
		waitForChildren(ctx, cluster)
		c := child{"NodePool", "recreated-workers"}
		others := settledIdentities(ctx, cluster)
		old := holdObject(ctx, namespace, c)

		Expect(harness.K8sClient.Delete(ctx, old)).To(Succeed())
		Consistently(func() (types.UID, error) {
			obj, err := c.get(ctx, namespace)
			if err != nil {
				return "", err
			}
			return obj.GetUID(), nil
		}, noProgressFor/2, harness.Interval).Should(Equal(old.GetUID()), "the old object went or was replaced")

		releaseObject(ctx, old)
		Eventually(func() (types.UID, error) {
			obj, err := ownedChild(ctx, cluster, c)()
			if err != nil {
				return "", err
			}
			return obj.GetUID(), nil
		}, within, harness.Interval).ShouldNot(Equal(old.GetUID()))
		expectSpecsOfTheTable(ctx, cluster)

		now, err := identities(ctx, cluster)()
		Expect(err).NotTo(HaveOccurred())
		for _, other := range []string{"Etcd recreated", "ControlPlane recreated", "NodePool recreated-other"} {
			Expect(now[other]).To(Equal(others[other]), "%s", other)
		}
	})
})
