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

package etcdnode

import (
	"errors"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"github.com/kkohtaka/kubernetesimal/test/setupscript"
)

// These tests run the part of the setup script that prepares the data disk of a member (ETCD-173), as the plan's
// section "The guest" describes, with blkid, mkfs.ext4, mountpoint, and systemctl replaced by stubs.

// mountUnitPath is the systemd mount unit that mounts the data disk at the data directory of etcd.
const mountUnitPath = "/etc/systemd/system/var-lib-etcd.mount"

func dataDiskSetup(checksum string) *memberSetup {
	setup := testSetup(checksum)
	setup.DataDisk = true
	return setup
}

// guestWithDataDisk returns a guest as newGuest does, with the data disk attached and a file system of the given type
// on it, or none when the type is empty.
func guestWithDataDisk(t *testing.T, fileSystem string) (*setupscript.Guest, string) {
	t.Helper()
	guest, checksum := newGuest(t)
	if err := guest.AttachDataDisk(fileSystem); err != nil {
		t.Fatal(err)
	}
	return guest, checksum
}

func allCalls(t *testing.T, guest *setupscript.Guest) [][]string {
	t.Helper()
	c, err := guest.AllCalls()
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// indexOf returns the index of the first call of a tool with exactly the given arguments, or -1.
func indexOf(calls [][]string, call ...string) int {
	return slices.IndexFunc(calls, func(c []string) bool { return slices.Equal(c, call) })
}

// expectMounted checks what a run of the script on a member with a data disk leaves: the mount unit, enabled and
// started before etcd, the check that the data directory is a mount point before etcd starts, the mode of the data
// directory, and the unit of etcd that requires the mount.
func expectMounted(t *testing.T, guest *setupscript.Guest, script []byte) {
	t.Helper()
	parsed, err := setupscript.Parse(script)
	if err != nil {
		t.Fatal(err)
	}
	unit, ok := parsed.Files[mountUnitPath]
	if !ok {
		t.Fatalf("the script writes no %s", mountUnitPath)
	}
	if unit.Mode != "0644" {
		t.Errorf("%s has the mode %s, want 0644", mountUnitPath, unit.Mode)
	}
	written, err := os.ReadFile(guest.Path(mountUnitPath))
	if err != nil {
		t.Fatalf("the script did not write %s: %v", mountUnitPath, err)
	}
	for _, line := range []string{
		"What=" + setupscript.DataDiskPath,
		"Where=/var/lib/etcd",
		"Type=ext4",
		"WantedBy=local-fs.target",
	} {
		if !slices.Contains(strings.Split(string(written), "\n"), line) {
			t.Errorf("%s has no line %q:\n%s", mountUnitPath, line, written)
		}
	}

	etcdUnit, err := os.ReadFile(guest.Path("/etc/systemd/system/etcd.service"))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(strings.Split(string(etcdUnit), "\n"), "RequiresMountsFor=/var/lib/etcd") {
		t.Errorf("etcd.service does not require the mount of /var/lib/etcd:\n%s", etcdUnit)
	}

	order := allCalls(t, guest)
	mount := indexOf(order, "systemctl", "enable", "--now", "var-lib-etcd.mount")
	check := indexOf(order, "mountpoint", "-q", guest.Path("/var/lib/etcd"))
	start := indexOf(order, "systemctl", "enable", "--now", "etcd.service")
	switch {
	case mount < 0:
		t.Errorf("the mount unit was not enabled and started: %v", order)
	case check < 0:
		t.Errorf("the script did not check that /var/lib/etcd is a mount point: %v", order)
	case start < 0:
		t.Errorf("etcd was not started: %v", order)
	case mount >= check || check >= start:
		t.Errorf("the mount, its check, and the start of etcd are not in this order: %v", order)
	}
	if reload := indexOf(order, "systemctl", "daemon-reload"); reload < 0 || reload > mount {
		t.Errorf("systemd did not reload its units before the mount unit was started: %v", order)
	}
	if mode := modeOf(t, guest.Path("/var/lib/etcd")); mode != 0o700 {
		t.Errorf("/var/lib/etcd has the mode %o, want 700", mode)
	}
}

func TestSetupScriptPreparesTheDataDisk(t *testing.T) {
	t.Run("[ETCD-173] a data disk without a file system gets an ext4 file system, which is mounted at "+
		"/var/lib/etcd before etcd starts", func(t *testing.T) {
		guest, checksum := guestWithDataDisk(t, "")
		script := render(t, dataDiskSetup(checksum))
		run(t, guest, script)

		mkfs := calls(t, guest, "mkfs.ext4")
		if len(mkfs) != 1 {
			t.Fatalf("mkfs.ext4 was called %d times: %v", len(mkfs), mkfs)
		}
		if args := mkfs[0]; args[len(args)-1] != guest.Path(setupscript.DataDiskPath) ||
			!slices.Contains(args, "-L") || !slices.Contains(args, "etcd-data") {
			t.Errorf("mkfs.ext4 was called with %v, want the label etcd-data and the data disk last", args)
		}
		if blkid := calls(t, guest, "blkid"); len(blkid) == 0 ||
			blkid[0][len(blkid[0])-1] != guest.Path(setupscript.DataDiskPath) {
			t.Errorf("blkid did not look at the data disk: %v", blkid)
		}
		expectMounted(t, guest, script)
		order := allCalls(t, guest)
		if indexOf(order, mkfs[0]...) > indexOf(order, "systemctl", "enable", "--now", "var-lib-etcd.mount") {
			t.Errorf("the file system was made after the mount: %v", order)
		}
	})

	t.Run("[ETCD-173] a data disk with an ext4 file system gets no new one, and is mounted at /var/lib/etcd before "+
		"etcd starts", func(t *testing.T) {
		guest, checksum := guestWithDataDisk(t, "ext4")
		script := render(t, dataDiskSetup(checksum))
		run(t, guest, script)

		if mkfs := calls(t, guest, "mkfs.ext4"); len(mkfs) != 0 {
			t.Errorf("mkfs.ext4 was called on a disk with a file system: %v", mkfs)
		}
		expectMounted(t, guest, script)
	})

	t.Run("[ETCD-173] a second run on the same disk makes no file system again", func(t *testing.T) {
		guest, checksum := guestWithDataDisk(t, "")
		script := render(t, dataDiskSetup(checksum))
		run(t, guest, script)
		// The file system that the first run made is there now.
		if err := guest.AttachDataDisk("ext4"); err != nil {
			t.Fatal(err)
		}
		run(t, guest, script)
		if mkfs := calls(t, guest, "mkfs.ext4"); len(mkfs) != 1 {
			t.Errorf("mkfs.ext4 was called %d times over two runs, want once: %v", len(mkfs), mkfs)
		}
	})

}

func TestSetupScriptRefusesADataDiskItCannotUse(t *testing.T) {
	for _, fileSystem := range []string{"xfs", "btrfs", "swap"} {
		t.Run("[ETCD-173] a data disk with the file system "+fileSystem+" fails the script, gets no new file "+
			"system, and etcd is not started", func(t *testing.T) {
			guest, checksum := guestWithDataDisk(t, fileSystem)
			if out, err := guest.Run(render(t, dataDiskSetup(checksum))); err == nil {
				t.Fatalf("the script succeeded on a disk with %s:\n%s", fileSystem, out)
			}
			if mkfs := calls(t, guest, "mkfs.ext4"); len(mkfs) != 0 {
				t.Errorf("mkfs.ext4 was called on a disk with %s: %v", fileSystem, mkfs)
			}
			if indexOf(allCalls(t, guest), "systemctl", "enable", "--now", "etcd.service") >= 0 {
				t.Error("etcd was started")
			}
		})
	}

	t.Run("[ETCD-173] when /var/lib/etcd is not a mount point after the mount, the script fails and etcd is not "+
		"started", func(t *testing.T) {
		guest, checksum := guestWithDataDisk(t, "ext4")
		guest.Unmount()
		if out, err := guest.Run(render(t, dataDiskSetup(checksum))); err == nil {
			t.Fatalf("the script succeeded without the mount:\n%s", out)
		}
		if indexOf(allCalls(t, guest), "systemctl", "enable", "--now", "etcd.service") >= 0 {
			t.Error("etcd was started")
		}
	})

}

func TestSetupScriptWithoutADataDisk(t *testing.T) {
	t.Run("without a data disk, the script neither looks for a disk nor mounts anything", func(t *testing.T) {
		guest, checksum := newGuest(t)
		script := render(t, testSetup(checksum))
		run(t, guest, script)
		for _, tool := range []string{"blkid", "mkfs.ext4", "mountpoint"} {
			if c := calls(t, guest, tool); len(c) != 0 {
				t.Errorf("%s was called: %v", tool, c)
			}
		}
		if _, err := os.Stat(guest.Path(mountUnitPath)); !os.IsNotExist(err) {
			t.Errorf("the script wrote %s: %v", mountUnitPath, err)
		}
		etcdUnit, err := os.ReadFile(guest.Path("/etc/systemd/system/etcd.service"))
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(etcdUnit), "RequiresMountsFor") {
			t.Errorf("etcd.service requires a mount:\n%s", etcdUnit)
		}
	})
}

// comebackSetup is the setup of a member that comes back with its data disk, which the script is told to expect data
// on (ETCD-174, ETCD-177).
func comebackSetup(checksum string) *memberSetup {
	setup := dataDiskSetup(checksum)
	setup.ExpectData = true
	return setup
}

// exitCodeOf returns the exit code with which a run of the script failed, or 0 when it succeeded.
func exitCodeOf(t *testing.T, err error) int {
	t.Helper()
	if err == nil {
		return 0
	}
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) {
		t.Fatalf("the script did not run: %v", err)
	}
	return exitErr.ExitCode()
}

func TestSetupScriptExpectsDataOnADataDisk(t *testing.T) {
	t.Run("[ETCD-177] when data is expected, a data disk without a file system makes the script exit with 3, "+
		"without a new file system and without starting etcd", func(t *testing.T) {
		guest, checksum := guestWithDataDisk(t, "")
		out, err := guest.Run(render(t, comebackSetup(checksum)))
		if code := exitCodeOf(t, err); code != 3 {
			t.Fatalf("the script exited with %d, want 3:\n%s", code, out)
		}
		if mkfs := calls(t, guest, "mkfs.ext4"); len(mkfs) != 0 {
			t.Errorf("mkfs.ext4 was called: %v", mkfs)
		}
		if indexOf(allCalls(t, guest), "systemctl", "enable", "--now", "etcd.service") >= 0 {
			t.Error("etcd was started")
		}
	})

	t.Run("[ETCD-177] when data is expected, an ext4 file system without the data of etcd makes the script exit "+
		"with 3, without a new file system and without starting etcd", func(t *testing.T) {
		guest, checksum := guestWithDataDisk(t, "ext4")
		out, err := guest.Run(render(t, comebackSetup(checksum)))
		if code := exitCodeOf(t, err); code != 3 {
			t.Fatalf("the script exited with %d, want 3:\n%s", code, out)
		}
		if mkfs := calls(t, guest, "mkfs.ext4"); len(mkfs) != 0 {
			t.Errorf("mkfs.ext4 was called: %v", mkfs)
		}
		if indexOf(allCalls(t, guest), "systemctl", "enable", "--now", "etcd.service") >= 0 {
			t.Error("etcd was started")
		}
	})

	t.Run("[ETCD-174] [ETCD-177] when data is expected and the data disk holds the data of etcd, the script "+
		"mounts it and starts etcd, without a new file system", func(t *testing.T) {
		guest, checksum := guestWithDataDisk(t, "ext4")
		if err := os.MkdirAll(guest.Path("/var/lib/etcd/member"), 0o700); err != nil {
			t.Fatal(err)
		}
		script := render(t, comebackSetup(checksum))
		run(t, guest, script)
		if mkfs := calls(t, guest, "mkfs.ext4"); len(mkfs) != 0 {
			t.Errorf("mkfs.ext4 was called: %v", mkfs)
		}
		expectMounted(t, guest, script)
	})

	t.Run("[ETCD-173] when no data is expected, an ext4 file system without the data of etcd is used as it is",
		func(t *testing.T) {
			guest, checksum := guestWithDataDisk(t, "ext4")
			script := render(t, dataDiskSetup(checksum))
			run(t, guest, script)
			if mkfs := calls(t, guest, "mkfs.ext4"); len(mkfs) != 0 {
				t.Errorf("mkfs.ext4 was called: %v", mkfs)
			}
			expectMounted(t, guest, script)
		})
}
