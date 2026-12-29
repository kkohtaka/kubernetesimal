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
	"sync"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	gomegatypes "github.com/onsi/gomega/types"
	admissionregistrationv1 "k8s.io/api/admissionregistration/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
)

const (
	// childWriteRejected is the reason of the condition Ready and of the event of a rejected write of a child.
	childWriteRejected = "ChildWriteRejected"

	// otherEtcdImage and otherNodeImage are boot images that a test changes a Cluster object to.
	otherEtcdImage = "quay.io/containerdisks/ubuntu:26.04@sha256:" +
		"1111111111111111111111111111111111111111111111111111111111111111"
	otherNodeImage = "registry.example:5000/kubernetesimal/node-image:v1.37.0@sha256:" +
		"2222222222222222222222222222222222222222222222222222222222222222"
)

// policy is a ValidatingAdmissionPolicy of a test and its binding, which refuse writes of Etcd objects in one
// namespace.
type policy struct {
	policy  *admissionregistrationv1.ValidatingAdmissionPolicy
	binding *admissionregistrationv1.ValidatingAdmissionPolicyBinding
	// probe is an Etcd object whose creation the policy refuses, which tells when the policy is in force.
	probe *kubernetesimalv1alpha1.Etcd
}

// refuseEtcd has the API server refuse the operations of Etcd objects in a namespace for which expression, a CEL
// expression on object, is false, with message, through a ValidatingAdmissionPolicy. It waits until the policy is in
// force, which it tells by a dry run of the creation of probe, and removes the policy when the test ends.
func refuseEtcd(
	ctx context.Context,
	namespace string,
	operations []admissionregistrationv1.OperationType,
	expression, message string,
	probe *kubernetesimalv1alpha1.Etcd,
) *policy {
	name := "refuse-etcd-" + namespace
	p := &policy{
		policy: &admissionregistrationv1.ValidatingAdmissionPolicy{
			ObjectMeta: metav1.ObjectMeta{Name: name},
			Spec: admissionregistrationv1.ValidatingAdmissionPolicySpec{
				FailurePolicy: ptr.To(admissionregistrationv1.Fail),
				MatchConstraints: &admissionregistrationv1.MatchResources{
					ResourceRules: []admissionregistrationv1.NamedRuleWithOperations{{
						RuleWithOperations: admissionregistrationv1.RuleWithOperations{
							Operations: operations,
							Rule: admissionregistrationv1.Rule{
								APIGroups:   []string{kubernetesimalv1alpha1.GroupVersion.Group},
								APIVersions: []string{kubernetesimalv1alpha1.GroupVersion.Version},
								Resources:   []string{"etcds"},
							},
						},
					}},
				},
				Validations: []admissionregistrationv1.Validation{{Expression: expression, Message: message}},
			},
		},
		binding: &admissionregistrationv1.ValidatingAdmissionPolicyBinding{
			ObjectMeta: metav1.ObjectMeta{Name: name},
			Spec: admissionregistrationv1.ValidatingAdmissionPolicyBindingSpec{
				PolicyName:        name,
				ValidationActions: []admissionregistrationv1.ValidationAction{admissionregistrationv1.Deny},
				MatchResources: &admissionregistrationv1.MatchResources{
					NamespaceSelector: &metav1.LabelSelector{
						MatchLabels: map[string]string{"kubernetes.io/metadata.name": namespace},
					},
				},
			},
		},
		probe: probe,
	}
	p.probe.Namespace = namespace
	ExpectWithOffset(1, harness.K8sClient.Create(ctx, p.policy)).To(Succeed())
	ExpectWithOffset(1, harness.K8sClient.Create(ctx, p.binding)).To(Succeed())
	DeferCleanup(func() {
		ExpectWithOffset(1, client.IgnoreNotFound(harness.K8sClient.Delete(ctx, p.binding))).To(Succeed())
		ExpectWithOffset(1, client.IgnoreNotFound(harness.K8sClient.Delete(ctx, p.policy))).To(Succeed())
	})
	EventuallyWithOffset(1, p.probeRefused(ctx), harness.Timeout, harness.Interval).Should(BeTrue(),
		"the policy is not in force")
	return p
}

// probeRefused returns a function that says whether the API server refuses a dry run of the creation of the probe.
func (p *policy) probeRefused(ctx context.Context) func() (bool, error) {
	return func() (bool, error) {
		probe := p.probe.DeepCopy()
		probe.Name = "probe"
		err := harness.K8sClient.Create(ctx, probe, client.DryRunAll)
		if apierrors.IsInvalid(err) || apierrors.IsForbidden(err) {
			return true, nil
		}
		return false, err
	}
}

// remove removes the binding of the policy and waits until the policy is no longer in force.
func (p *policy) remove(ctx context.Context) {
	ExpectWithOffset(1, harness.K8sClient.Delete(ctx, p.binding)).To(Succeed())
	EventuallyWithOffset(1, p.probeRefused(ctx), harness.Timeout, harness.Interval).Should(BeFalse(),
		"the policy is still in force")
}

// etcdProbe returns an Etcd object with a number of members, valid for the schema of its kind.
func etcdProbe(replicas int32) *kubernetesimalv1alpha1.Etcd {
	return &kubernetesimalv1alpha1.Etcd{Spec: kubernetesimalv1alpha1.EtcdSpec{
		Version:   ptr.To("3.7.5"),
		Replicas:  ptr.To(replicas),
		BootImage: ptr.To(containerDisk(etcdImage)),
	}}
}

// rejectedWrite matches a status whose condition Ready says that a write of a child was rejected: the reason
// ChildWriteRejected, and a message that names the operation, the kind, and the name of the child and holds text.
func rejectedWrite(operation string, c child, text string) gomegatypes.GomegaMatcher {
	message := SatisfyAll(ContainSubstring(operation), naming(c), ContainSubstring(text))
	if operation == "update" {
		message = SatisfyAll(message,
			ContainSubstring("No change of this object is applied until the update is accepted"))
	}
	return ready(metav1.ConditionFalse, childWriteRejected, message)
}

// notRejected matches a status whose condition Ready does not have the reason ChildWriteRejected.
func notRejected() gomegatypes.GomegaMatcher {
	return HaveField("Conditions", ContainElement(SatisfyAll(
		HaveField("Type", kubernetesimalv1alpha1.ClusterConditionTypeReady),
		HaveField("Reason", Not(Equal(childWriteRejected))),
	)))
}

// conditionOf returns a function that reads a condition of a Cluster object, without its lastTransitionTime and its
// observedGeneration.
func conditionOf(
	ctx context.Context,
	cluster *kubernetesimalv1alpha1.Cluster,
	conditionType string,
) func() (metav1.Condition, error) {
	return func() (metav1.Condition, error) {
		status, err := clusterStatus(ctx, cluster)()
		if err != nil {
			return metav1.Condition{}, err
		}
		for _, c := range status.Conditions {
			if c.Type == conditionType {
				return metav1.Condition{Type: c.Type, Status: c.Status, Reason: c.Reason, Message: c.Message}, nil
			}
		}
		return metav1.Condition{}, nil
	}
}

// writes records the writes of a kind that the Cluster controller sends and that a test answers.
type writes struct {
	mu   sync.Mutex
	seen []harness.Write
}

// answer has the writes of the Cluster controller to objects of a kind in a namespace, but its deletes, answered by
// answer, and records them. Writes of other controllers go through.
func (w *writes) answer(namespace, kind string, answer func(harness.Write) error) {
	harness.Writes.Answer(namespace, kind, func(write harness.Write) error {
		if write.FieldManager != clusterFieldManager {
			return nil
		}
		w.mu.Lock()
		w.seen = append(w.seen, write)
		w.mu.Unlock()
		return answer(write)
	})
}

// all returns the writes that were answered so far.
func (w *writes) all() []harness.Write {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]harness.Write(nil), w.seen...)
}

// count returns how many writes were answered so far.
func (w *writes) count() int {
	return len(w.all())
}
