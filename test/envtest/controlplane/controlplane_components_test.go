/*
MIT License

# Copyright (c) 2022 Kazumasa Kohtaka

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

package controlplane

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
)

// These tests are about the controller manager and the scheduler of a control plane, and about how the replicas of
// every component are spread. They claim CP-072, the one requirement of docs/specs/controlplane/spec.md that the plan
// tests with envtest here.
//
// CP-040 to CP-042 say what the controller manager and the scheduler do in the workload cluster: they need a running
// API server, and the plan claims them with the end-to-end test of issue #447. The tests below without a claim check
// what the operator gives the two components to run, which those requirements depend on: the image, the kubeconfigs
// of CP-016 and CP-017, the authority for the ConfigMap kube-root-ca.crt, and leader election.

// componentDeployment waits until the Deployment <name><suffix> of a control plane exists, and returns it.
func componentDeployment(ctx context.Context, namespace, name, suffix string) *appsv1.Deployment {
	var deployment appsv1.Deployment
	EventuallyWithOffset(1, func() error {
		return harness.K8sClient.Get(ctx, types.NamespacedName{Namespace: namespace, Name: name + suffix}, &deployment)
	}, harness.Timeout, harness.Interval).Should(Succeed())
	return &deployment
}

// containerNamed returns the container of a Pod template with a name.
func containerNamed(template *corev1.PodTemplateSpec, name string) *corev1.Container {
	for i := range template.Spec.Containers {
		if template.Spec.Containers[i].Name == name {
			return &template.Spec.Containers[i]
		}
	}
	Fail("the Pod template has no container " + name)
	return nil
}

// component is a component of a control plane, by the suffix of the name of its Deployment and its container.
type component struct {
	suffix, container string
}

// components are the three components of a control plane.
var components = []component{
	{suffix: "-apiserver", container: "kube-apiserver"},
	{suffix: "-controller-manager", container: "kube-controller-manager"},
	{suffix: "-scheduler", container: "kube-scheduler"},
}

// expectKubeconfigs checks that the flags --kubeconfig, --authentication-kubeconfig, and --authorization-kubeconfig
// of a container all name the key value of a Secret.
func expectKubeconfigs(template *corev1.PodTemplateSpec, container *corev1.Container, secret string) {
	flags := flagsOf(container)
	for _, flag := range []string{"kubeconfig", "authentication-kubeconfig", "authorization-kubeconfig"} {
		ExpectWithOffset(1, flags).To(HaveKey(flag))
		ExpectWithOffset(1, fileSource(template, container, flags[flag])).
			To(Equal(projectedKey{Secret: secret, Key: "value"}), "--%s", flag)
	}
}

var _ = Describe("The controller manager and the scheduler of a control plane", func() {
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

	It("starts neither while the Etcd object does not exist", func() {
		harness.NewControlPlane(ctx, namespace, "first", "etcd-"+namespace, "10.96.0.0/16")
		Eventually(availableOf(ctx, namespace, "first"), harness.Timeout, harness.Interval).
			Should(haveFalse(kubernetesimalv1alpha1.ControlPlaneReasonWaitingForEtcd))
		for _, c := range components {
			var deployment appsv1.Deployment
			Consistently(func() bool {
				err := harness.K8sClient.Get(
					ctx, types.NamespacedName{Namespace: namespace, Name: "first" + c.suffix}, &deployment)
				return err == nil
			}, "2s", harness.Interval).Should(BeFalse(), "the Deployment first%s exists", c.suffix)
		}
	})

	Context("when the Etcd object is ready", func() {
		var cp *kubernetesimalv1alpha1.ControlPlane

		BeforeEach(func() {
			e := readyEtcd(ctx, namespace)
			cp = harness.NewControlPlane(ctx, namespace, "first", e.Name, "10.96.0.0/16")
		})

		It("runs the controller manager of the version in spec.version with the kubeconfig of CP-016, the "+
			"certificate of the cluster authority without its private key as the root of kube-root-ca.crt, and "+
			"leader election", func() {
			deployment := componentDeployment(ctx, namespace, "first", "-controller-manager")
			Expect(metav1.IsControlledBy(deployment, cp)).To(BeTrue())
			template := &deployment.Spec.Template
			container := containerNamed(template, "kube-controller-manager")
			Expect(container.Image).To(Equal("registry.k8s.io/kube-controller-manager:" + harness.ControlPlaneVersion))

			By("following the kubeconfigs to the Secret of CP-016")
			expectKubeconfigs(template, container, "first-controller-manager")

			By("following the root certificate to the cluster authority, of which only the certificate is mounted")
			flags := flagsOf(container)
			Expect(flags).To(HaveKey("root-ca-file"))
			root, projected := secretFile(template, container, flags["root-ca-file"])
			Expect(root).To(Equal(projectedKey{Secret: "first-ca", Key: corev1.TLSCertKey}))
			Expect(projected).To(ConsistOf(corev1.TLSCertKey))

			By("reading the flags of leader election")
			Expect(flags).To(HaveKeyWithValue("leader-elect", "true"))
			Expect(flags).To(HaveKeyWithValue("use-service-account-credentials", "true"))
			Expect(flags).NotTo(HaveKey("leader-elect-resource-name"))
			Expect(flags).NotTo(HaveKey("leader-elect-resource-namespace"))
		})

		It("runs the scheduler of the version in spec.version with the kubeconfig of CP-017 and leader "+
			"election", func() {
			deployment := componentDeployment(ctx, namespace, "first", "-scheduler")
			Expect(metav1.IsControlledBy(deployment, cp)).To(BeTrue())
			template := &deployment.Spec.Template
			container := containerNamed(template, "kube-scheduler")
			Expect(container.Image).To(Equal("registry.k8s.io/kube-scheduler:" + harness.ControlPlaneVersion))

			By("following the kubeconfigs to the Secret of CP-017")
			expectKubeconfigs(template, container, "first-scheduler")

			By("reading the flags of leader election")
			flags := flagsOf(container)
			Expect(flags).To(HaveKeyWithValue("leader-elect", "true"))
			Expect(flags).NotTo(HaveKey("leader-elect-resource-name"))
			Expect(flags).NotTo(HaveKey("leader-elect-resource-namespace"))
		})

		It("mounts no private key of an authority into the controller manager or the scheduler", func() {
			for _, c := range components[1:] {
				deployment := componentDeployment(ctx, namespace, "first", c.suffix)
				for _, volume := range deployment.Spec.Template.Spec.Volumes {
					if volume.Secret == nil {
						continue
					}
					switch volume.Secret.SecretName {
					case "first-ca", "first-proxy":
						Expect(volume.Secret.Items).To(ConsistOf(HaveField("Key", corev1.TLSCertKey)),
							"%s mounts more of %s than its certificate", c.suffix, volume.Secret.SecretName)
					case "first" + c.suffix:
					default:
						Fail(c.suffix + " mounts the Secret " + volume.Secret.SecretName)
					}
				}
			}
		})

		It("[CP-072] prefers to place the replicas of each component on different nodes of the management cluster, "+
			"and runs them all where it cannot", func() {
			By("asking for three replicas")
			Eventually(func() error {
				var current kubernetesimalv1alpha1.ControlPlane
				if err := harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(cp), &current); err != nil {
					return err
				}
				current.Spec.Replicas = new(int32(3))
				return harness.K8sClient.Update(ctx, &current)
			}, harness.Timeout, harness.Interval).Should(Succeed())

			templates := map[string]*corev1.PodTemplateSpec{}
			for _, c := range components {
				Eventually(func() (*int32, error) {
					var deployment appsv1.Deployment
					err := harness.K8sClient.Get(
						ctx, types.NamespacedName{Namespace: namespace, Name: "first" + c.suffix}, &deployment)
					templates[c.suffix] = &deployment.Spec.Template
					return deployment.Spec.Replicas, err
				}, harness.Timeout, harness.Interval).Should(HaveValue(Equal(int32(3))), "first%s", c.suffix)
			}

			for _, c := range components {
				template := templates[c.suffix]
				own := labels.Set(template.Labels)

				By("reading the preference of " + c.container + " for nodes without another of its replicas")
				Expect(template.Spec.Affinity).NotTo(BeNil(), c.suffix)
				Expect(template.Spec.Affinity.PodAntiAffinity).NotTo(BeNil(), c.suffix)
				terms := template.Spec.Affinity.PodAntiAffinity.PreferredDuringSchedulingIgnoredDuringExecution
				Expect(terms).NotTo(BeEmpty(), c.suffix)
				spread := false
				for _, term := range terms {
					if term.PodAffinityTerm.TopologyKey != corev1.LabelHostname || term.Weight <= 0 ||
						len(term.PodAffinityTerm.Namespaces) > 0 || term.PodAffinityTerm.NamespaceSelector != nil {
						continue
					}
					selector, err := metav1.LabelSelectorAsSelector(term.PodAffinityTerm.LabelSelector)
					Expect(err).NotTo(HaveOccurred())
					if selector.Empty() || !selector.Matches(own) {
						continue
					}
					// The term is about the replicas of this component only.
					others := true
					for _, other := range components {
						if other != c && selector.Matches(labels.Set(templates[other.suffix].Labels)) {
							others = false
						}
					}
					spread = spread || others
				}
				Expect(spread).To(BeTrue(), "%s has no preferred anti-affinity on the host name for its own replicas",
					c.suffix)

				By("checking that nothing in the template of " + c.container + " keeps a replica from running " +
					"next to another")
				Expect(template.Spec.Affinity.PodAntiAffinity.RequiredDuringSchedulingIgnoredDuringExecution).
					To(BeEmpty(), c.suffix)
				if template.Spec.Affinity.NodeAffinity != nil {
					Expect(template.Spec.Affinity.NodeAffinity.RequiredDuringSchedulingIgnoredDuringExecution).
						To(BeNil(), c.suffix)
				}
				Expect(template.Spec.NodeSelector).To(BeEmpty(), c.suffix)
				Expect(template.Spec.NodeName).To(BeEmpty(), c.suffix)
				for _, constraint := range template.Spec.TopologySpreadConstraints {
					Expect(constraint.WhenUnsatisfiable).To(Equal(corev1.ScheduleAnyway), c.suffix)
				}
				for _, container := range template.Spec.Containers {
					for _, port := range container.Ports {
						Expect(port.HostPort).To(BeZero(), "%s uses a port of the node", c.suffix)
					}
				}
			}
		})
	})
})
