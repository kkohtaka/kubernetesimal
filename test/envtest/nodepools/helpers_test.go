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

package nodepools

import (
	"context"
	"fmt"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
	"github.com/kkohtaka/kubernetesimal/test/envtest/nodepools/nptest"
)

// claimImage returns a boot image of a PersistentVolumeClaim.
func claimImage(name string) kubernetesimalv1alpha1.BootImage {
	return kubernetesimalv1alpha1.BootImage{
		PersistentVolumeClaim: &kubernetesimalv1alpha1.LocalPersistentVolumeClaimReference{Name: name},
	}
}

// bootSources returns the boot images of the VirtualMachineInstances of the nodes of a NodePool object, by name, and
// an error unless each of them boots from exactly one image, as harness.BootSourceOf says. The virtual machines of the
// etcd members of the namespace are left out.
func bootSources(ctx context.Context, pool *kubernetesimalv1alpha1.NodePool) (map[string]harness.BootSource, error) {
	found, err := nptest.Machines(ctx, pool)()
	if err != nil {
		return nil, err
	}
	sources := map[string]harness.BootSource{}
	for name, vmi := range found {
		source, err := harness.BootSourceOf(vmi)
		if err != nil {
			return nil, fmt.Errorf("virtual machine %q: %w", name, err)
		}
		sources[name] = source
	}
	return sources, nil
}
