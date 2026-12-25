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

package nodepool

import (
	"context"
	"fmt"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
)

// PoolLabel is the key of the label that names the NodePool object of the internal objects of a node pool.
const PoolLabel = "kubernetesimal.kkohtaka.org/node-pool"

// ControlPlaneState is what the operator knows of the control plane of a node pool, in the terms of the
// specification of node pools.
type ControlPlaneState int

const (
	// ControlPlaneNotFound means that the ControlPlane object does not exist, or is being deleted.
	ControlPlaneNotFound ControlPlaneState = iota
	// ControlPlaneNotAvailable means that the ControlPlane object exists and its condition Available is not True.
	ControlPlaneNotAvailable
	// ControlPlaneAvailable means that the control plane is available.
	ControlPlaneAvailable
)

// GetControlPlane reads the ControlPlane object of a name in a namespace, and says whether it is available. The object
// is nil when it does not exist.
func GetControlPlane(
	ctx context.Context,
	c client.Reader,
	namespace, name string,
) (*kubernetesimalv1alpha1.ControlPlane, ControlPlaneState, error) {
	var cp kubernetesimalv1alpha1.ControlPlane
	if err := c.Get(ctx, client.ObjectKey{Namespace: namespace, Name: name}, &cp); err != nil {
		if apierrors.IsNotFound(err) {
			return nil, ControlPlaneNotFound, nil
		}
		return nil, ControlPlaneNotFound, fmt.Errorf("unable to get the ControlPlane %s/%s: %w", namespace, name, err)
	}
	return &cp, controlPlaneStateOf(&cp), nil
}
