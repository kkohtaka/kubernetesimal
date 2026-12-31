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

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
)

// at returns what the Deployment of a component reports when it has n replicas, every one of them of its Pod
// template, which runs version, and ready.
func at(version string, n int32) componentReplicas {
	return componentReplicas{exists: true, version: version, uniform: true, replicas: n, updated: n, ready: n}
}

// testReplicas is spec.replicas of the control planes of these tests.
const testReplicas = 2

// rolling returns what the Deployment of a component reports while it replaces its testReplicas replicas with
// replicas of the version of its Pod template, of which updated are there and ready.
func rolling(version string, updated int32) componentReplicas {
	return componentReplicas{exists: true, version: version, replicas: testReplicas + 1, updated: updated,
		ready: testReplicas}
}

// settled returns an observation of a control plane whose three components have testReplicas replicas of version
// each, and whose workload cluster names version.
func settled(version string) versionObservation {
	return versionObservation{
		apiServer:         at(version, testReplicas),
		controllerManager: at(version, testReplicas),
		scheduler:         at(version, testReplicas),
		workload:          version,
	}
}

func TestReportedVersion(t *testing.T) {
	for _, tc := range []struct {
		name     string
		answered string
		change   func(*versionObservation)
		want     string
	}{
		{
			name:     "every replica runs the answered version and the workload cluster names it",
			answered: "v1.37.0",
			want:     "v1.37.0",
		},
		{
			name:     "replicas that run the answered version need not be ready",
			answered: "v1.37.0",
			change: func(o *versionObservation) {
				o.apiServer.ready, o.controllerManager.ready, o.scheduler.ready = 1, 0, 0
			},
			want: "v1.37.0",
		},
		{
			name:     "the API server answers with another version than its replicas run",
			answered: "v1.36.8",
		},
		{
			name:     "the API server answers with a version that has a suffix",
			answered: "v1.37.0-rc.1",
			change: func(o *versionObservation) {
				*o = settled("v1.37.0-rc.1")
			},
		},
		{
			name:     "the API server answers with a version that is not of the form vMAJOR.MINOR.PATCH",
			answered: "1.37.0",
			change: func(o *versionObservation) {
				*o = settled("1.37.0")
			},
		},
		{
			name:     "the API server does not answer",
			answered: "",
		},
		{
			name:     "replicas of the API server of another version are still there",
			answered: "v1.37.0",
			change:   func(o *versionObservation) { o.apiServer = rolling("v1.37.0", 2) },
		},
		{
			name:     "a replica of the API server of another version is still stopping",
			answered: "v1.37.0",
			change:   func(o *versionObservation) { o.apiServerStopping = true },
		},
		{
			name:     "the controller manager runs another version",
			answered: "v1.37.0",
			change:   func(o *versionObservation) { o.controllerManager = at("v1.36.8", 2) },
		},
		{
			name:     "replicas of the scheduler of another version are still there",
			answered: "v1.37.0",
			change:   func(o *versionObservation) { o.scheduler = rolling("v1.37.0", 1) },
		},
		{
			name:     "the scheduler has fewer replicas than spec.replicas",
			answered: "v1.37.0",
			change:   func(o *versionObservation) { o.scheduler = at("v1.37.0", 1) },
		},
		{
			name:     "the API server has more replicas than spec.replicas",
			answered: "v1.37.0",
			change:   func(o *versionObservation) { o.apiServer = at("v1.37.0", 3) },
		},
		{
			name:     "the controller manager does not exist",
			answered: "v1.37.0",
			change:   func(o *versionObservation) { o.controllerManager = componentReplicas{} },
		},
		{
			name:     "the workload cluster names another version",
			answered: "v1.37.0",
			change:   func(o *versionObservation) { o.workload = "v1.36.8" },
		},
		{
			name:     "the version in the workload cluster is not known",
			answered: "v1.37.0",
			change:   func(o *versionObservation) { o.workload = "" },
		},
	} {
		t.Run("[CP-061] "+tc.name, func(t *testing.T) {
			o := settled("v1.37.0")
			if tc.change != nil {
				tc.change(&o)
			}
			got, ok := reportedVersion(tc.answered, 2, &o)
			if tc.want == "" {
				if ok {
					t.Fatalf("reportedVersion(%q) = %q, want none", tc.answered, got)
				}
				return
			}
			if !ok || got != tc.want {
				t.Fatalf("reportedVersion(%q) = %q, %v, want %q", tc.answered, got, ok, tc.want)
			}
		})
	}
}

func TestVersionUpToDate(t *testing.T) {
	for _, tc := range []struct {
		name          string
		spec, status  string
		deleting      bool
		observation   func() versionObservation
		wantStatus    metav1.ConditionStatus
		wantReason    string
		wantInMessage []string
	}{
		{
			name:        "Deleting comes first, also when everything runs spec.version",
			spec:        "v1.37.0",
			status:      "v1.37.0",
			deleting:    true,
			observation: func() versionObservation { return settled("v1.37.0") },
			wantStatus:  metav1.ConditionFalse,
			wantReason:  kubernetesimalv1alpha1.ControlPlaneReasonDeleting,
		},
		{
			name:        "Deleting comes before a change that is in progress",
			spec:        "v1.37.0",
			status:      "v1.36.8",
			deleting:    true,
			observation: func() versionObservation { return settled("v1.36.8") },
			wantStatus:  metav1.ConditionFalse,
			wantReason:  kubernetesimalv1alpha1.ControlPlaneReasonDeleting,
		},
		{
			name:        "UpToDate while status.version, every replica, and the workload cluster have spec.version",
			spec:        "v1.37.0",
			status:      "v1.37.0",
			observation: func() versionObservation { return settled("v1.37.0") },
			wantStatus:  metav1.ConditionTrue,
			wantReason:  kubernetesimalv1alpha1.ControlPlaneReasonUpToDate,
		},
		{
			name:   "UpToDate does not need the replicas to be ready",
			spec:   "v1.37.0",
			status: "v1.37.0",
			observation: func() versionObservation {
				o := settled("v1.37.0")
				o.apiServer.ready, o.scheduler.ready = 1, 0
				return o
			},
			wantStatus: metav1.ConditionTrue,
			wantReason: kubernetesimalv1alpha1.ControlPlaneReasonUpToDate,
		},
		{
			name:   "UpToDate while the workload cluster cannot be read, which was told status.version last",
			spec:   "v1.37.0",
			status: "v1.37.0",
			observation: func() versionObservation {
				o := settled("v1.37.0")
				o.workload = ""
				return o
			},
			wantStatus: metav1.ConditionTrue,
			wantReason: kubernetesimalv1alpha1.ControlPlaneReasonUpToDate,
		},
		{
			name:   "a raise is at the API server while replicas of the old version are there",
			spec:   "v1.37.0",
			status: "v1.36.8",
			observation: func() versionObservation {
				o := settled("v1.36.8")
				o.apiServer = rolling("v1.37.0", 1)
				return o
			},
			wantStatus:    metav1.ConditionFalse,
			wantReason:    kubernetesimalv1alpha1.ControlPlaneReasonUpdatingAPIServer,
			wantInMessage: []string{"v1.37.0", "v1.36.8", "API server", "1 of 2"},
		},
		{
			name:   "a raise is at the API server before its replicas are replaced",
			spec:   "v1.37.0",
			status: "v1.36.8",
			observation: func() versionObservation {
				return settled("v1.36.8")
			},
			wantStatus:    metav1.ConditionFalse,
			wantReason:    kubernetesimalv1alpha1.ControlPlaneReasonUpdatingAPIServer,
			wantInMessage: []string{"v1.37.0", "v1.36.8", "API server", "0 of 2"},
		},
		{
			name:   "a raise is at the API server while a replica of the old version is stopping",
			spec:   "v1.37.0",
			status: "v1.36.8",
			observation: func() versionObservation {
				o := settled("v1.36.8")
				o.apiServer = at("v1.37.0", 2)
				o.apiServerStopping = true
				return o
			},
			wantStatus: metav1.ConditionFalse,
			wantReason: kubernetesimalv1alpha1.ControlPlaneReasonUpdatingAPIServer,
		},
		{
			name:   "a raise is at the API server while a new replica is not ready",
			spec:   "v1.37.0",
			status: "v1.36.8",
			observation: func() versionObservation {
				o := settled("v1.36.8")
				o.apiServer = at("v1.37.0", 2)
				o.apiServer.ready = 1
				return o
			},
			wantStatus: metav1.ConditionFalse,
			wantReason: kubernetesimalv1alpha1.ControlPlaneReasonUpdatingAPIServer,
		},
		{
			name:   "a raise is at the controller manager and the scheduler once the API server is done",
			spec:   "v1.37.0",
			status: "v1.36.8",
			observation: func() versionObservation {
				o := settled("v1.36.8")
				o.apiServer = at("v1.37.0", 2)
				o.controllerManager = rolling("v1.37.0", 1)
				return o
			},
			wantStatus: metav1.ConditionFalse,
			wantReason: kubernetesimalv1alpha1.ControlPlaneReasonUpdatingControllerManagerAndScheduler,
			wantInMessage: []string{"v1.37.0", "v1.36.8", "controller manager", "1 of 2", "scheduler",
				"0 of 2"},
		},
		{
			name:   "a raise is at the workload cluster once every replica runs spec.version",
			spec:   "v1.37.0",
			status: "v1.36.8",
			observation: func() versionObservation {
				o := settled("v1.37.0")
				o.workload = "v1.36.8"
				return o
			},
			wantStatus:    metav1.ConditionFalse,
			wantReason:    kubernetesimalv1alpha1.ControlPlaneReasonUpdatingWorkloadCluster,
			wantInMessage: []string{"v1.37.0", "v1.36.8", "workload cluster"},
		},
		{
			name:   "a raise is at the workload cluster while every part is done and status.version is not spec.version",
			spec:   "v1.37.0",
			status: "v1.36.8",
			observation: func() versionObservation {
				return settled("v1.37.0")
			},
			wantStatus:    metav1.ConditionFalse,
			wantReason:    kubernetesimalv1alpha1.ControlPlaneReasonUpdatingWorkloadCluster,
			wantInMessage: []string{"v1.37.0", "v1.36.8"},
		},
		{
			name:   "a change that lowers the patch version is at the workload cluster first",
			spec:   "v1.37.1",
			status: "v1.37.2",
			observation: func() versionObservation {
				return settled("v1.37.2")
			},
			wantStatus:    metav1.ConditionFalse,
			wantReason:    kubernetesimalv1alpha1.ControlPlaneReasonUpdatingWorkloadCluster,
			wantInMessage: []string{"v1.37.1", "v1.37.2"},
		},
		{
			name:   "a change that lowers the patch version is at the controller manager and the scheduler next",
			spec:   "v1.37.1",
			status: "v1.37.2",
			observation: func() versionObservation {
				o := settled("v1.37.2")
				o.workload = "v1.37.1"
				return o
			},
			wantStatus: metav1.ConditionFalse,
			wantReason: kubernetesimalv1alpha1.ControlPlaneReasonUpdatingControllerManagerAndScheduler,
		},
		{
			name:   "a change that lowers the patch version is at the API server last",
			spec:   "v1.37.1",
			status: "v1.37.2",
			observation: func() versionObservation {
				o := settled("v1.37.1")
				o.apiServer = rolling("v1.37.1", 1)
				return o
			},
			wantStatus: metav1.ConditionFalse,
			wantReason: kubernetesimalv1alpha1.ControlPlaneReasonUpdatingAPIServer,
		},
		{
			name:   "a change back to status.version is at the API server while replicas of the abandoned version are there",
			spec:   "v1.36.8",
			status: "v1.36.8",
			observation: func() versionObservation {
				o := settled("v1.36.8")
				o.apiServer = rolling("v1.36.8", 1)
				return o
			},
			wantStatus: metav1.ConditionFalse,
			wantReason: kubernetesimalv1alpha1.ControlPlaneReasonUpdatingAPIServer,
		},
	} {
		t.Run("[CP-267] "+tc.name, func(t *testing.T) {
			o := tc.observation()
			status, reason, message := versionUpToDate(tc.spec, tc.status, 2, tc.deleting, &o)
			if status != tc.wantStatus || reason != tc.wantReason {
				t.Fatalf("versionUpToDate() = %s, %s, %q, want %s, %s", status, reason, message, tc.wantStatus,
					tc.wantReason)
			}
			if message == "" {
				t.Fatal("the message is empty")
			}
			for _, want := range tc.wantInMessage {
				if !strings.Contains(message, want) {
					t.Errorf("the message %q does not contain %q", message, want)
				}
			}
		})
	}
}
