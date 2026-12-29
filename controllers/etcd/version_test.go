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
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
)

// statusWith returns a status with the conditions Ready, MembersHealthy, and VersionUpToDate of the given values.
func statusWith(ready, membersHealthy, versionUpToDate bool) *kubernetesimalv1alpha1.EtcdStatus {
	status := &kubernetesimalv1alpha1.EtcdStatus{}
	for conditionType, value := range map[string]bool{
		kubernetesimalv1alpha1.EtcdConditionTypeReady:           ready,
		kubernetesimalv1alpha1.EtcdConditionTypeMembersHealthy:  membersHealthy,
		kubernetesimalv1alpha1.EtcdConditionTypeVersionUpToDate: versionUpToDate,
	} {
		condition := metav1.Condition{Type: conditionType, Status: metav1.ConditionFalse, Reason: "Test"}
		if value {
			condition.Status = metav1.ConditionTrue
		}
		status.Conditions = append(status.Conditions, condition)
	}
	return status
}

func TestTheProberProbesAClusterOftenWhileItsVersionIsNotUpToDate(t *testing.T) {
	// A healthy cluster whose version is up to date is probed every three minutes. While VersionUpToDate is not True,
	// the removal of the last old member and the raise of the cluster version change no object that the prober
	// watches, so it probes every five seconds to see them within the minute of ETCD-205 and ETCD-206.
	assert.Equal(t, 3*time.Minute, getProbeInterval(statusWith(true, true, true)))
	assert.Equal(t, 5*time.Second, getProbeInterval(statusWith(true, true, false)))
	assert.Equal(t, 5*time.Second, getProbeInterval(statusWith(false, true, true)))
	assert.Equal(t, 5*time.Second, getProbeInterval(statusWith(true, false, true)))
	assert.Equal(t, 5*time.Second, getProbeInterval(&kubernetesimalv1alpha1.EtcdStatus{}))
}
