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

package addons

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/kkohtaka/kubernetesimal/controllers/controlplane"
	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
)

// These tests claim the requirements of docs/specs/controlplane/spec.md about replacing the Pods of an add-on, as far
// as envtest can show them: CP-193, CP-195, CP-196, and CP-197 for kube-proxy, CoreDNS, and the agents of the tunnel.
// No Pod runs in envtest, so the tests show the Pod templates and the fields that the workload cluster replaces the
// Pods by, not the replacement, which the end-to-end test of node pools shows (CP-194).
//
// A release of the operator that writes another configuration is played by harness.RestartManagerWithAddonSources
// with keys added to the data of a ConfigMap, as the tests of CP-207 play another rendering of Cilium.

const (
	// restartedAtAnnotation is the annotation of a Pod template that `kubectl rollout restart` sets.
	restartedAtAnnotation = "kubectl.kubernetes.io/restartedAt"
	// kubectlFieldManager is the field manager under which kubectl writes.
	kubectlFieldManager = "kubectl-rollout"
	// otherConfigKey and otherConfigValue are a key and a value that another release adds to the data of a ConfigMap.
	otherConfigKey   = "kubernetesimal-test"
	otherConfigValue = "another configuration"
)

// configuredAddon is a DaemonSet or a Deployment of an add-on and the ConfigMap that its Pods read.
type configuredAddon struct {
	configMap string
	newObject func() client.Object
}

func (a configuredAddon) name() string {
	return harness.WorkloadObjectNameOf(a.newObject())
}

// configuredAddons are the add-ons of CP-193.
var configuredAddons = []configuredAddon{
	{configMap: "kube-proxy", newObject: func() client.Object {
		return &appsv1.DaemonSet{ObjectMeta: metav1.ObjectMeta{Namespace: "kube-system", Name: "kube-proxy"}}
	}},
	{configMap: "coredns", newObject: func() client.Object {
		return &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Namespace: "kube-system", Name: "coredns"}}
	}},
	{configMap: "konnectivity-agent", newObject: func() client.Object {
		return &appsv1.DaemonSet{ObjectMeta: metav1.ObjectMeta{Namespace: "kube-system", Name: "konnectivity-agent"}}
	}},
}

// podTemplate is what the tests read of a DaemonSet or a Deployment: its generation and its Pod template.
type podTemplate struct {
	generation int64
	template   corev1.PodTemplateSpec
}

// json returns the Pod template as JSON, so that two of them compare as a whole.
func (p podTemplate) json() string {
	raw, err := json.Marshal(p.template)
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
	return string(raw)
}

// podTemplateOf reads the generation and the Pod template of an add-on.
func podTemplateOf(ctx context.Context, a configuredAddon) (podTemplate, error) {
	obj := a.newObject()
	if err := getWorkload(ctx, obj); err != nil {
		return podTemplate{}, err
	}
	switch o := obj.(type) {
	case *appsv1.DaemonSet:
		return podTemplate{generation: o.Generation, template: o.Spec.Template}, nil
	case *appsv1.Deployment:
		return podTemplate{generation: o.Generation, template: o.Spec.Template}, nil
	}
	return podTemplate{}, fmt.Errorf("unexpected object %T", obj)
}

// podTemplatesOf reads the Pod template of every add-on of CP-193, by its name.
func podTemplatesOf(ctx context.Context) map[string]podTemplate {
	templates := map[string]podTemplate{}
	for _, a := range configuredAddons {
		p, err := podTemplateOf(ctx, a)
		ExpectWithOffset(1, err).NotTo(HaveOccurred())
		templates[a.name()] = p
	}
	return templates
}

// generationsOf returns a function that returns the generation of every add-on of CP-193, by its name.
func generationsOf(ctx context.Context) func() (map[string]int64, error) {
	return func() (map[string]int64, error) {
		generations := map[string]int64{}
		for _, a := range configuredAddons {
			p, err := podTemplateOf(ctx, a)
			if err != nil {
				return nil, err
			}
			generations[a.name()] = p.generation
		}
		return generations, nil
	}
}

// availableWithEveryAddon makes the control plane "first" Available, waits until every add-on object and every object
// of the tunnel exists, and lets one more pass run, so that the first writes are over.
func availableWithEveryAddon(ctx context.Context, namespace string) {
	servedControlPlane(ctx, namespace)
	since := makeAvailable(ctx, namespace)
	waitForAllAddonObjects(ctx, since.Add(writtenWithin))
	waitForAllObjects(ctx, harness.TunnelObjects, since.Add(writtenWithin))
	waitForPass(namespace)
}

// restartWithConfigData restarts the operator as a release that adds a key to the data of a ConfigMap, and returns
// when it started. The operator is restarted with its own configuration when the test ends.
func restartWithConfigData(configMap string) time.Time {
	harness.RestartManagerWithAddonSources(&controlplane.AddonSources{ConfigData: map[string]map[string]string{
		configMap: {otherConfigKey: otherConfigValue},
	}})
	DeferCleanup(func() { harness.RestartManagerWithAddonSources(nil) })
	return time.Now()
}

// setRestartedAt sets the annotation of `kubectl rollout restart` in the Pod template of an add-on, as kubectl does,
// with a merge patch under its own field manager.
func setRestartedAt(ctx context.Context, a configuredAddon, value string) {
	obj := a.newObject()
	patch := fmt.Sprintf(`{"spec":{"template":{"metadata":{"annotations":{%q:%q}}}}}`, restartedAtAnnotation, value)
	ExpectWithOffset(1, workload().Patch(ctx, obj, client.RawPatch(types.MergePatchType, []byte(patch)),
		client.FieldOwner(kubectlFieldManager))).To(Succeed())
}

// rollingUpdateOf returns maxUnavailable and maxSurge of the rolling update of a DaemonSet or a Deployment, and the
// type of its strategy.
func rollingUpdateOf(obj client.Object) (string, *intstr.IntOrString, *intstr.IntOrString) {
	switch o := obj.(type) {
	case *appsv1.DaemonSet:
		if o.Spec.UpdateStrategy.RollingUpdate == nil {
			return string(o.Spec.UpdateStrategy.Type), nil, nil
		}
		return string(o.Spec.UpdateStrategy.Type), o.Spec.UpdateStrategy.RollingUpdate.MaxUnavailable,
			o.Spec.UpdateStrategy.RollingUpdate.MaxSurge
	case *appsv1.Deployment:
		if o.Spec.Strategy.RollingUpdate == nil {
			return string(o.Spec.Strategy.Type), nil, nil
		}
		return string(o.Spec.Strategy.Type), o.Spec.Strategy.RollingUpdate.MaxUnavailable,
			o.Spec.Strategy.RollingUpdate.MaxSurge
	}
	Fail(fmt.Sprintf("unexpected object %T", obj))
	return "", nil, nil
}

// oneNodeAtATime returns a function that fails unless a DaemonSet replaces its Pods one node at a time: a rolling
// update with maxUnavailable 1 and maxSurge 0 (CP-195).
func oneNodeAtATime(ctx context.Context, newObject func() client.Object) func() error {
	return func() error {
		obj := newObject()
		if err := getWorkload(ctx, obj); err != nil {
			return err
		}
		return oneNodeAtATimeOf(obj)
	}
}

// oneNodeAtATimeOf fails unless a DaemonSet as read has a rolling update with maxUnavailable 1 and maxSurge 0.
func oneNodeAtATimeOf(obj client.Object) error {
	strategy, unavailable, surge := rollingUpdateOf(obj)
	switch {
	case strategy != "RollingUpdate":
		return fmt.Errorf("%s has the strategy %q", harness.WorkloadObjectNameOf(obj), strategy)
	case unavailable == nil || unavailable.String() != "1":
		return fmt.Errorf("%s has maxUnavailable %v", harness.WorkloadObjectNameOf(obj), unavailable)
	case surge == nil || surge.String() != "0":
		return fmt.Errorf("%s has maxSurge %v", harness.WorkloadObjectNameOf(obj), surge)
	}
	return nil
}

// changeRollingUpdate changes maxUnavailable, and maxSurge when it is not nil, of the rolling update of a DaemonSet or
// a Deployment, as someone else would. obj is left as the API server answered the update, before the operator can put
// the fields back.
func changeRollingUpdate(ctx context.Context, obj client.Object, unavailable, surge *intstr.IntOrString) {
	harness.Change(ctx, workload(), obj, func() {
		switch o := obj.(type) {
		case *appsv1.DaemonSet:
			o.Spec.UpdateStrategy.RollingUpdate.MaxUnavailable = unavailable
			if surge != nil {
				// A DaemonSet takes a surge only with maxUnavailable 0.
				o.Spec.UpdateStrategy.RollingUpdate.MaxUnavailable = ptrTo(intstr.FromInt32(0))
				o.Spec.UpdateStrategy.RollingUpdate.MaxSurge = surge
			}
		case *appsv1.Deployment:
			o.Spec.Strategy.RollingUpdate.MaxUnavailable = unavailable
		}
	})
}

var _ = Describe("Replacing the Pods of an add-on", func() {
	var (
		ctx       context.Context
		namespace string
	)

	BeforeEach(func() {
		ctx = context.Background()
		harness.ResetFakes()
		namespace = harness.NewNamespace(ctx)
		deleteObjectsForJoining(ctx)
		deleteAddonObjects(ctx)
		deleteObjects(ctx, harness.TunnelObjects)
		availableWithEveryAddon(ctx, namespace)
	})

	AfterEach(func() {
		harness.ResetFakes()
	})

	for _, changed := range configuredAddons {
		It(fmt.Sprintf("[CP-193] changes the Pod template of %s, and only that one, within one minute when a "+
			"release writes other data into the ConfigMap %s, and changes no Pod template when it puts back a key "+
			"that someone else changed", changed.name(), changed.configMap), func() {
			before := podTemplatesOf(ctx)

			By("starting a release that writes other data into the ConfigMap " + changed.configMap)
			deadline := restartWithConfigData(changed.configMap).Add(writtenWithin)
			Eventually(func() (map[string]string, error) {
				cm, err := kubeSystemConfigMap(ctx, changed.configMap)
				return cm.Data, err
			}, time.Until(deadline), harness.Interval).Should(HaveKeyWithValue(otherConfigKey, otherConfigValue))
			Eventually(func() (int64, error) {
				p, err := podTemplateOf(ctx, changed)
				return p.generation, err
			}, time.Until(deadline), harness.Interval).Should(Equal(before[changed.name()].generation + 1))

			By("finding another Pod template of " + changed.name() + " only")
			waitForPass(namespace)
			waitForPass(namespace)
			after := podTemplatesOf(ctx)
			for _, a := range configuredAddons {
				name := a.name()
				if name == changed.name() {
					Expect(after[name].generation).To(Equal(before[name].generation+1),
						"%s changed once and only once", name)
					Expect(after[name].json()).NotTo(Equal(before[name].json()), "the Pod template of %s", name)
					continue
				}
				Expect(after[name].generation).To(Equal(before[name].generation), "%s kept its generation", name)
				Expect(after[name].json()).To(Equal(before[name].json()), "the Pod template of %s", name)
			}

			By("changing the key in the ConfigMap, which the operator puts back")
			cm := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Namespace: "kube-system", Name: changed.configMap}}
			harness.Change(ctx, workload(), cm, func() { cm.Data[otherConfigKey] = "changed by someone else" })
			Eventually(func() (map[string]string, error) {
				err := getWorkload(ctx, cm)
				return cm.Data, err
			}, writtenWithin, harness.Interval).Should(HaveKeyWithValue(otherConfigKey, otherConfigValue))
			waitForPass(namespace)
			Expect(podTemplatesOf(ctx)).To(Equal(after), "no Pod template changed")
		})
	}

	It("[CP-195] [CP-196] writes a rolling update of one node at a time for the DaemonSets kube-proxy and "+
		"konnectivity-agent, and keeps a ready Pod of the Deployment coredns, and puts these fields back within "+
		"one minute when someone else changes them", func() {
		kubeProxy, coreDNS, agents := configuredAddons[0].newObject, configuredAddons[1].newObject,
			configuredAddons[2].newObject

		By("reading the fields")
		for _, newObject := range []func() client.Object{kubeProxy, agents} {
			Expect(oneNodeAtATime(ctx, newObject)()).To(Succeed())
		}
		deployment := coreDNS()
		Expect(getWorkload(ctx, deployment)).To(Succeed())
		strategy, unavailable, _ := rollingUpdateOf(deployment)
		Expect(strategy).To(Equal("RollingUpdate"))
		Expect(unavailable).To(HaveValue(Equal(intstr.FromInt32(1))))
		Expect(deployment.(*appsv1.Deployment).Spec.Replicas).To(HaveValue(BeEquivalentTo(2)),
			"maxUnavailable 1 of two replicas keeps one ready")

		By("changing them as someone else")
		changedKubeProxy, changedAgents := kubeProxy(), agents()
		changeRollingUpdate(ctx, changedKubeProxy, ptrTo(intstr.FromInt32(2)), nil)
		changeRollingUpdate(ctx, changedAgents, nil, ptrTo(intstr.FromInt32(1)))
		changeRollingUpdate(ctx, coreDNS(), ptrTo(intstr.FromInt32(2)), nil)
		// What the API server answered to the change: the operator may put the fields back at any moment after it.
		Expect(oneNodeAtATimeOf(changedKubeProxy)).NotTo(Succeed())
		Expect(oneNodeAtATimeOf(changedAgents)).NotTo(Succeed())

		By("finding them put back")
		deadline := time.Now().Add(writtenWithin)
		Eventually(oneNodeAtATime(ctx, kubeProxy), time.Until(deadline), harness.Interval).Should(Succeed())
		Eventually(oneNodeAtATime(ctx, agents), time.Until(deadline), harness.Interval).Should(Succeed())
		Eventually(func() (*intstr.IntOrString, error) {
			deployment := coreDNS()
			err := getWorkload(ctx, deployment)
			_, unavailable, _ := rollingUpdateOf(deployment)
			return unavailable, err
		}, time.Until(deadline), harness.Interval).Should(HaveValue(Equal(intstr.FromInt32(1))))
	})

	It("[CP-197] changes no Pod template in ten passes and after a restart of the operator, and keeps the annotation "+
		"of `kubectl rollout restart` through passes, a restart, and a change of the configuration", func() {
		before, err := generationsOf(ctx)()
		Expect(err).NotTo(HaveOccurred())

		By("letting ten passes run")
		for range 10 {
			waitForPass(namespace)
		}
		Expect(generationsOf(ctx)()).To(Equal(before))

		By("restarting the operator")
		harness.RestartManager()
		waitForPass(namespace)
		waitForPass(namespace)
		Expect(generationsOf(ctx)()).To(Equal(before))

		By("restarting each add-on as `kubectl rollout restart` does")
		restarted := map[string]string{}
		for _, a := range configuredAddons {
			restarted[a.name()] = "2026-12-29T12:00:00Z"
			setRestartedAt(ctx, a, restarted[a.name()])
		}
		restartedGenerations, err := generationsOf(ctx)()
		Expect(err).NotTo(HaveOccurred())
		for name, generation := range restartedGenerations {
			Expect(generation).To(Equal(before[name]+1), "the restart of %s changed its Pod template", name)
		}
		expectRestartedAt := func() {
			GinkgoHelper()
			for _, a := range configuredAddons {
				p, err := podTemplateOf(ctx, a)
				Expect(err).NotTo(HaveOccurred())
				Expect(p.template.Annotations).To(HaveKeyWithValue(restartedAtAnnotation, restarted[a.name()]),
					"the annotation of the restart of %s", a.name())
			}
		}

		By("letting passes run")
		waitForPass(namespace)
		waitForPass(namespace)
		expectRestartedAt()
		Expect(generationsOf(ctx)()).To(Equal(restartedGenerations))

		By("restarting the operator")
		harness.RestartManager()
		waitForPass(namespace)
		waitForPass(namespace)
		expectRestartedAt()
		Expect(generationsOf(ctx)()).To(Equal(restartedGenerations))

		By("starting a release that writes other data into every ConfigMap of the add-ons")
		data := map[string]map[string]string{}
		for _, a := range configuredAddons {
			data[a.configMap] = map[string]string{otherConfigKey: otherConfigValue}
		}
		harness.RestartManagerWithAddonSources(&controlplane.AddonSources{ConfigData: data})
		DeferCleanup(func() { harness.RestartManagerWithAddonSources(nil) })
		want := map[string]int64{}
		for name, generation := range restartedGenerations {
			want[name] = generation + 1
		}
		Eventually(generationsOf(ctx), writtenWithin, harness.Interval).Should(Equal(want))
		waitForPass(namespace)
		waitForPass(namespace)
		expectRestartedAt()
		Expect(generationsOf(ctx)()).To(Equal(want), "each Pod template changed once, and not twice")
	})
})
