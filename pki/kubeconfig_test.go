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

package pki

import (
	"bytes"
	"testing"

	"k8s.io/client-go/tools/clientcmd"
)

func TestCreateKubeconfig(t *testing.T) {
	caCert, caKey := newTestCA(t)
	caPEM := encodePEM("CERTIFICATE", caCert.Raw)
	certPEM, keyPEM, err := IssueClientCertificate(
		"kubernetes-admin", []string{"system:masters"}, caCert, caKey, WithKeySize(testKeySize))
	if err != nil {
		t.Fatal(err)
	}

	data, err := CreateKubeconfig("cluster", "admin", "https://10.96.0.10:6443", caPEM, certPEM, keyPEM)
	if err != nil {
		t.Fatal(err)
	}

	config, err := clientcmd.Load(data)
	if err != nil {
		t.Fatal(err)
	}
	if config.CurrentContext != "admin@cluster" {
		t.Errorf("the current context is %q, want %q", config.CurrentContext, "admin@cluster")
	}
	restConfig, err := clientcmd.NewDefaultClientConfig(*config, nil).ClientConfig()
	if err != nil {
		t.Fatal(err)
	}
	if restConfig.Host != "https://10.96.0.10:6443" {
		t.Errorf("the server is %q, want %q", restConfig.Host, "https://10.96.0.10:6443")
	}
	if !bytes.Equal(restConfig.CAData, caPEM) {
		t.Error("the kubeconfig does not trust the authority")
	}
	if !bytes.Equal(restConfig.CertData, certPEM) {
		t.Error("the kubeconfig does not have the client certificate")
	}
	if !bytes.Equal(restConfig.KeyData, keyPEM) {
		t.Error("the kubeconfig does not have the private key of the client certificate")
	}
}

func TestCreateKubeconfigNeedsNames(t *testing.T) {
	for _, tc := range []struct{ name, cluster, user, server string }{
		{name: "without a cluster name", user: "u", server: "https://s"},
		{name: "without a user name", cluster: "c", server: "https://s"},
		{name: "without a server", cluster: "c", user: "u"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := CreateKubeconfig(tc.cluster, tc.user, tc.server, nil, nil, nil); err == nil {
				t.Error("a kubeconfig was created")
			}
		})
	}
}
