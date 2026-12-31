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
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	appsv1ac "k8s.io/client-go/applyconfigurations/apps/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/yaml"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	k8s_deployment "github.com/kkohtaka/kubernetesimal/k8s/deployment"
	k8s_object "github.com/kkohtaka/kubernetesimal/k8s/object"
)

//+kubebuilder:rbac:groups=discovery.k8s.io,resources=endpointslices,verbs=get;list;watch

// versionPattern is the form of a version that CP-002 accepts, vMAJOR.MINOR.PATCH.
var versionPattern = regexp.MustCompile(`^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$`)

// parseVersion returns the major, the minor, and the patch version of a version of the form of CP-002.
func parseVersion(version string) ([3]int, bool) {
	match := versionPattern.FindStringSubmatch(version)
	if match == nil {
		return [3]int{}, false
	}
	var parts [3]int
	for i := range parts {
		n, err := strconv.Atoi(match[i+1])
		if err != nil {
			return [3]int{}, false
		}
		parts[i] = n
	}
	return parts, true
}

// higherVersion reports whether a is a higher version than b, as the Terms of the specification compare them. A
// string that is not a version is higher than none and lower than none.
func higherVersion(a, b string) bool {
	pa, okA := parseVersion(a)
	pb, okB := parseVersion(b)
	if !okA || !okB {
		return false
	}
	for i := range pa {
		if pa[i] != pb[i] {
			return pa[i] > pb[i]
		}
	}
	return false
}

// componentReplicas is what the Deployment of a component reports of its replicas.
type componentReplicas struct {
	// exists is whether the Deployment exists and the ControlPlane object owns it.
	exists bool
	// version is the tag of the image of the component in the Pod template of the Deployment.
	version string
	// uniform is whether the Deployment reports that it has seen its latest specification and that every replica
	// that counts is of its Pod template, and so runs version.
	uniform bool
	// stale is whether the status of the Deployment is of an earlier generation, so that its numbers of replicas say
	// nothing of the replicas of its Pod template.
	stale bool
	// soleTemplate is whether the Deployment has had only one Pod template, so that every replica of it runs version
	// whatever its status reports.
	soleTemplate bool
	// earlier is the versions that replicas of earlier Pod templates may run, as the operator recorded them when it
	// changed the version of the Pod template (earlierVersionsAnnotation), and noEarlier whether it recorded none
	// other than version, so that every replica runs version whatever its status reports.
	earlier   []string
	noEarlier bool
	// replicas is the number of replicas that count, updated the number of them that are of the Pod template, and
	// ready the number of them that are ready.
	replicas, updated, ready int32
	// stalled is whether the Deployment reports that its roll has made no progress within its deadline.
	stalled bool
	// completedAt is when the Deployment reported last that its roll was complete, or zero.
	completedAt time.Time
}

// known reports whether every replica of the component that counts is known to run the version of its Pod template.
func (c componentReplicas) known() bool {
	return c.uniform || c.soleTemplate || c.noEarlier
}

// earlierVersionsAnnotation is the annotation of the Deployment of a component in which the operator records the
// versions that replicas of earlier Pod templates may run, separated by commas, when it changes the version of the Pod
// template. The Deployment does not report what its replicas run, and the operator has no permission on Pods or
// ReplicaSets. A Deployment without it has had no Pod template of another version since its status last showed every
// replica of its Pod template: before this annotation, spec.version could not change.
const earlierVersionsAnnotation = "kubernetesimal.kkohtaka.org/earlier-versions"

// earlierVersions returns the versions to record in earlierVersionsAnnotation when the Pod template of a component is
// written with a version: those that replicas of earlier Pod templates may still run, and the version of the Pod
// template that it replaces. It returns nil while every replica runs the version.
func earlierVersions(c componentReplicas, version string) []string {
	if !c.exists {
		return nil
	}
	versions := map[string]bool{}
	if !c.uniform && !c.soleTemplate {
		for _, v := range c.earlier {
			versions[v] = true
		}
	}
	if c.version != version {
		versions[c.version] = true
	}
	delete(versions, version)
	if len(versions) == 0 {
		return nil
	}
	earlier := make([]string, 0, len(versions))
	for v := range versions {
		earlier = append(earlier, v)
	}
	sort.Strings(earlier)
	return earlier
}

// withEarlierVersions records in a Deployment the versions that replicas of its earlier Pod templates may run.
func withEarlierVersions(
	deployment *appsv1ac.DeploymentApplyConfiguration,
	earlier []string,
) *appsv1ac.DeploymentApplyConfiguration {
	if len(earlier) == 0 {
		return deployment
	}
	return deployment.WithAnnotations(map[string]string{earlierVersionsAnnotation: strings.Join(earlier, ",")})
}

// runsOnly reports whether every replica of the component that counts runs a version.
func (c componentReplicas) runsOnly(version string) bool {
	return c.exists && c.known() && c.version == version
}

// complete reports whether every replica of the component that counts runs a version, and the component has a number
// of replicas that count.
func (c componentReplicas) complete(version string, replicas int32) bool {
	return c.runsOnly(version) && c.replicas == replicas
}

// done reports whether every replica of the component that counts runs a version, and the component has a number of
// ready replicas (CP-265).
func (c componentReplicas) done(version string, replicas int32) bool {
	return c.complete(version, replicas) && c.ready == replicas
}

// running returns the number of replicas of the component that are known to run a version: the replicas of its Pod
// template, when the template names the version and the status of the Deployment is of its generation.
func (c componentReplicas) running(version string) int32 {
	if c.exists && c.version == version && !c.stale {
		return c.updated
	}
	return 0
}

// versionObservation is what the operator observes of the versions of a control plane: the replicas of its three
// components, and the version in its workload cluster.
type versionObservation struct {
	apiServer, controllerManager, scheduler componentReplicas
	// apiServerStopping is whether a replica of the API server of an earlier Pod template is still stopping. It
	// counts until it is gone (the Terms), and may run another version.
	apiServerStopping bool
	// workload is the version in the workload cluster, or "" while it is not known.
	workload string
}

// components returns the three components of an observation.
func (o *versionObservation) components() []componentReplicas {
	return []componentReplicas{o.apiServer, o.controllerManager, o.scheduler}
}

// apiServerRunsOnly reports whether every replica of the API server that counts runs a version, the ones that are
// stopping too.
func (o *versionObservation) apiServerRunsOnly(version string) bool {
	return o.apiServer.runsOnly(version) && !o.apiServerStopping
}

// reportedVersion returns the version that status.version is to show, and whether it is to be written: the version
// that the API server answered with, when it is of the form of CP-002, every replica of the three components that
// counts runs it, each component has a number of replicas that count, and the workload cluster names it (CP-061).
func reportedVersion(answered string, replicas int32, o *versionObservation) (string, bool) {
	if !versionPattern.MatchString(answered) || o.apiServerStopping || o.workload != answered {
		return "", false
	}
	for _, c := range o.components() {
		if !c.complete(answered, replicas) {
			return "", false
		}
	}
	return answered, true
}

// versionPart is a part of a change of the version (the Terms): whether it is done, the reason of the condition
// VersionUpToDate while the change is at it, and what the message says of it.
type versionPart struct {
	done    bool
	reason  string
	message string
}

// versionUpToDate returns the status, the reason, and the message of the condition VersionUpToDate of a control plane
// with a spec.version, a status.version, and a number of replicas, by the table of CP-267.
func versionUpToDate(
	spec, status string,
	replicas int32,
	deleting bool,
	o *versionObservation,
) (metav1.ConditionStatus, string, string) {
	if deleting {
		return metav1.ConditionFalse, kubernetesimalv1alpha1.ControlPlaneReasonDeleting,
			"the ControlPlane object is being deleted"
	}
	// The workload cluster was told status.version last while it cannot be read (CP-061).
	workload := o.workload
	if workload == "" {
		workload = status
	}
	if status == spec && workload == spec && o.apiServerRunsOnly(spec) &&
		o.controllerManager.runsOnly(spec) && o.scheduler.runsOnly(spec) {
		return metav1.ConditionTrue, kubernetesimalv1alpha1.ControlPlaneReasonUpToDate,
			fmt.Sprintf("every replica of the control plane runs %s, and the workload cluster names it", spec)
	}

	parts := []versionPart{
		{
			done:   o.apiServer.done(spec, replicas) && !o.apiServerStopping,
			reason: kubernetesimalv1alpha1.ControlPlaneReasonUpdatingAPIServer,
			message: fmt.Sprintf("the API server is being changed: %d of %d replicas run %s",
				o.apiServer.running(spec), replicas, spec) + stoppingNote(o),
		},
		{
			done:   o.controllerManager.done(spec, replicas) && o.scheduler.done(spec, replicas),
			reason: kubernetesimalv1alpha1.ControlPlaneReasonUpdatingControllerManagerAndScheduler,
			message: fmt.Sprintf("the controller manager and the scheduler are being changed: %d of %d replicas "+
				"of the controller manager and %d of %d replicas of the scheduler run %s",
				o.controllerManager.running(spec), replicas, o.scheduler.running(spec), replicas, spec),
		},
		{
			done:    workload == spec,
			reason:  kubernetesimalv1alpha1.ControlPlaneReasonUpdatingWorkloadCluster,
			message: fmt.Sprintf("the version in the workload cluster is being changed to %s", spec),
		},
	}
	// A change that lowers the version reaches the workload cluster first and the API server last (CP-264), and so
	// does a change back while replicas of a higher version than spec.version are there (CP-271).
	if lowers(spec, status, o) {
		parts[0], parts[2] = parts[2], parts[0]
	}
	prefix := fmt.Sprintf("spec.version is %s and the control plane is at %s: ", spec, status)
	for _, part := range parts {
		if !part.done {
			return metav1.ConditionFalse, part.reason, prefix + part.message
		}
	}
	return metav1.ConditionFalse, kubernetesimalv1alpha1.ControlPlaneReasonUpdatingWorkloadCluster,
		prefix + fmt.Sprintf("every replica runs %s and the workload cluster names it, which status.version shows "+
			"next", spec)
}

// lowers reports whether a change of the version goes the way of one that lowers it: spec.version is lower than
// status.version, or the Pod template of a component names a higher version than spec.version.
func lowers(spec, status string, o *versionObservation) bool {
	if higherVersion(status, spec) {
		return true
	}
	for _, c := range o.components() {
		if c.exists && higherVersion(c.version, spec) {
			return true
		}
	}
	return false
}

// stoppingNote returns what the message of VersionUpToDate adds while a replica of the API server of an earlier Pod
// template is still stopping.
func stoppingNote(o *versionObservation) string {
	if o.apiServerStopping {
		return ", and a replica of an earlier Pod template is still stopping"
	}
	return ""
}

// setVersionUpToDate sets the condition VersionUpToDate of a status.
func setVersionUpToDate(
	status *kubernetesimalv1alpha1.ControlPlaneStatus,
	generation int64,
	conditionStatus metav1.ConditionStatus,
	reason, message string,
) {
	meta.SetStatusCondition(&status.Conditions, metav1.Condition{
		Type:               kubernetesimalv1alpha1.ControlPlaneConditionTypeVersionUpToDate,
		Status:             conditionStatus,
		ObservedGeneration: generation,
		Reason:             reason,
		Message:            message,
	})
}

// reportVersion sets status.version (CP-061) and the condition VersionUpToDate (CP-267) of a control plane that is not
// being deleted, from the version that its API server answered with, or "" when it did not answer, and the version in
// its workload cluster, or "" when it is not known. When the replicas cannot be observed, both stay as they are.
func (r *Reconciler) reportVersion(
	ctx context.Context,
	obj client.Object,
	spec *kubernetesimalv1alpha1.ControlPlaneSpec,
	status *kubernetesimalv1alpha1.ControlPlaneStatus,
	answered, workload string,
) error {
	o, err := r.observeVersions(ctx, obj, workload)
	if err != nil {
		return err
	}
	replicas := replicasOf(spec)
	if version, ok := reportedVersion(answered, replicas, o); ok {
		status.Version = &version
	}
	if status.Version == nil {
		return nil
	}
	progress := versionProgress{now: r.now(), changedAt: r.now()}
	// The change was made when the condition became False, which a restart of the operator does not change (CP-268).
	if condition := meta.FindStatusCondition(status.Conditions,
		kubernetesimalv1alpha1.ControlPlaneConditionTypeVersionUpToDate); condition != nil &&
		condition.Status == metav1.ConditionFalse {
		progress.changedAt = condition.LastTransitionTime.Time
	}
	if condition := meta.FindStatusCondition(status.Conditions,
		kubernetesimalv1alpha1.ControlPlaneConditionTypeAddonsReady); condition != nil {
		progress.addonsReason = condition.Reason
	}
	conditionStatus, reason, message := versionCondition(spec.Version, *status.Version, replicas, o, progress)
	setVersionUpToDate(status, obj.GetGeneration(), conditionStatus, reason, message)
	return nil
}

// VersionChangeNotProgressingEventReason is the reason of the event that the reconciler records for a ControlPlane
// object when the reason of its condition VersionUpToDate becomes NotProgressing (CP-268).
const VersionChangeNotProgressingEventReason = "VersionChangeNotProgressing"

// versionNotProgressing reports whether the condition VersionUpToDate of a status has the reason NotProgressing.
func versionNotProgressing(status *kubernetesimalv1alpha1.ControlPlaneStatus) bool {
	condition := meta.FindStatusCondition(status.Conditions,
		kubernetesimalv1alpha1.ControlPlaneConditionTypeVersionUpToDate)
	return condition != nil && condition.Reason == kubernetesimalv1alpha1.ControlPlaneReasonNotProgressing
}

// withVersion returns a copy of a specification with another version, for the objects that are written with the
// version that the plan gives them.
func withVersion(
	spec *kubernetesimalv1alpha1.ControlPlaneSpec,
	version string,
) *kubernetesimalv1alpha1.ControlPlaneSpec {
	changed := *spec
	changed.Version = version
	return &changed
}

// planVersions observes the versions of a control plane before its parts are written, and returns the version that
// each part is to be written with (CP-264), and the observation, whose version in the workload cluster is "" when it
// is not known. The workload cluster is read only while the condition Available is True.
func (r *Reconciler) planVersions(
	ctx context.Context,
	obj client.Object,
	spec *kubernetesimalv1alpha1.ControlPlaneSpec,
	status *kubernetesimalv1alpha1.ControlPlaneStatus,
) (versionPlan, *versionObservation, error) {
	var workload string
	if meta.IsStatusConditionTrue(status.Conditions, kubernetesimalv1alpha1.ControlPlaneConditionTypeAvailable) {
		workload = r.readWorkloadVersion(ctx, obj)
	}
	o, err := r.observeVersions(ctx, obj, workload)
	if err != nil {
		return versionPlan{}, nil, err
	}
	var reported string
	if status.Version != nil {
		reported = *status.Version
	}
	return planVersions(spec.Version, reported, o), o, nil
}

// replicasOf returns the number of replicas of each component of a control plane.
func replicasOf(spec *kubernetesimalv1alpha1.ControlPlaneSpec) int32 {
	if spec.Replicas == nil {
		return 1
	}
	return *spec.Replicas
}

// observeVersions reads what the Deployments of the three components of a control plane report, whether a replica of
// the API server of an earlier Pod template is still stopping, and takes the version in the workload cluster as it is
// given. It reads no Pod.
func (r *Reconciler) observeVersions(
	ctx context.Context,
	obj client.Object,
	workload string,
) (*versionObservation, error) {
	o := &versionObservation{workload: workload}
	var apiServer *appsv1.Deployment
	for _, component := range []struct {
		name, container string
		into            *componentReplicas
	}{
		{apiServerComponent, apiServerContainer, &o.apiServer},
		{controllerManagerComponent, controllerManagerContainer, &o.controllerManager},
		{schedulerComponent, schedulerContainer, &o.scheduler},
	} {
		deployment, err := k8s_deployment.Get(ctx, r.Client, obj, obj.GetName()+"-"+component.name,
			obj.GetNamespace())
		if err != nil && k8s_object.AsNotOwned(err) == nil {
			return nil, err
		}
		if deployment == nil {
			continue
		}
		*component.into = replicasOfDeployment(deployment, component.container)
		if component.name == apiServerComponent {
			apiServer = deployment
		}
	}
	if apiServer != nil {
		stopping, err := r.apiServerStopping(ctx, obj, apiServer)
		if err != nil {
			return nil, err
		}
		o.apiServerStopping = stopping
	}
	return o, nil
}

// replicasOfDeployment returns what a Deployment reports of the replicas of the component that runs in a container.
func replicasOfDeployment(deployment *appsv1.Deployment, container string) componentReplicas {
	c := componentReplicas{
		exists: true,
		uniform: deployment.Status.ObservedGeneration >= deployment.Generation &&
			deployment.Status.UpdatedReplicas == deployment.Status.Replicas,
		stale:        deployment.Status.ObservedGeneration < deployment.Generation,
		soleTemplate: deployment.Generation == 1,
		replicas:     deployment.Status.Replicas,
		updated:      deployment.Status.UpdatedReplicas,
		ready:        deployment.Status.ReadyReplicas,
	}
	if recorded := deployment.Annotations[earlierVersionsAnnotation]; recorded != "" {
		c.earlier = strings.Split(recorded, ",")
	}
	c.noEarlier = true
	for _, v := range c.earlier {
		if v != c.version {
			c.noEarlier = false
		}
	}
	for _, condition := range deployment.Status.Conditions {
		if condition.Type != appsv1.DeploymentProgressing {
			continue
		}
		switch condition.Reason {
		case deploymentProgressDeadlineExceeded:
			c.stalled = condition.Status == corev1.ConditionFalse
		case deploymentNewReplicaSetAvailable:
			c.completedAt = condition.LastUpdateTime.Time
		}
	}
	for _, ctr := range deployment.Spec.Template.Spec.Containers {
		if ctr.Name == container {
			c.version = imageTag(ctr.Image)
		}
	}
	return c
}

const (
	// deploymentProgressDeadlineExceeded is the reason of the condition Progressing of a Deployment whose roll has
	// made no progress within its deadline.
	deploymentProgressDeadlineExceeded = "ProgressDeadlineExceeded"
	// deploymentNewReplicaSetAvailable is the reason of the condition Progressing of a Deployment whose roll is
	// complete.
	deploymentNewReplicaSetAvailable = "NewReplicaSetAvailable"
)

// imageTag returns the tag of an image, or "" when it has none.
func imageTag(image string) string {
	i := strings.LastIndex(image, ":")
	if i < 0 || strings.Contains(image[i:], "/") {
		return ""
	}
	return image[i+1:]
}

// apiServerStopping reports whether the EndpointSlices of the Service of the API server list an endpoint that is
// terminating and that belongs to a Pod of an earlier Pod template than the replicas of the Deployment that are not
// stopping. A Pod is named after its Deployment and the hash of its Pod template, so a terminating Pod whose hash is
// that of a Pod that is not stopping, while every replica that is not stopping is of the Pod template, is of the Pod
// template too, and runs its version. Any other terminating endpoint may run another version.
func (r *Reconciler) apiServerStopping(
	ctx context.Context,
	obj client.Object,
	deployment *appsv1.Deployment,
) (bool, error) {
	var slices discoveryv1.EndpointSliceList
	if err := r.List(ctx, &slices, client.InNamespace(obj.GetNamespace()),
		client.MatchingLabels{discoveryv1.LabelServiceName: obj.GetName() + apiServerServiceSuffix}); err != nil {
		return false, fmt.Errorf("unable to list the EndpointSlices of the API server: %w", err)
	}
	current := map[string]bool{}
	var terminating []string
	for _, slice := range slices.Items {
		for _, endpoint := range slice.Endpoints {
			hash := templateHashOf(deployment.Name, endpoint.TargetRef)
			if endpoint.Conditions.Terminating != nil && *endpoint.Conditions.Terminating {
				terminating = append(terminating, hash)
			} else if hash != "" {
				current[hash] = true
			}
		}
	}
	uniform := deployment.Status.ObservedGeneration >= deployment.Generation &&
		deployment.Status.UpdatedReplicas == deployment.Status.Replicas
	for _, hash := range terminating {
		if hash == "" || !uniform || !current[hash] {
			return true, nil
		}
	}
	return false, nil
}

// templateHashOf returns the hash of the Pod template in the name of the Pod that an endpoint refers to, which the
// Deployment controller names <deployment>-<hash>-<suffix>, or "" when the endpoint refers to no such Pod.
func templateHashOf(deployment string, ref *corev1.ObjectReference) string {
	if ref == nil || ref.Kind != "Pod" || !strings.HasPrefix(ref.Name, deployment+"-") {
		return ""
	}
	rest := strings.TrimPrefix(ref.Name, deployment+"-")
	i := strings.Index(rest, "-")
	if i <= 0 {
		return ""
	}
	return rest[:i]
}

const (
	// kubeadmConfigName is the name of the ConfigMap of kube-system that kubeadm join reads (CP-151).
	kubeadmConfigName = "kubeadm-config"
	// clusterConfigurationKey is the key of the ClusterConfiguration in the ConfigMap kubeadm-config.
	clusterConfigurationKey = "ClusterConfiguration"
)

// writtenClusterConfiguration is the ClusterConfiguration of the ConfigMap kubeadm-config, as far as the operator
// reads it back.
type writtenClusterConfiguration struct {
	KubernetesVersion string `json:"kubernetesVersion"`
}

// readWorkloadVersion reads the version in the workload cluster of a control plane: kubernetesVersion of the
// ConfigMap kubeadm-config, which the tag of the image of the DaemonSet kube-proxy names too unless the DaemonSet does
// not exist. It returns "" when the objects cannot be read or name different versions.
func (r *Reconciler) readWorkloadVersion(ctx context.Context, obj client.Object) string {
	workload, err := r.workloadClient(ctx, obj)
	if err != nil {
		return ""
	}
	var cm corev1.ConfigMap
	if err := workload.Get(ctx, types.NamespacedName{Namespace: addonNamespace, Name: kubeadmConfigName},
		&cm); err != nil {
		return ""
	}
	var config writtenClusterConfiguration
	if err := yaml.Unmarshal([]byte(cm.Data[clusterConfigurationKey]), &config); err != nil {
		return ""
	}
	var daemonSet appsv1.DaemonSet
	err = workload.Get(ctx, types.NamespacedName{Namespace: addonNamespace, Name: kubeProxyName}, &daemonSet)
	switch {
	case apierrors.IsNotFound(err):
		return config.KubernetesVersion
	case err != nil:
		return ""
	}
	for _, ctr := range daemonSet.Spec.Template.Spec.Containers {
		if ctr.Name == kubeProxyName && imageTag(ctr.Image) == config.KubernetesVersion {
			return config.KubernetesVersion
		}
	}
	return ""
}
