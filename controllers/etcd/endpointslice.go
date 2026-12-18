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

package etcd

import (
	"context"
	"fmt"
	"net"
	"slices"

	"go.opentelemetry.io/otel/trace"
	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	kubevirtv1 "kubevirt.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/controller/errors"
	"github.com/kkohtaka/kubernetesimal/controller/finalizer"
	k8s_endpointslice "github.com/kkohtaka/kubernetesimal/k8s/endpointslice"
	k8s_object "github.com/kkohtaka/kubernetesimal/k8s/object"
	"github.com/kkohtaka/kubernetesimal/observability/tracing"
)

func newEndpointSliceName(e client.Object) string {
	return e.GetName()
}

func reconcileEndpointSlice(
	ctx context.Context,
	c client.Client,
	scheme *runtime.Scheme,
	obj client.Object,
	_ *kubernetesimalv1alpha1.EtcdSpec,
	status *kubernetesimalv1alpha1.EtcdStatus,
) (*corev1.LocalObjectReference, error) {
	var span trace.Span
	ctx, span = tracing.FromContext(ctx).Start(ctx, "reconcileEndpointSlice")
	defer span.End()
	logger := log.FromContext(ctx)

	var service corev1.Service
	if err := c.Get(
		ctx,
		types.NamespacedName{
			Namespace: obj.GetNamespace(),
			Name:      status.ServiceRef.Name,
		},
		&service,
	); err != nil {
		if apierrors.IsNotFound(err) {
			return nil, errors.NewRequeueError("waiting for the etcd Service prepared").Wrap(err)
		}
		return nil, err
	}

	nodes, err := getComponentEtcdNodes(ctx, c, obj)
	if err != nil {
		return nil, fmt.Errorf("unable to list component EtcdNodes: %w", err)
	}

	var endpoints []discoveryv1.Endpoint
	for _, node := range nodes {
		nodeKey := client.ObjectKeyFromObject(node)

		if node.Status.VirtualMachineInstanceRef == nil {
			logger.
				WithValues("etcd-node", nodeKey).
				Info("Skip appending an endpoint since EtcdNode doesn't have a VirtualMachineInstance.")
			continue
		}
		var (
			vmi    kubevirtv1.VirtualMachineInstance
			vmiKey = types.NamespacedName{
				Namespace: node.Namespace,
				Name:      node.Status.VirtualMachineInstanceRef.Name,
			}
		)
		if err := c.Get(ctx, vmiKey, &vmi); err != nil {
			if apierrors.IsNotFound(err) {
				logger.
					WithValues("etcd-node", nodeKey).
					WithValues("virtualmachineinstance", vmiKey).
					Info("Skip appending an endpoint since VirtualMachineInstance is not found.")
				continue
			}
			return nil, err
		}
		addresses := getIPv4Addresses(&vmi)
		if len(addresses) == 0 {
			logger.
				WithValues("etcd-node", nodeKey).
				WithValues("virtualmachineinstance", vmiKey).
				Info("Skip appending an endpoint since VirtualMachineInstance doesn't have an IPv4 address.")
			continue
		}

		var (
			serving     = node.Status.IsReady()
			terminating = !node.DeletionTimestamp.IsZero() || !vmi.DeletionTimestamp.IsZero()
			ready       = serving && !terminating
		)

		endpoints = append(endpoints, discoveryv1.Endpoint{
			Addresses: addresses,
			Hostname:  ptr.To(node.Name),
			Conditions: discoveryv1.EndpointConditions{
				Ready:       &ready,
				Serving:     &serving,
				Terminating: &terminating,
			},
			TargetRef: &corev1.ObjectReference{
				Kind:       "VirtualMachineInstance",
				Namespace:  vmi.Namespace,
				Name:       vmi.Name,
				UID:        vmi.UID,
				APIVersion: kubevirtv1.SchemeGroupVersion.String(),
			},
		})
	}

	if ep, err := k8s_endpointslice.Reconcile(
		ctx,
		obj,
		c,
		newEndpointSliceName(obj),
		obj.GetNamespace(),
		k8s_object.WithOwner(obj, scheme),
		k8s_object.WithLabel("kubernetes.io/service-name", service.Name),
		k8s_object.WithLabel("endpointslice.kubernetes.io/managed-by", "etcd-controller.kubernetesimal.kkohtaka.org"),
		k8s_endpointslice.WithAddressType(discoveryv1.AddressTypeIPv4),
		k8s_endpointslice.WithPort(ServiceNameEtcd, ServicePortEtcd),
		k8s_endpointslice.WithEndpoints(endpoints),
	); err != nil {
		return nil, fmt.Errorf("unable to prepare an EndpointSlice for an etcd cluster: %w", err)
	} else {
		return &corev1.LocalObjectReference{
			Name: ep.Name,
		}, nil
	}
}

// getIPv4Addresses returns the IPv4 addresses of the interfaces of a VirtualMachineInstance. With the bridge binding
// they are the addresses of the virtual machine's Pod in the Pod network, which Kubernetes routes.
func getIPv4Addresses(vmi *kubevirtv1.VirtualMachineInstance) []string {
	var addresses []string
	seen := map[string]bool{}
	for _, iface := range vmi.Status.Interfaces {
		candidates := iface.IPs
		if len(candidates) == 0 && iface.IP != "" {
			candidates = []string{iface.IP}
		}
		for _, candidate := range candidates {
			ip := net.ParseIP(candidate)
			if ip == nil || ip.To4() == nil || seen[candidate] {
				continue
			}
			seen[candidate] = true
			addresses = append(addresses, candidate)
		}
	}
	return addresses
}

// finalizeEndpointSlice deletes the EndpointSlice of an Etcd object, waits until it is gone, and only then clears
// status.endpointSliceRef. The Etcd object owns the EndpointSlice, but the garbage collector deletes it only after the
// Etcd object is gone, which would leave the reference in the status until the end. It runs after the cluster Service
// is gone, when the EndpointSlice serves nothing any more.
func finalizeEndpointSlice(
	ctx context.Context,
	c client.Client,
	obj client.Object,
	status *kubernetesimalv1alpha1.EtcdStatus,
) (*kubernetesimalv1alpha1.EtcdStatus, error) {
	var span trace.Span
	ctx, span = tracing.FromContext(ctx).Start(ctx, "finalizeEndpointSlice")
	defer span.End()

	if err := finalizer.FinalizeObject(
		ctx,
		c,
		obj,
		obj.GetNamespace(),
		newEndpointSliceName(obj),
		&discoveryv1.EndpointSlice{},
	); err != nil {
		return status, err
	}
	if status.EndpointSliceRef != nil {
		status.EndpointSliceRef = nil
		log.FromContext(ctx).Info("The EndpointSlice was finalized.")
	}
	return status, nil
}

// etcdOfMachine returns a function that maps a VirtualMachineInstance to the Etcd object whose member it runs,
// through the EtcdNode that is its controller owner. It maps a VirtualMachineInstance without such an owner, or whose
// EtcdNode is gone, to nothing.
func etcdOfMachine(c client.Reader) handler.MapFunc {
	return func(ctx context.Context, vmi client.Object) []reconcile.Request {
		owner := metav1.GetControllerOf(vmi)
		if owner == nil ||
			owner.Kind != "EtcdNode" ||
			owner.APIVersion != kubernetesimalv1alpha1.GroupVersion.String() {
			return nil
		}
		var node kubernetesimalv1alpha1.EtcdNode
		if err := c.Get(ctx, types.NamespacedName{Namespace: vmi.GetNamespace(), Name: owner.Name}, &node); err != nil {
			if !apierrors.IsNotFound(err) {
				log.FromContext(ctx).Error(err, "Unable to get the EtcdNode of a VirtualMachineInstance.",
					"virtualmachineinstance", client.ObjectKeyFromObject(vmi))
			}
			return nil
		}
		if node.UID != owner.UID {
			return nil
		}
		return etcdOfNode(ctx, &node)
	}
}

// machineAddressChanged lets through the events of a VirtualMachineInstance that can change the EndpointSlice of the
// cluster Service: its creation and deletion, and an update of its IPv4 addresses or of its deletion timestamp
// (ETCD-035).
var machineAddressChanged = predicate.Funcs{
	UpdateFunc: func(e event.UpdateEvent) bool {
		oldVMI, ok := e.ObjectOld.(*kubevirtv1.VirtualMachineInstance)
		if !ok {
			return false
		}
		newVMI, ok := e.ObjectNew.(*kubevirtv1.VirtualMachineInstance)
		if !ok {
			return false
		}
		return !slices.Equal(getIPv4Addresses(oldVMI), getIPv4Addresses(newVMI)) ||
			oldVMI.DeletionTimestamp.IsZero() != newVMI.DeletionTimestamp.IsZero()
	},
	GenericFunc: func(event.GenericEvent) bool { return false },
}
