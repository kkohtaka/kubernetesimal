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

package v1alpha1

import (
	"errors"
	"fmt"
	"sort"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// These tests claim CLUSTER-151 to CLUSTER-155 of docs/specs/cluster/spec.md, and CLUSTER-159 with them: in this suite
// the operator never runs, so the API server judges every change of spec.etcd.version by the status.etcdVersion that
// the test writes in its place, or by its absence. Every case runs against a Cluster object and against an Etcd
// object with the same versions, and the two answers have to be the same (CLUSTER-155): the table of the cases of
// etcd_version_update_schema_test.go is the one table of both kinds.

// clusterWords turns what an error of the Etcd kind says into what the same error of the Cluster kind says, which
// names the etcd cluster and status.etcdVersion.
var clusterWords = strings.NewReplacer("the cluster", "the etcd cluster", "status.version", "status.etcdVersion")

// clusterClaims turns the claims of a case of the Etcd kind into the requirements of the Cluster kind that state the
// same rule.
var clusterClaims = strings.NewReplacer(
	"[ETCD-201]", "[CLUSTER-151]",
	"[ETCD-202]", "[CLUSTER-152]",
	"[ETCD-203]", "[CLUSTER-153]",
	"[ETCD-212]", "[CLUSTER-154]",
	"[ETCD-204]", "[CLUSTER-155]",
)

// etcdVersionKind is a kind whose version of etcd is judged by the rules of ETCD-201 to ETCD-212: the Etcd kind, and
// the Cluster kind with spec.etcd.version and status.etcdVersion.
type etcdVersionKind struct {
	name string
	// field is the field of the version, and status the field that it is judged by.
	field, status []string
	// newObject returns an object of the kind with the version, which the test creates.
	newObject func(version string) *unstructured.Unstructured
}

var (
	etcdKind = etcdVersionKind{
		name:   "Etcd",
		field:  []string{"spec", "version"},
		status: []string{"status", "version"},
		newObject: func(version string) *unstructured.Unstructured {
			return newEtcdObject(with("version", version))
		},
	}
	clusterKind = etcdVersionKind{
		name:   "Cluster",
		field:  []string{"spec", "etcd", "version"},
		status: []string{"status", "etcdVersion"},
		newObject: func(version string) *unstructured.Unstructured {
			return newClusterObject(clusterSpecWith(version, "etcd", "version"))
		},
	}
)

// fieldName returns the name of the field of the version as an error names it, such as spec.etcd.version.
func (k etcdVersionKind) fieldName() string {
	return strings.Join(k.field, ".")
}

// at creates an object of the kind with the version from, and writes the status field as the operator would, unless
// cluster is empty. It returns the object as the API server stores it.
func (k etcdVersionKind) at(from, cluster string) *unstructured.Unstructured {
	object := k.newObject(from)
	ExpectWithOffset(2, k8sClient.Create(ctx, object)).To(Succeed())
	if cluster != "" {
		ExpectWithOffset(2, unstructured.SetNestedField(object.Object, cluster, k.status...)).To(Succeed())
		ExpectWithOffset(2, k8sClient.Status().Update(ctx, object)).To(Succeed(), "the status was not written")
	}
	stored := &unstructured.Unstructured{}
	stored.SetGroupVersionKind(object.GroupVersionKind())
	ExpectWithOffset(2, k8sClient.Get(ctx, client.ObjectKeyFromObject(object), stored)).To(Succeed())
	got, _, err := unstructured.NestedString(stored.Object, k.status...)
	ExpectWithOffset(2, err).NotTo(HaveOccurred())
	ExpectWithOffset(2, got).To(Equal(cluster), "the API server does not keep %s", strings.Join(k.status, "."))
	return stored
}

// change updates the version of an object to version, as a dry run when dryRun is set, and returns the answer.
func (k etcdVersionKind) change(object *unstructured.Unstructured, version string, dryRun bool) versionAnswer {
	changed := object.DeepCopy()
	ExpectWithOffset(2, unstructured.SetNestedField(changed.Object, version, k.field...)).To(Succeed())
	var opts []client.UpdateOption
	if dryRun {
		opts = append(opts, client.DryRunAll)
	}
	return answerOf(k8sClient.Update(ctx, changed, opts...), k.fieldName())
}

// versionAnswer is the answer of the API server to a change of the version: accepted, or rejected with the messages
// of the causes on the field of the version, in order.
type versionAnswer struct {
	accepted bool
	messages []string
}

func (a versionAnswer) String() string {
	if a.accepted {
		return "accepted"
	}
	return fmt.Sprintf("rejected with %q", a.messages)
}

// answerOf returns the answer that an error of an update is, with the causes on field. An error that is not a
// rejection of the request as invalid fails the test.
func answerOf(err error, field string) versionAnswer {
	if err == nil {
		return versionAnswer{accepted: true}
	}
	ExpectWithOffset(3, apierrors.IsInvalid(err)).To(BeTrue(), "the request failed for another reason: %v", err)
	var status apierrors.APIStatus
	ExpectWithOffset(3, errors.As(err, &status)).To(BeTrue(), "the error has no status: %v", err)
	details := status.Status().Details
	ExpectWithOffset(3, details).NotTo(BeNil(), "the error has no details: %v", err)
	answer := versionAnswer{}
	for _, cause := range details.Causes {
		if cause.Field == field {
			answer.messages = append(answer.messages, cause.Message)
		}
	}
	ExpectWithOffset(3, answer.messages).NotTo(BeEmpty(), "no cause of the error names %s: %v", field, err)
	sort.Strings(answer.messages)
	return answer
}

// inClusterWords returns the answer of the Etcd kind in the words of the Cluster kind.
func (a versionAnswer) inClusterWords() versionAnswer {
	if a.accepted {
		return a
	}
	translated := versionAnswer{}
	for _, message := range a.messages {
		translated.messages = append(translated.messages, clusterWords.Replace(message))
	}
	return translated
}

// expectSameAnswer expects that a Cluster object and an Etcd object answer a change of their version, from the version
// from to the version to while their status field is cluster, the same, with the same text in their own words, and
// returns the answer of the Cluster object.
func expectSameAnswer(from, to, cluster string, dryRun bool) versionAnswer {
	etcd := etcdKind.change(etcdKind.at(from, cluster), to, dryRun)
	got := clusterKind.change(clusterKind.at(from, cluster), to, dryRun)
	ExpectWithOffset(1, got).To(Equal(etcd.inClusterWords()),
		"a change from %s to %s with the status %q: the Etcd kind's answer is %s", from, to, cluster, etcd)
	return got
}

// clusterCase returns the name of a case of the Etcd kind as a case of the Cluster kind.
func clusterCase(c versionChange) string {
	cluster := "without status.etcdVersion"
	if c.cluster != "" {
		cluster = "while status.etcdVersion is " + c.cluster
	}
	outcome := "is accepted"
	if c.rejected != nil {
		var parts []string
		for _, part := range c.rejected {
			parts = append(parts, clusterWords.Replace(part))
		}
		outcome = fmt.Sprintf("is rejected with an error on spec.etcd.version that says %q", parts)
	}
	claims := clusterClaims.Replace(c.claims)
	if !strings.Contains(claims, "[CLUSTER-155]") {
		claims += " [CLUSTER-155]"
	}
	return fmt.Sprintf("%s a change of spec.etcd.version from %s to %s %s %s, as for an Etcd object", claims,
		c.from, c.to, cluster, outcome)
}

// sweptVersions are versions of every supported minor version, at both sides of each minimum patch version, and
// sweptStatuses the values of status.etcdVersion that the sweep judges them by: none, the same versions, and versions
// of a minor version before and after the supported ones.
var (
	sweptVersions = []string{
		"3.5.0", "3.5.31", "3.5.32", "3.5.37", "3.6.0", "3.6.10", "3.6.11", "3.6.18", "3.7.0", "3.7.5",
	}
	sweptStatuses = append([]string{"", "3.4.20", "4.0.0"}, sweptVersions...)
)

var _ = Describe("A Cluster object, while the operator is not running, with a change of spec.etcd.version", func() {
	for _, change := range versionChanges {
		It(clusterCase(change), func() {
			got := expectSameAnswer(change.from, change.to, change.cluster, false)
			if change.rejected == nil {
				Expect(got.accepted).To(BeTrue(), "the change was %s", got)
				return
			}
			Expect(got.accepted).To(BeFalse(), "the change was accepted")
			for _, part := range change.rejected {
				Expect(got.messages).To(ContainElement(ContainSubstring(clusterWords.Replace(part))))
			}
		})
	}

	It("[CLUSTER-155] [CLUSTER-151] [CLUSTER-152] [CLUSTER-153] [CLUSTER-154] gives the answer of the Etcd kind to "+
		"every change between versions of every supported minor version, with status.etcdVersion set and not set",
		func() {
			for _, cluster := range sweptStatuses {
				for _, from := range sweptVersions {
					etcd := etcdKind.at(from, cluster)
					object := clusterKind.at(from, cluster)
					for _, to := range sweptVersions {
						want := etcdKind.change(etcd, to, true).inClusterWords()
						Expect(clusterKind.change(object, to, true)).To(Equal(want),
							"a change from %s to %s with the status %q", from, to, cluster)
					}
				}
			}
		})

	It("[CLUSTER-154] rejects the second of two changes of the minor version in a row without status.etcdVersion, "+
		"after a change of the patch version", func() {
		object := clusterKind.at("3.5.31", "")
		Expect(clusterKind.change(object, "3.5.37", false).accepted).To(BeTrue())
		Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(object), object)).To(Succeed())
		got := clusterKind.change(object, "3.6.18", false)
		Expect(got.accepted).To(BeFalse())
		Expect(got.messages).To(ContainElement(ContainSubstring(
			"before the operator has reported the version of the etcd cluster in status.etcdVersion")))
	})

	It("[CLUSTER-151] [CLUSTER-152] [CLUSTER-153] [CLUSTER-154] names the version that the etcd cluster is at, or "+
		"that status.etcdVersion is not set yet, in the message of each rule", func() {
		for _, c := range []struct {
			from, to, cluster string
			message           string
		}{
			{"3.7.5", "3.6.18", "3.7.5", "lowers the minor version: the etcd cluster is at 3.7.5"},
			{"3.5.37", "3.7.5", "3.5.37", "skips a minor version: the etcd cluster is at 3.5.37"},
			{"3.6.10", "3.7.5", "3.6.10", "needs a later patch version first: the etcd cluster is at 3.6.10; an " +
				"update to 3.6 needs 3.5.32 or later, and an update to 3.7 needs 3.6.11 or later"},
			{"3.6.18", "3.7.5", "", "changes the minor version before the operator has reported the version of the " +
				"etcd cluster in status.etcdVersion"},
		} {
			// The API server puts "Invalid value: " before the message of a rule in the cause.
			got := clusterKind.change(clusterKind.at(c.from, c.cluster), c.to, false)
			Expect(got).To(Equal(versionAnswer{messages: []string{"Invalid value: " + c.message}}),
				"a change from %s to %s with the status %q", c.from, c.to, c.cluster)
		}
	})

	It("[CLUSTER-155] [CLUSTER-159] accepts every update that leaves spec.etcd.version as it is, and every write of "+
		"the status, whatever spec.etcd.version and status.etcdVersion are", func() {
		for _, versions := range [][2]string{
			{"3.5.6", "3.7.5"}, {"3.7.5", "3.5.0"}, {"3.6.0", "3.6.18"}, {"3.5.0", "3.5.0"}, {"3.7.5", ""},
		} {
			By(fmt.Sprintf("an object at %s with status.etcdVersion %q", versions[0], versions[1]))
			object := clusterKind.at(versions[0], versions[1])
			Expect(unstructured.SetNestedField(object.Object, int64(5), "spec", "etcd", "replicas")).To(Succeed())
			Expect(k8sClient.Update(ctx, object)).To(Succeed())
			object.SetLabels(map[string]string{"example.com/changed": "true"})
			Expect(k8sClient.Update(ctx, object)).To(Succeed())
			Expect(unstructured.SetNestedField(object.Object, "3.6.18", "status", "etcdVersion")).To(Succeed())
			Expect(k8sClient.Status().Update(ctx, object)).To(Succeed())
			unstructured.RemoveNestedField(object.Object, "status", "etcdVersion")
			Expect(k8sClient.Status().Update(ctx, object)).To(Succeed())
		}
	})

	It("[CLUSTER-155] accepts the creation of an object of every minor version", func() {
		for _, version := range []string{"3.5.0", "3.5.31", "3.6.0", "3.6.10", "3.7.0", "3.7.5"} {
			Expect(k8sClient.Create(ctx, clusterKind.newObject(version))).To(Succeed())
		}
	})
})
