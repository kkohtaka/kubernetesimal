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
	"strings"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
)

// observed returns an observation of a control plane whose API server, controller manager, and scheduler report
// testReplicas replicas each as c, and whose workload cluster names workload.
func observed(apiServer, controllerManager, scheduler componentReplicas, workload string) versionObservation {
	return versionObservation{
		apiServer:         apiServer,
		controllerManager: controllerManager,
		scheduler:         scheduler,
		workload:          workload,
	}
}

// notReady returns what the Deployment of a component reports when its testReplicas replicas run version and none of
// them is ready.
func notReady(version string) componentReplicas {
	c := at(version, testReplicas)
	c.ready = 0
	return c
}

func TestPlanVersions(t *testing.T) {
	for _, tc := range []struct {
		claims       string
		name         string
		spec, status string
		observation  versionObservation
		want         versionPlan
	}{
		// A change that raises the version: the API server first, then the controller manager and the scheduler
		// together, then the workload cluster, each once the part before is done.
		{
			claims: "[CP-264] [CP-265]", name: "a raise begins with the API server",
			spec: "v1.38.0", status: "v1.37.0",
			observation: settled("v1.37.0"),
			want:        versionPlan{apiServer: "v1.38.0", controllerManager: "v1.37.0", scheduler: "v1.37.0"},
		},
		{
			claims: "[CP-264] [CP-265]", name: "a raise holds the others while replicas of the API server are replaced",
			spec: "v1.38.0", status: "v1.37.0",
			observation: observed(rolling("v1.38.0", 1), at("v1.37.0", testReplicas), at("v1.37.0", testReplicas),
				"v1.37.0"),
			want: versionPlan{apiServer: "v1.38.0", controllerManager: "v1.37.0", scheduler: "v1.37.0"},
		},
		{
			claims: "[CP-264] [CP-265]", name: "a raise holds the others while a new replica of the API server is not ready",
			spec: "v1.38.0", status: "v1.37.0",
			observation: observed(notReady("v1.38.0"), at("v1.37.0", testReplicas), at("v1.37.0", testReplicas),
				"v1.37.0"),
			want: versionPlan{apiServer: "v1.38.0", controllerManager: "v1.37.0", scheduler: "v1.37.0"},
		},
		{
			claims: "[CP-264] [CP-265]", name: "a raise holds the others while a replica of the old API server stops",
			spec: "v1.38.0", status: "v1.37.0",
			observation: func() versionObservation {
				o := observed(at("v1.38.0", testReplicas), at("v1.37.0", testReplicas), at("v1.37.0", testReplicas),
					"v1.37.0")
				o.apiServerStopping = true
				return o
			}(),
			want: versionPlan{apiServer: "v1.38.0", controllerManager: "v1.37.0", scheduler: "v1.37.0"},
		},
		{
			claims: "[CP-264] [CP-265]", name: "a raise changes the controller manager and the scheduler together once " +
				"the API server is done",
			spec: "v1.38.0", status: "v1.37.0",
			observation: observed(at("v1.38.0", testReplicas), at("v1.37.0", testReplicas), at("v1.37.0", testReplicas),
				"v1.37.0"),
			want: versionPlan{apiServer: "v1.38.0", controllerManager: "v1.38.0", scheduler: "v1.38.0"},
		},
		{
			claims: "[CP-264] [CP-265]", name: "a raise holds the workload cluster while the scheduler is not done",
			spec: "v1.38.0", status: "v1.37.0",
			observation: observed(at("v1.38.0", testReplicas), at("v1.38.0", testReplicas), rolling("v1.38.0", 1),
				"v1.37.0"),
			want: versionPlan{apiServer: "v1.38.0", controllerManager: "v1.38.0", scheduler: "v1.38.0"},
		},
		{
			claims: "[CP-264] [CP-265]", name: "a raise reaches the workload cluster once every part before is done",
			spec: "v1.38.0", status: "v1.37.0",
			observation: observed(at("v1.38.0", testReplicas), at("v1.38.0", testReplicas), at("v1.38.0", testReplicas),
				"v1.37.0"),
			want: versionPlan{apiServer: "v1.38.0", controllerManager: "v1.38.0", scheduler: "v1.38.0",
				workload: "v1.38.0"},
		},

		// A change that lowers the version goes the other way.
		{
			claims: "[CP-264] [CP-265]", name: "a change that lowers begins with the workload cluster",
			spec: "v1.37.1", status: "v1.37.2",
			observation: settled("v1.37.2"),
			want: versionPlan{apiServer: "v1.37.2", controllerManager: "v1.37.2", scheduler: "v1.37.2",
				workload: "v1.37.1"},
		},
		{
			claims: "[CP-264]", name: "a change that lowers holds the components while the workload cluster cannot be read",
			spec: "v1.37.1", status: "v1.37.2",
			observation: observed(at("v1.37.2", testReplicas), at("v1.37.2", testReplicas), at("v1.37.2", testReplicas),
				""),
			want: versionPlan{apiServer: "v1.37.2", controllerManager: "v1.37.2", scheduler: "v1.37.2",
				workload: "v1.37.1"},
		},
		{
			claims: "[CP-264] [CP-265]", name: "a change that lowers changes the controller manager and the scheduler " +
				"once the workload cluster names the version",
			spec: "v1.37.1", status: "v1.37.2",
			observation: observed(at("v1.37.2", testReplicas), at("v1.37.2", testReplicas), at("v1.37.2", testReplicas),
				"v1.37.1"),
			want: versionPlan{apiServer: "v1.37.2", controllerManager: "v1.37.1", scheduler: "v1.37.1",
				workload: "v1.37.1"},
		},
		{
			claims: "[CP-264] [CP-265]", name: "a change that lowers holds the API server while the controller manager " +
				"is not done",
			spec: "v1.37.1", status: "v1.37.2",
			observation: observed(at("v1.37.2", testReplicas), rolling("v1.37.1", 1), at("v1.37.1", testReplicas),
				"v1.37.1"),
			want: versionPlan{apiServer: "v1.37.2", controllerManager: "v1.37.1", scheduler: "v1.37.1",
				workload: "v1.37.1"},
		},
		{
			claims: "[CP-264] [CP-265]", name: "a change that lowers reaches the API server last",
			spec: "v1.37.1", status: "v1.37.2",
			observation: observed(at("v1.37.2", testReplicas), at("v1.37.1", testReplicas), at("v1.37.1", testReplicas),
				"v1.37.1"),
			want: versionPlan{apiServer: "v1.37.1", controllerManager: "v1.37.1", scheduler: "v1.37.1",
				workload: "v1.37.1"},
		},

		// A change in the middle of another one (CP-271).
		{
			claims: "[CP-264] [CP-271]", name: "a change back while the API server is replaced replaces only the API server",
			spec: "v1.37.0", status: "v1.37.0",
			observation: observed(rolling("v1.38.0", 1), at("v1.37.0", testReplicas), at("v1.37.0", testReplicas),
				"v1.37.0"),
			want: versionPlan{apiServer: "v1.37.0", controllerManager: "v1.37.0", scheduler: "v1.37.0",
				workload: "v1.37.0"},
		},
		{
			claims: "[CP-264] [CP-271]", name: "a change back while the controller manager is replaced lowers it before " +
				"the API server",
			spec: "v1.37.0", status: "v1.37.0",
			observation: observed(at("v1.38.0", testReplicas), rolling("v1.38.0", 1), at("v1.38.0", testReplicas),
				"v1.37.0"),
			want: versionPlan{apiServer: "v1.38.0", controllerManager: "v1.37.0", scheduler: "v1.37.0",
				workload: "v1.37.0"},
		},
		{
			claims: "[CP-264] [CP-271]", name: "a change to another patch version while the controller manager is " +
				"replaced holds every part while replicas of the controller manager of an earlier version are there",
			spec: "v1.38.1", status: "v1.37.0",
			observation: observed(at("v1.38.0", testReplicas), rolling("v1.38.0", 1), at("v1.38.0", testReplicas),
				"v1.37.0"),
			want: versionPlan{apiServer: "v1.38.0", controllerManager: "v1.38.0", scheduler: "v1.38.0"},
		},
		{
			claims: "[CP-264] [CP-271]", name: "a change to another patch version after the controller manager is " +
				"replaced raises the API server first and holds the controller manager where it is",
			spec: "v1.38.1", status: "v1.37.0",
			observation: observed(at("v1.38.0", testReplicas), at("v1.38.0", testReplicas), at("v1.38.0", testReplicas),
				"v1.37.0"),
			want: versionPlan{apiServer: "v1.38.1", controllerManager: "v1.38.0", scheduler: "v1.38.0"},
		},
		{
			claims: "[CP-264] [CP-271]", name: "a change to a version between those that replicas run moves the higher " +
				"replicas down and the lower ones up in the order of CP-264",
			spec: "v1.37.5", status: "v1.37.0",
			observation: observed(at("v1.38.0", testReplicas), rolling("v1.38.0", 1), at("v1.37.0", testReplicas),
				"v1.37.0"),
			want: versionPlan{apiServer: "v1.38.0", controllerManager: "v1.37.5", scheduler: "v1.37.5"},
		},

		// A new control plane, and one whose version does not change.
		{
			claims: "[CP-264] [CP-266]", name: "a new control plane gets spec.version everywhere",
			spec: "v1.37.0", status: "",
			observation: versionObservation{},
			want: versionPlan{apiServer: "v1.37.0", controllerManager: "v1.37.0", scheduler: "v1.37.0",
				workload: "v1.37.0"},
		},
		{
			claims: "[CP-264] [CP-266]", name: "a new control plane whose Deployments have one Pod template each gets " +
				"spec.version in the workload cluster before they report",
			spec: "v1.37.0", status: "",
			observation: observed(componentReplicas{exists: true, version: "v1.37.0", soleTemplate: true},
				componentReplicas{exists: true, version: "v1.37.0", soleTemplate: true},
				componentReplicas{exists: true, version: "v1.37.0", soleTemplate: true}, ""),
			want: versionPlan{apiServer: "v1.37.0", controllerManager: "v1.37.0", scheduler: "v1.37.0",
				workload: "v1.37.0"},
		},
		{
			claims: "[CP-272]", name: "a control plane whose version does not change keeps it everywhere",
			spec: "v1.37.0", status: "v1.37.0",
			observation: settled("v1.37.0"),
			want: versionPlan{apiServer: "v1.37.0", controllerManager: "v1.37.0", scheduler: "v1.37.0",
				workload: "v1.37.0"},
		},
		{
			claims: "[CP-274]", name: "a control plane of the release before keeps the versions of its Pod templates",
			spec: "v1.37.0", status: "v1.37.0",
			observation: observed(rolling("v1.37.0", 1), at("v1.37.0", testReplicas), at("v1.37.0", testReplicas), ""),
			want:        versionPlan{apiServer: "v1.37.0", controllerManager: "v1.37.0", scheduler: "v1.37.0"},
		},
	} {
		t.Run(tc.claims+" "+tc.name, func(t *testing.T) {
			o := tc.observation
			got := planVersions(tc.spec, tc.status, &o)
			if got != tc.want {
				t.Fatalf("planVersions() = %+v, want %+v", got, tc.want)
			}
			// No plan gives a part a version that breaks the order of CP-264 against what the others run.
			if higherVersion(got.controllerManager, o.apiServer.version) && o.apiServer.exists &&
				got.controllerManager != o.controllerManager.version {
				t.Errorf("the controller manager would run %s above the API server at %s", got.controllerManager,
					o.apiServer.version)
			}
		})
	}
}

func TestVersionChangeNotProgressing(t *testing.T) {
	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	stalled := func(c componentReplicas) componentReplicas {
		c.stalled = true
		return c
	}
	completed := func(c componentReplicas, ago time.Duration) componentReplicas {
		c.completedAt = now.Add(-ago)
		return c
	}
	for _, tc := range []struct {
		name          string
		spec, status  string
		observation   versionObservation
		progress      versionProgress
		wantReason    string
		wantInMessage []string
	}{
		{
			name: "NotProgressing when the API server reports that its roll has not progressed",
			spec: "v1.38.0", status: "v1.37.0",
			observation: observed(stalled(rolling("v1.38.0", 1)), at("v1.37.0", testReplicas),
				at("v1.37.0", testReplicas), "v1.37.0"),
			progress:   versionProgress{now: now, changedAt: now.Add(-20 * time.Minute)},
			wantReason: kubernetesimalv1alpha1.ControlPlaneReasonNotProgressing,
			wantInMessage: []string{"API server", "1 of 2", "v1.38.0", "v1.37.0",
				"namespace of the ControlPlane object"},
		},
		{
			name: "UpdatingAPIServer while the API server progresses",
			spec: "v1.38.0", status: "v1.37.0",
			observation: observed(rolling("v1.38.0", 1), at("v1.37.0", testReplicas), at("v1.37.0", testReplicas),
				"v1.37.0"),
			progress:   versionProgress{now: now, changedAt: now.Add(-20 * time.Minute)},
			wantReason: kubernetesimalv1alpha1.ControlPlaneReasonUpdatingAPIServer,
		},
		{
			name: "NotProgressing when a replica of the old API server is still stopping ten minutes after the API " +
				"server was done",
			spec: "v1.38.0", status: "v1.37.0",
			observation: func() versionObservation {
				o := observed(completed(at("v1.38.0", testReplicas), 11*time.Minute), at("v1.37.0", testReplicas),
					at("v1.37.0", testReplicas), "v1.37.0")
				o.apiServerStopping = true
				return o
			}(),
			progress:      versionProgress{now: now, changedAt: now.Add(-20 * time.Minute)},
			wantReason:    kubernetesimalv1alpha1.ControlPlaneReasonNotProgressing,
			wantInMessage: []string{"API server", "still stopping"},
		},
		{
			name: "UpdatingAPIServer while a replica of the old API server stops, within ten minutes",
			spec: "v1.38.0", status: "v1.37.0",
			observation: func() versionObservation {
				o := observed(completed(at("v1.38.0", testReplicas), 9*time.Minute), at("v1.37.0", testReplicas),
					at("v1.37.0", testReplicas), "v1.37.0")
				o.apiServerStopping = true
				return o
			}(),
			progress:   versionProgress{now: now, changedAt: now.Add(-20 * time.Minute)},
			wantReason: kubernetesimalv1alpha1.ControlPlaneReasonUpdatingAPIServer,
		},
		{
			name: "NotProgressing when the scheduler reports that its roll has not progressed",
			spec: "v1.38.0", status: "v1.37.0",
			observation: observed(at("v1.38.0", testReplicas), at("v1.38.0", testReplicas),
				stalled(rolling("v1.38.0", 1)), "v1.37.0"),
			progress:      versionProgress{now: now, changedAt: now.Add(-20 * time.Minute)},
			wantReason:    kubernetesimalv1alpha1.ControlPlaneReasonNotProgressing,
			wantInMessage: []string{"controller manager and the scheduler", "1 of 2"},
		},
		{
			name: "NotProgressing when the workload cluster is not written ten minutes after the scheduler was done",
			spec: "v1.38.0", status: "v1.37.0",
			observation: observed(completed(at("v1.38.0", testReplicas), 30*time.Minute),
				completed(at("v1.38.0", testReplicas), 12*time.Minute),
				completed(at("v1.38.0", testReplicas), 11*time.Minute), "v1.37.0"),
			progress: versionProgress{now: now, changedAt: now.Add(-40 * time.Minute),
				addonsReason: kubernetesimalv1alpha1.ControlPlaneReasonWorkloadUnreachable},
			wantReason:    kubernetesimalv1alpha1.ControlPlaneReasonNotProgressing,
			wantInMessage: []string{"workload cluster", kubernetesimalv1alpha1.ControlPlaneReasonWorkloadUnreachable},
		},
		{
			name: "UpdatingWorkloadCluster within ten minutes after the scheduler was done",
			spec: "v1.38.0", status: "v1.37.0",
			observation: observed(completed(at("v1.38.0", testReplicas), 30*time.Minute),
				completed(at("v1.38.0", testReplicas), 12*time.Minute),
				completed(at("v1.38.0", testReplicas), 9*time.Minute), "v1.37.0"),
			progress: versionProgress{now: now, changedAt: now.Add(-40 * time.Minute),
				addonsReason: kubernetesimalv1alpha1.ControlPlaneReasonWorkloadUnreachable},
			wantReason: kubernetesimalv1alpha1.ControlPlaneReasonUpdatingWorkloadCluster,
		},
		{
			name: "NotProgressing when a change that lowers does not reach the workload cluster within ten minutes",
			spec: "v1.37.1", status: "v1.37.2",
			observation: settled("v1.37.2"),
			progress: versionProgress{now: now, changedAt: now.Add(-11 * time.Minute),
				addonsReason: kubernetesimalv1alpha1.ControlPlaneReasonAddressRangeOverlap},
			wantReason:    kubernetesimalv1alpha1.ControlPlaneReasonNotProgressing,
			wantInMessage: []string{"workload cluster", kubernetesimalv1alpha1.ControlPlaneReasonAddressRangeOverlap},
		},
		{
			name: "UpdatingWorkloadCluster when a change that lowers was made less than ten minutes ago",
			spec: "v1.37.1", status: "v1.37.2",
			observation: settled("v1.37.2"),
			progress: versionProgress{now: now, changedAt: now.Add(-9 * time.Minute),
				addonsReason: kubernetesimalv1alpha1.ControlPlaneReasonAddressRangeOverlap},
			wantReason: kubernetesimalv1alpha1.ControlPlaneReasonUpdatingWorkloadCluster,
		},
		{
			name: "UpToDate wins over a Deployment that once did not progress",
			spec: "v1.38.0", status: "v1.38.0",
			observation: observed(stalled(at("v1.38.0", testReplicas)), at("v1.38.0", testReplicas),
				at("v1.38.0", testReplicas), "v1.38.0"),
			progress:   versionProgress{now: now, changedAt: now.Add(-20 * time.Minute)},
			wantReason: kubernetesimalv1alpha1.ControlPlaneReasonUpToDate,
		},
		{
			name: "Deleting wins over NotProgressing",
			spec: "v1.38.0", status: "v1.37.0",
			observation: observed(stalled(rolling("v1.38.0", 1)), at("v1.37.0", testReplicas),
				at("v1.37.0", testReplicas), "v1.37.0"),
			progress:   versionProgress{now: now, changedAt: now.Add(-20 * time.Minute), deleting: true},
			wantReason: kubernetesimalv1alpha1.ControlPlaneReasonDeleting,
		},
	} {
		t.Run("[CP-267] [CP-268] "+tc.name, func(t *testing.T) {
			o := tc.observation
			status, reason, message := versionCondition(tc.spec, tc.status, testReplicas, &o, tc.progress)
			if reason != tc.wantReason {
				t.Fatalf("versionCondition() = %s, %s, %q, want the reason %s", status, reason, message, tc.wantReason)
			}
			wantStatus := metav1.ConditionFalse
			if reason == kubernetesimalv1alpha1.ControlPlaneReasonUpToDate {
				wantStatus = metav1.ConditionTrue
			}
			if status != wantStatus {
				t.Errorf("the status is %s, want %s", status, wantStatus)
			}
			for _, want := range tc.wantInMessage {
				if !strings.Contains(message, want) {
					t.Errorf("the message %q does not contain %q", message, want)
				}
			}
		})
	}
}

func TestEarlierVersions(t *testing.T) {
	for _, tc := range []struct {
		name    string
		c       componentReplicas
		version string
		want    []string
	}{
		{name: "nothing for a Deployment that does not exist", c: componentReplicas{}, version: "v1.38.0"},
		{name: "nothing while the version stays and every replica runs it", c: at("v1.37.0", testReplicas),
			version: "v1.37.0"},
		{name: "the version of the Pod template that a change replaces", c: at("v1.37.0", testReplicas),
			version: "v1.38.0", want: []string{"v1.37.0"}},
		{name: "what was recorded, while not every replica is of the Pod template",
			c: func() componentReplicas {
				c := rolling("v1.38.0", 1)
				c.earlier = []string{"v1.37.0"}
				return c
			}(),
			version: "v1.38.1", want: []string{"v1.37.0", "v1.38.0"}},
		{name: "what was recorded, while the version stays and not every replica is of the Pod template",
			c: func() componentReplicas {
				c := rolling("v1.38.0", 1)
				c.earlier = []string{"v1.37.0"}
				return c
			}(),
			version: "v1.38.0", want: []string{"v1.37.0"}},
		{name: "nothing of what was recorded once every replica is of the Pod template",
			c: func() componentReplicas {
				c := at("v1.38.0", testReplicas)
				c.earlier = []string{"v1.37.0"}
				return c
			}(),
			version: "v1.38.0"},
		{name: "not the version that the Pod template goes back to",
			c: func() componentReplicas {
				c := rolling("v1.38.0", 1)
				c.earlier = []string{"v1.37.0"}
				return c
			}(),
			version: "v1.37.0", want: []string{"v1.38.0"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := earlierVersions(tc.c, tc.version)
			if strings.Join(got, ",") != strings.Join(tc.want, ",") {
				t.Fatalf("earlierVersions() = %v, want %v", got, tc.want)
			}
		})
	}
}
