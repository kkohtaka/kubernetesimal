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

package clusters

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	gomegatypes "github.com/onsi/gomega/types"
	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
)

// These tests claim CLUSTER-141 end to end: the condition DataEncrypted of a Cluster object follows the condition of
// its ControlPlane object as the control plane goes through the encryption of a new cluster. The unit tests of
// controllers/cluster/encryption_test.go claim each case of the requirement.

// dataEncrypted matches a status of a Cluster object whose condition DataEncrypted has a status, a reason, and the
// message of CLUSTER-073 for the condition of the ControlPlane object of the same status and reason.
func dataEncrypted(cluster *kubernetesimalv1alpha1.Cluster, status metav1.ConditionStatus,
	reason string) gomegatypes.GomegaMatcher {
	return clusterCondition(kubernetesimalv1alpha1.ClusterConditionTypeDataEncrypted, status, reason,
		Equal(fmt.Sprintf("The condition DataEncrypted of the ControlPlane object %s is %s with the reason %s.",
			cluster.Name, status, reason)))
}

// answerLoadedConfiguration makes every replica of the API server of a cluster report that it has loaded the
// configuration that the Secret of the keys holds at the moment it is asked.
func answerLoadedConfiguration(ctx context.Context, cluster *kubernetesimalv1alpha1.Cluster) {
	harness.APIServers.AnswerLoadedEncryptionConfig(func(string) (string, error) {
		var secret corev1.Secret
		if err := harness.K8sClient.Get(ctx, types.NamespacedName{
			Namespace: cluster.Namespace, Name: "encryption-config-" + cluster.Name,
		}, &secret); err != nil {
			return "", err
		}
		data, ok := secret.Data["config.yaml"]
		if !ok {
			return "", errors.New("no configuration")
		}
		sum := sha256.Sum256(data)
		return "sha256:" + hex.EncodeToString(sum[:]), nil
	})
	DeferCleanup(func() { harness.APIServers.AnswerLoadedEncryptionConfig(nil) })
}

// listAPIServerReplica writes an EndpointSlice of the Service of the API server of a cluster that lists one replica,
// as the management cluster does.
func listAPIServerReplica(ctx context.Context, cluster *kubernetesimalv1alpha1.Cluster) {
	slice := &discoveryv1.EndpointSlice{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: cluster.Namespace,
			Name:      cluster.Name + "-apiserver-test",
			Labels:    map[string]string{discoveryv1.LabelServiceName: cluster.Name + "-apiserver"},
		},
		AddressType: discoveryv1.AddressTypeIPv4,
		Endpoints: []discoveryv1.Endpoint{{
			Addresses:  []string{"10.0.0.1"},
			Conditions: discoveryv1.EndpointConditions{Ready: ptr.To(true)},
			TargetRef: &corev1.ObjectReference{
				Kind: "Pod", Namespace: cluster.Namespace, Name: cluster.Name + "-apiserver-1-a",
			},
		}},
	}
	ExpectWithOffset(1, harness.K8sClient.Create(ctx, slice)).To(Succeed())
}

var _ = Describe("The condition DataEncrypted of a Cluster object", Serial, func() {
	var (
		ctx       context.Context
		namespace string
	)

	BeforeEach(func() {
		ctx = context.Background()
		namespace = setUp(ctx)
		deleteWorkloadNodesAndPods(ctx)
	})

	It("[CLUSTER-141] says what the condition of the ControlPlane object says as the data of a new cluster is "+
		"encrypted, and Available does not depend on it", func() {
		m := harness.NewMemberModel(ctx, namespace)
		cluster := newCluster(ctx, namespace, "sealed", withPools())
		harness.WorkloadClusters.Serve(namespace, cluster.Name)
		status := clusterStatus(ctx, cluster)

		By("a control plane that has no replica yet")
		Eventually(status, within, harness.Interval).Should(
			dataEncrypted(cluster, metav1.ConditionFalse, kubernetesimalv1alpha1.ControlPlaneReasonWaitingForAPIServer))

		By("replicas that no EndpointSlice lists yet, of an API server that answers")
		readyEtcdOf(ctx, m, cluster)
		answerAPIServer(ctx, cluster, apiServerVersion)
		Eventually(status, within, harness.Interval).Should(SatisfyAll(
			dataEncrypted(cluster, metav1.ConditionFalse, kubernetesimalv1alpha1.ControlPlaneReasonLoadingConfiguration),
			available(metav1.ConditionTrue, "ControlPlaneAvailable", Not(BeEmpty())),
		))

		By("a replica that is listed and loads every configuration, and an etcd cluster without a plain value")
		answerLoadedConfiguration(ctx, cluster)
		listAPIServerReplica(ctx, cluster)
		Eventually(status, within, harness.Interval).Should(SatisfyAll(
			dataEncrypted(cluster, metav1.ConditionTrue, kubernetesimalv1alpha1.ControlPlaneReasonEncrypted),
			available(metav1.ConditionTrue, "ControlPlaneAvailable", Not(BeEmpty())),
		))
		expectWellFormedConditions(ctx, cluster)
	})
})
