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
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
)

// These functions build the children of a Cluster object as the table of CLUSTER-021 gives them: the fields of the
// table with their values, and no other field of the spec. A field that the Cluster object does not set is absent
// from the child. They set no owner reference, which the reconciler adds when it creates a child.

// NodePoolName returns the name of the NodePool object of the entry pool of spec.nodePools of the Cluster object
// cluster, <cluster>-<pool>.
func NodePoolName(cluster, pool string) string {
	return cluster + "-" + pool
}

// Etcd returns the Etcd object of a Cluster object.
func Etcd(cluster *kubernetesimalv1alpha1.Cluster) *kubernetesimalv1alpha1.Etcd {
	spec := cluster.Spec.Etcd.DeepCopy()
	etcd := &kubernetesimalv1alpha1.Etcd{
		ObjectMeta: childMeta(cluster, cluster.Name),
		Spec: kubernetesimalv1alpha1.EtcdSpec{
			Replicas:                       spec.Replicas,
			BootImage:                      &spec.BootImage,
			DataDisk:                       spec.DataDisk,
			VirtualMachine:                 spec.VirtualMachine,
			LoginPasswordSecretKeySelector: spec.LoginPasswordSecretKeySelector,
		},
	}
	// The schemas of both kinds require the version (CLUSTER-004, ETCD-199), so a version that the Cluster object
	// does not have stays absent from the child as well, which the API server then rejects. Only a Cluster object that
	// the API server has not accepted has none, as in the test of CLUSTER-011.
	if spec.Version != "" {
		etcd.Spec.Version = &spec.Version
	}
	return etcd
}

// ControlPlane returns the ControlPlane object of a Cluster object. Its spec.etcdRef names the Etcd object of the
// cluster. It has no spec.controlPlaneEndpoint, which the controller of control planes writes (CLUSTER-041).
func ControlPlane(cluster *kubernetesimalv1alpha1.Cluster) *kubernetesimalv1alpha1.ControlPlane {
	return &kubernetesimalv1alpha1.ControlPlane{
		ObjectMeta: childMeta(cluster, cluster.Name),
		Spec: kubernetesimalv1alpha1.ControlPlaneSpec{
			Version:  cluster.Spec.Version,
			Replicas: cluster.Spec.ControlPlane.DeepCopy().Replicas,
			EtcdRef:  kubernetesimalv1alpha1.LocalEtcdReference{Name: cluster.Name},
			Network: kubernetesimalv1alpha1.ControlPlaneNetworkSpec{
				ServiceCIDR: cluster.Spec.Network.ServiceCIDR,
				PodCIDR:     cluster.Spec.Network.PodCIDR,
				Plugin:      cluster.Spec.Network.Plugin,
			},
			Encryption: controlPlaneEncryption(cluster.Spec.ControlPlane.Encryption),
		},
	}
}

// controlPlaneEncryption returns spec.encryption of the ControlPlane object for spec.controlPlane.encryption of a
// Cluster object (CLUSTER-140). spec.encryption.rotateKeysOlderThan is cut to the second, which is all that a client
// of Go writes of a time: a fraction of a second that the Cluster object has would otherwise make the child differ
// from the table on every round, and the controller write it on every round (CLUSTER-031).
func controlPlaneEncryption(
	encryption *kubernetesimalv1alpha1.ControlPlaneEncryption,
) *kubernetesimalv1alpha1.ControlPlaneEncryption {
	if encryption == nil {
		return nil
	}
	encryption = encryption.DeepCopy()
	if encryption.RotateKeysOlderThan != nil {
		encryption.RotateKeysOlderThan = ptr.To(metav1.NewTime(encryption.RotateKeysOlderThan.Truncate(time.Second)))
	}
	return encryption
}

// NodePool returns the NodePool object of an entry of spec.nodePools of a Cluster object. Its spec.controlPlaneRef
// names the ControlPlane object of the cluster.
func NodePool(
	cluster *kubernetesimalv1alpha1.Cluster,
	pool *kubernetesimalv1alpha1.ClusterNodePoolSpec,
) *kubernetesimalv1alpha1.NodePool {
	spec := pool.DeepCopy()
	return &kubernetesimalv1alpha1.NodePool{
		ObjectMeta: childMeta(cluster, NodePoolName(cluster.Name, pool.Name)),
		Spec: kubernetesimalv1alpha1.NodePoolSpec{
			ControlPlaneRef: kubernetesimalv1alpha1.LocalControlPlaneReference{Name: cluster.Name},
			Replicas:        spec.Replicas,
			BootImage:       spec.BootImage,
		},
	}
}

// Children returns the children of a Cluster object, in the order Etcd, ControlPlane, and the entries of
// spec.nodePools.
func Children(cluster *kubernetesimalv1alpha1.Cluster) []client.Object {
	children := []client.Object{Etcd(cluster), ControlPlane(cluster)}
	for i := range cluster.Spec.NodePools {
		children = append(children, NodePool(cluster, &cluster.Spec.NodePools[i]))
	}
	return children
}

// childMeta returns the metadata of a child of a Cluster object: its name, in the namespace of the Cluster object.
func childMeta(cluster *kubernetesimalv1alpha1.Cluster, name string) metav1.ObjectMeta {
	return metav1.ObjectMeta{Namespace: cluster.Namespace, Name: name}
}
