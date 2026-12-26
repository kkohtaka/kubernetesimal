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

package harness

import (
	"context"
	"encoding/base64"

	"github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/yaml"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
)

// etcdadmScripts are the scripts that v0.1.0 wrote into the virtual machine of a member, by path. Their content does
// not matter to the operator, which never reads them; these stand in for the scripts that ran etcdadm.
var etcdadmScripts = map[string]string{
	"/opt/bin/start-cluster.sh": "#!/usr/bin/env bash\netcdadm init\n",
	"/opt/bin/join-cluster.sh":  "#!/usr/bin/env bash\netcdadm join\n",
	"/opt/bin/leave-cluster.sh": "#!/usr/bin/env bash\netcdadm reset\n",
}

// MakeEtcdadmMembers turns every member of a namespace into an etcdadm member, one that v0.1.0 created and set up
// with etcdadm. On top of what MakeEarlierMembers does, since v0.1.0 did not create the login user either, the
// cloud-config of each member writes the scripts of etcdadm and the certificate and the private key of the authority
// of its cluster, as the cloud-config of v0.1.0 did, and the Secret member-tls-<member>, which v0.1.0 did not have, is
// deleted. It returns the user data Secrets as it left them. The operator should not be running.
func MakeEtcdadmMembers(ctx context.Context, namespace string) []corev1.Secret {
	MakeEarlierMembers(ctx, namespace)

	var nodes kubernetesimalv1alpha1.EtcdNodeList
	gomega.ExpectWithOffset(1, K8sClient.List(ctx, &nodes, client.InNamespace(namespace))).To(gomega.Succeed())
	var secrets []corev1.Secret
	for i := range nodes.Items {
		node := &nodes.Items[i]
		caCertificate := secretValue(ctx, namespace, node.Spec.CACertificateRef)
		caPrivateKey := secretValue(ctx, namespace, node.Spec.CAPrivateKeyRef)

		var secret corev1.Secret
		gomega.ExpectWithOffset(1, K8sClient.Get(
			ctx, types.NamespacedName{Namespace: namespace, Name: node.Status.UserDataRef.Name}, &secret,
		)).To(gomega.Succeed())
		secret.Data["userdata"] = etcdadmCloudConfig(secret.Data["userdata"], caCertificate, caPrivateKey)
		gomega.ExpectWithOffset(1, K8sClient.Update(ctx, &secret)).To(gomega.Succeed())
		secrets = append(secrets, *secret.DeepCopy())

		memberTLS := corev1.Secret{}
		memberTLS.Namespace = namespace
		memberTLS.Name = "member-tls-" + node.Name
		if err := K8sClient.Delete(ctx, &memberTLS); err != nil && !apierrors.IsNotFound(err) {
			gomega.ExpectWithOffset(1, err).NotTo(gomega.HaveOccurred())
		}
	}
	return secrets
}

// secretValue returns the value of a key of a Secret.
func secretValue(ctx context.Context, namespace string, selector corev1.SecretKeySelector) []byte {
	var secret corev1.Secret
	gomega.ExpectWithOffset(2, K8sClient.Get(
		ctx, types.NamespacedName{Namespace: namespace, Name: selector.Name}, &secret,
	)).To(gomega.Succeed())
	return secret.Data[selector.Key]
}

// etcdadmCloudConfig returns a cloud-config with the write_files of v0.1.0: the three scripts, and the certificate and
// the private key of the authority in /etc/etcd/pki.
func etcdadmCloudConfig(userData, caCertificate, caPrivateKey []byte) []byte {
	var config map[string]any
	gomega.ExpectWithOffset(2, yaml.Unmarshal(userData, &config)).To(gomega.Succeed())

	var files []any
	for _, path := range []string{"/opt/bin/start-cluster.sh", "/opt/bin/join-cluster.sh", "/opt/bin/leave-cluster.sh"} {
		files = append(files, map[string]any{
			"encoding":    "b64",
			"content":     base64.StdEncoding.EncodeToString([]byte(etcdadmScripts[path])),
			"path":        path,
			"permissions": "0755",
		})
	}
	files = append(files,
		map[string]any{
			"encoding":    "b64",
			"content":     base64.StdEncoding.EncodeToString(caCertificate),
			"path":        "/etc/etcd/pki/ca.crt",
			"permissions": "0444",
		},
		map[string]any{
			"encoding":    "b64",
			"content":     base64.StdEncoding.EncodeToString(caPrivateKey),
			"path":        "/etc/etcd/pki/ca.key",
			"permissions": "0400",
		},
	)
	config["write_files"] = files

	data, err := yaml.Marshal(config)
	gomega.ExpectWithOffset(2, err).NotTo(gomega.HaveOccurred())
	return append([]byte("#cloud-config\n"), data...)
}
