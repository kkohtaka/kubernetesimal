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

package harness

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/watch"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/apiutil"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/envtest"

	"github.com/kkohtaka/kubernetesimal/workloadclient"
)

// adminKubeconfigSuffix is the suffix of the name of the Secret with the administrator's kubeconfig of a control
// plane.
const adminKubeconfigSuffix = "-kubeconfig"

// WorkloadServiceCIDR is the network of Services of the second API server, which the API server of a real workload
// cluster is given as spec.network.serviceCIDR, so that the operator can write the Service of cluster DNS at its
// address.
const WorkloadServiceCIDR = "10.112.16.0/20"

// WorkerNodeCaller is WorkloadCall.Caller of the calls of the controller of WorkerNode objects.
const WorkerNodeCaller = "workernode"

// errNoWorkloadCluster is what the fake answers for a control plane whose workload cluster a test does not serve.
var errNoWorkloadCluster = errors.New("the fake has no workload cluster for this control plane")

// WorkloadCall is one call that the operator made for the workload cluster of a control plane: a client that it asked
// for, or a request that it made with one. At is when it was made.
type WorkloadCall struct {
	// ControlPlane is the namespace and the name of the ControlPlane object.
	ControlPlane types.NamespacedName
	// Caller names the controller that made the call, as As was given it, or is "" for a controller that was given
	// FakeWorkloadClusters itself.
	Caller string
	// Request is the method of the client, such as Apply or Get, or "" for asking for a client.
	Request string
	// Object is the object of a request that writes, as "<kind> <namespace>/<name>", or "<kind> <name>" for an object
	// of no namespace. It is "" for any other call.
	Object string
	At     time.Time
}

// FakeWorkloadClusters stands in for the workload clusters of the control planes, which envtest does not run. The
// workload cluster of a control plane that a test serves is a second API server of envtest, apart from the one that
// plays the management cluster, so that what the operator writes there can be told from what it writes into the
// management cluster. The second API server is started the first time a test asks for it, and every served control
// plane shares it. A control plane that no test serves gets no client.
//
// The fake records every client that the operator asks for and every request that it makes with one.
type FakeWorkloadClusters struct {
	mu      sync.Mutex
	served  map[types.NamespacedName]bool
	failure error
	calls   []WorkloadCall

	startOnce sync.Once
	env       *envtest.Environment
	config    *rest.Config
	admin     client.Client
}

var _ workloadclient.Interface = (*FakeWorkloadClusters)(nil)

func newFakeWorkloadClusters() *FakeWorkloadClusters {
	return &FakeWorkloadClusters{served: map[types.NamespacedName]bool{}}
}

// controlPlaneOfSecret returns the ControlPlane object that a Secret with the administrator's kubeconfig belongs to.
func controlPlaneOfSecret(secret types.NamespacedName) types.NamespacedName {
	return types.NamespacedName{
		Namespace: secret.Namespace,
		Name:      strings.TrimSuffix(secret.Name, adminKubeconfigSuffix),
	}
}

func (f *FakeWorkloadClusters) record(controlPlane types.NamespacedName, caller, request, object string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, WorkloadCall{
		ControlPlane: controlPlane,
		Caller:       caller,
		Request:      request,
		Object:       object,
		At:           time.Now(),
	})
}

// callerView is FakeWorkloadClusters for one controller, whose calls it records under the name of that controller.
type callerView struct {
	f      *FakeWorkloadClusters
	caller string
}

var _ workloadclient.Interface = callerView{}

func (v callerView) Client(kubeconfig *corev1.Secret) (client.Client, error) {
	return v.f.client(kubeconfig, v.caller)
}

func (v callerView) Forget(types.NamespacedName) {}

func (v callerView) Objects(kubeconfig *corev1.Secret) (workloadclient.Objects, error) {
	return v.f.objects(kubeconfig, v.caller)
}

// As returns the workload clusters for one controller, so that the calls that it makes are told from those of other
// controllers by WorkloadCall.Caller.
func (f *FakeWorkloadClusters) As(caller string) workloadclient.Interface {
	return callerView{f: f, caller: caller}
}

// WorkloadObjectName returns how a WorkloadCall names an object of a kind, a namespace, and a name.
func WorkloadObjectName(kind, namespace, name string) string {
	if namespace == "" {
		return kind + " " + name
	}
	return kind + " " + namespace + "/" + name
}

// objectName returns how a WorkloadCall names an object.
func objectName(obj client.Object) string {
	gvk, err := apiutil.GVKForObject(obj, workloadScheme())
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	return WorkloadObjectName(gvk.Kind, obj.GetNamespace(), obj.GetName())
}

// applyConfigurationName returns how a WorkloadCall names the object of an apply configuration.
func applyConfigurationName(obj runtime.ApplyConfiguration) string {
	raw, err := json.Marshal(obj)
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	var object struct {
		Kind     string `json:"kind"`
		Metadata struct {
			Namespace string `json:"namespace"`
			Name      string `json:"name"`
		} `json:"metadata"`
	}
	gomega.Expect(json.Unmarshal(raw, &object)).To(gomega.Succeed())
	return WorkloadObjectName(object.Kind, object.Metadata.Namespace, object.Metadata.Name)
}

// Client returns a client of the second API server for a control plane that a test serves. It fails while a test
// makes every call fail, and for a control plane that no test serves.
func (f *FakeWorkloadClusters) Client(kubeconfig *corev1.Secret) (client.Client, error) {
	return f.client(kubeconfig, "")
}

// client returns a client of the second API server for a control plane, whose calls are recorded under a caller.
func (f *FakeWorkloadClusters) client(kubeconfig *corev1.Secret, caller string) (client.Client, error) {
	controlPlane := controlPlaneOfSecret(client.ObjectKeyFromObject(kubeconfig))
	f.record(controlPlane, caller, "", "")
	if err := f.failing(); err != nil {
		return nil, err
	}
	f.mu.Lock()
	served := f.served[controlPlane]
	f.mu.Unlock()
	if !served {
		return nil, errNoWorkloadCluster
	}
	c, err := client.NewWithWatch(f.start(), client.Options{Scheme: workloadScheme()})
	if err != nil {
		return nil, err
	}
	return interceptor.NewClient(c, f.recordingFuncs(controlPlane, caller)), nil
}

// Forget records nothing: it makes no request.
func (f *FakeWorkloadClusters) Forget(types.NamespacedName) {}

// failing returns the error that every call fails with, or nil.
func (f *FakeWorkloadClusters) failing() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.failure
}

// recordingFuncs records every request of a client for a control plane, and fails it while a test makes every call
// fail. It also fails every request once the control plane is no longer served, so that a pass of an earlier test
// that still holds a client writes nothing into the workload cluster of a later test.
func (f *FakeWorkloadClusters) recordingFuncs(controlPlane types.NamespacedName, caller string) interceptor.Funcs {
	before := func(request, object string) error {
		f.record(controlPlane, caller, request, object)
		if err := f.failing(); err != nil {
			return err
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		if !f.served[controlPlane] {
			return errNoWorkloadCluster
		}
		return nil
	}
	return interceptor.Funcs{
		Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object,
			opts ...client.GetOption) error {
			if err := before("Get", ""); err != nil {
				return err
			}
			return c.Get(ctx, key, obj, opts...)
		},
		List: func(ctx context.Context, c client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
			if err := before("List", ""); err != nil {
				return err
			}
			return c.List(ctx, list, opts...)
		},
		Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
			if err := before("Create", objectName(obj)); err != nil {
				return err
			}
			return c.Create(ctx, obj, opts...)
		},
		Delete: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
			if err := before("Delete", objectName(obj)); err != nil {
				return err
			}
			return c.Delete(ctx, obj, opts...)
		},
		DeleteAllOf: func(ctx context.Context, c client.WithWatch, obj client.Object,
			opts ...client.DeleteAllOfOption) error {
			if err := before("DeleteAllOf", ""); err != nil {
				return err
			}
			return c.DeleteAllOf(ctx, obj, opts...)
		},
		Update: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
			if err := before("Update", objectName(obj)); err != nil {
				return err
			}
			return c.Update(ctx, obj, opts...)
		},
		Patch: func(ctx context.Context, c client.WithWatch, obj client.Object, patch client.Patch,
			opts ...client.PatchOption) error {
			if err := before("Patch", objectName(obj)); err != nil {
				return err
			}
			return c.Patch(ctx, obj, patch, opts...)
		},
		Apply: func(ctx context.Context, c client.WithWatch, obj runtime.ApplyConfiguration,
			opts ...client.ApplyOption) error {
			if err := before("Apply", applyConfigurationName(obj)); err != nil {
				return err
			}
			return c.Apply(ctx, obj, opts...)
		},
		SubResourceCreate: func(ctx context.Context, c client.Client, subResourceName string, obj client.Object,
			subResource client.Object, opts ...client.SubResourceCreateOption) error {
			if err := before("SubResourceCreate", objectName(obj)+" "+subResourceName); err != nil {
				return err
			}
			return c.SubResource(subResourceName).Create(ctx, obj, subResource, opts...)
		},
		SubResourceUpdate: func(ctx context.Context, c client.Client, subResourceName string, obj client.Object,
			opts ...client.SubResourceUpdateOption) error {
			if err := before("SubResourceUpdate", objectName(obj)+" "+subResourceName); err != nil {
				return err
			}
			return c.SubResource(subResourceName).Update(ctx, obj, opts...)
		},
		SubResourcePatch: func(ctx context.Context, c client.Client, subResourceName string, obj client.Object,
			patch client.Patch, opts ...client.SubResourcePatchOption) error {
			if err := before("SubResourcePatch", objectName(obj)+" "+subResourceName); err != nil {
				return err
			}
			return c.SubResource(subResourceName).Patch(ctx, obj, patch, opts...)
		},
		SubResourceApply: func(ctx context.Context, c client.Client, subResourceName string,
			obj runtime.ApplyConfiguration, opts ...client.SubResourceApplyOption) error {
			if err := before("SubResourceApply", applyConfigurationName(obj)+" "+subResourceName); err != nil {
				return err
			}
			return c.SubResource(subResourceName).Apply(ctx, obj, opts...)
		},
		Watch: func(ctx context.Context, c client.WithWatch, list client.ObjectList,
			opts ...client.ListOption) (watch.Interface, error) {
			if err := before("Watch", ""); err != nil {
				return nil, err
			}
			return c.Watch(ctx, list, opts...)
		},
	}
}

// workloadScheme returns the scheme of the kinds of Kubernetes itself, which is all that a workload cluster serves.
func workloadScheme() *runtime.Scheme {
	scheme := runtime.NewScheme()
	gomega.Expect(clientgoscheme.AddToScheme(scheme)).To(gomega.Succeed())
	return scheme
}

// start starts the second API server unless it runs, and returns the configuration of its administrator.
func (f *FakeWorkloadClusters) start() *rest.Config {
	f.startOnce.Do(func() {
		f.env = &envtest.Environment{}
		f.env.ControlPlane.GetAPIServer().Configure().Set("service-cluster-ip-range", WorkloadServiceCIDR)
		config, err := f.env.Start()
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		f.config = config
		f.admin, err = client.New(config, client.Options{Scheme: workloadScheme()})
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
	})
	return f.config
}

// stop stops the second API server if it was started.
func (f *FakeWorkloadClusters) stop() {
	if f.env != nil && f.config != nil {
		gomega.Expect(f.env.Stop()).To(gomega.Succeed())
	}
}

// Serve makes the second API server the workload cluster of a ControlPlane object, and starts it unless it runs.
func (f *FakeWorkloadClusters) Serve(namespace, name string) {
	f.start()
	f.mu.Lock()
	defer f.mu.Unlock()
	f.served[types.NamespacedName{Namespace: namespace, Name: name}] = true
}

// Fail makes every call fail with err from now on, or no call when err is nil.
func (f *FakeWorkloadClusters) Fail(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failure = err
}

// Admin returns a client of the second API server with the credentials of its administrator, for the tests to read
// and change the workload cluster. It starts the second API server unless it runs.
func (f *FakeWorkloadClusters) Admin() client.Client {
	f.start()
	return f.admin
}

// Config returns the configuration of the administrator of the second API server. It starts the second API server
// unless it runs.
func (f *FakeWorkloadClusters) Config() *rest.Config {
	return rest.CopyConfig(f.start())
}

// CallsFor returns the calls that the operator made for the workload cluster of a ControlPlane object, in the order
// they were made.
func (f *FakeWorkloadClusters) CallsFor(namespace, name string) []WorkloadCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	controlPlane := types.NamespacedName{Namespace: namespace, Name: name}
	var calls []WorkloadCall
	for _, call := range f.calls {
		if call.ControlPlane == controlPlane {
			calls = append(calls, call)
		}
	}
	return calls
}

// reset makes the fake serve no control plane and fail no call. It keeps what it recorded, and the second API server
// with what is in it.
func (f *FakeWorkloadClusters) reset() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.served = map[types.NamespacedName]bool{}
	f.failure = nil
}
