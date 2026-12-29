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
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	utilyaml "k8s.io/apimachinery/pkg/util/yaml"
)

// The tests below check the rendering of Cilium that 'make cilium-manifests' writes, without a cluster, against the
// objects of Cilium of CP-203, the table of the add-ons, and the table of the permissions of Cilium of the
// specification (docs/specs/controlplane/spec.md). Nothing reads the file yet, so they claim no requirement: they keep
// a change of the version or of the values of Cilium from changing the objects or the permissions unnoticed. A change
// that does fails here until the specification is revised.

// ciliumManifestsPath is the rendering of Cilium, relative to this package.
const ciliumManifestsPath = "cilium/manifests.yaml"

// The images of Cilium, as the table of the add-ons of the specification lists them.
const (
	ciliumAgentImage    = "quay.io/cilium/cilium:v1.20.6@sha256:1c74d06a0214bb81b427a4b1f975834664348aad8519b0a1b070b90a0db6fee7"
	ciliumOperatorImage = "quay.io/cilium/operator-generic:v1.20.6@sha256:f921e4fa5085f5b9f4d58778e41abe523c67ddc06903968c28554506fb37ad6c"
)

// readCiliumManifests parses the rendering into its objects, in the order of the file.
func readCiliumManifests(t *testing.T) []*unstructured.Unstructured {
	t.Helper()
	data, err := os.ReadFile(ciliumManifestsPath)
	require.NoError(t, err)
	objs, err := parseManifests(data)
	require.NoError(t, err)
	return objs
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

// findObject returns the object of the rendering in kube-system with the kind and the name, converted into into.
func findObject(t *testing.T, objs []*unstructured.Unstructured, kind, name string, into any) {
	t.Helper()
	for _, obj := range objs {
		if obj.GetKind() == kind && obj.GetNamespace() == "kube-system" && obj.GetName() == name {
			require.NoError(t, runtime.DefaultUnstructuredConverter.FromUnstructured(obj.Object, into))
			return
		}
	}
	require.Failf(t, "object not found", "%s kube-system/%s", kind, name)
}

func TestCiliumManifestsHaveTheObjectsOfCilium(t *testing.T) {
	objs := readCiliumManifests(t)

	keys := make([]string, 0, len(objs))
	for _, obj := range objs {
		keys = append(keys, objectKey(obj))
	}
	assert.ElementsMatch(t, []string{
		"Namespace /cilium-secrets",
		"ServiceAccount kube-system/cilium",
		"ServiceAccount kube-system/cilium-operator",
		"ConfigMap kube-system/cilium-config",
		"DaemonSet kube-system/cilium",
		"Deployment kube-system/cilium-operator",
		"ClusterRole /cilium",
		"ClusterRole /cilium-operator",
		"ClusterRoleBinding /cilium",
		"ClusterRoleBinding /cilium-operator",
		"Role kube-system/cilium-config-agent",
		"Role kube-system/cilium-operator-ztunnel",
		"RoleBinding kube-system/cilium-config-agent",
		"RoleBinding kube-system/cilium-operator-ztunnel",
		"Role cilium-secrets/cilium-tlsinterception-secrets",
		"RoleBinding cilium-secrets/cilium-tlsinterception-secrets",
	}, keys)

	// The operator writes the objects in the order of the file, so the Namespace comes before what is in it.
	require.NotEmpty(t, keys)
	assert.Equal(t, "Namespace /cilium-secrets", keys[0])
}

func TestCiliumManifestsPinTheImagesOfTheTableOfTheAddons(t *testing.T) {
	objs := readCiliumManifests(t)
	digest := regexp.MustCompile(`@sha256:[0-9a-f]{64}$`)

	var daemonSet appsv1.DaemonSet
	findObject(t, objs, "DaemonSet", "cilium", &daemonSet)
	var deployment appsv1.Deployment
	findObject(t, objs, "Deployment", "cilium-operator", &deployment)

	for _, tc := range []struct {
		name  string
		spec  corev1.PodSpec
		image string
	}{
		{"the DaemonSet cilium", daemonSet.Spec.Template.Spec, ciliumAgentImage},
		{"the Deployment cilium-operator", deployment.Spec.Template.Spec, ciliumOperatorImage},
	} {
		containers := slices.Concat(tc.spec.InitContainers, tc.spec.Containers)
		require.NotEmpty(t, containers, tc.name)
		for _, c := range containers {
			assert.Regexp(t, digest, c.Image, "%s, container %s", tc.name, c.Name)
			assert.Equal(t, tc.image, c.Image, "%s, container %s", tc.name, c.Name)
		}
	}
}

func TestCiliumManifestsRunTheAgentsAndTheCiliumOperatorAsCP203Says(t *testing.T) {
	objs := readCiliumManifests(t)

	var daemonSet appsv1.DaemonSet
	findObject(t, objs, "DaemonSet", "cilium", &daemonSet)
	assert.True(t, daemonSet.Spec.Template.Spec.HostNetwork, "the agents run on the network of the node")
	assert.Equal(t, "cilium", daemonSet.Spec.Template.Spec.ServiceAccountName)
	assert.Equal(t, "cilium", daemonSet.Spec.Template.Labels["k8s-app"],
		"the label by which the conditions find the Pods of the agents")
	// One node at a time (CP-195, decision 108 of the plan).
	require.NotNil(t, daemonSet.Spec.UpdateStrategy.RollingUpdate)
	assert.Equal(t, appsv1.RollingUpdateDaemonSetStrategyType, daemonSet.Spec.UpdateStrategy.Type)
	require.NotNil(t, daemonSet.Spec.UpdateStrategy.RollingUpdate.MaxUnavailable)
	assert.Equal(t, "1", daemonSet.Spec.UpdateStrategy.RollingUpdate.MaxUnavailable.String())
	if surge := daemonSet.Spec.UpdateStrategy.RollingUpdate.MaxSurge; surge != nil {
		assert.Equal(t, "0", surge.String())
	}

	var deployment appsv1.Deployment
	findObject(t, objs, "Deployment", "cilium-operator", &deployment)
	require.NotNil(t, deployment.Spec.Replicas)
	assert.Equal(t, int32(1), *deployment.Spec.Replicas)
	assert.True(t, deployment.Spec.Template.Spec.HostNetwork, "the Cilium operator runs on the network of its node")
	assert.Equal(t, "cilium-operator", deployment.Spec.Template.Spec.ServiceAccountName)
	assert.Equal(t, "operator", deployment.Spec.Template.Labels["io.cilium/app"],
		"a label by which the conditions find the Pod of the Cilium operator")
	assert.Equal(t, "cilium-operator", deployment.Spec.Template.Labels["name"],
		"a label by which the conditions find the Pod of the Cilium operator")
}

func TestCiliumManifestsConfigureCiliumAsCP203Says(t *testing.T) {
	objs := readCiliumManifests(t)

	var configMap corev1.ConfigMap
	findObject(t, objs, "ConfigMap", "cilium-config", &configMap)
	for key, value := range map[string]string{
		"routing-mode":           "tunnel",
		"tunnel-protocol":        "vxlan",
		"ipam":                   "kubernetes",
		"kube-proxy-replacement": "false",
		"enable-l7-proxy":        "false",
		"enable-hubble":          "false",
	} {
		assert.Contains(t, configMap.Data, key)
		assert.Equal(t, value, configMap.Data[key], "the key %s of cilium-config", key)
	}
	// tls.secretSync.enabled is false (decision 92 of the plan).
	assert.NotContains(t, configMap.Data, "enable-policy-secrets-sync")
}

// The chart computes the checksum from the output of its template of cilium-config before Helm replaces each
// "<no value>" in it with "", so the test cannot compute it again from the rendered ConfigMap. It checks that both
// Pod templates carry the same SHA-256 checksum, which 'make cilium-manifests' renders from the chart's own values
// rollOutCiliumPods and operator.rollOutPods (decision 93 of the plan).
func TestCiliumManifestsPutTheChecksumOfCiliumConfigIntoBothPodTemplates(t *testing.T) {
	objs := readCiliumManifests(t)
	const annotation = "cilium.io/cilium-configmap-checksum"

	var daemonSet appsv1.DaemonSet
	findObject(t, objs, "DaemonSet", "cilium", &daemonSet)
	var deployment appsv1.Deployment
	findObject(t, objs, "Deployment", "cilium-operator", &deployment)

	agent := daemonSet.Spec.Template.Annotations[annotation]
	assert.Regexp(t, `^[0-9a-f]{64}$`, agent)
	assert.Equal(t, agent, deployment.Spec.Template.Annotations[annotation])
}

// rbacTuples expands rules into one string per API group, resource, resource name, and verb, so that two lists of
// rules that grant the same compare equal, whatever their order and grouping.
func rbacTuples(rules []rbacv1.PolicyRule) []string {
	var tuples []string
	for _, rule := range rules {
		names := rule.ResourceNames
		if len(names) == 0 {
			names = []string{"*"}
		}
		for _, group := range rule.APIGroups {
			for _, resource := range rule.Resources {
				for _, name := range names {
					for _, verb := range rule.Verbs {
						tuples = append(tuples, strings.Join([]string{group, resource, name, verb}, " "))
					}
				}
			}
		}
		for _, url := range rule.NonResourceURLs {
			for _, verb := range rule.Verbs {
				tuples = append(tuples, "nonResourceURL "+url+" "+verb)
			}
		}
	}
	slices.Sort(tuples)
	return slices.Compact(tuples)
}

// rule builds a policy rule of one API group, for the expectations below.
func rule(group string, resources, verbs []string, names ...string) rbacv1.PolicyRule {
	return rbacv1.PolicyRule{APIGroups: []string{group}, Resources: resources, Verbs: verbs, ResourceNames: names}
}

var (
	getListWatch = []string{"get", "list", "watch"}
	listWatch    = []string{"list", "watch"}
)

// The CustomResourceDefinitions of cilium.io that the Cilium operator may update, by name: "the 22
// CustomResourceDefinitions of cilium.io that it names" of the table of the permissions.
var ciliumCRDNames = []string{
	"ciliumloadbalancerippools.cilium.io",
	"ciliumbgpclusterconfigs.cilium.io",
	"ciliumbgppeerconfigs.cilium.io",
	"ciliumbgpadvertisements.cilium.io",
	"ciliumbgpnodeconfigs.cilium.io",
	"ciliumbgpnodeconfigoverrides.cilium.io",
	"ciliumclusterwideenvoyconfigs.cilium.io",
	"ciliumclusterwidenetworkpolicies.cilium.io",
	"ciliumegressgatewaypolicies.cilium.io",
	"ciliumendpoints.cilium.io",
	"ciliumendpointslices.cilium.io",
	"ciliumenvoyconfigs.cilium.io",
	"ciliumidentities.cilium.io",
	"ciliumlocalredirectpolicies.cilium.io",
	"ciliumnetworkpolicies.cilium.io",
	"ciliumnodes.cilium.io",
	"ciliumnodeconfigs.cilium.io",
	"ciliumcidrgroups.cilium.io",
	"ciliuml2announcementpolicies.cilium.io",
	"ciliumpodippools.cilium.io",
	"ciliumgatewayclassconfigs.cilium.io",
	"ciliumdatapathplugins.cilium.io",
}

// The five kinds of BGP of the table of the permissions.
var ciliumBGPResources = []string{
	"ciliumbgpclusterconfigs",
	"ciliumbgpnodeconfigoverrides",
	"ciliumbgppeerconfigs",
	"ciliumbgpadvertisements",
	"ciliumbgpnodeconfigs",
}

// expectedCiliumRules are the rules of each Role and ClusterRole of the rendering, written from the rows of the table
// of the permissions of Cilium of the specification, in its order.
var expectedCiliumRules = map[string][]rbacv1.PolicyRule{
	"ClusterRole /cilium": {
		// get, list, and watch on NetworkPolicies, EndpointSlices, Namespaces, Services, Pods, and nodes.
		rule("networking.k8s.io", []string{"networkpolicies"}, getListWatch),
		rule("discovery.k8s.io", []string{"endpointslices"}, getListWatch),
		rule("", []string{"namespaces", "services", "pods", "nodes"}, getListWatch),
		// get, list, and watch on every CustomResourceDefinition.
		rule("apiextensions.k8s.io", []string{"customresourcedefinitions"}, getListWatch),
		// list and watch on the kinds of cilium.io that it uses.
		rule("cilium.io", []string{
			"ciliumloadbalancerippools", "ciliumbgpnodeconfigs", "ciliumbgpadvertisements", "ciliumbgppeerconfigs",
			"ciliumclusterwideenvoyconfigs", "ciliumclusterwidenetworkpolicies", "ciliumegressgatewaypolicies",
			"ciliumendpoints", "ciliumendpointslices", "ciliumenvoyconfigs", "ciliumidentities",
			"ciliumlocalredirectpolicies", "ciliumnetworkpolicies", "ciliumnodes", "ciliumnodeconfigs",
			"ciliumcidrgroups", "ciliuml2announcementpolicies", "ciliumpodippools", "ciliumdatapathplugins",
		}, listWatch),
		// create on CiliumIdentities, CiliumEndpoints, and CiliumNodes.
		rule("cilium.io", []string{"ciliumidentities", "ciliumendpoints", "ciliumnodes"}, []string{"create"}),
		// update on CiliumIdentities.
		rule("cilium.io", []string{"ciliumidentities"}, []string{"update"}),
		// get and delete on CiliumEndpoints.
		rule("cilium.io", []string{"ciliumendpoints"}, []string{"get", "delete"}),
		// get and update on CiliumNodes and their status.
		rule("cilium.io", []string{"ciliumnodes", "ciliumnodes/status"}, []string{"get", "update"}),
		// patch on CiliumEndpoints and their status, and on the status of CiliumL2AnnouncementPolicies and
		// CiliumBGPNodeConfigs.
		rule("cilium.io", []string{
			"ciliumendpoints", "ciliumendpoints/status", "ciliuml2announcementpolicies/status",
			"ciliumbgpnodeconfigs/status",
		}, []string{"patch"}),
	},
	"Role kube-system/cilium-config-agent": {
		// get, list, and watch on every ConfigMap of kube-system.
		rule("", []string{"configmaps"}, getListWatch),
	},
	"Role cilium-secrets/cilium-tlsinterception-secrets": {
		// get, list, and watch on the Secrets of cilium-secrets.
		rule("", []string{"secrets"}, getListWatch),
	},
	"ClusterRole /cilium-operator": {
		// get, list, watch, and delete on Pods, in every namespace.
		rule("", []string{"pods"}, []string{"get", "list", "watch", "delete"}),
		// list and watch on nodes, and patch on every node and its status.
		rule("", []string{"nodes"}, listWatch),
		rule("", []string{"nodes", "nodes/status"}, []string{"patch"}),
		// get, list, and watch on EndpointSlices, Services, Namespaces, and ServiceAccounts, in every namespace, and
		// update and patch on the status of every Service.
		rule("discovery.k8s.io", []string{"endpointslices"}, getListWatch),
		rule("", []string{"services", "namespaces", "serviceaccounts"}, getListWatch),
		rule("", []string{"services/status"}, []string{"update", "patch"}),
		// patch on ConfigMaps named cilium-config, in every namespace.
		rule("", []string{"configmaps"}, []string{"patch"}, "cilium-config"),
		// create, get, list, and watch on CustomResourceDefinitions, of any name; update on the 22
		// CustomResourceDefinitions of cilium.io that it names, and on the status of 5 of them.
		rule("apiextensions.k8s.io", []string{"customresourcedefinitions"}, []string{"create", "get", "list", "watch"}),
		rule("apiextensions.k8s.io", []string{"customresourcedefinitions"}, []string{"update"}, ciliumCRDNames...),
		rule("apiextensions.k8s.io", []string{"customresourcedefinitions/status"}, []string{"update"},
			"ciliumbgpclusterconfigs.cilium.io", "ciliumbgppeerconfigs.cilium.io",
			"ciliumbgpadvertisements.cilium.io", "ciliumbgpnodeconfigs.cilium.io",
			"ciliumbgpnodeconfigoverrides.cilium.io"),
		// create, get, and update on Leases, in every namespace.
		rule("coordination.k8s.io", []string{"leases"}, []string{"create", "get", "update"}),
		// create, update, patch, deletecollection, get, list, and watch on CiliumNetworkPolicies and
		// CiliumClusterwideNetworkPolicies, and patch and update on their status.
		rule("cilium.io", []string{"ciliumnetworkpolicies", "ciliumclusterwidenetworkpolicies"},
			[]string{"create", "update", "patch", "deletecollection", "get", "list", "watch"}),
		rule("cilium.io", []string{"ciliumnetworkpolicies/status", "ciliumclusterwidenetworkpolicies/status"},
			[]string{"patch", "update"}),
		// delete, list, and watch on CiliumEndpoints and CiliumIdentities, and update on CiliumIdentities.
		rule("cilium.io", []string{"ciliumendpoints", "ciliumidentities"}, []string{"delete", "list", "watch"}),
		rule("cilium.io", []string{"ciliumidentities"}, []string{"update"}),
		// create, update, get, list, watch, and delete on CiliumNodes, and update on their status.
		rule("cilium.io", []string{"ciliumnodes"}, []string{"create", "update", "get", "list", "watch", "delete"}),
		rule("cilium.io", []string{"ciliumnodes/status"}, []string{"update"}),
		// The same and patch on CiliumEndpointSlices, CiliumEnvoyConfigs, CiliumCIDRGroups, and the five kinds of
		// BGP, with deletecollection on CiliumEndpointSlices, and update on the status of two kinds of BGP.
		rule("cilium.io",
			slices.Concat([]string{"ciliumendpointslices", "ciliumenvoyconfigs", "ciliumcidrgroups"}, ciliumBGPResources),
			[]string{"create", "update", "get", "list", "watch", "delete", "patch"}),
		rule("cilium.io", []string{"ciliumendpointslices"}, []string{"deletecollection"}),
		rule("cilium.io", []string{"ciliumbgpclusterconfigs/status", "ciliumbgppeerconfigs/status"},
			[]string{"update"}),
		// get, list, and watch on CiliumLoadBalancerIPPools, CiliumPodIPPools, and CiliumDatapathPlugins, create on
		// CiliumPodIPPools, and patch on the status of CiliumLoadBalancerIPPools.
		rule("cilium.io", []string{"ciliumloadbalancerippools", "ciliumpodippools", "ciliumdatapathplugins"},
			getListWatch),
		rule("cilium.io", []string{"ciliumpodippools"}, []string{"create"}),
		rule("cilium.io", []string{"ciliumloadbalancerippools/status"}, []string{"patch"}),
	},
	"Role kube-system/cilium-operator-ztunnel": {
		// create, delete, get, list, and watch on the DaemonSets of kube-system, and get, list, and watch on its
		// ServiceAccounts.
		rule("apps", []string{"daemonsets"}, []string{"create", "delete", "get", "list", "watch"}),
		rule("", []string{"serviceaccounts"}, getListWatch),
	},
}

func TestCiliumManifestsGrantThePermissionsOfTheTable(t *testing.T) {
	objs := readCiliumManifests(t)

	roles := 0
	for _, obj := range objs {
		if obj.GetKind() != "Role" && obj.GetKind() != "ClusterRole" {
			continue
		}
		roles++
		key := objectKey(obj)
		expected, ok := expectedCiliumRules[key]
		if !assert.True(t, ok, "%s is not in the table of the permissions", key) {
			continue
		}
		var role rbacv1.ClusterRole
		require.NoError(t, runtime.DefaultUnstructuredConverter.FromUnstructured(obj.Object, &role))
		assert.Nil(t, role.AggregationRule, key)
		assert.Equal(t, rbacTuples(expected), rbacTuples(role.Rules), key)
	}
	assert.Equal(t, len(expectedCiliumRules), roles)
}

func TestCiliumManifestsBindThePermissionsToTheServiceAccountsOfTheTable(t *testing.T) {
	objs := readCiliumManifests(t)

	// Each binding names the role of its own name, and grants it to the ServiceAccount of the table.
	expected := map[string]string{
		"ClusterRoleBinding /cilium":                                "cilium",
		"ClusterRoleBinding /cilium-operator":                       "cilium-operator",
		"RoleBinding kube-system/cilium-config-agent":               "cilium",
		"RoleBinding kube-system/cilium-operator-ztunnel":           "cilium-operator",
		"RoleBinding cilium-secrets/cilium-tlsinterception-secrets": "cilium",
	}
	bindings := 0
	for _, obj := range objs {
		if obj.GetKind() != "RoleBinding" && obj.GetKind() != "ClusterRoleBinding" {
			continue
		}
		bindings++
		key := objectKey(obj)
		serviceAccount, ok := expected[key]
		if !assert.True(t, ok, "%s is not in the table of the permissions", key) {
			continue
		}
		var binding rbacv1.RoleBinding
		require.NoError(t, runtime.DefaultUnstructuredConverter.FromUnstructured(obj.Object, &binding))
		roleKind := strings.TrimSuffix(obj.GetKind(), "Binding")
		assert.Equal(t, rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: roleKind, Name: obj.GetName()},
			binding.RoleRef, key)
		assert.Equal(t, []rbacv1.Subject{{Kind: rbacv1.ServiceAccountKind, Name: serviceAccount, Namespace: "kube-system"}},
			binding.Subjects, key)
	}
	assert.Equal(t, len(expected), bindings)
}

func TestParseManifestsRejectsADocumentThatIsNotAnObject(t *testing.T) {
	_, err := parseManifests([]byte("# a comment\n---\napiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: a\n---\nfoo: bar\n"))
	assert.Error(t, err)

	_, err = parseManifests([]byte("apiVersion: v1\nkind: [\n"))
	assert.Error(t, err)

	objs, err := parseManifests([]byte("# a comment\n---\napiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: a\n"))
	require.NoError(t, err)
	require.Len(t, objs, 1)
	assert.Equal(t, "ConfigMap /a", objectKey(objs[0]))
}
