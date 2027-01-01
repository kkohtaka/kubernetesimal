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
	"regexp"
	"slices"
	"strconv"
	"strings"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/etcdclient"
)

// maxWarningSize is the largest warning size, in bytes: four fifths of the largest quota of ETCD-231, 8 GiB, rounded
// down.
const maxWarningSize = int64(6871947673)

// The parts of the messages of the condition DatabaseSizeWithinLimit, from which databaseNames reads the names back.
const (
	nearLimitMemberPrefix  = "the database of the member "
	nearLimitMembersPrefix = "the database of the members "
	nearLimitVerb          = " is near "
	nearLimitSuffix        = ": at or above it, or at or above nine tenths of it while the condition is False; " +
		"the cluster may stop answering when the database grows further; spec.virtualMachine.memory gives the " +
		"members more memory"
	quotaPrefix        = "the space alarm of etcd (NOSPACE) is raised"
	quotaMemberPrefix  = quotaPrefix + " for the member "
	quotaMembersPrefix = quotaPrefix + " for the members "
	quotaSuffix        = ": the cluster accepts only reads and deletes until the alarm is disarmed"
)

// warningSizePattern matches the warning size that a message of NearLimit gives after the name of a member, when the
// members that it names have different warning sizes.
var warningSizePattern = regexp.MustCompile(` \(\d+ bytes\)`)

// memberDatabase is what the prober learned of the database of a counted member in one check: the name of the member,
// its memory in bytes, and its answer to the status request.
type memberDatabase struct {
	name   string
	memory int64
	status etcdclient.Status
}

// warningSize returns the warning size of a member of some memory, in bytes: a fifth of the memory, rounded down, and
// at most maxWarningSize.
func warningSize(memory int64) int64 {
	return min(memory/5, maxWarningSize)
}

// databaseReport returns the reason and the message of the condition DatabaseSizeWithinLimit from the answers of the
// counted members, the names of the members that the operator runs by their member IDs, and the stored condition, or
// false when no member is counted (ETCD-233, ETCD-235).
func databaseReport(
	counted []memberDatabase,
	runs map[uint64]string,
	stored *metav1.Condition,
) (string, string, bool) {
	if len(counted) == 0 {
		return "", "", false
	}

	var alarmed []string
	raised := false
	for _, member := range counted {
		for _, id := range member.status.SpaceAlarms {
			raised = true
			if name, ok := runs[id]; ok && !slices.Contains(alarmed, name) {
				alarmed = append(alarmed, name)
			}
		}
	}
	if raised {
		return kubernetesimalv1alpha1.EtcdReasonQuotaExceeded, quotaMessage(alarmed), true
	}

	// While the condition is False with NearLimit, a member keeps it False from nine tenths of its warning size, so
	// every member from there is named, not only those at the warning size. Otherwise a member just below its
	// warning size would leave the message and come back with the next growth, with an event each time (ETCD-235,
	// ETCD-236). The status and the reason are the same either way.
	near := nearMembers(counted, func(inUse, warning int64) bool { return inUse >= warning })
	if stored != nil && stored.Status == metav1.ConditionFalse &&
		stored.Reason == kubernetesimalv1alpha1.EtcdReasonNearLimit {
		near = nearMembers(counted, func(inUse, warning int64) bool { return inUse*10 >= warning*9 })
	}
	if len(near) > 0 {
		return kubernetesimalv1alpha1.EtcdReasonNearLimit, nearLimitMessage(near), true
	}
	return kubernetesimalv1alpha1.EtcdReasonWithinLimit,
		"the database size in use of every counted member is below its warning size", true
}

// nearMembers returns the counted members whose database size in use is near their warning size by a comparison.
func nearMembers(counted []memberDatabase, near func(inUse, warning int64) bool) []memberDatabase {
	var members []memberDatabase
	for _, member := range counted {
		if near(member.status.DBSizeInUse, warningSize(member.memory)) {
			members = append(members, member)
		}
	}
	return members
}

// listNames lists names in English: "a", "a and b", or "a, b, and c".
func listNames(names []string) string {
	switch len(names) {
	case 0:
		return ""
	case 1:
		return names[0]
	case 2:
		return names[0] + " and " + names[1]
	default:
		return strings.Join(names[:len(names)-1], ", ") + ", and " + names[len(names)-1]
	}
}

// nearLimitMessage returns the message of NearLimit for some members: their names in byte order, and their warning
// size once when they share it, or after the name of each of them when they do not.
func nearLimitMessage(members []memberDatabase) string {
	members = slices.Clone(members)
	slices.SortFunc(members, func(a, b memberDatabase) int { return strings.Compare(a.name, b.name) })
	shared := true
	for _, member := range members {
		shared = shared && warningSize(member.memory) == warningSize(members[0].memory)
	}
	names := make([]string, 0, len(members))
	for _, member := range members {
		name := member.name
		if !shared {
			name += " (" + strconv.FormatInt(warningSize(member.memory), 10) + " bytes)"
		}
		names = append(names, name)
	}
	prefix := nearLimitMemberPrefix
	if len(members) > 1 {
		prefix = nearLimitMembersPrefix
	}
	size := "the warning size in use that follows the name of each of them"
	if shared {
		size = "the warning size of " + strconv.FormatInt(warningSize(members[0].memory), 10) + " bytes in use"
	}
	return prefix + listNames(names) + nearLimitVerb + size + nearLimitSuffix
}

// quotaMessage returns the message of QuotaExceeded for the members whose alarm is raised, as far as the operator runs
// them.
func quotaMessage(names []string) string {
	names = slices.Clone(names)
	slices.Sort(names)
	switch len(names) {
	case 0:
		return quotaPrefix + quotaSuffix
	case 1:
		return quotaMemberPrefix + names[0] + quotaSuffix
	default:
		return quotaMembersPrefix + listNames(names) + quotaSuffix
	}
}

// databaseNames returns the names of the members that a message of the condition DatabaseSizeWithinLimit names. A
// message of another form names none.
func databaseNames(message string) []string {
	var list string
	switch {
	case strings.HasPrefix(message, nearLimitMemberPrefix) || strings.HasPrefix(message, nearLimitMembersPrefix):
		list, _, _ = strings.Cut(message, nearLimitVerb)
		list = strings.TrimPrefix(strings.TrimPrefix(list, nearLimitMembersPrefix), nearLimitMemberPrefix)
		list = warningSizePattern.ReplaceAllString(list, "")
	case strings.HasPrefix(message, quotaMemberPrefix) || strings.HasPrefix(message, quotaMembersPrefix):
		list = strings.TrimSuffix(message, quotaSuffix)
		list = strings.TrimPrefix(strings.TrimPrefix(list, quotaMembersPrefix), quotaMemberPrefix)
	default:
		return nil
	}
	var names []string
	for _, field := range strings.Fields(list) {
		field = strings.TrimSuffix(field, ",")
		if field == "" || field == "and" {
			continue
		}
		names = append(names, field)
	}
	return names
}

// notifiesDatabase reports whether a change of the condition DatabaseSizeWithinLimit records the event of ETCD-236:
// when it becomes False, when its reason changes while it is False, and when its message names a member that the
// stored one did not.
func notifiesDatabase(old, current *metav1.Condition) bool {
	if current == nil || current.Status != metav1.ConditionFalse {
		return false
	}
	if old == nil || old.Status != metav1.ConditionFalse || old.Reason != current.Reason {
		return true
	}
	before := databaseNames(old.Message)
	for _, name := range databaseNames(current.Message) {
		if !slices.Contains(before, name) {
			return true
		}
	}
	return false
}

// databaseEventReason returns the reason of the event of ETCD-236 for a reason of the condition.
func databaseEventReason(reason string) string {
	if reason == kubernetesimalv1alpha1.EtcdReasonQuotaExceeded {
		return kubernetesimalv1alpha1.EtcdEventReasonDatabaseQuotaExceeded
	}
	return kubernetesimalv1alpha1.EtcdEventReasonDatabaseNearLimit
}
