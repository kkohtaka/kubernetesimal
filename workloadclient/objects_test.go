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

package workloadclient

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
)

// workload is the API server of envtest that plays a workload cluster, started by the first test that needs it.
var workload struct {
	once   sync.Once
	env    *envtest.Environment
	config *rest.Config
	err    error
}

func TestMain(m *testing.M) {
	code := m.Run()
	if workload.env != nil {
		_ = workload.env.Stop()
	}
	os.Exit(code)
}

// The resources of two custom resources that the workload cluster has: widgets in namespaces, in two versions and
// with a status subresource, and gadgets of no namespace.
var (
	widgets = schema.GroupVersionResource{Group: "example.test", Version: "v1", Resource: "widgets"}
	gadgets = schema.GroupVersionResource{Group: "example.test", Version: "v1", Resource: "gadgets"}
)

func customResourceDefinition(plural, kind string, scope apiextensionsv1.ResourceScope, versions ...string) *apiextensionsv1.CustomResourceDefinition {
	crd := &apiextensionsv1.CustomResourceDefinition{
		ObjectMeta: metav1.ObjectMeta{Name: plural + ".example.test"},
		Spec: apiextensionsv1.CustomResourceDefinitionSpec{
			Group: "example.test",
			Names: apiextensionsv1.CustomResourceDefinitionNames{Plural: plural, Kind: kind, ListKind: kind + "List",
				Singular: strings.ToLower(kind)},
			Scope: scope,
		},
	}
	for i, version := range versions {
		crd.Spec.Versions = append(crd.Spec.Versions, apiextensionsv1.CustomResourceDefinitionVersion{
			Name:    version,
			Served:  true,
			Storage: i == 0,
			Schema: &apiextensionsv1.CustomResourceValidation{OpenAPIV3Schema: &apiextensionsv1.JSONSchemaProps{
				Type:                   "object",
				XPreserveUnknownFields: ptr.To(true),
			}},
			Subresources: &apiextensionsv1.CustomResourceSubresources{Status: &apiextensionsv1.CustomResourceSubresourceStatus{}},
		})
	}
	return crd
}

// workloadConfig starts the API server of envtest once, and returns a configuration that reaches it as its
// administrator.
func workloadConfig(t *testing.T) *rest.Config {
	t.Helper()
	workload.once.Do(func() {
		workload.env = &envtest.Environment{CRDs: []*apiextensionsv1.CustomResourceDefinition{
			customResourceDefinition("widgets", "Widget", apiextensionsv1.NamespaceScoped, "v1", "v1beta1"),
			customResourceDefinition("gadgets", "Gadget", apiextensionsv1.ClusterScoped, "v1"),
		}}
		workload.config, workload.err = workload.env.Start()
	})
	if workload.err != nil {
		t.Fatalf("unable to start the API server of envtest: %v", workload.err)
	}
	return rest.CopyConfig(workload.config)
}

// kubeconfigSecret returns a Secret with a kubeconfig that reaches the API server of a configuration with its
// certificates, as the Secret of the administrator's kubeconfig of a control plane does.
func kubeconfigSecret(t *testing.T, config *rest.Config, resourceVersion string) *corev1.Secret {
	t.Helper()
	data, err := clientcmd.Write(clientcmdapi.Config{
		Clusters: map[string]*clientcmdapi.Cluster{"workload": {
			Server:                   config.Host,
			CertificateAuthorityData: config.CAData,
		}},
		AuthInfos: map[string]*clientcmdapi.AuthInfo{"admin": {
			ClientCertificateData: config.CertData,
			ClientKeyData:         config.KeyData,
		}},
		Contexts:       map[string]*clientcmdapi.Context{"admin@workload": {Cluster: "workload", AuthInfo: "admin"}},
		CurrentContext: "admin@workload",
	})
	if err != nil {
		t.Fatal(err)
	}
	return secret(resourceVersion, map[string][]byte{kubeconfigKey: data})
}

func adminClient(t *testing.T, config *rest.Config) client.Client {
	t.Helper()
	c, err := client.New(config, client.Options{})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestObjectsResourcesAreThoseThatCanBeListedAndPatched(t *testing.T) {
	config := workloadConfig(t)
	objects, err := New().Objects(kubeconfigSecret(t, config, "1"))
	if err != nil {
		t.Fatal(err)
	}
	resources, err := objects.Resources(context.Background())
	if err != nil {
		t.Fatal(err)
	}

	seen := map[schema.GroupResource]Resource{}
	for _, resource := range resources {
		groupResource := resource.GroupResource()
		if _, ok := seen[groupResource]; ok {
			t.Errorf("the resource %s is there twice", groupResource)
		}
		seen[groupResource] = resource
		if strings.Contains(resource.Resource, "/") {
			t.Errorf("the subresource %s is there", resource.Resource)
		}
	}
	for _, want := range []Resource{
		{GroupVersionResource: schema.GroupVersionResource{Version: "v1", Resource: "configmaps"}, Namespaced: true},
		{GroupVersionResource: schema.GroupVersionResource{Version: "v1", Resource: "secrets"}, Namespaced: true},
		{GroupVersionResource: schema.GroupVersionResource{Version: "v1", Resource: "events"}, Namespaced: true},
		{GroupVersionResource: schema.GroupVersionResource{Version: "v1", Resource: "namespaces"}},
		{GroupVersionResource: schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "deployments"},
			Namespaced: true},
		{GroupVersionResource: schema.GroupVersionResource{Group: "coordination.k8s.io", Version: "v1",
			Resource: "leases"}, Namespaced: true},
		{GroupVersionResource: widgets, Namespaced: true},
		{GroupVersionResource: gadgets},
	} {
		if got, ok := seen[want.GroupResource()]; !ok || got != want {
			t.Errorf("the resource %s is %+v (%t), want %+v", want.GroupResource(), got, ok, want)
		}
	}
	for _, unwanted := range []schema.GroupResource{
		{Group: "events.k8s.io", Resource: "events"},
		{Resource: "bindings"},
		{Resource: "componentstatuses"},
		{Group: "authentication.k8s.io", Resource: "tokenreviews"},
		{Group: "authorization.k8s.io", Resource: "subjectaccessreviews"},
	} {
		if _, ok := seen[unwanted]; ok {
			t.Errorf("the resource %s is there", unwanted)
		}
	}
}

func TestObjectsNamesListsEveryObjectInPages(t *testing.T) {
	config := workloadConfig(t)
	ctx := context.Background()
	admin := adminClient(t, config)
	namespace := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{GenerateName: "names-"}}
	if err := admin.Create(ctx, namespace); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{}
	for i := range 3 {
		configMap := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Namespace: namespace.Name,
			Name: fmt.Sprintf("cm-%d", i)}, Data: map[string]string{"k": "v"}}
		if err := admin.Create(ctx, configMap); err != nil {
			t.Fatal(err)
		}
		want[configMap.Name] = configMap.ResourceVersion
	}

	objects, err := New().Objects(kubeconfigSecret(t, config, "1"))
	if err != nil {
		t.Fatal(err)
	}
	configMaps := Resource{GroupVersionResource: schema.GroupVersionResource{Version: "v1", Resource: "configmaps"},
		Namespaced: true}
	got := map[string]string{}
	pages := 0
	token := ""
	for {
		page, err := objects.Names(ctx, configMaps, token, 2)
		if err != nil {
			t.Fatal(err)
		}
		pages++
		if len(page.Objects) > 2 {
			t.Errorf("a page of at most 2 has %d objects", len(page.Objects))
		}
		for _, object := range page.Objects {
			if object.Namespace == namespace.Name {
				got[object.Name] = object.ResourceVersion
			}
		}
		if page.Continue == "" {
			break
		}
		token = page.Continue
	}
	if pages < 2 {
		t.Errorf("3 objects were listed in %d pages of 2", pages)
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("the names are %v, want %v", got, want)
	}
}

func TestObjectsTouchStoresNothingForAnObjectThatIsCurrent(t *testing.T) {
	config := workloadConfig(t)
	ctx := context.Background()
	admin := adminClient(t, config)
	namespace := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{GenerateName: "touch-"}}
	if err := admin.Create(ctx, namespace); err != nil {
		t.Fatal(err)
	}
	large := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Namespace: namespace.Name, Name: "large"},
		Data: map[string]string{"k": strings.Repeat("x", 200<<10)}}
	if err := admin.Create(ctx, large); err != nil {
		t.Fatal(err)
	}
	widget := &unstructured.Unstructured{}
	widget.SetAPIVersion("example.test/v1")
	widget.SetKind("Widget")
	widget.SetNamespace(namespace.Name)
	widget.SetName("w")
	widget.Object["spec"] = map[string]any{"size": int64(3)}
	if err := admin.Create(ctx, widget); err != nil {
		t.Fatal(err)
	}

	objects, err := New().Objects(kubeconfigSecret(t, config, "1"))
	if err != nil {
		t.Fatal(err)
	}
	configMaps := Resource{GroupVersionResource: schema.GroupVersionResource{Version: "v1", Resource: "configmaps"},
		Namespaced: true}
	touched, err := objects.Touch(ctx, configMaps, namespace.Name, large.Name)
	if err != nil {
		t.Fatal(err)
	}
	if touched.ResourceVersion != large.ResourceVersion {
		t.Errorf("the resourceVersion is %s after the update, was %s", touched.ResourceVersion, large.ResourceVersion)
	}
	if touched.Size < 200<<10 || touched.Size > 201<<10 {
		t.Errorf("the size of the answer is %d, want the size of the object of about 200 KiB", touched.Size)
	}

	touched, err = objects.Touch(ctx, Resource{GroupVersionResource: widgets, Namespaced: true}, namespace.Name, "w")
	if err != nil {
		t.Fatal(err)
	}
	if touched.ResourceVersion != widget.GetResourceVersion() {
		t.Errorf("the resourceVersion of the widget is %s after the update, was %s", touched.ResourceVersion,
			widget.GetResourceVersion())
	}

	namespaces := Resource{GroupVersionResource: schema.GroupVersionResource{Version: "v1", Resource: "namespaces"}}
	touched, err = objects.Touch(ctx, namespaces, "", namespace.Name)
	if err != nil {
		t.Fatal(err)
	}
	if touched.ResourceVersion != namespace.ResourceVersion {
		t.Errorf("the resourceVersion of the namespace is %s after the update, was %s", touched.ResourceVersion,
			namespace.ResourceVersion)
	}

	if _, err := objects.Touch(ctx, configMaps, namespace.Name, "gone"); !apierrors.IsNotFound(err) {
		t.Errorf("the update of an object that does not exist fails with %v, want NotFound", err)
	}
}

// fakeServer is an API server that answers discovery with two groups and records every other request, which it
// answers with the status and the body that a test decides.
type fakeServer struct {
	mu       sync.Mutex
	requests []recordedRequest
	status   int
	body     string
	// failGroup is a group version whose discovery fails, or "".
	failGroup string
}

type recordedRequest struct {
	method, path, contentType, body string
}

func (s *fakeServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	resources := func(groupVersion string, list ...metav1.APIResource) {
		_ = json.NewEncoder(w).Encode(metav1.APIResourceList{
			TypeMeta:     metav1.TypeMeta{Kind: "APIResourceList", APIVersion: "v1"},
			GroupVersion: groupVersion, APIResources: list,
		})
	}
	all := metav1.Verbs{"create", "delete", "get", "list", "patch", "update", "watch"}
	switch r.URL.Path {
	case "/api":
		_ = json.NewEncoder(w).Encode(metav1.APIVersions{TypeMeta: metav1.TypeMeta{Kind: "APIVersions"},
			Versions: []string{"v1"}})
		return
	case "/apis":
		_ = json.NewEncoder(w).Encode(metav1.APIGroupList{TypeMeta: metav1.TypeMeta{Kind: "APIGroupList", APIVersion: "v1"},
			Groups: []metav1.APIGroup{
				{Name: "events.k8s.io", Versions: []metav1.GroupVersionForDiscovery{{GroupVersion: "events.k8s.io/v1", Version: "v1"}},
					PreferredVersion: metav1.GroupVersionForDiscovery{GroupVersion: "events.k8s.io/v1", Version: "v1"}},
				{Name: "example.test", Versions: []metav1.GroupVersionForDiscovery{{GroupVersion: "example.test/v1", Version: "v1"}},
					PreferredVersion: metav1.GroupVersionForDiscovery{GroupVersion: "example.test/v1", Version: "v1"}},
				{Name: "broken.test", Versions: []metav1.GroupVersionForDiscovery{{GroupVersion: "broken.test/v1", Version: "v1"}},
					PreferredVersion: metav1.GroupVersionForDiscovery{GroupVersion: "broken.test/v1", Version: "v1"}},
			}})
		return
	case "/api/v1":
		resources("v1",
			metav1.APIResource{Name: "configmaps", Namespaced: true, Kind: "ConfigMap", Verbs: all},
			metav1.APIResource{Name: "events", Namespaced: true, Kind: "Event", Verbs: all},
			metav1.APIResource{Name: "pods", Namespaced: true, Kind: "Pod", Verbs: all},
			metav1.APIResource{Name: "pods/status", Namespaced: true, Kind: "Pod", Verbs: metav1.Verbs{"get", "patch", "update"}},
			metav1.APIResource{Name: "bindings", Namespaced: true, Kind: "Binding", Verbs: metav1.Verbs{"create"}},
			metav1.APIResource{Name: "componentstatuses", Kind: "ComponentStatus", Verbs: metav1.Verbs{"get", "list"}},
			metav1.APIResource{Name: "patchonly", Kind: "PatchOnly", Verbs: metav1.Verbs{"patch"}},
		)
		return
	case "/apis/events.k8s.io/v1":
		resources("events.k8s.io/v1", metav1.APIResource{Name: "events", Namespaced: true, Kind: "Event", Verbs: all})
		return
	case "/apis/example.test/v1":
		resources("example.test/v1",
			metav1.APIResource{Name: "gadgets", Kind: "Gadget", Verbs: all},
			metav1.APIResource{Name: "events", Kind: "Event", Namespaced: true, Verbs: all},
		)
		return
	case "/apis/broken.test/v1":
		if s.failGroup == "broken.test/v1" {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		resources("broken.test/v1", metav1.APIResource{Name: "things", Kind: "Thing", Verbs: all})
		return
	}
	body, _ := io.ReadAll(r.Body)
	s.mu.Lock()
	s.requests = append(s.requests, recordedRequest{method: r.Method, path: r.URL.Path,
		contentType: r.Header.Get("Content-Type"), body: string(body)})
	status, answer := s.status, s.body
	s.mu.Unlock()
	w.WriteHeader(status)
	_, _ = io.WriteString(w, answer)
}

func startFakeServer(t *testing.T, s *fakeServer) Objects {
	t.Helper()
	server := httptest.NewServer(s)
	t.Cleanup(server.Close)
	objects, err := NewObjects(&rest.Config{Host: server.URL, Timeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	return objects
}

func TestObjectsResourcesLeaveOutEventsOfEventsK8sIOAndWhatCannotBeListedAndPatched(t *testing.T) {
	objects := startFakeServer(t, &fakeServer{})
	resources, err := objects.Resources(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, resource := range resources {
		got = append(got, fmt.Sprintf("%s %t", resource.GroupVersionResource, resource.Namespaced))
	}
	want := []string{
		"/v1, Resource=configmaps true",
		"/v1, Resource=events true",
		"/v1, Resource=pods true",
		"broken.test/v1, Resource=things false",
		"example.test/v1, Resource=events true",
		"example.test/v1, Resource=gadgets false",
	}
	if fmt.Sprint(sorted(got)) != fmt.Sprint(want) {
		t.Errorf("the resources are\n%v\nwant\n%v", sorted(got), want)
	}
}

func TestObjectsResourcesOfTheGroupsThatAnswerWhenOneDoesNot(t *testing.T) {
	objects := startFakeServer(t, &fakeServer{failGroup: "broken.test/v1"})
	resources, err := objects.Resources(context.Background())
	if err == nil {
		t.Error("the failed discovery of a group is no error")
	}
	var got []string
	for _, resource := range resources {
		got = append(got, resource.GroupVersionResource.String())
	}
	if len(got) != 5 || strings.Contains(fmt.Sprint(got), "broken.test") {
		t.Errorf("the resources are %v, want those of the groups that answered", got)
	}
}

func TestObjectsTouchSendsAnEmptyJSONMergePatch(t *testing.T) {
	answer := `{"apiVersion":"v1","kind":"ConfigMap","metadata":{"name":"cm","namespace":"ns","resourceVersion":"42"}}`
	s := &fakeServer{status: http.StatusOK, body: answer}
	objects := startFakeServer(t, s)
	ctx := context.Background()

	touched, err := objects.Touch(ctx, Resource{GroupVersionResource: schema.GroupVersionResource{Version: "v1",
		Resource: "configmaps"}, Namespaced: true}, "ns", "cm")
	if err != nil {
		t.Fatal(err)
	}
	if touched != (Touched{ResourceVersion: "42", Size: len(answer)}) {
		t.Errorf("Touch = %+v, want the resourceVersion and the size of the answer", touched)
	}
	if _, err := objects.Touch(ctx, Resource{GroupVersionResource: gadgets}, "", "g"); err != nil {
		t.Fatal(err)
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	want := []recordedRequest{
		{method: http.MethodPatch, path: "/api/v1/namespaces/ns/configmaps/cm",
			contentType: "application/merge-patch+json", body: "{}"},
		{method: http.MethodPatch, path: "/apis/example.test/v1/gadgets/g",
			contentType: "application/merge-patch+json", body: "{}"},
	}
	if fmt.Sprint(s.requests) != fmt.Sprint(want) {
		t.Errorf("the requests are\n%v\nwant\n%v", s.requests, want)
	}
}

func TestObjectsTouchReturnsTheErrorOfTheAPIServer(t *testing.T) {
	ctx := context.Background()
	configMaps := Resource{GroupVersionResource: schema.GroupVersionResource{Version: "v1", Resource: "configmaps"},
		Namespaced: true}
	status := func(code int, reason metav1.StatusReason, message string) string {
		data, _ := json.Marshal(metav1.Status{TypeMeta: metav1.TypeMeta{Kind: "Status", APIVersion: "v1"},
			Status: metav1.StatusFailure, Code: int32(code), Reason: reason, Message: message})
		return string(data)
	}
	for _, tc := range []struct {
		name   string
		status int
		body   string
		is     func(error) bool
	}{
		{name: "429", status: http.StatusTooManyRequests, body: status(429, metav1.StatusReasonTooManyRequests, "slow down"),
			is: apierrors.IsTooManyRequests},
		{name: "503", status: http.StatusServiceUnavailable,
			body: status(503, metav1.StatusReasonServiceUnavailable, "unavailable"), is: apierrors.IsServiceUnavailable},
		{name: "a rejection by an admission webhook", status: http.StatusForbidden,
			body: status(403, metav1.StatusReasonForbidden, `admission webhook "deny.example.test" denied the request`),
			is: func(err error) bool {
				return apierrors.IsForbidden(err) && strings.Contains(err.Error(), "deny.example.test")
			}},
		{name: "a conflict", status: http.StatusConflict, body: status(409, metav1.StatusReasonConflict, "conflict"),
			is: apierrors.IsConflict},
	} {
		t.Run(tc.name, func(t *testing.T) {
			objects := startFakeServer(t, &fakeServer{status: tc.status, body: tc.body})
			_, err := objects.Touch(ctx, configMaps, "ns", "cm")
			if err == nil || !tc.is(err) {
				t.Errorf("Touch fails with %v", err)
			}
		})
	}
}

func TestObjectsAreKeptUntilTheSecretChanges(t *testing.T) {
	cache := New()
	first, err := cache.Objects(secret("1", map[string][]byte{kubeconfigKey: []byte(kubeconfig)}))
	if err != nil {
		t.Fatal(err)
	}
	again, err := cache.Objects(secret("1", map[string][]byte{kubeconfigKey: []byte(kubeconfig)}))
	if err != nil {
		t.Fatal(err)
	}
	if again != first {
		t.Error("second Objects were built for a Secret that did not change")
	}
	renewed, err := cache.Objects(secret("2", map[string][]byte{kubeconfigKey: []byte(kubeconfig)}))
	if err != nil {
		t.Fatal(err)
	}
	if renewed == first {
		t.Error("the Objects of a Secret that changed were kept")
	}
	cache.Forget(types.NamespacedName{Namespace: "default", Name: "cp-kubeconfig"})
	if _, ok := cache.objects[types.NamespacedName{Namespace: "default", Name: "cp-kubeconfig"}]; ok {
		t.Error("the Objects of a forgotten Secret were kept")
	}
	for name, data := range map[string]map[string][]byte{
		"no key":           {},
		"not a kubeconfig": {kubeconfigKey: []byte("clusters: [")},
	} {
		if _, err := New().Objects(secret("1", data)); err == nil {
			t.Errorf("Objects were built for a Secret with %s", name)
		}
	}
}

func sorted(s []string) []string {
	out := slices.Clone(s)
	slices.Sort(out)
	return out
}
