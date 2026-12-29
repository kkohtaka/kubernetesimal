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
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
)

// The tests below check, without a cluster, which add-on objects the operator writes for each network plugin
// (CP-203, CP-204), how it reads the list of retired add-on objects and which of them it deletes (CP-208), and the
// condition AddonsReady with Cilium (CP-180, CP-181). The envtests of test/envtest/addons show the same against an API
// server.

// applyConfigurationKey names the object of an apply configuration by kind, namespace, and name, as objectKey does.
func applyConfigurationKey(t *testing.T, object runtime.ApplyConfiguration) string {
	t.Helper()
	raw, err := json.Marshal(object)
	require.NoError(t, err)
	obj := &unstructured.Unstructured{}
	require.NoError(t, obj.UnmarshalJSON(raw))
	return objectKey(obj)
}

func testAddonParameters(plugin kubernetesimalv1alpha1.NetworkPlugin) *addonParameters {
	return &addonParameters{
		version:     "v1.37.0",
		endpoint:    kubernetesimalv1alpha1.APIEndpoint{Host: "cp-apiserver.ns.svc", Port: 6443},
		serviceCIDR: "10.96.0.0/16",
		podCIDR:     "10.244.0.0/16",
		plugin:      plugin,
	}
}

func addonObjectKeys(t *testing.T, p *addonParameters) []string {
	t.Helper()
	objects, err := addonObjects(p)
	require.NoError(t, err)
	keys := make([]string, 0, len(objects))
	for _, object := range objects {
		keys = append(keys, applyConfigurationKey(t, object))
	}
	return keys
}

// addonObjectsOfEveryControlPlane are the add-on objects of kube-proxy and CoreDNS (CP-160, CP-161), in the order in
// which they are written.
var addonObjectsOfEveryControlPlane = []string{
	"ServiceAccount kube-system/kube-proxy",
	"ClusterRoleBinding /kubeadm:node-proxier",
	"ConfigMap kube-system/kube-proxy",
	"DaemonSet kube-system/kube-proxy",
	"ServiceAccount kube-system/coredns",
	"ClusterRole /system:coredns",
	"ClusterRoleBinding /system:coredns",
	"ConfigMap kube-system/coredns",
	"Deployment kube-system/coredns",
	"Service kube-system/kube-dns",
}

func TestAddonObjectsOfTheNetworkPlugin(t *testing.T) {
	rendering := readCiliumManifests(t)
	var ciliumKeys []string
	for _, obj := range rendering {
		ciliumKeys = append(ciliumKeys, objectKey(obj))
	}

	t.Run("[CP-203] with Cilium, the add-on objects are those of every control plane and then the objects of the "+
		"rendering, in the order of the file", func(t *testing.T) {
		keys := addonObjectKeys(t, testAddonParameters(kubernetesimalv1alpha1.NetworkPluginCilium))
		assert.Equal(t, append(append([]string{}, addonObjectsOfEveryControlPlane...), ciliumKeys...), keys)
	})

	t.Run("[CP-203] with Cilium, every object of the rendering is written as the file has it", func(t *testing.T) {
		objects, err := addonObjects(testAddonParameters(kubernetesimalv1alpha1.NetworkPluginCilium))
		require.NoError(t, err)
		written := objects[len(addonObjectsOfEveryControlPlane):]
		require.Len(t, written, len(rendering))
		for i, object := range written {
			raw, err := json.Marshal(object)
			require.NoError(t, err)
			var got map[string]any
			require.NoError(t, json.Unmarshal(raw, &got))
			assert.Equal(t, rendering[i].Object, got, "%s", objectKey(rendering[i]))
		}
	})

	t.Run("[CP-204] with None, the add-on objects are those of every control plane and no object of Cilium",
		func(t *testing.T) {
			keys := addonObjectKeys(t, testAddonParameters(kubernetesimalv1alpha1.NetworkPluginNone))
			assert.Equal(t, addonObjectsOfEveryControlPlane, keys)
		})

	t.Run("[CP-207] with Cilium, the objects of a rendering that replaces the embedded one are written instead",
		func(t *testing.T) {
			p := testAddonParameters(kubernetesimalv1alpha1.NetworkPluginCilium)
			p.ciliumManifests = []byte("apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: cilium-config\n" +
				"  namespace: kube-system\ndata:\n  routing-mode: native\n")
			keys := addonObjectKeys(t, p)
			assert.Equal(t, append(append([]string{}, addonObjectsOfEveryControlPlane...),
				"ConfigMap kube-system/cilium-config"), keys)
		})

	t.Run("a rendering that is not a stream of objects is an error", func(t *testing.T) {
		p := testAddonParameters(kubernetesimalv1alpha1.NetworkPluginCilium)
		p.ciliumManifests = []byte("kind: ConfigMap\n")
		_, err := addonObjects(p)
		assert.Error(t, err)
	})
}

func TestEmbeddedCiliumManifestsAreTheFileOfThePackage(t *testing.T) {
	data, err := os.ReadFile(ciliumManifestsPath)
	require.NoError(t, err)
	assert.Equal(t, data, embeddedCiliumManifests)
}

func TestParseRetiredAddons(t *testing.T) {
	t.Run("the committed list parses", func(t *testing.T) {
		data, err := os.ReadFile("retired-addons.yaml")
		require.NoError(t, err)
		assert.Equal(t, data, embeddedRetiredAddons)
		_, err = parseRetiredAddons(data)
		require.NoError(t, err)
	})

	t.Run("an entry has its apiVersion, kind, namespace, name, and network plugin", func(t *testing.T) {
		entries, err := parseRetiredAddons([]byte(`# A comment.
- {apiVersion: "v1", kind: "ConfigMap", namespace: "kube-system", name: "a", plugin: "Cilium"}
- {apiVersion: "rbac.authorization.k8s.io/v1", kind: "ClusterRole", namespace: "", name: "b", plugin: ""}
`))
		require.NoError(t, err)
		assert.Equal(t, []retiredAddon{
			{APIVersion: "v1", Kind: "ConfigMap", Namespace: "kube-system", Name: "a", Plugin: "Cilium"},
			{APIVersion: "rbac.authorization.k8s.io/v1", Kind: "ClusterRole", Name: "b"},
		}, entries)
	})

	for _, tc := range []struct{ name, data string }{
		{"without an apiVersion", `- {kind: "ConfigMap", namespace: "kube-system", name: "a", plugin: ""}`},
		{"without a kind", `- {apiVersion: "v1", namespace: "kube-system", name: "a", plugin: ""}`},
		{"without a name", `- {apiVersion: "v1", kind: "ConfigMap", namespace: "kube-system", plugin: ""}`},
		{"with an unknown field", `- {apiVersion: "v1", kind: "ConfigMap", name: "a", plugins: ""}`},
		{"with an unknown plugin", `- {apiVersion: "v1", kind: "ConfigMap", name: "a", plugin: "Flannel"}`},
		{"not a list", `apiVersion: v1`},
	} {
		t.Run("an entry "+tc.name+" is an error", func(t *testing.T) {
			_, err := parseRetiredAddons([]byte(tc.data))
			assert.Error(t, err)
		})
	}
}

// fakeWorkload is a workload cluster for the deletion of retired add-on objects: it answers Get from its objects, and
// records every Get and every Delete with its options.
type fakeWorkload struct {
	objects   map[string]*unstructured.Unstructured
	gets      []string
	deletes   []string
	options   map[string]*client.DeleteOptions
	deleteErr map[string]error
	getErr    map[string]error
}

func newFakeWorkload(objects ...*unstructured.Unstructured) *fakeWorkload {
	f := &fakeWorkload{
		objects:   map[string]*unstructured.Unstructured{},
		options:   map[string]*client.DeleteOptions{},
		deleteErr: map[string]error{},
		getErr:    map[string]error{},
	}
	for _, obj := range objects {
		f.objects[objectKey(obj)] = obj
	}
	return f
}

func (f *fakeWorkload) client() client.Client {
	return interceptor.NewClient(fake.NewClientBuilder().Build(), interceptor.Funcs{
		Get: func(_ context.Context, _ client.WithWatch, key client.ObjectKey, obj client.Object,
			_ ...client.GetOption) error {
			u, ok := obj.(*unstructured.Unstructured)
			if !ok {
				return errors.New("the deletion asked for a typed object")
			}
			name := u.GetKind() + " " + key.Namespace + "/" + key.Name
			f.gets = append(f.gets, name)
			if err := f.getErr[name]; err != nil {
				return err
			}
			found, ok := f.objects[name]
			if !ok {
				return apierrors.NewNotFound(schema.GroupResource{Resource: u.GetKind()}, key.Name)
			}
			found.DeepCopyInto(u)
			return nil
		},
		Delete: func(_ context.Context, _ client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
			name := objectKey(obj.(*unstructured.Unstructured))
			f.deletes = append(f.deletes, name)
			options := &client.DeleteOptions{}
			options.ApplyOptions(opts)
			f.options[name] = options
			return f.deleteErr[name]
		},
	})
}

// workloadObject returns an object of the workload cluster with a UID and the entries of the given field managers.
func workloadObject(apiVersion, kind, namespace, name string, managers ...string) *unstructured.Unstructured {
	obj := &unstructured.Unstructured{}
	obj.SetAPIVersion(apiVersion)
	obj.SetKind(kind)
	obj.SetNamespace(namespace)
	obj.SetName(name)
	obj.SetUID(types.UID("uid-of-" + kind + "-" + name))
	var entries []metav1.ManagedFieldsEntry
	for _, manager := range managers {
		entries = append(entries, metav1.ManagedFieldsEntry{
			Manager: manager, Operation: metav1.ManagedFieldsOperationApply, APIVersion: apiVersion,
		})
	}
	obj.SetManagedFields(entries)
	return obj
}

func entryOf(obj *unstructured.Unstructured, plugin string) retiredAddon {
	return retiredAddon{
		APIVersion: obj.GetAPIVersion(), Kind: obj.GetKind(), Namespace: obj.GetNamespace(), Name: obj.GetName(),
		Plugin: plugin,
	}
}

func TestDeleteRetiredAddonObjects(t *testing.T) {
	ctx := context.Background()
	const other = "someone-else"

	t.Run("[CP-208] deletes an object with an entry of the operator's field manager, in the background, with the "+
		"UID that it read as a precondition", func(t *testing.T) {
		obj := workloadObject("v1", "ConfigMap", "kube-system", "retired", other, ReconcilerFieldManager)
		workload := newFakeWorkload(obj)
		require.NoError(t, deleteRetiredAddonObjects(ctx, workload.client(), []retiredAddon{entryOf(obj, "")},
			kubernetesimalv1alpha1.NetworkPluginNone))
		require.Equal(t, []string{"ConfigMap kube-system/retired"}, workload.deletes)
		options := workload.options["ConfigMap kube-system/retired"]
		require.NotNil(t, options.Preconditions)
		require.NotNil(t, options.Preconditions.UID)
		assert.Equal(t, obj.GetUID(), *options.Preconditions.UID)
		require.NotNil(t, options.PropagationPolicy)
		assert.Equal(t, metav1.DeletePropagationBackground, *options.PropagationPolicy)
	})

	t.Run("[CP-208] leaves an object without an entry of the operator's field manager", func(t *testing.T) {
		obj := workloadObject("apps/v1", "DaemonSet", "kube-system", "retired", other)
		workload := newFakeWorkload(obj)
		require.NoError(t, deleteRetiredAddonObjects(ctx, workload.client(), []retiredAddon{entryOf(obj, "")},
			kubernetesimalv1alpha1.NetworkPluginNone))
		assert.Empty(t, workload.deletes)
	})

	t.Run("[CP-208] never deletes a Secret or a PersistentVolumeClaim, also with an entry of the operator's field "+
		"manager and whatever the API version of the entry says", func(t *testing.T) {
		secret := workloadObject("v1", "Secret", "kube-system", "retired", ReconcilerFieldManager)
		claim := workloadObject("v1", "PersistentVolumeClaim", "kube-system", "retired", ReconcilerFieldManager)
		workload := newFakeWorkload(secret, claim)
		entries := []retiredAddon{
			entryOf(secret, ""), entryOf(claim, "Cilium"),
			{APIVersion: "v2", Kind: "Secret", Namespace: "kube-system", Name: "retired"},
		}
		require.NoError(t, deleteRetiredAddonObjects(ctx, workload.client(), entries,
			kubernetesimalv1alpha1.NetworkPluginCilium))
		assert.Empty(t, workload.deletes)
	})

	t.Run("[CP-208] touches no entry of the other network plugin", func(t *testing.T) {
		ofCilium := workloadObject("v1", "ConfigMap", "kube-system", "of-cilium", ReconcilerFieldManager)
		ofNone := workloadObject("v1", "ConfigMap", "kube-system", "of-none", ReconcilerFieldManager)
		ofEvery := workloadObject("v1", "ConfigMap", "kube-system", "of-every", ReconcilerFieldManager)
		entries := []retiredAddon{entryOf(ofCilium, "Cilium"), entryOf(ofNone, "None"), entryOf(ofEvery, "")}

		workload := newFakeWorkload(ofCilium, ofNone, ofEvery)
		require.NoError(t, deleteRetiredAddonObjects(ctx, workload.client(), entries,
			kubernetesimalv1alpha1.NetworkPluginNone))
		assert.Equal(t, []string{"ConfigMap kube-system/of-none", "ConfigMap kube-system/of-every"}, workload.deletes)
		assert.NotContains(t, workload.gets, "ConfigMap kube-system/of-cilium")

		workload = newFakeWorkload(ofCilium, ofNone, ofEvery)
		require.NoError(t, deleteRetiredAddonObjects(ctx, workload.client(), entries,
			kubernetesimalv1alpha1.NetworkPluginCilium))
		assert.Equal(t, []string{"ConfigMap kube-system/of-cilium", "ConfigMap kube-system/of-every"}, workload.deletes)
		assert.NotContains(t, workload.gets, "ConfigMap kube-system/of-none")
	})

	t.Run("[CP-208] an object that is gone, before the Get or before the Delete, is success", func(t *testing.T) {
		gone := workloadObject("v1", "ConfigMap", "kube-system", "gone", ReconcilerFieldManager)
		racing := workloadObject("v1", "ConfigMap", "kube-system", "racing", ReconcilerFieldManager)
		workload := newFakeWorkload(racing)
		workload.deleteErr["ConfigMap kube-system/racing"] = apierrors.NewNotFound(
			schema.GroupResource{Resource: "configmaps"}, "racing")
		require.NoError(t, deleteRetiredAddonObjects(ctx, workload.client(),
			[]retiredAddon{entryOf(gone, ""), entryOf(racing, "")}, kubernetesimalv1alpha1.NetworkPluginNone))
		assert.Equal(t, []string{"ConfigMap kube-system/racing"}, workload.deletes)
	})

	t.Run("[CP-208] a kind that the workload cluster does not serve has no object to delete", func(t *testing.T) {
		obj := workloadObject("example.com/v1", "Gone", "", "retired", ReconcilerFieldManager)
		workload := newFakeWorkload(obj)
		workload.getErr["Gone /retired"] = &meta.NoKindMatchError{
			GroupKind: schema.GroupKind{Group: "example.com", Kind: "Gone"}, SearchedVersions: []string{"v1"},
		}
		require.NoError(t, deleteRetiredAddonObjects(ctx, workload.client(), []retiredAddon{entryOf(obj, "")},
			kubernetesimalv1alpha1.NetworkPluginNone))
		assert.Empty(t, workload.deletes)
	})

	t.Run("[CP-208] a deletion that fails, such as for another UID, is an error, so that the next pass tries again",
		func(t *testing.T) {
			obj := workloadObject("v1", "ConfigMap", "kube-system", "replaced", ReconcilerFieldManager)
			workload := newFakeWorkload(obj)
			workload.deleteErr["ConfigMap kube-system/replaced"] = apierrors.NewConflict(
				schema.GroupResource{Resource: "configmaps"}, "replaced", errors.New("the UID differs"))
			err := deleteRetiredAddonObjects(ctx, workload.client(), []retiredAddon{entryOf(obj, "")},
				kubernetesimalv1alpha1.NetworkPluginNone)
			assert.Error(t, err)

			workload = newFakeWorkload(obj)
			workload.getErr["ConfigMap kube-system/replaced"] = errors.New("the workload cluster does not answer")
			err = deleteRetiredAddonObjects(ctx, workload.client(), []retiredAddon{entryOf(obj, "")},
				kubernetesimalv1alpha1.NetworkPluginNone)
			assert.Error(t, err)
			assert.Empty(t, workload.deletes)
		})
}

func TestAddonsReadyWithTheNetworkPlugin(t *testing.T) {
	node := func(name string, ready bool) corev1.Node {
		status := corev1.ConditionFalse
		if ready {
			status = corev1.ConditionTrue
		}
		return corev1.Node{
			ObjectMeta: metav1.ObjectMeta{Name: name},
			Status:     corev1.NodeStatus{Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: status}}},
		}
	}
	pod := func(name, node string, labels map[string]string, ready bool, statuses ...corev1.ContainerStatus) corev1.Pod {
		status := corev1.ConditionFalse
		if ready {
			status = corev1.ConditionTrue
		}
		return corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: name, Labels: labels},
			Spec:       corev1.PodSpec{NodeName: node},
			Status: corev1.PodStatus{
				Conditions:        []corev1.PodCondition{{Type: corev1.PodReady, Status: status}},
				ContainerStatuses: statuses,
			},
		}
	}
	waiting := func(reason string) corev1.ContainerStatus {
		return corev1.ContainerStatus{Name: "c", State: corev1.ContainerState{
			Waiting: &corev1.ContainerStateWaiting{Reason: reason},
		}}
	}
	terminated := func(reason string) corev1.ContainerStatus {
		return corev1.ContainerStatus{Name: "c", State: corev1.ContainerState{
			Terminated: &corev1.ContainerStateTerminated{Reason: reason},
		}}
	}
	agent := map[string]string{"k8s-app": "cilium", "app.kubernetes.io/name": "cilium-agent"}
	operator := map[string]string{"io.cilium/app": "operator", "name": "cilium-operator"}
	cilium := kubernetesimalv1alpha1.NetworkPluginCilium
	none := kubernetesimalv1alpha1.NetworkPluginNone

	for _, tc := range []struct {
		name    string
		plugin  kubernetesimalv1alpha1.NetworkPlugin
		nodes   []corev1.Node
		pods    []corev1.Pod
		status  metav1.ConditionStatus
		reason  string
		want    []string
		notWant []string
	}{
		{
			name:   "[CP-180] [CP-181] with Cilium, a node without a Pod of the agents",
			plugin: cilium,
			nodes:  []corev1.Node{node("a", true), node("b", true)},
			pods: []corev1.Pod{
				pod("p-a", "a", kubeProxyLabels, true), pod("p-b", "b", kubeProxyLabels, true),
				pod("c-a", "a", agent, true), pod("o", "a", operator, true),
				pod("d", "a", coreDNSLabels, true),
			},
			status: metav1.ConditionFalse, reason: kubernetesimalv1alpha1.ControlPlaneReasonNetworkPluginNotReady,
			want:    []string{"1 of 2 nodes have no ready Pod of the DaemonSet cilium", "b: it has no Pod"},
			notWant: []string{"cilium-operator"},
		},
		{
			name:   "[CP-180] [CP-181] with Cilium, agents that wait and have terminated, and no ready Pod of the Cilium operator",
			plugin: cilium,
			nodes:  []corev1.Node{node("a", false), node("b", false)},
			pods: []corev1.Pod{
				pod("p-a", "a", kubeProxyLabels, true), pod("p-b", "b", kubeProxyLabels, true),
				pod("c-a", "a", agent, false, waiting("ErrImagePull")),
				pod("c-b", "b", agent, false, terminated("OOMKilled")),
				pod("o", "a", operator, false, waiting("CrashLoopBackOff")),
			},
			status: metav1.ConditionFalse, reason: kubernetesimalv1alpha1.ControlPlaneReasonNetworkPluginNotReady,
			want: []string{"a: the container c waits with the reason ErrImagePull",
				"b: the container c has terminated with the reason OOMKilled",
				"no Pod of the Deployment cilium-operator is ready", "o: the container c waits with the reason CrashLoopBackOff"},
		},
		{
			name:   "[CP-180] [CP-181] with Cilium, ready agents and no Pod of the Cilium operator",
			plugin: cilium,
			nodes:  []corev1.Node{node("a", true)},
			pods: []corev1.Pod{
				pod("p-a", "a", kubeProxyLabels, true), pod("c-a", "a", agent, true),
				pod("d", "a", coreDNSLabels, true),
			},
			status: metav1.ConditionFalse, reason: kubernetesimalv1alpha1.ControlPlaneReasonNetworkPluginNotReady,
			want:    []string{"no Pod of the Deployment cilium-operator exists"},
			notWant: []string{"DaemonSet cilium:"},
		},
		{
			name:   "[CP-180] with Cilium, a node without a ready Pod of kube-proxy comes first",
			plugin: cilium,
			nodes:  []corev1.Node{node("a", true)},
			pods:   []corev1.Pod{pod("p-a", "a", kubeProxyLabels, false)},
			status: metav1.ConditionFalse, reason: kubernetesimalv1alpha1.ControlPlaneReasonKubeProxyNotReady,
		},
		{
			name:   "[CP-180] [CP-181] with Cilium, no ready Pod of coredns on nodes that are not ready gets no hint of a missing plugin",
			plugin: cilium,
			nodes:  []corev1.Node{node("a", false)},
			pods: []corev1.Pod{
				pod("p-a", "a", kubeProxyLabels, true), pod("c-a", "a", agent, true), pod("o", "a", operator, true),
			},
			status: metav1.ConditionFalse, reason: kubernetesimalv1alpha1.ControlPlaneReasonClusterDNSNotReady,
			want:    []string{"no Pod of the Deployment coredns exists"},
			notWant: []string{"network plugin"},
		},
		{
			name:   "[CP-180] [CP-181] with None, no ready Pod of coredns on nodes that are not ready gets the hint of a missing plugin",
			plugin: none,
			nodes:  []corev1.Node{node("a", false)},
			pods:   []corev1.Pod{pod("p-a", "a", kubeProxyLabels, true)},
			status: metav1.ConditionFalse, reason: kubernetesimalv1alpha1.ControlPlaneReasonClusterDNSNotReady,
			want: []string{"a network plugin may be missing"},
		},
		{
			name:   "[CP-180] with None, the Pods of Cilium do not matter",
			plugin: none,
			nodes:  []corev1.Node{node("a", true)},
			pods:   []corev1.Pod{pod("p-a", "a", kubeProxyLabels, true), pod("d", "a", coreDNSLabels, true)},
			status: metav1.ConditionTrue, reason: kubernetesimalv1alpha1.ControlPlaneReasonAddonsReady,
		},
		{
			name:   "[CP-180] with Cilium, everything ready",
			plugin: cilium,
			nodes:  []corev1.Node{node("a", true), node("b", true)},
			pods: []corev1.Pod{
				pod("p-a", "a", kubeProxyLabels, true), pod("p-b", "b", kubeProxyLabels, true),
				pod("c-a", "a", agent, true), pod("c-b", "b", agent, true),
				pod("o-1", "a", operator, false), pod("o-2", "b", operator, true),
				pod("d", "a", coreDNSLabels, true),
			},
			status: metav1.ConditionTrue, reason: kubernetesimalv1alpha1.ControlPlaneReasonAddonsReady,
			want: []string{"DaemonSet cilium", "cilium-operator"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			status, reason, message := addonsReady(tc.nodes, tc.pods, tc.plugin)
			assert.Equal(t, tc.status, status, message)
			assert.Equal(t, tc.reason, reason, message)
			for _, want := range tc.want {
				assert.Contains(t, message, want)
			}
			for _, notWant := range tc.notWant {
				assert.False(t, strings.Contains(message, notWant), "%q contains %q", message, notWant)
			}
		})
	}
}
