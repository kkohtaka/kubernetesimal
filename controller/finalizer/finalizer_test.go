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

package finalizer_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	controllererrors "github.com/kkohtaka/kubernetesimal/controller/errors"
	"github.com/kkohtaka/kubernetesimal/controller/finalizer"
)

// operatorFinalizer is the finalizer that the package sets.
const operatorFinalizer = "kubernetesimal.kkohtaka.org/finalizer"

// otherFinalizer is a finalizer of someone else, such as another controller or a user with kubectl.
const otherFinalizer = "example.com/hold"

func newClient(t *testing.T, objects ...client.Object) client.Client {
	t.Helper()
	scheme := runtime.NewScheme()
	require.NoError(t, clientgoscheme.AddToScheme(scheme))
	return fake.NewClientBuilder().WithScheme(scheme).WithObjects(objects...).Build()
}

func newObject(finalizers ...string) *corev1.ConfigMap {
	return &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{
		Namespace:  "ns",
		Name:       "object",
		Finalizers: finalizers,
	}}
}

// read returns the object as the API server has it.
func read(t *testing.T, c client.Client) *corev1.ConfigMap {
	t.Helper()
	var obj corev1.ConfigMap
	require.NoError(t, c.Get(context.Background(), client.ObjectKey{Namespace: "ns", Name: "object"}, &obj))
	return &obj
}

// addOtherFinalizer adds the finalizer of someone else to the stored object, as another writer would.
func addOtherFinalizer(t *testing.T, c client.Client) {
	t.Helper()
	obj := read(t, c)
	obj.Finalizers = append(obj.Finalizers, otherFinalizer)
	require.NoError(t, c.Update(context.Background(), obj))
}

func TestFinalizersOfOthersAreKept(t *testing.T) {
	ctx := context.Background()

	for name, tc := range map[string]struct {
		initial []string
		write   func(context.Context, client.Client, client.Object) error
		want    []string
	}{
		"setting the finalizer": {
			write: finalizer.SetFinalizer,
			want:  []string{otherFinalizer, operatorFinalizer},
		},
		"removing the finalizer": {
			initial: []string{operatorFinalizer},
			write:   finalizer.UnsetFinalizer,
			want:    []string{otherFinalizer},
		},
	} {
		t.Run(name+" from an object read before another writer added its finalizer", func(t *testing.T) {
			c := newClient(t, newObject(tc.initial...))
			stale := read(t, c)
			addOtherFinalizer(t, c)

			err := tc.write(ctx, c, stale)
			assert.Contains(t, read(t, c).Finalizers, otherFinalizer, "the finalizer of another writer was dropped")
			require.Error(t, err, "the write from a stale object succeeded")
			assert.True(t, controllererrors.ShouldRequeue(err),
				"a conflict is not retried quietly, but becomes an error: %v", err)
			assert.True(t, apierrors.IsConflict(err), "the error is not a conflict: %v", err)

			// The next pass reads the object again, and writes its finalizer next to the other one.
			require.NoError(t, tc.write(ctx, c, read(t, c)))
			assert.ElementsMatch(t, tc.want, read(t, c).Finalizers)
		})

		t.Run(name+" from an object that is up to date", func(t *testing.T) {
			c := newClient(t, newObject(append([]string{otherFinalizer}, tc.initial...)...))

			require.NoError(t, tc.write(ctx, c, read(t, c)))
			assert.ElementsMatch(t, tc.want, read(t, c).Finalizers)
		})
	}
}
