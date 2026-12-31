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

package v1alpha1

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/yaml"
)

// These tests claim CLUSTER-011 of docs/specs/cluster/spec.md, and CLUSTER-012 with it: in this suite the operator
// never runs.
//
// For each Cluster specification of a table, valid or invalid one rule at a time, a test sends the Cluster object and
// the children that the table of CLUSTER-021 gives for it, and expects that the API server accepts both or rejects
// both. The same holds for updates. The children are built by the functions with which the controller of Cluster
// objects builds them, so that the claim holds for what the controller creates.
//
// Every case runs in a namespace of its own, so that names of a fixed length do not collide.

var clusterNamespaceSequence int

// newClusterNamespace creates a namespace of its own and returns its name.
func newClusterNamespace() string {
	clusterNamespaceSequence++
	name := fmt.Sprintf("cluster-children-%d", clusterNamespaceSequence)
	namespace := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "v1",
		"kind":       "Namespace",
		"metadata":   map[string]any{"name": name},
	}}
	ExpectWithOffset(2, k8sClient.Create(ctx, namespace)).To(Succeed())
	return name
}

// buildClusterChildren returns the Etcd, ControlPlane, and NodePool objects that the controller of Cluster objects
// creates for a Cluster object of the given name, namespace, and spec. The package v1alpha1 cannot import the
// controller, which imports it, so cluster_children_builder_test.go, in the package v1alpha1_test, sets it to the
// functions of the controller through SetClusterChildrenBuilder.
var buildClusterChildren func(namespace, name string, spec map[string]any) []*unstructured.Unstructured

// clusterChildren returns the children that the controller creates for a Cluster object of the given name, namespace,
// and spec.
func clusterChildren(namespace, name string, spec map[string]any) []*unstructured.Unstructured {
	ExpectWithOffset(1, buildClusterChildren).NotTo(BeNil(),
		"the functions of the controller that build the children of a Cluster object are not set")
	return buildClusterChildren(namespace, name, spec)
}

// createChildren creates each child, also when an earlier one is rejected, and returns the errors of the ones that
// were rejected.
func createChildren(children []*unstructured.Unstructured) []error {
	var errs []error
	for _, child := range children {
		if err := k8sClient.Create(ctx, child); err != nil {
			errs = append(errs, fmt.Errorf("%s %s: %w", child.GetKind(), child.GetName(), err))
		}
	}
	return errs
}

// updateChildren writes the spec of each child: an update of the child that exists, and a create of one that does
// not, as a pool that was added. It returns the errors of the requests that were rejected.
func updateChildren(children []*unstructured.Unstructured) []error {
	var errs []error
	for _, child := range children {
		stored := &unstructured.Unstructured{}
		stored.SetGroupVersionKind(child.GroupVersionKind())
		err := k8sClient.Get(ctx, client.ObjectKeyFromObject(child), stored)
		if err == nil {
			stored.Object["spec"] = child.Object["spec"]
			err = k8sClient.Update(ctx, stored)
		} else if client.IgnoreNotFound(err) == nil {
			err = k8sClient.Create(ctx, child)
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("%s %s: %w", child.GetKind(), child.GetName(), err))
		}
	}
	return errs
}

// expectOutcome expects that a request was accepted when accepted is true, and refused as invalid otherwise.
func expectOutcome(err error, accepted bool, what string) {
	if accepted {
		ExpectWithOffset(1, err).NotTo(HaveOccurred(), "%s was rejected", what)
		return
	}
	ExpectWithOffset(1, expectInvalid(err)).To(Succeed(), "%s", what)
}

// expectChildrenOutcome expects that every child was accepted when accepted is true, and that at least one was
// refused as invalid otherwise.
func expectChildrenOutcome(errs []error, accepted bool) {
	if accepted {
		ExpectWithOffset(1, errs).To(BeEmpty(), "a child was rejected")
		return
	}
	ExpectWithOffset(1, errs).NotTo(BeEmpty(), "every child was accepted")
	for _, err := range errs {
		ExpectWithOffset(1, expectInvalid(errors.Unwrap(err))).To(Succeed(), "%v", err)
	}
}

// clusterCreateCase is a Cluster object to create, and whether the API server accepts it.
type clusterCreateCase struct {
	description string
	name        string
	spec        map[string]any
	accepted    bool
}

// clusterSpecWithout returns a valid spec without the fields at the given paths.
func clusterSpecWithout(paths ...[]any) map[string]any {
	spec := validClusterSpec()
	for _, path := range paths {
		setPath(spec, nil, path...)
	}
	return spec
}

// clusterSpecWithChanges returns a valid spec with each value of the list set at the path before it.
func clusterSpecWithChanges(changes ...any) map[string]any {
	spec := validClusterSpec()
	for i := 0; i+1 < len(changes); i += 2 {
		setPath(spec, changes[i+1], changes[i].([]any)...)
	}
	return spec
}

func clusterCreateCases() []clusterCreateCase {
	pvc := map[string]any{"persistentVolumeClaim": map[string]any{"name": "boot-image"}}
	byTag := map[string]any{"containerDisk": map[string]any{"image": "quay.io/containerdisks/ubuntu:26.04"}}
	bothSources := map[string]any{
		"containerDisk":         map[string]any{"image": validImage},
		"persistentVolumeClaim": map[string]any{"name": "boot-image"},
	}
	return []clusterCreateCase{
		{"the example of the specification", "sample", validClusterSpec(), true},
		{"no optional field", "minimal", clusterSpecWithout(
			[]any{"etcd", "replicas"}, []any{"etcd", "dataDisk"}, []any{"etcd", "loginPasswordSecretKeySelector"},
			[]any{"controlPlane"}, []any{"nodePools"},
		), true},
		{"an empty spec.controlPlane and a pool without replicas", "partial", clusterSpecWithChanges(
			[]any{"controlPlane"}, map[string]any{}, []any{"nodePools"}, nodePools("workers"),
		), true},
		{"a name of 53 characters and no pool", strings.Repeat("a", 53), clusterSpecWithout([]any{"nodePools"}), true},
		{"a pool whose NodePool object has a name of 40 characters", strings.Repeat("c", 20),
			clusterSpecWithChanges([]any{"nodePools", 0, "name"}, strings.Repeat("p", 19)), true},
		{"a pool of zero nodes", "zero", clusterSpecWithChanges([]any{"nodePools", 0, "replicas"}, int64(0)), true},
		{"boot images from PersistentVolumeClaims", "pvc", clusterSpecWithChanges(
			[]any{"etcd", "bootImage"}, pvc, []any{"nodePools", 0, "bootImage"}, pvc,
		), true},
		{"the oldest supported version of etcd", "oldest", clusterSpecWithChanges([]any{"etcd", "version"}, "3.5.0"),
			true},
		{"several pools", "pools", clusterSpecWithChanges([]any{"nodePools"}, nodePools("a", "b", "c")), true},
		{"the network plugin None", "none", clusterSpecWithChanges([]any{"network", "plugin"}, "None"), true},
		{"encryption settings (CLUSTER-140)", "encrypted", clusterSpecWithChanges([]any{"controlPlane", "encryption"},
			map[string]any{"rotationInterval": "720h", "rotateKeysOlderThan": "2026-12-31T09:00:00+09:00"}), true},
		{"an empty spec.controlPlane.encryption (CLUSTER-140)", "unset",
			clusterSpecWithChanges([]any{"controlPlane", "encryption"}, map[string]any{}), true},
		{"the shortest rotation interval (CLUSTER-140)", "bounds", clusterSpecWithChanges(
			[]any{"controlPlane", "encryption"}, map[string]any{"rotationInterval": "168h"},
		), true},
		{"a size of the etcd members", "size", clusterSpecWithChanges([]any{"etcd", "virtualMachine"},
			map[string]any{"cpus": int64(2), "memory": "3Gi"}), true},
		{"an empty size of the etcd members", "emptysize",
			clusterSpecWithChanges([]any{"etcd", "virtualMachine"}, map[string]any{}), true},

		{"a name of 54 characters", strings.Repeat("a", 54), clusterSpecWithout([]any{"nodePools"}), false},
		{"a name that begins with a digit", "1cluster", validClusterSpec(), false},
		{"a name with a dot", "my.cluster", validClusterSpec(), false},
		{"a name that ends with a hyphen", "cluster-", validClusterSpec(), false},
		{"no version", "c", clusterSpecWithout([]any{"version"}), false},
		{"a version without the v", "c", clusterSpecWithChanges([]any{"version"}, "1.37.0"), false},
		{"a version without a patch", "c", clusterSpecWithChanges([]any{"version"}, "v1.37"), false},
		{"no Service range", "c", clusterSpecWithout([]any{"network", "serviceCIDR"}), false},
		{"a Service range of /11", "c", clusterSpecWithChanges([]any{"network", "serviceCIDR"}, "10.96.0.0/11"),
			false},
		{"a Service range with bits after the prefix", "c",
			clusterSpecWithChanges([]any{"network", "serviceCIDR"}, "10.128.0.1/16"), false},
		{"an IPv6 Service range", "c", clusterSpecWithChanges([]any{"network", "serviceCIDR"}, "fd00::/108"), false},
		{"no Pod range", "c", clusterSpecWithout([]any{"network", "podCIDR"}), false},
		{"a Pod range of /23", "c", clusterSpecWithChanges([]any{"network", "podCIDR"}, "10.244.0.0/23"), false},
		{"ranges that overlap", "c", clusterSpecWithChanges([]any{"network", "podCIDR"}, "10.0.0.0/8"), false},
		{"no network plugin (CLUSTER-110)", "c", clusterSpecWithout([]any{"network", "plugin"}), false},
		{"a network plugin that is not one of the values (CLUSTER-110)", "c",
			clusterSpecWithChanges([]any{"network", "plugin"}, "Calico"), false},
		{"a network plugin in lower case (CLUSTER-110)", "c",
			clusterSpecWithChanges([]any{"network", "plugin"}, "cilium"), false},
		{"a version of etcd that is not supported", "c", clusterSpecWithChanges([]any{"etcd", "version"}, "3.8.0"),
			false},
		{"a version of etcd with a v", "c", clusterSpecWithChanges([]any{"etcd", "version"}, "v3.7.5"), false},
		{"no version of etcd (CLUSTER-004, ETCD-199)", "c", clusterSpecWithout([]any{"etcd", "version"}), false},
		{"zero members of etcd", "c", clusterSpecWithChanges([]any{"etcd", "replicas"}, int64(0)), false},
		{"zero replicas of the control plane", "c",
			clusterSpecWithChanges([]any{"controlPlane", "replicas"}, int64(0)), false},
		{"no boot image of etcd", "c", clusterSpecWithout([]any{"etcd", "bootImage"}), false},
		{"a boot image of etcd with both sources", "c", clusterSpecWithChanges([]any{"etcd", "bootImage"},
			bothSources), false},
		{"a boot image of etcd with neither source", "c", clusterSpecWithChanges([]any{"etcd", "bootImage"},
			map[string]any{}), false},
		{"a boot image of etcd by tag", "c", clusterSpecWithChanges([]any{"etcd", "bootImage"}, byTag), false},
		{"a boot image of etcd from a claim with an empty name", "c", clusterSpecWithChanges(
			[]any{"etcd", "bootImage"}, map[string]any{"persistentVolumeClaim": map[string]any{"name": ""}}), false},
		{"a data disk of less than 1Gi", "c", clusterSpecWithChanges([]any{"etcd", "dataDisk", "size"}, "1023Mi"),
			false},
		{"a data disk with an empty storage class", "c",
			clusterSpecWithChanges([]any{"etcd", "dataDisk", "storageClassName"}, ""), false},
		{"zero virtual CPUs of the etcd members", "c",
			clusterSpecWithChanges([]any{"etcd", "virtualMachine"}, map[string]any{"cpus": int64(0)}), false},
		{"less than 2Gi of memory of the etcd members", "c",
			clusterSpecWithChanges([]any{"etcd", "virtualMachine"}, map[string]any{"memory": "2047Mi"}), false},
		{"memory of the etcd members that is not a whole number of bytes", "c",
			clusterSpecWithChanges([]any{"etcd", "virtualMachine"}, map[string]any{"memory": "2147483648500m"}),
			false},
		{"a pool of -1 nodes", "c", clusterSpecWithChanges([]any{"nodePools", 0, "replicas"}, int64(-1)), false},
		{"a pool without a boot image", "c", clusterSpecWithout([]any{"nodePools", 0, "bootImage"}), false},
		{"a pool with a boot image by tag", "c", clusterSpecWithChanges([]any{"nodePools", 0, "bootImage"}, byTag),
			false},
		{"a pool with both sources", "c", clusterSpecWithChanges([]any{"nodePools", 0, "bootImage"}, bothSources),
			false},
		{"a pool whose NodePool object would have a name of 41 characters", strings.Repeat("c", 20),
			clusterSpecWithChanges([]any{"nodePools", 0, "name"}, strings.Repeat("p", 20)), false},
		{"a pool with a name of upper-case letters", "c",
			clusterSpecWithChanges([]any{"nodePools", 0, "name"}, "Workers"), false},
		{"a pool with a name that ends with a hyphen", "c",
			clusterSpecWithChanges([]any{"nodePools", 0, "name"}, "workers-"), false},
		{"a pool with a name with a dot", "c",
			clusterSpecWithChanges([]any{"nodePools", 0, "name"}, "work.ers"), false},
		{"a rotation interval shorter than 168h (CLUSTER-140)", "c",
			clusterSpecWithChanges([]any{"controlPlane", "encryption", "rotationInterval"}, "167h59m59s"), false},
		{"a rotation interval longer than 8760h (CLUSTER-140)", "c",
			clusterSpecWithChanges([]any{"controlPlane", "encryption", "rotationInterval"}, "8760h1s"), false},
	}
}

// clusterUpdateCase is a change of a valid Cluster object, and whether the API server accepts it.
type clusterUpdateCase struct {
	description string
	path        []any
	value       any
	accepted    bool
}

func clusterUpdateCases() []clusterUpdateCase {
	pvc := map[string]any{"persistentVolumeClaim": map[string]any{"name": "boot-image"}}
	return []clusterUpdateCase{
		{"changes the version of etcd to another supported one", []any{"etcd", "version"}, "3.7.4", true},
		{"changes the number of members of etcd", []any{"etcd", "replicas"}, int64(5), true},
		{"removes the number of members of etcd", []any{"etcd", "replicas"}, nil, true},
		{"changes the boot image of etcd", []any{"etcd", "bootImage"}, pvc, true},
		{"changes the data disk", []any{"etcd", "dataDisk"}, map[string]any{"size": "8Gi"}, true},
		{"removes the data disk", []any{"etcd", "dataDisk"}, nil, true},
		{"sets the size of the etcd members", []any{"etcd", "virtualMachine"},
			map[string]any{"cpus": int64(4), "memory": "8Gi"}, true},
		{"changes the login password", []any{"etcd", "loginPasswordSecretKeySelector"},
			map[string]any{"name": "other", "key": "secret"}, true},
		{"removes the login password", []any{"etcd", "loginPasswordSecretKeySelector"}, nil, true},
		{"changes the replicas of the control plane", []any{"controlPlane", "replicas"}, int64(3), true},
		{"changes the replicas of a pool", []any{"nodePools", 0, "replicas"}, int64(0), true},
		{"changes the boot image of a pool", []any{"nodePools", 0, "bootImage"}, pvc, true},
		{"adds a pool", []any{"nodePools"}, nodePools("workers", "more"), true},
		{"adds encryption settings (CLUSTER-140)", []any{"controlPlane", "encryption"},
			map[string]any{"rotationInterval": "8760h", "rotateKeysOlderThan": "2027-01-01T00:00:00Z"}, true},

		{"changes the Service range", []any{"network", "serviceCIDR"}, "10.129.0.0/16", false},
		{"changes the Pod range", []any{"network", "podCIDR"}, "10.245.0.0/16", false},
		{"changes the network plugin (CLUSTER-111)", []any{"network", "plugin"}, "None", false},
		{"removes the network plugin (CLUSTER-110)", []any{"network", "plugin"}, nil, false},
		{"changes the version of etcd to one that is not supported", []any{"etcd", "version"}, "3.7.6", false},
		{"changes the number of members of etcd to zero", []any{"etcd", "replicas"}, int64(0), false},
		{"changes the replicas of the control plane to zero", []any{"controlPlane", "replicas"}, int64(0), false},
		{"changes the replicas of a pool to -1", []any{"nodePools", 0, "replicas"}, int64(-1), false},
		{"changes the boot image of etcd to one with neither source", []any{"etcd", "bootImage"},
			map[string]any{}, false},
		{"changes the data disk to less than 1Gi", []any{"etcd", "dataDisk", "size"}, "512Mi", false},
		{"sets the memory of the etcd members to less than 2Gi", []any{"etcd", "virtualMachine"},
			map[string]any{"memory": "1Gi"}, false},
		{"adds a pool whose NodePool object would have a name of 41 characters", []any{"nodePools"},
			nodePools("workers", strings.Repeat("p", 40-len("cluster-")+1)), false},
		{"adds a pool with a name that ends with a hyphen", []any{"nodePools"}, nodePools("workers", "more-"), false},
		{"adds a rotation interval of 7 days less a minute (CLUSTER-140)", []any{"controlPlane", "encryption"},
			map[string]any{"rotationInterval": "167h59m"}, false},
	}
}

// clusterOnlyCases are Cluster objects that the Cluster kind rejects although its children, built as the table of
// CLUSTER-021 says, would be accepted: the Cluster kind is stricter there, which CLUSTER-011 allows. They are listed
// so that the difference is known, and so that a test notices when a child becomes stricter too.
func clusterOnlyCases() []clusterCreateCase {
	names := make([]string, 33)
	for i := range names {
		names[i] = fmt.Sprintf("p%d", i)
	}
	return []clusterCreateCase{
		{"a pool with a name that begins with a hyphen, which makes a valid name of a NodePool object (CLUSTER-009)",
			"c", clusterSpecWithChanges([]any{"nodePools", 0, "name"}, "-workers"), false},
		{"33 pools (CLUSTER-008)", "c", clusterSpecWithChanges([]any{"nodePools"}, nodePools(names...)), false},
		{"a login password without a key, which the controller can only pass on as an empty key, and an Etcd object " +
			"accepts an empty key", "c",
			clusterSpecWithout([]any{"etcd", "loginPasswordSecretKeySelector", "key"}), false},
	}
}

// clusterOnlyUpdateCases are updates of a valid Cluster object that the Cluster kind rejects although the updates of
// its children are accepted, which CLUSTER-011 allows. A ControlPlane object accepts a change of spec.version within
// the rules of CP-260 to CP-263, while a Cluster object refuses every change of spec.version until issue #742.
func clusterOnlyUpdateCases() []clusterUpdateCase {
	return []clusterUpdateCase{
		{"changes the version", []any{"version"}, "v1.37.1", false},
	}
}

var _ = Describe("A Cluster object and the children that the controller creates for it", func() {
	for _, c := range clusterCreateCases() {
		verb := "rejected"
		if c.accepted {
			verb = "accepted"
		}
		It(fmt.Sprintf("[CLUSTER-011] [CLUSTER-012] are both %s with %s", verb, c.description), func() {
			namespace := newClusterNamespace()
			cluster := newClusterObjectNamed(c.name, c.spec)
			cluster.SetNamespace(namespace)

			expectOutcome(k8sClient.Create(ctx, cluster), c.accepted, "the Cluster object")
			expectChildrenOutcome(createChildren(clusterChildren(namespace, c.name, c.spec)), c.accepted)
		})
	}

	for _, c := range clusterUpdateCases() {
		verb := "reject"
		if c.accepted {
			verb = "accept"
		}
		It(fmt.Sprintf("[CLUSTER-011] [CLUSTER-012] both %s an update that %s", verb, c.description), func() {
			namespace := newClusterNamespace()
			const name = "cluster"
			spec := validClusterSpec()
			cluster := newClusterObjectNamed(name, spec)
			cluster.SetNamespace(namespace)
			Expect(k8sClient.Create(ctx, cluster)).To(Succeed())
			Expect(createChildren(clusterChildren(namespace, name, spec))).To(BeEmpty())

			changed := validClusterSpec()
			setPath(changed, c.value, c.path...)
			cluster.Object["spec"] = changed
			expectOutcome(k8sClient.Update(ctx, cluster), c.accepted, "the update of the Cluster object")
			expectChildrenOutcome(updateChildren(clusterChildren(namespace, name, changed)), c.accepted)
		})
	}

	for _, c := range clusterOnlyUpdateCases() {
		It(fmt.Sprintf("[CLUSTER-011] [CLUSTER-012] reject the update of the Cluster object but not of its children "+
			"that %s", c.description), func() {
			namespace := newClusterNamespace()
			const name = "cluster"
			spec := validClusterSpec()
			cluster := newClusterObjectNamed(name, spec)
			cluster.SetNamespace(namespace)
			Expect(k8sClient.Create(ctx, cluster)).To(Succeed())
			Expect(createChildren(clusterChildren(namespace, name, spec))).To(BeEmpty())

			changed := validClusterSpec()
			setPath(changed, c.value, c.path...)
			cluster.Object["spec"] = changed
			expectOutcome(k8sClient.Update(ctx, cluster), false, "the update of the Cluster object")
			expectChildrenOutcome(updateChildren(clusterChildren(namespace, name, changed)), true)
		})
	}

	for _, c := range clusterOnlyCases() {
		It(fmt.Sprintf("[CLUSTER-011] [CLUSTER-012] reject the Cluster object but not its children with %s",
			c.description), func() {
			namespace := newClusterNamespace()
			cluster := newClusterObjectNamed(c.name, c.spec)
			cluster.SetNamespace(namespace)

			expectOutcome(k8sClient.Create(ctx, cluster), false, "the Cluster object")
			expectChildrenOutcome(createChildren(clusterChildren(namespace, c.name, c.spec)), true)
		})
	}
})

// readGeneratedCRDSchema reads the schema of the only version of a CRD as make manifests generates it.
func readGeneratedCRDSchema(file string) *apiextensionsv1.JSONSchemaProps {
	data, err := os.ReadFile(filepath.Clean(filepath.Join("testdata", "config", "crd", "bases", file)))
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
	var crd apiextensionsv1.CustomResourceDefinition
	ExpectWithOffset(1, yaml.Unmarshal(data, &crd)).To(Succeed())
	ExpectWithOffset(1, crd.Spec.Versions).To(HaveLen(1))
	return crd.Spec.Versions[0].Schema.OpenAPIV3Schema
}

var _ = Describe("The generated CRDs of the Cluster and the Etcd kinds", func() {
	It("[CLUSTER-011] [CLUSTER-004] have the same supported versions of etcd, in the same form", func() {
		etcd := readGeneratedCRDSchema("kubernetesimal.kkohtaka.org_etcds.yaml").Properties["spec"].
			Properties["version"]
		cluster := readGeneratedCRDSchema("kubernetesimal.kkohtaka.org_clusters.yaml").Properties["spec"].
			Properties["etcd"].Properties["version"]

		Expect(etcd.Enum).NotTo(BeEmpty(), "the CRD of the Etcd kind has no enumeration of spec.version")
		Expect(cluster.Enum).To(Equal(etcd.Enum))
		Expect(cluster.Pattern).To(Equal(etcd.Pattern))
	})
})
