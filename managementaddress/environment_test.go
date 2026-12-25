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

package managementaddress

import (
	"net/netip"
	"os"
	"path/filepath"
	"testing"
)

func TestAddresses(t *testing.T) {
	dir := t.TempDir()
	resolv := filepath.Join(dir, "resolv.conf")
	if err := os.WriteFile(resolv, []byte(`# a comment
search default.svc.cluster.local svc.cluster.local cluster.local
nameserver 10.96.0.10
nameserver not-an-address
nameserver fd00::a
options ndots:5
`), 0o600); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name       string
		env        map[string]string
		resolvConf string
		want       []string
	}{
		{
			name:       "every address",
			env:        map[string]string{"POD_IP": "10.244.1.7", "KUBERNETES_SERVICE_HOST": "10.96.0.1"},
			resolvConf: resolv,
			want:       []string{"10.244.1.7", "10.96.0.1", "10.96.0.10", "fd00::a"},
		},
		{
			name:       "no POD_IP, and a service host that is a name",
			env:        map[string]string{"KUBERNETES_SERVICE_HOST": "kubernetes.default.svc"},
			resolvConf: resolv,
			want:       []string{"10.96.0.10", "fd00::a"},
		},
		{
			name:       "no resolv.conf",
			env:        map[string]string{"POD_IP": " 10.244.1.7 "},
			resolvConf: filepath.Join(dir, "missing"),
			want:       []string{"10.244.1.7"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := &Environment{getenv: func(name string) string { return tc.env[name] }, resolvConf: tc.resolvConf}
			got := e.Addresses()
			if len(got) != len(tc.want) {
				t.Fatalf("Addresses() = %v, want %v", got, tc.want)
			}
			for i, want := range tc.want {
				if got[i] != netip.MustParseAddr(want) {
					t.Errorf("Addresses()[%d] = %v, want %v", i, got[i], want)
				}
			}
		})
	}
}

func TestNew(t *testing.T) {
	t.Setenv("POD_IP", "192.0.2.7")
	t.Setenv("KUBERNETES_SERVICE_HOST", "")
	got := New().Addresses()
	if len(got) == 0 || got[0] != netip.MustParseAddr("192.0.2.7") {
		t.Errorf("New().Addresses() = %v, want the address of POD_IP first", got)
	}
}
