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

// Package fakeimage runs the scripts that the operator gives the virtual machine of a node on a fake node image: a
// directory of stand-ins for the programs of a node image that a test describes, and nothing else on the PATH. The
// tests use it instead of a virtual machine, so that a script is run as the guest would run it, with bash, and a
// test does not depend on how a script reports what it found.
package fakeimage

import (
	"bytes"
	"context"
	"errors"
	"fmt"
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
}

// Good returns an image that meets the contract of a node image for a Kubernetes version.
func Good(version string) Image {
	return Image{CgroupFS: "cgroup2fs", Containerd: true, KubeletVersion: version, KubeadmVersion: version}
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
}

// stub returns a shell script that stands in for a program.
func stub(body string) string {
	return "#!/bin/sh\n" + body + "\n"
}

// programs returns the stand-ins of the programs of the image, by name.
func (img Image) programs() map[string]string {
	programs := map[string]string{
		// stat -f -c %T <path>.
		"stat": stub(fmt.Sprintf("echo %q", img.CgroupFS)),
	}
	if img.Containerd {
		programs["crictl"] = stub(`case "$*" in
*unix:///run/containerd/containerd.sock*) echo "RuntimeName:  containerd"; exit 0;;
esac
echo "crictl: no runtime endpoint answers" >&2; exit 1`)
	} else {
		programs["crictl"] = stub(`echo "crictl: connect: no such file or directory" >&2; exit 1`)
	}
	if img.KubeletVersion != "" {
		programs["kubelet"] = stub(fmt.Sprintf(`[ "$1" = --version ] && { echo "Kubernetes %s"; exit 0; }
exit 1`, img.KubeletVersion))
	}
	if img.KubeadmVersion != "" {
		programs["kubeadm"] = stub(fmt.Sprintf(`case "$*" in
"version -o short") echo %q; exit 0;;
version*) echo "kubeadm version: &version.Info{GitVersion:\"%s\"}"; exit 0;;
esac
exit 1`, img.KubeadmVersion, img.KubeadmVersion))
	}
	return programs
}

// Run runs a script with bash on the image, as the command `sudo bash -s` with the script as its standard input runs
// it in the guest. Only the stand-ins of the programs of the image are on the PATH, together with sh, which they are
// written in.
func (img Image) Run(ctx context.Context, script []byte) (*Result, error) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		return nil, fmt.Errorf("bash is needed to run the scripts of the operator: %w", err)
	}
	sh, err := exec.LookPath("sh")
	if err != nil {
		return nil, fmt.Errorf("sh is needed for the stand-ins of the programs of an image: %w", err)
	}
	dir, err := os.MkdirTemp("", "fakeimage-")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	bin := filepath.Join(dir, "bin")
	if err := os.Mkdir(bin, 0o755); err != nil {
		return nil, err
	}
	if err := os.Symlink(sh, filepath.Join(bin, "sh")); err != nil {
		return nil, err
	}
	for name, body := range img.programs() {
		body = strings.Replace(body, "#!/bin/sh", "#!"+filepath.Join(bin, "sh"), 1)
		if err := os.WriteFile(filepath.Join(bin, name), []byte(body), 0o755); err != nil {
			return nil, err
		}
	}

	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bash, "-s")
	cmd.Dir = dir
	cmd.Env = []string{"PATH=" + bin, "HOME=" + dir, "LC_ALL=C"}
	cmd.Stdin = bytes.NewReader(script)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err = cmd.Run()
	result := &Result{Stdout: stdout.String(), Stderr: stderr.String()}
	var exitErr *exec.ExitError
	switch {
	case errors.As(err, &exitErr):
		result.ExitCode = exitErr.ExitCode()
	case err != nil:
		return nil, err
	}
	return result, nil
}

// Answer runs a script on the image and returns what the command runner of the operator returns for it: nothing when
// the script succeeds, and an ssh.CommandError with its standard error when it fails.
func (img Image) Answer(ctx context.Context, script []byte) error {
	result, err := img.Run(ctx, script)
	if err != nil {
		return err
	}
	if result.ExitCode != 0 {
		return &ssh.CommandError{
			Err:    fmt.Errorf("unable to complete a command: Process exited with status %d", result.ExitCode),
			Stderr: result.Stderr,
		}
	}
	return nil
}
