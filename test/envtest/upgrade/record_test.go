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
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/discovery"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/kkohtaka/kubernetesimal/controllers/controlplane"
	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
	"github.com/kkohtaka/kubernetesimal/test/envtest/upgrade/generate"
)

// These tests claim the requirements of docs/specs/upgrade/spec.md that are checked against the record of UPG-050,
// docs/upgrade-effects.md: UPG-020, UPG-025, UPG-031, UPG-034, and UPG-050. For each scenario they first build the
// cluster of the scenario with the operator of this checkout, to see which objects it writes, and then load the
// objects that the previous release stored for the same scenario, start the operator of this checkout over them, and
// compute what it did: the Deployments of the control plane whose Pod template changed, the add-ons whose Pod template
// changed, the objects that were deleted and those that are left behind, and the Secrets whose certificates were
// replaced.

const (
	// recordFile is the record of UPG-050, from the root of the repository.
	recordFile = "docs/upgrade-effects.md"
	// recordSection is the heading of the section of the record for the build under development.
	recordSection = "## Unreleased"

	// The lists of the record, by their headings.
	listDeployments  = "Deployments of the control plane whose Pod template changes"
	listAddons       = "Add-ons that are replaced"
	listDeleted      = "Objects that are deleted"
	listLeftBehind   = "Objects that are left behind"
	listCertificates = "Certificates that become due"

	// observeFor is how long the tests let the operator of this checkout go on acting on the stored objects after it
	// has reported on every object, and observeSinceStart how long at least after it started. The certificates that
	// are due are replaced within one minute (ETCD-192, ETCD-193, CP-024), and the retired add-on objects are deleted
	// within one minute after a release starts (CP-208), the only deletion of UPG-034 that the operator has; the other
	// changes come before it reports. UPG-034 allows ten minutes for a deletion; the owner accepted the shorter
	// observation while the record names no object as left behind. When the record first names one, lengthen the
	// observation, so that a build that deletes such an object later than this fails the record.
	observeFor        = 30 * time.Second
	observeSinceStart = time.Minute + 10*time.Second
	// writtenAfter is how long a build of a scenario waits after its cluster is ready, as the package generate waits,
	// so that the operator writes what it writes once everything is ready.
	writtenAfter = 15 * time.Second

	// management and workload say on which side an object is: the management cluster, or the workload cluster.
	management = "management"
	workload   = "workload"
)

// recordLists are the headings of the lists of the record, in the order of the record.
var recordLists = []string{listDeployments, listAddons, listDeleted, listLeftBehind, listCertificates}

// entries is a set of entries of a list of the record.
type entries map[string]bool

func (e entries) sorted() []string {
	return slices.Sorted(maps.Keys(e))
}

// record is what the record of UPG-050 names for the build under development, by the heading of each list.
type record map[string]entries

// entryPattern matches a line of a list of the record and captures its entry.
var entryPattern = regexp.MustCompile("^- `([^`]+)`")

// readRecord reads the section of the record for the build under development.
func readRecord() record {
	data, err := os.ReadFile(filepath.Join(repositoryRoot(), recordFile))
	Expect(err).NotTo(HaveOccurred(), "the record of UPG-050 is missing")
	r := record{}
	inSection := false
	list := ""
	empty := map[string]bool{}
	for line := range strings.Lines(string(data)) {
		line = strings.TrimRight(line, "\n")
		switch {
		case strings.HasPrefix(line, "## "):
			if inSection {
				return checkedRecord(r, empty)
			}
			inSection = line == recordSection
		case !inSection:
		case strings.HasPrefix(line, "### "):
			list = strings.TrimPrefix(line, "### ")
			Expect(recordLists).To(ContainElement(list), "the record has a list that the test does not know")
			Expect(r).NotTo(HaveKey(list), "the record has the list %q twice", list)
			r[list] = entries{}
		case list == "":
		case line == "None.":
			empty[list] = true
		default:
			if m := entryPattern.FindStringSubmatch(line); m != nil {
				r[list][m[1]] = true
			}
		}
	}
	Expect(inSection).To(BeTrue(), "the record has no section %q", recordSection)
	return checkedRecord(r, empty)
}

// checkedRecord checks that a record has every list, each either with entries or with the line "None.".
func checkedRecord(r record, empty map[string]bool) record {
	for _, list := range recordLists {
		Expect(r).To(HaveKey(list), "the record has no list %q", list)
		Expect(empty[list]).NotTo(Equal(len(r[list]) > 0),
			"the list %q of the record has to hold entries or say \"None.\", and not both", list)
	}
	return r
}

// objectState is what the tests keep of an object of a cluster.
type objectState struct {
	// Side is management or workload.
	Side string
	// Kind is the kind of the object.
	Kind string
	// Entry names the object as the record does, without its side.
	Entry string
	// Generation is metadata.generation.
	Generation int64
	// Template is spec.template of a Deployment or a DaemonSet, as JSON.
	Template string
	// Data is the data of a Secret.
	Data map[string][]byte
	// ControlPlane is the name of the ControlPlane object that owns the object, if one does.
	ControlPlane string
	// Endpoint is spec.controlPlaneEndpoint of a ControlPlane object, as JSON.
	Endpoint string
}

// sideEntry names an object as the lists of objects of the record do.
func (s objectState) sideEntry() string {
	return s.Side + " " + s.Entry
}

// clusterState is the state of the objects of a scenario that the record is about, by a key that names each object by
// its side, kind, and name: the objects of the management cluster that a Cluster, Etcd, ControlPlane, or NodePool
// object owns, directly or through other objects, those objects themselves, and the objects of the control plane in
// the workload cluster (CP-191).
type clusterState map[string]objectState

// entriesOf returns the entries of the objects of a state, as the lists of objects of the record name them.
func (c clusterState) entriesOf() entries {
	e := entries{}
	for _, s := range c {
		e[s.sideEntry()] = true
	}
	return e
}

// generatedNameKinds are the kinds whose names the operator makes up, which the record names by their kinds alone.
var generatedNameKinds = map[string]bool{
	"EtcdNodeSet": true, "EtcdNode": true, "WorkerNodeSet": true, "WorkerNode": true,
}

// stateOf reads the state of the objects of a scenario in its namespace and in the workload cluster.
func stateOf(ctx context.Context, namespace string) clusterState {
	state := clusterState{}
	objects := objectsOf(ctx, harness.TestEnv.Config, namespace)
	byUID := map[types.UID]*unstructured.Unstructured{}
	for i := range objects {
		byUID[objects[i].GetUID()] = &objects[i]
	}
	for i := range objects {
		obj := &objects[i]
		if !ownedByPublicKind(obj, byUID) {
			continue
		}
		s := stateOfObject(obj)
		s.Side = management
		s.Entry = obj.GetKind() + " " + entryName(obj, byUID)
		for _, owner := range obj.GetOwnerReferences() {
			if owner.Kind == "ControlPlane" {
				s.ControlPlane = owner.Name
			}
		}
		state[management+" "+obj.GetKind()+" "+obj.GetName()] = s
	}
	for _, obj := range objectsOf(ctx, harness.WorkloadClusters.Config(), "") {
		if !writtenBy(&obj, controlplane.ReconcilerFieldManager) {
			continue
		}
		s := stateOfObject(&obj)
		s.Side = workload
		s.Entry = obj.GetKind() + " " + obj.GetName()
		if obj.GetNamespace() != "" {
			s.Entry = obj.GetKind() + " " + obj.GetNamespace() + "/" + obj.GetName()
		}
		state[workload+" "+s.Entry] = s
	}
	return state
}

// stateOfObject returns what the tests keep of an object, without its side and its entry.
func stateOfObject(obj *unstructured.Unstructured) objectState {
	s := objectState{Kind: obj.GetKind(), Generation: obj.GetGeneration()}
	switch obj.GetKind() {
	case "Deployment", "DaemonSet":
		template, _, err := unstructured.NestedFieldNoCopy(obj.Object, "spec", "template")
		Expect(err).NotTo(HaveOccurred())
		data, err := json.Marshal(template)
		Expect(err).NotTo(HaveOccurred())
		s.Template = string(data)
	case "Secret":
		data, _, err := unstructured.NestedStringMap(obj.Object, "data")
		Expect(err).NotTo(HaveOccurred())
		s.Data = map[string][]byte{}
		for key, value := range data {
			s.Data[key] = []byte(value)
		}
	case "ControlPlane":
		endpoint, _, err := unstructured.NestedFieldNoCopy(obj.Object, "spec", "controlPlaneEndpoint")
		Expect(err).NotTo(HaveOccurred())
		data, err := json.Marshal(endpoint)
		Expect(err).NotTo(HaveOccurred())
		s.Endpoint = string(data)
	}
	return s
}

// ownedByPublicKind tells whether an object is of one of the four kinds of the scope, or is owned by an object of one
// of them, directly or through other objects of the namespace.
func ownedByPublicKind(obj *unstructured.Unstructured, byUID map[types.UID]*unstructured.Unstructured) bool {
	seen := map[types.UID]bool{}
	for current := obj; current != nil && !seen[current.GetUID()]; {
		seen[current.GetUID()] = true
		if slices.Contains(publicKinds, current.GetKind()) {
			return true
		}
		var next *unstructured.Unstructured
		for _, owner := range current.GetOwnerReferences() {
			if o, ok := byUID[owner.UID]; ok {
				next = o
				break
			}
		}
		current = next
	}
	return false
}

// entryName names an object of the management cluster as the record does: the name of each object that owns it
// replaced by the kind of the owner in angle brackets, or, for a kind whose names the operator makes up, its kind
// alone.
func entryName(obj *unstructured.Unstructured, byUID map[types.UID]*unstructured.Unstructured) string {
	if generatedNameKinds[obj.GetKind()] {
		return placeholder(obj.GetKind())
	}
	name := obj.GetName()
	for _, owner := range obj.GetOwnerReferences() {
		if _, ok := byUID[owner.UID]; ok {
			name = strings.ReplaceAll(name, owner.Name, placeholder(owner.Kind))
		}
	}
	return name
}

func placeholder(kind string) string {
	return "<" + strings.ToLower(kind) + ">"
}

// writtenBy tells whether a field manager wrote an object.
func writtenBy(obj client.Object, manager string) bool {
	for _, entry := range obj.GetManagedFields() {
		if entry.Manager == manager {
			return true
		}
	}
	return false
}

// objectsOf returns every object of an API server that can be listed, but events: those of a namespace, or, for an
// empty namespace, those of every namespace and those of none.
func objectsOf(ctx context.Context, config *rest.Config, namespace string) []unstructured.Unstructured {
	var resources []*metav1.APIResourceList
	var err error
	if namespace == "" {
		resources, err = discovery.NewDiscoveryClientForConfigOrDie(config).ServerPreferredResources()
	} else {
		resources, err = discovery.NewDiscoveryClientForConfigOrDie(config).ServerPreferredNamespacedResources()
	}
	Expect(err).NotTo(HaveOccurred())
	dynamicClient := dynamic.NewForConfigOrDie(config)
	var objects []unstructured.Unstructured
	for _, list := range resources {
		gv, err := schema.ParseGroupVersion(list.GroupVersion)
		Expect(err).NotTo(HaveOccurred())
		for _, resource := range list.APIResources {
			if resource.Name == "events" || !slices.Contains(resource.Verbs, "list") {
				continue
			}
			items, err := dynamicClient.Resource(gv.WithResource(resource.Name)).Namespace(namespace).
				List(ctx, metav1.ListOptions{})
			Expect(err).NotTo(HaveOccurred())
			objects = append(objects, items.Items...)
		}
	}
	return objects
}

// effects are what the operator of this checkout did to the stored objects of a scenario.
type effects struct {
	// lists are the effects by the lists of the record.
	lists record
	// controlPlaneSecrets are the Secrets of CP-010 to CP-017 and <name>-kubeconfig whose contents changed, by their
	// entries (UPG-025).
	controlPlaneSecrets entries
	// violations are what the operator did that the requirements do not allow, whatever the record says.
	violations []string
}

// controlPlaneSecretSuffixes are the suffixes of the names of the Secrets that CP-010 to CP-017 name, and of the
// Secret <name>-kubeconfig, after the name of the ControlPlane object (UPG-025).
var controlPlaneSecretSuffixes = []string{
	"-ca", "-proxy", "-sa", "-apiserver-tls", "-front-proxy-client", "-apiserver-etcd-client", "-controller-manager",
	"-scheduler", "-kubeconfig",
}

// neverDeleted are the kinds that UPG-034 never lets the operator delete because a release no longer writes them.
var neverDeleted = []string{"Secret", "PersistentVolumeClaim"}

// effectsOf computes the effects of an upgrade from the state before it, the state after it, and the objects that the
// operator of this checkout writes for a cluster of the same scenario.
func effectsOf(before, after clusterState, written entries) effects {
	e := effects{lists: record{}, controlPlaneSecrets: entries{}}
	for _, list := range recordLists {
		e.lists[list] = entries{}
	}
	for key, old := range before {
		current, kept := after[key]
		if !kept {
			e.lists[listDeleted][old.sideEntry()] = true
			if slices.Contains(neverDeleted, old.Kind) {
				e.violate("%s was deleted (UPG-034)", key)
			}
			continue
		}
		if !written[old.sideEntry()] {
			e.lists[listLeftBehind][old.sideEntry()] = true
		}
		e.compare(key, old, current)
	}
	return e
}

// violate adds a violation of a requirement to the effects.
func (e *effects) violate(format string, args ...any) {
	e.violations = append(e.violations, fmt.Sprintf(format, args...))
}

// compare adds to the effects what changed of an object that was kept.
func (e *effects) compare(key string, old, current objectState) {
	templateChanged := old.Template != current.Template
	switch {
	case old.Side == management && old.Kind == "Deployment" && old.ControlPlane != "":
		if templateChanged {
			e.lists[listDeployments][old.Entry] = true
		}
		if current.Generation != old.Generation && !templateChanged {
			e.violate("the generation of %s changed from %d to %d with the same Pod template (UPG-020)",
				key, old.Generation, current.Generation)
		}
		if current.Generation > old.Generation+1 {
			e.violate("%s changed more than once: its generation went from %d to %d (UPG-020)",
				key, old.Generation, current.Generation)
		}
	case old.Side == workload && (old.Kind == "Deployment" || old.Kind == "DaemonSet") && templateChanged:
		e.lists[listAddons][old.Entry] = true
	case old.Side == management && old.Kind == "Secret" && !maps.EqualFunc(old.Data, current.Data, bytes.Equal):
		e.lists[listCertificates][old.Entry] = true
		for _, suffix := range controlPlaneSecretSuffixes {
			if old.ControlPlane != "" && old.Entry == "Secret "+placeholder("ControlPlane")+suffix {
				e.controlPlaneSecrets[old.Entry] = true
			}
		}
	case old.Kind == "ControlPlane" && old.Endpoint != current.Endpoint:
		e.violate("the endpoint of %s changed from %s to %s (UPG-025)", key, old.Endpoint, current.Endpoint)
	}
}

// upgradeEffects are the effects of the upgrade of each scenario.
type upgradeEffects map[string]effects

// union returns the union of the effects of every scenario, by the lists of the record.
func (u upgradeEffects) union() record {
	r := record{}
	for _, list := range recordLists {
		r[list] = entries{}
		for _, e := range u {
			maps.Copy(r[list], e.lists[list])
		}
	}
	return r
}

// writtenByBuild builds a scenario with the operator of this checkout, and returns the entries of the objects that it
// writes for it.
func writtenByBuild(ctx context.Context, scenario string) entries {
	buildWithThisCheckout(ctx, scenario)
	time.Sleep(writtenAfter)
	return stateOf(ctx, scenario).entriesOf()
}

// buildWithThisCheckout builds a scenario as generate.sh does, with the operator of this checkout, in an empty
// namespace and an empty workload cluster.
func buildWithThisCheckout(ctx context.Context, scenario string) {
	harness.StopManager()
	harness.ResetFakes()
	emptyNamespace(ctx, scenario)
	emptyWorkload(ctx)
	harness.StartManager()

	By("building the scenario " + scenario + " with the operator of this checkout")
	generate.Build(ctx, scenario)
}

// observeUpgrade plays the upgrade of a scenario from the objects that the previous release stored, and returns what
// the operator of this checkout did to them.
func observeUpgrade(ctx context.Context, scenario string, written entries) effects {
	upgradeFrom(ctx, scenario)
	before := stateOf(ctx, scenario)
	Expect(before).NotTo(BeEmpty())

	By("starting the operator of this checkout over the stored objects of " + scenario)
	started := time.Now()
	harness.StartManager()
	Eventually(conditionsObserved(ctx, scenario), settleWithin, harness.Interval).Should(Succeed())
	time.Sleep(max(observeFor, time.Until(started.Add(observeSinceStart))))
	return effectsOf(before, stateOf(ctx, scenario), written)
}

var _ = Describe("What an upgrade from the objects that the previous release stored does, against the record",
	Serial, Ordered, ContinueOnFailure, func() {
		var (
			ctx      context.Context
			upgrades upgradeEffects
			recorded record
		)

		BeforeAll(func() {
			ctx = context.Background()
			recorded = readRecord()
			upgrades = upgradeEffects{}
			for _, scenario := range scenarios {
				written := writtenByBuild(ctx, scenario)
				upgrades[scenario] = observeUpgrade(ctx, scenario, written)
			}
		})

		It("[UPG-050] names in the record exactly what the operator of this checkout does to the stored objects", func() {
			done, named := map[string][]string{}, map[string][]string{}
			for _, list := range recordLists {
				done[list] = upgrades.union()[list].sorted()
				named[list] = recorded[list].sorted()
			}
			Expect(done).To(Equal(named), "the lists of %s, on the right, do not name what the operator of this "+
				"checkout does to the stored objects of %v, on the left", recordFile, scenarios)
		})

		// envtest runs no controller of Deployments, so no ReplicaSet and no Pod: a Deployment replaces its Pods only
		// when its Pod template changes, and this spec shows the template and the generation of every Deployment of
		// the control plane. That no Pod of a Deployment whose template stays is replaced or restarted is shown on a
		// running cluster by the spec of UPG-020 in TestOperatorUpgrade.
		It("[UPG-020] keeps the generation and the Pod template of every Deployment of the control plane that the "+
			"record does not name, and changes the generation of one only with its template, at most once", func() {
			for _, scenario := range scenarios {
				e := upgrades[scenario]
				Expect(e.violations).To(BeEmpty(), "in the scenario %s", scenario)
				for _, entry := range e.lists[listDeployments].sorted() {
					Expect(recorded[listDeployments]).To(HaveKey(entry),
						"in the scenario %s the Pod template of %s changed, and the record does not name it", scenario,
						entry)
				}
			}
		})

		// That a kubeconfig and a service account token from before the upgrade are accepted after it needs a running
		// API server: the spec of UPG-025 in TestOperatorUpgrade shows it, as #873 leaves it there.
		It("[UPG-025] keeps the endpoint and the bytes of the Secrets of CP-010 to CP-017 and of <name>-kubeconfig, "+
			"apart from certificates that the record names as due", func() {
			for _, scenario := range scenarios {
				e := upgrades[scenario]
				Expect(e.violations).NotTo(ContainElement(ContainSubstring("UPG-025")), "in the scenario %s", scenario)
				for _, entry := range e.controlPlaneSecrets.sorted() {
					Expect(recorded[listCertificates]).To(HaveKey(entry),
						"in the scenario %s the contents of %s changed, and the record names no certificate of it as "+
							"due", scenario, entry)
				}
			}
		})

		// envtest runs no Pods, so this spec shows the Pod template, which carries the checksum of the configuration
		// of the add-on (CP-193); that the Pods of an add-on whose template stays keep their UIDs is shown on a
		// running cluster by the spec of UPG-031 in TestOperatorUpgrade.
		It("[UPG-031] keeps the Pod template of every add-on that the record does not name as replaced", func() {
			for _, scenario := range scenarios {
				for _, entry := range upgrades[scenario].lists[listAddons].sorted() {
					Expect(recorded[listAddons]).To(HaveKey(entry),
						"in the scenario %s the Pod template of %s changed, and the record does not name it", scenario,
						entry)
				}
			}
		})

		// The operator deletes only retired objects of the workload cluster (CP-208), within one minute after it
		// starts, which the observation of observeSinceStart covers; the spec below shows that deletion directly. It
		// has no deletion of a retired object of the management cluster: a release that stopped writing one fails this
		// spec until the record names the object as left behind.
		It("[UPG-034] deletes every stored object that this checkout does not write, or the record names it as left "+
			"behind, and never deletes a Secret or a PersistentVolumeClaim", func() {
			for _, scenario := range scenarios {
				e := upgrades[scenario]
				Expect(e.violations).NotTo(ContainElement(ContainSubstring("UPG-034")), "in the scenario %s", scenario)
				for _, entry := range e.lists[listLeftBehind].sorted() {
					Expect(recorded[listLeftBehind]).To(HaveKey(entry),
						"in the scenario %s the operator of this checkout does not write %s, and neither deletes it "+
							"nor is it named as left behind", scenario, entry)
				}
				for _, entry := range e.lists[listDeleted].sorted() {
					Expect(recorded[listDeleted]).To(HaveKey(entry),
						"in the scenario %s %s was deleted, and the record does not name it", scenario, entry)
				}
			}
		})
	})

// retiredName is the name of the objects of the workload cluster that the test of UPG-034 adds to the stored objects,
// as objects that the previous release wrote and that the operator of this checkout retires.
const retiredName = "upg034-retired"

// withRetiredObjects returns a change of the stored objects that adds a ConfigMap and a Secret to the objects that the
// operator wrote into the workload cluster, each with an entry of the field manager of the control plane reconciler,
// as the previous release would have written them.
func withRetiredObjects(stored *storedObjects) {
	for _, kind := range []string{"ConfigMap", "Secret"} {
		var obj unstructured.Unstructured
		obj.SetAPIVersion("v1")
		obj.SetKind(kind)
		obj.SetNamespace("kube-system")
		obj.SetName(retiredName)
		Expect(unstructured.SetNestedStringMap(obj.Object, map[string]string{"key": "dmFsdWU="}, "data")).To(Succeed())
		obj.SetManagedFields([]metav1.ManagedFieldsEntry{{
			Manager:    controlplane.ReconcilerFieldManager,
			Operation:  metav1.ManagedFieldsOperationApply,
			APIVersion: "v1",
			Time:       &metav1.Time{Time: time.Now()},
			FieldsType: "FieldsV1",
			FieldsV1:   metav1.NewFieldsV1(`{"f:data":{"f:key":{}}}`),
		}})
		stored.written = append(stored.written, obj)
	}
}

// retiredList is a list of retired add-on objects, as retired-addons.yaml holds it, that names the objects of
// withRetiredObjects.
var retiredList = []byte(fmt.Sprintf(`
- {apiVersion: "v1", kind: "ConfigMap", namespace: "kube-system", name: %[1]q, plugin: ""}
- {apiVersion: "v1", kind: "Secret", namespace: "kube-system", name: %[1]q, plugin: ""}
`, retiredName))

var _ = Describe("An object of the workload cluster that the previous release wrote and this checkout retires",
	Serial, func() {
		It("[UPG-034] is deleted when the operator of this checkout starts, unless it is a Secret", func() {
			ctx := context.Background()
			upgradeFrom(ctx, layersNone, withRetiredObjects)
			workloadClient := harness.WorkloadClusters.Admin()
			key := types.NamespacedName{Namespace: "kube-system", Name: retiredName}
			var secret corev1.Secret
			Expect(workloadClient.Get(ctx, key, &secret)).To(Succeed())
			var configMap corev1.ConfigMap
			Expect(workloadClient.Get(ctx, key, &configMap)).To(Succeed())

			By("starting the operator of this checkout with a list of retired add-on objects that names both")
			harness.RestartManagerWithAddonSources(&controlplane.AddonSources{RetiredAddons: retiredList})
			DeferCleanup(harness.RestartManagerWithAddonSources, (*controlplane.AddonSources)(nil))

			// UPG-034 allows ten minutes; the operator deletes a retired object once it has written the add-ons.
			Eventually(func() error {
				return workloadClient.Get(ctx, key, &corev1.ConfigMap{})
			}, settleWithin, harness.Interval).Should(Satisfy(apierrors.IsNotFound),
				"the retired ConfigMap is not deleted")
			Consistently(func() (types.UID, error) {
				var current corev1.Secret
				err := workloadClient.Get(ctx, key, &current)
				return current.UID, err
			}, keptFor, harness.Interval).Should(Equal(secret.UID), "the retired Secret is not kept")
		})
	})
