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

package harness

import (
	"net/netip"
	"sync"

	"github.com/kkohtaka/kubernetesimal/managementaddress"
)

// FakeManagementAddresses gives the control plane reconciler the management addresses that a test chooses, in place
// of the addresses of the Pod that runs the tests. It gives none until a test sets some.
type FakeManagementAddresses struct {
	mu        sync.Mutex
	addresses []netip.Addr
}

var _ managementaddress.Interface = (*FakeManagementAddresses)(nil)

// Addresses returns the addresses that a test set last.
func (f *FakeManagementAddresses) Addresses() []netip.Addr {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]netip.Addr(nil), f.addresses...)
}

// Set makes the fake give these addresses from now on, or none.
func (f *FakeManagementAddresses) Set(addresses ...string) {
	parsed := make([]netip.Addr, 0, len(addresses))
	for _, address := range addresses {
		parsed = append(parsed, netip.MustParseAddr(address))
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.addresses = parsed
}
