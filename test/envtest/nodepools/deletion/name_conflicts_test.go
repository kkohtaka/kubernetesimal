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

package deletion

import (
	"context"
	"fmt"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	kubevirtv1 "kubevirt.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
	"github.com/kkohtaka/kubernetesimal/test/envtest/nodepools/nptest"
)

// These specs claim NP-134 for the deletion of a node pool together with NP-110: the deletion removes every object of
// the pool that the operator owns, completes, and leaves an object with an expected name that the operator does not
// own as it is.

// foreignLabel marks the objects that the specs create in the way of the operator.
const foreignLabel = "test.kubernetesimal.kkohtaka.org/foreign"

var _ = Describe("Deleting a node pool with objects that the operator does not own", func() {
	var (
		ctx       context.Context
		namespace string
	)

	BeforeEach(func() {
		ctx = context.Background()
		namespace = nptest.SetUp(ctx)
	})

	// Each case creates an object under the name of an object of a node that the operator creates, before it does.
	cases := []struct {
		description string
		object      func(namespace, node string) client.Object
		// unchanged is what of the object the operator must not change. The fake KubeVirt writes the status of every
		// virtual machine, so for a virtual machine it is its metadata and its specification.
		unchanged func(client.Object) any
		// owned names the Secrets of the node that the operator creates before it finds the object in the way.
		owned func(node string) []string
	}{
		{
			"the cloud-init Secret of a node",
			func(namespace, node string) client.Object {
				return &corev1.Secret{
					ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: node + "-userdata"},
					StringData: map[string]string{"userdata": "#cloud-config\n"},
				}
			},
			func(o client.Object) any { return o.GetResourceVersion() },
			// The Secret of the host key is not created once a node has user data (guest.ReconcileHostKey).
			func(string) []string { return nil },
		},
		{
			"the virtual machine of a node",
			func(namespace, node string) client.Object {
				return &kubevirtv1.VirtualMachineInstance{
					ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: node},
					Spec: kubevirtv1.VirtualMachineInstanceSpec{
						Domain: kubevirtv1.DomainSpec{Resources: kubevirtv1.ResourceRequirements{}},
					},
				}
			},
			func(o client.Object) any {
				return map[string]any{
					"labels":            o.GetLabels(),
					"annotations":       o.GetAnnotations(),
					"ownerReferences":   o.GetOwnerReferences(),
					"finalizers":        o.GetFinalizers(),
					"deletionTimestamp": o.GetDeletionTimestamp(),
					"spec":              o.(*kubevirtv1.VirtualMachineInstance).Spec,
				}
			},
			func(node string) []string { return []string{node + "-ssh-host-keypair", node + "-userdata"} },
		},
	}

	for _, c := range cases {
		It(fmt.Sprintf("[NP-110] [NP-134] deletes the objects of the pool that it owns, completes, and leaves %s "+
			"that it does not own", c.description), func() {
			nptest.AvailableControlPlane(ctx, namespace)
			// The node is held before the operator creates its first object, the Secret of its host key, so that the
			// spec can put an object in the way.
			harness.Writes.FailNamed(namespace, "Secret", func(name string) bool {
				return strings.HasSuffix(name, "-ssh-host-keypair")
			})
			pool := nptest.NewPool(ctx, namespace, 1, nptest.ContainerDisk(nptest.NodeImage))
			var node string
			Eventually(func() (map[string]types.UID, error) {
				nodes, err := nptest.WorkerNodes(ctx, namespace)()
				for node = range nodes {
				}
				return nodes, err
			}, nptest.Within, harness.Interval).Should(HaveLen(1))

			foreign := c.object(namespace, node)
			foreign.SetLabels(map[string]string{foreignLabel: "true"})
			Expect(harness.K8sClient.Create(ctx, foreign)).To(Succeed())
			state := func() (any, error) {
				current := foreign.DeepCopyObject().(client.Object)
				if err := harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(foreign), current); err != nil {
					return nil, err
				}
				return c.unchanged(current), nil
			}
			before, err := state()
			Expect(err).NotTo(HaveOccurred())
			harness.Writes.Reset()
			Eventually(nptest.PoolStatus(ctx, pool), nptest.Within, harness.Interval).Should(nptest.HaveCondition(
				kubernetesimalv1alpha1.NodePoolConditionTypeNameConflict, metav1.ConditionTrue,
				kubernetesimalv1alpha1.NodePoolReasonObjectNotOwned, ContainSubstring(foreign.GetName())))
			// The operator has created objects of its own for the pool and the node.
			owned := []string{"Secret " + pool.Name + "-ssh-keypair", "WorkerNode " + node}
			for _, name := range c.owned(node) {
				owned = append(owned, "Secret "+name)
			}
			Eventually(leftovers(ctx, pool), nptest.Within, harness.Interval).Should(ContainElements(owned))

			deletePool(ctx, pool)
			Eventually(poolExists(ctx, pool), nptest.Within, harness.Interval).Should(BeFalse(),
				"the deletion of the NodePool object did not complete")
			Expect(leftovers(ctx, pool)()).To(BeEmpty())
			Consistently(state, 2*time.Second, harness.Interval).Should(Equal(before))
		})
	}
})
