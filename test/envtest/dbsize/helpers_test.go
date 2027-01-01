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

package dbsize

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ktypes "k8s.io/apimachinery/pkg/types"
	kubevirtv1 "kubevirt.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
)

// names returns a matcher of a message that names every name of names, and none of others.
func names(names, others []string) types.GomegaMatcher {
	var matchers []types.GomegaMatcher
	for _, name := range names {
		matchers = append(matchers, MatchRegexp(`(^|[ ,(])`+name+`([ ,:)]|$)`))
	}
	for _, name := range others {
		matchers = append(matchers, Not(MatchRegexp(`(^|[ ,(])`+name+`([ ,:)]|$)`)))
	}
	return SatisfyAll(matchers...)
}

// inByteOrder returns a matcher of a message that names the names in the byte order of the names.
func inByteOrder(names []string) types.GomegaMatcher {
	sorted := slices.Clone(names)
	slices.Sort(sorted)
	return WithTransform(func(message string) error {
		last := -1
		for _, name := range sorted {
			i := strings.Index(message, name)
			if i < last {
				return fmt.Errorf("%s comes before the name before it in %q", name, message)
			}
			last = i
		}
		return nil
	}, Succeed())
}

// beNearLimit matches a condition DatabaseSizeWithinLimit that is False with the reason NearLimit, whose message
// names the members of named, in byte order, with the warning size of the default size, and says what ETCD-235 says.
func beNearLimit(named []string) types.GomegaMatcher {
	return And(
		Not(BeNil()),
		HaveField("Status", metav1.ConditionFalse),
		HaveField("Reason", kubernetesimalv1alpha1.EtcdReasonNearLimit),
		HaveField("Message", SatisfyAll(
			names(named, nil), inByteOrder(named), ContainSubstring(strconv.FormatInt(harness.DefaultWarningSize, 10)),
			ContainSubstring("may stop answering"), ContainSubstring("spec.virtualMachine.memory"),
		)),
	)
}

// beQuotaExceeded matches a condition DatabaseSizeWithinLimit that is False with the reason QuotaExceeded, whose
// message names exactly the members of named, in byte order, and says what ETCD-235 says.
func beQuotaExceeded(named, others []string) types.GomegaMatcher {
	return And(
		Not(BeNil()),
		HaveField("Status", metav1.ConditionFalse),
		HaveField("Reason", kubernetesimalv1alpha1.EtcdReasonQuotaExceeded),
		HaveField("Message", SatisfyAll(
			names(named, others), inByteOrder(named), ContainSubstring("reads and deletes"),
			ContainSubstring("disarmed"),
		)),
	)
}

// beWithinLimit matches a condition DatabaseSizeWithinLimit that is True with the reason WithinLimit.
func beWithinLimit() types.GomegaMatcher {
	return And(
		Not(BeNil()),
		HaveField("Status", metav1.ConditionTrue),
		HaveField("Reason", kubernetesimalv1alpha1.EtcdReasonWithinLimit),
	)
}

// nearLimitEvents and quotaEvents return the notes of the events of ETCD-236 for an Etcd object.
func nearLimitEvents(ctx context.Context, e *kubernetesimalv1alpha1.Etcd) func() ([]string, error) {
	return harness.WarningEvents(ctx, e, kubernetesimalv1alpha1.EtcdEventReasonDatabaseNearLimit)
}

func quotaEvents(ctx context.Context, e *kubernetesimalv1alpha1.Etcd) func() ([]string, error) {
	return harness.WarningEvents(ctx, e, kubernetesimalv1alpha1.EtcdEventReasonDatabaseQuotaExceeded)
}

// membershipCalls returns how many requests to add, promote, or remove a member the operator has made to the
// cluster of an Etcd object.
func membershipCalls(ctx context.Context, e *kubernetesimalv1alpha1.Etcd) int {
	cluster := harness.GetClusterAddress(ctx, e)
	count := 0
	for _, method := range []string{
		harness.EtcdMethodAddLearner, harness.EtcdMethodPromote, harness.EtcdMethodMemberRemove,
	} {
		count += len(harness.EtcdCluster.CallsTo(method, cluster))
	}
	return count
}

// commandCounts returns how many commands the operator has run on the machine of each member so far.
func commandCounts(m *harness.MemberModel) map[string]int {
	counts := map[string]int{}
	for _, name := range m.CalledMembers() {
		counts[name] = len(m.CallsOf(name))
	}
	return counts
}

// uidsOf returns the UIDs of the EtcdNode objects and of the virtual machines of a namespace, by kind and name.
func uidsOf(ctx context.Context, namespace string) (map[string]ktypes.UID, error) {
	uids := map[string]ktypes.UID{}
	var nodes kubernetesimalv1alpha1.EtcdNodeList
	if err := harness.K8sClient.List(ctx, &nodes, client.InNamespace(namespace)); err != nil {
		return nil, err
	}
	for i := range nodes.Items {
		uids["EtcdNode/"+nodes.Items[i].Name] = nodes.Items[i].UID
	}
	var vmis kubevirtv1.VirtualMachineInstanceList
	if err := harness.K8sClient.List(ctx, &vmis, client.InNamespace(namespace)); err != nil {
		return nil, err
	}
	for i := range vmis.Items {
		uids["VirtualMachineInstance/"+vmis.Items[i].Name] = vmis.Items[i].UID
	}
	return uids, nil
}

// untouched is what ETCD-237 says the condition does not change: the conditions Ready and MembersHealthy, the phase,
// readyReplicas, the generation of the Etcd object and spec.virtualMachine, the member list, the members that were
// added, the objects of the members, and the commands that ran in their virtual machines.
type untouched struct {
	ready, membersHealthy bool
	phase                 kubernetesimalv1alpha1.EtcdPhase
	readyReplicas         int32
	generation            int64
	virtualMachine        *kubernetesimalv1alpha1.VirtualMachine
	members, added        []string
	membership            int
	uids                  map[string]ktypes.UID
	commands              map[string]int
}

// lookUntouched returns what ETCD-237 says the condition does not change, as it is now.
func lookUntouched(ctx context.Context, m *harness.MemberModel, e *kubernetesimalv1alpha1.Etcd) untouched {
	var current kubernetesimalv1alpha1.Etcd
	ExpectWithOffset(1, harness.K8sClient.Get(ctx, client.ObjectKeyFromObject(e), &current)).To(Succeed())
	uids, err := uidsOf(ctx, e.Namespace)
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
	return untouched{
		ready:          current.Status.IsReady(),
		membersHealthy: current.Status.AreMembersHealthy(),
		phase:          current.Status.Phase,
		readyReplicas:  current.Status.ReadyReplicas,
		generation:     current.Generation,
		virtualMachine: current.Spec.VirtualMachine,
		members:        m.Members(),
		added:          m.Added(),
		membership:     membershipCalls(ctx, e),
		uids:           uids,
		commands:       commandCounts(m),
	}
}
