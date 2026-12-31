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

package minorupgrade

import (
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/kkohtaka/kubernetesimal/etcdrelease"
)

func TestVersions(t *testing.T) {
	supported := slices.Collect(maps.Keys(etcdrelease.Checksums))
	for _, tc := range []struct {
		minor, from, to string
	}{
		{"3.6", "3.6.18", "3.7.5"},
		{"3.5", "3.5.37", "3.6.18"},
	} {
		from, to, err := Versions(supported, tc.minor)
		if err != nil || from != tc.from || to != tc.to {
			t.Errorf("Versions(%s) = %q, %q, %v, want %q and %q", tc.minor, from, to, err, tc.from, tc.to)
		}
	}
	for _, minor := range []string{"3.7", "3.4", "3", "x.6", "3.x"} {
		if from, to, err := Versions(supported, minor); err == nil {
			t.Errorf("Versions(%s) = %q, %q, want an error", minor, from, to)
		}
	}
	if v, ok := ClusterVersionOf("3.6.18"); !ok || v != "3.6.0" {
		t.Errorf("ClusterVersionOf(3.6.18) = %q, %v, want 3.6.0", v, ok)
	}
	if _, ok := ClusterVersionOf("latest"); ok {
		t.Error("ClusterVersionOf(latest) has a cluster version")
	}
}

// recorded is what the recorder of the test writes for a replacement of a member a by a member c, with a failed
// request in between.
const recorded = `100 {"header":{},"members":[{"ID":"1","name":"a"},{"ID":"2","name":"b"}]}
101 {"header":{},"members":[{"ID":"1","name":"a"},{"ID":"2","name":"b"},{"ID":"3","isLearner":true}]}
102 curl: (28) Operation timed out
103 {"header":{},"members":[{"ID":"1","name":"a"},{"ID":"2","name":"b"},{"ID":"3","name":"c","isLearner":true}]}
104 {"header":{},"members":[{"ID":"1","name":"a"},{"ID":"2","name":"b"},{"ID":"3","name":"c"}]}
105 {"header":{},"members":[{"ID":"2","name":"b"},{"ID":"3","name":"c"}]}
`

func TestCheckLearners(t *testing.T) {
	lists, failed, err := ParseMemberLists(recorded)
	if err != nil || failed != 1 || len(lists) != 5 {
		t.Fatalf("ParseMemberLists = %d lists, %d failed, %v; want 5 and 1", len(lists), failed, err)
	}
	if problems := CheckLearners(lists, []string{"c"}); len(problems) != 0 {
		t.Errorf("a member added as a learner and promoted: %v", problems)
	}

	for name, tc := range map[string]struct {
		recorded string
		want     string
	}{
		"added as a voting member": {
			recorded: strings.ReplaceAll(recorded, `,"isLearner":true`, ``),
			want:     "was not added as a learner",
		},
		"never promoted": {
			recorded: strings.ReplaceAll(recorded, `"name":"c"}`, `"name":"c","isLearner":true}`),
			want:     "is a learner in every later member list",
		},
		"never seen": {
			recorded: strings.Join(strings.Split(recorded, "\n")[:1], "\n"),
			want:     "is in none of the",
		},
		"there from the start": {
			recorded: strings.Join(strings.Split(recorded, "\n")[3:], "\n"),
			want:     "is in the first member list",
		},
	} {
		t.Run(name, func(t *testing.T) {
			lists, _, err := ParseMemberLists(tc.recorded)
			if err != nil {
				t.Fatal(err)
			}
			problems := CheckLearners(lists, []string{"c"})
			if len(problems) != 1 || !strings.Contains(problems[0], tc.want) {
				t.Errorf("CheckLearners = %v, want one problem with %q", problems, tc.want)
			}
		})
	}

	if _, _, err := ParseMemberLists("never {}"); err == nil {
		t.Error("a line without a time was read")
	}
}

func TestCheckClusterVersionStays(t *testing.T) {
	answers := []VersionAnswer{
		{At: 1, Member: "a", Server: "3.6.18", Cluster: "3.6.0"},
		{At: 2, Member: "c", Server: "3.7.5", Cluster: NotDecided},
		{At: 3, Member: "c", Server: "3.7.5", Cluster: "3.6.0"},
		{At: 4, Member: "b"},
	}
	if problems := CheckClusterVersionStays(answers, "3.6.0"); len(problems) != 0 {
		t.Errorf("the cluster version stayed: %v", problems)
	}
	raised := append(slices.Clone(answers), VersionAnswer{At: 5, Member: "c", Server: "3.7.5", Cluster: "3.7.0"},
		VersionAnswer{At: 6, Member: "a", Server: "3.6.18", Cluster: "3.7.0"})
	problems := CheckClusterVersionStays(raised, "3.6.0")
	if len(problems) != 1 || !strings.Contains(problems[0], "the member c reported the cluster version 3.7.0 at 5") {
		t.Errorf("CheckClusterVersionStays = %v, want the first answer with 3.7.0", problems)
	}
}

func TestCheckVersions(t *testing.T) {
	answers := []VersionAnswer{
		{Member: "c", Server: "3.7.5", Cluster: "3.7.0"},
		{Member: "d", Server: "3.7.5", Cluster: "3.7.0"},
	}
	if problems := CheckVersions(answers, []string{"d", "c"}, "3.7.5", "3.7.0"); len(problems) != 0 {
		t.Errorf("every member runs the new version: %v", problems)
	}
	for name, tc := range map[string]struct {
		answers []VersionAnswer
		want    string
	}{
		"an old version": {
			answers: []VersionAnswer{answers[0], {Member: "d", Server: "3.6.18", Cluster: "3.7.0"}},
			want:    "the member d answers /version with the version 3.6.18",
		},
		"the old cluster version": {
			answers: []VersionAnswer{answers[0], {Member: "d", Server: "3.7.5", Cluster: "3.6.0"}},
			want:    "the cluster version 3.6.0",
		},
		"no answer": {
			answers: []VersionAnswer{answers[0], {Member: "d"}},
			want:    "the member d did not answer",
		},
		"another member": {
			answers: append(slices.Clone(answers), VersionAnswer{Member: "e", Server: "3.7.5", Cluster: "3.7.0"}),
			want:    "the member e answered /version, and is not one of the members",
		},
	} {
		t.Run(name, func(t *testing.T) {
			problems := CheckVersions(tc.answers, []string{"c", "d"}, "3.7.5", "3.7.0")
			if len(problems) != 1 || !strings.Contains(problems[0], tc.want) {
				t.Errorf("CheckVersions = %v, want one problem with %q", problems, tc.want)
			}
		})
	}
}

func TestParseVersion(t *testing.T) {
	server, cluster, err := ParseVersion(`{"etcdserver":"3.7.5","etcdcluster":"3.7.0","storage":"3.7.0"}`)
	if err != nil || server != "3.7.5" || cluster != "3.7.0" {
		t.Errorf("ParseVersion = %q, %q, %v", server, cluster, err)
	}
	for _, answer := range []string{"", "{}", "curl: (7) Failed to connect"} {
		if _, _, err := ParseVersion(answer); err == nil {
			t.Errorf("ParseVersion(%q) read a version", answer)
		}
	}
}

func TestNewMembers(t *testing.T) {
	created, kept := NewMembers([]string{"e", "a", "d"}, []string{"a", "b"}, []string{"c", "d"})
	if !slices.Equal(created, []string{"e"}) || !slices.Equal(kept, []string{"a", "d"}) {
		t.Errorf("NewMembers = %v, %v, want [e] and [a d]", created, kept)
	}
}
