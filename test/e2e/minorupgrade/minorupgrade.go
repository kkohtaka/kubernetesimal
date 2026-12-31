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

// Package minorupgrade decides, from what the end-to-end test of an update of etcd to the next minor version
// recorded, whether the update was carried out as ETCD-207 and ETCD-208 of docs/specs/etcd/spec.md say: which
// versions to update between, whether every new member joined the cluster as a learner and was promoted afterwards,
// whether the cluster version that the members reported stayed where it had to, and whether every member answers with
// the new version at the end.
package minorupgrade

import (
	"bufio"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/kkohtaka/kubernetesimal/etcdrelease"
)

// NotDecided is what etcd answers for the cluster version in /version while the member does not know it yet, as a
// member that has just started does before it has caught up with the cluster.
const NotDecided = "not_decided"

// Latest returns the latest of the versions that is of the minor version minor, such as "3.6", and whether there is
// one.
func Latest(versions []string, minor string) (string, bool) {
	latest := ""
	for _, v := range versions {
		m, ok := etcdrelease.MinorVersion(v)
		if !ok || m != minor {
			continue
		}
		if c, ok := etcdrelease.CompareVersions(v, latest); latest == "" || (ok && c > 0) {
			latest = v
		}
	}
	return latest, latest != ""
}

// NextMinor returns the minor version that follows minor, such as "3.7" for "3.6".
func NextMinor(minor string) (string, bool) {
	major, rest, ok := strings.Cut(minor, ".")
	if !ok {
		return "", false
	}
	n, err := strconv.Atoi(rest)
	if err != nil || n < 0 {
		return "", false
	}
	if _, err := strconv.Atoi(major); err != nil {
		return "", false
	}
	return fmt.Sprintf("%s.%d", major, n+1), true
}

// Versions returns the versions that an update from the minor version minor goes between: the latest supported
// version of minor, and the latest supported version of the minor version after it.
func Versions(supported []string, minor string) (from, to string, err error) {
	from, ok := Latest(supported, minor)
	if !ok {
		return "", "", fmt.Errorf("no supported version of etcd is of the minor version %q", minor)
	}
	next, ok := NextMinor(minor)
	if !ok {
		return "", "", fmt.Errorf("%q is not a minor version such as 3.6", minor)
	}
	to, ok = Latest(supported, next)
	if !ok {
		return "", "", fmt.Errorf("no supported version of etcd is of the minor version %s, after %s", next, minor)
	}
	return from, to, nil
}

// ClusterVersionOf returns the cluster version that etcd reports for a cluster whose members run versions of the
// minor version of version: the minor version with the patch version 0, such as "3.6.0" for "3.6.18".
func ClusterVersionOf(version string) (string, bool) {
	minor, ok := etcdrelease.MinorVersion(version)
	if !ok {
		return "", false
	}
	return minor + ".0", true
}

// ListedMember is one entry of a member list.
type ListedMember struct {
	ID        string `json:"ID"`
	Name      string `json:"name"`
	IsLearner bool   `json:"isLearner"`
}

// MemberList is one member list that the test read, in the order in which it read them.
type MemberList struct {
	// At is when the list was asked for, in seconds by the clock of the Pod that asked.
	At      int64
	Members []ListedMember
}

// ParseMemberLists reads the member lists that the recorder of the test wrote, one a line: the time in seconds, then
// the answer of etcd to a request for the member list. A line whose answer is not a member list, because the request
// failed, is skipped and counted.
func ParseMemberLists(recorded string) (lists []MemberList, failed int, err error) {
	scanner := bufio.NewScanner(strings.NewReader(recorded))
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		at, answer, _ := strings.Cut(line, " ")
		seconds, perr := strconv.ParseInt(at, 10, 64)
		if perr != nil {
			return nil, 0, fmt.Errorf("the line %q does not begin with a time", line)
		}
		var list struct {
			Members []ListedMember `json:"members"`
		}
		if json.Unmarshal([]byte(answer), &list) != nil || len(list.Members) == 0 {
			failed++
			continue
		}
		lists = append(lists, MemberList{At: seconds, Members: list.Members})
	}
	return lists, failed, scanner.Err()
}

// Joining is how one member appeared in the member lists.
type Joining struct {
	ID string
	// Name is the name that the member had in the member lists, once it had started.
	Name string
	// FirstSeen is the index of the first member list that has the member, and FirstAsLearner whether the member
	// was a learner in it.
	FirstSeen      int
	FirstAsLearner bool
	// PromotedAt is the index of the first member list after one in which the member was a learner that has the
	// member as a voting member, or -1.
	PromotedAt int
}

// Joinings returns how each member appeared in the member lists, by ID. A member that has not started has no name
// in the member list; its name is the one that it has in a later list.
func Joinings(lists []MemberList) map[string]*Joining {
	joinings := map[string]*Joining{}
	for i, list := range lists {
		for _, m := range list.Members {
			j, ok := joinings[m.ID]
			if !ok {
				j = &Joining{ID: m.ID, FirstSeen: i, FirstAsLearner: m.IsLearner, PromotedAt: -1}
				joinings[m.ID] = j
			}
			if m.Name != "" {
				j.Name = m.Name
			}
			if !m.IsLearner && j.PromotedAt < 0 && i > j.FirstSeen && j.FirstAsLearner {
				j.PromotedAt = i
			}
		}
	}
	return joinings
}

// CheckLearners checks ETCD-151 as ETCD-207 asks for it, for the members that the update created, by name: each of
// them is in the member lists, is a learner in the first list that has it, and a voting member in a later one. It
// returns what broke, one problem a member, sorted. A member that was in the first member list that was read cannot
// be judged, since it may have been added before, and is reported too.
func CheckLearners(lists []MemberList, created []string) []string {
	joinings := Joinings(lists)
	byName := map[string]*Joining{}
	for _, j := range joinings {
		if j.Name != "" {
			byName[j.Name] = j
		}
	}
	var problems []string
	for _, name := range slices.Sorted(slices.Values(created)) {
		j, ok := byName[name]
		switch {
		case !ok:
			problems = append(problems, fmt.Sprintf("the member %s is in none of the %d member lists that were read",
				name, len(lists)))
		case j.FirstSeen == 0:
			problems = append(problems, fmt.Sprintf("the member %s (ID %s) is in the first member list that was "+
				"read, so it cannot be told how it was added", name, j.ID))
		case !j.FirstAsLearner:
			problems = append(problems, fmt.Sprintf("the member %s (ID %s) is a voting member in the first member "+
				"list that has it, at %d, and was not added as a learner", name, j.ID, lists[j.FirstSeen].At))
		case j.PromotedAt < 0:
			problems = append(problems, fmt.Sprintf("the member %s (ID %s) was added as a learner at %d and is a "+
				"learner in every later member list", name, j.ID, lists[j.FirstSeen].At))
		}
	}
	return problems
}

// VersionAnswer is what one member answered to a request for /version.
type VersionAnswer struct {
	// At is when the member was asked, in seconds since the epoch by the clock of the test.
	At     int64
	Member string
	// Server is etcdserver, the version that the member runs, and Cluster etcdcluster, the cluster version that it
	// reports. Both are empty when the member did not answer with a version.
	Server, Cluster string
}

// ParseVersion reads an answer to /version.
func ParseVersion(answer string) (server, cluster string, err error) {
	var v struct {
		Server  string `json:"etcdserver"`
		Cluster string `json:"etcdcluster"`
	}
	if err := json.Unmarshal([]byte(answer), &v); err != nil || v.Server == "" {
		return "", "", fmt.Errorf("not an answer to /version: %q", answer)
	}
	return v.Server, v.Cluster, nil
}

// CheckClusterVersionStays checks the second sentence of ETCD-208: every cluster version that a member reported is
// want, such as "3.6.0". A member that has just started and does not know the cluster version yet answers
// NotDecided, which says nothing about the cluster version of the cluster and is not counted. It returns what broke,
// one problem for each other cluster version that was reported, with the first answer that reported it.
func CheckClusterVersionStays(answers []VersionAnswer, want string) []string {
	first := map[string]VersionAnswer{}
	var order []string
	for _, a := range answers {
		if a.Cluster == "" || a.Cluster == want || a.Cluster == NotDecided {
			continue
		}
		if _, ok := first[a.Cluster]; !ok {
			first[a.Cluster] = a
			order = append(order, a.Cluster)
		}
	}
	var problems []string
	for _, cluster := range order {
		a := first[cluster]
		problems = append(problems, fmt.Sprintf("the member %s reported the cluster version %s at %d, want %s "+
			"throughout", a.Member, cluster, a.At, want))
	}
	return problems
}

// CheckVersions checks the end state of ETCD-207 and ETCD-208: each of members answered /version with the version
// server and the cluster version cluster, and no other member answered. answers holds the last answer of each member.
func CheckVersions(answers []VersionAnswer, members []string, server, cluster string) []string {
	byMember := map[string]VersionAnswer{}
	for _, a := range answers {
		byMember[a.Member] = a
	}
	var problems []string
	for _, m := range slices.Sorted(slices.Values(members)) {
		a, ok := byMember[m]
		switch {
		case !ok || a.Server == "":
			problems = append(problems, fmt.Sprintf("the member %s did not answer /version", m))
		case a.Server != server || a.Cluster != cluster:
			problems = append(problems, fmt.Sprintf("the member %s answers /version with the version %s and the "+
				"cluster version %s, want %s and %s", m, a.Server, a.Cluster, server, cluster))
		}
		delete(byMember, m)
	}
	for _, m := range slices.Sorted(maps.Keys(byMember)) {
		problems = append(problems, fmt.Sprintf("the member %s answered /version, and is not one of the members %v",
			m, members))
	}
	return problems
}

// NewMembers returns the names of current that are in none of the earlier sets, and the names of current that are
// in one of them, both sorted.
func NewMembers(current []string, earlier ...[]string) (created, kept []string) {
	seen := map[string]bool{}
	for _, set := range earlier {
		for _, name := range set {
			seen[name] = true
		}
	}
	for _, name := range slices.Sorted(slices.Values(current)) {
		if seen[name] {
			kept = append(kept, name)
		} else {
			created = append(created, name)
		}
	}
	return created, kept
}
