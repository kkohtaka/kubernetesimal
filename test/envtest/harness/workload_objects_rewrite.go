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

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/kkohtaka/kubernetesimal/workloadclient"
)

const (
	// WorkloadRequestObjects is WorkloadCall.Request of asking for what a rewrite needs of the workload cluster.
	WorkloadRequestObjects = "Objects"
	// WorkloadRequestResources is WorkloadCall.Request of a discovery of the resources of a rewrite.
	WorkloadRequestResources = "Resources"
	// WorkloadRequestNames is WorkloadCall.Request of a list of the names of the objects of a resource.
	WorkloadRequestNames = "Names"
	// WorkloadRequestTouch is WorkloadCall.Request of an update that changes nothing, whose WorkloadCall.Object is
	// TouchedObjectName of the object.
	WorkloadRequestTouch = "Touch"
)

// TouchedObjectName is WorkloadCall.Object of an update that changes nothing: "<resource>.<group> <namespace>/<name>",
// or "<resource>.<group> <name>" for an object of no namespace, where the group is empty for the core group.
func TouchedObjectName(resource workloadclient.Resource, namespace, name string) string {
	object := resource.Resource + "." + resource.Group + " "
	if namespace != "" {
		object += namespace + "/"
	}
	return object + name
}

// Objects returns what a rewrite needs of the workload cluster of a served control plane, the second API server,
// and records every request that is made with it.
func (f *FakeWorkloadClusters) Objects(kubeconfig *corev1.Secret) (workloadclient.Objects, error) {
	return f.objects(kubeconfig, "")
}

func (f *FakeWorkloadClusters) objects(kubeconfig *corev1.Secret, caller string) (workloadclient.Objects, error) {
	controlPlane := controlPlaneOfSecret(client.ObjectKeyFromObject(kubeconfig))
	f.record(controlPlane, caller, WorkloadRequestObjects, "")
	if err := f.failing(); err != nil {
		return nil, err
	}
	f.mu.Lock()
	served := f.served[controlPlane]
	f.mu.Unlock()
	if !served {
		return nil, errNoWorkloadCluster
	}
	objects, err := workloadclient.NewObjects(f.start())
	if err != nil {
		return nil, err
	}
	return recordingObjects{f: f, controlPlane: controlPlane, caller: caller, objects: objects}, nil
}

// recordingObjects records the requests of a rewrite that are made to the workload cluster of a control plane.
type recordingObjects struct {
	f            *FakeWorkloadClusters
	controlPlane types.NamespacedName
	caller       string
	objects      workloadclient.Objects
}

func (o recordingObjects) Resources(ctx context.Context) ([]workloadclient.Resource, error) {
	o.f.record(o.controlPlane, o.caller, WorkloadRequestResources, "")
	return o.objects.Resources(ctx)
}

func (o recordingObjects) Names(
	ctx context.Context,
	resource workloadclient.Resource,
	continueToken string,
	limit int64,
) (workloadclient.NamesPage, error) {
	o.f.record(o.controlPlane, o.caller, WorkloadRequestNames, "")
	return o.objects.Names(ctx, resource, continueToken, limit)
}

func (o recordingObjects) Touch(
	ctx context.Context,
	resource workloadclient.Resource,
	namespace, name string,
) (workloadclient.Touched, error) {
	o.f.record(o.controlPlane, o.caller, WorkloadRequestTouch, TouchedObjectName(resource, namespace, name))
	return o.objects.Touch(ctx, resource, namespace, name)
}
