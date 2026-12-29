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

package controlplane

import (
	"context"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"

	"github.com/kkohtaka/kubernetesimal/test/envtest/controlplane/cptest"
	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
)

// These tests claim UPG-023 of docs/specs/upgrade/spec.md as far as envtest can show it. envtest runs no Pods, so they
// read what the operator gives a Pod of the API server for the time after it is asked to stop: how long it keeps
// accepting requests, how long it may take to complete them before it is killed, and how long the konnectivity server
// next to it stays. That no request fails while the Pods are replaced (UPG-022), and that a watch ends without an
// error and starts again from its resource version, can only be shown on a running cluster; the plan gives them to an
// end-to-end test.

const (
	// endpointLeaveTime is the time that an endpoint of a Pod that is asked to stop may take to leave the Service of
	// the control plane, after which no new connection reaches the Pod. In the kind cluster of the end-to-end tests it
	// took about a second, since kube-proxy writes its rules at most once a second; the rest is a margin for a
	// management cluster whose kube-proxy is slower. See "Stopping a Pod of the API server" in
	// docs/specs/upgrade/plan.md.
	endpointLeaveTime = 10 * time.Second
	// defaultRequestTimeout is the time that kube-apiserver gives a request without --request-timeout, which is also
	// the time that it waits for the requests that it accepted to complete once it stops accepting new ones.
	defaultRequestTimeout = 60 * time.Second
	// defaultGracePeriod is the time that a Pod without terminationGracePeriodSeconds gets to stop before it is
	// killed.
	defaultGracePeriod = 30 * time.Second
)

// preStopSleep returns how long the preStop hook of a container sleeps, or zero without such a hook. A hook that does
// anything else fails the test: none of the containers of the API server has a shell to run a command in.
func preStopSleep(container *corev1.Container) time.Duration {
	if container.Lifecycle == nil || container.Lifecycle.PreStop == nil {
		return 0
	}
	ExpectWithOffset(1, container.Lifecycle.PreStop.Sleep).NotTo(BeNil(),
		"the preStop hook of the container %s does something other than to sleep", container.Name)
	return time.Duration(container.Lifecycle.PreStop.Sleep.Seconds) * time.Second
}

// durationFlag returns the duration that a flag of kube-apiserver gives, or fallback when the flag is not given.
func durationFlag(flags map[string]string, name string, fallback time.Duration) time.Duration {
	value, ok := flags[name]
	if !ok {
		return fallback
	}
	d, err := time.ParseDuration(value)
	ExpectWithOffset(1, err).NotTo(HaveOccurred(), "the flag --%s=%s is not a duration", name, value)
	return d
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

var _ = Describe("Stopping a Pod of the API server of a control plane", func() {
	var (
		ctx      context.Context
		template *corev1.PodTemplateSpec
	)

	BeforeEach(func() {
		ctx = context.Background()
		harness.ResetFakes()
		namespace := harness.NewNamespace(ctx)
		e := cptest.ReadyEtcd(ctx, namespace)
		harness.NewControlPlane(ctx, namespace, "first", e.Name, "10.96.0.0/12")
		template = &cptest.APIServerDeployment(ctx, namespace).Spec.Template
	})

	AfterEach(func() {
		harness.ResetFakes()
	})

	It("[UPG-023] keeps a Pod of the API server accepting new requests for longer than its endpoint takes to leave "+
		"the Service, then lets it complete the requests that it accepted before it is killed, and keeps the "+
		"konnectivity server next to it for as long as it accepts new requests", func() {
		apiServer := cptest.APIServerContainer(template)
		flags := cptest.FlagsOf(apiServer)

		By("adding the time for which kube-apiserver goes on serving once it is asked to stop to that of a preStop " +
			"hook, which delays the request to stop")
		accepting := preStopSleep(apiServer) + durationFlag(flags, "shutdown-delay-duration", 0)
		Expect(accepting).To(BeNumerically(">=", endpointLeaveTime),
			"the Pod stops accepting requests %v after it is asked to stop, before its endpoint has left the Service",
			accepting)

		By("checking that the Pod is not killed while kube-apiserver completes the requests that it accepted")
		grace := defaultGracePeriod
		if template.Spec.TerminationGracePeriodSeconds != nil {
			grace = time.Duration(*template.Spec.TerminationGracePeriodSeconds) * time.Second
		}
		Expect(grace).To(BeNumerically(">=", accepting+durationFlag(flags, "request-timeout", defaultRequestTimeout)),
			"the Pod is killed %v after it is asked to stop", grace)

		By("checking that the konnectivity server, which carries every call of the API server into the workload " +
			"cluster, is asked to stop only once the API server accepts no new requests")
		Expect(preStopSleep(containerNamed(template, "konnectivity-server"))).To(BeNumerically(">=", accepting))
	})
})
