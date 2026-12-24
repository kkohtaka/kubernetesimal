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

package controlplane

import (
	"testing"
)

func TestClusterDNSAddress(t *testing.T) {
	for _, tc := range []struct {
		serviceCIDR, want string
		wantErr           bool
	}{
		{serviceCIDR: "10.96.0.0/16", want: "10.96.0.10"},
		{serviceCIDR: "10.112.16.0/20", want: "10.112.16.10"},
		{serviceCIDR: "192.168.200.16/28", want: "192.168.200.26"},
		{serviceCIDR: "192.168.200.16/29", wantErr: true},
		{serviceCIDR: "not a network", wantErr: true},
	} {
		t.Run(tc.serviceCIDR, func(t *testing.T) {
			got, err := clusterDNSAddress(tc.serviceCIDR)
			if (err != nil) != tc.wantErr || got != tc.want {
				t.Errorf("clusterDNSAddress(%q) = %q, %v, want %q", tc.serviceCIDR, got, err, tc.want)
			}
		})
	}
}
