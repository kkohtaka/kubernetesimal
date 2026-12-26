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

package workernode

import (
	"bytes"
	"context"
	"embed"
	stderrors "errors"
	"fmt"
	"net"
	"strings"
	"text/template"
	"time"

	"github.com/Masterminds/sprig/v3"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	kubevirtv1 "kubevirt.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/controller/errors"
	"github.com/kkohtaka/kubernetesimal/controllers/internal/guest"
	"github.com/kkohtaka/kubernetesimal/controllers/nodepool"
	k8s_object "github.com/kkohtaka/kubernetesimal/k8s/object"
	"github.com/kkohtaka/kubernetesimal/ssh"
)

//go:embed templates/*.tmpl
var scriptTemplates embed.FS

const (
	// scriptCommand is the command that runs a script of the operator in the virtual machine of a node, as root. The
	// script is its standard input.
	scriptCommand = "sudo bash -s"
	// failedCheckPrefix starts each line of the standard error of the check of the image that names a check that
	// failed.
	failedCheckPrefix = "image-check-failed: "
	// imageCheckTimeout is how long the check of the image of a node may take, waiting for cloud-init included, so
	// that a virtual machine that does not answer holds up only the reconciles of its own node (NP-071). A check that
	// does not finish in time has no result, and runs again.
	imageCheckTimeout = 2 * time.Minute
	// retryDelay is how long the controller waits before it tries again to run a command in a virtual machine that it
	// could not reach, or whose SSH server did not prove that it holds the host key of the node (NP-087).
	retryDelay = 10 * time.Second
)

// renderScript renders a script of the templates.
func renderScript(name string, data any) ([]byte, error) {
	tmpl, err := template.New(name).Funcs(sprig.TxtFuncMap()).ParseFS(scriptTemplates, "templates/"+name)
	if err != nil {
		return nil, fmt.Errorf("unable to parse the template %s: %w", name, err)
	}
	var buf bytes.Buffer
	if err := tmpl.Execute(&buf, data); err != nil {
		return nil, fmt.Errorf("unable to render the template %s: %w", name, err)
	}
	return buf.Bytes(), nil
}

// renderImageCheck renders the script of the check of NP-020 for a Kubernetes version, such as v1.37.0.
func renderImageCheck(version string) ([]byte, error) {
	return renderScript("check-image.sh.tmpl", struct{ Version string }{Version: version})
}

// failedChecks returns the checks that the standard error of the check of the image reports as failed, in order.
func failedChecks(stderr string) []string {
	var failed []string
	for _, line := range strings.Split(stderr, "\n") {
		if check, ok := strings.CutPrefix(strings.TrimSpace(line), failedCheckPrefix); ok && check != "" {
			failed = append(failed, check)
		}
	}
	return failed
}

// addressOf returns the address of the virtual machine of a node: the first IPv4 address that its
// VirtualMachineInstance reports, or nothing before it reports one. The operator reaches the SSH server of a node at
// that address, on the Pod network.
func addressOf(vmi *kubevirtv1.VirtualMachineInstance) string {
	for _, iface := range vmi.Status.Interfaces {
		candidates := iface.IPs
		if len(candidates) == 0 && iface.IP != "" {
			candidates = []string{iface.IP}
		}
		for _, candidate := range candidates {
			if ip := net.ParseIP(candidate); ip != nil && ip.To4() != nil {
				return candidate
			}
		}
	}
	return ""
}

// machine is what the controller needs to run a command in the virtual machine of a node.
type machine struct {
	address    string
	privateKey []byte
	hostKey    []byte
}

// getMachine returns how to reach the virtual machine of a node: its address, the private key of the node pool, and
// the host key of the node. It returns a RequeueError while one of them is not there yet.
func getMachine(
	ctx context.Context,
	c client.Client,
	node *kubernetesimalv1alpha1.WorkerNode,
) (*machine, error) {
	var vmi kubevirtv1.VirtualMachineInstance
	if err := c.Get(ctx, client.ObjectKey{Namespace: node.Namespace, Name: node.Name}, &vmi); err != nil {
		if apierrors.IsNotFound(err) {
			return nil, errors.NewRequeueError("waiting for the VirtualMachineInstance of the node").Wrap(err)
		}
		return nil, fmt.Errorf("unable to get the VirtualMachineInstance of the node: %w", err)
	}
	// A virtual machine that the node does not control is not the operator's, and no command runs in it (NP-131).
	if err := k8s_object.CheckOwned("VirtualMachineInstance", &vmi, node); err != nil {
		return nil, err
	}
	address := addressOf(&vmi)
	if address == "" {
		// The watch of the VirtualMachineInstance wakes the reconciler when the address comes.
		return nil, errors.NewRequeueError("waiting for an address of the VirtualMachineInstance")
	}
	privateKey, err := getPrivateKey(ctx, c, node)
	if err != nil {
		return nil, err
	}
	hostKey, err := guest.GetHostPublicKey(ctx, c, node, hostKeyName(node))
	if err != nil {
		if apierrors.IsNotFound(err) {
			return nil, errors.NewRequeueError("waiting for the Secret of the SSH host key of the node").Wrap(err)
		}
		return nil, err
	}
	return &machine{address: address, privateKey: privateKey, hostKey: hostKey}, nil
}

// getPrivateKey returns the private key of the SSH key pair of the node pool of a node, from its Secret, which the
// NodePool object has to control.
func getPrivateKey(ctx context.Context, c client.Client, node *kubernetesimalv1alpha1.WorkerNode) ([]byte, error) {
	var pool kubernetesimalv1alpha1.NodePool
	if err := c.Get(ctx, client.ObjectKey{Namespace: node.Namespace, Name: node.Labels[nodepool.PoolLabel]}, &pool); err != nil {
		if apierrors.IsNotFound(err) {
			return nil, errors.NewRequeueError("waiting for the NodePool of the node").Wrap(err)
		}
		return nil, fmt.Errorf("unable to get the NodePool of the node: %w", err)
	}
	var secret corev1.Secret
	if err := c.Get(ctx, client.ObjectKey{Namespace: node.Namespace, Name: node.Spec.SSHPrivateKeyRef.Name}, &secret); err != nil {
		if apierrors.IsNotFound(err) {
			return nil, errors.NewRequeueError("waiting for the SSH key pair of the node pool").Wrap(err)
		}
		return nil, fmt.Errorf("unable to get the SSH key pair of the node pool: %w", err)
	}
	if err := k8s_object.CheckOwned("Secret", &secret, &pool); err != nil {
		return nil, err
	}
	return secret.Data[node.Spec.SSHPrivateKeyRef.Key], nil
}

// runScript runs a script in the virtual machine of a node, as the login user (NP-086), and only on a machine that
// proves that it holds the host key of the node (NP-087), with a time limit.
func (r *Reconciler) runScript(
	ctx context.Context,
	m *machine,
	script []byte,
	timeout time.Duration,
) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	return r.CommandRunner.Run(ctx, guest.LoginUser, m.privateKey, m.hostKey, m.address, sshPort, scriptCommand,
		bytes.NewReader(script))
}

// unreachable returns the RequeueError of a command that did not run, or that failed without a result that the
// controller acts on, so that it is tried again after retryDelay.
func unreachable(ctx context.Context, what string, err error) error {
	var hostKeyErr *ssh.HostKeyError
	if stderrors.As(err, &hostKeyErr) {
		log.FromContext(ctx).Info("The SSH server of the node did not prove that it holds the host key of the node. "+
			"No command was run.", "what", what, "reason", err.Error())
	} else {
		log.FromContext(ctx).Info("A command could not be completed in the virtual machine of the node.",
			"what", what, "reason", err.Error())
	}
	return errors.NewRequeueError("waiting to try again: " + what).Wrap(err).WithDelay(retryDelay)
}

// reconcileImageCheck runs the check of NP-020 in the virtual machine of a node until it has a result, and records the
// result in the condition ImageChecked. A node that has a result is not checked again: a failed node is kept as it
// is (NP-021).
func (r *Reconciler) reconcileImageCheck(
	ctx context.Context,
	node *kubernetesimalv1alpha1.WorkerNode,
	cp *kubernetesimalv1alpha1.ControlPlane,
	status *kubernetesimalv1alpha1.WorkerNodeStatus,
) error {
	if status.ImageCheck() != nil {
		return nil
	}
	m, err := getMachine(ctx, r.Client, node)
	if err != nil {
		return err
	}
	script, err := renderImageCheck(cp.Spec.Version)
	if err != nil {
		return err
	}
	err = r.runScript(ctx, m, script, imageCheckTimeout)
	if err == nil {
		status.WithImageChecked(node.Generation, true, "").DeepCopyInto(status)
		log.FromContext(ctx).Info("The node passed the check of its image.")
		return nil
	}
	var commandErr *ssh.CommandError
	if stderrors.As(err, &commandErr) {
		if failed := failedChecks(commandErr.Stderr); len(failed) > 0 {
			message := "the image failed the check: " + strings.Join(failed, "; ")
			status.WithImageChecked(node.Generation, false, message).DeepCopyInto(status)
			log.FromContext(ctx).Info("The node failed the check of its image. It is kept, and does not join.",
				"failed", failed)
			return nil
		}
	}
	return unreachable(ctx, "the check of the image", err)
}
