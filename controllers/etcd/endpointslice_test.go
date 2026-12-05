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

package etcd

import (
	"reflect"
	"testing"

	kubevirtv1 "kubevirt.io/api/core/v1"
)

func TestGetIPv4Addresses(t *testing.T) {
	for _, tc := range []struct {
		name       string
		interfaces []kubevirtv1.VirtualMachineInstanceNetworkInterface
		want       []string
	}{
		{name: "no interfaces"},
		{
			name:       "an interface without an address",
			interfaces: []kubevirtv1.VirtualMachineInstanceNetworkInterface{{Name: "default"}},
		},
		{
			name: "the addresses of an interface, of which only IPv4 ones are kept",
			interfaces: []kubevirtv1.VirtualMachineInstanceNetworkInterface{
				{Name: "default", IP: "10.244.0.5", IPs: []string{"10.244.0.5", "fd00::5"}},
			},
			want: []string{"10.244.0.5"},
		},
		{
			name: "only the first address when the list is not reported",
			interfaces: []kubevirtv1.VirtualMachineInstanceNetworkInterface{
				{Name: "default", IP: "10.244.0.5"},
			},
			want: []string{"10.244.0.5"},
		},
		{
			name: "every address once, from every interface, skipping what does not parse",
			interfaces: []kubevirtv1.VirtualMachineInstanceNetworkInterface{
				{Name: "default", IPs: []string{"10.244.0.5", "not-an-address"}},
				{Name: "second", IPs: []string{"10.244.0.5", "192.168.0.7"}},
			},
			want: []string{"10.244.0.5", "192.168.0.7"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			vmi := &kubevirtv1.VirtualMachineInstance{
				Status: kubevirtv1.VirtualMachineInstanceStatus{Interfaces: tc.interfaces},
			}
			if got := getIPv4Addresses(vmi); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}
