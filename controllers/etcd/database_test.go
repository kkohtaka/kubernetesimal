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
	"slices"
	"strconv"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/etcdclient"
)

const (
	gi = int64(1) << 30
	// defaultWarning is the warning size of a member of the default size, 2Gi, as the term gives it.
	defaultWarning = int64(429496729)
	// defaultNineTenths is the smallest size in use that is at or above nine tenths of defaultWarning, which is
	// 386547056.1 bytes.
	defaultNineTenths = int64(386547057)
)

func TestTheWarningSizeOfAMember(t *testing.T) {
	for _, tc := range []struct {
		name   string
		memory int64
		want   int64
	}{
		{name: "a fifth of the default size, rounded down", memory: 2 * gi, want: defaultWarning},
		{name: "a fifth of 3Gi, rounded down", memory: 3 * gi, want: 644245094},
		{name: "a fifth of 8Gi, rounded down", memory: 8 * gi, want: 1717986918},
		{name: "a fifth of 32Gi, rounded down, which is the cap", memory: 32 * gi, want: 6871947673},
		{name: "the cap for 40Gi", memory: 40 * gi, want: 6871947673},
		{name: "the cap for 256Gi", memory: 256 * gi, want: 6871947673},
	} {
		t.Run("[ETCD-233] "+tc.name, func(t *testing.T) {
			if got := warningSize(tc.memory); got != tc.want {
				t.Errorf("warningSize(%d) = %d, want %d", tc.memory, got, tc.want)
			}
		})
	}
}

// inUse returns the answer of a counted member of some memory whose database size in use is some bytes, and whose
// database file is twice that.
func inUse(name string, memory, bytes int64, alarms ...uint64) memberDatabase {
	return memberDatabase{name: name, memory: memory, status: etcdclient.Status{
		DBSize: 2 * bytes, DBSizeInUse: bytes, SpaceAlarms: alarms,
	}}
}

// stored returns a stored condition DatabaseSizeWithinLimit of a reason, with the message that databaseReport gives
// for it with some answers.
func stored(t *testing.T, reason string, counted ...memberDatabase) *metav1.Condition {
	t.Helper()
	status := metav1.ConditionFalse
	if reason == kubernetesimalv1alpha1.EtcdReasonWithinLimit {
		status = metav1.ConditionTrue
	}
	condition := &metav1.Condition{
		Type: kubernetesimalv1alpha1.EtcdConditionTypeDatabaseSizeWithinLimit, Status: status, Reason: reason,
	}
	if len(counted) > 0 {
		gotReason, message, ok := databaseReport(counted, nil, nil)
		if !ok || gotReason != reason {
			t.Fatalf("the answers give %q, %v, want %q", gotReason, ok, reason)
		}
		condition.Message = message
	}
	return condition
}

func TestTheReasonOfTheConditionDatabaseSizeWithinLimit(t *testing.T) {
	a, b, c := "etcd-a", "etcd-b", "etcd-c"
	runs := map[uint64]string{1: a, 2: b, 3: c}
	for _, tc := range []struct {
		name    string
		counted []memberDatabase
		stored  func(t *testing.T) *metav1.Condition
		want    string
		names   []string
	}{
		{
			name:    "WithinLimit when the size in use is below the warning size",
			counted: []memberDatabase{inUse(a, 2*gi, defaultWarning-1)},
			want:    kubernetesimalv1alpha1.EtcdReasonWithinLimit,
		},
		{
			name:    "NearLimit when the size in use is at the warning size",
			counted: []memberDatabase{inUse(a, 2*gi, defaultWarning)},
			want:    kubernetesimalv1alpha1.EtcdReasonNearLimit,
			names:   []string{a},
		},
		{
			name:    "NearLimit when the size in use is above the warning size",
			counted: []memberDatabase{inUse(a, 2*gi, gi)},
			want:    kubernetesimalv1alpha1.EtcdReasonNearLimit,
			names:   []string{a},
		},
		{
			name:    "WithinLimit at nine tenths of the warning size when the condition was True",
			counted: []memberDatabase{inUse(a, 2*gi, defaultNineTenths)},
			stored: func(t *testing.T) *metav1.Condition {
				return stored(t, kubernetesimalv1alpha1.EtcdReasonWithinLimit)
			},
			want: kubernetesimalv1alpha1.EtcdReasonWithinLimit,
		},
		{
			name:    "NearLimit at nine tenths of the warning size when the condition was False with NearLimit",
			counted: []memberDatabase{inUse(a, 2*gi, defaultNineTenths)},
			stored: func(t *testing.T) *metav1.Condition {
				return stored(t, kubernetesimalv1alpha1.EtcdReasonNearLimit, inUse(a, 2*gi, defaultWarning))
			},
			want:  kubernetesimalv1alpha1.EtcdReasonNearLimit,
			names: []string{a},
		},
		{
			name:    "WithinLimit just below nine tenths of the warning size when the condition was False with NearLimit",
			counted: []memberDatabase{inUse(a, 2*gi, defaultNineTenths-1)},
			stored: func(t *testing.T) *metav1.Condition {
				return stored(t, kubernetesimalv1alpha1.EtcdReasonNearLimit, inUse(a, 2*gi, defaultWarning))
			},
			want: kubernetesimalv1alpha1.EtcdReasonWithinLimit,
		},
		{
			name:    "WithinLimit at nine tenths of the warning size when the condition was False with QuotaExceeded",
			counted: []memberDatabase{inUse(a, 2*gi, defaultNineTenths)},
			stored: func(t *testing.T) *metav1.Condition {
				return stored(t, kubernetesimalv1alpha1.EtcdReasonQuotaExceeded, inUse(a, 2*gi, 1, 1))
			},
			want: kubernetesimalv1alpha1.EtcdReasonWithinLimit,
		},
		{
			name:    "WithinLimit when the condition was absent and the size in use is at nine tenths",
			counted: []memberDatabase{inUse(a, 2*gi, defaultNineTenths)},
			want:    kubernetesimalv1alpha1.EtcdReasonWithinLimit,
		},
		{
			name: "NearLimit for the member that is judged by the earlier, smaller memory while members of two " +
				"sizes exist",
			counted: []memberDatabase{inUse(a, 8*gi, 500_000_000), inUse(b, 2*gi, 500_000_000)},
			want:    kubernetesimalv1alpha1.EtcdReasonNearLimit,
			names:   []string{b},
		},
		{
			name:    "WithinLimit when every member has enough memory for the size in use",
			counted: []memberDatabase{inUse(a, 8*gi, 500_000_000), inUse(b, 8*gi, 500_000_000)},
			want:    kubernetesimalv1alpha1.EtcdReasonWithinLimit,
		},
		{
			name: "NearLimit for the members at the warning size, not for those at nine tenths, when the " +
				"condition was True",
			counted: []memberDatabase{
				inUse(c, 2*gi, defaultWarning), inUse(a, 2*gi, defaultNineTenths), inUse(b, 2*gi, gi),
			},
			want:  kubernetesimalv1alpha1.EtcdReasonNearLimit,
			names: []string{b, c},
		},
		{
			name:    "QuotaExceeded when an answer lists the space alarm, before the warning size",
			counted: []memberDatabase{inUse(a, 2*gi, gi, 2), inUse(b, 2*gi, gi, 2)},
			want:    kubernetesimalv1alpha1.EtcdReasonQuotaExceeded,
			names:   []string{b},
		},
		{
			name: "QuotaExceeded naming every member whose alarm is listed, from the answer of one member, when " +
				"the size in use is small",
			counted: []memberDatabase{inUse(a, 2*gi, 1), inUse(b, 2*gi, 1, 3, 1)},
			want:    kubernetesimalv1alpha1.EtcdReasonQuotaExceeded,
			names:   []string{a, c},
		},
		{
			name:    "QuotaExceeded naming no member when the alarm names a member that the operator does not run",
			counted: []memberDatabase{inUse(a, 2*gi, 1, 99)},
			want:    kubernetesimalv1alpha1.EtcdReasonQuotaExceeded,
		},
	} {
		t.Run("[ETCD-233] [ETCD-113] [ETCD-235] "+tc.name, func(t *testing.T) {
			var old *metav1.Condition
			if tc.stored != nil {
				old = tc.stored(t)
			}
			reason, message, ok := databaseReport(tc.counted, runs, old)
			if !ok {
				t.Fatal("got no condition, want one")
			}
			if reason != tc.want {
				t.Errorf("the reason is %q, want %q; the message is %q", reason, tc.want, message)
			}
			if reason == kubernetesimalv1alpha1.EtcdReasonWithinLimit {
				return
			}
			if got := databaseNames(message); !slices.Equal(got, tc.names) {
				t.Errorf("the message %q names %v, want %v", message, got, tc.names)
			}
		})
	}
}

func TestNoConditionWithoutACountedMember(t *testing.T) {
	t.Run("[ETCD-233] no condition when no member is counted, whatever was stored", func(t *testing.T) {
		for _, old := range []*metav1.Condition{
			nil,
			stored(t, kubernetesimalv1alpha1.EtcdReasonWithinLimit),
			stored(t, kubernetesimalv1alpha1.EtcdReasonNearLimit, inUse("etcd-a", 2*gi, gi)),
		} {
			if reason, message, ok := databaseReport(nil, map[uint64]string{1: "etcd-a"}, old); ok {
				t.Errorf("got %q with %q for the stored condition %+v, want none", reason, message, old)
			}
		}
	})
}

// expectInOrder fails unless a message names every name, in that order.
func expectInOrder(t *testing.T, message string, names ...string) {
	t.Helper()
	last := -1
	for _, name := range names {
		i := strings.Index(message, name)
		if i < 0 {
			t.Errorf("the message %q does not name %s", message, name)
			continue
		}
		if i < last {
			t.Errorf("the message %q names %s out of the byte order of %v", message, name, names)
		}
		last = i
	}
}

func TestTheMessageOfTheConditionDatabaseSizeWithinLimit(t *testing.T) {
	t.Run("[ETCD-235] NearLimit names the members in the byte order of their names, with their warning size, and "+
		"says what may happen and what gives more memory", func(t *testing.T) {
		_, message, _ := databaseReport([]memberDatabase{
			inUse("etcd-9", 2*gi, gi), inUse("etcd-10", 2*gi, gi), inUse("etcd-B", 2*gi, gi),
		}, nil, nil)
		expectInOrder(t, message, "etcd-10", "etcd-9", "etcd-B")
		for _, want := range []string{
			strconv.FormatInt(defaultWarning, 10), "may stop answering", "grows further",
			"spec.virtualMachine.memory",
		} {
			if !strings.Contains(message, want) {
				t.Errorf("the message %q does not say %q", message, want)
			}
		}
	})

	t.Run("[ETCD-235] NearLimit gives each member its own warning size while members of two sizes are named",
		func(t *testing.T) {
			_, message, _ := databaseReport([]memberDatabase{
				inUse("etcd-b", 3*gi, gi), inUse("etcd-a", 2*gi, gi),
			}, nil, nil)
			expectInOrder(t, message, "etcd-a", strconv.FormatInt(defaultWarning, 10), "etcd-b", "644245094")
			if got := databaseNames(message); !slices.Equal(got, []string{"etcd-a", "etcd-b"}) {
				t.Errorf("the message %q names %v", message, got)
			}
		})

	t.Run("[ETCD-235] NearLimit holds no current size, and does not change with it", func(t *testing.T) {
		_, first, _ := databaseReport([]memberDatabase{inUse("etcd-a", 2*gi, 987654321)}, nil, nil)
		old := &metav1.Condition{Status: metav1.ConditionFalse, Reason: kubernetesimalv1alpha1.EtcdReasonNearLimit,
			Message: first}
		_, second, _ := databaseReport([]memberDatabase{inUse("etcd-a", 2*gi, defaultNineTenths)}, nil, old)
		if first != second {
			t.Errorf("the message changed from %q to %q with the size in use", first, second)
		}
		for _, size := range []string{"987654321", "1975308642", strconv.FormatInt(defaultNineTenths, 10)} {
			if strings.Contains(first, size) || strings.Contains(second, size) {
				t.Errorf("a message holds the size %s: %q, %q", size, first, second)
			}
		}
	})

	t.Run("[ETCD-235] QuotaExceeded names the alarmed members that the operator runs, in byte order, and says "+
		"that the cluster accepts only reads and deletes until the alarm is disarmed", func(t *testing.T) {
		_, message, _ := databaseReport([]memberDatabase{inUse("etcd-9", 2*gi, gi, 3, 1, 2)},
			map[uint64]string{1: "etcd-9", 2: "etcd-10", 3: "etcd-B"}, nil)
		expectInOrder(t, message, "etcd-10", "etcd-9", "etcd-B")
		for _, want := range []string{"reads and deletes", "disarmed"} {
			if !strings.Contains(message, want) {
				t.Errorf("the message %q does not say %q", message, want)
			}
		}
		for _, size := range []string{strconv.FormatInt(gi, 10), strconv.FormatInt(2*gi, 10)} {
			if strings.Contains(message, size) {
				t.Errorf("the message %q holds the size %s", message, size)
			}
		}
	})
}

func TestNamesAreReadBackFromTheMessage(t *testing.T) {
	runs := map[uint64]string{1: "etcd-a", 2: "etcd-b", 3: "etcd-c"}
	for _, tc := range []struct {
		name    string
		counted []memberDatabase
		want    []string
	}{
		{name: "one member", counted: []memberDatabase{inUse("etcd-a", 2*gi, gi)}, want: []string{"etcd-a"}},
		{
			name:    "two members",
			counted: []memberDatabase{inUse("etcd-b", 2*gi, gi), inUse("etcd-a", 2*gi, gi)},
			want:    []string{"etcd-a", "etcd-b"},
		},
		{
			name: "three members of two sizes",
			counted: []memberDatabase{
				inUse("etcd-c", 2*gi, gi), inUse("etcd-a", 2*gi, gi), inUse("etcd-b", 4*gi, gi),
			},
			want: []string{"etcd-a", "etcd-b", "etcd-c"},
		},
		{
			name:    "the alarm of three members",
			counted: []memberDatabase{inUse("etcd-a", 2*gi, 1, 3, 2, 1)},
			want:    []string{"etcd-a", "etcd-b", "etcd-c"},
		},
		{name: "the alarm of no member that the operator runs", counted: []memberDatabase{inUse("etcd-a", 2*gi, 1, 9)}},
	} {
		t.Run("[ETCD-236] "+tc.name, func(t *testing.T) {
			_, message, _ := databaseReport(tc.counted, runs, nil)
			if got := databaseNames(message); !slices.Equal(got, tc.want) {
				t.Errorf("databaseNames(%q) = %v, want %v", message, got, tc.want)
			}
		})
	}
	t.Run("[ETCD-236] no names from another message", func(t *testing.T) {
		for _, message := range []string{"", "the database size in use is within the warning size of every member"} {
			if got := databaseNames(message); len(got) != 0 {
				t.Errorf("databaseNames(%q) = %v, want none", message, got)
			}
		}
	})
}

func TestAnEventIsRecordedWhenTheConditionBecomesFalseOrNamesANewMember(t *testing.T) {
	near := func(names ...string) *metav1.Condition {
		var counted []memberDatabase
		for _, name := range names {
			counted = append(counted, inUse(name, 2*gi, gi))
		}
		return stored(t, kubernetesimalv1alpha1.EtcdReasonNearLimit, counted...)
	}
	alarm := stored(t, kubernetesimalv1alpha1.EtcdReasonQuotaExceeded, inUse("etcd-a", 2*gi, 1, 9))
	within := stored(t, kubernetesimalv1alpha1.EtcdReasonWithinLimit)
	for _, tc := range []struct {
		name     string
		old, new *metav1.Condition
		want     bool
	}{
		{name: "when the condition appears as False", old: nil, new: near("etcd-a"), want: true},
		{name: "when the condition becomes False", old: within, new: near("etcd-a"), want: true},
		{name: "when the reason changes while it is False", old: near("etcd-a"), new: alarm, want: true},
		{name: "when the reason changes back while it is False", old: alarm, new: near("etcd-a"), want: true},
		{name: "when the message names a new member", old: near("etcd-a"), new: near("etcd-a", "etcd-b"), want: true},
		{name: "not for the same members", old: near("etcd-a", "etcd-b"), new: near("etcd-a", "etcd-b")},
		{name: "not for fewer members", old: near("etcd-a", "etcd-b"), new: near("etcd-b")},
		{name: "not when the condition becomes True", old: near("etcd-a"), new: within},
		{name: "not when the condition appears as True", old: nil, new: within},
		{name: "not when there is no condition", old: near("etcd-a"), new: nil},
	} {
		t.Run("[ETCD-236] "+tc.name, func(t *testing.T) {
			if got := notifiesDatabase(tc.old, tc.new); got != tc.want {
				t.Errorf("notifiesDatabase() = %v, want %v", got, tc.want)
			}
		})
	}
}

// percentOf returns the given percent of the warning size of a member of the default size, in bytes.
func percentOf(percent int64) int64 {
	return defaultWarning * percent / 100
}

// conditionOf returns the condition DatabaseSizeWithinLimit that databaseReport gives for some answers and a stored
// condition, as the prober stores it.
func conditionOf(t *testing.T, counted []memberDatabase, old *metav1.Condition) *metav1.Condition {
	t.Helper()
	reason, message, ok := databaseReport(counted, nil, old)
	if !ok {
		t.Fatal("got no condition, want one")
	}
	status := metav1.ConditionFalse
	if reason == kubernetesimalv1alpha1.EtcdReasonWithinLimit {
		status = metav1.ConditionTrue
	}
	return &metav1.Condition{
		Type:   kubernetesimalv1alpha1.EtcdConditionTypeDatabaseSizeWithinLimit,
		Status: status, Reason: reason, Message: message,
	}
}

func TestNearLimitNamesEveryMemberAtNineTenthsWhileItIsFalse(t *testing.T) {
	t.Run("[ETCD-233] [ETCD-235] names a member at nine tenths of its warning size beside one at the warning size, "+
		"while the condition is False with NearLimit", func(t *testing.T) {
		old := conditionOf(t, []memberDatabase{inUse("etcd-a", 2*gi, percentOf(101))}, nil)
		current := conditionOf(t, []memberDatabase{
			inUse("etcd-a", 2*gi, percentOf(101)), inUse("etcd-b", 2*gi, percentOf(99)),
			inUse("etcd-c", 2*gi, defaultNineTenths-1),
		}, old)
		if current.Reason != kubernetesimalv1alpha1.EtcdReasonNearLimit {
			t.Fatalf("the reason is %q, want NearLimit", current.Reason)
		}
		if got := databaseNames(current.Message); !slices.Equal(got, []string{"etcd-a", "etcd-b"}) {
			t.Errorf("the message %q names %v, want etcd-a and etcd-b", current.Message, got)
		}
	})

	t.Run("[ETCD-233] [ETCD-235] names only the members at the warning size while the condition is not False with "+
		"NearLimit", func(t *testing.T) {
		counted := []memberDatabase{inUse("etcd-a", 2*gi, percentOf(101)), inUse("etcd-b", 2*gi, percentOf(99))}
		for _, old := range []*metav1.Condition{nil, stored(t, kubernetesimalv1alpha1.EtcdReasonWithinLimit)} {
			current := conditionOf(t, counted, old)
			if got := databaseNames(current.Message); !slices.Equal(got, []string{"etcd-a"}) {
				t.Errorf("the message %q names %v, want etcd-a", current.Message, got)
			}
		}
	})
}

func TestNoEventWithEachCompactionOfSeveralMembers(t *testing.T) {
	t.Run("[ETCD-236] [ETCD-233] records no further event while the sizes in use of two members go up and down "+
		"around their warning size with the compactions", func(t *testing.T) {
		check := func(a, b int64) []memberDatabase {
			return []memberDatabase{inUse("etcd-a", 2*gi, percentOf(a)), inUse("etcd-b", 2*gi, percentOf(b))}
		}
		// The first two checks bring the condition to name both members; the compactions follow.
		steps := [][]memberDatabase{check(101, 99), check(101, 101)}
		for range 5 {
			steps = append(steps, check(95, 95), check(101, 99), check(101, 101))
		}
		var old *metav1.Condition
		var events []int
		for i, counted := range steps {
			current := conditionOf(t, counted, old)
			if current.Reason != kubernetesimalv1alpha1.EtcdReasonNearLimit {
				t.Fatalf("check %d: the reason is %q, want NearLimit", i+1, current.Reason)
			}
			if notifiesDatabase(old, current) {
				events = append(events, i+1)
			}
			old = current
		}
		if len(events) > 2 || events[0] != 1 {
			t.Errorf("events were recorded in the checks %v, want one when the condition became False and at "+
				"most one more when it came to name the second member", events)
		}
	})
}
