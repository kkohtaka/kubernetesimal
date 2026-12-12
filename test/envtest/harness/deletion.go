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
	"fmt"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	kubevirtv1 "kubevirt.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
)

// VirtualMachines returns the VirtualMachineInstance objects of a namespace.
func VirtualMachines(ctx context.Context, namespace string) ([]kubevirtv1.VirtualMachineInstance, error) {
	var vmis kubevirtv1.VirtualMachineInstanceList
	if err := K8sClient.List(ctx, &vmis, client.InNamespace(namespace)); err != nil {
		return nil, err
	}
	return vmis.Items, nil
}

// EtcdExists reports whether an Etcd object is still in the API server.
func EtcdExists(ctx context.Context, e *kubernetesimalv1alpha1.Etcd) (bool, error) {
	var current kubernetesimalv1alpha1.Etcd
	err := K8sClient.Get(ctx, client.ObjectKeyFromObject(e), &current)
	if apierrors.IsNotFound(err) {
		return false, nil
	}
	return err == nil, err
}

// GoneAfterTheMachines waits until an Etcd object is gone. It returns an error when the object is not gone in time,
// or when it was gone while a virtual machine of its namespace was still there.
func GoneAfterTheMachines(ctx context.Context, e *kubernetesimalv1alpha1.Etcd, within time.Duration) error {
	deadline := time.Now().Add(within)
	for {
		// The object is looked at first: a machine that is still there after the object was gone shows that the
		// object went first. Counted the other way round, the operator could delete a machine in between.
		exists, err := EtcdExists(ctx, e)
		if err != nil {
			return err
		}
		vmis, err := VirtualMachines(ctx, e.Namespace)
		if err != nil {
			return err
		}
		if !exists {
			if len(vmis) > 0 {
				return fmt.Errorf("the Etcd object was gone while %d virtual machines were still there", len(vmis))
			}
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("the Etcd object is still there %s after it was deleted, with %d virtual machines",
				within, len(vmis))
		}
		time.Sleep(Interval)
	}
}

// BuildThreeMembers creates an Etcd object of three members and waits until they are all ready.
func BuildThreeMembers(ctx context.Context, namespace string) *kubernetesimalv1alpha1.Etcd {
	e, m := NewEtcdWithModel(ctx, namespace, WithReplicas(3))
	m.Drive(AnyMember, SettledAt(ctx, m, e, 3, "3.5.1"))
	return e
}
