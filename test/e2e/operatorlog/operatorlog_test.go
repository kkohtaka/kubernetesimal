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

package operatorlog

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var at = time.Date(2026, 12, 29, 1, 2, 3, 0, time.FixedZone("JST", 9*60*60))

const pod = "kubernetesimal-controller-manager-6d4f8b9c7d-x2k9p"

// longTest is the name of a subtest as long as some of the names that the end-to-end tests have: with it, the name of
// the file would be longer than 255 bytes if it were not cut.
var longTest = "TestNodePool/[CP-173]_the_agents_of_the_tunnel_are_ready_with_one_konnectivity_server,_and_not_with_" +
	"none,_which_the_readiness_probe_of_the_DaemonSet_asks_through_/readyz_on_port_8093_of_each_node,_while_the_" +
	"operator_is_stopped_and_the_replicas_of_the_API_server_are_scaled_down"

// create creates the file of name in a directory of its own, and fails the test if the file system refuses it.
func create(t *testing.T, name string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(t.TempDir(), name), nil, 0o600); err != nil {
		t.Fatalf("the file %s cannot be created: %v", name, err)
	}
}

func TestFileNameOfShortTestIsWhole(t *testing.T) {
	got := FileName(at, 3, "TestInstall/apply (again)", "before-applying-again", pod)
	want := "replaced-20261228T160203Z-03-TestInstall_apply_again-before-applying-again-" + pod + ".log"
	if got != want {
		t.Errorf("FileName() = %q, want %q", got, want)
	}
	create(t, got)
}

func TestFileNameOfLongTestIsCutAndKept(t *testing.T) {
	why := "before-the-operator-stops"
	got := FileName(at, 12, longTest, why, pod)
	if len(got) > MaxFileNameLength {
		t.Errorf("FileName() has %d bytes, more than %d: %s", len(got), MaxFileNameLength, got)
	}
	if want := "replaced-20261228T160203Z-12-TestNodePool_CP-173__the_agents"; !strings.HasPrefix(got, want) {
		t.Errorf("FileName() = %q, does not begin with %q", got, want)
	}
	if want := "-" + why + "-" + pod + "-"; !strings.Contains(got, want) {
		t.Errorf("FileName() = %q, does not keep why and the Pod %q", got, want)
	}
	if !strings.HasSuffix(got, ".log") {
		t.Errorf("FileName() = %q, does not end with .log", got)
	}
	create(t, got)
}

func TestFileNameOfLongTestsDiffer(t *testing.T) {
	why := "before-the-operator-stops"
	names := map[string]string{}
	for _, test := range []string{
		longTest,
		longTest + "_again",
		strings.Replace(longTest, "scaled_down", "scaled_up", 1),
		longTest + "/#01",
	} {
		name := FileName(at, 1, test, why, pod)
		if other, ok := names[name]; ok {
			t.Errorf("the tests %q and %q both have the file name %s", other, test, name)
		}
		names[name] = test
	}
	if a, b := FileName(at, 1, longTest, why, pod), FileName(at, 1, longTest, why, pod+"x"); a == b {
		t.Errorf("two Pods of the same long test have the same file name %s", a)
	}
}

func TestFileNameOfLongWhyAndPodIsCut(t *testing.T) {
	why := strings.Repeat("w", 120)
	long := strings.Repeat("p", 200)
	a := FileName(at, 1, "TestX", why, long)
	b := FileName(at, 1, "TestX", why, long+"q")
	for _, name := range []string{a, b} {
		if len(name) > MaxFileNameLength {
			t.Errorf("FileName() has %d bytes, more than %d: %s", len(name), MaxFileNameLength, name)
		}
		if !strings.HasPrefix(name, "replaced-20261228T160203Z-01-TestX-www") || !strings.HasSuffix(name, ".log") {
			t.Errorf("FileName() = %q, does not begin with the time, the number, and the test, or end with .log", name)
		}
		create(t, name)
	}
	if a == b {
		t.Errorf("two different Pods have the same file name %s", a)
	}
}

func TestFileNameAtTheLimitIsWhole(t *testing.T) {
	head := "replaced-20261228T160203Z-01-"
	tail := "-why-pod.log"
	test := strings.Repeat("t", MaxFileNameLength-len(head)-len(tail))
	if got, want := FileName(at, 1, test, "why", "pod"), head+test+tail; got != want {
		t.Errorf("FileName() = %q, want the whole name %q", got, want)
	}
	got := FileName(at, 1, test+"t", "why", "pod")
	if len(got) > MaxFileNameLength || !strings.HasPrefix(got, head+"ttt") ||
		!strings.Contains(got, "-why-pod-") || !strings.HasSuffix(got, ".log") {
		t.Errorf("FileName() of a name one byte too long = %q, want it cut to %d bytes, with why, the Pod, and a hash",
			got, MaxFileNameLength)
	}
}
