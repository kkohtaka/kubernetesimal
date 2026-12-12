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

package members

import (
	"context"
	"encoding/base64"

	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/yaml"
)

// These tests pin details of the objects that the operator creates for a member, which no requirement of
// docs/specs/etcd/spec.md names, and which issue #389 found wrong: the labels by which the member's Service selects
// its virtual machine, and where the markers of the cloud-init data and of the scripts are.

var _ = Describe("The objects of a member", func() {
	var (
		ctx       context.Context
		namespace string
	)

	BeforeEach(func() {
		ctx = context.Background()
		harness.ResetFakes()
		namespace = harness.NewNamespace(ctx)
	})

	AfterEach(func() {
		harness.ResetFakes()
	})

	It("label the virtual machine as a VirtualMachineInstance, and the member's Service selects it by that label", func() {
		harness.NewEtcd(ctx, namespace)
		node, _ := harness.WaitForNode(ctx, namespace)
		vmi := harness.GetVirtualMachine(ctx, node)

		Expect(vmi.Labels).To(HaveKeyWithValue("app.kubernetes.io/name", "virtualmachineinstance"))

		var service corev1.Service
		Expect(harness.K8sClient.Get(
			ctx,
			types.NamespacedName{Namespace: namespace, Name: node.Status.PeerServiceRef.Name},
			&service,
		)).To(Succeed())
		Expect(service.Spec.Selector).To(HaveKeyWithValue("app.kubernetes.io/name", "virtualmachineinstance"))
		Expect(labels.SelectorFromSet(service.Spec.Selector).Matches(labels.Set(vmi.Labels))).To(BeTrue(),
			"the selector %v of the Service does not select the labels %v of the virtual machine",
			service.Spec.Selector, vmi.Labels)
	})

	It("start the cloud-init data and every script with its marker on the first line", func() {
		harness.NewEtcd(ctx, namespace)
		node, _ := harness.WaitForNode(ctx, namespace)
		Expect(node.Status.UserDataRef).NotTo(BeNil())

		// cloud-init takes the data for a cloud-config only when its first line is "#cloud-config".
		userData := harness.GetSecret(ctx, namespace, node.Status.UserDataRef.Name).Data["userdata"]
		Expect(string(userData)).To(HavePrefix("#cloud-config\n"))

		// The kernel runs a script with the interpreter of its first line only when that line starts with "#!".
		var config struct {
			WriteFiles []struct {
				Encoding string `json:"encoding"`
				Content  string `json:"content"`
				Path     string `json:"path"`
			} `json:"write_files"`
		}
		Expect(yaml.Unmarshal(userData, &config)).To(Succeed())
		scripts := map[string]string{}
		for _, file := range config.WriteFiles {
			Expect(file.Encoding).To(Equal("b64"), "the file %s", file.Path)
			content, err := base64.StdEncoding.DecodeString(file.Content)
			Expect(err).NotTo(HaveOccurred(), "the file %s", file.Path)
			scripts[file.Path] = string(content)
		}
		for _, path := range []string{
			"/opt/bin/start-cluster.sh",
			"/opt/bin/join-cluster.sh",
			"/opt/bin/leave-cluster.sh",
		} {
			Expect(scripts).To(HaveKeyWithValue(path, HavePrefix("#!/usr/bin/env bash\n")), "the script %s", path)
		}
	})
})
