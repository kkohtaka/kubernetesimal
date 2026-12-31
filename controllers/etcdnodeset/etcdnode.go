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

package etcdnodeset

import (
	"context"
	"fmt"
	"sort"

	"go.opentelemetry.io/otel/trace"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/controller/expectations"
	k8s_etcdnode "github.com/kkohtaka/kubernetesimal/k8s/etcdnode"
	k8s_object "github.com/kkohtaka/kubernetesimal/k8s/object"
	"github.com/kkohtaka/kubernetesimal/observability/tracing"
)

// reconcileEtcdNodes brings the number of EtcdNodes of a set one step closer to its replicas. It creates at most one
// EtcdNode, and only when every EtcdNode of the set is ready and none is being deleted, so that members join the
// cluster one at a time. It deletes at most one EtcdNode, and only when none is being deleted, so that members leave
// one at a time.
func reconcileEtcdNodes(
	ctx context.Context,
	c client.Client,
	scheme *runtime.Scheme,
	set client.Object,
	spec *kubernetesimalv1alpha1.EtcdNodeSetSpec,
	status *kubernetesimalv1alpha1.EtcdNodeSetStatus,
	expectations *expectations.UIDTrackingControllerExpectations,
) (*kubernetesimalv1alpha1.EtcdNodeSetStatus, error) {
	var span trace.Span
	ctx, span = tracing.FromContext(ctx).Start(ctx, "reconcileEtcdNodes")
	defer span.End()

	key := client.ObjectKeyFromObject(set).String()
	if needsSync := expectations.SatisfiedExpectations(key); !needsSync {
		return status, nil
	}

	nodes, err := getControlledEtcdNodes(ctx, c, set)
	if err != nil {
		return status, err
	}
	var active []*kubernetesimalv1alpha1.EtcdNode
	deleting, ready := 0, 0
	for _, node := range nodes {
		if !node.DeletionTimestamp.IsZero() {
			deleting++
			continue
		}
		active = append(active, node)
		if node.Status.IsReady() {
			ready++
		}
	}

	replicas := 0
	if spec.Replicas != nil {
		replicas = int(*spec.Replicas)
	}
	switch {
	case deleting > 0:
		// Wait until the member that is being removed is gone.
	case len(active) < replicas && ready == len(active):
		node, err := createEtcdNode(ctx, c, scheme, set, spec, expectations, key)
		if err != nil {
			return syncStatus(set, spec, active), err
		}
		active = append(active, node)
	case len(active) > replicas:
		if err := deleteEtcdNode(ctx, c, expectations, key, pickEtcdNodeToDelete(active)); err != nil {
			return syncStatus(set, spec, active), err
		}
	}
	return syncStatus(set, spec, active), nil
}

func createEtcdNode(
	ctx context.Context,
	c client.Client,
	scheme *runtime.Scheme,
	set client.Object,
	spec *kubernetesimalv1alpha1.EtcdNodeSetSpec,
	expectations *expectations.UIDTrackingControllerExpectations,
	key string,
) (*kubernetesimalv1alpha1.EtcdNode, error) {
	logger := log.FromContext(ctx)

	if err := expectations.ExpectCreations(key, 1); err != nil {
		return nil, fmt.Errorf("unable to increment creation expectations: %w", err)
	}
	templateSpec := &spec.Template.Spec
	node, err := k8s_etcdnode.Create(
		ctx,
		c,
		k8s_object.WithGeneratorName(set.GetName()+"-"),
		k8s_object.WithNamespace(set.GetNamespace()),
		k8s_object.WithOwner(set, scheme),
		k8s_object.WithLabels(spec.Template.GetLabels()),
		k8s_etcdnode.WithVersion(templateSpec.Version),
		k8s_etcdnode.WithImagePersistentVolumeClaim(templateSpec.ImagePersistentVolumeClaimRef.Name),
		k8s_etcdnode.WithContainerDiskImage(templateSpec.ContainerDiskImage),
		k8s_etcdnode.WithDataDisk(templateSpec.DataDisk),
		k8s_etcdnode.WithVirtualMachine(templateSpec.VirtualMachine),
		k8s_etcdnode.WithLoginPasswordSecretKeySelector(templateSpec.LoginPasswordSecretKeySelector),
		k8s_etcdnode.WithCACertificateRef(templateSpec.CACertificateRef),
		k8s_etcdnode.WithCAPrivateKeyRef(templateSpec.CAPrivateKeyRef),
		k8s_etcdnode.WithClientCertificateRef(templateSpec.ClientCertificateRef),
		k8s_etcdnode.WithClientPrivateKeyRef(templateSpec.ClientPrivateKeyRef),
		k8s_etcdnode.WithSSHPrivateKeyRef(templateSpec.SSHPrivateKeyRef),
		k8s_etcdnode.WithSSHPublicKeyRef(templateSpec.SSHPublicKeyRef),
		k8s_etcdnode.WithServiceRef(templateSpec.ServiceRef),
		// A set of an earlier version said in its template that its EtcdNode is the first member (ETCD-069).
		k8s_etcdnode.AsFirstNode(spec.AsFirstNode || templateSpec.AsFirstNode),
	)
	if err != nil {
		// The creation will not be observed, so the expectation is lowered here.
		expectations.CreationObserved(key)
		return nil, fmt.Errorf("unable to create EtcdNode: %w", err)
	}
	logger.Info("EtcdNode was created.", "node", client.ObjectKeyFromObject(node))
	return node, nil
}

func deleteEtcdNode(
	ctx context.Context,
	c client.Client,
	expectations *expectations.UIDTrackingControllerExpectations,
	key string,
	node *kubernetesimalv1alpha1.EtcdNode,
) error {
	logger := log.FromContext(ctx)

	nodeKey := client.ObjectKeyFromObject(node).String()
	if err := expectations.ExpectDeletions(key, []string{nodeKey}); err != nil {
		return fmt.Errorf("unable to increment deletion expectations: %w", err)
	}
	if err := c.Delete(ctx, node); err != nil {
		// The deletion will not be observed, so the expectation is lowered here.
		expectations.DeletionObserved(key, nodeKey)
		if apierrors.IsNotFound(err) {
			return nil
		}
		return fmt.Errorf("unable to delete EtcdNode: %w", err)
	}
	logger.Info("EtcdNode is being deleted.", "node", nodeKey)
	return nil
}

// pickEtcdNodeToDelete returns the EtcdNode to delete first: one that is not ready, and otherwise the newest one.
func pickEtcdNodeToDelete(nodes []*kubernetesimalv1alpha1.EtcdNode) *kubernetesimalv1alpha1.EtcdNode {
	sorted := append([]*kubernetesimalv1alpha1.EtcdNode(nil), nodes...)
	sort.SliceStable(sorted, func(i, j int) bool {
		if sorted[i].Status.IsReady() != sorted[j].Status.IsReady() {
			return !sorted[i].Status.IsReady()
		}
		if !sorted[i].CreationTimestamp.Equal(&sorted[j].CreationTimestamp) {
			return sorted[j].CreationTimestamp.Before(&sorted[i].CreationTimestamp)
		}
		return sorted[i].Name > sorted[j].Name
	})
	return sorted[0]
}

// getControlledEtcdNodes returns the EtcdNodes that a set controls, including the ones that are being deleted.
func getControlledEtcdNodes(
	ctx context.Context,
	c client.Client,
	set client.Object,
) ([]*kubernetesimalv1alpha1.EtcdNode, error) {
	var nodeList kubernetesimalv1alpha1.EtcdNodeList
	if err := c.List(ctx, &nodeList, client.InNamespace(set.GetNamespace())); err != nil {
		return nil, fmt.Errorf("unable to list EtcdNodes: %w", err)
	}
	var nodes []*kubernetesimalv1alpha1.EtcdNode
	for i := range nodeList.Items {
		node := &nodeList.Items[i]
		if ref := metav1.GetControllerOf(node); ref != nil && ref.UID == set.GetUID() {
			nodes = append(nodes, node)
		}
	}
	return nodes, nil
}
