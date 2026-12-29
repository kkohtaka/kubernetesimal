//go:build e2e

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

package e2e

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/kkohtaka/kubernetesimal/test/e2e/wait"
)

// The tests of this file look at the data disks of members (ETCD-172, ETCD-173, ETCD-179, and ETCD-180): the claims
// that the operator creates, the disks of the virtual machines, and the file system that holds the data of etcd in
// the guest.

const (
	// dataDiskSize is the size of spec.dataDisk of every Etcd object of the tests. The tests run in throwaway virtual
	// machines with little disk, so they ask for the smallest size that ETCD-170 accepts; the data of the tests is
	// small.
	dataDiskSize = "1Gi"
	// dataDiskSerial is the serial number of the data disk of a member in its virtual machine.
	dataDiskSerial = "etcd-data"
	// rebootTimeout is how long the guest of a member may take to come back after a reboot, and its member to be
	// ready again.
	rebootTimeout = 10 * time.Minute
)

// dataDiskClaimOf is the claim of the data disk of a member (ETCD-172).
func dataDiskClaimOf(member string) string {
	return "data-" + member
}

// claims returns the names of the PersistentVolumeClaims of data disks in etcdNamespace, the claims whose names start
// with data-, sorted. The namespace can hold other claims, such as one of a boot image that the cluster of the tests
// was prepared with, which are not the operator's.
func claims(t *testing.T) []string {
	t.Helper()
	out := mustOutput(t, kubectl("-n", etcdNamespace, "get", "persistentvolumeclaims", "-o",
		"jsonpath={range .items[*]}{.metadata.name}{\"\\n\"}{end}"))
	var names []string
	for _, line := range strings.Split(out, "\n") {
		if line = strings.TrimSpace(line); strings.HasPrefix(line, dataDiskClaimOf("")) {
			names = append(names, line)
		}
	}
	sort.Strings(names)
	return names
}

// verifyDataDisks checks ETCD-172 for the members: each has its claim data-<member>, bound, of the access mode
// ReadWriteOnce and the volume mode Filesystem, with a request of dataDiskSize and no storage class but the default
// one, and its virtual machine attaches that claim as the disk with the serial number etcd-data.
func verifyDataDisks(t *testing.T, members []machine) {
	t.Helper()
	for _, m := range members {
		claimName := dataDiskClaimOf(m.Name)
		var claim struct {
			Spec struct {
				AccessModes []string `json:"accessModes"`
				VolumeMode  string   `json:"volumeMode"`
				Resources   struct {
					Requests map[string]string `json:"requests"`
				} `json:"resources"`
			} `json:"spec"`
			Status struct {
				Phase string `json:"phase"`
			} `json:"status"`
		}
		raw := mustOutput(t, kubectl("-n", etcdNamespace, "get", "persistentvolumeclaim", claimName, "-o", "json"))
		if err := json.Unmarshal([]byte(raw), &claim); err != nil {
			t.Fatalf("the claim %s cannot be read: %v", claimName, err)
		}
		if claim.Status.Phase != "Bound" {
			t.Errorf("the claim %s is %q, not Bound", claimName, claim.Status.Phase)
		}
		if fmt.Sprint(claim.Spec.AccessModes) != "[ReadWriteOnce]" || claim.Spec.VolumeMode != "Filesystem" {
			t.Errorf("the claim %s has the access modes %v and the volume mode %q", claimName,
				claim.Spec.AccessModes, claim.Spec.VolumeMode)
		}
		if got := claim.Spec.Resources.Requests["storage"]; got != dataDiskSize {
			t.Errorf("the claim %s requests %q, not %s", claimName, got, dataDiskSize)
		}

		var vmi struct {
			Spec struct {
				Domain struct {
					Devices struct {
						Disks []struct {
							Name   string `json:"name"`
							Serial string `json:"serial"`
						} `json:"disks"`
					} `json:"devices"`
				} `json:"domain"`
				Volumes []struct {
					Name                  string `json:"name"`
					PersistentVolumeClaim *struct {
						ClaimName string `json:"claimName"`
					} `json:"persistentVolumeClaim"`
				} `json:"volumes"`
			} `json:"spec"`
		}
		raw = mustOutput(t, kubectl("-n", etcdNamespace, "get", "virtualmachineinstance", m.Name, "-o", "json"))
		if err := json.Unmarshal([]byte(raw), &vmi); err != nil {
			t.Fatalf("the virtual machine %s cannot be read: %v", m.Name, err)
		}
		volume := ""
		for _, v := range vmi.Spec.Volumes {
			if v.PersistentVolumeClaim != nil && v.PersistentVolumeClaim.ClaimName == claimName {
				volume = v.Name
			}
		}
		if volume == "" {
			t.Errorf("the virtual machine %s does not attach the claim %s", m.Name, claimName)
			continue
		}
		serial := ""
		for _, d := range vmi.Spec.Domain.Devices.Disks {
			if d.Name == volume {
				serial = d.Serial
			}
		}
		if serial != dataDiskSerial {
			t.Errorf("the disk of the claim %s of the virtual machine %s has the serial %q, not %s", claimName,
				m.Name, serial, dataDiskSerial)
		}
	}
}

// dataDiskScript prints what ETCD-173 says about the data directory of a member, one "<key>=<value>" line each.
const dataDiskScript = `
echo "BOOT=$(cat /proc/sys/kernel/random/boot_id)"
echo "FSTYPE=$(findmnt -n -o FSTYPE /var/lib/etcd 2>&1)"
echo "SOURCE=$(readlink -f "$(findmnt -n -o SOURCE /var/lib/etcd 2>&1)")"
echo "DISK=$(readlink -f /dev/disk/by-id/virtio-` + dataDiskSerial + ` 2>&1)"
echo "MOUNT=$(systemctl is-enabled var-lib-etcd.mount 2>&1)"
echo "MODE=$(sudo stat -c '%a' /var/lib/etcd 2>&1)"
echo "REQUIRES=$(systemctl show -p RequiresMountsFor --value etcd.service 2>&1)"
echo "ACTIVE=$(systemctl is-active etcd.service 2>&1)"
`

// verifyDataDiskMounts checks ETCD-173 in the virtual machines of the members, and returns the boot identifier of each
// guest: /var/lib/etcd is the mount point of an ext4 file system on the disk with the serial number etcd-data, the mount
// unit is enabled, so that the mount comes back after a reboot, etcd.service requires the mount, and the data directory
// has the mode 0700.
func verifyDataDiskMounts(t *testing.T, name string, members []machine) map[string]string {
	t.Helper()
	sessions := runOverSSH(t, name, members, []string{loginUser}, dataDiskScript)
	boots := map[string]string{}
	for _, m := range members {
		s := sessions[m.Name][loginUser]
		if s.exit != "0" {
			t.Errorf("on the member %s, the script exited with %s:\n%s", m.Name, s.exit, s.output)
			continue
		}
		boots[m.Name], _ = s.valueOf("BOOT")
		for key, want := range map[string]string{
			"FSTYPE":   "ext4",
			"MOUNT":    "enabled",
			"MODE":     "700",
			"REQUIRES": "/var/lib/etcd",
			"ACTIVE":   "active",
		} {
			if got, _ := s.valueOf(key); got != want {
				t.Errorf("on the member %s, %s is %q, want %q:\n%s", m.Name, key, got, want, s.output)
			}
		}
		source, _ := s.valueOf("SOURCE")
		disk, _ := s.valueOf("DISK")
		if !strings.HasPrefix(disk, "/dev/") || source != disk {
			t.Errorf("on the member %s, /var/lib/etcd is mounted from %q, not from the disk %q with the serial %s",
				m.Name, source, disk, dataDiskSerial)
		}
	}
	return boots
}

// rebootMember reboots the guest of a member, waits until it has booted again and its member is ready, and checks
// ETCD-173 on it again.
func rebootMember(t *testing.T, name string, member machine, clientSecret string) {
	t.Helper()
	boots := verifyDataDiskMounts(t, name, []machine{member})
	before := boots[member.Name]
	if before == "" {
		t.Fatalf("the boot identifier of the member %s cannot be read", member.Name)
	}
	// The reboot is delayed, so that the session that asks for it ends first.
	sessions := runOverSSH(t, name, []machine{member}, []string{loginUser},
		"sudo systemd-run --on-active=3 /usr/bin/systemctl reboot && echo SCHEDULED=yes\n")
	if scheduled, _ := sessions[member.Name][loginUser].valueOf("SCHEDULED"); scheduled != "yes" {
		t.Fatalf("the reboot of the member %s was not scheduled:\n%s", member.Name,
			sessions[member.Name][loginUser].output)
	}
	started := time.Now()

	deadline := started.Add(rebootTimeout)
	for {
		time.Sleep(15 * time.Second)
		sessions := runOverSSH(t, name, []machine{member}, []string{loginUser}, dataDiskScript)
		s := sessions[member.Name][loginUser]
		boot, _ := s.valueOf("BOOT")
		active, _ := s.valueOf("ACTIVE")
		ready := false
		for _, n := range etcdNodes(t, name) {
			ready = ready || (n.Name == member.Name && n.Ready)
		}
		if s.exit == "0" && boot != "" && boot != before && active == "active" && ready {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the member %s was not back %v after its reboot: boot %q (before %q), etcd %q, ready %v:\n%s",
				member.Name, rebootTimeout, boot, before, active, ready, s.output)
		}
	}
	t.Logf("the member %s was back %v after its reboot", member.Name, time.Since(started).Round(time.Second))
	verifyDataDiskMounts(t, name, []machine{member})
	verifyClusterService(t, name, clientSecret)
}

// verifyClaimsOf checks that the claims of data disks in etcdNamespace are exactly the claims of the members,
// within a minute: the claims of members that were removed are gone (ETCD-179).
func verifyClaimsOf(t *testing.T, members []machine) {
	t.Helper()
	var want []string
	for _, m := range members {
		want = append(want, dataDiskClaimOf(m.Name))
	}
	sort.Strings(want)
	wait.Poll{What: fmt.Sprintf("the claims %v", want),
		Within: time.Minute, Every: 5 * time.Second}.Until(t, func() (bool, string) {
		got := claims(t)
		return fmt.Sprint(got) == fmt.Sprint(want), fmt.Sprintf("the claims are %v", got)
	})
}

// verifyNoClaims checks, right after the Etcd object of the tests is gone, that no claim of a data disk is left
// (ETCD-180): the Etcd object goes only after the claims of its members.
func verifyNoClaims(t *testing.T) {
	t.Helper()
	if got := claims(t); len(got) != 0 {
		t.Errorf("the claims %v are left after the Etcd object was gone", got)
	}
}
