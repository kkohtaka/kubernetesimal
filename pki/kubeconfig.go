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
	"errors"

	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
)

// CreateKubeconfig creates a kubeconfig with one cluster, one user, and one context that is the current one. The
// cluster is reached at the server URL and trusts the certificate of the authority. The user authenticates with the
// client certificate and its private key. The cluster, the user and the context are named after clusterName and
// userName. The certificates and the key are given in PEM, and the kubeconfig is returned in YAML.
func CreateKubeconfig(
	clusterName string,
	userName string,
	server string,
	caCertPEM []byte,
	clientCertPEM []byte,
	clientKeyPEM []byte,
) ([]byte, error) {
	if clusterName == "" || userName == "" || server == "" {
		return nil, errors.New("a kubeconfig needs a cluster name, a user name, and a server")
	}
	contextName := userName + "@" + clusterName
	config := clientcmdapi.NewConfig()
	config.Clusters[clusterName] = &clientcmdapi.Cluster{
		Server:                   server,
		CertificateAuthorityData: caCertPEM,
	}
	config.AuthInfos[userName] = &clientcmdapi.AuthInfo{
		ClientCertificateData: clientCertPEM,
		ClientKeyData:         clientKeyPEM,
	}
	config.Contexts[contextName] = &clientcmdapi.Context{
		Cluster:  clusterName,
		AuthInfo: userName,
	}
	config.CurrentContext = contextName
	return clientcmd.Write(*config)
}
