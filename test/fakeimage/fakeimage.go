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

// Package fakeimage runs the scripts that the operator gives the virtual machine of a node on a fake node image: bash,
// with stand-ins for the programs of a node image that a test describes, and nothing else on the PATH. The
// tests use it instead of a virtual machine, so that a script is run as the guest would run it, with bash, and a
// test does not depend on how a script reports what it found.
package fakeimage

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/kkohtaka/kubernetesimal/ssh"
)

// Image describes a node image, as far as the scripts of the operator look at it.
type Image struct {
	// CgroupFS is the type of the file system at /sys/fs/cgroup, as stat -f -c %T prints it: cgroup2fs for cgroup
	// v2, and tmpfs for cgroup v1.
	CgroupFS string
	// Containerd says whether containerd answers on /run/containerd/containerd.sock.
	Containerd bool
	// KubeletVersion is the version that kubelet --version reports, such as v1.37.0. The kubelet is not installed
	// when it is empty.
	KubeletVersion string
	// KubeadmVersion is the version that kubeadm version reports. kubeadm is not installed when it is empty.
	KubeadmVersion string
	// Portmap is what /opt/cni/bin/portmap is on the image: PortmapAbsent, the zero value, when nothing is there.
	Portmap Portmap
	// JoinFailure, when it is not empty, makes kubeadm join fail. It then prints three lines on its standard error, as
	// kubeadm with a higher verbosity does: the first names the arguments it was given, the bootstrap token among
	// them, the second says that it failed because of JoinFailure, and names the token again, and the last is the
	// hint that kubeadm prints after every error.
	JoinFailure string
}

// Portmap is what the path of the CNI plugin portmap, /opt/cni/bin/portmap, is on an image.
type Portmap int

const (
	// PortmapAbsent is nothing at the path.
	PortmapAbsent Portmap = iota
	// PortmapExecutable is a regular file that root can execute, as the package kubernetes-cni installs it.
	PortmapExecutable
	// PortmapNotExecutable is a regular file that nobody can execute.
	PortmapNotExecutable
	// PortmapDirectory is a directory.
	PortmapDirectory
)

// portmapPath is the path of the CNI plugin portmap in a node image.
const portmapPath = "/opt/cni/bin/portmap"

// Good returns an image that meets the contract of a node image for a Kubernetes version.
func Good(version string) Image {
	return Image{
		CgroupFS: "cgroup2fs", Containerd: true, KubeletVersion: version, KubeadmVersion: version,
		Portmap: PortmapExecutable,
	}
}

// Stock returns an image of a distribution without anything of Kubernetes, such as the Ubuntu containerDisk.
func Stock() Image {
	return Image{CgroupFS: "cgroup2fs"}
}

// Result is what a script did on an image.
type Result struct {
	ExitCode int
	Stdout   string
	Stderr   string
	// Kubeadm holds the arguments of each run of kubeadm, in order.
	Kubeadm [][]string
}

// programs returns bash functions that stand in for the programs of the image. A program that the image does not have
// has no function, and is not found, because nothing else is on the PATH.
func (img Image) programs() string {
	var b strings.Builder
	// stat -f -c %T <path>.
	fmt.Fprintf(&b, "stat() { echo %q; }\n", img.CgroupFS)
	// test -f and test -x answer for the path of portmap as the image has it; every other use of test is the builtin.
	regular := img.Portmap == PortmapExecutable || img.Portmap == PortmapNotExecutable
	executable := img.Portmap == PortmapExecutable || img.Portmap == PortmapDirectory
	fmt.Fprintf(&b, `test() {
  case "$*" in
  "-f %[1]s") %[2]t;;
  "-x %[1]s") %[3]t;;
  "-e %[1]s") %[4]t;;
  *%[1]s*) echo "fakeimage: test $* is not faked" >&2; return 2;;
  *) builtin test "$@";;
  esac
}
`, portmapPath, regular, executable, img.Portmap != PortmapAbsent)
	if img.Containerd {
		b.WriteString(`crictl() {
  case "$*" in
  *unix:///run/containerd/containerd.sock*) echo "RuntimeName:  containerd"; return 0;;
  esac
  echo "crictl: no runtime endpoint answers" >&2; return 1
}
`)
	} else {
		b.WriteString(`crictl() { echo "crictl: connect: no such file or directory" >&2; return 1; }
`)
	}
	if img.KubeletVersion != "" {
		fmt.Fprintf(&b, `kubelet() {
  [ "$1" = --version ] && { echo "Kubernetes %s"; return 0; }
  return 1
}
`, img.KubeletVersion)
	}
	if img.KubeadmVersion != "" {
		fmt.Fprintf(&b, `kubeadm() {
  printf '%%s\n' "$*" >> "$KUBEADM_LOG"
  case "$1" in
  version) [ "$*" = "version -o short" ] && { echo %q; return 0; }; return 1;;
  reset) return 0;;
  join)
    if [ -n %q ]; then
      local token="" previous=""
      for arg in "$@"; do
        [ "$previous" = --token ] && token="$arg"
        previous="$arg"
      done
      echo "I1226 00:00:00.000000 join.go:400] [preflight] called with $*" >&2
      echo "error execution phase preflight: %s (token $token)" >&2
      echo "To see the stack trace of this error execute with --v=5 or higher" >&2
      return 1
    fi
    return 0;;
  esac
  return 1
}
`, img.KubeadmVersion, img.JoinFailure, img.JoinFailure)
	}
	return b.String()
}

// Run runs a script with bash on the image, as the command `sudo bash -s` with the script as its standard input runs
// it in the guest. The programs of the image are bash functions that are defined before the script runs, and nothing
// is on the PATH.
func (img Image) Run(ctx context.Context, script []byte) (*Result, error) {
	dir, err := os.MkdirTemp("", "fakeimage-")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(dir) }()

	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "bash", "-s")
	cmd.Dir = dir
	kubeadmLog := filepath.Join(dir, "kubeadm.log")
	cmd.Env = []string{
		"PATH=" + filepath.Join(dir, "no-programs"), "HOME=" + dir, "LC_ALL=C", "KUBEADM_LOG=" + kubeadmLog,
	}
	cmd.Stdin = io.MultiReader(strings.NewReader(img.programs()), bytes.NewReader(script))
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err = cmd.Run()
	result := &Result{Stdout: stdout.String(), Stderr: stderr.String()}
	if calls, readErr := readFileIn(dir, filepath.Base(kubeadmLog)); readErr == nil {
		for _, line := range strings.Split(strings.TrimSuffix(string(calls), "\n"), "\n") {
			result.Kubeadm = append(result.Kubeadm, strings.Fields(line))
		}
	}
	var exitErr *exec.ExitError
	switch {
	case errors.As(err, &exitErr):
		result.ExitCode = exitErr.ExitCode()
	case err != nil:
		return nil, err
	}
	return result, nil
}

// readFileIn reads a file of a name in a directory, and nowhere else.
func readFileIn(dir, name string) ([]byte, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	return root.ReadFile(name)
}

// Answer runs a script on the image and returns what the command runner of the operator returns for it: nothing when
// the script succeeds, and an ssh.CommandError with its standard error when it fails.
func (img Image) Answer(ctx context.Context, script []byte) error {
	_, err := img.Output(ctx, script)
	return err
}

// Output runs a script on the image and returns what the command runner of the operator returns for it when it asks
// for the standard output: what the script printed there, and an ssh.CommandError with its standard error when it
// fails.
func (img Image) Output(ctx context.Context, script []byte) (string, error) {
	result, err := img.Run(ctx, script)
	if err != nil {
		return "", err
	}
	if result.ExitCode != 0 {
		return result.Stdout, &ssh.CommandError{
			Err:    fmt.Errorf("unable to complete a command: Process exited with status %d", result.ExitCode),
			Stderr: result.Stderr,
		}
	}
	return result.Stdout, nil
}
