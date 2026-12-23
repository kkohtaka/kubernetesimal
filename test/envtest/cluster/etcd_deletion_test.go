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
	"fmt"
	"time"

	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/util/retry"
	kubevirtv1 "kubevirt.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/etcdclient"
	"github.com/kkohtaka/kubernetesimal/ssh"
)

// These tests claim the requirements of docs/specs/etcd/spec.md that step 10 of its plan is about: deleting an Etcd
// object deletes what belongs to it, and the object is gone only after its virtual machines are (ETCD-070), and the
// deletion does not depend on the members (ETCD-071), and that the references in the status stay true while the object
// is being deleted (ETCD-072).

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
// change says it changed. A machine that someone else writes meanwhile, such as the fake KubeVirt starting a machine
// that the operator has just created, is read again and changed again, so change must be safe to apply twice.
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
		vmi := &vmis[i]
		err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
			if err := harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(vmi), vmi); err != nil {
				return err
			}
			if !change(vmi) {
				return nil
			}
			return harness.K8sClient.Update(ctx, vmi)
		})
		if err != nil && !apierrors.IsNotFound(err) {
			return err
		}
	}
	return nil
}

// statusReference is one reference in the status of an Etcd object, with the object it is meant to name.
type statusReference struct {
	field  string
	name   func(*kubernetesimalv1alpha1.EtcdStatus) (string, bool)
	object func() client.Object
	want   string
}

func secretKeyReference(
	field, want string,
	ref func(*kubernetesimalv1alpha1.EtcdStatus) *corev1.SecretKeySelector,
) statusReference {
	return statusReference{
		field: field,
		name: func(status *kubernetesimalv1alpha1.EtcdStatus) (string, bool) {
			if r := ref(status); r != nil {
				return r.Name, true
			}
			return "", false
		},
		object: func() client.Object { return &corev1.Secret{} },
		want:   want,
	}
}

func objectReference(
	field, want string,
	ref func(*kubernetesimalv1alpha1.EtcdStatus) *corev1.LocalObjectReference,
	object func() client.Object,
) statusReference {
	return statusReference{
		field: field,
		name: func(status *kubernetesimalv1alpha1.EtcdStatus) (string, bool) {
			if r := ref(status); r != nil {
				return r.Name, true
			}
			return "", false
		},
		object: object,
		want:   want,
	}
}

// statusReferences returns every reference in the status of an Etcd object.
func statusReferences(e *kubernetesimalv1alpha1.Etcd) []statusReference {
	type s = kubernetesimalv1alpha1.EtcdStatus
	return []statusReference{
		secretKeyReference("caCertificateRef", "ca-"+e.Name, func(s *s) *corev1.SecretKeySelector {
			return s.CACertificateRef
		}),
		secretKeyReference("caPrivateKeyRef", "ca-"+e.Name, func(s *s) *corev1.SecretKeySelector {
			return s.CAPrivateKeyRef
		}),
		secretKeyReference("clientCertificateRef", "api-client-"+e.Name, func(s *s) *corev1.SecretKeySelector {
			return s.ClientCertificateRef
		}),
		secretKeyReference("clientPrivateKeyRef", "api-client-"+e.Name, func(s *s) *corev1.SecretKeySelector {
			return s.ClientPrivateKeyRef
		}),
		secretKeyReference("peerCertificateRef", "peer-"+e.Name, func(s *s) *corev1.SecretKeySelector {
			return s.PeerCertificateRef
		}),
		secretKeyReference("peerPrivateKeyRef", "peer-"+e.Name, func(s *s) *corev1.SecretKeySelector {
			return s.PeerPrivateKeyRef
		}),
		secretKeyReference("sshPrivateKeyRef", "ssh-keypair-"+e.Name, func(s *s) *corev1.SecretKeySelector {
			return s.SSHPrivateKeyRef
		}),
		secretKeyReference("sshPublicKeyRef", "ssh-keypair-"+e.Name, func(s *s) *corev1.SecretKeySelector {
			return s.SSHPublicKeyRef
		}),
		objectReference("serviceRef", e.Name, func(s *s) *corev1.LocalObjectReference {
			return s.ServiceRef
		}, func() client.Object { return &corev1.Service{} }),
		objectReference("endpointSliceRef", e.Name, func(s *s) *corev1.LocalObjectReference {
			return s.EndpointSliceRef
		}, func() client.Object { return &discoveryv1.EndpointSlice{} }),
	}
}

// referencesAreTrue returns an error unless the Etcd object is being deleted, every reference in its status that is
// set names the object it is meant to name and that object exists, and every reference that is cleared names an object
// that is gone. It returns the fields that are still set.
func referencesAreTrue(ctx context.Context, e *kubernetesimalv1alpha1.Etcd) ([]string, error) {
	var current kubernetesimalv1alpha1.Etcd
	if err := harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(e), &current); err != nil {
		return nil, err
	}
	if current.DeletionTimestamp.IsZero() {
		return nil, errors.New("the Etcd object is not being deleted")
	}
	var set []string
	for _, ref := range statusReferences(e) {
		name, ok := ref.name(&current.Status)
		if ok && name != ref.want {
			return nil, fmt.Errorf("%s names %s, not %s", ref.field, name, ref.want)
		}
		err := harness.K8sClient.Get(ctx, types.NamespacedName{Namespace: e.Namespace, Name: ref.want}, ref.object())
		if err != nil && !apierrors.IsNotFound(err) {
			return nil, err
		}
		exists := err == nil
		switch {
		case ok && !exists:
			return nil, fmt.Errorf("%s names %s, which is gone", ref.field, ref.want)
		case !ok && exists:
			return nil, fmt.Errorf("%s is cleared while %s is still there", ref.field, ref.want)
		}
		if ok {
			set = append(set, ref.field)
		}
	}
	return set, nil
}

// hold puts the finalizer of the test on an object, so that the object stays after it is deleted.
func hold(ctx context.Context, obj client.Object, namespace, name string) {
	EventuallyWithOffset(1, func() error {
		if err := harness.K8sClient.Get(ctx, types.NamespacedName{Namespace: namespace, Name: name}, obj); err != nil {
			return err
		}
		controllerutil.AddFinalizer(obj, holdFinalizer)
		return harness.K8sClient.Update(ctx, obj)
	}, harness.Timeout, harness.Interval).Should(Succeed())
}

// release takes the finalizer of the test off an object, so that the object goes once it is deleted.
func release(ctx context.Context, obj client.Object, namespace, name string) {
	EventuallyWithOffset(1, func() error {
		if err := harness.K8sClient.Get(ctx, types.NamespacedName{Namespace: namespace, Name: name}, obj); err != nil {
			return client.IgnoreNotFound(err)
		}
		controllerutil.RemoveFinalizer(obj, holdFinalizer)
		return harness.K8sClient.Update(ctx, obj)
	}, harness.Timeout, harness.Interval).Should(Succeed())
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

	It("[ETCD-072] clears each reference in the status once the object it names is gone, and not before", func() {
		e := harness.NewEtcd(ctx, namespace)

		Eventually(func(g Gomega) {
			var current kubernetesimalv1alpha1.Etcd
			g.Expect(harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(e), &current)).To(Succeed())
			for _, ref := range statusReferences(e) {
				name, ok := ref.name(&current.Status)
				g.Expect(ok).To(BeTrue(), "%s is not set", ref.field)
				g.Expect(name).To(Equal(ref.want), "%s", ref.field)
			}
		}, harness.Timeout, harness.Interval).Should(Succeed())

		// The deletion stops at the cluster Service, then at the client Secret, and then at the SSH Secret, each time
		// until the test lets the object go.
		clientSecret, sshSecret := "api-client-"+e.Name, "ssh-keypair-"+e.Name
		hold(ctx, &corev1.Service{}, namespace, e.Name)
		hold(ctx, &corev1.Secret{}, namespace, clientSecret)
		hold(ctx, &corev1.Secret{}, namespace, sshSecret)
		DeferCleanup(func() {
			release(ctx, &corev1.Service{}, namespace, e.Name)
			release(ctx, &corev1.Secret{}, namespace, clientSecret)
			release(ctx, &corev1.Secret{}, namespace, sshSecret)
		})

		Expect(harness.K8sClient.Delete(ctx, e)).To(Succeed())

		stoppedAt := func(fields ...string) {
			GinkgoHelper()
			Eventually(func() ([]string, error) { return referencesAreTrue(ctx, e) }, harness.Timeout, harness.Interval).
				Should(ConsistOf(fields))
			Consistently(func() ([]string, error) { return referencesAreTrue(ctx, e) }, 15*time.Second, harness.Interval).
				Should(ConsistOf(fields))
		}

		// The cluster Service is being deleted and is still there. The EndpointSlice comes after it, so it has not
		// been deleted yet, and every reference is still set.
		Eventually(func() (bool, error) {
			var service corev1.Service
			err := harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(e), &service)
			return !service.DeletionTimestamp.IsZero(), err
		}, harness.Timeout, harness.Interval).Should(BeTrue(), "the cluster Service is not being deleted")
		stoppedAt(
			"caCertificateRef", "caPrivateKeyRef",
			"clientCertificateRef", "clientPrivateKeyRef",
			"peerCertificateRef", "peerPrivateKeyRef",
			"sshPrivateKeyRef", "sshPublicKeyRef",
			"serviceRef", "endpointSliceRef",
		)
		var slice discoveryv1.EndpointSlice
		Expect(harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(e), &slice)).To(Succeed())
		Expect(slice.DeletionTimestamp.IsZero()).To(BeTrue(), "the EndpointSlice is deleted before the cluster Service is gone")

		release(ctx, &corev1.Service{}, namespace, e.Name)

		// The cluster Service, the EndpointSlice, and the CA Secret are gone. The client Secret is being deleted and
		// is still there, and so are the Secrets after it.
		stoppedAt(
			"clientCertificateRef", "clientPrivateKeyRef",
			"peerCertificateRef", "peerPrivateKeyRef",
			"sshPrivateKeyRef", "sshPublicKeyRef",
		)

		release(ctx, &corev1.Secret{}, namespace, clientSecret)

		// The client Secret and the peer Secret are gone. The SSH Secret is being deleted and is still there.
		stoppedAt("sshPrivateKeyRef", "sshPublicKeyRef")

		release(ctx, &corev1.Secret{}, namespace, sshSecret)

		Eventually(func() (bool, error) { return harness.EtcdExists(ctx, e) }, harness.Timeout, harness.Interval).
			Should(BeFalse())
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
