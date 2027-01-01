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

package harness

import (
	"context"

	corev1 "k8s.io/api/core/v1"
	eventsv1 "k8s.io/api/events/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
)

// DefaultWarningSize is the warning size of a member of the default size, 2Gi, in bytes: a fifth of its memory,
// rounded down (docs/specs/etcd/spec.md, Terms).
const DefaultWarningSize = int64(429496729)

// DatabaseCondition returns the condition DatabaseSizeWithinLimit of an Etcd object, or nil while it has none.
func DatabaseCondition(ctx context.Context, e *kubernetesimalv1alpha1.Etcd) func() (*metav1.Condition, error) {
	return func() (*metav1.Condition, error) {
		status, err := EtcdStatus(ctx, e)()
		if err != nil {
			return nil, err
		}
		return meta.FindStatusCondition(status.Conditions,
			kubernetesimalv1alpha1.EtcdConditionTypeDatabaseSizeWithinLimit), nil
	}
}

// WarningEvents returns the notes of the events of the type Warning with a reason that were recorded for an Etcd
// object, a note once for each time that the event was recorded.
func WarningEvents(ctx context.Context, e *kubernetesimalv1alpha1.Etcd, reason string) func() ([]string, error) {
	return func() ([]string, error) {
		var events eventsv1.EventList
		if err := K8sClient.List(ctx, &events, client.InNamespace(e.Namespace)); err != nil {
			return nil, err
		}
		var notes []string
		for i := range events.Items {
			event := &events.Items[i]
			if event.Type != corev1.EventTypeWarning || event.Reason != reason {
				continue
			}
			if event.Regarding.Kind != "Etcd" || event.Regarding.Name != e.Name || event.Regarding.UID != e.UID {
				continue
			}
			count := 1
			if event.Series != nil && int(event.Series.Count) > count {
				count = int(event.Series.Count)
			}
			for range count {
				notes = append(notes, event.Note)
			}
		}
		return notes, nil
	}
}
