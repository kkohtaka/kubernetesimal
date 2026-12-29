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

package finalizer

import (
	"context"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/log"

	"github.com/kkohtaka/kubernetesimal/controller/errors"
)

const (
	finalizerName = "kubernetesimal.kkohtaka.org/finalizer"
)

func HasFinalizer(o client.Object) bool {
	return controllerutil.ContainsFinalizer(o, finalizerName)
}

// SetFinalizer adds the finalizer of the operator to o, as patchFinalizers writes it.
func SetFinalizer(ctx context.Context, c client.Client, o client.Object) error {
	newO := o.DeepCopyObject().(client.Object)
	controllerutil.AddFinalizer(newO, finalizerName)
	return patchFinalizers(ctx, c, o, newO)
}

// UnsetFinalizer removes the finalizer of the operator from o, as patchFinalizers writes it.
func UnsetFinalizer(ctx context.Context, c client.Client, o client.Object) error {
	newO := o.DeepCopyObject().(client.Object)
	controllerutil.RemoveFinalizer(newO, finalizerName)
	return patchFinalizers(ctx, c, o, newO)
}

// patchFinalizers writes the finalizers of newO over those of o. A merge patch replaces the whole list, so it is sent
// only if the object is still the one that o was read as. Otherwise it would drop a finalizer that someone else added
// since. Such a conflict returns a RequeueError, which the next pass, with the object read again, does not meet.
func patchFinalizers(ctx context.Context, c client.Client, o, newO client.Object) error {
	err := c.Patch(ctx, newO, client.MergeFromWithOptions(o, client.MergeFromWithOptimisticLock{}))
	if apierrors.IsConflict(err) {
		return errors.NewRequeueError("waiting to read the object again, since it changed").
			Wrap(err).
			WithDelay(time.Second)
	}
	return err
}

// FinalizeSecret deletes the Secret of a name that owner controls, as FinalizeObject does.
func FinalizeSecret(
	ctx context.Context,
	client client.Client,
	owner metav1.Object,
	namespace, name string,
) error {
	ctx = log.IntoContext(ctx, log.FromContext(ctx).WithValues(
		"object", name,
		"resource", "corev1.Secret",
	))
	return FinalizeObject(ctx, client, owner, namespace, name, &corev1.Secret{})
}

// FinalizeObject deletes the object of a name with opts, such as a propagation policy, and returns a RequeueError until
// it is gone. An object that owner does not control is not the operator's (ETCD-104): it is left as it is, and counts
// as gone.
func FinalizeObject(
	ctx context.Context,
	c client.Client,
	owner metav1.Object,
	namespace, name string,
	obj client.Object,
	opts ...client.DeleteOption,
) error {
	logger := log.FromContext(ctx)

	key := types.NamespacedName{
		Namespace: namespace,
		Name:      name,
	}
	if err := c.Get(ctx, key, obj); err != nil {
		if apierrors.IsNotFound(err) {
			return nil
		}
		return err
	}
	if !metav1.IsControlledBy(obj, owner) {
		logger.Info("The object is not owned by the operator, and is left as it is.")
		return nil
	}
	if obj.GetDeletionTimestamp().IsZero() {
		if err := c.Delete(ctx, obj, opts...); err != nil {
			if apierrors.IsNotFound(err) {
				return nil
			}
			return err
		}
		logger.Info("The object has started to be deleted.")
	}
	return errors.NewRequeueError("waiting for an object deleted").WithDelay(5 * time.Second)
}
