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
	"bufio"
	"bytes"
	"net/netip"
	"os"
	"strings"
)

const (
	// podIPVariable is the environment variable that the Deployment of the operator sets to the address of its Pod.
	podIPVariable = "POD_IP"
	// serviceHostVariable is the environment variable that the kubelet sets to the address of the Service kubernetes
	// of the namespace default.
	serviceHostVariable = "KUBERNETES_SERVICE_HOST"
	// resolvConf is the file that names the name servers of the Pod of the operator.
	resolvConf = "/etc/resolv.conf"
)

// Environment reads the management addresses from the environment of the Pod of the operator: the variables POD_IP
// and KUBERNETES_SERVICE_HOST, and the lines nameserver of /etc/resolv.conf. It reads them again on every call, so
// that an operator that moved to another Pod sees the addresses of that Pod.
type Environment struct {
	getenv     func(string) string
	resolvConf string
}

var _ Interface = (*Environment)(nil)

// New returns an Environment that reads the environment of this process.
func New() *Environment {
	return &Environment{getenv: os.Getenv, resolvConf: resolvConf}
}

// Addresses returns the address of the Pod, the address of the Service kubernetes, and the name servers, in that
// order. One that is not set or cannot be read is left out.
func (e *Environment) Addresses() []netip.Addr {
	var addresses []netip.Addr
	for _, variable := range []string{podIPVariable, serviceHostVariable} {
		if address, err := netip.ParseAddr(strings.TrimSpace(e.getenv(variable))); err == nil {
			addresses = append(addresses, address)
		}
	}
	data, err := os.ReadFile(e.resolvConf)
	if err != nil {
		return addresses
	}
	scanner := bufio.NewScanner(bytes.NewReader(data))
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) < 2 || fields[0] != "nameserver" {
			continue
		}
		if address, err := netip.ParseAddr(fields[1]); err == nil {
			addresses = append(addresses, address)
		}
	}
	return addresses
}
