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

package settle

import (
	"slices"
	"testing"
)

func TestKeepsConditions(t *testing.T) {
	before := map[string]string{"Available": "True", "Ready": "True", "CertificatesUpToDate": "True"}
	for _, c := range []struct {
		name  string
		after map[string]string
		want  bool
	}{
		{"the same conditions", map[string]string{"Available": "True", "Ready": "True", "CertificatesUpToDate": "True"},
			true},
		{"a new condition that is True", map[string]string{"Available": "True", "Ready": "True",
			"CertificatesUpToDate": "True", "EtcdMembersHealthy": "True"}, true},
		{"a new condition that is not True", map[string]string{"Available": "True", "Ready": "True",
			"CertificatesUpToDate": "True", "VersionUpToDate": "Unknown"}, true},
		{"a condition that is missing", map[string]string{"Available": "True", "Ready": "True"}, false},
		{"a condition that is missing while a new one is there", map[string]string{"Available": "True",
			"Ready": "True", "EtcdMembersHealthy": "True"}, false},
		{"a condition whose status changed", map[string]string{"Available": "True", "Ready": "False",
			"CertificatesUpToDate": "True"}, false},
		{"a condition whose status changed while a new one is there", map[string]string{"Available": "True",
			"Ready": "Unknown", "CertificatesUpToDate": "True", "EtcdMembersHealthy": "True"}, false},
		{"no conditions", map[string]string{}, false},
		{"no conditions at all", nil, false},
	} {
		if got := KeepsConditions(before, c.after); got != c.want {
			t.Errorf("%s: KeepsConditions(%v, %v) = %t, want %t", c.name, before, c.after, got, c.want)
		}
	}
	if !KeepsConditions(nil, map[string]string{"Ready": "True"}) {
		t.Error("an object without conditions before keeps them whatever it has after")
	}
}

func TestAdded(t *testing.T) {
	before := map[string]string{"Available": "True", "Ready": "True"}
	after := map[string]string{"Ready": "False", "VersionUpToDate": "Unknown", "Available": "True",
		"EtcdMembersHealthy": "True"}
	if got, want := Added(before, after), []string{"EtcdMembersHealthy", "VersionUpToDate"}; !slices.Equal(got, want) {
		t.Errorf("Added(%v, %v) = %v, want %v", before, after, got, want)
	}
	if got := Added(before, map[string]string{"Available": "True"}); len(got) != 0 {
		t.Errorf("Added with no new condition = %v, want none", got)
	}
}
