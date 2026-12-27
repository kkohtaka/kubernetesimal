/*
MIT License

# Copyright (c) 2022 Kazumasa Kohtaka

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
	"strings"

	"github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/yaml"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
)

const (
	// LoginUser is the user that the operator creates in the virtual machine of a member and logs in as (ETCD-120).
	LoginUser = "kubernetesimal"
	// EarlierLoginUser is the user that the versions before the login user logged in as (ETCD-124).
	EarlierLoginUser = "fedora"

	// loginUserAnnotation is where the operator records, on the user data Secret of a member, the user that the
	// cloud-config sets up. A user data Secret without it was created by a version that did not create the login user.
	loginUserAnnotation = "kubernetesimal.kkohtaka.org/login-user"
)

// MakeEarlierMembers turns every member of a namespace into an earlier member, one whose virtual machine a version
// before the login user created. It removes the annotation of the login user from the user data Secret of each
// member, which is the only thing that tells the operator apart, and writes the cloud-config in the form that v0.1.0
// gave it: no users, so that cloud-init creates the default user of the image, which gets the public key of the
// cluster and the password, if there is one. Since no earlier version wrote status.installedCertificateSerial, it
// removes that field from each EtcdNode. It returns the Secrets as it left them. The operator should not be running.
func MakeEarlierMembers(ctx context.Context, namespace string) []corev1.Secret {
	var nodes kubernetesimalv1alpha1.EtcdNodeList
	gomega.ExpectWithOffset(1, K8sClient.List(ctx, &nodes, client.InNamespace(namespace))).To(gomega.Succeed())

	// The user data of a member that is gone can still be there, since envtest runs no garbage collector.
	var earlier []corev1.Secret
	for i := range nodes.Items {
		ref := nodes.Items[i].Status.UserDataRef
		gomega.ExpectWithOffset(1, ref).NotTo(gomega.BeNil(), "the member %s has no user data", nodes.Items[i].Name)
		var secret corev1.Secret
		gomega.ExpectWithOffset(1, K8sClient.Get(
			ctx, types.NamespacedName{Namespace: namespace, Name: ref.Name}, &secret,
		)).To(gomega.Succeed())
		delete(secret.Annotations, loginUserAnnotation)
		secret.Data["userdata"] = earlierCloudConfig(secret.Data["userdata"])
		gomega.ExpectWithOffset(1, K8sClient.Update(ctx, &secret)).To(gomega.Succeed())
		earlier = append(earlier, *secret.DeepCopy())

		gomega.ExpectWithOffset(1, K8sClient.Status().Patch(ctx, &nodes.Items[i], client.RawPatch(
			types.MergePatchType, []byte(`{"status":{"installedCertificateSerial":null}}`),
		))).To(gomega.Succeed())
	}
	gomega.ExpectWithOffset(1, earlier).NotTo(gomega.BeEmpty(), "the namespace %s has no members", namespace)
	return earlier
}

// earlierCloudConfig returns a cloud-config in the form that v0.1.0 gave it: the keys and the password of the users
// that it sets up go to the top-level ssh_authorized_keys and password, which cloud-init gives the default user.
func earlierCloudConfig(userData []byte) []byte {
	var config map[string]any
	gomega.ExpectWithOffset(2, yaml.Unmarshal(userData, &config)).To(gomega.Succeed())

	if users, ok := config["users"].([]any); ok {
		var keys []any
		for _, user := range users {
			if user, ok := user.(map[string]any); ok {
				if userKeys, ok := user["ssh_authorized_keys"].([]any); ok {
					keys = append(keys, userKeys...)
				}
			}
		}
		config["ssh_authorized_keys"] = keys
		delete(config, "users")
	}
	if chpasswd, ok := config["chpasswd"].(map[string]any); ok {
		if users, ok := chpasswd["users"].([]any); ok {
			for _, user := range users {
				if user, ok := user.(map[string]any); ok {
					config["password"] = user["password"]
				}
			}
		}
	}
	config["chpasswd"] = map[string]any{"expire": false}

	data, err := yaml.Marshal(config)
	gomega.ExpectWithOffset(2, err).NotTo(gomega.HaveOccurred())
	return append([]byte("#cloud-config\n"), data...)
}

// ExpectOnlyTheLoginUser checks that a cloud-config sets up the login user of ETCD-120, and no other user (ETCD-122):
// users has one entry, which is not the default user of the image, with publicKey as its only key, sudo without a
// password, and /bin/bash, and nothing at the top level gives a key or a password to the default user or to root.
func ExpectOnlyTheLoginUser(config map[string]any, publicKey []byte) {
	gomega.ExpectWithOffset(1, config).To(gomega.HaveKey("users"))
	users, ok := config["users"].([]any)
	gomega.ExpectWithOffset(1, ok).To(gomega.BeTrue(), "users is not a list: %v", config["users"])
	// The entry "default", a string, is what makes cloud-init create the default user of the image.
	gomega.ExpectWithOffset(1, users).To(gomega.HaveLen(1), "users lists more than the login user: %v", users)
	user, ok := users[0].(map[string]any)
	gomega.ExpectWithOffset(1, ok).To(gomega.BeTrue(), "the only entry of users is not a user: %v", users[0])

	gomega.ExpectWithOffset(1, user).To(gomega.HaveKeyWithValue("name", LoginUser))
	gomega.ExpectWithOffset(1, user).To(gomega.HaveKeyWithValue("ssh_authorized_keys",
		gomega.ConsistOf(strings.TrimSpace(string(publicKey)))))
	// cloud-init takes a sudo rule as a string, or a list of them.
	noPassword := "ALL=(ALL) NOPASSWD:ALL"
	gomega.ExpectWithOffset(1, user).To(gomega.HaveKeyWithValue("sudo",
		gomega.Or(gomega.Equal(noPassword), gomega.ConsistOf(noPassword))))
	gomega.ExpectWithOffset(1, user).To(gomega.HaveKeyWithValue("shell", "/bin/bash"))

	// The top-level keys and password go to the default user of the image, and the keys to root as well when
	// disable_root is turned off.
	gomega.ExpectWithOffset(1, config).NotTo(gomega.HaveKey("ssh_authorized_keys"))
	gomega.ExpectWithOffset(1, config).NotTo(gomega.HaveKey("password"))
	gomega.ExpectWithOffset(1, config).NotTo(gomega.HaveKeyWithValue("disable_root", false))
}
