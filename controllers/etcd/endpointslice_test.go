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
	"errors"
	"reflect"
	"testing"

	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/utils/ptr"
	kubevirtv1 "kubevirt.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
)

func TestGetIPv4Addresses(t *testing.T) {
	for _, tc := range []struct {
		name       string
		interfaces []kubevirtv1.VirtualMachineInstanceNetworkInterface
		want       []string
	}{
		{name: "no interfaces"},
		{
			name:       "an interface without an address",
			interfaces: []kubevirtv1.VirtualMachineInstanceNetworkInterface{{Name: "default"}},
		},
		{
			name: "the addresses of an interface, of which only IPv4 ones are kept",
			interfaces: []kubevirtv1.VirtualMachineInstanceNetworkInterface{
				{Name: "default", IP: "10.244.0.5", IPs: []string{"10.244.0.5", "fd00::5"}},
			},
			want: []string{"10.244.0.5"},
		},
		{
			name: "only the first address when the list is not reported",
			interfaces: []kubevirtv1.VirtualMachineInstanceNetworkInterface{
				{Name: "default", IP: "10.244.0.5"},
			},
			want: []string{"10.244.0.5"},
		},
		{
			name: "every address once, from every interface, skipping what does not parse",
			interfaces: []kubevirtv1.VirtualMachineInstanceNetworkInterface{
				{Name: "default", IPs: []string{"10.244.0.5", "not-an-address"}},
				{Name: "second", IPs: []string{"10.244.0.5", "192.168.0.7"}},
			},
			want: []string{"10.244.0.5", "192.168.0.7"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			vmi := &kubevirtv1.VirtualMachineInstance{
				Status: kubevirtv1.VirtualMachineInstanceStatus{Interfaces: tc.interfaces},
			}
			if got := getIPv4Addresses(vmi); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}

// testEndpoint is what the test reads back of one endpoint of the EndpointSlice.
type testEndpoint struct {
	Addresses   []string
	Ready       bool
	Terminating bool
	Target      string
}

// TestReconcileEndpointSlice pins which members the EndpointSlice of the cluster Service lists, with which addresses
// and conditions. The tests of the requirements reach the same code in envtest, but whether they pass through the
// branches for a member without a machine or an address depends on timing there.
func TestReconcileEndpointSlice(t *testing.T) {
	scheme := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{
		clientgoscheme.AddToScheme, kubernetesimalv1alpha1.AddToScheme, kubevirtv1.AddToScheme,
	} {
		if err := add(scheme); err != nil {
			t.Fatal(err)
		}
	}

	const namespace = "test"
	e := &kubernetesimalv1alpha1.Etcd{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: "etcd", UID: "etcd-uid"}}
	deleting := metav1.Now()

	node := func(namespace, name, vmi string, ready bool, deleted bool) *kubernetesimalv1alpha1.EtcdNode {
		n := &kubernetesimalv1alpha1.EtcdNode{
			ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name, Labels: newEtcdNodeTemplateSpecLabels(e)},
		}
		if vmi != "" {
			n.Status.VirtualMachineInstanceRef = &corev1.LocalObjectReference{Name: vmi}
		}
		if ready {
			n.Status.Conditions = []metav1.Condition{
				{Type: kubernetesimalv1alpha1.EtcdNodeConditionTypeReady, Status: metav1.ConditionTrue},
			}
		}
		if deleted {
			n.DeletionTimestamp = &deleting
			n.Finalizers = []string{"test"}
		}
		return n
	}
	machine := func(namespace, name string, deleted bool, addresses ...string) *kubevirtv1.VirtualMachineInstance {
		vmi := &kubevirtv1.VirtualMachineInstance{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name}}
		if len(addresses) > 0 {
			vmi.Status.Interfaces = []kubevirtv1.VirtualMachineInstanceNetworkInterface{
				{Name: "default", IP: addresses[0], IPs: addresses},
			}
		}
		if deleted {
			vmi.DeletionTimestamp = &deleting
			vmi.Finalizers = []string{"test"}
		}
		return vmi
	}

	objects := []client.Object{
		&corev1.Service{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: "etcd"}},
		// Listed: ready, not ready, being removed, and with a machine that is being deleted.
		node(namespace, "ready", "vmi-ready", true, false),
		machine(namespace, "vmi-ready", false, "10.244.0.1", "fd00::1"),
		node(namespace, "not-ready", "vmi-not-ready", false, false),
		machine(namespace, "vmi-not-ready", false, "10.244.0.2"),
		node(namespace, "removed", "vmi-removed", true, true),
		machine(namespace, "vmi-removed", false, "10.244.0.3"),
		node(namespace, "machine-deleted", "vmi-machine-deleted", true, false),
		machine(namespace, "vmi-machine-deleted", true, "10.244.0.4"),
		// Not listed: no machine yet, a machine that is gone, a machine without an IPv4 address.
		node(namespace, "no-machine", "", true, false),
		node(namespace, "machine-gone", "vmi-gone", true, false),
		node(namespace, "no-address", "vmi-no-address", true, false),
		machine(namespace, "vmi-no-address", false, "fd00::5"),
		// Not listed: a member of an Etcd object with the same name in another namespace.
		node("other", "elsewhere", "vmi-elsewhere", true, false),
		machine("other", "vmi-elsewhere", false, "10.244.0.6"),
	}
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(objects...).Build()

	ref, err := reconcileEndpointSlice(
		context.Background(),
		c,
		scheme,
		e,
		&kubernetesimalv1alpha1.EtcdSpec{},
		&kubernetesimalv1alpha1.EtcdStatus{ServiceRef: &corev1.LocalObjectReference{Name: "etcd"}},
	)
	if err != nil {
		t.Fatal(err)
	}

	var slice discoveryv1.EndpointSlice
	if err := c.Get(context.Background(), client.ObjectKey{Namespace: namespace, Name: ref.Name}, &slice); err != nil {
		t.Fatal(err)
	}
	if got := slice.Labels[discoveryv1.LabelServiceName]; got != "etcd" {
		t.Errorf("got the Service name label %q, want %q", got, "etcd")
	}
	got := map[string]testEndpoint{}
	for _, ep := range slice.Endpoints {
		got[*ep.Hostname] = testEndpoint{
			Addresses:   ep.Addresses,
			Ready:       *ep.Conditions.Ready,
			Terminating: *ep.Conditions.Terminating,
			Target:      ep.TargetRef.Kind + "/" + ep.TargetRef.Name,
		}
	}
	want := map[string]testEndpoint{
		"ready": {
			Addresses: []string{"10.244.0.1"}, Ready: true, Target: "VirtualMachineInstance/vmi-ready",
		},
		"not-ready": {
			Addresses: []string{"10.244.0.2"}, Target: "VirtualMachineInstance/vmi-not-ready",
		},
		"removed": {
			Addresses: []string{"10.244.0.3"}, Terminating: true, Target: "VirtualMachineInstance/vmi-removed",
		},
		"machine-deleted": {
			Addresses: []string{"10.244.0.4"}, Terminating: true, Target: "VirtualMachineInstance/vmi-machine-deleted",
		},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got the endpoints\n%+v\nwant\n%+v", got, want)
	}
}

// TestEtcdOfMachine pins how a VirtualMachineInstance is mapped to the Etcd object whose member it runs (ETCD-035).
// The envtest of the requirement reaches only a machine of a member that exists.
func TestEtcdOfMachine(t *testing.T) {
	scheme := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{
		clientgoscheme.AddToScheme, kubernetesimalv1alpha1.AddToScheme, kubevirtv1.AddToScheme,
	} {
		if err := add(scheme); err != nil {
			t.Fatal(err)
		}
	}

	const namespace = "test"
	e := &kubernetesimalv1alpha1.Etcd{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: "etcd", UID: "etcd-uid"}}
	node := &kubernetesimalv1alpha1.EtcdNode{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: namespace, Name: "node", UID: "node-uid", Labels: newEtcdNodeTemplateSpecLabels(e),
		},
	}
	unlabeled := &kubernetesimalv1alpha1.EtcdNode{
		ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: "unlabeled", UID: "unlabeled-uid"},
	}
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(node, unlabeled).Build()

	ownedBy := func(apiVersion, kind, name, uid string) *kubevirtv1.VirtualMachineInstance {
		vmi := &kubevirtv1.VirtualMachineInstance{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: "vmi"}}
		if kind != "" {
			vmi.OwnerReferences = []metav1.OwnerReference{{
				APIVersion: apiVersion, Kind: kind, Name: name, UID: types.UID(uid), Controller: ptr.To(true),
			}}
		}
		return vmi
	}
	groupVersion := kubernetesimalv1alpha1.GroupVersion.String()

	for _, tc := range []struct {
		name string
		vmi  *kubevirtv1.VirtualMachineInstance
		want []reconcile.Request
	}{
		{
			name: "the machine of a member maps to its Etcd object",
			vmi:  ownedBy(groupVersion, "EtcdNode", "node", "node-uid"),
			want: []reconcile.Request{{NamespacedName: types.NamespacedName{Namespace: namespace, Name: "etcd"}}},
		},
		{name: "a machine without a controller owner maps to nothing", vmi: ownedBy("", "", "", "")},
		{
			name: "a machine owned by another kind maps to nothing",
			vmi:  ownedBy("v1", "Pod", "node", "node-uid"),
		},
		{
			name: "a machine owned by a kind of the same name in another group maps to nothing",
			vmi:  ownedBy("example.com/v1", "EtcdNode", "node", "node-uid"),
		},
		{
			name: "a machine whose EtcdNode is gone maps to nothing",
			vmi:  ownedBy(groupVersion, "EtcdNode", "gone", "gone-uid"),
		},
		{
			name: "a machine whose EtcdNode was replaced by another one of the same name maps to nothing",
			vmi:  ownedBy(groupVersion, "EtcdNode", "node", "old-uid"),
		},
		{
			name: "a machine whose EtcdNode is not a member maps to nothing",
			vmi:  ownedBy(groupVersion, "EtcdNode", "unlabeled", "unlabeled-uid"),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := etcdOfMachine(c)(context.Background(), tc.vmi); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("got %v, want %v", got, tc.want)
			}
		})
	}

	t.Run("a machine whose EtcdNode cannot be read maps to nothing", func(t *testing.T) {
		failing := fake.NewClientBuilder().WithScheme(scheme).WithInterceptorFuncs(interceptor.Funcs{
			Get: func(context.Context, client.WithWatch, client.ObjectKey, client.Object, ...client.GetOption) error {
				return errors.New("the API server does not answer")
			},
		}).Build()
		vmi := ownedBy(groupVersion, "EtcdNode", "node", "node-uid")
		if got := etcdOfMachine(failing)(context.Background(), vmi); got != nil {
			t.Errorf("got %v, want nothing", got)
		}
	})
}

// TestMachineAddressChanged pins which events of a VirtualMachineInstance make the reconciler build the EndpointSlice
// again (ETCD-035).
func TestMachineAddressChanged(t *testing.T) {
	machine := func(deleted bool, addresses ...string) *kubevirtv1.VirtualMachineInstance {
		vmi := &kubevirtv1.VirtualMachineInstance{}
		if deleted {
			now := metav1.Now()
			vmi.DeletionTimestamp = &now
		}
		if len(addresses) > 0 {
			vmi.Status.Interfaces = []kubevirtv1.VirtualMachineInstanceNetworkInterface{
				{Name: "default", IP: addresses[0], IPs: addresses},
			}
		}
		return vmi
	}
	phaseChanged := machine(false, "10.244.0.5")
	phaseChanged.Status.Phase = kubevirtv1.Running

	for _, tc := range []struct {
		name     string
		old, new client.Object
		want     bool
	}{
		{name: "an address appears", old: machine(false), new: machine(false, "10.244.0.5"), want: true},
		{name: "the address goes", old: machine(false, "10.244.0.5"), new: machine(false), want: true},
		{
			name: "the address changes",
			old:  machine(false, "10.244.0.5"), new: machine(false, "10.244.0.6"), want: true,
		},
		{
			name: "deletion is requested",
			old:  machine(false, "10.244.0.5"), new: machine(true, "10.244.0.5"), want: true,
		},
		{
			name: "only an IPv6 address changes",
			old:  machine(false, "10.244.0.5", "fd00::5"), new: machine(false, "10.244.0.5", "fd00::6"),
		},
		{name: "something else changes", old: machine(false, "10.244.0.5"), new: phaseChanged},
		{name: "the old object is not a machine", old: &corev1.Pod{}, new: machine(false, "10.244.0.5")},
		{name: "the new object is not a machine", old: machine(false), new: &corev1.Pod{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := machineAddressChanged.Update(event.UpdateEvent{ObjectOld: tc.old, ObjectNew: tc.new}); got != tc.want {
				t.Errorf("got %v, want %v", got, tc.want)
			}
		})
	}

	if !machineAddressChanged.Create(event.CreateEvent{Object: machine(false)}) {
		t.Error("a creation is not let through")
	}
	if !machineAddressChanged.Delete(event.DeleteEvent{Object: machine(false)}) {
		t.Error("a deletion is not let through")
	}
	if machineAddressChanged.Generic(event.GenericEvent{Object: machine(false)}) {
		t.Error("a generic event is let through")
	}
}
