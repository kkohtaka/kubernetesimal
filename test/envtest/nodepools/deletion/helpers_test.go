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

package deletion

import (
	"context"
	"sort"
	"strings"

	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	kubevirtv1 "kubevirt.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
	"github.com/kkohtaka/kubernetesimal/test/envtest/nodepools/nptest"
)

// nodeFieldManager is the field manager under which the controller of the nodes of node pools writes into the
// workload cluster (NP-089).
const nodeFieldManager = "kubernetesimal-workernode-reconciler"

// deletePool starts the deletion of a NodePool object.
func deletePool(ctx context.Context, pool *kubernetesimalv1alpha1.NodePool) {
	ExpectWithOffset(1, harness.K8sClient.Delete(ctx, pool)).To(Succeed())
}

// poolExists returns a function that says whether a NodePool object exists, being deleted or not.
func poolExists(ctx context.Context, pool *kubernetesimalv1alpha1.NodePool) func() (bool, error) {
	return func() (bool, error) {
		_, err := nptest.GetPool(ctx, pool)()
		if apierrors.IsNotFound(err) {
			return false, nil
		}
		return err == nil, err
	}
}

// leftovers returns a function that lists, as "<kind> <name>", what of a node pool is left in the management
// cluster: its internal objects, the virtual machines of its nodes, and its Secrets, whose names all start with the
// name of the NodePool object. Objects that carry the label foreignLabel are left out.
func leftovers(ctx context.Context, pool *kubernetesimalv1alpha1.NodePool) func() ([]string, error) {
	return func() ([]string, error) {
		var found []string
		add := func(kind string, items []client.Object) {
			for _, item := range items {
				if strings.HasPrefix(item.GetName(), pool.Name) && item.GetLabels()[foreignLabel] == "" {
					found = append(found, kind+" "+item.GetName())
				}
			}
		}
		inNamespace := client.InNamespace(pool.Namespace)

		var deployments kubernetesimalv1alpha1.WorkerNodeDeploymentList
		if err := harness.K8sClient.List(ctx, &deployments, inNamespace); err != nil {
			return nil, err
		}
		var sets kubernetesimalv1alpha1.WorkerNodeSetList
		if err := harness.K8sClient.List(ctx, &sets, inNamespace); err != nil {
			return nil, err
		}
		var nodes kubernetesimalv1alpha1.WorkerNodeList
		if err := harness.K8sClient.List(ctx, &nodes, inNamespace); err != nil {
			return nil, err
		}
		var vmis kubevirtv1.VirtualMachineInstanceList
		if err := harness.K8sClient.List(ctx, &vmis, inNamespace); err != nil {
			return nil, err
		}
		var secrets corev1.SecretList
		if err := harness.K8sClient.List(ctx, &secrets, inNamespace); err != nil {
			return nil, err
		}
		add("WorkerNodeDeployment", objects(deployments.Items))
		add("WorkerNodeSet", objects(sets.Items))
		add("WorkerNode", objects(nodes.Items))
		add("VirtualMachineInstance", objects(vmis.Items))
		add("Secret", objects(secrets.Items))
		sort.Strings(found)
		return found, nil
	}
}

// objects returns pointers to the items of a list as client objects.
func objects[T any, PT interface {
	*T
	client.Object
}](items []T) []client.Object {
	result := make([]client.Object, 0, len(items))
	for i := range items {
		result = append(result, PT(&items[i]))
	}
	return result
}

// tokenSecretName returns the name of the Secret of a bootstrap token of an ID.
func tokenSecretName(id string) string {
	return "bootstrap-token-" + id
}

// tokenExists returns a function that says whether the bootstrap token Secret of an ID exists in the workload cluster.
func tokenExists(ctx context.Context, id string) func() (bool, error) {
	return func() (bool, error) {
		var secret corev1.Secret
		err := nptest.Workload().Get(ctx, client.ObjectKey{Namespace: "kube-system", Name: tokenSecretName(id)}, &secret)
		if apierrors.IsNotFound(err) {
			return false, nil
		}
		return err == nil, err
	}
}

// waitForToken waits until the WorkerNode object of a node records a bootstrap token, as after a join that succeeded
// while the Node object of the node does not exist yet, and returns its ID.
func waitForToken(ctx context.Context, namespace, node string) string {
	var id string
	EventuallyWithOffset(1, func() (string, error) {
		current, err := nptest.WorkerNode(ctx, namespace, node)()
		if err != nil {
			return "", err
		}
		id = current.Status.BootstrapTokenID
		return id, nil
	}, nptest.Within, harness.Interval).ShouldNot(BeEmpty())
	EventuallyWithOffset(1, tokenExists(ctx, id), nptest.Within, harness.Interval).Should(BeTrue())
	return id
}

// unchangedParts returns what of the ControlPlane object and the Etcd object of a namespace a deletion of a node
// pool must not change (NP-112): their metadata other than the resource version and the managed fields, and their
// specifications. Their controllers write their statuses all the time.
func unchangedParts(ctx context.Context, namespace string) func() (map[string]any, error) {
	describe := func(o client.Object, spec any) map[string]any {
		return map[string]any{
			"uid":               o.GetUID(),
			"generation":        o.GetGeneration(),
			"labels":            o.GetLabels(),
			"annotations":       o.GetAnnotations(),
			"ownerReferences":   o.GetOwnerReferences(),
			"finalizers":        o.GetFinalizers(),
			"deletionTimestamp": o.GetDeletionTimestamp(),
			"spec":              spec,
		}
	}
	return func() (map[string]any, error) {
		var cp kubernetesimalv1alpha1.ControlPlane
		if err := harness.K8sClient.Get(
			ctx, types.NamespacedName{Namespace: namespace, Name: nptest.ControlPlaneName}, &cp,
		); err != nil {
			return nil, err
		}
		var etcd kubernetesimalv1alpha1.Etcd
		if err := harness.K8sClient.Get(
			ctx, types.NamespacedName{Namespace: namespace, Name: cp.Spec.EtcdRef.Name}, &etcd,
		); err != nil {
			return nil, err
		}
		return map[string]any{
			"ControlPlane": describe(&cp, cp.Spec),
			"Etcd":         describe(&etcd, etcd.Spec),
		}, nil
	}
}

// expectOnlyDeletionWrites checks that every write that the controller of the nodes made into the workload cluster
// of a namespace, after the first skip writes, is one that NP-089 and NP-110 allow for the deletion of a node pool:
// the cordon and the deletion of the Node of a node of the pool, the eviction of a Pod on such a Node, or the deletion
// of a bootstrap token of the pool. It returns the requests of the writes, by object.
func expectOnlyDeletionWrites(
	namespace string,
	skip int,
	nodes []string,
	pods []types.NamespacedName,
	tokens []string,
) map[string][]string {
	allowed := map[string][]string{}
	for _, node := range nodes {
		allowed[harness.WorkloadObjectName("Node", "", node)] = []string{"Patch", "Delete"}
	}
	for _, pod := range pods {
		allowed[nptest.EvictionOf(pod.Namespace, pod.Name)] = []string{"SubResourceCreate"}
	}
	for _, id := range tokens {
		allowed[harness.WorkloadObjectName("Secret", "kube-system", tokenSecretName(id))] = []string{"Delete"}
	}
	writes := map[string][]string{}
	for i, write := range nptest.NodeWritesFor(namespace) {
		if i < skip {
			continue
		}
		requests, ok := allowed[write.Object]
		ExpectWithOffset(1, ok).To(BeTrue(), "the node controller wrote %s with %s", write.Object, write.Request)
		ExpectWithOffset(1, requests).To(ContainElement(write.Request),
			"the node controller wrote %s with %s", write.Object, write.Request)
		writes[write.Object] = append(writes[write.Object], write.Request)
	}
	return writes
}
