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

// Package workernodedeployment creates and updates WorkerNodeDeployment objects.
package workernodedeployment

import (
	"context"
	"errors"
	"fmt"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/log"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	k8s_object "github.com/kkohtaka/kubernetesimal/k8s/object"
)

// WithReplicas sets spec.replicas of a WorkerNodeDeployment.
func WithReplicas(replicas int32) k8s_object.ObjectOption {
	return func(o runtime.Object) error {
		deployment, ok := o.(*kubernetesimalv1alpha1.WorkerNodeDeployment)
		if !ok {
			return errors.New("not an instance of WorkerNodeDeployment")
		}
		deployment.Spec.Replicas = &replicas
		return nil
	}
}

// WithTemplate sets spec.template of a WorkerNodeDeployment.
func WithTemplate(template *kubernetesimalv1alpha1.WorkerNodeTemplateSpec) k8s_object.ObjectOption {
	return func(o runtime.Object) error {
		deployment, ok := o.(*kubernetesimalv1alpha1.WorkerNodeDeployment)
		if !ok {
			return errors.New("not an instance of WorkerNodeDeployment")
		}
		template.DeepCopyInto(&deployment.Spec.Template)
		return nil
	}
}

// WithRevisionHistoryLimit sets spec.revisionHistoryLimit of a WorkerNodeDeployment.
func WithRevisionHistoryLimit(limit int32) k8s_object.ObjectOption {
	return func(o runtime.Object) error {
		deployment, ok := o.(*kubernetesimalv1alpha1.WorkerNodeDeployment)
		if !ok {
			return errors.New("not an instance of WorkerNodeDeployment")
		}
		deployment.Spec.RevisionHistoryLimit = &limit
		return nil
	}
}

// WithPaused sets spec.paused of a WorkerNodeDeployment.
func WithPaused(paused bool) k8s_object.ObjectOption {
	return func(o runtime.Object) error {
		deployment, ok := o.(*kubernetesimalv1alpha1.WorkerNodeDeployment)
		if !ok {
			return errors.New("not an instance of WorkerNodeDeployment")
		}
		deployment.Spec.Paused = paused
		return nil
	}
}

// Reconcile creates a WorkerNodeDeployment, or updates the one that exists with the options. One that exists is
// changed only when owner controls it; otherwise it returns a NotOwnedError.
func Reconcile(
	ctx context.Context,
	owner metav1.Object,
	c client.Client,
	name, namespace string,
	opts ...k8s_object.ObjectOption,
) (controllerutil.OperationResult, *kubernetesimalv1alpha1.WorkerNodeDeployment, error) {
	var deployment kubernetesimalv1alpha1.WorkerNodeDeployment
	deployment.Name = name
	deployment.Namespace = namespace

	opRes, err := ctrl.CreateOrUpdate(ctx, c, &deployment, func() error {
		if deployment.ResourceVersion != "" {
			if err := k8s_object.CheckOwned("WorkerNodeDeployment", &deployment, owner); err != nil {
				return err
			}
		}
		for _, fn := range opts {
			if err := fn(&deployment); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return controllerutil.OperationResultNone, nil, fmt.Errorf(
			"unable to create or update WorkerNodeDeployment %s: %w", k8s_object.ObjectName(&deployment.ObjectMeta), err)
	}
	if opRes != controllerutil.OperationResultNone {
		log.FromContext(ctx).Info("WorkerNodeDeployment was written.", "name", deployment.Name, "operation", opRes)
	}
	return opRes, &deployment, nil
}
