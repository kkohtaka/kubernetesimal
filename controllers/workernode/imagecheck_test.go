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

package workernode

import (
	"context"
	"strings"
	"testing"

	"github.com/kkohtaka/kubernetesimal/test/fakeimage"
)

const testVersion = "v1.37.0"

// runImageCheck runs the script of the check of NP-020 for testVersion on an image, and returns the checks that it
// reports as failed.
func runImageCheck(t *testing.T, image fakeimage.Image) []string {
	t.Helper()
	script, err := renderImageCheck(testVersion)
	if err != nil {
		t.Fatal(err)
	}
	result, err := image.Run(context.Background(), script)
	if err != nil {
		t.Fatal(err)
	}
	failed := failedChecks(result.Stderr)
	if (result.ExitCode == 0) != (len(failed) == 0) {
		t.Fatalf("the script exited with %d and reported the failed checks %q; stderr:\n%s", result.ExitCode, failed,
			result.Stderr)
	}
	return failed
}

func TestImageCheck(t *testing.T) {
	t.Run("[NP-020] an image that meets the contract passes", func(t *testing.T) {
		if failed := runImageCheck(t, fakeimage.Good(testVersion)); len(failed) != 0 {
			t.Errorf("got the failed checks %q, want none", failed)
		}
	})

	// Each case breaks one item of the check, and the check that fails is named first in what is reported.
	for _, tc := range []struct {
		name   string
		check  string
		break_ func(*fakeimage.Image)
	}{
		{"cgroup v1 at /sys/fs/cgroup", "cgroup", func(i *fakeimage.Image) { i.CgroupFS = "tmpfs" }},
		{"no file system at /sys/fs/cgroup", "cgroup", func(i *fakeimage.Image) { i.CgroupFS = "" }},
		{"containerd does not answer", "containerd", func(i *fakeimage.Image) { i.Containerd = false }},
		{"no kubelet", "kubelet", func(i *fakeimage.Image) { i.KubeletVersion = "" }},
		{"a kubelet of another patch version", "kubelet", func(i *fakeimage.Image) { i.KubeletVersion = "v1.37.1" }},
		{"a kubelet of another minor version", "kubelet", func(i *fakeimage.Image) { i.KubeletVersion = "v1.36.0" }},
		{"no kubeadm", "kubeadm", func(i *fakeimage.Image) { i.KubeadmVersion = "" }},
		{"a kubeadm of another version", "kubeadm", func(i *fakeimage.Image) { i.KubeadmVersion = "v1.37.10" }},
	} {
		t.Run("[NP-020] "+tc.name+" fails the check of "+tc.check, func(t *testing.T) {
			image := fakeimage.Good(testVersion)
			tc.break_(&image)
			failed := runImageCheck(t, image)
			if len(failed) != 1 || !strings.HasPrefix(failed[0], tc.check) {
				t.Errorf("got the failed checks %q, want only one that starts with %q", failed, tc.check)
			}
		})
	}

	t.Run("[NP-020] an image without anything of Kubernetes fails every check but the one of cgroup v2", func(t *testing.T) {
		failed := runImageCheck(t, fakeimage.Stock())
		var names []string
		for _, f := range failed {
			names = append(names, strings.SplitN(f, ":", 2)[0])
		}
		if strings.Join(names, ",") != "containerd,kubelet,kubeadm" {
			t.Errorf("got the failed checks %q", failed)
		}
	})
}

func TestFailedChecks(t *testing.T) {
	for _, tc := range []struct {
		name   string
		stderr string
		want   []string
	}{
		{"nothing", "", nil},
		{"other output only", "sudo: unable to resolve host\n", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := failedChecks(tc.stderr); len(got) != len(tc.want) {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}
