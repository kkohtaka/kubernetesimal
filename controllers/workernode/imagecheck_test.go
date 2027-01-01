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

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/test/fakeimage"
)

const testVersion = "v1.37.0"

// checkResult is the result of the check of an image as a test sees it: whether the node passed, waits, or failed, and
// the message.
type checkResult = imageCheckVerdict

// runImageCheck runs the script of the check of NP-020 on an image, and judges what it reported against a control
// plane of the network plugin Cilium at a version, or at none when the version is empty.
func runImageCheck(t *testing.T, image fakeimage.Image, controlPlaneVersion string) checkResult {
	t.Helper()
	return runImageCheckWith(t, image, controlPlaneVersion, kubernetesimalv1alpha1.NetworkPluginCilium)
}

// runImageCheckWith runs the check of NP-020 as runImageCheck does, for a control plane of a network plugin.
func runImageCheckWith(
	t *testing.T,
	image fakeimage.Image,
	controlPlaneVersion string,
	plugin kubernetesimalv1alpha1.NetworkPlugin,
) checkResult {
	t.Helper()
	script, err := renderImageCheck(plugin)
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
	return judgeImageCheck(controlPlaneVersion, result.Stdout, result.Stderr)
}

// versioned returns an image that meets the contract except that its kubelet and its kubeadm report versions.
func versioned(kubelet, kubeadm string) fakeimage.Image {
	image := fakeimage.Good(testVersion)
	image.KubeletVersion, image.KubeadmVersion = kubelet, kubeadm
	return image
}

func TestImageCheck(t *testing.T) {
	t.Run("[NP-020] an image that meets the contract passes", func(t *testing.T) {
		if got := runImageCheck(t, fakeimage.Good(testVersion), testVersion); got.result != imageCheckPassed {
			t.Errorf("got %v %q, want a pass", got.result, got.message)
		}
	})

	// The check accepts the minor version of the control plane and the one before it, whatever the patch versions.
	for _, tc := range []struct {
		name             string
		controlPlane     string
		kubelet, kubeadm string
	}{
		{"the same version", "v1.37.0", "v1.37.0", "v1.37.0"},
		{"a later patch version", "v1.37.0", "v1.37.4", "v1.37.4"},
		{"an earlier patch version", "v1.37.5", "v1.37.1", "v1.37.1"},
		{"the minor version before", "v1.37.0", "v1.36.8", "v1.36.8"},
		{"the minor version before, of a later patch", "v1.37.0", "v1.36.12", "v1.36.12"},
		{"a kubelet and a kubeadm of different accepted versions", "v1.37.2", "v1.36.8", "v1.37.10"},
		{"a control plane of two-digit versions", "v1.40.11", "v1.39.0", "v1.40.12"},
	} {
		t.Run("[NP-020] "+tc.name+" passes", func(t *testing.T) {
			got := runImageCheck(t, versioned(tc.kubelet, tc.kubeadm), tc.controlPlane)
			if got.result != imageCheckPassed {
				t.Errorf("kubelet %s and kubeadm %s on a control plane at %s: got %v %q, want a pass",
					tc.kubelet, tc.kubeadm, tc.controlPlane, got.result, got.message)
			}
		})
	}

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
		{"a kubelet two minor versions behind", "kubelet", func(i *fakeimage.Image) { i.KubeletVersion = "v1.35.9" }},
		{"a kubelet of another major version", "kubelet", func(i *fakeimage.Image) { i.KubeletVersion = "v2.37.0" }},
		{"a kubelet of a pre-release", "kubelet", func(i *fakeimage.Image) { i.KubeletVersion = "v1.37.0-rc.1" }},
		{"a kubelet without a patch version", "kubelet", func(i *fakeimage.Image) { i.KubeletVersion = "v1.37" }},
		{"no kubeadm", "kubeadm", func(i *fakeimage.Image) { i.KubeadmVersion = "" }},
		{"a kubeadm two minor versions behind", "kubeadm", func(i *fakeimage.Image) { i.KubeadmVersion = "v1.35.0" }},
		{"a kubeadm of another form", "kubeadm", func(i *fakeimage.Image) { i.KubeadmVersion = "1.37.0" }},
	} {
		t.Run("[NP-020] "+tc.name+" fails the check of "+tc.check, func(t *testing.T) {
			image := fakeimage.Good(testVersion)
			tc.break_(&image)
			got := runImageCheck(t, image, testVersion)
			if got.result != imageCheckFailed {
				t.Fatalf("got %v %q, want a failure", got.result, got.message)
			}
			if !strings.HasPrefix(got.message, "the image failed the check: "+tc.check+":") {
				t.Errorf("got the message %q, want one that names the check %q first", got.message, tc.check)
			}
			for _, other := range []string{"cgroup:", "containerd:", "kubelet:", "kubeadm:"} {
				if other != tc.check+":" && strings.Contains(got.message, other) {
					t.Errorf("the message %q names the check %q, which did not fail", got.message, other)
				}
			}
		})
	}

	t.Run("[NP-020] an image without anything of Kubernetes fails every check but the one of cgroup v2", func(t *testing.T) {
		got := runImageCheck(t, fakeimage.Stock(), testVersion)
		if got.result != imageCheckFailed {
			t.Fatalf("got %v %q, want a failure", got.result, got.message)
		}
		for _, check := range []string{"containerd:", "kubelet:", "kubeadm:"} {
			if !strings.Contains(got.message, check) {
				t.Errorf("the message %q does not name the check %q", got.message, check)
			}
		}
		if strings.Contains(got.message, "cgroup:") {
			t.Errorf("the message %q names the check of cgroup v2, which passed", got.message)
		}
	})

}

func TestImageCheckOfANodeThatWaits(t *testing.T) {
	t.Run("[NP-020] [NP-140] a node ahead of its control plane does not fail, it waits", func(t *testing.T) {
		for _, image := range []fakeimage.Image{
			versioned("v1.38.0", "v1.38.0"),
			versioned("v1.38.0", "v1.37.0"),
			versioned("v1.36.8", "v1.38.2"),
		} {
			got := runImageCheck(t, image, testVersion)
			if got.result != imageCheckWaiting {
				t.Errorf("kubelet %s and kubeadm %s on a control plane at %s: got %v %q, want to wait",
					image.KubeletVersion, image.KubeadmVersion, testVersion, got.result, got.message)
			}
		}
	})

	t.Run("[NP-140] a node two minor versions ahead waits too", func(t *testing.T) {
		if got := runImageCheck(t, versioned("v1.39.0", "v1.39.0"), testVersion); got.result != imageCheckWaiting {
			t.Errorf("got %v %q, want to wait", got.result, got.message)
		}
	})

	t.Run("[NP-140] a node ahead with the other of its versions too old fails", func(t *testing.T) {
		got := runImageCheck(t, versioned("v1.38.0", "v1.35.0"), testVersion)
		if got.result != imageCheckFailed || !strings.Contains(got.message, "kubeadm:") ||
			strings.Contains(got.message, "kubelet:") {
			t.Errorf("got %v %q, want a failure of kubeadm alone", got.result, got.message)
		}
	})

	t.Run("[NP-140] a node ahead whose cgroup or containerd is not as required fails", func(t *testing.T) {
		image := versioned("v1.38.0", "v1.38.0")
		image.Containerd = false
		if got := runImageCheck(t, image, testVersion); got.result != imageCheckFailed {
			t.Errorf("got %v %q, want a failure", got.result, got.message)
		}
	})

	t.Run("[NP-140] a node that is checked while the control plane has no version waits", func(t *testing.T) {
		for _, image := range []fakeimage.Image{
			fakeimage.Good(testVersion), versioned("v1.36.8", "v1.36.8"), versioned("v1.38.0", "v1.38.0"),
		} {
			got := runImageCheck(t, image, "")
			if got.result != imageCheckWaiting {
				t.Errorf("kubelet %s on a control plane without a version: got %v %q, want to wait",
					image.KubeletVersion, got.result, got.message)
			}
			if !strings.Contains(got.message, "no version") {
				t.Errorf("the message %q does not say that the control plane has reported no version", got.message)
			}
		}
	})

	t.Run("[NP-140] a node whose cgroup is not as required fails also while the control plane has no version",
		func(t *testing.T) {
			image := fakeimage.Good(testVersion)
			image.CgroupFS = "tmpfs"
			if got := runImageCheck(t, image, ""); got.result != imageCheckFailed {
				t.Errorf("got %v %q, want a failure", got.result, got.message)
			}
		})
}

func TestImageCheckMessages(t *testing.T) {
	t.Run("[NP-144] the message of a failure says what the kubelet and kubeadm reported and which minor versions "+
		"the control plane accepted", func(t *testing.T) {
		got := runImageCheck(t, versioned("v1.35.9", "v1.35.9"), "v1.37.2")
		if got.result != imageCheckFailed {
			t.Fatalf("got %v %q, want a failure", got.result, got.message)
		}
		for _, want := range []string{
			"kubelet: kubelet --version reports Kubernetes v1.35.9",
			"kubeadm: kubeadm version reports v1.35.9",
			"v1.37 and v1.36",
		} {
			if !strings.Contains(got.message, want) {
				t.Errorf("the message %q does not say %q", got.message, want)
			}
		}
		if strings.Count(got.message, "v1.37 and v1.36") != 2 {
			t.Errorf("the message %q does not name the accepted minor versions for the kubelet and for kubeadm",
				got.message)
		}
	})

	t.Run("[NP-144] the message of a kubelet that reports nothing says so", func(t *testing.T) {
		got := runImageCheck(t, versioned("", testVersion), testVersion)
		if !strings.Contains(got.message, "kubelet: kubelet --version reports nothing") {
			t.Errorf("got the message %q", got.message)
		}
	})

	t.Run("[NP-050] [NP-140] the message of a node that waits names its versions and the version of the control "+
		"plane", func(t *testing.T) {
		got := runImageCheck(t, versioned("v1.38.1", "v1.38.2"), testVersion)
		if got.result != imageCheckWaiting {
			t.Fatalf("got %v %q, want to wait", got.result, got.message)
		}
		for _, want := range []string{"v1.38.1", "v1.38.2", testVersion} {
			if !strings.Contains(got.message, want) {
				t.Errorf("the message %q does not name %s", got.message, want)
			}
		}
	})

	t.Run("[NP-140] a control plane whose version has a suffix counts as one without a version", func(t *testing.T) {
		got := runImageCheck(t, fakeimage.Good(testVersion), "v1.37.0-answered.2")
		if got.result != imageCheckWaiting || !strings.Contains(got.message, "no version") {
			t.Errorf("got %v %q, want to wait for a version", got.result, got.message)
		}
	})
}

func TestImageCheckOutput(t *testing.T) {
	t.Run("[NP-020] output that is not of the script is a failure of both versions", func(t *testing.T) {
		verdict := judgeImageCheck(testVersion, "", "")
		if verdict.result != imageCheckFailed || !strings.Contains(verdict.message, "kubelet:") ||
			!strings.Contains(verdict.message, "kubeadm:") {
			t.Errorf("got %v %q", verdict.result, verdict.message)
		}
	})

	t.Run("[NP-020] what an image prints is cut and made printable", func(t *testing.T) {
		got := runImageCheck(t, versioned(strings.Repeat("x", 200)+"\x1b[31m", testVersion), testVersion)
		if got.result != imageCheckFailed || strings.Contains(got.message, "\x1b") ||
			strings.Contains(got.message, strings.Repeat("x", 100)) {
			t.Errorf("got %v %q", got.result, got.message)
		}
	})
}

// portmapMessage is what the message of a node whose portmap binary is not present says (NP-146).
const portmapMessage = "portmap: /opt/cni/bin/portmap is not an executable file, and the network plugin Cilium needs it"

func TestImageCheckOfPortmap(t *testing.T) {
	// withPortmap returns an image that meets the contract except for what /opt/cni/bin/portmap is.
	withPortmap := func(image fakeimage.Image, portmap fakeimage.Portmap) fakeimage.Image {
		image.Portmap = portmap
		return image
	}

	for _, tc := range []struct {
		name    string
		portmap fakeimage.Portmap
	}{
		{"nothing at /opt/cni/bin/portmap", fakeimage.PortmapAbsent},
		{"a file at /opt/cni/bin/portmap that cannot be executed", fakeimage.PortmapNotExecutable},
		{"a directory at /opt/cni/bin/portmap", fakeimage.PortmapDirectory},
	} {
		t.Run("[NP-146] with Cilium, an image with "+tc.name+" fails the check of portmap alone", func(t *testing.T) {
			got := runImageCheck(t, withPortmap(fakeimage.Good(testVersion), tc.portmap), testVersion)
			if got.result != imageCheckFailed {
				t.Fatalf("got %v %q, want a failure", got.result, got.message)
			}
			if want := "the image failed the check: " + portmapMessage; got.message != want {
				t.Errorf("got the message %q, want %q", got.message, want)
			}
		})
	}

	t.Run("[NP-146] with Cilium, an image with an executable file at /opt/cni/bin/portmap passes", func(t *testing.T) {
		got := runImageCheck(t, withPortmap(fakeimage.Good(testVersion), fakeimage.PortmapExecutable), testVersion)
		if got.result != imageCheckPassed {
			t.Errorf("got %v %q, want a pass", got.result, got.message)
		}
	})

	t.Run("[NP-146] [NP-140] with Cilium, a node ahead of its control plane without portmap fails, it does not wait",
		func(t *testing.T) {
			got := runImageCheck(t, withPortmap(fakeimage.Good("v1.38.0"), fakeimage.PortmapAbsent), testVersion)
			if got.result != imageCheckFailed || !strings.Contains(got.message, portmapMessage) {
				t.Errorf("got %v %q, want a failure that names portmap", got.result, got.message)
			}
		})

	t.Run("[NP-146] [NP-140] with Cilium, a node without portmap fails also while the control plane has no version",
		func(t *testing.T) {
			got := runImageCheck(t, withPortmap(fakeimage.Good(testVersion), fakeimage.PortmapAbsent), "")
			if got.result != imageCheckFailed || !strings.Contains(got.message, portmapMessage) {
				t.Errorf("got %v %q, want a failure that names portmap", got.result, got.message)
			}
		})

	t.Run("[NP-146] with Cilium, portmap is named next to the other checks that fail", func(t *testing.T) {
		got := runImageCheck(t, fakeimage.Stock(), testVersion)
		for _, check := range []string{"containerd:", portmapMessage, "kubelet:", "kubeadm:"} {
			if !strings.Contains(got.message, check) {
				t.Errorf("the message %q does not name %q", got.message, check)
			}
		}
	})

	t.Run("[NP-147] with None, the script does not look at /opt/cni/bin", func(t *testing.T) {
		script, err := renderImageCheck(kubernetesimalv1alpha1.NetworkPluginNone)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(script), "/opt/cni") {
			t.Errorf("the script looks at /opt/cni:\n%s", script)
		}
	})

	for _, tc := range []struct {
		name    string
		portmap fakeimage.Portmap
	}{
		{"nothing", fakeimage.PortmapAbsent},
		{"a file that cannot be executed", fakeimage.PortmapNotExecutable},
		{"a directory", fakeimage.PortmapDirectory},
	} {
		t.Run("[NP-147] with None, an image with "+tc.name+" at /opt/cni/bin/portmap passes", func(t *testing.T) {
			got := runImageCheckWith(t, withPortmap(fakeimage.Good(testVersion), tc.portmap), testVersion,
				kubernetesimalv1alpha1.NetworkPluginNone)
			if got.result != imageCheckPassed {
				t.Errorf("got %v %q, want a pass", got.result, got.message)
			}
		})
	}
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
