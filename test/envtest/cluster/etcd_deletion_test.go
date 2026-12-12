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

package cluster

import (
	"context"
	"errors"
	"time"

	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	kubevirtv1 "kubevirt.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	"github.com/kkohtaka/kubernetesimal/etcdclient"
	"github.com/kkohtaka/kubernetesimal/ssh"
)

// These tests claim the requirements of docs/specs/etcd/spec.md that step 10 of its plan is about: deleting an Etcd
// object deletes what belongs to it, and the object is gone only after its virtual machines are (ETCD-070), and the
// deletion does not depend on the members (ETCD-071).

const (
	// holdFinalizer is a finalizer that a test puts on a virtual machine, so that the machine stays until the test
	// lets it go. KubeVirt also keeps a machine for a while after it is deleted, until it has stopped.
	holdFinalizer = "test.kubernetesimal.kkohtaka.org/hold"

	// operatorHadFinished is how long a test lets the operator work on a deletion while the virtual machines stay.
	// The operator used to finish the deletion of an Etcd object about 30 seconds after it started, without waiting
	// for the machines.
	operatorHadFinished = 45 * time.Second
)

// changeVirtualMachines applies a change to every VirtualMachineInstance of a namespace, and writes the ones that
// change says it changed.
func changeVirtualMachines(
	ctx context.Context,
	namespace string,
	change func(*kubevirtv1.VirtualMachineInstance) bool,
) error {
	vmis, err := harness.VirtualMachines(ctx, namespace)
	if err != nil {
		return err
	}
	for i := range vmis {
		if !change(&vmis[i]) {
			continue
		}
		if err := harness.K8sClient.Update(ctx, &vmis[i]); err != nil && !apierrors.IsNotFound(err) {
			return err
		}
	}
	return nil
}

var _ = Describe("Deleting an etcd cluster", func() {
	var (
		ctx       context.Context
		namespace string
	)

	BeforeEach(func() {
		ctx = context.Background()
		harness.ResetFakes()
		namespace = harness.NewNamespace(ctx)
	})

	AfterEach(func() {
		harness.ResetFakes()
	})

	It("[ETCD-070] deletes the virtual machines, the cluster Service, and the Secrets, and the Etcd object goes last",
		func() {
			e := harness.BuildThreeMembers(ctx, namespace)

			// The machines stay after they are deleted, until the test lets them go.
			Expect(changeVirtualMachines(ctx, namespace, func(vmi *kubevirtv1.VirtualMachineInstance) bool {
				return controllerutil.AddFinalizer(vmi, holdFinalizer)
			})).To(Succeed())

			Expect(harness.K8sClient.Delete(ctx, e)).To(Succeed())

			Eventually(func() (int, error) {
				vmis, err := harness.VirtualMachines(ctx, namespace)
				deleting := 0
				for i := range vmis {
					if !vmis[i].DeletionTimestamp.IsZero() {
						deleting++
					}
				}
				return deleting, err
			}, harness.Timeout, harness.Interval).Should(BeNumerically(">", 0))
			Consistently(func() (bool, error) { return harness.EtcdExists(ctx, e) }, operatorHadFinished, harness.Interval).
				Should(BeTrue())

			// From now on every machine goes as soon as the operator deletes it.
			release := func() {
				defer GinkgoRecover()
				for {
					if err := changeVirtualMachines(ctx, namespace, func(vmi *kubevirtv1.VirtualMachineInstance) bool {
						return controllerutil.RemoveFinalizer(vmi, holdFinalizer)
					}); err != nil {
						return
					}
					if exists, err := harness.EtcdExists(ctx, e); err != nil || !exists {
						return
					}
					time.Sleep(harness.Interval)
				}
			}
			go release()

			Expect(harness.GoneAfterTheMachines(ctx, e, harness.BuildWithin)).To(Succeed())
			Expect(harness.VirtualMachines(ctx, namespace)).To(BeEmpty())

			var service corev1.Service
			Expect(apierrors.IsNotFound(harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(e), &service))).
				To(BeTrue(), "the cluster Service is still there")
			for _, name := range []string{"ca-" + e.Name, "api-client-" + e.Name, "peer-" + e.Name} {
				var secret corev1.Secret
				err := harness.K8sClient.Get(ctx, types.NamespacedName{Namespace: namespace, Name: name}, &secret)
				Expect(apierrors.IsNotFound(err)).To(BeTrue(), "the Secret %s is still there", name)
			}
		})

	It("[ETCD-071] completes when the virtual machines do not answer", func() {
		e := harness.BuildThreeMembers(ctx, namespace)

		harness.Machines.Answer(func(harness.CommandCall) error {
			return &ssh.ConnectError{Err: errors.New("could not dial: i/o timeout")}
		})
		harness.EtcdCluster.AnswerHealth(func(string) (bool, error) { return false, nil })
		harness.EtcdCluster.AnswerMemberList(nil)
		harness.EtcdCluster.AnswerMemberStatus(nil)

		Expect(harness.K8sClient.Delete(ctx, e)).To(Succeed())

		Expect(harness.GoneAfterTheMachines(ctx, e, harness.BuildWithin)).To(Succeed())
		Expect(harness.VirtualMachines(ctx, namespace)).To(BeEmpty())
	})

	It("[ETCD-094] completes when the SSH servers of the virtual machines present other host keys", func() {
		e := harness.BuildThreeMembers(ctx, namespace)

		harness.Machines.Answer(harness.HostKeyMismatch)

		Expect(harness.K8sClient.Delete(ctx, e)).To(Succeed())

		Expect(harness.GoneAfterTheMachines(ctx, e, harness.BuildWithin)).To(Succeed())
		Expect(harness.VirtualMachines(ctx, namespace)).To(BeEmpty())
	})

	It("[ETCD-071] completes when etcd in the virtual machines is not running and the cluster has lost its quorum",
		func() {
			e := harness.BuildThreeMembers(ctx, namespace)

			// The machines answer, and every command that needs etcd fails, as etcdadm does without a quorum.
			harness.Machines.Answer(func(call harness.CommandCall) error {
				if call.Command == harness.LeaveScript {
					return errors.New("unable to complete a command: Process exited with status 1")
				}
				return nil
			})
			harness.EtcdCluster.AnswerHealth(func(string) (bool, error) { return false, nil })
			harness.EtcdCluster.AnswerMemberList(func(string) ([]etcdclient.Member, error) {
				return nil, errors.New("unable to list etcd members: context deadline exceeded")
			})
			harness.EtcdCluster.AnswerMemberStatus(nil)

			Expect(harness.K8sClient.Delete(ctx, e)).To(Succeed())

			Expect(harness.GoneAfterTheMachines(ctx, e, harness.BuildWithin)).To(Succeed())
			Expect(harness.VirtualMachines(ctx, namespace)).To(BeEmpty())
		})
})
