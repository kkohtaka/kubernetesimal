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
	"errors"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/rest"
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

var errNotImplemented = errors.New("not implemented")

// NewObjects returns the Objects of the workload cluster that a configuration reaches.
func NewObjects(config *rest.Config) (Objects, error) {
	return nil, errNotImplemented
}

// Objects returns the Objects that are kept for the Secret, or builds them when the Secret is new or has changed
// since.
func (c *Cache) Objects(kubeconfig *corev1.Secret) (Objects, error) {
	return nil, errNotImplemented
}
