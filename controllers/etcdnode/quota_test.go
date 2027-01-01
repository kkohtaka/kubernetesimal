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
	"bytes"
	"os"
	"testing"

	"k8s.io/apimachinery/pkg/api/resource"
	"sigs.k8s.io/yaml"
)

// bytesOf returns the number of bytes of a quantity.
func bytesOf(t *testing.T, quantity string) int64 {
	t.Helper()
	q := resource.MustParse(quantity)
	return q.Value()
}

func TestQuotaFor(t *testing.T) {
	const gi = int64(1) << 30
	for _, tc := range []struct {
		name   string
		memory int64
		quota  int64
		set    bool
	}{
		{name: "the default memory, 2Gi", memory: 2 * gi},
		{name: "3Gi", memory: 3 * gi},
		{name: "4Gi", memory: 4 * gi},
		{name: "4Gi and one byte, whose half rounded down is 2Gi", memory: 4*gi + 1, quota: 2 * gi, set: true},
		{name: "4Gi and three bytes", memory: 4*gi + 3, quota: 2*gi + 1, set: true},
		{name: "5Gi", memory: 5 * gi, quota: 2684354560, set: true},
		{name: "8Gi", memory: 8 * gi, quota: 4 * gi, set: true},
		{name: "16Gi", memory: 16 * gi, quota: 8 * gi, set: true},
		{name: "16Gi and two bytes", memory: 16*gi + 2, quota: 8 * gi, set: true},
		{name: "64Gi", memory: 64 * gi, quota: 8589934592, set: true},
	} {
		t.Run("[ETCD-231] "+tc.name, func(t *testing.T) {
			quota, set := quotaFor(tc.memory)
			if set != tc.set || quota != tc.quota {
				t.Errorf("quotaFor(%d) = %d, %t, want %d, %t", tc.memory, quota, set, tc.quota, tc.set)
			}
		})
	}
}

// configOf runs the setup script of a member with a memory in a guest, and returns the configuration of etcd that it
// writes.
func configOf(t *testing.T, memory int64) []byte {
	t.Helper()
	guest, checksum := newGuest(t)
	setup := testSetup(checksum)
	setup.Memory = memory
	run(t, guest, render(t, setup))
	data, err := os.ReadFile(guest.Path("/etc/etcd/etcd.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestSetupScriptWritesTheQuota(t *testing.T) {
	// testdata/etcd-without-quota.yaml is the configuration that the setup script wrote for testSetup before the
	// quota existed.
	want, err := os.ReadFile("testdata/etcd-without-quota.yaml")
	if err != nil {
		t.Fatal(err)
	}

	t.Run("[ETCD-231] [ETCD-232] a member of up to 4Gi, or with no memory given, gets the configuration without a "+
		"quota, byte for byte", func(t *testing.T) {
		for _, memory := range []string{"0", "2Gi", "3Gi", "4Gi"} {
			if got := configOf(t, bytesOf(t, memory)); !bytes.Equal(got, want) {
				t.Errorf("for %s, the configuration is\n%s\nwant\n%s", memory, got, want)
			}
		}
	})

	t.Run("[ETCD-231] a member of more than 4Gi gets quota-backend-bytes, and the configuration is otherwise the "+
		"same", func(t *testing.T) {
		var without map[string]any
		if err := yaml.Unmarshal(want, &without); err != nil {
			t.Fatal(err)
		}
		for memory, quota := range map[string]float64{
			"5Gi":  2684354560,
			"8Gi":  4294967296,
			"64Gi": 8589934592,
		} {
			var got map[string]any
			if err := yaml.Unmarshal(configOf(t, bytesOf(t, memory)), &got); err != nil {
				t.Fatal(err)
			}
			if got["quota-backend-bytes"] != quota {
				t.Errorf("for %s, quota-backend-bytes is %v, want %v", memory, got["quota-backend-bytes"], quota)
			}
			delete(got, "quota-backend-bytes")
			gotJSON, err := yaml.Marshal(got)
			if err != nil {
				t.Fatal(err)
			}
			withoutJSON, err := yaml.Marshal(without)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(gotJSON, withoutJSON) {
				t.Errorf("for %s, the rest of the configuration is\n%s\nwant\n%s", memory, gotJSON, withoutJSON)
			}
		}
	})

	t.Run("[ETCD-231] the quota is written as a whole number of bytes", func(t *testing.T) {
		if got := configOf(t, bytesOf(t, "5Gi")); !bytes.Contains(got, []byte("\nquota-backend-bytes: 2684354560\n")) {
			t.Errorf("the configuration for 5Gi does not have the line quota-backend-bytes: 2684354560:\n%s", got)
		}
	})
}
