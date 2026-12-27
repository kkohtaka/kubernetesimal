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

package nodepools

import (
	"context"
	"fmt"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
	"github.com/kkohtaka/kubernetesimal/test/envtest/nodepools/nptest"
)

// These specs claim the requirements of booting that envtest can show, NP-010, NP-011, and NP-013: what a virtual
// machine of a node boots from. The end-to-end tests show that it boots.

// newClaim creates a PersistentVolumeClaim, as a user who imported a node image into it would.
func newClaim(ctx context.Context, namespace, name string) *corev1.PersistentVolumeClaim {
	claim := corev1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name},
		Spec: corev1.PersistentVolumeClaimSpec{
			AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadOnlyMany},
			Resources: corev1.VolumeResourceRequirements{
				Requests: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("10Gi")},
			},
		},
	}
	ExpectWithOffset(1, harness.K8sClient.Create(ctx, &claim)).To(Succeed())
	return &claim
}

var _ = Describe("The boot image of the nodes", func() {
	var (
		ctx       context.Context
		namespace string
	)

	BeforeEach(func() {
		ctx = context.Background()
		namespace = nptest.SetUp(ctx)
	})

	for _, image := range []string{nptest.OtherImage, nptest.NodeImage} {
		It(fmt.Sprintf("[NP-010] boots every node from the containerDisk of spec.bootImage, by its digest: %s", image),
			func() {
				nptest.AvailableControlPlane(ctx, namespace)
				pool := nptest.NewPool(ctx, namespace, 2, nptest.ContainerDisk(image))

				// The reference goes to the virtual machine as it is, with its digest, and with its tag when it has
				// one.
				names := nptest.WaitForMachines(ctx, pool, 2)
				Expect(nptest.BootSources(ctx, pool)).To(Equal(map[string]harness.BootSource{
					names[0]: {ContainerDisk: image},
					names[1]: {ContainerDisk: image},
				}))
			})
	}

	It("[NP-011] boots every node from a copy of the PersistentVolumeClaim of spec.bootImage, several at a time, and "+
		"does not write to the claim", func() {
		claim := newClaim(ctx, namespace, "node-image")
		nptest.AvailableControlPlane(ctx, namespace)
		pool := nptest.NewPool(ctx, namespace, 2, claimImage(claim.Name))

		// BootSources fails unless each machine boots from an ephemeral volume that mounts the claim read-only.
		names := nptest.WaitForMachines(ctx, pool, 2)
		Expect(nptest.BootSources(ctx, pool)).To(Equal(map[string]harness.BootSource{
			names[0]: {Claim: claim.Name},
			names[1]: {Claim: claim.Name},
		}))

		var current corev1.PersistentVolumeClaim
		Expect(harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(claim), &current)).To(Succeed())
		Expect(current.ResourceVersion).To(Equal(claim.ResourceVersion), "the operator wrote to the claim")
	})

	It("[NP-013] creates no node while the PersistentVolumeClaim does not exist, and continues within a minute after "+
		"it is created", func() {
		nptest.AvailableControlPlane(ctx, namespace)
		pool := nptest.NewPool(ctx, namespace, 1, claimImage("node-image"))

		// A node exists from the moment that the operator starts to create its objects: neither its Secrets nor its
		// virtual machine are created.
		secrets := func() ([]string, error) {
			var list corev1.SecretList
			if err := harness.K8sClient.List(ctx, &list, client.InNamespace(namespace)); err != nil {
				return nil, err
			}
			var names []string
			for i := range list.Items {
				if nptest.IsNodeOf(pool, list.Items[i].Name) && list.Items[i].Name != pool.Name+"-ssh-keypair" {
					names = append(names, list.Items[i].Name)
				}
			}
			return names, nil
		}
		Consistently(nptest.MachineNames(ctx, pool), nptest.NoProgressFor, harness.Interval).Should(BeEmpty())
		Expect(secrets()).To(BeEmpty())
		generation := func() (int64, error) {
			current, err := nptest.GetPool(ctx, pool)()
			return current.Generation, err
		}
		before, err := generation()
		Expect(err).NotTo(HaveOccurred())

		newClaim(ctx, namespace, "node-image")
		names := nptest.WaitForMachines(ctx, pool, 1)
		Expect(nptest.BootSources(ctx, pool)).To(Equal(map[string]harness.BootSource{
			names[0]: {Claim: "node-image"},
		}))
		Expect(generation()).To(Equal(before), "the test changed the NodePool object")
	})
})
