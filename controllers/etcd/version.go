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

package etcd

import (
	"context"
	"fmt"

	"go.opentelemetry.io/otel/trace"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/etcdclient"
	"github.com/kkohtaka/kubernetesimal/etcdrelease"
	k8s_service "github.com/kkohtaka/kubernetesimal/k8s/service"
	"github.com/kkohtaka/kubernetesimal/observability/tracing"
)

// probeVersion sets status.version and the condition VersionUpToDate of a status, from the versions that the members
// run and the cluster version that etcd reports through the cluster Service (ETCD-205, ETCD-206, ETCD-113). It returns
// an error only when the members cannot be listed, and leaves the status as it is then.
func probeVersion(
	ctx context.Context,
	c client.Client,
	etcd etcdclient.Interface,
	obj client.Object,
	spec *kubernetesimalv1alpha1.EtcdSpec,
	status *kubernetesimalv1alpha1.EtcdStatus,
) error {
	var span trace.Span
	ctx, span = tracing.FromContext(ctx).Start(ctx, "probeVersion")
	defer span.End()

	// Every member counts from the creation of its EtcdNode until its virtual machine is deleted, which the
	// finalizer of the EtcdNode waits for.
	nodes, err := getComponentEtcdNodes(ctx, c, obj)
	if err != nil {
		return fmt.Errorf("unable to list component EtcdNodes: %w", err)
	}
	members := make([]string, 0, len(nodes))
	for _, node := range nodes {
		members = append(members, node.Spec.Version)
	}

	clusterVersion, reported := readClusterVersion(ctx, c, etcd, obj, status)
	version, reason, message := versionStatus(spec.VersionOrDefault(), members, clusterVersion, reported)
	if version != "" {
		status.Version = version
	}
	status.WithVersionUpToDate(obj.GetGeneration(), reason, message).DeepCopyInto(status)
	return nil
}

// readClusterVersion returns the cluster version that etcd reports through the cluster Service, with the client
// certificate and the checks of ETCD-017, and false when etcd cannot be reached.
func readClusterVersion(
	ctx context.Context,
	c client.Client,
	etcd etcdclient.Interface,
	obj client.Object,
	status *kubernetesimalv1alpha1.EtcdStatus,
) (string, bool) {
	logger := log.FromContext(ctx)
	if status.ServiceRef == nil {
		return "", false
	}
	address, err := k8s_service.GetAddressFromServiceRef(ctx, c, obj.GetNamespace(), "etcd", status.ServiceRef)
	if err != nil {
		logger.V(4).Info("Skip reading the cluster version since the address of the cluster is unknown.", "reason", err)
		return "", false
	}
	tlsConfig, err := getEtcdTLSConfig(ctx, c, obj, status, serviceServerName(obj, status.ServiceRef.Name))
	if err != nil || tlsConfig == nil {
		logger.V(4).Info("Skip reading the cluster version since the certificates are not prepared.", "reason", err)
		return "", false
	}
	clusterVersion, err := etcd.ClusterVersion(ctx, address, tlsConfig)
	if err != nil {
		logger.V(4).Info("The cluster version of etcd was not read.", "reason", err)
		return "", false
	}
	return clusterVersion, true
}

// versionStatus returns status.version, which is empty when it is to stay as it is, and the reason and the message of
// the condition VersionUpToDate, from spec.version, the versions that the members run, and the cluster version that
// etcd reports, when reported is true.
//
// status.version is the lowest version that a member runs, while etcd reports the cluster version of its minor
// version (ETCD-205). The reasons are those of ETCD-113, taken in the order of its table.
func versionStatus(version string, members []string, clusterVersion string, reported bool) (string, string, string) {
	clusterMinor, clusterKnown := etcdrelease.MinorVersion(clusterVersion)
	clusterKnown = reported && clusterKnown

	var written string
	if lowest, ok := lowestVersion(members); ok && clusterKnown {
		if minor, _ := etcdrelease.MinorVersion(lowest); minor == clusterMinor {
			written = lowest
		}
	}

	versionMinor, versionKnown := etcdrelease.MinorVersion(version)
	if clusterKnown && versionKnown {
		if higher, _ := etcdrelease.CompareVersions(clusterMinor+".0", versionMinor+".0"); higher > 0 {
			return written, kubernetesimalv1alpha1.EtcdReasonClusterVersionHigher, fmt.Sprintf(
				"etcd reports the cluster version %s, of a higher minor version than spec.version %s: the operator "+
					"does not take a cluster back to an earlier minor version, so change spec.version to a version of %s",
				clusterVersion, version, clusterMinor)
		}
	}

	running := 0
	for _, member := range members {
		if member == version {
			running++
		}
	}
	if others := len(members) - running; others > 0 {
		return written, kubernetesimalv1alpha1.EtcdReasonMembersOfAnotherVersion, fmt.Sprintf(
			"%s %s, and %s another version", countMembers(running, "runs", "run"), version,
			countMembers(others, "runs", "run"))
	}

	switch {
	case !reported:
		return written, kubernetesimalv1alpha1.EtcdReasonClusterVersionNotReported,
			"etcd cannot be reached through the cluster Service to read its cluster version"
	case !clusterKnown:
		return written, kubernetesimalv1alpha1.EtcdReasonClusterVersionNotReported, fmt.Sprintf(
			"etcd has not decided its cluster version yet: it reports %q", clusterVersion)
	case clusterMinor != versionMinor:
		return written, kubernetesimalv1alpha1.EtcdReasonClusterVersionNotReported, fmt.Sprintf(
			"etcd reports the cluster version %s, and has not raised it to %s yet", clusterVersion, versionMinor)
	}
	return written, kubernetesimalv1alpha1.EtcdReasonUpToDate, fmt.Sprintf(
		"every member runs %s, and etcd reports the cluster version %s", version, clusterVersion)
}

// lowestVersion returns the lowest of versions, and false when there is none or one of them is not of the form
// MAJOR.MINOR.PATCH, so that nothing can be said of the lowest.
func lowestVersion(versions []string) (string, bool) {
	var lowest string
	for _, version := range versions {
		if _, ok := etcdrelease.MinorVersion(version); !ok {
			return "", false
		}
		if lowest == "" {
			lowest = version
			continue
		}
		if order, _ := etcdrelease.CompareVersions(version, lowest); order < 0 {
			lowest = version
		}
	}
	return lowest, lowest != ""
}

// countMembers says how many members there are, with the verb that fits the number.
func countMembers(n int, singular, plural string) string {
	if n == 1 {
		return fmt.Sprintf("1 member %s", singular)
	}
	return fmt.Sprintf("%d members %s", n, plural)
}
