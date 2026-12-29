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
	"encoding/json"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/runtime"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
)

// The tests below check, without a cluster, what CP-193 needs of the add-on objects that the operator writes: the
// ConfigMap of an add-on is written before the DaemonSet or the Deployment whose Pods read it, so that no Pod of a new
// Pod template starts with the old data, and the Pod template follows the data of the ConfigMap and nothing else. The
// envtests of test/envtest/addons show the same against an API server.

// writtenObject is an object of a list of apply configurations, as the API server would decode it.
type writtenObject struct {
	key        string
	kind       string
	name       string
	configMap  *corev1.ConfigMap
	template   *corev1.PodTemplateSpec
	daemonSet  *appsv1.DaemonSet
	deployment *appsv1.Deployment
}

// decodeObjects decodes a list of apply configurations, in their order.
func decodeObjects(t *testing.T, objects []runtime.ApplyConfiguration) []writtenObject {
	t.Helper()
	var out []writtenObject
	for _, object := range objects {
		raw, err := json.Marshal(object)
		require.NoError(t, err)
		var meta struct {
			Kind     string `json:"kind"`
			Metadata struct {
				Name string `json:"name"`
			} `json:"metadata"`
		}
		require.NoError(t, json.Unmarshal(raw, &meta))
		w := writtenObject{key: applyConfigurationKey(t, object), kind: meta.Kind, name: meta.Metadata.Name}
		switch meta.Kind {
		case "ConfigMap":
			w.configMap = &corev1.ConfigMap{}
			require.NoError(t, json.Unmarshal(raw, w.configMap))
		case "DaemonSet":
			w.daemonSet = &appsv1.DaemonSet{}
			require.NoError(t, json.Unmarshal(raw, w.daemonSet))
			w.template = &w.daemonSet.Spec.Template
		case "Deployment":
			w.deployment = &appsv1.Deployment{}
			require.NoError(t, json.Unmarshal(raw, w.deployment))
			w.template = &w.deployment.Spec.Template
		}
		out = append(out, w)
	}
	return out
}

// configMapsRead returns the names of the ConfigMaps that the Pods of a Pod template read, as a volume or as
// environment variables.
func configMapsRead(template *corev1.PodTemplateSpec) []string {
	var names []string
	for _, volume := range template.Spec.Volumes {
		if volume.ConfigMap != nil {
			names = append(names, volume.ConfigMap.Name)
		}
		if volume.Projected != nil {
			for _, source := range volume.Projected.Sources {
				if source.ConfigMap != nil {
					names = append(names, source.ConfigMap.Name)
				}
			}
		}
	}
	for _, container := range slices.Concat(template.Spec.InitContainers, template.Spec.Containers) {
		for _, from := range container.EnvFrom {
			if from.ConfigMapRef != nil {
				names = append(names, from.ConfigMapRef.Name)
			}
		}
		for _, env := range container.Env {
			if env.ValueFrom != nil && env.ValueFrom.ConfigMapKeyRef != nil {
				names = append(names, env.ValueFrom.ConfigMapKeyRef.Name)
			}
		}
	}
	return names
}

// expectConfigMapsFirst checks that every ConfigMap of the list that a Pod template of the list reads comes before
// the DaemonSet or the Deployment of that Pod template, and returns the pairs it found as "ConfigMap -> object".
func expectConfigMapsFirst(t *testing.T, objects []writtenObject) []string {
	t.Helper()
	index := map[string]int{}
	for i, w := range objects {
		if w.kind == "ConfigMap" {
			index[w.name] = i
		}
	}
	var pairs []string
	for i, w := range objects {
		if w.template == nil {
			continue
		}
		for _, name := range configMapsRead(w.template) {
			at, ok := index[name]
			if !ok {
				continue
			}
			pairs = append(pairs, name+" -> "+w.key)
			assert.Less(t, at, i, "the ConfigMap %s is written before %s, which reads it", name, w.key)
		}
	}
	return pairs
}

func tunnelTestObjects(t *testing.T, configData map[string]map[string]string) []writtenObject {
	t.Helper()
	p := testAddonParameters(kubernetesimalv1alpha1.NetworkPluginNone)
	objects, err := tunnelObjects(&p.endpoint, configData)
	require.NoError(t, err)
	return decodeObjects(t, objects)
}

func addonTestObjects(t *testing.T, plugin kubernetesimalv1alpha1.NetworkPlugin,
	configData map[string]map[string]string) []writtenObject {
	t.Helper()
	p := testAddonParameters(plugin)
	p.configData = configData
	objects, err := addonObjects(p)
	require.NoError(t, err)
	return decodeObjects(t, objects)
}

func TestTheConfigMapOfAnAddonIsWrittenBeforeTheObjectThatReadsIt(t *testing.T) {
	t.Run("[CP-193] kube-proxy and CoreDNS, with None", func(t *testing.T) {
		pairs := expectConfigMapsFirst(t, addonTestObjects(t, kubernetesimalv1alpha1.NetworkPluginNone, nil))
		assert.Subset(t, pairs, []string{
			"kube-proxy -> DaemonSet kube-system/kube-proxy",
			"coredns -> Deployment kube-system/coredns",
		})
	})

	t.Run("[CP-193] kube-proxy, CoreDNS, and the rendering of Cilium, with Cilium", func(t *testing.T) {
		pairs := expectConfigMapsFirst(t, addonTestObjects(t, kubernetesimalv1alpha1.NetworkPluginCilium, nil))
		assert.Subset(t, pairs, []string{
			"kube-proxy -> DaemonSet kube-system/kube-proxy",
			"coredns -> Deployment kube-system/coredns",
			"cilium-config -> DaemonSet kube-system/cilium",
			"cilium-config -> Deployment kube-system/cilium-operator",
		})
	})

	t.Run("[CP-193] the agents of the tunnel", func(t *testing.T) {
		pairs := expectConfigMapsFirst(t, tunnelTestObjects(t, nil))
		assert.Equal(t, []string{"konnectivity-agent -> DaemonSet kube-system/konnectivity-agent"}, pairs)
	})
}

// podTemplates returns the Pod template of every DaemonSet and Deployment of a list as JSON, by its key, and the data
// of every ConfigMap, by its name.
func podTemplates(t *testing.T, objects []writtenObject) (map[string]string, map[string]map[string]string) {
	t.Helper()
	templates := map[string]string{}
	data := map[string]map[string]string{}
	for _, w := range objects {
		switch {
		case w.template != nil:
			raw, err := json.Marshal(w.template)
			require.NoError(t, err)
			templates[w.key] = string(raw)
		case w.configMap != nil:
			data[w.name] = w.configMap.Data
		}
	}
	return templates, data
}

func TestThePodTemplateOfAnAddonFollowsTheDataOfItsConfigMap(t *testing.T) {
	type addon struct {
		configMap string
		object    string
		build     func(t *testing.T, configData map[string]map[string]string) []writtenObject
	}
	withNone := func(t *testing.T, configData map[string]map[string]string) []writtenObject {
		return addonTestObjects(t, kubernetesimalv1alpha1.NetworkPluginNone, configData)
	}
	for _, a := range []addon{
		{configMap: "kube-proxy", object: "DaemonSet kube-system/kube-proxy", build: withNone},
		{configMap: "coredns", object: "Deployment kube-system/coredns", build: withNone},
		{configMap: "konnectivity-agent", object: "DaemonSet kube-system/konnectivity-agent", build: tunnelTestObjects},
	} {
		t.Run("[CP-193] "+a.object+" gets another Pod template when the data of the ConfigMap "+a.configMap+
			" differ, and the same one when they are the same", func(t *testing.T) {
			before, beforeData := podTemplates(t, a.build(t, nil))
			again, _ := podTemplates(t, a.build(t, nil))
			assert.Equal(t, before, again, "the same data give the same Pod templates")

			changed := map[string]map[string]string{a.configMap: {"kubernetesimal-test": "another configuration"}}
			after, afterData := podTemplates(t, a.build(t, changed))
			assert.Equal(t, "another configuration", afterData[a.configMap]["kubernetesimal-test"])
			assert.NotEqual(t, beforeData[a.configMap], afterData[a.configMap])
			require.Contains(t, before, a.object)
			assert.NotEqual(t, before[a.object], after[a.object], "the Pod template of %s", a.object)
			for key, template := range before {
				if key != a.object {
					assert.Equal(t, template, after[key], "the Pod template of %s", key)
				}
			}

			with := func(value string) map[string]map[string]string {
				return map[string]map[string]string{a.configMap: {"kubernetesimal-test": value}}
			}
			other, _ := podTemplates(t, a.build(t, with("yet another configuration")))
			assert.NotEqual(t, after[a.object], other[a.object], "each configuration has a Pod template of its own")
		})
	}

	t.Run("[CP-193] two different maps of data never give the same Pod template", func(t *testing.T) {
		build := func(data map[string]string) string {
			templates, _ := podTemplates(t, withNone(t, map[string]map[string]string{"coredns": data}))
			return templates["Deployment kube-system/coredns"]
		}
		assert.NotEqual(t, build(map[string]string{"a": "bc"}), build(map[string]string{"ab": "c"}))
		assert.NotEqual(t, build(map[string]string{"a": "b", "c": ""}), build(map[string]string{"a": "b"}))
		assert.NotEqual(t, build(map[string]string{"a": "b\x00c"}), build(map[string]string{"a": "b", "c": ""}))
	})
}
