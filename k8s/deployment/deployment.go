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

// Package deployment holds the helpers of the operator for Deployments.
package deployment

import (
	"context"
	"fmt"

	appsv1 "k8s.io/api/apps/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	appsv1ac "k8s.io/client-go/applyconfigurations/apps/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	k8s_object "github.com/kkohtaka/kubernetesimal/k8s/object"
)

// Get returns the Deployment of a namespace with a name, or nil when there is none. A Deployment that exists and that
// owner does not control is returned as a k8s_object.NotOwnedError.
func Get(ctx context.Context, c client.Client, owner metav1.Object, name, namespace string) (*appsv1.Deployment, error) {
	var deployment appsv1.Deployment
	if err := c.Get(ctx, types.NamespacedName{Namespace: namespace, Name: name}, &deployment); err != nil {
		if apierrors.IsNotFound(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("unable to get the Deployment %s/%s: %w", namespace, name, err)
	}
	if err := k8s_object.CheckOwned("Deployment", &deployment, owner); err != nil {
		return nil, err
	}
	return &deployment, nil
}

// Apply writes the fields of a Deployment that desired holds with a server-side apply under a field manager, and takes
// them over from any other manager. A Deployment that exists and that owner does not control is left as it is and
// returned as a k8s_object.NotOwnedError.
func Apply(
	ctx context.Context,
	c client.Client,
	owner metav1.Object,
	desired *appsv1ac.DeploymentApplyConfiguration,
	fieldManager string,
) error {
	if desired.ObjectMetaApplyConfiguration == nil || desired.Name == nil || desired.Namespace == nil {
		return fmt.Errorf("the Deployment to apply has no name or no namespace")
	}
	if _, err := Get(ctx, c, owner, *desired.Name, *desired.Namespace); err != nil {
		return err
	}
	if err := c.Apply(ctx, desired, client.FieldOwner(fieldManager), client.ForceOwnership); err != nil {
		return fmt.Errorf("unable to apply the Deployment %s/%s: %w", *desired.Namespace, *desired.Name, err)
	}
	return nil
}
