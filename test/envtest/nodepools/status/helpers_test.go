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

package status

import (
	"context"
	"fmt"

	. "github.com/onsi/gomega"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
	"github.com/kkohtaka/kubernetesimal/test/envtest/nodepools/nptest"
)

// deletePool deletes a NodePool object and waits until the deletion completes, that is, until the object is gone.
func deletePool(ctx context.Context, pool *kubernetesimalv1alpha1.NodePool) {
	ExpectWithOffset(1, harness.K8sClient.Delete(ctx, pool)).To(Succeed())
	EventuallyWithOffset(1, func() bool {
		_, err := nptest.GetPool(ctx, pool)()
		return apierrors.IsNotFound(err)
	}, nptest.Within, harness.Interval).Should(BeTrue(), "the deletion of the NodePool object did not complete")
}

// condition returns the condition of a type of a status, or nil.
func condition(status *kubernetesimalv1alpha1.NodePoolStatus, conditionType string) *metav1.Condition {
	return meta.FindStatusCondition(status.Conditions, conditionType)
}

// waitForWorkerNode waits until a namespace has exactly one WorkerNode object, and returns its name.
func waitForWorkerNode(ctx context.Context, namespace string) string {
	var name string
	EventuallyWithOffset(1, func() error {
		nodes, err := nptest.WorkerNodes(ctx, namespace)()
		if err != nil {
			return err
		}
		if len(nodes) != 1 {
			return fmt.Errorf("the namespace has %d WorkerNode objects", len(nodes))
		}
		for name = range nodes {
		}
		return nil
	}, harness.Timeout, harness.Interval).Should(Succeed())
	return name
}
