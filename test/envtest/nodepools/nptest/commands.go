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

package nptest

import (
	"context"
	"strings"

	"github.com/onsi/gomega"
	"k8s.io/apimachinery/pkg/types"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
)

// IsImageCheck reports whether a command is the check of NP-020: a script that asks kubeadm for its version and does
// not join.
func IsImageCheck(call harness.CommandCall) bool {
	script := string(call.Stdin)
	return strings.Contains(script, "kubeadm version") && !strings.Contains(script, "kubeadm join")
}

// IsJoin reports whether a command runs kubeadm join.
func IsJoin(call harness.CommandCall) bool {
	return strings.Contains(string(call.Stdin), "kubeadm join") || strings.Contains(call.Command, "kubeadm join")
}

// NodeAddresses returns the names of the nodes of a NodePool object by the addresses of their virtual machines.
func NodeAddresses(ctx context.Context, pool *kubernetesimalv1alpha1.NodePool) (map[string]string, error) {
	found, err := Machines(ctx, pool)()
	if err != nil {
		return nil, err
	}
	addresses := map[string]string{}
	for name, vmi := range found {
		if address := harness.AddressOf(vmi); address != "" {
			addresses[address] = name
		}
	}
	return addresses, nil
}

// waitForAddress waits until the virtual machine of a node of a NodePool object has an address, and returns it.
func waitForAddress(ctx context.Context, pool *kubernetesimalv1alpha1.NodePool, name string) string {
	var address string
	gomega.EventuallyWithOffset(1, func() (string, error) {
		addresses, err := NodeAddresses(ctx, pool)
		if err != nil {
			return "", err
		}
		for a, n := range addresses {
			if n == name {
				address = a
			}
		}
		return address, nil
	}, harness.Timeout, harness.Interval).ShouldNot(gomega.BeEmpty())
	return address
}

// CallsToNode returns the commands that were run on the machine of a node of a NodePool object.
func CallsToNode(ctx context.Context, pool *kubernetesimalv1alpha1.NodePool, name string) []harness.CommandCall {
	return harness.Machines.CallsTo(waitForAddress(ctx, pool, name))
}

// CountCalls returns a function that counts the commands that were run on the machine of a node and that match.
func CountCalls(
	ctx context.Context,
	pool *kubernetesimalv1alpha1.NodePool,
	name string,
	match func(harness.CommandCall) bool,
) func() int {
	return func() int {
		n := 0
		for _, call := range CallsToNode(ctx, pool, name) {
			if match(call) {
				n++
			}
		}
		return n
	}
}

// WorkerNode reads the WorkerNode object of a node.
func WorkerNode(ctx context.Context, namespace, name string) func() (*kubernetesimalv1alpha1.WorkerNode, error) {
	return func() (*kubernetesimalv1alpha1.WorkerNode, error) {
		var node kubernetesimalv1alpha1.WorkerNode
		err := harness.K8sClient.Get(ctx, types.NamespacedName{Namespace: namespace, Name: name}, &node)
		return &node, err
	}
}
