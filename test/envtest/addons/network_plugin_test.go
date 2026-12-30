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
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"
	utilyaml "k8s.io/apimachinery/pkg/util/yaml"
	"k8s.io/client-go/discovery"
	"k8s.io/client-go/metadata"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/controllers/controlplane"
	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
)

// These tests claim the requirements of docs/specs/controlplane/spec.md about the network plugin that envtest can
// show: CP-203, CP-204, CP-207, and CP-208 for the objects that the operator writes and deletes, the parts of CP-180
// and CP-181 about the reason NetworkPluginNotReady, and the parts of CP-191 and CP-209 about the objects of Cilium. No
// Pod runs in envtest, so the test writes the status of the Pods of Cilium as it does for kube-proxy, and creates a
// CustomResourceDefinition of cilium.io itself, as the Cilium operator would. What Cilium does on nodes, CP-205 and
// CP-206, is left to the end-to-end tests.
//
// The rendering of Cilium and the list of retired add-on objects of a later release are given to the operator with
// harness.RestartManagerWithAddonSources, which main.go cannot reach: the list that this release embeds is empty.

// ciliumManifestsFile is the rendering of Cilium that the operator embeds, relative to this package.
const ciliumManifestsFile = "../../../controllers/controlplane/cilium/manifests.yaml"

// otherFieldManager is the field manager of objects that someone other than the operator writes.
const otherFieldManager = "someone-else"

// ciliumObjects returns an empty object of each object of Cilium, with its namespace and name.
func ciliumObjects() []client.Object {
	return harness.CiliumObjects()
}

// readRendering parses the rendering of Cilium that the operator embeds into its objects, in the order of the file.
func readRendering() []*unstructured.Unstructured {
	data, err := os.ReadFile(ciliumManifestsFile)
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
	return parseRendering(data)
}

func parseRendering(data []byte) []*unstructured.Unstructured {
	var objs []*unstructured.Unstructured
	decoder := utilyaml.NewYAMLOrJSONDecoder(bytes.NewReader(data), 4096)
	for {
		var content map[string]any
		err := decoder.Decode(&content)
		if errors.Is(err, io.EOF) {
			return objs
		}
		ExpectWithOffset(2, err).NotTo(HaveOccurred())
		if len(content) > 0 {
			objs = append(objs, &unstructured.Unstructured{Object: content})
		}
	}
}

// writeRendering writes objects back into a stream of YAML documents, as 'make cilium-manifests' writes a rendering.
func writeRendering(objs []*unstructured.Unstructured) []byte {
	var out bytes.Buffer
	for _, obj := range objs {
		raw, err := json.Marshal(obj.Object)
		ExpectWithOffset(1, err).NotTo(HaveOccurred())
		out.WriteString("---\n")
		out.Write(raw)
		out.WriteString("\n")
	}
	return out.Bytes()
}

// normalized returns a value with every number as a float64, so that a value read from YAML and one read from the
// API server compare equal.
func normalized(value any) any {
	raw, err := json.Marshal(value)
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
	var out any
	ExpectWithOffset(1, json.Unmarshal(raw, &out)).To(Succeed())
	return out
}

// subsetOf returns "" when every field of want is in got with the same value, and otherwise the path of the first
// field that differs. A list has to have as many elements as want has, each a subset of the element of want. A field
// that want does not give, or gives as null, such as the spec of the Namespace or an empty map of annotations of the
// rendering, may have any value in got: the API server fills some in, such as the finalizers of a Namespace. A field
// that want gives with the zero value of its type may be left out of got.
func subsetOf(want, got any, path string) string {
	if want == nil {
		return ""
	}
	switch w := want.(type) {
	case map[string]any:
		g, ok := got.(map[string]any)
		if !ok {
			return path
		}
		for key, value := range w {
			if diff := subsetOf(value, g[key], path+"."+key); diff != "" {
				return diff
			}
		}
		return ""
	case []any:
		g, ok := got.([]any)
		if !ok || len(g) != len(w) {
			return path
		}
		for i := range w {
			if diff := subsetOf(w[i], g[i], fmt.Sprintf("%s[%d]", path, i)); diff != "" {
				return diff
			}
		}
		return ""
	default:
		// The API server leaves out a field with the zero value of its type, such as an initialDelaySeconds of 0,
		// which is what the field means when it is left out.
		if got == nil && (want == false || want == "" || want == float64(0)) {
			return ""
		}
		if fmt.Sprint(want) != fmt.Sprint(got) {
			return fmt.Sprintf("%s: want %v, got %v", path, want, got)
		}
		return ""
	}
}

// getUnstructured reads an object of the workload cluster with the kind of obj.
func getUnstructured(ctx context.Context, obj *unstructured.Unstructured) (*unstructured.Unstructured, error) {
	got := &unstructured.Unstructured{}
	got.SetGroupVersionKind(obj.GroupVersionKind())
	err := workload().Get(ctx, client.ObjectKeyFromObject(obj), got)
	return got, err
}

// hasManager says whether an object has an entry of the operator's field manager in metadata.managedFields.
func hasManager(obj metav1.Object) bool {
	for _, entry := range obj.GetManagedFields() {
		if entry.Manager == joiningFieldManager {
			return true
		}
	}
	return false
}

// hasFieldsOfTheAddons says whether an object of the rendering gives a field besides its apiVersion, kind, name, and
// namespace. Server-side apply keeps no entry of a field manager that owns no field, so only such an object gets an
// entry of the operator when the operator writes it (CP-190). The ServiceAccounts of the rendering have none, as the
// ServiceAccounts kube-proxy and coredns that the operator builds have none.
func hasFieldsOfTheAddons(obj *unstructured.Unstructured) bool {
	for key, value := range obj.Object {
		switch key {
		case "apiVersion", "kind":
		case "metadata":
			metadata, _ := value.(map[string]any)
			for field, v := range metadata {
				if field != "name" && field != "namespace" && v != nil {
					return true
				}
			}
		default:
			if value != nil {
				return true
			}
		}
	}
	return false
}

// ciliumObjectsAsRendered returns a function that fails unless every object of the rendering exists in the workload
// cluster with every field that the rendering gives it, under an entry of the operator's field manager when the
// rendering gives it a field to own (CP-203, CP-190).
func ciliumObjectsAsRendered(ctx context.Context, rendering []*unstructured.Unstructured) func() error {
	return func() error {
		for _, want := range rendering {
			got, err := getUnstructured(ctx, want)
			if err != nil {
				return err
			}
			if hasFieldsOfTheAddons(want) && !hasManager(got) {
				return fmt.Errorf("%s %s has no entry of the operator", want.GetKind(), want.GetName())
			}
			if diff := subsetOf(normalized(want.Object["spec"]), normalized(got.Object["spec"]), "spec"); diff != "" {
				return fmt.Errorf("%s %s differs at %s", want.GetKind(), want.GetName(), diff)
			}
			for _, field := range []string{"data", "rules", "roleRef", "subjects"} {
				if diff := subsetOf(normalized(want.Object[field]), normalized(got.Object[field]), field); diff != "" {
					return fmt.Errorf("%s %s differs at %s", want.GetKind(), want.GetName(), diff)
				}
			}
		}
		return nil
	}
}

// deleteCiliumObjects deletes the objects of Cilium from the workload cluster and waits until they are gone. The
// workload cluster of envtest has no controller that finishes the deletion of a namespace, so the Namespace
// cilium-secrets stays, without the entries of the operator in its metadata.managedFields.
func deleteCiliumObjects(ctx context.Context) {
	var deleted []client.Object
	for _, obj := range ciliumObjects() {
		if _, ok := obj.(*corev1.Namespace); ok {
			continue
		}
		deleted = append(deleted, obj)
	}
	deleteObjects(ctx, func() []client.Object { return deleted })
	EventuallyWithOffset(1, func() error {
		ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "cilium-secrets"}}
		if err := getWorkload(ctx, ns); err != nil {
			return client.IgnoreNotFound(err)
		}
		if len(ns.ManagedFields) == 0 {
			return nil
		}
		// An empty entry clears metadata.managedFields.
		ns.ManagedFields = []metav1.ManagedFieldsEntry{{}}
		return workload().Update(ctx, ns)
	}, harness.Timeout, harness.Interval).Should(Succeed())
}

// servedControlPlaneWith creates a ready Etcd object and the ControlPlane object "first" with the network plugin
// plugin, as servedControlPlane does, and serves its workload cluster.
func servedControlPlaneWith(ctx context.Context, namespace string, plugin kubernetesimalv1alpha1.NetworkPlugin) {
	e := readyEtcd(ctx, namespace)
	harness.NewControlPlaneWithPlugin(ctx, namespace, "first", e.Name, joiningServiceCIDR, plugin)
	harness.WorkloadClusters.Serve(namespace, "first")
}

// availableWith creates the served control plane "first" with the network plugin plugin, makes it Available, and
// waits until every object for joining and every add-on object of every control plane exists.
func availableWith(ctx context.Context, namespace string, plugin kubernetesimalv1alpha1.NetworkPlugin) time.Time {
	servedControlPlaneWith(ctx, namespace, plugin)
	since := makeAvailable(ctx, namespace)
	waitForAllObjectsForJoining(ctx, since.Add(writtenWithin))
	waitForAllAddonObjects(ctx, since.Add(writtenWithin))
	return since
}

// ciliumObjectsWithEntryOfTheOperator returns the names of the objects of Cilium that exist and have an entry of the
// operator's field manager.
func ciliumObjectsWithEntryOfTheOperator(ctx context.Context) func() ([]string, error) {
	return func() ([]string, error) {
		var names []string
		for _, obj := range ciliumObjects() {
			if err := getWorkload(ctx, obj); err != nil {
				if apierrors.IsNotFound(err) {
					continue
				}
				return nil, err
			}
			if hasManager(obj) {
				names = append(names, workloadObjectName(obj))
			}
		}
		return names, nil
	}
}

// retiredObject is an object that an earlier release of the operator may have written, and the line of the list of
// retired add-on objects that names it.
type retiredObject struct {
	obj    *unstructured.Unstructured
	plugin string
}

func (r retiredObject) line() string {
	return fmt.Sprintf("- {apiVersion: %q, kind: %q, namespace: %q, name: %q, plugin: %q}\n",
		r.obj.GetAPIVersion(), r.obj.GetKind(), r.obj.GetNamespace(), r.obj.GetName(), r.plugin)
}

// newRetiredObject returns an object of kube-system that the test writes with a field manager.
func newRetiredObject(kind, name, plugin string) retiredObject {
	obj := &unstructured.Unstructured{}
	obj.SetAPIVersion("v1")
	obj.SetKind(kind)
	obj.SetNamespace("kube-system")
	obj.SetName(name)
	switch kind {
	case "ConfigMap":
		obj.Object["data"] = map[string]any{"written": "by an earlier release"}
	case "Secret":
		obj.Object["stringData"] = map[string]any{"written": "by an earlier release"}
	case "PersistentVolumeClaim":
		obj.Object["spec"] = map[string]any{
			"accessModes": []any{"ReadWriteOnce"},
			"resources":   map[string]any{"requests": map[string]any{"storage": "1Gi"}},
		}
	}
	return retiredObject{obj: obj, plugin: plugin}
}

// newRetiredClusterRoleBinding returns a ClusterRoleBinding that an earlier release may have written as an object for
// joining, such as those of CP-151.
func newRetiredClusterRoleBinding(name string) retiredObject {
	obj := &unstructured.Unstructured{}
	obj.SetAPIVersion("rbac.authorization.k8s.io/v1")
	obj.SetKind("ClusterRoleBinding")
	obj.SetName(name)
	obj.Object["roleRef"] = map[string]any{
		"apiGroup": "rbac.authorization.k8s.io", "kind": "ClusterRole", "name": "system:node-bootstrapper",
	}
	obj.Object["subjects"] = []any{map[string]any{
		"apiGroup": "rbac.authorization.k8s.io", "kind": "Group", "name": "system:bootstrappers:kubeadm:default-node-token",
	}}
	return retiredObject{obj: obj}
}

// writeRetiredObject writes an object into the workload cluster with an apply of a field manager, as an earlier
// release of the operator or someone else would have, and returns its UID.
func writeRetiredObject(ctx context.Context, r retiredObject, manager string) types.UID {
	ExpectWithOffset(1, workload().Apply(ctx, client.ApplyConfigurationFromUnstructured(r.obj.DeepCopy()),
		client.FieldOwner(manager), client.ForceOwnership)).To(Succeed())
	written, err := getUnstructured(ctx, r.obj)
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
	return written.GetUID()
}

// uidOf returns a function that returns the UID of an object of the workload cluster, or "" while it does not exist.
func uidOf(ctx context.Context, r retiredObject) func() (types.UID, error) {
	return func() (types.UID, error) {
		got, err := getUnstructured(ctx, r.obj)
		if apierrors.IsNotFound(err) {
			return "", nil
		}
		if err != nil {
			return "", err
		}
		return got.GetUID(), nil
	}
}

// deleteRetiredObjects deletes objects that a test wrote, and waits until they are gone.
func deleteRetiredObjects(ctx context.Context, objs ...retiredObject) {
	for _, r := range objs {
		EventuallyWithOffset(1, func() (types.UID, error) {
			if err := workload().Delete(ctx, r.obj.DeepCopy()); err != nil && !apierrors.IsNotFound(err) {
				return "", err
			}
			// A PersistentVolumeClaim keeps its finalizer without the controllers of Kubernetes.
			got, err := getUnstructured(ctx, r.obj)
			if err == nil && len(got.GetFinalizers()) > 0 {
				got.SetFinalizers(nil)
				if err := workload().Update(ctx, got); err != nil {
					return "", err
				}
			}
			return uidOf(ctx, r)()
		}, harness.Timeout, harness.Interval).Should(BeEmpty())
	}
}

// restartWithRetired restarts the operator with a list of retired add-on objects, and restarts it with the embedded
// one when the test ends.
func restartWithRetired(objs ...retiredObject) {
	var list strings.Builder
	for _, r := range objs {
		list.WriteString(r.line())
	}
	harness.RestartManagerWithAddonSources(&controlplane.AddonSources{RetiredAddons: []byte(list.String())})
	DeferCleanup(func() { harness.RestartManagerWithAddonSources(nil) })
}

// ciliumAgentPod and ciliumOperatorPod create a Pod of the DaemonSet cilium on a node, and of the Deployment
// cilium-operator, as their controllers and the scheduler would, with a state of its container.
func ciliumAgentPod(ctx context.Context, node string, state podState) {
	name := "cilium-" + node
	createPod(ctx, name, selectedLabels(ctx, &appsv1.DaemonSet{ObjectMeta: metav1.ObjectMeta{Name: "cilium"}}),
		node, "cilium-agent")
	setPodState(ctx, name, state)
}

func ciliumOperatorPod(ctx context.Context, name, node string, state podState) {
	createPod(ctx, name,
		selectedLabels(ctx, &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: "cilium-operator"}}),
		node, "cilium-operator")
	setPodState(ctx, name, state)
}

// managedByTheOperator returns the name of every object of the workload cluster that has an entry of the operator's
// field manager in its metadata.managedFields, of every kind that the workload cluster serves.
func managedByTheOperator(ctx context.Context) []string {
	config := harness.WorkloadClusters.Config()
	discoveryClient, err := discovery.NewDiscoveryClientForConfig(config)
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
	lists, err := discoveryClient.ServerPreferredResources()
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
	metadataClient, err := metadata.NewForConfig(config)
	ExpectWithOffset(1, err).NotTo(HaveOccurred())

	var managed []string
	for _, list := range lists {
		gv, err := schema.ParseGroupVersion(list.GroupVersion)
		ExpectWithOffset(1, err).NotTo(HaveOccurred())
		for _, res := range list.APIResources {
			listable := false
			for _, verb := range res.Verbs {
				listable = listable || verb == "list"
			}
			if !listable {
				continue
			}
			objects, err := metadataClient.Resource(gv.WithResource(res.Name)).List(ctx, metav1.ListOptions{})
			ExpectWithOffset(1, err).NotTo(HaveOccurred(), "listing %s", res.Name)
			for _, obj := range objects.Items {
				if hasManager(&obj) {
					managed = append(managed, gv.Group+" "+harness.WorkloadObjectName(res.Kind, obj.Namespace, obj.Name))
				}
			}
		}
	}
	return managed
}

// ciliumNodeCRD is a CustomResourceDefinition of cilium.io, as the Cilium operator creates it.
func ciliumNodeCRD() *apiextensionsv1.CustomResourceDefinition {
	return &apiextensionsv1.CustomResourceDefinition{
		ObjectMeta: metav1.ObjectMeta{Name: "ciliumnodes.cilium.io"},
		Spec: apiextensionsv1.CustomResourceDefinitionSpec{
			Group: "cilium.io",
			Names: apiextensionsv1.CustomResourceDefinitionNames{
				Kind: "CiliumNode", ListKind: "CiliumNodeList", Plural: "ciliumnodes", Singular: "ciliumnode",
			},
			Scope: apiextensionsv1.ClusterScoped,
			Versions: []apiextensionsv1.CustomResourceDefinitionVersion{{
				Name: "v2", Served: true, Storage: true,
				Schema: &apiextensionsv1.CustomResourceValidation{OpenAPIV3Schema: &apiextensionsv1.JSONSchemaProps{
					Type: "object", XPreserveUnknownFields: ptrTo(true),
				}},
			}},
		},
	}
}

func ptrTo[T any](v T) *T { return &v }

// expectOnEveryLinuxNode checks that a Pod template runs on every node, as CP-160 means it: it tolerates every taint.
// Unlike kube-proxy, the agents of the rendering select the nodes that run Linux, which every node of a node pool
// does, and keep to one Pod a node with an anti-affinity to each other, which keeps no node out.
func expectOnEveryLinuxNode(template *corev1.PodTemplateSpec) {
	ExpectWithOffset(1, template.Spec.Tolerations).To(ContainElement(corev1.Toleration{
		Operator: corev1.TolerationOpExists,
	}), "a toleration of every taint")
	for key, value := range template.Spec.NodeSelector {
		ExpectWithOffset(1, key+"="+value).To(Equal(corev1.LabelOSStable+"=linux"), "a selector of nodes")
	}
	if affinity := template.Spec.Affinity; affinity != nil {
		ExpectWithOffset(1, affinity.NodeAffinity).To(BeNil())
		ExpectWithOffset(1, affinity.PodAffinity).To(BeNil())
	}
	ExpectWithOffset(1, template.Spec.NodeName).To(BeEmpty())
}

// crdScheme returns a scheme with the kind CustomResourceDefinition.
func crdScheme() *runtime.Scheme {
	scheme := runtime.NewScheme()
	ExpectWithOffset(1, apiextensionsv1.AddToScheme(scheme)).To(Succeed())
	return scheme
}

var _ = Describe("The network plugin of a control plane", func() {
	var (
		ctx       context.Context
		namespace string
	)

	BeforeEach(func() {
		ctx = context.Background()
		harness.ResetFakes()
		namespace = harness.NewNamespace(ctx)
		deleteNodesAndPods(ctx)
		deleteObjectsForJoining(ctx)
		deleteAddonObjects(ctx)
		deleteCiliumObjects(ctx)
	})

	AfterEach(func() {
		harness.ResetFakes()
		deleteNodesAndPods(ctx)
		deleteCiliumObjects(ctx)
	})

	Context("with Cilium, once the control plane is Available", func() {
		var since time.Time

		BeforeEach(func() {
			since = availableWith(ctx, namespace, kubernetesimalv1alpha1.NetworkPluginCilium)
		})

		It("[CP-203] writes the objects of Cilium as the rendering has them, under the operator's field manager, "+
			"within one minute, next to the add-on objects of every control plane", func() {
			rendering := readRendering()
			Expect(rendering).To(HaveLen(len(ciliumObjects())))
			Eventually(ciliumObjectsAsRendered(ctx, rendering), time.Until(since.Add(writtenWithin)), harness.Interval).
				Should(Succeed())
			Eventually(addonObjectsAsSpecified(ctx, namespace), harness.Timeout, harness.Interval).Should(Succeed())

			By("finding the objects that CP-203 describes")
			ds := &appsv1.DaemonSet{ObjectMeta: metav1.ObjectMeta{Namespace: "kube-system", Name: "cilium"}}
			Expect(getWorkload(ctx, ds)).To(Succeed())
			Expect(ds.Spec.Template.Spec.HostNetwork).To(BeTrue())
			Expect(ds.Spec.Template.Spec.ServiceAccountName).To(Equal("cilium"))
			expectOnEveryLinuxNode(&ds.Spec.Template)
			deployment := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{
				Namespace: "kube-system", Name: "cilium-operator",
			}}
			Expect(getWorkload(ctx, deployment)).To(Succeed())
			Expect(deployment.Spec.Replicas).To(HaveValue(BeEquivalentTo(1)))
			Expect(deployment.Spec.Template.Spec.HostNetwork).To(BeTrue())
			Expect(deployment.Spec.Template.Spec.ServiceAccountName).To(Equal("cilium-operator"))
			config, err := kubeSystemConfigMap(ctx, "cilium-config")
			Expect(err).NotTo(HaveOccurred())
			Expect(config.Data).To(And(
				HaveKeyWithValue("routing-mode", "tunnel"),
				HaveKeyWithValue("tunnel-protocol", "vxlan"),
				HaveKeyWithValue("ipam", "kubernetes"),
				HaveKeyWithValue("kube-proxy-replacement", "false"),
				HaveKeyWithValue("cni-chaining-mode", "portmap"),
				HaveKeyWithValue("enable-l7-proxy", "false"),
				HaveKeyWithValue("enable-hubble", "false"),
			))

			By("writing an object of Cilium again within one minute after it is deleted")
			Expect(workload().Delete(ctx, &rbacv1.RoleBinding{ObjectMeta: metav1.ObjectMeta{
				Namespace: "kube-system", Name: "cilium-config-agent",
			}})).To(Succeed())
			Eventually(ciliumObjectsAsRendered(ctx, rendering), writtenWithin, harness.Interval).Should(Succeed())
		})

		It("[CP-207] changes no Pod template when it writes the same data into cilium-config, also when it puts "+
			"back a field that someone else changed, and changes both Pod templates in the same write when the "+
			"data that a release writes differs", func() {
			rendering := readRendering()
			Eventually(ciliumObjectsAsRendered(ctx, rendering), time.Until(since.Add(writtenWithin)), harness.Interval).
				Should(Succeed())
			ds := &appsv1.DaemonSet{ObjectMeta: metav1.ObjectMeta{Namespace: "kube-system", Name: "cilium"}}
			deployment := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{
				Namespace: "kube-system", Name: "cilium-operator",
			}}
			Expect(getWorkload(ctx, ds)).To(Succeed())
			Expect(getWorkload(ctx, deployment)).To(Succeed())
			dsGeneration, deploymentGeneration := ds.Generation, deployment.Generation

			By("changing a field of cilium-config, which the operator puts back")
			config := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Namespace: "kube-system", Name: "cilium-config"}}
			harness.Change(ctx, workload(), config, func() { config.Data["routing-mode"] = "native" })
			Eventually(func() (map[string]string, error) {
				err := getWorkload(ctx, config)
				return config.Data, err
			}, writtenWithin, harness.Interval).Should(HaveKeyWithValue("routing-mode", "tunnel"))
			waitForPass(namespace)
			Expect(getWorkload(ctx, ds)).To(Succeed())
			Expect(getWorkload(ctx, deployment)).To(Succeed())
			Expect(ds.Generation).To(Equal(dsGeneration), "the Pod template of the DaemonSet cilium changed")
			Expect(deployment.Generation).To(Equal(deploymentGeneration),
				"the Pod template of the Deployment cilium-operator changed")

			By("starting a release whose rendering has other data in cilium-config, with its checksum")
			const checksumAnnotation = "cilium.io/cilium-configmap-checksum"
			const otherChecksum = "0000000000000000000000000000000000000000000000000000000000000000"
			for _, obj := range rendering {
				switch {
				case obj.GetKind() == "ConfigMap" && obj.GetName() == "cilium-config":
					Expect(unstructured.SetNestedField(obj.Object, "true", "data", "debug")).To(Succeed())
				case obj.GetKind() == "DaemonSet" || obj.GetKind() == "Deployment":
					Expect(unstructured.SetNestedField(obj.Object, otherChecksum,
						"spec", "template", "metadata", "annotations", checksumAnnotation)).To(Succeed())
				}
			}
			harness.RestartManagerWithAddonSources(&controlplane.AddonSources{CiliumManifests: writeRendering(rendering)})
			DeferCleanup(func() { harness.RestartManagerWithAddonSources(nil) })
			deadline := time.Now().Add(writtenWithin)
			Eventually(ciliumObjectsAsRendered(ctx, rendering), time.Until(deadline), harness.Interval).Should(Succeed())
			Expect(getWorkload(ctx, ds)).To(Succeed())
			Expect(getWorkload(ctx, deployment)).To(Succeed())
			Expect(ds.Spec.Template.Annotations).To(HaveKeyWithValue(checksumAnnotation, otherChecksum))
			Expect(deployment.Spec.Template.Annotations).To(HaveKeyWithValue(checksumAnnotation, otherChecksum))
			Expect(ds.Generation).To(BeNumerically(">", dsGeneration))
			Expect(deployment.Generation).To(BeNumerically(">", deploymentGeneration))
		})

		It("[CP-208] deletes the retired add-on objects with an entry of the operator's field manager within one "+
			"minute after a release starts, an object for joining among them, and leaves the others: one without "+
			"such an entry, a Secret, a PersistentVolumeClaim, and one of the other network plugin", func() {
			managed := newRetiredObject("ConfigMap", "retired-managed", "")
			ofCilium := newRetiredObject("ConfigMap", "retired-of-cilium", "Cilium")
			forJoining := newRetiredClusterRoleBinding("kubernetesimal:retired-for-joining")
			unmanaged := newRetiredObject("ConfigMap", "retired-unmanaged", "")
			secret := newRetiredObject("Secret", "retired-secret", "")
			claim := newRetiredObject("PersistentVolumeClaim", "retired-claim", "Cilium")
			ofNone := newRetiredObject("ConfigMap", "retired-of-none", "None")
			all := []retiredObject{managed, ofCilium, forJoining, unmanaged, secret, claim, ofNone}
			DeferCleanup(func() { deleteRetiredObjects(ctx, all...) })

			By("writing the objects as an earlier release, or someone else, would have")
			uids := map[string]types.UID{}
			for _, r := range all {
				manager := joiningFieldManager
				if r.obj.GetName() == unmanaged.obj.GetName() {
					manager = otherFieldManager
				}
				uids[r.obj.GetName()] = writeRetiredObject(ctx, r, manager)
			}

			By("starting a release that lists them as retired")
			restartWithRetired(all...)
			deadline := time.Now().Add(writtenWithin)
			for _, r := range []retiredObject{managed, ofCilium, forJoining} {
				Eventually(uidOf(ctx, r), time.Until(deadline), harness.Interval).Should(BeEmpty(),
					"%s was deleted", r.obj.GetName())
			}

			By("leaving the others as they are")
			waitForPass(namespace)
			waitForPass(namespace)
			for _, r := range []retiredObject{unmanaged, secret, claim, ofNone} {
				Expect(uidOf(ctx, r)()).To(Equal(uids[r.obj.GetName()]), "%s stays", r.obj.GetName())
			}
			Expect(ciliumObjectsAsRendered(ctx, readRendering())()).To(Succeed())
		})

		It("[CP-195] [CP-196] writes a rolling update of one node at a time for the DaemonSet cilium, and puts "+
			"maxUnavailable and maxSurge back within one minute when someone else changes them", func() {
			Eventually(ciliumObjectsAsRendered(ctx, readRendering()), time.Until(since.Add(writtenWithin)),
				harness.Interval).Should(Succeed())
			agents := func() client.Object {
				return &appsv1.DaemonSet{ObjectMeta: metav1.ObjectMeta{Namespace: "kube-system", Name: "cilium"}}
			}
			Expect(oneNodeAtATime(ctx, agents)()).To(Succeed())

			By("changing maxUnavailable as someone else")
			changed := agents()
			changeRollingUpdate(ctx, changed, ptrTo(intstr.FromInt32(2)), nil)
			Expect(oneNodeAtATimeOf(changed)).NotTo(Succeed(), "the change as the API server answered it")
			Eventually(oneNodeAtATime(ctx, agents), writtenWithin, harness.Interval).Should(Succeed())

			By("changing maxSurge as someone else")
			changed = agents()
			changeRollingUpdate(ctx, changed, nil, ptrTo(intstr.FromInt32(1)))
			Expect(oneNodeAtATimeOf(changed)).NotTo(Succeed(), "the change as the API server answered it")
			Eventually(oneNodeAtATime(ctx, agents), writtenWithin, harness.Interval).Should(Succeed())
		})

		It("[CP-180] [CP-181] has AddonsReady False with the reason NetworkPluginNotReady while a node has no "+
			"ready Pod of the DaemonSet cilium or no Pod of the Deployment cilium-operator is ready, naming why", func() {
			Eventually(ciliumObjectsAsRendered(ctx, readRendering()), time.Until(since.Add(writtenWithin)),
				harness.Interval).Should(Succeed())

			By("having ready nodes with ready Pods of kube-proxy and no Pod of Cilium")
			createNode(ctx, "node-1", true)
			createNode(ctx, "node-2", true)
			kubeProxyPod(ctx, "node-1", ready)
			kubeProxyPod(ctx, "node-2", ready)
			coreDNSPod(ctx, "coredns-a", "node-1", ready)
			eventuallyAddonsReady(ctx, namespace, haveAddonsReady(metav1.ConditionFalse,
				kubernetesimalv1alpha1.ControlPlaneReasonNetworkPluginNotReady,
				And(MatchRegexp(`node-1\b[^;]*no Pod of the DaemonSet cilium`),
					MatchRegexp(`node-2\b[^;]*no Pod of the DaemonSet cilium`),
					ContainSubstring("no Pod of the Deployment cilium-operator exists"))))

			By("having agents that wait and have terminated, and a Cilium operator that waits")
			ciliumAgentPod(ctx, "node-1", waitingFor("ErrImagePull"))
			ciliumAgentPod(ctx, "node-2", terminatedWith("OOMKilled"))
			ciliumOperatorPod(ctx, "cilium-operator-a", "node-1", waitingFor("CrashLoopBackOff"))
			eventuallyAddonsReady(ctx, namespace, haveAddonsReady(metav1.ConditionFalse,
				kubernetesimalv1alpha1.ControlPlaneReasonNetworkPluginNotReady,
				And(MatchRegexp(`node-1\b[^;]*ErrImagePull`), MatchRegexp(`node-2\b[^;]*OOMKilled`),
					MatchRegexp(`cilium-operator-a\b[^;]*CrashLoopBackOff`))))

			By("having ready agents, and a Cilium operator that runs and is not ready")
			setPodState(ctx, "cilium-node-1", ready)
			setPodState(ctx, "cilium-node-2", ready)
			setPodState(ctx, "cilium-operator-a", runsNotReady)
			eventuallyAddonsReady(ctx, namespace, haveAddonsReady(metav1.ConditionFalse,
				kubernetesimalv1alpha1.ControlPlaneReasonNetworkPluginNotReady,
				And(MatchRegexp(`cilium-operator-a\b[^;]*runs`), Not(ContainSubstring("node-1")))))

			By("having a ready Cilium operator, and no ready Pod of coredns on nodes that are not ready")
			setPodState(ctx, "cilium-operator-a", ready)
			setPodState(ctx, "coredns-a", runsNotReady)
			setNodeReady(ctx, "node-1", false)
			setNodeReady(ctx, "node-2", false)
			eventuallyAddonsReady(ctx, namespace, haveAddonsReady(metav1.ConditionFalse,
				kubernetesimalv1alpha1.ControlPlaneReasonClusterDNSNotReady,
				And(MatchRegexp(`coredns-a\b[^;]*runs`), Not(ContainSubstring("network plugin")))))

			By("having a ready Pod of coredns")
			setPodState(ctx, "coredns-a", ready)
			eventuallyAddonsReady(ctx, namespace, haveAddonsReady(metav1.ConditionTrue,
				kubernetesimalv1alpha1.ControlPlaneReasonAddonsReady, Not(BeEmpty())))

			By("losing the Pod of the agents of a node")
			deletePod(ctx, "cilium-node-2")
			eventuallyAddonsReady(ctx, namespace, haveAddonsReady(metav1.ConditionFalse,
				kubernetesimalv1alpha1.ControlPlaneReasonNetworkPluginNotReady,
				And(MatchRegexp(`node-2\b[^;]*no Pod of the DaemonSet cilium`), Not(ContainSubstring("node-1")))))
		})

		It("[CP-191] [CP-209] writes no CustomResourceDefinition and no object of cilium.io, leaves those that "+
			"Cilium creates and what Cilium writes into the objects of Cilium, and has an entry of its field manager "+
			"only in the objects of the control plane", func() {
			Eventually(ciliumObjectsAsRendered(ctx, readRendering()), time.Until(since.Add(writtenWithin)),
				harness.Interval).Should(Succeed())

			By("creating a CustomResourceDefinition of cilium.io and an object of its kind, as the Cilium operator would")
			crdClient, err := client.New(harness.WorkloadClusters.Config(), client.Options{Scheme: crdScheme()})
			Expect(err).NotTo(HaveOccurred())
			crd := ciliumNodeCRD()
			Expect(client.IgnoreAlreadyExists(crdClient.Create(ctx, crd))).To(Succeed())
			Expect(crdClient.Get(ctx, client.ObjectKeyFromObject(crd), crd)).To(Succeed())
			ciliumNode := &unstructured.Unstructured{Object: map[string]any{
				"apiVersion": "cilium.io/v2", "kind": "CiliumNode",
				"metadata": map[string]any{"name": "node-1"},
				"spec":     map[string]any{"addresses": []any{map[string]any{"type": "InternalIP", "ip": "192.0.2.10"}}},
			}}
			Eventually(func() error {
				return workload().Apply(ctx, client.ApplyConfigurationFromUnstructured(ciliumNode.DeepCopy()),
					client.FieldOwner("cilium-operator"), client.ForceOwnership)
			}, harness.Timeout, harness.Interval).Should(Succeed())
			node, err := getUnstructured(ctx, ciliumNode)
			Expect(err).NotTo(HaveOccurred())

			By("annotating cilium-config, as the Cilium agents do")
			annotation := &unstructured.Unstructured{Object: map[string]any{
				"apiVersion": "v1", "kind": "ConfigMap",
				"metadata": map[string]any{
					"namespace": "kube-system", "name": "cilium-config",
					"annotations": map[string]any{"example.cilium.io/written-by": "cilium-agent"},
				},
			}}
			Expect(workload().Apply(ctx, client.ApplyConfigurationFromUnstructured(annotation),
				client.FieldOwner("cilium-agent"))).To(Succeed())

			By("letting the operator write the objects again")
			Expect(workload().Delete(ctx, &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{
				Namespace: "kube-system", Name: "coredns",
			}})).To(Succeed())
			waitForAllAddonObjects(ctx, time.Now().Add(writtenWithin))
			waitForPass(namespace)
			waitForPass(namespace)

			By("finding an entry of the operator only in the objects of the control plane")
			var objectsOfTheControlPlane []string
			for _, objs := range [][]client.Object{
				harness.ObjectsForJoining(), harness.AddonObjects(), harness.TunnelObjects(), ciliumObjects(),
			} {
				for _, obj := range objs {
					objectsOfTheControlPlane = append(objectsOfTheControlPlane, workloadObjectName(obj))
				}
			}
			managed := managedByTheOperator(ctx)
			for _, name := range managed {
				group, object, _ := strings.Cut(name, " ")
				Expect(group).NotTo(Equal("apiextensions.k8s.io"), "the operator wrote %s", object)
				Expect(group).NotTo(Equal("cilium.io"), "the operator wrote %s", object)
				Expect(objectsOfTheControlPlane).To(ContainElement(object))
			}
			for _, call := range writesFor(namespace) {
				Expect(objectsOfTheControlPlane).To(ContainElement(call.Object),
					"the operator made the request %s for %q", call.Request, call.Object)
			}

			By("finding what Cilium created and wrote as it was")
			Expect(crdClient.Get(ctx, client.ObjectKeyFromObject(crd), crd)).To(Succeed())
			Expect(hasManager(crd)).To(BeFalse())
			gotNode, err := getUnstructured(ctx, ciliumNode)
			Expect(err).NotTo(HaveOccurred())
			Expect(gotNode.GetResourceVersion()).To(Equal(node.GetResourceVersion()))
			config, err := kubeSystemConfigMap(ctx, "cilium-config")
			Expect(err).NotTo(HaveOccurred())
			Expect(config.Annotations).To(HaveKeyWithValue("example.cilium.io/written-by", "cilium-agent"))

			By("deleting the ControlPlane object, which leaves them")
			deleteControlPlane(ctx, namespace)
			Eventually(stateOf(ctx, firstControlPlane(namespace)), harness.Timeout, harness.Interval).
				Should(Equal(absent))
			Expect(crdClient.Get(ctx, client.ObjectKeyFromObject(crd), crd)).To(Succeed())
			Expect(crd.DeletionTimestamp).To(BeNil())
			gotNode, err = getUnstructured(ctx, ciliumNode)
			Expect(err).NotTo(HaveOccurred())
			Expect(gotNode.GetUID()).To(Equal(node.GetUID()))
		})
	})

	It("[CP-204] with None, writes no object of Cilium, and leaves an object of such a name that someone else "+
		"created", func() {
		By("creating an object with the name of an object of Cilium before the control plane is Available")
		config := &corev1.ConfigMap{
			ObjectMeta: metav1.ObjectMeta{Namespace: "kube-system", Name: "cilium-config"},
			Data:       map[string]string{"routing-mode": "native"},
		}
		Expect(workload().Create(ctx, config)).To(Succeed())
		resourceVersion := config.ResourceVersion
		DeferCleanup(func() {
			Expect(client.IgnoreNotFound(workload().Delete(ctx, config))).To(Succeed())
		})

		By("making a control plane with None Available")
		since := availableWith(ctx, namespace, kubernetesimalv1alpha1.NetworkPluginNone)
		Eventually(addonObjectsAsSpecified(ctx, namespace), time.Until(since.Add(writtenWithin)), harness.Interval).
			Should(Succeed())
		waitForPass(namespace)
		waitForPass(namespace)

		Expect(ciliumObjectsWithEntryOfTheOperator(ctx)()).To(BeEmpty())
		Expect(getWorkload(ctx, config)).To(Succeed())
		Expect(config.ResourceVersion).To(Equal(resourceVersion), "the object was left as it was")
		for _, call := range writesFor(namespace) {
			Expect(call.Object).NotTo(ContainSubstring("cilium"), "the operator made the request %s", call.Request)
		}
	})

	It("[CP-208] with None, deletes no retired add-on object of Cilium, and deletes one of every control plane",
		func() {
			ofCilium := newRetiredObject("ConfigMap", "retired-of-cilium", "Cilium")
			ofEvery := newRetiredObject("ConfigMap", "retired-of-every", "")
			DeferCleanup(func() { deleteRetiredObjects(ctx, ofCilium, ofEvery) })
			ciliumUID := writeRetiredObject(ctx, ofCilium, joiningFieldManager)
			writeRetiredObject(ctx, ofEvery, joiningFieldManager)
			restartWithRetired(ofCilium, ofEvery)

			since := availableWith(ctx, namespace, kubernetesimalv1alpha1.NetworkPluginNone)
			Eventually(uidOf(ctx, ofEvery), time.Until(since.Add(writtenWithin)), harness.Interval).Should(BeEmpty())
			waitForPass(namespace)
			Expect(uidOf(ctx, ofCilium)()).To(Equal(ciliumUID))
		})

	It("[CP-208] deletes nothing while the control plane is not Available or a management address is in a range, "+
		"and deletes the retired add-on objects within one minute after neither holds", func() {
		retired := newRetiredObject("ConfigMap", "retired-managed", "")
		DeferCleanup(func() { deleteRetiredObjects(ctx, retired) })
		uid := writeRetiredObject(ctx, retired, joiningFieldManager)
		restartWithRetired(retired)

		By("not answering as the API server")
		servedControlPlaneWith(ctx, namespace, kubernetesimalv1alpha1.NetworkPluginCilium)
		waitForCalls(harness.APIServerMethodReady, serverOf(namespace), 1)
		Consistently(uidOf(ctx, retired), passInterval, harness.Interval).Should(Equal(uid))

		By("answering while a management address is in spec.network.podCIDR")
		harness.ManagementAddresses.Set(insidePodCIDR)
		since := makeAvailable(ctx, namespace)
		waitForAllObjectsForJoining(ctx, since.Add(writtenWithin))
		Eventually(addonsReadyOf(ctx, namespace), writtenWithin, harness.Interval).Should(haveAddonsReady(
			metav1.ConditionFalse, kubernetesimalv1alpha1.ControlPlaneReasonAddressRangeOverlap, Not(BeEmpty())))
		waitForPass(namespace)
		Consistently(uidOf(ctx, retired), passInterval, harness.Interval).Should(Equal(uid))

		By("seeing no management address in a range any more")
		harness.ManagementAddresses.Set(outsideRanges)
		Eventually(uidOf(ctx, retired), writtenWithin, harness.Interval).Should(BeEmpty())
	})
})
