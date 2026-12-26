/*
MIT License

Copyright (c) 2026 Kazumasa Kohtaka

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

package guest

import (
	"bytes"
	"embed"
	"fmt"
	"text/template"

	"github.com/Masterminds/sprig/v3"
)

//go:embed templates/cloud-init.tmpl
var cloudConfigTemplates embed.FS

// LoginUser is the user that the cloud-config of a virtual machine creates, and that the operator logs in as
// (ETCD-120, NP-086).
const LoginUser = "kubernetesimal"

// CloudConfig is what the cloud-config of a virtual machine sets up.
type CloudConfig struct {
	// Hostname is the host name of the machine. It is not set when empty.
	Hostname string
	// LoginUser is the user that the cloud-config creates.
	LoginUser string
	// LoginPassword is the password of the login user. It is not set when empty.
	LoginPassword string
	// AuthorizedKeys are the public keys with which the login user may log in.
	AuthorizedKeys []string
	// HostPrivateKey and HostPublicKey are the Ed25519 SSH host key of the machine. None is set when HostPrivateKey
	// is empty.
	HostPrivateKey string
	HostPublicKey  string
}

// RenderCloudConfig renders the cloud-config of a virtual machine.
func RenderCloudConfig(config *CloudConfig) ([]byte, error) {
	const name = "cloud-init.tmpl"
	tmpl, err := template.New(name).Funcs(sprig.TxtFuncMap()).ParseFS(cloudConfigTemplates, "templates/"+name)
	if err != nil {
		return nil, fmt.Errorf("unable to parse the template %s: %w", name, err)
	}
	var buf bytes.Buffer
	if err := tmpl.Execute(&buf, config); err != nil {
		return nil, fmt.Errorf("unable to render the template %s: %w", name, err)
	}
	return buf.Bytes(), nil
}
