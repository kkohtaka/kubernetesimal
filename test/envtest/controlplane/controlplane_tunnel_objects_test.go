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
	"context"
	"time"

	. "github.com/onsi/gomega"
	apierrors "k8s.io/apimachinery/pkg/api/errors"

	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
)

// namesOfTunnelObjects returns the names of the add-on objects of the tunnel, as harness.WorkloadCall names them.
// The suite test/envtest/tunnel tests them.
func namesOfTunnelObjects() []string {
	var names []string
	for _, obj := range harness.TunnelObjects() {
		names = append(names, harness.WorkloadObjectNameOf(obj))
	}
	return names
}

// waitForAllTunnelObjects waits until every add-on object of the tunnel exists, at the latest until deadline.
func waitForAllTunnelObjects(ctx context.Context, deadline time.Time) {
	EventuallyWithOffset(1, func() ([]string, error) {
		var missing []string
		for _, obj := range harness.TunnelObjects() {
			if err := getWorkload(ctx, obj); err != nil {
				if !apierrors.IsNotFound(err) {
					return nil, err
				}
				missing = append(missing, harness.WorkloadObjectNameOf(obj))
			}
		}
		return missing, nil
	}, time.Until(deadline), harness.Interval).Should(BeEmpty(), "missing objects of the tunnel")
}
