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
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
)

// These tests claim the requirements of docs/specs/cluster/spec.md about creating the children of a Cluster object,
// CLUSTER-020 to CLUSTER-023.

// specOf returns a function that reads the spec of an object of this API as JSON values.
func specOf(ctx context.Context, namespace string, c child) func() (map[string]any, error) {
	return func() (map[string]any, error) {
		obj := &unstructured.Unstructured{}
		obj.SetGroupVersionKind(kubernetesimalv1alpha1.GroupVersion.WithKind(c.kind))
		if err := harness.K8sClient.Get(ctx, types.NamespacedName{Namespace: namespace, Name: c.name}, obj); err != nil {
			return nil, err
		}
		spec, _ := obj.Object["spec"].(map[string]any)
		return spec, nil
	}
}

// jsonValue returns a value as the JSON values of an unstructured object.
func jsonValue(value any) any {
	converted, err := runtime.DefaultUnstructuredConverter.ToUnstructured(&struct {
		Value any `json:"value"`
	}{value})
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
	return converted["value"]
}

// withoutKey returns a copy of a map without a key.
func withoutKey(m map[string]any, key string) map[string]any {
	copied := map[string]any{}
	for k, v := range m {
		if k != key {
			copied[k] = v
		}
	}
	return copied
}

// expectSpecsOfTheTable expects that every child of a Cluster object has, in its spec, exactly the fields of the table
// of CLUSTER-021 with the values that the table gives. The values are taken from the Cluster object as the API server
// stored it, with its defaults. spec.controlPlaneEndpoint of the ControlPlane object, which the operator writes for the
// control plane and not for the Cluster object, is left out of the comparison.
func expectSpecsOfTheTable(ctx context.Context, cluster *kubernetesimalv1alpha1.Cluster) {
	var stored kubernetesimalv1alpha1.Cluster
	ExpectWithOffset(1, harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(cluster), &stored)).To(Succeed())
	s := stored.Spec

	etcd := map[string]any{
		"version":   s.Etcd.Version,
		"replicas":  jsonValue(s.Etcd.Replicas),
		"bootImage": jsonValue(s.Etcd.BootImage),
	}
	if s.Etcd.DataDisk != nil {
		etcd["dataDisk"] = jsonValue(s.Etcd.DataDisk)
	}
	if s.Etcd.VirtualMachine != nil {
		etcd["virtualMachine"] = jsonValue(s.Etcd.VirtualMachine)
	}
	if s.Etcd.LoginPasswordSecretKeySelector != nil {
		etcd["loginPasswordSecretKeySelector"] = jsonValue(s.Etcd.LoginPasswordSecretKeySelector)
	}
	EventuallyWithOffset(1, specOf(ctx, cluster.Namespace, child{"Etcd", cluster.Name}), within, harness.Interval).
		Should(Equal(etcd), "the spec of the Etcd object")

	controlPlane := map[string]any{
		"version":  s.Version,
		"replicas": jsonValue(s.ControlPlane.Replicas),
		"etcdRef":  map[string]any{"name": cluster.Name},
		"network": map[string]any{
			"serviceCIDR": s.Network.ServiceCIDR,
			"podCIDR":     s.Network.PodCIDR,
			"plugin":      string(s.Network.Plugin),
		},
	}
	if s.ControlPlane.Encryption != nil {
		controlPlane["encryption"] = jsonValue(s.ControlPlane.Encryption)
	}
	EventuallyWithOffset(1, func() (map[string]any, error) {
		spec, err := specOf(ctx, cluster.Namespace, child{"ControlPlane", cluster.Name})()
		return withoutKey(spec, "controlPlaneEndpoint"), err
	}, within, harness.Interval).Should(Equal(controlPlane), "the spec of the ControlPlane object")

	for _, p := range s.NodePools {
		nodePool := map[string]any{
			"controlPlaneRef": map[string]any{"name": cluster.Name},
			"replicas":        jsonValue(p.Replicas),
			"bootImage":       jsonValue(p.BootImage),
		}
		c := child{"NodePool", cluster.Name + "-" + p.Name}
		EventuallyWithOffset(1, specOf(ctx, cluster.Namespace, c), within, harness.Interval).
			Should(Equal(nodePool), "the spec of the %s", c)
	}
}

var _ = Describe("The children of a Cluster object", func() {
	var (
		ctx       context.Context
		namespace string
	)

	BeforeEach(func() {
		ctx = context.Background()
		namespace = setUp(ctx)
	})

	It("[CLUSTER-020] all exist and are owned by the Cluster object within one minute, before any of them is ready",
		func() {
			cluster := newCluster(ctx, namespace, "first", withPools(pool("small", 1), pool("large", 2)))

			for _, c := range expectedChildren(cluster) {
				Eventually(ownedChild(ctx, cluster, c), within, harness.Interval).ShouldNot(BeNil(), "%s", c)
			}
			Expect(expectedChildren(cluster)).To(HaveLen(4))

			// The fakes do not make the etcd cluster ready in this test, and the other children wait for it, so none of
			// them is ready: the operator has not waited for one child before it created the next.
			etcd, err := child{"Etcd", cluster.Name}.get(ctx, namespace)
			Expect(err).NotTo(HaveOccurred())
			Expect(conditionTrue(etcd.(*kubernetesimalv1alpha1.Etcd).Status.Conditions,
				kubernetesimalv1alpha1.EtcdConditionTypeReady)).To(BeFalse())
		})

	It("[CLUSTER-020] [CLUSTER-021] have the fields of the table, and no other, when the Cluster object sets every "+
		"optional field", func() {
		cluster := newCluster(ctx, namespace, "full", func(c *kubernetesimalv1alpha1.Cluster) {
			c.Spec.Network.Plugin = kubernetesimalv1alpha1.NetworkPluginCilium
			c.Spec.Etcd.Replicas = ptr.To[int32](3)
			c.Spec.Etcd.DataDisk = &kubernetesimalv1alpha1.DataDisk{Size: resourceQuantity("4Gi")}
			c.Spec.Etcd.VirtualMachine = &kubernetesimalv1alpha1.VirtualMachine{
				CPUs: ptr.To[int32](2), Memory: ptr.To(resourceQuantity("3Gi")),
			}
			c.Spec.Etcd.LoginPasswordSecretKeySelector = &corev1.SecretKeySelector{
				LocalObjectReference: corev1.LocalObjectReference{Name: "login"},
				Key:                  "password",
			}
			c.Spec.ControlPlane.Replicas = ptr.To[int32](2)
			c.Spec.ControlPlane.Encryption = &kubernetesimalv1alpha1.ControlPlaneEncryption{
				RotationInterval:    &metav1.Duration{Duration: 720 * time.Hour},
				RotateKeysOlderThan: ptr.To(metav1.Date(2026, time.December, 31, 0, 0, 0, 0, time.UTC)),
			}
			c.Spec.NodePools = []kubernetesimalv1alpha1.ClusterNodePoolSpec{
				pool("workers", 2),
				{
					Name:     "claimed",
					Replicas: ptr.To[int32](0),
					BootImage: kubernetesimalv1alpha1.BootImage{
						PersistentVolumeClaim: &kubernetesimalv1alpha1.LocalPersistentVolumeClaimReference{Name: "node-image"},
					},
				},
			}
		})
		waitForChildren(ctx, cluster)
		expectSpecsOfTheTable(ctx, cluster)
	})

	It("[CLUSTER-021] have the defaults of the Cluster object, and no field that it does not set, when it sets no "+
		"optional field", func() {
		cluster := clusterObject(namespace, "minimal", func(c *kubernetesimalv1alpha1.Cluster) {
			c.Spec.Etcd.Replicas = nil
			c.Spec.ControlPlane.Replicas = nil
			c.Spec.NodePools = []kubernetesimalv1alpha1.ClusterNodePoolSpec{
				{Name: "workers", BootImage: containerDisk(nodeImage)},
			}
		})
		Expect(harness.K8sClient.Create(ctx, cluster)).To(Succeed())
		waitForChildren(ctx, cluster)
		expectSpecsOfTheTable(ctx, cluster)

		etcd, err := specOf(ctx, namespace, child{"Etcd", cluster.Name})()
		Expect(err).NotTo(HaveOccurred())
		Expect(etcd).To(HaveKeyWithValue("replicas", BeEquivalentTo(1)))
		Expect(etcd).NotTo(HaveKey("dataDisk"))
		Expect(etcd).NotTo(HaveKey("virtualMachine"))
		Expect(etcd).NotTo(HaveKey("loginPasswordSecretKeySelector"))

		controlPlane, err := specOf(ctx, namespace, child{"ControlPlane", cluster.Name})()
		Expect(err).NotTo(HaveOccurred())
		Expect(controlPlane).NotTo(HaveKey("encryption"))
	})

	It("[CLUSTER-020] [CLUSTER-021] exist for a Cluster object with no node pool", func() {
		cluster := newCluster(ctx, namespace, "bare", withPools())
		waitForChildren(ctx, cluster)
		expectSpecsOfTheTable(ctx, cluster)

		var pools kubernetesimalv1alpha1.NodePoolList
		Consistently(func() ([]kubernetesimalv1alpha1.NodePool, error) {
			err := harness.K8sClient.List(ctx, &pools, client.InNamespace(namespace))
			return pools.Items, err
		}, noProgressFor/2, harness.Interval).Should(BeEmpty())
	})

	It("[CLUSTER-020] [CLUSTER-021] exist for a pool whose NodePool object has a name of 40 characters", func() {
		name := strings.Repeat("c", 20)
		cluster := newCluster(ctx, namespace, name, withPools(pool(strings.Repeat("p", 19), 1)))
		Expect(expectedChildren(cluster)[2].name).To(HaveLen(40))

		waitForChildren(ctx, cluster)
		expectSpecsOfTheTable(ctx, cluster)
	})

	It("[CLUSTER-022] carry the name of the cluster in the Secrets and the Service of the layers, and the Cluster "+
		"object owns no Secret and no Service", func() {
		cluster := newCluster(ctx, namespace, "named")
		waitForChildren(ctx, cluster)

		for _, name := range []string{"named-kubeconfig", "named-ca"} {
			Eventually(func() error {
				return harness.K8sClient.Get(ctx, types.NamespacedName{Namespace: namespace, Name: name},
					&corev1.Secret{})
			}, within, harness.Interval).Should(Succeed(), "the Secret %s", name)
		}
		Eventually(func() error {
			return harness.K8sClient.Get(ctx, types.NamespacedName{Namespace: namespace, Name: "named-apiserver"},
				&corev1.Service{})
		}, within, harness.Interval).Should(Succeed(), "the Service named-apiserver")

		ownedByCluster := func(objects []metav1.Object) []string {
			var names []string
			for _, obj := range objects {
				for _, owner := range obj.GetOwnerReferences() {
					if owner.Kind == "Cluster" || owner.UID == cluster.UID {
						names = append(names, obj.GetName())
					}
				}
			}
			return names
		}
		Consistently(func() ([]string, error) {
			var secrets corev1.SecretList
			if err := harness.K8sClient.List(ctx, &secrets, client.InNamespace(namespace)); err != nil {
				return nil, err
			}
			var services corev1.ServiceList
			if err := harness.K8sClient.List(ctx, &services, client.InNamespace(namespace)); err != nil {
				return nil, err
			}
			var objects []metav1.Object
			for i := range secrets.Items {
				objects = append(objects, &secrets.Items[i])
			}
			for i := range services.Items {
				objects = append(objects, &services.Items[i])
			}
			return ownedByCluster(objects), nil
		}, noProgressFor/2, harness.Interval).Should(BeEmpty())
	})

	It("[CLUSTER-022] [CLUSTER-020] reach a ready etcd cluster and the Secrets and the Service of the control plane "+
		"with a name of 53 characters", func() {
		// The etcd layer has no limit on the name of an Etcd object, and names and labels objects after it. No test of
		// that layer uses a name as long as the 53 characters that a Cluster object allows (point 8 of "What this
		// draft found in the layers" of docs/specs/cluster/plan.md).
		name := strings.Repeat("a", 53)
		m := harness.NewMemberModel(ctx, namespace)
		cluster := newCluster(ctx, namespace, name, withPools())
		waitForChildren(ctx, cluster)

		obj, err := child{"Etcd", name}.get(ctx, namespace)
		Expect(err).NotTo(HaveOccurred())
		etcd := obj.(*kubernetesimalv1alpha1.Etcd)
		m.ServeEtcd(ctx, etcd)
		m.Drive(harness.AnyMember, harness.SettledAt(ctx, m, etcd, 1, "3.7.5"))
		Eventually(harness.ReconciledStatus(ctx, etcd), within, harness.Interval).
			Should(harness.HaveReady(metav1.ConditionTrue))

		for _, secret := range []string{name + "-kubeconfig", name + "-ca"} {
			Eventually(func() error {
				return harness.K8sClient.Get(ctx, types.NamespacedName{Namespace: namespace, Name: secret},
					&corev1.Secret{})
			}, within, harness.Interval).Should(Succeed(), "the Secret %s", secret)
		}
		service := name + "-apiserver"
		Expect(service).To(HaveLen(63))
		Eventually(func() error {
			return harness.K8sClient.Get(ctx, types.NamespacedName{Namespace: namespace, Name: service},
				&corev1.Service{})
		}, within, harness.Interval).Should(Succeed(), "the Service %s", service)
	})

	It("[CLUSTER-023] of two Cluster objects with the same name in different namespaces are each their own", func() {
		other := harness.NewNamespace(ctx)
		first := newCluster(ctx, namespace, "same")
		second := newCluster(ctx, other, "same")

		waitForChildren(ctx, first)
		waitForChildren(ctx, second)
		expectSpecsOfTheTable(ctx, first)
		expectSpecsOfTheTable(ctx, second)
		Consistently(clusterStatus(ctx, first), noProgressFor/2, harness.Interval).Should(haveNoNameConflict())
		Expect(clusterStatus(ctx, second)()).To(haveNoNameConflict())
	})

	It("[CLUSTER-023] of two Cluster objects with different names in one namespace are each their own", func() {
		first := newCluster(ctx, namespace, "alpha")
		second := newCluster(ctx, namespace, "beta", func(c *kubernetesimalv1alpha1.Cluster) {
			c.Spec.ControlPlane.Replicas = ptr.To[int32](2)
		})

		waitForChildren(ctx, first)
		waitForChildren(ctx, second)
		expectSpecsOfTheTable(ctx, first)
		expectSpecsOfTheTable(ctx, second)
		Consistently(clusterStatus(ctx, first), noProgressFor/2, harness.Interval).Should(haveNoNameConflict())
		Expect(clusterStatus(ctx, second)()).To(haveNoNameConflict())
	})
})
