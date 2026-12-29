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

package cluster

import (
	"context"
	"errors"
	"fmt"
	"strings"

	apiequality "k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/apiutil"
	"sigs.k8s.io/controller-runtime/pkg/log"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	controllererrors "github.com/kkohtaka/kubernetesimal/controller/errors"
)

// A child that exists and is owned is written in one of two ways (CLUSTER-030, CLUSTER-040), and only when it differs
// from the table of CLUSTER-021, so that a round that finds nothing to change writes nothing (CLUSTER-031):
//
//   - A server-side apply of the fields of CLUSTER-021 and nothing else, forcing ownership. Every other field of the
//     child, such as spec.controlPlaneEndpoint of a ControlPlane object, its metadata, and its status, stays as it is
//     (CLUSTER-041).
//   - One JSON merge patch, when the spec of a child has a field that the table does not give it, at any depth of its
//     nested objects: a field that CLUSTER-021 says is absent, such as spec.dataDisk of an Etcd object, or another
//     member of a union, such as spec.bootImage.persistentVolumeClaim where the table gives
//     spec.bootImage.containerDisk. Server-side
//     apply does not remove a field that another manager owns, such as one that a user set or that the Create of the
//     child set. The patch sets the other fields of CLUSTER-021 in the same request, because a child needs exactly one
//     member of a union.
//
// Both carry what was read of the child, so that an object that was replaced since is never written: the apply its
// UID, the merge patch its resourceVersion.

// writeMethod is how a child that was read has to be written to match the table of CLUSTER-021.
type writeMethod int

const (
	// writeNone is a child that matches the table.
	writeNone writeMethod = iota
	// writeApply is a child that differs in fields that a server-side apply can set.
	writeApply
	// writeMergePatch is a child with a field that has to be absent.
	writeMergePatch
)

// specOf returns the spec of a child as the table of CLUSTER-021 covers it: the spec of a ControlPlane object without
// spec.controlPlaneEndpoint, which the controller of control planes writes (CLUSTER-041), and the whole spec of an
// Etcd and a NodePool object.
func specOf(obj client.Object) any {
	switch obj := obj.(type) {
	case *kubernetesimalv1alpha1.Etcd:
		return obj.Spec
	case *kubernetesimalv1alpha1.ControlPlane:
		spec := *obj.Spec.DeepCopy()
		spec.ControlPlaneEndpoint = nil
		return spec
	case *kubernetesimalv1alpha1.NodePool:
		return obj.Spec
	}
	panic(fmt.Sprintf("not a child of a Cluster object: %T", obj))
}

// withSpecOf returns a copy of the existing child whose spec is the one of the desired child, and keeps
// spec.controlPlaneEndpoint of a ControlPlane object.
func withSpecOf(existing, desired client.Object) client.Object {
	switch existing := existing.(type) {
	case *kubernetesimalv1alpha1.Etcd:
		modified := existing.DeepCopy()
		modified.Spec = *desired.(*kubernetesimalv1alpha1.Etcd).Spec.DeepCopy()
		return modified
	case *kubernetesimalv1alpha1.ControlPlane:
		modified := existing.DeepCopy()
		modified.Spec = *desired.(*kubernetesimalv1alpha1.ControlPlane).Spec.DeepCopy()
		modified.Spec.ControlPlaneEndpoint = existing.Spec.ControlPlaneEndpoint
		return modified
	case *kubernetesimalv1alpha1.NodePool:
		modified := existing.DeepCopy()
		modified.Spec = *desired.(*kubernetesimalv1alpha1.NodePool).Spec.DeepCopy()
		return modified
	}
	panic(fmt.Sprintf("not a child of a Cluster object: %T", existing))
}

// hasExtraField says whether have, a spec as JSON, has a field at any depth of its nested objects that want does not
// have. It does not look into lists, because the specs of the children of a Cluster object have none.
func hasExtraField(have, want map[string]any) bool {
	for key, value := range have {
		wanted, ok := want[key]
		if !ok {
			return true
		}
		haveMap, isMap := value.(map[string]any)
		wantMap, wantIsMap := wanted.(map[string]any)
		if isMap && wantIsMap && hasExtraField(haveMap, wantMap) {
			return true
		}
	}
	return false
}

// methodFor returns how the existing child has to be written to become the desired one, which a builder of
// children.go returned.
func methodFor(existing, desired client.Object) (writeMethod, error) {
	have, want := specOf(existing), specOf(desired)
	if apiequality.Semantic.DeepEqual(have, want) {
		return writeNone, nil
	}
	haveJSON, err := runtime.DefaultUnstructuredConverter.ToUnstructured(&have)
	if err != nil {
		return writeNone, err
	}
	wantJSON, err := runtime.DefaultUnstructuredConverter.ToUnstructured(&want)
	if err != nil {
		return writeNone, err
	}
	if hasExtraField(haveJSON, wantJSON) {
		return writeMergePatch, nil
	}
	return writeApply, nil
}

// update writes an existing child that the Cluster object owns, if it differs from the desired one. A child that was
// replaced or changed since it was read is not written, and the round is requeued. A write that the API server
// rejects is returned as a *rejectedError (CLUSTER-133).
func (r *Reconciler) update(ctx context.Context, e *expected) error {
	method, err := methodFor(e.existing, e.object)
	if err != nil {
		return fmt.Errorf("unable to compare the %s %s: %w", e.kind, e.object.GetName(), err)
	}
	if method == writeNone {
		return nil
	}
	err = r.send(ownerOf(e.existing), operationUpdate, e.kind, e.object.GetName(),
		operationUpdate+" "+string(e.existing.GetUID()), hashOf(specOf(e.object)), e.existing.GetGeneration(),
		func() error {
			if method == writeApply {
				return r.apply(ctx, e)
			}
			return r.mergePatch(ctx, e)
		})
	if err != nil {
		var rejection *rejectedError
		if errors.As(err, &rejection) {
			return err
		}
		if apierrors.IsConflict(err) || isUIDMismatch(err) {
			return controllererrors.NewRequeueError(
				fmt.Sprintf("the %s %s changed or was replaced since it was read", e.kind, e.object.GetName()))
		}
		if apierrors.IsNotFound(err) {
			return controllererrors.NewRequeueError(
				fmt.Sprintf("the %s %s is gone since it was read", e.kind, e.object.GetName()))
		}
		return fmt.Errorf("unable to update the %s %s: %w", e.kind, e.object.GetName(), err)
	}
	log.FromContext(ctx).Info("Updated a child of the Cluster object.", "kind", e.kind, "name", e.object.GetName())
	return nil
}

// apply applies the fields of CLUSTER-021 of a child with the UID of the object that was read. The API server refuses
// the apply when the object of the name has another UID, with Invalid, or is gone, with Conflict, so that the apply
// never writes into or creates an object that the controller has not read.
func (r *Reconciler) apply(ctx context.Context, e *expected) error {
	gvk, err := apiutil.GVKForObject(e.object, r.Scheme)
	if err != nil {
		return err
	}
	desired, err := runtime.DefaultUnstructuredConverter.ToUnstructured(e.object)
	if err != nil {
		return err
	}
	u := &unstructured.Unstructured{Object: map[string]any{"spec": desired["spec"]}}
	u.SetGroupVersionKind(gvk)
	u.SetNamespace(e.object.GetNamespace())
	u.SetName(e.object.GetName())
	u.SetUID(e.existing.GetUID())
	return r.Apply(ctx, client.ApplyConfigurationFromUnstructured(u),
		client.FieldOwner(ReconcilerFieldManager), client.ForceOwnership)
}

// mergePatch sends one JSON merge patch that sets the fields of CLUSTER-021 of a child and removes every other field
// of its spec, but spec.controlPlaneEndpoint of a ControlPlane object, with the resourceVersion of the object that was
// read.
func (r *Reconciler) mergePatch(ctx context.Context, e *expected) error {
	return r.Patch(ctx, withSpecOf(e.existing, e.object),
		client.MergeFromWithOptions(e.existing, client.MergeFromWithOptimisticLock{}),
		client.FieldOwner(ReconcilerFieldManager))
}

// isUIDMismatch says whether an apply was refused because the object of the name has another UID than the one the
// apply carries: the object was deleted and created again since it was read.
func isUIDMismatch(err error) bool {
	if !apierrors.IsInvalid(err) {
		return false
	}
	var status apierrors.APIStatus
	if !errors.As(err, &status) {
		return false
	}
	details := status.Status().Details
	if details == nil {
		return false
	}
	for _, cause := range details.Causes {
		if strings.HasSuffix(cause.Field, "metadata.uid") {
			return true
		}
	}
	return false
}
