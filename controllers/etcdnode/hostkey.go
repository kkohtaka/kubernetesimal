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
	"context"

	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/kkohtaka/kubernetesimal/controllers/internal/guest"
)

// newHostKeySecretName returns the name of the Secret that holds the SSH host key of a member (ETCD-091).
func newHostKeySecretName(obj client.Object) string {
	return "ssh-host-keypair-" + obj.GetName()
}

// reconcileHostKey returns the SSH host key of a member, as guest.ReconcileHostKey does.
func reconcileHostKey(
	ctx context.Context,
	c client.Client,
	scheme *runtime.Scheme,
	obj client.Object,
) (*guest.HostKey, error) {
	return guest.ReconcileHostKey(ctx, c, scheme, obj, newHostKeySecretName(obj), newUserDataName(obj))
}

// getHostPublicKey returns the public SSH host key of a member, as guest.GetHostPublicKey does.
func getHostPublicKey(ctx context.Context, c client.Client, obj client.Object) ([]byte, error) {
	return guest.GetHostPublicKey(ctx, c, obj, newHostKeySecretName(obj))
}

// finalizeHostKey deletes the Secret of the SSH host key of a member, as guest.FinalizeHostKey does.
func finalizeHostKey(ctx context.Context, c client.Client, obj client.Object) error {
	return guest.FinalizeHostKey(ctx, c, obj, newHostKeySecretName(obj))
}
