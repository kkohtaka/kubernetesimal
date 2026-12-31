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

package upgrade

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	utilyaml "k8s.io/apimachinery/pkg/util/yaml"
	"k8s.io/client-go/discovery"
	"k8s.io/client-go/dynamic"
	"k8s.io/utils/ptr"
	kubevirtv1 "kubevirt.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
	"sigs.k8s.io/yaml"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
	"github.com/kkohtaka/kubernetesimal/test/envtest/upgrade/generate"
)

const (
	// previousReleaseFile is the pin of the previous release, which test/e2e reads as well.
	previousReleaseFile = "test/previous-release"

	// managementFile, workloadFile, and writtenFile are the files of a scenario that the package generate writes.
	managementFile = "management.yaml"
	workloadFile   = "workload.yaml"
	writtenFile    = "written.yaml"

	// operatorFieldManagerPrefix begins the names of the field managers of the operator.
	operatorFieldManagerPrefix = "kubernetesimal-"
)

// loaderFieldManager is the field manager of the client with which the loader creates objects: the name of the binary
// of the test, as client-go makes it up.
var loaderFieldManager = filepath.Base(os.Args[0])

// repositoryRoot returns the root of the repository.
func repositoryRoot() string {
	_, file, _, ok := runtime.Caller(0)
	Expect(ok).To(BeTrue())
	return filepath.Join(filepath.Dir(file), "..", "..", "..")
}

// previousRelease returns the version of the previous release and the SHA-256 checksum of its install.yaml, as
// test/previous-release names them.
func previousRelease() (version, installSum string) {
	data, err := os.ReadFile(filepath.Join(repositoryRoot(), previousReleaseFile))
	Expect(err).NotTo(HaveOccurred())
	var lines []string
	for line := range strings.Lines(string(data)) {
		if line = strings.TrimSpace(line); line != "" && !strings.HasPrefix(line, "#") {
			lines = append(lines, line)
		}
	}
	Expect(lines).To(HaveLen(1), "%s has more than one line that is not a comment", previousReleaseFile)
	fields := strings.Fields(lines[0])
	for _, field := range fields[1:] {
		if sum, ok := strings.CutPrefix(field, "install.yaml=sha256:"); ok {
			return fields[0], sum
		}
	}
	Fail(previousReleaseFile + " names no checksum of install.yaml")
	return "", ""
}

// testdataOf returns the directory of the test data of the previous release.
func testdataOf(version string) string {
	return filepath.Join(repositoryRoot(), "test", "envtest", "upgrade", "testdata", version)
}

// previousDefinitions returns the CustomResourceDefinitions of the install.yaml of the previous release, after
// checking that the install.yaml of the test data is the one that test/previous-release pins.
func previousDefinitions() []*apiextensionsv1.CustomResourceDefinition {
	version, sum := previousRelease()
	data, err := os.ReadFile(filepath.Join(testdataOf(version), "install.yaml"))
	Expect(err).NotTo(HaveOccurred(), "the test data of %s, which %s names, are missing: see README.md",
		version, previousReleaseFile)
	digest := sha256.Sum256(data)
	Expect(hex.EncodeToString(digest[:])).To(Equal(sum),
		"the install.yaml of the test data is not the one of %s that %s pins: see README.md",
		version, previousReleaseFile)

	var crds []*apiextensionsv1.CustomResourceDefinition
	for _, doc := range splitDocuments(data) {
		var head metav1.TypeMeta
		Expect(yaml.Unmarshal(doc, &head)).To(Succeed())
		if head.Kind != "CustomResourceDefinition" {
			continue
		}
		var crd apiextensionsv1.CustomResourceDefinition
		Expect(yaml.UnmarshalStrict(doc, &crd)).To(Succeed())
		crds = append(crds, &crd)
	}
	Expect(crds).NotTo(BeEmpty())
	return crds
}

// splitDocuments splits a stream of YAML documents.
func splitDocuments(data []byte) [][]byte {
	reader := utilyaml.NewYAMLReader(bufio.NewReader(bytes.NewReader(data)))
	var docs [][]byte
	for {
		doc, err := reader.Read()
		if errors.Is(err, io.EOF) {
			return docs
		}
		Expect(err).NotTo(HaveOccurred())
		if len(bytes.TrimSpace(doc)) > 0 {
			docs = append(docs, doc)
		}
	}
}

// storedObjects are the objects of a scenario as the previous release stored them.
type storedObjects struct {
	// management are the objects of the namespace of the scenario in the management cluster.
	management []unstructured.Unstructured
	// workload are the Node objects and the Pods of kube-system of the workload cluster.
	workload []unstructured.Unstructured
	// written are the objects of the workload cluster that the operator wrote: the add-ons, and the objects for
	// joining nodes.
	written []unstructured.Unstructured
}

// readStored reads the stored objects of a scenario.
func readStored(scenario string) storedObjects {
	version, _ := previousRelease()
	dir := filepath.Join(testdataOf(version), scenario)
	return storedObjects{
		management: readObjects(filepath.Join(dir, managementFile)),
		workload:   readObjects(filepath.Join(dir, workloadFile)),
		written:    readObjects(filepath.Join(dir, writtenFile)),
	}
}

func readObjects(file string) []unstructured.Unstructured {
	data, err := os.ReadFile(filepath.Clean(file))
	Expect(err).NotTo(HaveOccurred())
	var objects []unstructured.Unstructured
	for _, doc := range splitDocuments(data) {
		var obj unstructured.Unstructured
		Expect(yaml.Unmarshal(doc, &obj.Object)).To(Succeed())
		objects = append(objects, obj)
	}
	return objects
}

// installDefinitions installs CustomResourceDefinitions over those that the API server serves, and waits until it
// serves them.
func installDefinitions(options envtest.CRDInstallOptions) {
	options.ErrorIfPathMissing = true
	_, err := envtest.InstallCRDs(harness.TestEnv.Config, options)
	Expect(err).NotTo(HaveOccurred())
}

// upgradeFrom plays an upgrade from the previous release for the stored objects of a scenario: with the operator of
// the suite stopped, it installs the definitions of the previous release, loads the stored objects, installs the
// definitions of this checkout, and makes the fakes play what the stored objects say of the machines, the members of
// etcd, and the API servers. Each change is applied to the stored objects before they are loaded. The operator of this
// checkout is not started: the spec starts it. It returns the model of the members of etcd.
func upgradeFrom(ctx context.Context, scenario string, changes ...func(*storedObjects)) *harness.MemberModel {
	stored := readStored(scenario)
	for _, change := range changes {
		change(&stored)
	}

	harness.StopManager()
	harness.ResetFakes()
	DeferCleanup(harness.ResetFakes)

	By("loading the objects that the previous release stored for " + scenario)
	installDefinitions(envtest.CRDInstallOptions{CRDs: previousDefinitions()})
	// The namespaces of every scenario are emptied, not only that of this one: a Service of another scenario that a
	// spec left could have been given the node port that a stored Service of this one has.
	for _, namespace := range generate.Scenarios() {
		emptyNamespace(ctx, namespace)
	}
	loadWorkload(ctx, stored.workload, stored.written)
	loadObjects(ctx, harness.K8sClient, stored.management)

	By("replacing the definitions with those of this checkout")
	installDefinitions(envtest.CRDInstallOptions{Paths: []string{harness.CRDDirectory()}})

	return playStored(ctx, scenario)
}

// emptyNamespace creates a namespace unless it exists, and deletes every object in it, with its finalizers. A scenario
// may be loaded more than once in the suite, always into the namespace of its name, which the stored objects name.
// envtest runs no namespace controller, so a namespace is never deleted.
func emptyNamespace(ctx context.Context, namespace string) {
	err := harness.K8sClient.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: namespace}})
	if apierrors.IsAlreadyExists(err) {
		err = nil
	}
	Expect(err).NotTo(HaveOccurred())

	resources, err := discovery.NewDiscoveryClientForConfigOrDie(harness.TestEnv.Config).
		ServerPreferredNamespacedResources()
	Expect(err).NotTo(HaveOccurred())
	dynamicClient := dynamic.NewForConfigOrDie(harness.TestEnv.Config)
	Eventually(func(g Gomega) {
		left := 0
		for _, list := range resources {
			gv, err := schema.ParseGroupVersion(list.GroupVersion)
			g.Expect(err).NotTo(HaveOccurred())
			for _, resource := range list.APIResources {
				if !slices.Contains(resource.Verbs, "list") || !slices.Contains(resource.Verbs, "delete") {
					continue
				}
				objects := dynamicClient.Resource(gv.WithResource(resource.Name)).Namespace(namespace)
				items, err := objects.List(ctx, metav1.ListOptions{})
				g.Expect(err).NotTo(HaveOccurred())
				for _, item := range items.Items {
					left++
					if len(item.GetFinalizers()) > 0 {
						_, err := objects.Patch(ctx, item.GetName(), types.MergePatchType,
							[]byte(`{"metadata":{"finalizers":null}}`), metav1.PatchOptions{})
						g.Expect(client.IgnoreNotFound(err)).To(Succeed())
					}
					g.Expect(client.IgnoreNotFound(objects.Delete(ctx, item.GetName(), metav1.DeleteOptions{
						GracePeriodSeconds: ptr.To[int64](0),
					}))).To(Succeed())
				}
			}
		}
		g.Expect(left).To(BeZero(), "objects are left in the namespace %s", namespace)
	}, harness.Timeout, harness.Interval).Should(Succeed())
}

// playStored makes the fakes play the parts of the cluster of a namespace that envtest does not run, from what the
// loaded objects say: the members of etcd run and are ready, the API server of every control plane answers, its
// workload cluster is served, and no new machine gets the address of a loaded one. It returns the model of the members.
func playStored(ctx context.Context, namespace string) *harness.MemberModel {
	var etcds kubernetesimalv1alpha1.EtcdList
	Expect(harness.K8sClient.List(ctx, &etcds, client.InNamespace(namespace))).To(Succeed())
	Expect(etcds.Items).To(HaveLen(1), "a scenario has one Etcd object")
	m := harness.AdoptMembers(ctx, &etcds.Items[0])

	var cps kubernetesimalv1alpha1.ControlPlaneList
	Expect(harness.K8sClient.List(ctx, &cps, client.InNamespace(namespace))).To(Succeed())
	for i := range cps.Items {
		answerAPIServer(ctx, &cps.Items[i])
		harness.WorkloadClusters.Serve(namespace, cps.Items[i].Name)
	}

	var vmis kubevirtv1.VirtualMachineInstanceList
	Expect(harness.K8sClient.List(ctx, &vmis, client.InNamespace(namespace))).To(Succeed())
	for i := range vmis.Items {
		harness.KubeVirt.AvoidAddresses(harness.AddressOf(&vmis.Items[i]))
	}
	return m
}

// loadWorkload replaces the Node objects, the Pods of kube-system, and the objects that the operator wrote of the
// workload cluster with stored ones.
func loadWorkload(ctx context.Context, objects, written []unstructured.Unstructured) {
	emptyWorkload(ctx)
	workload := harness.WorkloadClusters.Admin()
	loadObjects(ctx, workload, objects)
	// A Node object that the operator wrote to, as when it cordons a node, is in both files.
	loaded := map[string]bool{}
	for i := range objects {
		loaded[objectKey(&objects[i])] = true
	}
	var rest []unstructured.Unstructured
	for i := range written {
		if !loaded[objectKey(&written[i])] {
			rest = append(rest, written[i])
		}
	}
	loadObjects(ctx, workload, rest)
}

// objectKey names an object by its kind, namespace, and name.
func objectKey(obj *unstructured.Unstructured) string {
	return obj.GetKind() + " " + obj.GetNamespace() + "/" + obj.GetName()
}

// emptyWorkload deletes the Node objects, the Pods of kube-system, and every object that a field manager of the
// operator or the loader wrote, but namespaces, from the workload cluster, which every scenario shares. The loader
// writes as the binary of the test, the default field manager of its client: an object that it created before a
// spec failed may lack the managed fields of the operator that it was to get.
func emptyWorkload(ctx context.Context) {
	workload := harness.WorkloadClusters.Admin()
	config := harness.WorkloadClusters.Config()
	resources, err := discovery.NewDiscoveryClientForConfigOrDie(config).ServerPreferredResources()
	Expect(err).NotTo(HaveOccurred())
	dynamicClient := dynamic.NewForConfigOrDie(config)
	Eventually(func(g Gomega) {
		g.Expect(workload.DeleteAllOf(ctx, &corev1.Node{})).To(Succeed())
		g.Expect(workload.DeleteAllOf(ctx, &corev1.Pod{}, client.InNamespace("kube-system"),
			client.GracePeriodSeconds(0))).To(Succeed())
		var nodes corev1.NodeList
		g.Expect(workload.List(ctx, &nodes)).To(Succeed())
		var pods corev1.PodList
		g.Expect(workload.List(ctx, &pods, client.InNamespace("kube-system"))).To(Succeed())
		left := len(nodes.Items) + len(pods.Items)
		for _, list := range resources {
			gv, err := schema.ParseGroupVersion(list.GroupVersion)
			g.Expect(err).NotTo(HaveOccurred())
			for _, resource := range list.APIResources {
				if !slices.Contains(resource.Verbs, "list") || !slices.Contains(resource.Verbs, "delete") {
					continue
				}
				objects := dynamicClient.Resource(gv.WithResource(resource.Name))
				items, err := objects.List(ctx, metav1.ListOptions{})
				g.Expect(err).NotTo(HaveOccurred())
				for _, item := range items.Items {
					if item.GetKind() == "Namespace" || !writtenByOperator(&item) && !writtenBy(&item, loaderFieldManager) {
						continue
					}
					left++
					g.Expect(client.IgnoreNotFound(objects.Namespace(item.GetNamespace()).Delete(ctx, item.GetName(),
						metav1.DeleteOptions{GracePeriodSeconds: ptr.To[int64](0)}))).To(Succeed())
				}
			}
		}
		g.Expect(left).To(BeZero(), "objects are left in the workload cluster")
	}, harness.Timeout, harness.Interval).Should(Succeed())
}

// writtenByOperator tells whether a field manager of the operator wrote an object.
func writtenByOperator(obj client.Object) bool {
	for _, entry := range obj.GetManagedFields() {
		if strings.HasPrefix(entry.Manager, operatorFieldManagerPrefix) {
			return true
		}
	}
	return false
}

// loadObjects creates stored objects through a client, each with its status, its finalizers, and its
// metadata.managedFields as they were stored, and deletes those that were being deleted. The API server gives each object a new UID, a new creationTimestamp, and
// a metadata.generation of 1, so every UID of a stored object that an object names, in an owner reference, in its
// status such as status.provisionedVirtualMachineInstanceUID of an EtcdNode, or in its managed fields, is replaced
// with the UID of the object that was created for it.
func loadObjects(ctx context.Context, c client.Client, objects []unstructured.Unstructured) {
	uids := map[string]string{}
	created := make([]*unstructured.Unstructured, 0, len(objects))
	stored := ownersFirst(objects)
	for i := range stored {
		obj := stored[i].DeepCopy()
		oldUID := string(obj.GetUID())
		delete(obj.Object, "status")
		obj.SetUID("")
		obj.SetResourceVersion("")
		obj.SetCreationTimestamp(metav1.Time{})
		obj.SetGeneration(0)
		obj.SetManagedFields(nil)
		// The owners come first, so their UIDs are known.
		obj.Object = replaceUIDs(obj.Object, uids).(map[string]any)
		Expect(c.Create(ctx, obj)).To(Succeed(), "%s %s", obj.GetKind(), obj.GetName())
		uids[oldUID] = string(obj.GetUID())
		created = append(created, obj)
	}
	for i, obj := range created {
		original := replaceUIDs(stored[i].Object, uids).(map[string]any)
		if status, ok := original["status"]; ok {
			obj.Object["status"] = status
			err := c.Status().Update(ctx, obj)
			// An object of a kind without the subresource status, such as a VirtualMachineInstance of the
			// stand-in for KubeVirt, is updated with its status.
			if apierrors.IsNotFound(err) {
				err = c.Update(ctx, obj)
			}
			Expect(err).NotTo(HaveOccurred(), "the status of %s %s", obj.GetKind(), obj.GetName())
		}
		var withFields unstructured.Unstructured
		withFields.Object = original
		if managedFields := withFields.GetManagedFields(); len(managedFields) > 0 {
			obj.SetManagedFields(managedFields)
			Expect(c.Update(ctx, obj)).To(Succeed(), "the managed fields of %s %s", obj.GetKind(), obj.GetName())
		}
	}
	// The API server ignores metadata.deletionTimestamp when an object is created, so an object that was being
	// deleted is deleted again. Its finalizers, which were stored with it, keep it until the operator removes them, and a
	// Pod stays until it is removed, as no kubelet runs.
	for i := range stored {
		if stored[i].GetDeletionTimestamp() == nil {
			continue
		}
		Expect(c.Delete(ctx, created[i])).To(Succeed(), "%s %s", created[i].GetKind(), created[i].GetName())
	}
}

// uidPattern matches a UID as the API server writes it.
var uidPattern = regexp.MustCompile(`[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`)

// replaceUIDs returns a copy of a value of an object in which every UID of a map, in a string or in a key, is
// replaced with what the map gives for it.
func replaceUIDs(value any, uids map[string]string) any {
	replace := func(s string) string {
		return uidPattern.ReplaceAllStringFunc(s, func(uid string) string {
			if replacement, ok := uids[uid]; ok {
				return replacement
			}
			return uid
		})
	}
	switch v := value.(type) {
	case map[string]any:
		replaced := make(map[string]any, len(v))
		for key, item := range v {
			replaced[replace(key)] = replaceUIDs(item, uids)
		}
		return replaced
	case []any:
		replaced := make([]any, len(v))
		for i, item := range v {
			replaced[i] = replaceUIDs(item, uids)
		}
		return replaced
	case string:
		return replace(v)
	default:
		return v
	}
}

// ownersFirst orders objects so that every object comes after the objects among them that own it, and otherwise
// keeps their order.
func ownersFirst(objects []unstructured.Unstructured) []unstructured.Unstructured {
	byUID := map[types.UID]int{}
	for i := range objects {
		byUID[objects[i].GetUID()] = i
	}
	done := make([]bool, len(objects))
	var ordered []unstructured.Unstructured
	var visit func(int)
	visit = func(i int) {
		if done[i] {
			return
		}
		done[i] = true
		for _, owner := range objects[i].GetOwnerReferences() {
			if j, ok := byUID[owner.UID]; ok {
				visit(j)
			}
		}
		ordered = append(ordered, objects[i])
	}
	for i := range objects {
		visit(i)
	}
	return ordered
}
