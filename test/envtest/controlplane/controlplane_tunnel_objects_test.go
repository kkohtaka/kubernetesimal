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
	"fmt"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
)

// The objects of the tunnel in the workload cluster are objects of the control plane in the workload cluster, which
// the test of CP-191 names. The specs of the tunnel are in the package tunnel, whose helpers of the same names these
// are copies of.

// agentName is the name of the DaemonSet and of the ServiceAccount of the agents.
const agentName = "konnectivity-agent"

// tunnelObjects returns an empty object of each of the objects of the tunnel in the workload cluster, with its
// namespace and name: the identity of the servers (CP-172) and the agents (CP-173).
func tunnelObjects() []client.Object {
	meta := func(namespace, name string) metav1.ObjectMeta {
		return metav1.ObjectMeta{Namespace: namespace, Name: name}
	}
	return []client.Object{
		&rbacv1.ClusterRoleBinding{ObjectMeta: meta("", "kubernetesimal:konnectivity-server")},
		&rbacv1.Role{ObjectMeta: meta("kube-system", "kubernetesimal:konnectivity-server")},
		&rbacv1.RoleBinding{ObjectMeta: meta("kube-system", "kubernetesimal:konnectivity-server")},
		&corev1.ServiceAccount{ObjectMeta: meta("kube-system", agentName)},
		&rbacv1.Role{ObjectMeta: meta("kube-system", "kubernetesimal:konnectivity-agent")},
		&rbacv1.RoleBinding{ObjectMeta: meta("kube-system", "kubernetesimal:konnectivity-agent")},
		&corev1.ConfigMap{ObjectMeta: meta("kube-system", agentName)},
		&appsv1.DaemonSet{ObjectMeta: meta("kube-system", agentName)},
	}
}

// tunnelObjectName returns how harness.WorkloadCall names an object of tunnelObjects.
func tunnelObjectName(obj client.Object) string {
	var kind string
	switch obj.(type) {
	case *rbacv1.ClusterRoleBinding:
		kind = "ClusterRoleBinding"
	case *rbacv1.Role:
		kind = "Role"
	case *rbacv1.RoleBinding:
		kind = "RoleBinding"
	case *corev1.ServiceAccount:
		kind = "ServiceAccount"
	case *corev1.ConfigMap:
		kind = "ConfigMap"
	case *appsv1.DaemonSet:
		kind = "DaemonSet"
	default:
		Fail(fmt.Sprintf("an object of the type %T is not an object of the tunnel", obj))
	}
	return harness.WorkloadObjectName(kind, obj.GetNamespace(), obj.GetName())
}

// namesOfTunnelObjects returns the names of all objects of the tunnel, as harness.WorkloadCall names them.
func namesOfTunnelObjects() []string {
	var names []string
	for _, obj := range tunnelObjects() {
		names = append(names, tunnelObjectName(obj))
	}
	return names
}

// existingTunnelObjects returns a function that returns the UID of each object of the tunnel that exists, by its name.
func existingTunnelObjects(ctx context.Context) func() (map[string]types.UID, error) {
	return func() (map[string]types.UID, error) {
		existing := map[string]types.UID{}
		for _, obj := range tunnelObjects() {
			if err := getWorkload(ctx, obj); err != nil {
				if apierrors.IsNotFound(err) {
					continue
				}
				return nil, err
			}
			existing[tunnelObjectName(obj)] = obj.GetUID()
		}
		return existing, nil
	}
}

// waitForAllTunnelObjects waits until every object of the tunnel exists, at the latest until deadline.
func waitForAllTunnelObjects(ctx context.Context, deadline time.Time) map[string]types.UID {
	var existing map[string]types.UID
	EventuallyWithOffset(1, func() ([]string, error) {
		var err error
		existing, err = existingTunnelObjects(ctx)()
		var missing []string
		for _, name := range namesOfTunnelObjects() {
			if _, ok := existing[name]; !ok {
				missing = append(missing, name)
			}
		}
		return missing, err
	}, time.Until(deadline), harness.Interval).Should(BeEmpty(), "missing objects of the tunnel")
	return existing
}
