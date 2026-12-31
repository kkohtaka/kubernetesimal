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
	"fmt"
	"strconv"
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/api/resource"
)

// This file has what the tests need to check the size of the members of an etcd cluster (ETCD-226, ETCD-228).

const (
	// sizedCPUs and sizedMemory are the size that TestEtcdOneMember gives its member, larger than the default size in
	// both.
	sizedCPUs   = 2
	sizedMemory = "3Gi"
	// replacedCPUs is the number of virtual CPUs that the replacement of TestEtcdThreeMembers changes the size of the
	// members to, together with the version. It changes the CPUs and not the memory because a virtual machine requests
	// its memory and not its CPUs (ETCD-226): four members of 3Gi, during the replacement, do not fit next to the rest
	// of the cluster on a node of 16Gi.
	replacedCPUs = 2
)

// guestSizeScript prints the number of virtual CPUs and the memory in kB that the guest sees.
const guestSizeScript = `
echo "NPROC=$(nproc)"
echo "MEMTOTAL=$(awk '/^MemTotal:/ {print $2}' /proc/meminfo)"
`

// sizeSpec returns the field spec.virtualMachine of an Etcd object with a number of virtual CPUs and a memory, as a
// fragment of JSON that follows other fields of the spec.
func sizeSpec(cpus int, memory string) string {
	return fmt.Sprintf(`, "virtualMachine": {"cpus": %d, "memory": %q}`, cpus, memory)
}

// verifyGuestSize checks that the guest of every member has the number of virtual CPUs, as nproc prints it, and the
// memory, as MemTotal of /proc/meminfo gives it: at most the memory, and less by at most a tenth, which the kernel keeps
// for itself.
func verifyGuestSize(t *testing.T, name string, members []machine, cpus int, memory string) {
	t.Helper()
	want := resource.MustParse(memory)
	sessions := runOverSSH(t, name, members, []string{loginUser}, guestSizeScript)
	for _, m := range members {
		s := sessions[m.Name][loginUser]
		if s.exit != "0" {
			t.Errorf("on the member %s, the script exited with %s:\n%s", m.Name, s.exit, s.output)
			continue
		}
		nproc, _ := s.valueOf("NPROC")
		if got, err := strconv.Atoi(strings.TrimSpace(nproc)); err != nil || got != cpus {
			t.Errorf("on the member %s, nproc prints %q, want %d", m.Name, nproc, cpus)
		}
		total, _ := s.valueOf("MEMTOTAL")
		kB, err := strconv.ParseInt(strings.TrimSpace(total), 10, 64)
		if err != nil {
			t.Errorf("on the member %s, MemTotal is %q", m.Name, total)
			continue
		}
		bytes := kB * 1024
		if bytes > want.Value() || bytes < want.Value()-want.Value()/10 {
			t.Errorf("on the member %s, MemTotal is %d bytes, want at most %d and at least nine tenths of it",
				m.Name, bytes, want.Value())
		}
		t.Logf("the member %s has %d virtual CPUs and %d bytes of memory", m.Name, cpus, bytes)
	}
}
