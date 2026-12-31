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
package upgrade

import (
	"context"
	"encoding/json"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	appsv1 "k8s.io/api/apps/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
)

// This test claims CP-274 of docs/specs/controlplane/spec.md for the ControlPlane objects that the previous release
// stored: the release before had no CP-260 to CP-273, wrote status.version from what the API server answered, and had
// no condition VersionUpToDate.

// versionReportedWithin is the bound of CP-274: the condition VersionUpToDate is there within one minute after the
// new operator has started.
const versionReportedWithin = time.Minute

// controlPlaneVersion is what CP-274 keeps of a ControlPlane object: status.version, and whether it has the condition
// VersionUpToDate.
type controlPlaneVersion struct {
	Version          string
	VersionUpToDate  bool
	SpecVersion      string
	ObjectGeneration int64
}

// controlPlaneVersions returns a function that reads what CP-274 keeps of every ControlPlane object of a namespace,
// by name.
func controlPlaneVersions(ctx context.Context, namespace string) func() (map[string]controlPlaneVersion, error) {
	return func() (map[string]controlPlaneVersion, error) {
		var cps kubernetesimalv1alpha1.ControlPlaneList
		if err := harness.K8sClient.List(ctx, &cps, client.InNamespace(namespace)); err != nil {
			return nil, err
		}
		versions := map[string]controlPlaneVersion{}
		for _, cp := range cps.Items {
			v := controlPlaneVersion{SpecVersion: cp.Spec.Version, ObjectGeneration: cp.Generation}
			if cp.Status.Version != nil {
				v.Version = *cp.Status.Version
			}
			v.VersionUpToDate = meta.FindStatusCondition(cp.Status.Conditions,
				kubernetesimalv1alpha1.ControlPlaneConditionTypeVersionUpToDate) != nil
			versions[cp.Name] = v
		}
		return versions, nil
	}
}

// componentDeployment is what CP-274 keeps of the Deployment of a component of a control plane: its generation and
// its Pod template, which no replica is replaced without.
type componentDeployment struct {
	Generation int64
	Template   string
}

// componentDeployments returns a function that reads the generation and the Pod template of every Deployment of a
// namespace, by name.
func componentDeployments(ctx context.Context, namespace string) func() (map[string]componentDeployment, error) {
	return func() (map[string]componentDeployment, error) {
		var deployments appsv1.DeploymentList
		if err := harness.K8sClient.List(ctx, &deployments, client.InNamespace(namespace)); err != nil {
			return nil, err
		}
		result := map[string]componentDeployment{}
		for _, d := range deployments.Items {
			template, err := json.Marshal(d.Spec.Template)
			if err != nil {
				return nil, err
			}
			result[d.Name] = componentDeployment{Generation: d.Generation, Template: string(template)}
		}
		return result, nil
	}
}

var _ = Describe("The version of a control plane after an upgrade from the objects that the previous release stored",
	Serial, func() {
		var ctx context.Context

		BeforeEach(func() {
			ctx = context.Background()
		})

		for _, scenario := range scenarios {
			It("[CP-274] keeps status.version, has the condition VersionUpToDate within one minute, accepts an "+
				"update that leaves spec.version, and replaces no replica, of the scenario "+scenario, func() {
				upgradeFrom(ctx, scenario)

				before, err := controlPlaneVersions(ctx, scenario)()
				Expect(err).NotTo(HaveOccurred())
				Expect(before).NotTo(BeEmpty())
				for name, v := range before {
					Expect(v.Version).NotTo(BeEmpty(), "the release before stored no status.version for %s", name)
					Expect(v.VersionUpToDate).To(BeFalse(), "the release before stored VersionUpToDate for %s", name)
				}
				deployments, err := componentDeployments(ctx, scenario)()
				Expect(err).NotTo(HaveOccurred())
				Expect(deployments).To(HaveLen(3*len(before)), "three Deployments for each control plane")

				By("starting the operator of this checkout")
				harness.StartManager()
				want := map[string]controlPlaneVersion{}
				for name, v := range before {
					v.VersionUpToDate = true
					want[name] = v
				}
				Eventually(controlPlaneVersions(ctx, scenario), versionReportedWithin, harness.Interval).
					Should(Equal(want))
				Consistently(controlPlaneVersions(ctx, scenario), keptFor, harness.Interval).Should(Equal(want))
				Expect(componentDeployments(ctx, scenario)()).To(Equal(deployments))

				By("updating each ControlPlane object without a change of spec.version")
				var cps kubernetesimalv1alpha1.ControlPlaneList
				Expect(harness.K8sClient.List(ctx, &cps, client.InNamespace(scenario))).To(Succeed())
				for i := range cps.Items {
					cp := &cps.Items[i]
					harness.Change(ctx, harness.K8sClient, cp, func() {
						labels := cp.GetLabels()
						if labels == nil {
							labels = map[string]string{}
						}
						labels["example.com/updated"] = "true"
						cp.SetLabels(labels)
					})
				}
				Expect(controlPlaneVersions(ctx, scenario)()).To(Equal(want))
				Expect(componentDeployments(ctx, scenario)()).To(Equal(deployments))
			})
		}
	})
