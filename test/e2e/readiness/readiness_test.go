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

package readiness

import (
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"
)

// The members of the cluster in the failure of issue #432: two members that stay, the member that is being removed,
// and the new member that replaces it.
var (
	stays1 = Member{ID: "1", Started: true, Ready: true}
	stays2 = Member{ID: "2", Started: true, Ready: true}
	// removedStopped is the member that is being removed, after it stopped.
	removedStopped = Member{ID: "3", Started: true}
	// newNotStarted is the new member, before it published its name.
	newNotStarted = Member{ID: "4"}
	// newStarted is the new member, after it published its name and before it was asked again.
	newStarted = Member{ID: "4", Started: true}
	// newReady is the new member, after it answered that it is healthy when it was asked again.
	newReady = Member{ID: "4", Started: true, Ready: true}
	// newUnhealthy is the new member, after it answered that it is not healthy when it was asked again.
	newUnhealthy = Member{ID: "4", Started: true}
)

func TestToAskAgain(t *testing.T) {
	for _, tc := range []struct {
		name           string
		earlier, later []Member
		want           []string
	}{
		{
			name:    "a member that had not started and has started",
			earlier: []Member{stays1, stays2, removedStopped, newNotStarted},
			later:   []Member{stays1, stays2, newStarted},
			want:    []string{"4"},
		},
		{
			name:    "a member that has still not started",
			earlier: []Member{stays1, stays2, removedStopped, newNotStarted},
			later:   []Member{stays1, stays2, newNotStarted},
		},
		{
			name:    "a member that had started already",
			earlier: []Member{stays1, stays2, removedStopped, newStarted},
			later:   []Member{stays1, stays2, newStarted},
		},
		{
			name:    "a member that was not in the earlier list",
			earlier: []Member{stays1, stays2, removedStopped},
			later:   []Member{stays1, stays2, newStarted},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := ToAskAgain(tc.earlier, tc.later); !slices.Equal(got, tc.want) {
				t.Errorf("ToAskAgain() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestOutOfDate(t *testing.T) {
	for _, tc := range []struct {
		name           string
		earlier, later []Member
		want           bool
	}{
		{
			name: "the failure of issue #432: the new member became ready and the old one was removed between " +
				"reading the member list and asking its members",
			earlier: []Member{stays1, stays2, removedStopped, newNotStarted},
			later:   []Member{stays1, stays2, newReady},
			want:    true,
		},
		{
			name:    "a member that had started and is not ready is still in the member list",
			earlier: []Member{stays1, stays2, removedStopped, newNotStarted},
			later:   []Member{stays1, stays2, removedStopped, newReady},
		},
		{
			name:    "the old member is gone while the new one has not started",
			earlier: []Member{stays1, stays2, removedStopped, newNotStarted},
			later:   []Member{stays1, stays2, newNotStarted},
		},
		{
			name:    "the old member is gone while the new one has started and is not healthy",
			earlier: []Member{stays1, stays2, removedStopped, newNotStarted},
			later:   []Member{stays1, stays2, newUnhealthy},
		},
		{
			name: "the remaining members answer that they are not healthy after the leader left, as in issue #367",
			earlier: []Member{
				{ID: "1", Started: true}, {ID: "2", Started: true}, removedStopped, newNotStarted,
			},
			later: []Member{{ID: "1", Started: true}, {ID: "2", Started: true}, newUnhealthy},
		},
		{
			name:    "a member that was ready has left the member list as well",
			earlier: []Member{stays1, stays2, removedStopped, newNotStarted},
			later:   []Member{stays1, newReady},
		},
		{
			name:    "a member that had started was not ready, and no member had not started",
			earlier: []Member{stays1, stays2, removedStopped},
			later:   []Member{stays1, stays2},
		},
		{
			name:    "the new member had started already and was not ready, and is still in the member list",
			earlier: []Member{stays1, stays2, removedStopped, newStarted},
			later:   []Member{stays1, stays2, newReady},
		},
		{
			name:    "the later member list cannot be read",
			earlier: []Member{stays1, stays2, removedStopped, newNotStarted},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := OutOfDate(3, tc.earlier, tc.later); got != tc.want {
				t.Errorf("OutOfDate() = %v, want %v", got, tc.want)
			}
		})
	}
}

// The members of the cluster in the failure of issue #609, by the IDs that they have there: the member that won the
// election, which answered that it has no leader, another remaining member, the old leader that is being removed,
// and the new member, which had started and was ready.
var (
	winnerLeaderless = Member{ID: "rkhrt", Started: true, Leaderless: true}
	// winnerRecovered is the member that won, after it answered that it is healthy when it was asked again.
	winnerRecovered = Member{ID: "rkhrt", Started: true, Leaderless: true, Recovered: true}
	stays           = Member{ID: "v9xgd", Started: true, Ready: true}
	// oldLeaderGone is the old leader, which no longer answered.
	oldLeaderGone = Member{ID: "9w6rr", Started: true}
	newMember     = Member{ID: "7zps5", Started: true, Ready: true}
	// The member list that was read again, after the old leader left it.
	afterRemoval = []Member{{ID: "rkhrt", Started: true}, {ID: "v9xgd", Started: true}, {ID: "7zps5", Started: true}}
)

func TestLeaderChange(t *testing.T) {
	for _, tc := range []struct {
		name           string
		earlier, later []Member
		formerLeader   string
		want           bool
	}{
		{
			name: "the failure of issue #609: a remaining member had no leader while the old leader was removed, and " +
				"was healthy when it was asked again",
			earlier:      []Member{winnerRecovered, stays, oldLeaderGone, newMember},
			later:        afterRemoval,
			formerLeader: "9w6rr",
			want:         true,
		},
		{
			name:         "the member that had no leader was not healthy when it was asked again",
			earlier:      []Member{winnerLeaderless, stays, oldLeaderGone, newMember},
			later:        afterRemoval,
			formerLeader: "9w6rr",
		},
		{
			name: "a remaining member answered another error, as after the leader left in issue #367",
			earlier: []Member{
				winnerRecovered, {ID: "v9xgd", Started: true}, oldLeaderGone, newMember,
			},
			later:        afterRemoval,
			formerLeader: "9w6rr",
		},
		{
			name:         "too few members are ready besides those that had no leader",
			earlier:      []Member{winnerRecovered, stays, oldLeaderGone, {ID: "7zps5"}},
			later:        []Member{{ID: "rkhrt", Started: true}, {ID: "v9xgd", Started: true}, {ID: "7zps5"}},
			formerLeader: "9w6rr",
		},
		{
			name:    "the old leader, which no longer answers, is still in the member list",
			earlier: []Member{winnerRecovered, stays, oldLeaderGone, newMember},
			later: []Member{
				{ID: "rkhrt", Started: true}, {ID: "v9xgd", Started: true}, {ID: "9w6rr", Started: true},
				{ID: "7zps5", Started: true},
			},
			formerLeader: "9w6rr",
		},
		{
			name:         "the leader that the members named before is still in the member list",
			earlier:      []Member{winnerRecovered, stays, oldLeaderGone, newMember},
			later:        afterRemoval,
			formerLeader: "v9xgd",
		},
		{
			name:    "no leader was named before",
			earlier: []Member{winnerRecovered, stays, oldLeaderGone, newMember},
			later:   afterRemoval,
		},
		{
			name: "the old leader itself had no leader while it handed the leadership over, and has left the " +
				"member list since",
			earlier:      []Member{winnerRecovered, stays, {ID: "9w6rr", Started: true, Leaderless: true}, newMember},
			later:        afterRemoval,
			formerLeader: "9w6rr",
			want:         true,
		},
		{
			name:         "no member answered that it has no leader",
			earlier:      []Member{{ID: "rkhrt", Started: true}, stays, oldLeaderGone, newMember},
			later:        afterRemoval,
			formerLeader: "9w6rr",
		},
		{
			name:         "the member list cannot be read again",
			earlier:      []Member{winnerRecovered, stays, oldLeaderGone, newMember},
			formerLeader: "9w6rr",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := LeaderChange(3, tc.earlier, tc.later, tc.formerLeader); got != tc.want {
				t.Errorf("LeaderChange() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestParseHealth(t *testing.T) {
	for _, tc := range []struct {
		name        string
		ok          bool
		response    string
		wantHealthy bool
		wantReason  string
	}{
		{name: "healthy", ok: true, response: `{"health":"true","reason":""}`, wantHealthy: true},
		{
			name: "no leader, as in issue #609", ok: true, response: `{"health":"false","reason":"RAFT NO LEADER"}`,
			wantReason: NoLeader,
		},
		{
			name: "another reason, as in issue #367", ok: true,
			response:   `{"health":"false","reason":"RANGE ERROR:etcdserver: leader changed"}`,
			wantReason: "RANGE ERROR:etcdserver: leader changed",
		},
		{name: "a failed request", response: "curl: (7) Failed to connect"},
		{name: "a failed request whose output looks like an answer", response: `{"health":"true"}`},
		{name: "not an answer of the health check", ok: true, response: "curl: (56) OpenSSL SSL_read"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			healthy, reason := ParseHealth(tc.ok, tc.response)
			if healthy != tc.wantHealthy || reason != tc.wantReason {
				t.Errorf("ParseHealth() = %v, %q, want %v, %q", healthy, reason, tc.wantHealthy, tc.wantReason)
			}
		})
	}
}

// TestAskAgainIfLeaderless runs the line of AskAgainIfLeaderless with sh, after a line that sets response as the
// requests of the end-to-end tests do, and before another line and the wait at the end of their script.
func TestAskAgainIfLeaderless(t *testing.T) {
	const delay = 1500 * time.Millisecond
	if line := AskAgainIfLeaderless(delay, "echo AGAIN"); !strings.Contains(line, "sleep 1;") {
		t.Errorf("AskAgainIfLeaderless() = %q, want the delay rounded down to sleep 1", line)
	}
	for _, tc := range []struct {
		name     string
		response string
		want     string
	}{
		{
			name:     "no leader: asked again in the background, after the delay",
			response: `{"health":"false","reason":"RAFT NO LEADER"}`,
			want:     "NEXT\nAGAIN\n",
		},
		{name: "healthy: not asked again", response: `{"health":"true","reason":""}`, want: "NEXT\n"},
		{
			name:     "another reason: not asked again",
			response: `{"health":"false","reason":"RANGE ERROR:etcdserver: leader changed"}`,
			want:     "NEXT\n",
		},
		{
			name:     "a failed request that names the reason elsewhere: not asked again",
			response: "curl: (56) RAFT NO LEADER",
			want:     "NEXT\n",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			script := "response=$(printf '%s' '" + tc.response + "')\n" + AskAgainIfLeaderless(delay, "echo AGAIN") +
				"echo NEXT\nwait\n"
			start := time.Now()
			// sh reads the script from its standard input.
			sh := exec.Command("sh")
			sh.Stdin = strings.NewReader(script)
			out, err := sh.CombinedOutput()
			elapsed := time.Since(start)
			if err != nil {
				t.Fatalf("the script failed: %v\n%s\n%s", err, script, out)
			}
			if string(out) != tc.want {
				t.Errorf("the script printed %q, want %q\n%s", out, tc.want, script)
			}
			if asked := strings.Contains(tc.want, "AGAIN"); asked && elapsed < time.Second {
				t.Errorf("the member was asked again after %v, before the delay of one second", elapsed)
			} else if !asked && elapsed >= time.Second {
				t.Errorf("the script took %v without asking again", elapsed)
			}
		})
	}
}
