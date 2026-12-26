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

package k8s

import (
	"context"
	"errors"
	"fmt"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	k8s_object "github.com/kkohtaka/kubernetesimal/k8s/object"
)

// WithDisk makes the PersistentVolumeClaim one for a disk of a single virtual machine: of the access mode
// ReadWriteOnce and the volume mode Filesystem, with a request of size, and of the storage class storageClassName, or
// without storageClassName when it is nil, so that the default storage class of the cluster applies.
func WithDisk(size resource.Quantity, storageClassName *string) k8s_object.ObjectOption {
	return func(o runtime.Object) error {
		claim, ok := o.(*corev1.PersistentVolumeClaim)
		if !ok {
			return errors.New("not a instance of PersistentVolumeClaim")
		}
		filesystem := corev1.PersistentVolumeFilesystem
		claim.Spec.AccessModes = []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce}
		claim.Spec.VolumeMode = &filesystem
		claim.Spec.Resources.Requests = corev1.ResourceList{corev1.ResourceStorage: size}
		if storageClassName != nil {
			name := *storageClassName
			claim.Spec.StorageClassName = &name
		}
		return nil
	}
}

// CreateOnlyIfNotExist creates a PersistentVolumeClaim unless one of its name exists, and never updates one. It
// returns one that exists only when owner controls it, and a NotOwnedError otherwise.
func CreateOnlyIfNotExist(
	ctx context.Context,
	owner metav1.Object,
	c client.Client,
	name, namespace string,
	opts ...k8s_object.ObjectOption,
) (*corev1.PersistentVolumeClaim, error) {
	var claim corev1.PersistentVolumeClaim
	if err := c.Get(ctx, client.ObjectKey{Namespace: namespace, Name: name}, &claim); err == nil {
		if err := k8s_object.CheckOwned("PersistentVolumeClaim", &claim, owner); err != nil {
			return nil, err
		}
		return &claim, nil
	} else if !apierrors.IsNotFound(err) {
		return nil, fmt.Errorf("unable to get PersistentVolumeClaim %s/%s: %w", namespace, name, err)
	}

	claim = corev1.PersistentVolumeClaim{}
	claim.Name = name
	claim.Namespace = namespace
	for _, fn := range opts {
		if err := fn(&claim); err != nil {
			return nil, err
		}
	}
	if err := c.Create(ctx, &claim); err != nil {
		if apierrors.IsAlreadyExists(err) {
			if err := c.Get(ctx, client.ObjectKeyFromObject(&claim), &claim); err != nil {
				return nil, err
			}
			if err := k8s_object.CheckOwned("PersistentVolumeClaim", &claim, owner); err != nil {
				return nil, err
			}
			return &claim, nil
		}
		return nil, fmt.Errorf("unable to create PersistentVolumeClaim %s: %w",
			k8s_object.ObjectName(&claim.ObjectMeta), err)
	}
	log.FromContext(ctx).Info("PersistentVolumeClaim was created", "namespace", claim.Namespace, "name", claim.Name)
	return &claim, nil
}
