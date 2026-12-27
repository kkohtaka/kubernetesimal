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

// Package readiness decides whether an end-to-end test that counted fewer ready etcd members than it expected looked
// at a member list that was already out of date when the members were asked.
//
// The test reads the member list of a cluster first and asks each member of that list whether it is ready after
// that. While a member is replaced, the operator may make a new member ready and remove an old one between those two
// requests. The test then counts the new member as not ready, because the list it read had no client URL for it yet,
// and the old member as not ready, because it has already stopped, although no moment had that few ready members.
//
// It also decides whether such an observation is the moment without a leader that ETCD-061 allows, while the members
// elect a new leader after the operator removed the old one.
package readiness

import (
	"encoding/json"
	"fmt"
	"time"
)

// NoLeader is the reason with which the health check of etcd answers while the member knows no leader.
const NoLeader = "RAFT NO LEADER"

// ParseHealth reports whether a response to the health check of etcd says that the member is healthy, and the reason
// that it gives if it does not. ok is whether the request succeeded. A response that is not an answer of the health
// check is not healthy, with no reason.
func ParseHealth(ok bool, response string) (healthy bool, reason string) {
	var health struct {
		Health string `json:"health"`
		Reason string `json:"reason"`
	}
	if !ok || json.Unmarshal([]byte(response), &health) != nil {
		return false, ""
	}
	return health.Health == "true", health.Reason
}

// AskAgainIfLeaderless returns a line of shell that runs the command again, in the background, delay after the line
// runs, if the shell variable response holds an answer of the health check with NoLeader. delay is rounded down to
// whole seconds, which is what sleep takes everywhere. The script that runs the line has to wait for the command at
// its end.
func AskAgainIfLeaderless(delay time.Duration, again string) string {
	return fmt.Sprintf("case \"${response}\" in *'\"reason\":\"%s\"'*) (sleep %d; %s) & ;; esac\n", NoLeader,
		int(delay/time.Second), again)
}

// Member is one member of a member list, with what it answered when it was asked whether it is ready.
type Member struct {
	// ID is what the cluster knows the member by.
	ID string
	// Started is whether the member had started when the member list was read: it has a name and advertises a client
	// URL that can be asked.
	Started bool
	// Ready is whether the member answered that it is healthy. It is false for a member that was not asked.
	Ready bool
	// Leaderless is whether the member answered that it is not healthy because it has no leader, with NoLeader.
	Leaderless bool
	// Recovered is whether a Leaderless member answered that it is healthy when it was asked again, two seconds after
	// it answered that it has no leader.
	Recovered bool
}

// ToAskAgain returns the IDs of the members of the second member list, later, that had not started in the first
// member list, earlier, and have started since. Only those need to be asked again before OutOfDate can tell.
func ToAskAgain(earlier, later []Member) []string {
	notStarted := map[string]bool{}
	for _, m := range earlier {
		if !m.Started {
			notStarted[m.ID] = true
		}
	}
	var ids []string
	for _, m := range later {
		if m.Started && notStarted[m.ID] {
			ids = append(ids, m.ID)
		}
	}
	return ids
}

// OutOfDate reports whether an observation in which fewer than replicas members of the member list earlier were
// ready came from a member list that was already out of date, and should not count. later is the member list that
// was read after the members of earlier answered, with Ready set for the members that ToAskAgain returned and that
// answered that they are healthy when they were asked again.
//
// The observation is out of date only if both of these hold:
//
//   - Every member of earlier that had started and was not ready has left later. It was removed, rather than having
//     failed while it was still a member.
//   - The members of earlier that were ready and are still in later, together with the members of earlier that had
//     not started then and have started and answer that they are healthy now, are at least replicas.
//
// In any other case, the observation counts as fewer than replicas ready members. later is nil if it could not be
// read, and the observation then counts as well.
func OutOfDate(replicas int, earlier, later []Member) bool {
	inLater := map[string]Member{}
	for _, m := range later {
		inLater[m.ID] = m
	}
	ready := 0
	for _, m := range earlier {
		now, listed := inLater[m.ID]
		switch {
		case m.Started && !m.Ready:
			if listed {
				return false
			}
		case m.Ready:
			if listed {
				ready++
			}
		case listed && now.Started && now.Ready:
			ready++
		}
	}
	return ready >= replicas
}

// LeaderChange reports whether an observation that OutOfDate counts is the election of a new leader that follows the
// removal of the old leader, which ETCD-061 allows, and should not count either. earlier and later are as OutOfDate
// takes them, and formerLeader is the ID of the leader that the members named before the observation, or empty if
// none was named.
//
// The observation is the election of a new leader only if all of these hold:
//
//   - At least one member of earlier answered that it has no leader.
//   - The former leader is known, and has left later: it was removed.
//   - Every member of earlier that answered that it has no leader either was healthy when it was asked again, or has
//     left later as well, as the old leader does when it answers while it hands the leadership over.
//   - OutOfDate holds when the members that were healthy when they were asked again count as ready. So every other
//     member that had started and was not ready has left later, and enough members are ready.
//
// In any other case, the observation counts as fewer than replicas ready members, as it does when later is nil
// because it could not be read.
func LeaderChange(replicas int, earlier, later []Member, formerLeader string) bool {
	if later == nil || formerLeader == "" {
		return false
	}
	for _, m := range later {
		if m.ID == formerLeader {
			return false
		}
	}
	leaderless := false
	counted := make([]Member, len(earlier))
	for i, m := range earlier {
		counted[i] = m
		if m.Leaderless {
			leaderless = true
			counted[i].Ready = m.Recovered
		}
	}
	return leaderless && OutOfDate(replicas, counted, later)
}
