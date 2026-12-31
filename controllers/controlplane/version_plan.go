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
	"fmt"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
)

// notProgressingAfter is how long the part that a change of the version is at may make no progress before the
// condition VersionUpToDate has the reason NotProgressing (CP-268).
const notProgressingAfter = 10 * time.Minute

// versionPlan is the version that each part of a control plane is to be written with in a pass: the image of each
// component, and the version in the workload cluster, which is "" while it is to keep the version that it has.
type versionPlan struct {
	apiServer, controllerManager, scheduler, workload string
}

// allAtLeast reports whether every replica of a component that counts is known to run a version that is not lower
// than a version. A component without a Deployment has no replica.
func (c componentReplicas) allAtLeast(version string) bool {
	return !c.exists || (c.known() && !higherVersion(version, c.version))
}

// allAtMost reports whether every replica of a component that counts is known to run a version that is not higher
// than a version.
func (c componentReplicas) allAtMost(version string) bool {
	return !c.exists || (c.known() && !higherVersion(c.version, version))
}

// doneAt reports whether a component has replicas, every one of them that counts runs a version, and each of them is
// ready. Without the number of replicas of the specification, it counts the replicas that the Deployment reports.
func (c componentReplicas) doneAt(version string) bool {
	return c.replicas > 0 && c.done(version, c.replicas)
}

// apiServerAllAtLeast reports whether every replica of the API server that counts, the ones that are stopping too, is
// known to run a version that is not lower than a version.
func (o *versionObservation) apiServerAllAtLeast(version string) bool {
	return o.apiServer.allAtLeast(version) && (!o.apiServer.exists || !o.apiServerStopping)
}

// workloadAtMost reports whether the version in the workload cluster is not higher than a version. While it is not
// known, it is taken to be the highest version that it can have: status.version, which the operator wrote there
// last, or a version that a Pod template names, which the operator may have written there before it restarted.
func (o *versionObservation) workloadAtMost(status, version string) bool {
	return !higherVersion(o.workloadBound(status), version)
}

// workloadBound returns the version in the workload cluster, or the highest version that it can have while it is not
// known.
func (o *versionObservation) workloadBound(status string) string {
	if o.workload != "" {
		return o.workload
	}
	bound := status
	for _, c := range o.components() {
		if c.exists && (bound == "" || higherVersion(c.version, bound)) {
			bound = c.version
		}
	}
	return bound
}

// planVersions returns the version that each part of a control plane with a spec.version and a status.version, or ""
// while it is not set, is to be written with, so that CP-264 holds whatever the replicas run: a part gets
// spec.version once the parts that it depends on allow it (CP-265), and keeps the version that it has otherwise.
func planVersions(spec, status string, o *versionObservation) versionPlan {
	return versionPlan{
		apiServer:         planAPIServer(spec, status, o),
		controllerManager: planLeaderElected(spec, status, o, o.controllerManager),
		scheduler:         planLeaderElected(spec, status, o, o.scheduler),
		workload:          planWorkload(spec, status, o),
	}
}

// planAPIServer returns the version of the Pod template of the API server. It is raised to spec.version while no
// replica of the controller manager or of the scheduler, and not the version in the workload cluster, is higher than
// spec.version, and lowered to it once the controller manager and the scheduler are done at spec.version and the
// workload cluster is not higher.
func planAPIServer(spec, status string, o *versionObservation) string {
	a := o.apiServer
	if a.exists && a.version == spec {
		return spec
	}
	var allowed bool
	if !a.exists || higherVersion(spec, a.version) {
		allowed = o.controllerManager.allAtMost(spec) && o.scheduler.allAtMost(spec) && o.workloadAtMost(status, spec)
	} else {
		allowed = o.controllerManager.doneAt(spec) && o.scheduler.doneAt(spec) && o.workloadAtMost(status, spec)
	}
	switch {
	case allowed:
		return spec
	case a.exists:
		return a.version
	}
	// A Deployment of the API server that is gone comes back with a version that no other part is above.
	keep := o.workloadBound(status)
	for _, c := range []componentReplicas{o.controllerManager, o.scheduler} {
		if c.exists && higherVersion(c.version, keep) {
			keep = c.version
		}
	}
	if keep == "" {
		return spec
	}
	return keep
}

// planLeaderElected returns the version of the Pod template of the controller manager or of the scheduler, which are
// changed together. They get spec.version while every replica of the API server is known to run spec.version or a
// higher version and the workload cluster is not higher, and, when either of them is raised, once the API server is
// done.
func planLeaderElected(spec, status string, o *versionObservation, c componentReplicas) string {
	allowed := o.apiServerAllAtLeast(spec) && o.workloadAtMost(status, spec)
	if allowed && (raises(spec, o.controllerManager) || raises(spec, o.scheduler)) {
		a := o.apiServer
		allowed = a.doneAt(a.version) && !higherVersion(spec, a.version) && !o.apiServerStopping
	}
	switch {
	case allowed:
		return spec
	case c.exists:
		return c.version
	case status != "":
		return status
	}
	return spec
}

// raises reports whether writing a version into the Pod template of a component raises it.
func raises(version string, c componentReplicas) bool {
	return !c.exists || higherVersion(version, c.version)
}

// planWorkload returns the version to write into the workload cluster, or "" while it is to keep the version that it
// has. It is raised to spec.version once every component is done at spec.version, and lowered to it while no replica
// of a component is known to run a lower version.
func planWorkload(spec, status string, o *versionObservation) string {
	if o.workload == spec {
		return spec
	}
	allAtLeast := o.apiServerAllAtLeast(spec) && o.controllerManager.allAtLeast(spec) &&
		o.scheduler.allAtLeast(spec)
	if higherVersion(o.workloadBound(status), spec) {
		if allAtLeast {
			return spec
		}
		return ""
	}
	// A new control plane gets spec.version from its first write (CP-266).
	if allAtLeast && (status == "" ||
		o.apiServer.doneAt(spec) && o.controllerManager.doneAt(spec) && o.scheduler.doneAt(spec)) {
		return spec
	}
	return ""
}

// versionProgress is what the condition VersionUpToDate depends on besides the replicas: the time of the pass, the
// time at which the change of the version was made, the reason of the condition AddonsReady, and whether the
// ControlPlane object is being deleted.
type versionProgress struct {
	now, changedAt time.Time
	addonsReason   string
	deleting       bool
}

// versionCondition returns the status, the reason, and the message of the condition VersionUpToDate, by the table of
// CP-267, with the reason NotProgressing while the part that the change is at has made no progress for ten minutes
// (CP-268).
func versionCondition(
	spec, status string,
	replicas int32,
	o *versionObservation,
	p versionProgress,
) (metav1.ConditionStatus, string, string) {
	conditionStatus, reason, message := versionUpToDate(spec, status, replicas, p.deleting, o)
	prefix := fmt.Sprintf("spec.version is %s and the control plane is at %s: ", spec, status)
	switch reason {
	case kubernetesimalv1alpha1.ControlPlaneReasonUpdatingAPIServer:
		a := o.apiServer
		since := latest(p.changedAt, a.completedAt)
		if a.stalled || o.apiServerStopping && p.now.Sub(since) >= notProgressingAfter {
			return metav1.ConditionFalse, kubernetesimalv1alpha1.ControlPlaneReasonNotProgressing, prefix +
				fmt.Sprintf("the API server has made no progress for ten minutes: %d of %d replicas run %s, and "+
					"%d replicas are ready", a.running(spec), replicas, spec, a.ready) + stoppingNote(o) +
				"; the Pods of the API server in the namespace of the ControlPlane object show why they do not " +
				"start, such as an image that cannot be pulled"
		}
	case kubernetesimalv1alpha1.ControlPlaneReasonUpdatingControllerManagerAndScheduler:
		cm, s := o.controllerManager, o.scheduler
		if cm.stalled || s.stalled {
			return metav1.ConditionFalse, kubernetesimalv1alpha1.ControlPlaneReasonNotProgressing, prefix +
				fmt.Sprintf("the controller manager and the scheduler have made no progress for ten minutes: %d of "+
					"%d replicas of the controller manager and %d of %d replicas of the scheduler run %s, and %d "+
					"and %d replicas of them are ready; the Pods of the controller manager and of the scheduler "+
					"in the namespace of the ControlPlane object show why they do not start, such as an image "+
					"that cannot be pulled", cm.running(spec), replicas, s.running(spec), replicas, spec,
					cm.ready, s.ready)
		}
	case kubernetesimalv1alpha1.ControlPlaneReasonUpdatingWorkloadCluster:
		workload := o.workload
		if workload == "" {
			workload = status
		}
		if workload == spec {
			break
		}
		since := p.changedAt
		if !lowers(spec, status, o) {
			since = latest(since, latest(o.controllerManager.completedAt, o.scheduler.completedAt))
		}
		if p.now.Sub(since) >= notProgressingAfter {
			return metav1.ConditionFalse, kubernetesimalv1alpha1.ControlPlaneReasonNotProgressing, prefix +
				fmt.Sprintf("the version in the workload cluster has not been changed to %s for ten minutes: the "+
					"operator has not written it into the workload cluster, and the condition AddonsReady has the "+
					"reason %s", spec, p.addonsReason)
		}
	}
	return conditionStatus, reason, message
}

// latest returns the later of two times.
func latest(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}
