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
	"slices"
	"strings"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/discovery"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/metadata"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// Resource is a resource of the workload cluster, in the version through which the rewrite reaches its objects.
type Resource struct {
	schema.GroupVersionResource
	// Namespaced says that the objects of the resource are in namespaces.
	Namespaced bool
}

// ObjectName names an object of a resource, with the resourceVersion that the list gave it.
type ObjectName struct {
	Namespace       string
	Name            string
	ResourceVersion string
}

// NamesPage is one page of the objects of a resource.
type NamesPage struct {
	Objects []ObjectName
	// Continue is the token of the next page, or "" after the last one.
	Continue string
}

// Touched is what the API server answered an update that changes nothing with.
type Touched struct {
	// ResourceVersion is the resourceVersion of the object in the answer.
	ResourceVersion string
	// Size is the size of the answer in bytes, the object as the API server answered it.
	Size int
}

// Objects is what a rewrite of every object of a workload cluster needs of it (CP-221).
type Objects interface {
	// Resources returns the resources that discovery lists with the verbs list and patch, each in the version
	// that discovery prefers for its group, without subresources, and without events of events.k8s.io, whose objects
	// are those of events of the core group. When discovery fails for some groups, it returns the resources of the
	// others with an error.
	Resources(ctx context.Context) ([]Resource, error)
	// Names lists one page of at most limit objects of a resource, in every namespace, from the token of a page or
	// from the beginning when it is empty. It gets the metadata of the objects only.
	Names(ctx context.Context, resource Resource, continueToken string, limit int64) (NamesPage, error)
	// Touch sends an object a JSON merge patch with the body {}, which changes nothing, so that the API server stores
	// its value again when it was not written with its first provider. The namespace is "" for an object of a
	// resource that is not namespaced. An error is the error of the API server, which the functions of
	// k8s.io/apimachinery/pkg/api/errors recognize.
	Touch(ctx context.Context, resource Resource, namespace, name string) (Touched, error)
}

// cachedObjects are the Objects of a workload cluster, with the resourceVersion of the Secret that they were built
// from.
type cachedObjects struct {
	resourceVersion string
	objects         Objects
}

// eventsOfEventsK8sIO is the one resource that discovery lists next to another resource with the same objects,
// events of the core group, and that the rewrite leaves out (decisions 164 and 165 of the plan of control planes).
var eventsOfEventsK8sIO = schema.GroupResource{Group: "events.k8s.io", Resource: "events"}

// emptyPatch is the JSON merge patch that changes nothing.
var emptyPatch = []byte("{}")

// objects reaches the objects of a workload cluster with a discovery client, a metadata client, and a REST client
// whose answers are read as bytes.
type objects struct {
	discovery discovery.DiscoveryInterface
	metadata  metadata.Interface
	rest      rest.Interface
}

// NewObjects returns the Objects of the workload cluster that a configuration reaches.
func NewObjects(config *rest.Config) (Objects, error) {
	discoveryClient, err := discovery.NewDiscoveryClientForConfig(rest.CopyConfig(config))
	if err != nil {
		return nil, fmt.Errorf("unable to build a discovery client: %w", err)
	}
	metadataClient, err := metadata.NewForConfig(rest.CopyConfig(config))
	if err != nil {
		return nil, fmt.Errorf("unable to build a metadata client: %w", err)
	}
	restConfig := rest.CopyConfig(config)
	// The version of the kind Status, in which the API server answers an error. The path of a request is absolute.
	restConfig.GroupVersion = &schema.GroupVersion{Version: "v1"}
	restConfig.APIPath = "/"
	restConfig.NegotiatedSerializer = clientgoscheme.Codecs.WithoutConversion()
	restConfig.ContentType = runtime.ContentTypeJSON
	restConfig.AcceptContentTypes = runtime.ContentTypeJSON
	restClient, err := rest.UnversionedRESTClientFor(restConfig)
	if err != nil {
		return nil, fmt.Errorf("unable to build a REST client: %w", err)
	}
	return &objects{discovery: discoveryClient, metadata: metadataClient, rest: restClient}, nil
}

func (o *objects) Resources(_ context.Context) ([]Resource, error) {
	lists, discoveryErr := o.discovery.ServerPreferredResources()
	if discoveryErr != nil && !discovery.IsGroupDiscoveryFailedError(discoveryErr) {
		return nil, fmt.Errorf("unable to discover the resources: %w", discoveryErr)
	}
	var resources []Resource
	for _, list := range lists {
		groupVersion, err := schema.ParseGroupVersion(list.GroupVersion)
		if err != nil {
			return nil, fmt.Errorf("discovery lists the group version %q: %w", list.GroupVersion, err)
		}
		for _, resource := range list.APIResources {
			if strings.Contains(resource.Name, "/") ||
				!slices.Contains(resource.Verbs, "list") || !slices.Contains(resource.Verbs, "patch") ||
				groupVersion.WithResource(resource.Name).GroupResource() == eventsOfEventsK8sIO {
				continue
			}
			resources = append(resources, Resource{
				GroupVersionResource: groupVersion.WithResource(resource.Name),
				Namespaced:           resource.Namespaced,
			})
		}
	}
	if discoveryErr != nil {
		return resources, fmt.Errorf("unable to discover the resources of some groups: %w", discoveryErr)
	}
	return resources, nil
}

func (o *objects) Names(ctx context.Context, resource Resource, continueToken string, limit int64) (NamesPage, error) {
	list, err := o.metadata.Resource(resource.GroupVersionResource).List(ctx, metav1.ListOptions{
		Limit:    limit,
		Continue: continueToken,
	})
	if err != nil {
		return NamesPage{}, err
	}
	page := NamesPage{Objects: make([]ObjectName, 0, len(list.Items)), Continue: list.Continue}
	for _, item := range list.Items {
		page.Objects = append(page.Objects, ObjectName{
			Namespace:       item.Namespace,
			Name:            item.Name,
			ResourceVersion: item.ResourceVersion,
		})
	}
	return page, nil
}

func (o *objects) Touch(ctx context.Context, resource Resource, namespace, name string) (Touched, error) {
	segments := []string{"/api", resource.Version}
	if resource.Group != "" {
		segments = []string{"/apis", resource.Group, resource.Version}
	}
	if namespace != "" {
		segments = append(segments, "namespaces", namespace)
	}
	segments = append(segments, resource.Resource, name)
	result := o.rest.Patch(types.MergePatchType).AbsPath(segments...).Body(emptyPatch).Do(ctx)
	body, err := result.Raw()
	if err != nil {
		// Error, unlike Raw, reads the Status in the answer, with the reason and the message of the API server.
		return Touched{}, result.Error()
	}
	var answer struct {
		Metadata struct {
			ResourceVersion string `json:"resourceVersion"`
		} `json:"metadata"`
	}
	if err := json.Unmarshal(body, &answer); err != nil {
		return Touched{}, fmt.Errorf("unable to read the answer to the update of %s %s: %w", resource.Resource, name, err)
	}
	return Touched{ResourceVersion: answer.Metadata.ResourceVersion, Size: len(body)}, nil
}

// Objects returns the Objects that are kept for the Secret, or builds them when the Secret is new or has changed
// since.
func (c *Cache) Objects(kubeconfig *corev1.Secret) (Objects, error) {
	key := client.ObjectKeyFromObject(kubeconfig)
	c.mu.Lock()
	defer c.mu.Unlock()
	if entry, ok := c.objects[key]; ok && entry.resourceVersion == kubeconfig.ResourceVersion {
		return entry.objects, nil
	}
	config, err := restConfig(kubeconfig)
	if err != nil {
		return nil, err
	}
	built, err := NewObjects(config)
	if err != nil {
		return nil, fmt.Errorf("unable to reach the objects of the workload cluster of the Secret %s: %w", key, err)
	}
	c.objects[key] = cachedObjects{resourceVersion: kubeconfig.ResourceVersion, objects: built}
	return built, nil
}
