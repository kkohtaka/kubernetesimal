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

package harness

import (
	"context"
	"encoding/pem"
	"errors"
	"fmt"
	"time"

	"github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
)

const (
	// Timeout is how long a test waits for the controllers. The longest wait in the controllers that these tests
	// pass through is the five seconds between two attempts to reach a machine or to probe a member.
	Timeout  = time.Minute
	Interval = 250 * time.Millisecond

	// BootImage is the name of the PersistentVolumeClaim that the Etcd objects of the tests name as their image.
	BootImage = "boot-image"

	// SetupCommand is the command that sets up etcd on the machine of a member, with the setup script on its standard
	// input.
	SetupCommand = "sudo bash -s"
	// LeaveScript is the leave script of etcdadm, which the operator still runs on a member that it removed.
	LeaveScript = "sudo /opt/bin/leave-cluster.sh"
	// EtcdConfigPath is where the setup script writes the configuration of etcd.
	EtcdConfigPath = "/etc/etcd/etcd.yaml"
)

// NewNamespace creates a namespace for one test. envtest runs no namespace controller, so namespaces are never
// removed, and every test gets its own.
func NewNamespace(ctx context.Context) string {
	namespace := corev1.Namespace{ObjectMeta: metav1.ObjectMeta{GenerateName: "test-"}}
	gomega.ExpectWithOffset(1, K8sClient.Create(ctx, &namespace)).To(gomega.Succeed())
	return namespace.Name
}

// NewEtcd creates an Etcd object of one member.
//
// The object is named after its namespace, so that no two tests use the same name. Two objects with one name in
// different namespaces must not affect each other, as ETCD-034 requires, and its test is where a shared name belongs.
//
// Each change is applied to the object before it is created.
func NewEtcd(
	ctx context.Context,
	namespace string,
	changes ...func(*kubernetesimalv1alpha1.Etcd),
) *kubernetesimalv1alpha1.Etcd {
	version, replicas := "3.5.1", int32(1)
	e := kubernetesimalv1alpha1.Etcd{
		ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: "etcd-" + namespace},
		Spec: kubernetesimalv1alpha1.EtcdSpec{
			Version:                       &version,
			Replicas:                      &replicas,
			ImagePersistentVolumeClaimRef: &kubernetesimalv1alpha1.LocalPersistentVolumeClaimReference{Name: BootImage},
		},
	}
	for _, change := range changes {
		change(&e)
	}
	gomega.ExpectWithOffset(1, K8sClient.Create(ctx, &e)).To(gomega.Succeed())
	return &e
}

// getNode returns the only EtcdNode of a namespace, once it names its Service and its virtual machine.
func getNode(ctx context.Context, namespace string) (*kubernetesimalv1alpha1.EtcdNode, error) {
	var nodes kubernetesimalv1alpha1.EtcdNodeList
	if err := K8sClient.List(ctx, &nodes, client.InNamespace(namespace)); err != nil {
		return nil, err
	}
	if len(nodes.Items) != 1 {
		return nil, fmt.Errorf("the namespace has %d EtcdNode objects", len(nodes.Items))
	}
	node := &nodes.Items[0]
	if node.Status.PeerServiceRef == nil || node.Status.VirtualMachineInstanceRef == nil {
		return nil, errors.New("the EtcdNode does not name its Service and its virtual machine yet")
	}
	return node, nil
}

// WaitForNode waits for the only EtcdNode of a namespace and returns it with the address of its Service, which is
// where the operator reaches its machine.
func WaitForNode(ctx context.Context, namespace string) (*kubernetesimalv1alpha1.EtcdNode, string) {
	var node *kubernetesimalv1alpha1.EtcdNode
	gomega.EventuallyWithOffset(1, func() (err error) {
		node, err = getNode(ctx, namespace)
		return err
	}, Timeout, Interval).Should(gomega.Succeed())

	var service corev1.Service
	gomega.ExpectWithOffset(1, K8sClient.Get(
		ctx,
		types.NamespacedName{Namespace: namespace, Name: node.Status.PeerServiceRef.Name},
		&service,
	)).To(gomega.Succeed())
	gomega.ExpectWithOffset(1, service.Spec.ClusterIP).NotTo(gomega.BeEmpty())
	return node, service.Spec.ClusterIP
}

// NodeStatus reads the status of one EtcdNode. It asks for the node by name, because the operator adds a second
// EtcdNode to a cluster once the cluster has been ready.
func NodeStatus(
	ctx context.Context,
	node *kubernetesimalv1alpha1.EtcdNode,
) func() (*kubernetesimalv1alpha1.EtcdNodeStatus, error) {
	return func() (*kubernetesimalv1alpha1.EtcdNodeStatus, error) {
		var current kubernetesimalv1alpha1.EtcdNode
		if err := K8sClient.Get(ctx, client.ObjectKeyFromObject(node), &current); err != nil {
			return nil, err
		}
		return &current.Status, nil
	}
}

func EtcdStatus(
	ctx context.Context,
	e *kubernetesimalv1alpha1.Etcd,
) func() (*kubernetesimalv1alpha1.EtcdStatus, error) {
	return func() (*kubernetesimalv1alpha1.EtcdStatus, error) {
		var current kubernetesimalv1alpha1.Etcd
		if err := K8sClient.Get(ctx, client.ObjectKeyFromObject(e), &current); err != nil {
			return nil, err
		}
		return &current.Status, nil
	}
}

// DerOf returns the first certificate of a PEM file in the form that a TLS configuration holds it.
func DerOf(certificate []byte) []byte {
	block, _ := pem.Decode(certificate)
	gomega.ExpectWithOffset(1, block).NotTo(gomega.BeNil())
	return block.Bytes
}

// Commands returns the commands of some calls, in order.
//
// The tests do not expect a script to run exactly once. The operator sometimes runs the start script a second time
// on a machine, when it reconciles an EtcdNode again before it sees that the first run was recorded in the status.
// Whether that is acceptable is a question for the tests of the requirements, not for the tests of the harness.
func Commands(calls []CommandCall) []string {
	var commands []string
	for _, call := range calls {
		commands = append(commands, call.Command)
	}
	return commands
}
