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

package etcd

import (
	"context"
	"strconv"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	kubevirtv1 "kubevirt.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/controllers/membership"
	"github.com/kkohtaka/kubernetesimal/etcdclient"
)

// probedMember is a member that the operator runs, as the prober finds it in the cache.
type probedMember struct {
	name string
	// id is the member ID that its EtcdNode object records.
	id uint64
	// memory is the memory of its virtual machine, empty for the default size.
	memory string
	// notSetUp leaves its EtcdNode object without the condition Provisioned.
	notSetUp bool
	// otherMachine makes its VirtualMachineInstance another one than the one that it was set up in (ETCD-198).
	otherMachine bool
}

// probedEtcdWithMembers returns an Etcd object of the test generation, with its spec and a status that names its
// cluster Service, and a client that serves that Service, the EtcdNode objects of the members, and their
// VirtualMachineInstances.
func probedEtcdWithMembers(t *testing.T, members ...probedMember) (
	*kubernetesimalv1alpha1.Etcd, *kubernetesimalv1alpha1.EtcdSpec, *kubernetesimalv1alpha1.EtcdStatus, client.Client,
) {
	t.Helper()
	scheme := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{
		clientgoscheme.AddToScheme, kubernetesimalv1alpha1.AddToScheme, kubevirtv1.AddToScheme,
	} {
		if err := add(scheme); err != nil {
			t.Fatal(err)
		}
	}
	e := &kubernetesimalv1alpha1.Etcd{ObjectMeta: metav1.ObjectMeta{
		Namespace: "default", Name: "etcd", Generation: testGeneration,
	}}
	objects := []client.Object{&corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "etcd"},
		Spec: corev1.ServiceSpec{
			ClusterIP: "10.0.0.1",
			Ports:     []corev1.ServicePort{{Name: "etcd", Port: 2379}},
		},
	}}
	for _, m := range members {
		node := &kubernetesimalv1alpha1.EtcdNode{
			ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: m.name, Labels: membership.Labels(e.Name)},
			Status: kubernetesimalv1alpha1.EtcdNodeStatus{
				VirtualMachineInstanceRef:            &corev1.LocalObjectReference{Name: m.name},
				ProvisionedVirtualMachineInstanceUID: types.UID("uid-" + m.name),
				MemberID:                             strconv.FormatUint(m.id, 16),
			},
		}
		if m.memory != "" {
			memory := resource.MustParse(m.memory)
			node.Spec.VirtualMachine = &kubernetesimalv1alpha1.VirtualMachine{Memory: &memory}
		}
		if !m.notSetUp {
			node.Status.Conditions = []metav1.Condition{{
				Type: kubernetesimalv1alpha1.EtcdNodeConditionTypeProvisioned, Status: metav1.ConditionTrue,
				Reason: "Provisioned", LastTransitionTime: metav1.Now(),
			}}
		}
		uid := types.UID("uid-" + m.name)
		if m.otherMachine {
			uid = "uid-again-" + types.UID(m.name)
		}
		objects = append(objects, node, &kubevirtv1.VirtualMachineInstance{
			ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: m.name, UID: uid},
		})
	}
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(objects...).Build()
	status := &kubernetesimalv1alpha1.EtcdStatus{ServiceRef: &corev1.LocalObjectReference{Name: "etcd"}}
	return e, e.Spec.DeepCopy(), status, c
}

// urlOf returns the client URL of a member of the fake etcd.
func urlOf(name string) string {
	return "https://" + name + ":2379"
}

// databaseCondition returns the condition DatabaseSizeWithinLimit of a status, or nil.
func databaseCondition(status *kubernetesimalv1alpha1.EtcdStatus) *metav1.Condition {
	return meta.FindStatusCondition(status.Conditions, kubernetesimalv1alpha1.EtcdConditionTypeDatabaseSizeWithinLimit)
}

func TestProberReportsTheDatabaseOfTheCountedMembers(t *testing.T) {
	ctx := context.Background()

	t.Run("[ETCD-233] [ETCD-112] asks the members after one that does not answer, and keeps the reason and the "+
		"message of MembersHealthy for the first one that fails", func(t *testing.T) {
		e, spec, status, c := probedEtcdWithMembers(t,
			probedMember{name: "etcd-a", id: 1}, probedMember{name: "etcd-b", id: 2}, probedMember{name: "etcd-c", id: 3})
		prober := &Prober{Client: c, EtcdClient: &probedCluster{
			healthy: true,
			members: []etcdclient.Member{member("etcd-a"), member("etcd-b"), member("etcd-c")},
			silent:  map[string]bool{urlOf("etcd-a"): true, urlOf("etcd-c"): true},
			statuses: map[string]etcdclient.Status{
				urlOf("etcd-b"): {DBSize: 2 * gi, DBSizeInUse: gi},
			},
		}}
		newStatus, err := prober.doReconcile(ctx, e, spec, status)
		if err != nil {
			t.Fatal(err)
		}
		healthy := expectCondition(t, newStatus, kubernetesimalv1alpha1.EtcdConditionTypeMembersHealthy,
			metav1.ConditionFalse, kubernetesimalv1alpha1.EtcdReasonMemberNotAnswering)
		if !strings.Contains(healthy.Message, `"etcd-a"`) || strings.Contains(healthy.Message, "etcd-c") {
			t.Errorf("MembersHealthy says %q, want the first member that does not answer", healthy.Message)
		}
		condition := expectCondition(t, newStatus, kubernetesimalv1alpha1.EtcdConditionTypeDatabaseSizeWithinLimit,
			metav1.ConditionFalse, kubernetesimalv1alpha1.EtcdReasonNearLimit)
		if got := databaseNames(condition.Message); len(got) != 1 || got[0] != "etcd-b" {
			t.Errorf("the condition names %v in %q, want etcd-b", got, condition.Message)
		}
	})

	t.Run("[ETCD-233] [ETCD-113] is True with WithinLimit when every counted member is below its warning size, "+
		"by the memory of its EtcdNode object", func(t *testing.T) {
		e, spec, status, c := probedEtcdWithMembers(t, probedMember{name: "etcd-a", id: 1, memory: "8Gi"})
		prober := &Prober{Client: c, EtcdClient: &probedCluster{
			healthy:  true,
			members:  []etcdclient.Member{member("etcd-a")},
			statuses: map[string]etcdclient.Status{urlOf("etcd-a"): {DBSize: gi, DBSizeInUse: 1_000_000_000}},
		}}
		newStatus, err := prober.doReconcile(ctx, e, spec, status)
		if err != nil {
			t.Fatal(err)
		}
		expectCondition(t, newStatus, kubernetesimalv1alpha1.EtcdConditionTypeDatabaseSizeWithinLimit,
			metav1.ConditionTrue, kubernetesimalv1alpha1.EtcdReasonWithinLimit)
		expectCondition(t, newStatus, kubernetesimalv1alpha1.EtcdConditionTypeMembersHealthy,
			metav1.ConditionTrue, kubernetesimalv1alpha1.EtcdReasonMembersHealthy)
	})

	t.Run("[ETCD-233] counts no member that is not set up, whose virtual machine is not the one that it was set up "+
		"in, or that the operator does not run", func(t *testing.T) {
		e, spec, status, c := probedEtcdWithMembers(t,
			probedMember{name: "etcd-a", id: 1, notSetUp: true}, probedMember{name: "etcd-b", id: 2, otherMachine: true})
		alarmed := etcdclient.Status{DBSize: 4 * gi, DBSizeInUse: 3 * gi, SpaceAlarms: []uint64{1, 2, 3}}
		prober := &Prober{Client: c, EtcdClient: &probedCluster{
			healthy: true,
			members: []etcdclient.Member{member("etcd-a"), member("etcd-b"), member("stranger")},
			statuses: map[string]etcdclient.Status{
				urlOf("etcd-a"): alarmed, urlOf("etcd-b"): alarmed, urlOf("stranger"): alarmed,
			},
		}}
		newStatus, err := prober.doReconcile(ctx, e, spec, status)
		if err != nil {
			t.Fatal(err)
		}
		if condition := databaseCondition(newStatus); condition != nil {
			t.Errorf("got the condition %+v, want none without a counted member", condition)
		}
	})

	t.Run("[ETCD-233] keeps the status, the reason, and the message of the stored condition when no member is "+
		"counted", func(t *testing.T) {
		e, spec, status, c := probedEtcdWithMembers(t, probedMember{name: "etcd-a", id: 1})
		stored := metav1.Condition{
			Type: kubernetesimalv1alpha1.EtcdConditionTypeDatabaseSizeWithinLimit, Status: metav1.ConditionFalse,
			Reason: kubernetesimalv1alpha1.EtcdReasonNearLimit, Message: "the stored message",
			ObservedGeneration: testGeneration - 1, LastTransitionTime: metav1.Now(),
		}
		status.Conditions = []metav1.Condition{stored}
		prober := &Prober{Client: c, EtcdClient: &probedCluster{
			healthy: true,
			members: []etcdclient.Member{member("etcd-a")},
			silent:  map[string]bool{urlOf("etcd-a"): true},
		}}
		newStatus, err := prober.doReconcile(ctx, e, spec, status)
		if err != nil {
			t.Fatal(err)
		}
		if condition := databaseCondition(newStatus); condition == nil || *condition != stored {
			t.Errorf("the condition is %+v, want %+v", condition, stored)
		}

		by := "and when the member list is not obtained"
		prober.EtcdClient = &probedCluster{listErr: context.DeadlineExceeded}
		newStatus, _ = prober.doReconcile(ctx, e, spec, status)
		if condition := databaseCondition(newStatus); condition == nil || *condition != stored {
			t.Errorf("%s: the condition is %+v, want %+v", by, condition, stored)
		}
	})

	t.Run("[ETCD-233] [ETCD-235] is False with QuotaExceeded naming the alarmed members by the member IDs that "+
		"their EtcdNode objects record", func(t *testing.T) {
		e, spec, status, c := probedEtcdWithMembers(t,
			probedMember{name: "etcd-a", id: 0x8e9e05c52164694d}, probedMember{name: "etcd-b", id: 0xa1})
		prober := &Prober{Client: c, EtcdClient: &probedCluster{
			healthy: true,
			members: []etcdclient.Member{member("etcd-a"), member("etcd-b")},
			statuses: map[string]etcdclient.Status{
				urlOf("etcd-a"): {DBSize: 2 * gi, DBSizeInUse: 1, SpaceAlarms: []uint64{0xa1}},
				urlOf("etcd-b"): {DBSize: 2 * gi, DBSizeInUse: 1, SpaceAlarms: []uint64{0xa1}},
			},
		}}
		newStatus, err := prober.doReconcile(ctx, e, spec, status)
		if err != nil {
			t.Fatal(err)
		}
		condition := expectCondition(t, newStatus, kubernetesimalv1alpha1.EtcdConditionTypeDatabaseSizeWithinLimit,
			metav1.ConditionFalse, kubernetesimalv1alpha1.EtcdReasonQuotaExceeded)
		if got := databaseNames(condition.Message); len(got) != 1 || got[0] != "etcd-b" {
			t.Errorf("the condition names %v in %q, want etcd-b", got, condition.Message)
		}
	})
}
