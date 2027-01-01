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
	"errors"
	"fmt"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	// kubeconfigKey is the key of the Secret that holds the administrator's kubeconfig.
	kubeconfigKey = "value"
	// requestTimeout is how long a request to a workload cluster may take, so that one that does not answer does not
	// hold up the operator. It is the timeout of the other requests of the operator to an API server.
	requestTimeout = 5 * time.Second
)

// cached is a client of a workload cluster, with the resourceVersion of the Secret that it was built from.
type cached struct {
	resourceVersion string
	client          client.Client
}

// Cache builds clients of workload clusters from Secrets with the administrator's kubeconfig, and keeps one for each
// Secret until the Secret changes, such as when the operator renews the administrator's certificate.
type Cache struct {
	scheme *runtime.Scheme

	mu      sync.Mutex
	clients map[types.NamespacedName]cached
	objects map[types.NamespacedName]cachedObjects
}

var _ Interface = (*Cache)(nil)

// New returns a Cache whose clients know the kinds of Kubernetes itself, which is all that a workload cluster
// serves.
func New() *Cache {
	scheme := runtime.NewScheme()
	// Adding the kinds of client-go to a new scheme does not fail.
	_ = clientgoscheme.AddToScheme(scheme)
	return &Cache{
		scheme:  scheme,
		clients: map[types.NamespacedName]cached{},
		objects: map[types.NamespacedName]cachedObjects{},
	}
}

// Client returns the client that is kept for the Secret, or builds one when the Secret is new or has changed since.
func (c *Cache) Client(kubeconfig *corev1.Secret) (client.Client, error) {
	key := client.ObjectKeyFromObject(kubeconfig)
	c.mu.Lock()
	defer c.mu.Unlock()
	if entry, ok := c.clients[key]; ok && entry.resourceVersion == kubeconfig.ResourceVersion {
		return entry.client, nil
	}
	config, err := restConfig(kubeconfig)
	if err != nil {
		return nil, err
	}
	built, err := client.New(config, client.Options{Scheme: c.scheme})
	if err != nil {
		return nil, fmt.Errorf("unable to build a client from the kubeconfig of the Secret %s: %w", key, err)
	}
	c.clients[key] = cached{resourceVersion: kubeconfig.ResourceVersion, client: built}
	return built, nil
}

// restConfig returns the configuration of the kubeconfig of a Secret, with the timeout of a request.
func restConfig(kubeconfig *corev1.Secret) (*rest.Config, error) {
	key := client.ObjectKeyFromObject(kubeconfig)
	data, ok := kubeconfig.Data[kubeconfigKey]
	if !ok {
		return nil, errors.New("the Secret " + key.String() + " has no key " + kubeconfigKey)
	}
	config, err := clientcmd.RESTConfigFromKubeConfig(data)
	if err != nil {
		return nil, fmt.Errorf("unable to read the kubeconfig of the Secret %s: %w", key, err)
	}
	config.Timeout = requestTimeout
	return config, nil
}

// Forget drops the client and the Objects that are kept for a Secret.
func (c *Cache) Forget(secret types.NamespacedName) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.clients, secret)
	delete(c.objects, secret)
}
