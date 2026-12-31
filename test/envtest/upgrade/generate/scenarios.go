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

// Package generate writes the stored objects of a release, which the tests of the package upgrade load: it builds
// clusters with the controllers of the checkout that it runs in and the fakes of the harness, and writes what the
// API servers then store.
//
// It is meant to run in a checkout of the previous release, not in this one: test/envtest/upgrade/generate.sh copies
// it there and runs it once for each scenario. See test/envtest/upgrade/README.md. Without the environment variable
// that the script sets, the test does nothing, so that go test ./... passes over it.
//
// It uses only what the harness of the previous release has as well, so that it compiles there. Build is exported
// for the tests of the package upgrade, which build the same scenarios with the operator of their checkout.
package generate

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	kubevirtv1 "kubevirt.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
	"github.com/kkohtaka/kubernetesimal/test/envtest/nodepools/nptest"
)

// The scenarios. Each is one cluster in a namespace of its name: with a Cluster object or with the layers alone, and
// with every optional field of the specification that a user sets, or with none of them (UPG-012). Fields that the
// operator writes, such as spec.controlPlaneEndpoint of a ControlPlane object, are left to the operator in both.
const (
	ClusterNone = "cluster-none"
	ClusterAll  = "cluster-all"
	LayersNone  = "layers-none"
	LayersAll   = "layers-all"

	// The scenarios of a cluster in the middle of a change (UPG-045), each built as LayersNone and then changed:
	// ScaleUp while a member of etcd and a node are being added, RollingUpdate while the members and the nodes are
	// being replaced by a change of their boot images, and Deletion while the NodePool object is being deleted and the
	// drain of its node is blocked.
	ScaleUp       = "scale-up"
	RollingUpdate = "rolling-update"
	Deletion      = "deletion"
	// ScaleDown is LayersNone with three members of etcd while etcd is being scaled down to one member, with the
	// removal of the first member from the cluster failing (UPG-045).
	ScaleDown = "scale-down"
	// LongCertificates is a cluster whose leaf certificates of the etcd layer are valid for longer than the validity
	// of a release (UPG-043): three members of etcd and a control plane, built with longCertificateValidity.
	LongCertificates = "long-certificates"
	// ShortCertificates is the cluster of LongCertificates built with shortCertificateValidity, so that its leaf
	// certificates of the etcd layer have expired by the time the tests load them: they became due while no
	// operator acted (UPG-043).
	ShortCertificates = "short-certificates"
)

const (
	kubernetesVersion = "v1.37.0"
	etcdVersion       = "3.7.5"
	podCIDR           = "10.244.0.0/16"

	// etcdImage and nodeImage are the containerDisks of the scenarios, pinned by digest as the schema requires.
	etcdImage = "quay.io/containerdisks/ubuntu:26.04@sha256:" +
		"9218bebaff7846a2453ff0d897e0b2b9c36568289dbfaa284b920cacee814e5a"
	nodeImage = "registry.example:5000/kubernetesimal/node-image:v1.37.0@sha256:" +
		"d16d4ab825ef604cb42b0d7e7a1af926ce7ac779ff7715958169eaa6284d1a69"

	// NewEtcdImage and NewNodeImage are the containerDisks that RollingUpdate changes the boot images to.
	NewEtcdImage = "quay.io/containerdisks/ubuntu:26.04@sha256:" +
		"5d1e0f1c2e7a3a44c8c7c4b8f0f6a9d2b3c4d5e6f708192a3b4c5d6e7f809112"
	NewNodeImage = "registry.example:5000/kubernetesimal/node-image:v1.37.0@sha256:" +
		"7a6b5c4d3e2f1a0b9c8d7e6f5a4b3c2d1e0f9a8b7c6d5e4f3a2b1c0d9e8f7a61"

	// BlockedPod is the Pod of kube-system on the node of Deletion whose eviction a PodDisruptionBudget refuses, so
	// that the drain of the node is blocked (NP-042).
	BlockedPod = "blocked"

	// longCertificateValidity is the validity of the leaf certificates of the etcd layer in LongCertificates.
	longCertificateValidity = 2 * 365 * 24 * time.Hour
	// shortCertificateValidity is the validity of the leaf certificates of the etcd layer in ShortCertificates, long
	// enough that the previous release replaces none of them while the scenario is built.
	shortCertificateValidity = 10 * time.Minute

	// etcdImageClaim and nodeImageClaim are the PersistentVolumeClaims that the scenarios with every field name as
	// boot images.
	etcdImageClaim = "etcd-image"
	nodeImageClaim = "node-image"

	// loginSecret holds the password of the login user of the members in the scenarios with every field.
	loginSecret = "etcd-login"

	// settleWithin is how long a scenario waits for its cluster to become ready.
	settleWithin = 5 * time.Minute
)

// builds are the functions that build the scenarios, by their names.
var builds = map[string]func(context.Context, string){
	ClusterNone: buildClusterNone,
	ClusterAll:  buildClusterAll,
	LayersNone:  buildLayersNone,
	LayersAll:   buildLayersAll,

	ScaleUp:          buildScaleUp,
	RollingUpdate:    buildRollingUpdate,
	Deletion:         buildDeletion,
	ScaleDown:        buildScaleDown,
	LongCertificates: buildLongCertificates,

	ShortCertificates: buildShortCertificates,
}

// Scenarios returns the names of the scenarios.
func Scenarios() []string {
	return []string{
		ClusterNone, ClusterAll, LayersNone, LayersAll, ScaleUp, RollingUpdate, Deletion, ScaleDown, LongCertificates,
		ShortCertificates,
	}
}

// Build builds a scenario with the controllers that the operator of the harness runs, in the namespace of the name of
// the scenario, which has to exist, and returns once every layer of its cluster is ready. The tests of the package
// upgrade build a scenario with the operator of their checkout this way, to see what that operator writes for it.
func Build(ctx context.Context, scenario string) {
	build, ok := builds[scenario]
	gomega.Expect(ok).To(gomega.BeTrue(), "unknown scenario %q", scenario)
	build(ctx, scenario)
}

func containerDisk(image string) kubernetesimalv1alpha1.BootImage {
	return kubernetesimalv1alpha1.BootImage{ContainerDisk: &kubernetesimalv1alpha1.ContainerDiskSource{Image: image}}
}

func claimImage(name string) kubernetesimalv1alpha1.BootImage {
	return kubernetesimalv1alpha1.BootImage{
		PersistentVolumeClaim: &kubernetesimalv1alpha1.LocalPersistentVolumeClaimReference{Name: name},
	}
}

// newClaim creates a PersistentVolumeClaim that a boot image names.
func newClaim(ctx context.Context, namespace, name string) {
	gomega.Expect(harness.K8sClient.Create(ctx, &corev1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name},
		Spec: corev1.PersistentVolumeClaimSpec{
			AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadOnlyMany},
			Resources: corev1.VolumeResourceRequirements{
				Requests: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("10Gi")},
			},
		},
	})).To(gomega.Succeed())
}

// newLoginSecret creates the Secret with the password of the login user of the members.
func newLoginSecret(ctx context.Context, namespace string) *corev1.SecretKeySelector {
	gomega.Expect(harness.K8sClient.Create(ctx, &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: loginSecret},
		StringData: map[string]string{"password": "a password of the scenario"},
	})).To(gomega.Succeed())
	return &corev1.SecretKeySelector{
		LocalObjectReference: corev1.LocalObjectReference{Name: loginSecret},
		Key:                  "password",
	}
}

func dataDisk() *kubernetesimalv1alpha1.DataDisk {
	return &kubernetesimalv1alpha1.DataDisk{Size: resource.MustParse("2Gi"), StorageClassName: ptr.To("standard")}
}

// buildClusterNone builds a Cluster object with the fields that the schema requires and nothing else: no node pool.
func buildClusterNone(ctx context.Context, namespace string) {
	m := harness.NewMemberModel(ctx, namespace)
	cluster := &kubernetesimalv1alpha1.Cluster{
		ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: "none"},
		Spec: kubernetesimalv1alpha1.ClusterSpec{
			Version: kubernetesVersion,
			Network: kubernetesimalv1alpha1.ClusterNetworkSpec{
				ServiceCIDR: harness.WorkloadServiceCIDR,
				PodCIDR:     podCIDR,
				Plugin:      kubernetesimalv1alpha1.NetworkPluginNone,
			},
			Etcd: kubernetesimalv1alpha1.ClusterEtcdSpec{Version: etcdVersion, BootImage: containerDisk(etcdImage)},
		},
	}
	gomega.Expect(harness.K8sClient.Create(ctx, cluster)).To(gomega.Succeed())
	harness.WorkloadClusters.Serve(namespace, cluster.Name)
	settle(ctx, m, namespace, cluster.Name, cluster.Name, nil)
	// Without a node no Pod of an add-on runs, so the cluster is available and not ready.
	waitForCluster(ctx, cluster, kubernetesimalv1alpha1.ClusterConditionTypeAvailable)
}

// buildClusterAll builds a Cluster object with every optional field set: three members of etcd with a data disk and
// a login password, two replicas of the control plane, and two node pools, one from a containerDisk and one from a
// PersistentVolumeClaim.
func buildClusterAll(ctx context.Context, namespace string) {
	newClaim(ctx, namespace, nodeImageClaim)
	login := newLoginSecret(ctx, namespace)
	m := harness.NewMemberModel(ctx, namespace)
	cluster := &kubernetesimalv1alpha1.Cluster{
		ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: "all"},
		Spec: kubernetesimalv1alpha1.ClusterSpec{
			Version: kubernetesVersion,
			Network: kubernetesimalv1alpha1.ClusterNetworkSpec{
				ServiceCIDR: harness.WorkloadServiceCIDR,
				PodCIDR:     podCIDR,
				Plugin:      kubernetesimalv1alpha1.NetworkPluginNone,
			},
			Etcd: kubernetesimalv1alpha1.ClusterEtcdSpec{
				Version:                        etcdVersion,
				Replicas:                       ptr.To[int32](3),
				BootImage:                      containerDisk(etcdImage),
				DataDisk:                       dataDisk(),
				LoginPasswordSecretKeySelector: login,
			},
			ControlPlane: kubernetesimalv1alpha1.ClusterControlPlaneSpec{Replicas: ptr.To[int32](2)},
			NodePools: []kubernetesimalv1alpha1.ClusterNodePoolSpec{
				{Name: "workers", Replicas: ptr.To[int32](2), BootImage: containerDisk(nodeImage)},
				{Name: "claimed", Replicas: ptr.To[int32](1), BootImage: claimImage(nodeImageClaim)},
			},
		},
	}
	gomega.Expect(harness.K8sClient.Create(ctx, cluster)).To(gomega.Succeed())
	harness.WorkloadClusters.Serve(namespace, cluster.Name)
	settle(ctx, m, namespace, cluster.Name, cluster.Name, []string{"all-workers", "all-claimed"})
	waitForCluster(ctx, cluster, kubernetesimalv1alpha1.ClusterConditionTypeReady)
}

// buildLayersNone builds an Etcd, a ControlPlane, and a NodePool object without a Cluster object, each with the fields
// that the schema requires and nothing else.
func buildLayersNone(ctx context.Context, namespace string) {
	m := harness.NewMemberModel(ctx, namespace)
	gomega.Expect(harness.K8sClient.Create(ctx, &kubernetesimalv1alpha1.Etcd{
		ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: "etcd"},
		Spec: kubernetesimalv1alpha1.EtcdSpec{
			Version:   ptr.To(etcdVersion),
			BootImage: ptr.To(containerDisk(etcdImage)),
		},
	})).To(gomega.Succeed())
	gomega.Expect(harness.K8sClient.Create(ctx, controlPlane(namespace, nil))).To(gomega.Succeed())
	harness.WorkloadClusters.Serve(namespace, "cp")
	gomega.Expect(harness.K8sClient.Create(ctx, &kubernetesimalv1alpha1.NodePool{
		ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: "workers"},
		Spec: kubernetesimalv1alpha1.NodePoolSpec{
			ControlPlaneRef: kubernetesimalv1alpha1.LocalControlPlaneReference{Name: "cp"},
			BootImage:       containerDisk(nodeImage),
		},
	})).To(gomega.Succeed())
	settle(ctx, m, namespace, "etcd", "cp", []string{"workers"})
}

// buildLayersAll builds an Etcd, a ControlPlane, and a NodePool object without a Cluster object, each with every
// optional field that a user sets.
func buildLayersAll(ctx context.Context, namespace string) {
	newClaim(ctx, namespace, etcdImageClaim)
	newClaim(ctx, namespace, nodeImageClaim)
	login := newLoginSecret(ctx, namespace)
	m := harness.NewMemberModel(ctx, namespace)
	gomega.Expect(harness.K8sClient.Create(ctx, &kubernetesimalv1alpha1.Etcd{
		ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: "etcd"},
		Spec: kubernetesimalv1alpha1.EtcdSpec{
			Version:                        ptr.To(etcdVersion),
			Replicas:                       ptr.To[int32](1),
			BootImage:                      ptr.To(claimImage(etcdImageClaim)),
			LoginPasswordSecretKeySelector: login,
			DataDisk:                       dataDisk(),
		},
	})).To(gomega.Succeed())
	gomega.Expect(harness.K8sClient.Create(ctx, controlPlane(namespace, ptr.To[int32](2)))).To(gomega.Succeed())
	harness.WorkloadClusters.Serve(namespace, "cp")
	gomega.Expect(harness.K8sClient.Create(ctx, &kubernetesimalv1alpha1.NodePool{
		ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: "workers"},
		Spec: kubernetesimalv1alpha1.NodePoolSpec{
			ControlPlaneRef: kubernetesimalv1alpha1.LocalControlPlaneReference{Name: "cp"},
			Replicas:        ptr.To[int32](2),
			BootImage:       claimImage(nodeImageClaim),
		},
	})).To(gomega.Succeed())
	settle(ctx, m, namespace, "etcd", "cp", []string{"workers"})
}

// buildScaleUp builds LayersNone, and then scales etcd from one member to three and the node pool from one node to two
// while the virtual machines of the namespace do not start, so that a member and a node are being added.
func buildScaleUp(ctx context.Context, namespace string) {
	buildLayersNone(ctx, namespace)
	harness.KubeVirt.Hold(namespace)
	var e kubernetesimalv1alpha1.Etcd
	gomega.Expect(harness.K8sClient.Get(ctx, types.NamespacedName{Namespace: namespace, Name: "etcd"}, &e)).
		To(gomega.Succeed())
	harness.ChangeEtcd(ctx, &e, func(e *kubernetesimalv1alpha1.Etcd) { e.Spec.Replicas = ptr.To[int32](3) })
	pool := &kubernetesimalv1alpha1.NodePool{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: "workers"}}
	harness.Change(ctx, harness.K8sClient, pool, func() { pool.Spec.Replicas = ptr.To[int32](2) })
	waitForVirtualMachines(ctx, namespace, 4)
}

// buildRollingUpdate builds LayersNone, and then changes the boot images of etcd and of the node pool while the
// virtual machines of the namespace do not start, so that the first new member and the first new node are being
// added.
func buildRollingUpdate(ctx context.Context, namespace string) {
	buildLayersNone(ctx, namespace)
	harness.KubeVirt.Hold(namespace)
	var e kubernetesimalv1alpha1.Etcd
	gomega.Expect(harness.K8sClient.Get(ctx, types.NamespacedName{Namespace: namespace, Name: "etcd"}, &e)).
		To(gomega.Succeed())
	harness.ChangeEtcd(ctx, &e, func(e *kubernetesimalv1alpha1.Etcd) {
		e.Spec.BootImage = ptr.To(containerDisk(NewEtcdImage))
	})
	pool := &kubernetesimalv1alpha1.NodePool{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: "workers"}}
	harness.Change(ctx, harness.K8sClient, pool, func() { pool.Spec.BootImage = containerDisk(NewNodeImage) })
	waitForVirtualMachines(ctx, namespace, 4)
}

// buildDeletion builds LayersNone, puts a Pod on its node whose eviction a PodDisruptionBudget refuses, and deletes
// the NodePool object, so that the node pool is being deleted and the drain of its node waits (NP-042, NP-113).
func buildDeletion(ctx context.Context, namespace string) {
	buildLayersNone(ctx, namespace)
	pool := &kubernetesimalv1alpha1.NodePool{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: "workers"}}
	gomega.Expect(harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(pool), pool)).To(gomega.Succeed())
	nodes, err := nptest.MachineNames(ctx, pool)()
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	gomega.Expect(nodes).To(gomega.HaveLen(1))
	nptest.PodOn(ctx, "kube-system", BlockedPod, nodes[0], nptest.Labeled(BlockedPod))
	nptest.BlockEvictions(ctx, "kube-system", BlockedPod, BlockedPod)

	gomega.Expect(harness.K8sClient.Delete(ctx, pool)).To(gomega.Succeed())
	ginkgo.By("waiting until the eviction of the Pod on the node is refused")
	gomega.Eventually(func() (bool, error) {
		var node corev1.Node
		if err := harness.WorkloadClusters.Admin().Get(ctx, types.NamespacedName{Name: nodes[0]}, &node); err != nil {
			return false, err
		}
		return node.Spec.Unschedulable, nil
	}, settleWithin, harness.Interval).Should(gomega.BeTrue(), "the node is not cordoned")
}

// buildScaleDown builds LayersNone with three members of etcd, and then scales etcd down to one member while the
// removal of a member from the etcd cluster fails, so that the first member is being removed.
func buildScaleDown(ctx context.Context, namespace string) {
	m := harness.NewMemberModel(ctx, namespace)
	gomega.Expect(harness.K8sClient.Create(ctx, &kubernetesimalv1alpha1.Etcd{
		ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: "etcd"},
		Spec: kubernetesimalv1alpha1.EtcdSpec{
			Version:   ptr.To(etcdVersion),
			Replicas:  ptr.To[int32](3),
			BootImage: ptr.To(containerDisk(etcdImage)),
		},
	})).To(gomega.Succeed())
	gomega.Expect(harness.K8sClient.Create(ctx, controlPlane(namespace, nil))).To(gomega.Succeed())
	harness.WorkloadClusters.Serve(namespace, "cp")
	gomega.Expect(harness.K8sClient.Create(ctx, &kubernetesimalv1alpha1.NodePool{
		ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: "workers"},
		Spec: kubernetesimalv1alpha1.NodePoolSpec{
			ControlPlaneRef: kubernetesimalv1alpha1.LocalControlPlaneReference{Name: "cp"},
			BootImage:       containerDisk(nodeImage),
		},
	})).To(gomega.Succeed())
	settle(ctx, m, namespace, "etcd", "cp", []string{"workers"})

	harness.EtcdCluster.AnswerMemberRemove(func(string, uint64) error {
		return errors.New("the removal of the member is held")
	})
	var e kubernetesimalv1alpha1.Etcd
	gomega.Expect(harness.K8sClient.Get(ctx, types.NamespacedName{Namespace: namespace, Name: "etcd"}, &e)).
		To(gomega.Succeed())
	harness.ChangeEtcd(ctx, &e, func(e *kubernetesimalv1alpha1.Etcd) { e.Spec.Replicas = ptr.To[int32](1) })
	ginkgo.By("waiting until a member is being removed")
	gomega.Eventually(func() (int, error) {
		var nodes kubernetesimalv1alpha1.EtcdNodeList
		if err := harness.K8sClient.List(ctx, &nodes, client.InNamespace(namespace)); err != nil {
			return 0, err
		}
		deleting := 0
		for _, node := range nodes.Items {
			if node.DeletionTimestamp != nil {
				deleting++
			}
		}
		return deleting, nil
	}, settleWithin, harness.Interval).Should(gomega.Equal(1), "no member is being removed")
}

// buildLongCertificates builds three members of etcd and a control plane without a node pool, with an operator that
// gives the leaf certificates of the etcd layer a validity of longCertificateValidity.
func buildLongCertificates(ctx context.Context, namespace string) {
	buildCertificates(ctx, namespace, longCertificateValidity)
}

// buildShortCertificates builds the cluster of buildLongCertificates with shortCertificateValidity.
func buildShortCertificates(ctx context.Context, namespace string) {
	buildCertificates(ctx, namespace, shortCertificateValidity)
}

// buildCertificates builds three members of etcd and a control plane without a node pool, with an operator that gives
// the leaf certificates of the etcd layer a validity.
func buildCertificates(ctx context.Context, namespace string, validity time.Duration) {
	harness.RestartManagerWithValidity(validity)
	m := harness.NewMemberModel(ctx, namespace)
	gomega.Expect(harness.K8sClient.Create(ctx, &kubernetesimalv1alpha1.Etcd{
		ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: "etcd"},
		Spec: kubernetesimalv1alpha1.EtcdSpec{
			Version:   ptr.To(etcdVersion),
			Replicas:  ptr.To[int32](3),
			BootImage: ptr.To(containerDisk(etcdImage)),
		},
	})).To(gomega.Succeed())
	gomega.Expect(harness.K8sClient.Create(ctx, controlPlane(namespace, nil))).To(gomega.Succeed())
	harness.WorkloadClusters.Serve(namespace, "cp")
	settle(ctx, m, namespace, "etcd", "cp", nil)
}

// waitForVirtualMachines waits until a namespace has a number of VirtualMachineInstance objects.
func waitForVirtualMachines(ctx context.Context, namespace string, count int) {
	ginkgo.By(fmt.Sprintf("waiting for %d virtual machines", count))
	gomega.Eventually(func() (int, error) {
		var vmis kubevirtv1.VirtualMachineInstanceList
		err := harness.K8sClient.List(ctx, &vmis, client.InNamespace(namespace))
		return len(vmis.Items), err
	}, settleWithin, harness.Interval).Should(gomega.Equal(count))
}

// controlPlane returns the ControlPlane object "cp" of the scenarios without a Cluster object.
func controlPlane(namespace string, replicas *int32) *kubernetesimalv1alpha1.ControlPlane {
	return &kubernetesimalv1alpha1.ControlPlane{
		ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: "cp"},
		Spec: kubernetesimalv1alpha1.ControlPlaneSpec{
			Version:  kubernetesVersion,
			Replicas: replicas,
			EtcdRef:  kubernetesimalv1alpha1.LocalEtcdReference{Name: "etcd"},
			Network: kubernetesimalv1alpha1.ControlPlaneNetworkSpec{
				ServiceCIDR: harness.WorkloadServiceCIDR,
				PodCIDR:     podCIDR,
				Plugin:      kubernetesimalv1alpha1.NetworkPluginNone,
			},
		},
	}
}

// settle plays the parts of the cluster that envtest does not run until every layer is ready: the members of etcd,
// the API server, the nodes of the pools, and the Pods of the add-ons on them.
func settle(ctx context.Context, m *harness.MemberModel, namespace, etcdName, cpName string, pools []string) {
	ginkgo.By("making etcd ready")
	var e kubernetesimalv1alpha1.Etcd
	gomega.Eventually(func() error {
		return harness.K8sClient.Get(ctx, types.NamespacedName{Namespace: namespace, Name: etcdName}, &e)
	}, settleWithin, harness.Interval).Should(gomega.Succeed())
	m.ServeEtcd(ctx, &e)
	m.Drive(harness.AnyMember, harness.SettledAt(ctx, m, &e, int(*e.Spec.Replicas), e.Spec.VersionOrDefault()))
	gomega.Eventually(harness.ReconciledStatus(ctx, &e), settleWithin, harness.Interval).
		Should(harness.HaveReady(metav1.ConditionTrue))
	removeReconcileAnnotation(ctx, &e)

	ginkgo.By("making the API server answer")
	answerAPIServer(ctx, namespace, cpName)
	rollOutControlPlane(ctx, namespace, cpName)
	gomega.Eventually(controlPlaneCondition(ctx, namespace, cpName, kubernetesimalv1alpha1.ControlPlaneConditionTypeAvailable),
		settleWithin, harness.Interval).Should(gomega.Equal(metav1.ConditionTrue))

	ginkgo.By("making the nodes and the add-ons ready")
	var nodes []string
	for _, name := range pools {
		var pool kubernetesimalv1alpha1.NodePool
		gomega.Expect(harness.K8sClient.Get(ctx, types.NamespacedName{Namespace: namespace, Name: name}, &pool)).
			To(gomega.Succeed())
		var names []string
		gomega.Eventually(func() ([]string, error) {
			var err error
			names, err = nptest.MachineNames(ctx, &pool)()
			return names, err
		}, settleWithin, harness.Interval).Should(gomega.HaveLen(int(*pool.Spec.Replicas)))
		nodes = append(nodes, names...)
	}
	for _, node := range nodes {
		nptest.MarkNode(ctx, node, true)
		runningPod(ctx, "kube-proxy-"+node, node, "kube-proxy",
			podLabels(ctx, &appsv1.DaemonSet{ObjectMeta: metav1.ObjectMeta{Name: "kube-proxy"}}))
		runningPod(ctx, "konnectivity-agent-"+node, node, "konnectivity-agent",
			podLabels(ctx, &appsv1.DaemonSet{ObjectMeta: metav1.ObjectMeta{Name: "konnectivity-agent"}}))
	}
	if len(nodes) > 0 {
		runningPod(ctx, "coredns-"+nodes[0], nodes[0], "coredns",
			podLabels(ctx, &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: "coredns"}}))
	}
	for _, name := range pools {
		gomega.Eventually(nodePoolCondition(ctx, namespace, name, kubernetesimalv1alpha1.NodePoolConditionTypeReady),
			settleWithin, harness.Interval).Should(gomega.Equal(metav1.ConditionTrue))
	}
	if len(nodes) > 0 {
		gomega.Eventually(controlPlaneCondition(ctx, namespace, cpName,
			kubernetesimalv1alpha1.ControlPlaneConditionTypeAddonsReady),
			settleWithin, harness.Interval).Should(gomega.Equal(metav1.ConditionTrue))
	}
}

// removeReconcileAnnotation removes the annotation with which harness.ReconciledStatus asks for a reconciliation, so
// that the stored object has only what a user and the operator wrote.
func removeReconcileAnnotation(ctx context.Context, e *kubernetesimalv1alpha1.Etcd) {
	gomega.Expect(harness.K8sClient.Patch(ctx, e, client.RawPatch(types.MergePatchType,
		[]byte(`{"metadata":{"annotations":{"test.kubernetesimal.kkohtaka.org/reconcile":null}}}`)))).To(gomega.Succeed())
}

// waitForCluster waits until a condition of a Cluster object is True for its generation.
func waitForCluster(ctx context.Context, cluster *kubernetesimalv1alpha1.Cluster, conditionType string) {
	gomega.Eventually(func() (metav1.ConditionStatus, error) {
		var current kubernetesimalv1alpha1.Cluster
		if err := harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(cluster), &current); err != nil {
			return "", err
		}
		c := meta.FindStatusCondition(current.Status.Conditions, conditionType)
		if c == nil || c.ObservedGeneration != current.Generation {
			return "", nil
		}
		return c.Status, nil
	}, settleWithin, harness.Interval).Should(gomega.Equal(metav1.ConditionTrue))
}

func controlPlaneCondition(
	ctx context.Context, namespace, name, conditionType string,
) func() (metav1.ConditionStatus, error) {
	return func() (metav1.ConditionStatus, error) {
		var cp kubernetesimalv1alpha1.ControlPlane
		if err := harness.K8sClient.Get(ctx, types.NamespacedName{Namespace: namespace, Name: name}, &cp); err != nil {
			return "", err
		}
		if c := meta.FindStatusCondition(cp.Status.Conditions, conditionType); c != nil {
			return c.Status, nil
		}
		return "", nil
	}
}

func nodePoolCondition(
	ctx context.Context, namespace, name, conditionType string,
) func() (metav1.ConditionStatus, error) {
	return func() (metav1.ConditionStatus, error) {
		var pool kubernetesimalv1alpha1.NodePool
		if err := harness.K8sClient.Get(ctx, types.NamespacedName{Namespace: namespace, Name: name}, &pool); err != nil {
			return "", err
		}
		if c := meta.FindStatusCondition(pool.Status.Conditions, conditionType); c != nil {
			return c.Status, nil
		}
		return "", nil
	}
}

// answering holds the URLs of the API servers that answer.
var answering = struct {
	sync.Mutex
	servers map[string]bool
}{servers: map[string]bool{}}

// answerAPIServer makes the API server of a control plane present its serving certificate and answer that it is
// ready, with kubernetesVersion.
func answerAPIServer(ctx context.Context, namespace, name string) {
	server := fmt.Sprintf("https://%s-apiserver.%s.svc:6443", name, namespace)
	secret := harness.WaitForSecret(ctx, namespace, name+"-apiserver-tls")
	certificate, err := tls.X509KeyPair(secret.Data[corev1.TLSCertKey], secret.Data[corev1.TLSPrivateKeyKey])
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	harness.APIServers.Present(server, certificate)
	answering.Lock()
	answering.servers[server] = true
	answering.Unlock()
	harness.APIServers.AnswerReady(func(server string) bool {
		answering.Lock()
		defer answering.Unlock()
		return answering.servers[server]
	})
	harness.APIServers.AnswerVersion(func(server string) (string, error) {
		answering.Lock()
		defer answering.Unlock()
		if answering.servers[server] {
			return kubernetesVersion, nil
		}
		return harness.NoVersion(server)
	})
}

// rollOutControlPlane plays the management cluster for the Deployments of the three components of a control plane,
// which envtest does not run: each reports that its replicas are of its Pod template and ready. The operator of this
// checkout writes status.version of the ControlPlane object only then (CP-061), and the nodes of a pool wait for it
// (NP-140), so that no node pool becomes ready without it. Only the status of the Deployments changes, not their
// generation or Pod template, which the record compares. The operator of the previous release counts these replicas in
// status.readyReplicas of the ControlPlane object, so objects that generate.sh stores after this change have the
// replicas of the control plane ready, where the objects stored before have none ready.
func rollOutControlPlane(ctx context.Context, namespace, name string) {
	for _, component := range []string{"apiserver", "controller-manager", "scheduler"} {
		gomega.Eventually(func() error {
			var deployment appsv1.Deployment
			if err := harness.K8sClient.Get(ctx, types.NamespacedName{
				Namespace: namespace, Name: name + "-" + component,
			}, &deployment); err != nil {
				return err
			}
			replicas := ptr.Deref(deployment.Spec.Replicas, 1)
			deployment.Status = appsv1.DeploymentStatus{
				ObservedGeneration: deployment.Generation,
				Replicas:           replicas,
				UpdatedReplicas:    replicas,
				ReadyReplicas:      replicas,
				AvailableReplicas:  replicas,
			}
			return harness.K8sClient.Status().Update(ctx, &deployment)
		}, settleWithin, harness.Interval).Should(gomega.Succeed())
	}
}

// podLabels returns the labels of the Pods of a DaemonSet or a Deployment of kube-system of the workload cluster,
// once the control plane has written it.
func podLabels(ctx context.Context, obj client.Object) map[string]string {
	obj.SetNamespace("kube-system")
	var labels map[string]string
	gomega.Eventually(func() (map[string]string, error) {
		if err := harness.WorkloadClusters.Admin().Get(ctx, client.ObjectKeyFromObject(obj), obj); err != nil {
			return nil, err
		}
		switch o := obj.(type) {
		case *appsv1.DaemonSet:
			labels = o.Spec.Template.Labels
		case *appsv1.Deployment:
			labels = o.Spec.Template.Labels
		}
		return labels, nil
	}, settleWithin, harness.Interval).ShouldNot(gomega.BeEmpty())
	return labels
}

// runningPod creates a Pod of kube-system on a node, ready and running, as the controllers, the scheduler, and the
// kubelet of the workload cluster would.
func runningPod(ctx context.Context, name, node, container string, labels map[string]string) {
	workload := harness.WorkloadClusters.Admin()
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Namespace: "kube-system", Name: name, Labels: labels},
		Spec: corev1.PodSpec{
			NodeName:   node,
			Containers: []corev1.Container{{Name: container, Image: "registry.k8s.io/pause:3.10"}},
		},
	}
	gomega.Expect(workload.Create(ctx, pod)).To(gomega.Succeed())
	gomega.Eventually(func() error {
		if err := workload.Get(ctx, client.ObjectKeyFromObject(pod), pod); err != nil {
			return err
		}
		pod.Status = corev1.PodStatus{
			Phase:      corev1.PodRunning,
			Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}},
			ContainerStatuses: []corev1.ContainerStatus{{
				Name: container, Image: pod.Spec.Containers[0].Image, Ready: true,
				State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{StartedAt: metav1.Now()}},
			}},
		}
		return workload.Status().Update(ctx, pod)
	}, harness.Timeout, harness.Interval).Should(gomega.Succeed())
}
