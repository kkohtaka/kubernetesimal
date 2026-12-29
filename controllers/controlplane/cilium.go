/*
MIT License

Copyright (c) 2026 Kazumasa Kohtaka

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
	"bytes"
	"context"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"sync"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	utilyaml "k8s.io/apimachinery/pkg/util/yaml"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/yaml"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
)

// embeddedCiliumManifests is the rendering of Cilium that 'make cilium-manifests' writes: the objects that the operator
// writes into a workload cluster whose spec.network.plugin is Cilium (CP-203).
//
//go:embed cilium/manifests.yaml
var embeddedCiliumManifests []byte

// embeddedRetiredAddons is the list of the add-on objects that an earlier release wrote and that this one deletes
// (CP-208).
//
//go:embed retired-addons.yaml
var embeddedRetiredAddons []byte

// The names of the DaemonSet of the agents of Cilium and of the Deployment of the Cilium operator, and the labels of
// their Pods, as the rendering has them.
const (
	ciliumAgentName    = "cilium"
	ciliumOperatorName = "cilium-operator"
)

var (
	ciliumAgentLabels    = map[string]string{"k8s-app": "cilium"}
	ciliumOperatorLabels = map[string]string{"io.cilium/app": "operator", "name": "cilium-operator"}
)

// AddonSources replace what the package embeds: the rendering of Cilium, the list of retired add-on objects, and the
// configuration of the add-ons that the package builds. A nil field means the embedded one. Only tests set them, to
// write another rendering (CP-207) or another configuration (CP-193), as a release of the operator with another one
// would, and to give a list of retired objects, which this release has none of (CP-208).
type AddonSources struct {
	// CiliumManifests is a stream of YAML documents in the form of cilium/manifests.yaml.
	CiliumManifests []byte
	// RetiredAddons is a list in the form of retired-addons.yaml.
	RetiredAddons []byte
	// ConfigData adds keys to the data that the operator writes into the ConfigMap kube-proxy, coredns, or
	// konnectivity-agent, or replaces their values, by the name of the ConfigMap.
	ConfigData map[string]map[string]string
}

// ciliumManifests returns the rendering of Cilium of the sources, or nil for the embedded one.
func (s *AddonSources) ciliumManifests() []byte {
	if s == nil {
		return nil
	}
	return s.CiliumManifests
}

// configData returns the keys that the sources add to the data of the ConfigMaps of the add-ons, or nil.
func (s *AddonSources) configData() map[string]map[string]string {
	if s == nil {
		return nil
	}
	return s.ConfigData
}

// retiredAddons returns the list of retired add-on objects of the sources, or the embedded one.
func (s *AddonSources) retiredAddons() []byte {
	if s == nil || s.RetiredAddons == nil {
		return embeddedRetiredAddons
	}
	return s.RetiredAddons
}

// parseManifests parses a stream of YAML documents into objects. Documents without content, such as one of comments
// only, are skipped. Every other document has to be an object with an apiVersion, a kind, and a name.
func parseManifests(data []byte) ([]*unstructured.Unstructured, error) {
	var objs []*unstructured.Unstructured
	decoder := utilyaml.NewYAMLOrJSONDecoder(bytes.NewReader(data), 4096)
	for {
		var content map[string]any
		if err := decoder.Decode(&content); err != nil {
			if errors.Is(err, io.EOF) {
				return objs, nil
			}
			return nil, err
		}
		if len(content) == 0 {
			continue
		}
		obj := &unstructured.Unstructured{Object: content}
		if obj.GetAPIVersion() == "" || obj.GetKind() == "" || obj.GetName() == "" {
			return nil, fmt.Errorf("a document is not an object with an apiVersion, a kind, and a name: %v", content)
		}
		objs = append(objs, obj)
	}
}

// objectKey names an object by kind, namespace, and name, as CP-203 names the objects of Cilium.
func objectKey(obj *unstructured.Unstructured) string {
	return obj.GetKind() + " " + obj.GetNamespace() + "/" + obj.GetName()
}

// parseEmbeddedCiliumManifests parses the embedded rendering once.
var parseEmbeddedCiliumManifests = sync.OnceValues(func() ([]*unstructured.Unstructured, error) {
	return parseManifests(embeddedCiliumManifests)
})

// ciliumObjects returns the objects of the rendering of Cilium, the given one or else the embedded one, in the order
// of the file, each as the file has it (CP-203).
func ciliumObjects(manifests []byte) ([]runtime.ApplyConfiguration, error) {
	var objs []*unstructured.Unstructured
	var err error
	if manifests == nil {
		objs, err = parseEmbeddedCiliumManifests()
	} else {
		objs, err = parseManifests(manifests)
	}
	if err != nil {
		return nil, fmt.Errorf("unable to read the rendering of Cilium: %w", err)
	}
	objects := make([]runtime.ApplyConfiguration, 0, len(objs))
	for _, obj := range objs {
		objects = append(objects, client.ApplyConfigurationFromUnstructured(obj.DeepCopy()))
	}
	return objects, nil
}

// retiredAddon is an entry of the list of retired add-on objects: an object that an earlier release wrote, and the
// network plugin it belongs to, "" for the add-ons of every control plane.
type retiredAddon struct {
	APIVersion string `json:"apiVersion"`
	Kind       string `json:"kind"`
	Namespace  string `json:"namespace"`
	Name       string `json:"name"`
	Plugin     string `json:"plugin"`
}

// parseRetiredAddons parses the list of retired add-on objects. An entry needs an apiVersion, a kind, a name, and a
// network plugin that exists or is empty, and has no other field.
func parseRetiredAddons(data []byte) ([]retiredAddon, error) {
	var entries []retiredAddon
	if err := yaml.UnmarshalStrict(data, &entries); err != nil {
		return nil, fmt.Errorf("unable to read the list of retired add-on objects: %w", err)
	}
	for _, entry := range entries {
		if entry.APIVersion == "" || entry.Kind == "" || entry.Name == "" {
			return nil, fmt.Errorf("an entry of the list of retired add-on objects lacks its apiVersion, kind, or "+
				"name: %+v", entry)
		}
		switch kubernetesimalv1alpha1.NetworkPlugin(entry.Plugin) {
		case "", kubernetesimalv1alpha1.NetworkPluginCilium, kubernetesimalv1alpha1.NetworkPluginNone:
		default:
			return nil, fmt.Errorf("an entry of the list of retired add-on objects has the unknown network plugin "+
				"%q: %+v", entry.Plugin, entry)
		}
	}
	return entries, nil
}

// neverDeletedKinds are the kinds of objects that the deletion of retired add-on objects leaves, whatever their API
// group or version: their data cannot be recreated (CP-208).
var neverDeletedKinds = map[string]bool{"Secret": true, "PersistentVolumeClaim": true}

// deleteRetiredAddonObjects deletes from a workload cluster each retired add-on object of the entries for every
// control plane and for the network plugin that exists and has an entry of the operator's field manager, with the UID
// that it read as a precondition, in the background (CP-208). It never deletes a Secret or a PersistentVolumeClaim. An
// object that is gone, or whose kind the workload cluster does not serve, is no error. It stops at the first error,
// so that the next pass tries again.
func deleteRetiredAddonObjects(
	ctx context.Context,
	workload client.Client,
	entries []retiredAddon,
	plugin kubernetesimalv1alpha1.NetworkPlugin,
) error {
	for _, entry := range entries {
		if entry.Plugin != "" && kubernetesimalv1alpha1.NetworkPlugin(entry.Plugin) != plugin {
			continue
		}
		if neverDeletedKinds[entry.Kind] {
			continue
		}
		obj := &unstructured.Unstructured{}
		obj.SetAPIVersion(entry.APIVersion)
		obj.SetKind(entry.Kind)
		key := types.NamespacedName{Namespace: entry.Namespace, Name: entry.Name}
		if err := workload.Get(ctx, key, obj); err != nil {
			if apierrors.IsNotFound(err) || meta.IsNoMatchError(err) {
				continue
			}
			return fmt.Errorf("unable to get the retired add-on object %s: %w", objectKey(obj), err)
		}
		if !managedByReconciler(obj) {
			continue
		}
		uid := obj.GetUID()
		if err := workload.Delete(ctx, obj, client.Preconditions{UID: &uid},
			client.PropagationPolicy(metav1.DeletePropagationBackground)); err != nil {
			if apierrors.IsNotFound(err) {
				continue
			}
			return fmt.Errorf("unable to delete the retired add-on object %s: %w", objectKey(obj), err)
		}
		log.FromContext(ctx).Info("A retired add-on object was deleted.", "object", objectKey(obj), "uid", uid)
	}
	return nil
}

// managedByReconciler tells whether an object has an entry of the field manager of the reconciler.
func managedByReconciler(obj client.Object) bool {
	for _, entry := range obj.GetManagedFields() {
		if entry.Manager == ReconcilerFieldManager {
			return true
		}
	}
	return false
}
