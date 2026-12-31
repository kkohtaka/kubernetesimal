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

package clusters

import (
	"context"
	"fmt"
	"sort"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/client-go/util/retry"
	"sigs.k8s.io/controller-runtime/pkg/client"
	ctrlmetrics "sigs.k8s.io/controller-runtime/pkg/metrics"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
)

// holdFinalizer is a finalizer of the tests that keeps an object that is being deleted until the test removes it.
const holdFinalizer = "test.kubernetesimal.kkohtaka.org/hold"

// childWriteBackoff is how often, and for how long, a write of a child by the tests is tried again after a conflict:
// every 250 milliseconds, 60 times, so the last try comes about 15 seconds after the first. The interval is constant
// because wait.Backoff ends as soon as a growing interval would pass its Cap. The operator writes a child, its status
// included, while it is being created and while it is being deleted, a few times within a second. Under load, the
// five tries within 50 milliseconds of retry.DefaultRetry can all fall between a read and a write of the operator.
var childWriteBackoff = wait.Backoff{Duration: 250 * time.Millisecond, Factor: 1, Jitter: 0.1, Steps: 60}

// changeCluster changes the spec of a Cluster object as a user would, and retries on a conflict.
func changeCluster(
	ctx context.Context,
	cluster *kubernetesimalv1alpha1.Cluster,
	change func(*kubernetesimalv1alpha1.Cluster),
) {
	ExpectWithOffset(1, retry.RetryOnConflict(retry.DefaultRetry, func() error {
		var current kubernetesimalv1alpha1.Cluster
		if err := harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(cluster), &current); err != nil {
			return err
		}
		change(&current)
		return harness.K8sClient.Update(ctx, &current)
	})).To(Succeed())
}

// changeChild changes a child directly, as a user with kubectl edit would, under a field manager of its own, and
// retries on a conflict. It returns the object as the API server stored it.
func changeChild(ctx context.Context, namespace string, c child, change func(client.Object)) client.Object {
	var stored client.Object
	ExpectWithOffset(1, retry.RetryOnConflict(childWriteBackoff, func() error {
		obj, err := c.get(ctx, namespace)
		if err != nil {
			return err
		}
		change(obj)
		if err := harness.K8sClient.Update(ctx, obj, client.FieldOwner("someone-else")); err != nil {
			return err
		}
		stored = obj
		return nil
	})).To(Succeed())
	return stored
}

// holdObject adds the finalizer of the tests to a child, and removes it when the test ends, if the object is still
// there.
func holdObject(ctx context.Context, namespace string, c child) client.Object {
	held := changeChild(ctx, namespace, c, func(obj client.Object) {
		obj.SetFinalizers(append(obj.GetFinalizers(), holdFinalizer))
	})
	DeferCleanup(func() { releaseObject(ctx, held) })
	return held
}

// releaseObject removes the finalizer of the tests from the object, unless it is gone or is another object of the
// same name.
func releaseObject(ctx context.Context, obj client.Object) {
	ExpectWithOffset(1, retry.RetryOnConflict(childWriteBackoff, func() error {
		current := obj.DeepCopyObject().(client.Object)
		if err := harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(obj), current); err != nil {
			return client.IgnoreNotFound(err)
		}
		if current.GetUID() != obj.GetUID() {
			return nil
		}
		var kept []string
		for _, f := range current.GetFinalizers() {
			if f != holdFinalizer {
				kept = append(kept, f)
			}
		}
		current.SetFinalizers(kept)
		return harness.K8sClient.Update(ctx, current)
	})).To(Succeed())
}

// clusterWrites returns a function that reads, for each child of a Cluster object, the entries of managedFields of
// the field manager of the Cluster controller, as "operation@time". An entry changes its time whenever that field
// manager writes the object again.
func clusterWrites(ctx context.Context, cluster *kubernetesimalv1alpha1.Cluster) func() (map[string][]string, error) {
	return func() (map[string][]string, error) {
		writes := map[string][]string{}
		for _, c := range expectedChildren(cluster) {
			obj, err := c.get(ctx, cluster.Namespace)
			if err != nil {
				return nil, err
			}
			for _, entry := range obj.GetManagedFields() {
				if entry.Manager == clusterFieldManager {
					writes[c.String()] = append(writes[c.String()],
						fmt.Sprintf("%s@%s", entry.Operation, entry.Time.UTC().Format("15:04:05")))
				}
			}
			sort.Strings(writes[c.String()])
		}
		return writes, nil
	}
}

// clusterRounds returns how many rounds the controller of Cluster objects has finished since the process started,
// from the metrics of controller-runtime, which every manager of the suite shares.
func clusterRounds() (float64, error) {
	families, err := ctrlmetrics.Registry.Gather()
	if err != nil {
		return 0, err
	}
	var total float64
	for _, family := range families {
		if family.GetName() != "controller_runtime_reconcile_total" {
			continue
		}
		for _, metric := range family.GetMetric() {
			for _, label := range metric.GetLabel() {
				if label.GetName() == "controller" && label.GetValue() == "cluster-reconciler" {
					total += metric.GetCounter().GetValue()
				}
			}
		}
	}
	return total, nil
}

// quietRounds waits until the controller of Cluster objects has made no round for a while, and returns the count
// of rounds then.
func quietRounds() float64 {
	last := -1.0
	quietSince := time.Now()
	EventuallyWithOffset(1, func() (time.Duration, error) {
		current, err := clusterRounds()
		if err != nil {
			return 0, err
		}
		if current != last {
			last, quietSince = current, time.Now()
		}
		return time.Since(quietSince), nil
	}, 2*within, harness.Interval).Should(BeNumerically(">=", 5*time.Second))
	return last
}

// nodePoolsOf returns a function that reads the names of the NodePool objects of a namespace that a Cluster object
// owns.
func nodePoolsOf(ctx context.Context, cluster *kubernetesimalv1alpha1.Cluster) func() ([]string, error) {
	return func() ([]string, error) {
		var pools kubernetesimalv1alpha1.NodePoolList
		if err := harness.K8sClient.List(ctx, &pools, client.InNamespace(cluster.Namespace)); err != nil {
			return nil, err
		}
		var names []string
		for i := range pools.Items {
			if ownedBy(&pools.Items[i], cluster) == nil {
				names = append(names, pools.Items[i].Name)
			}
		}
		sort.Strings(names)
		return names, nil
	}
}
