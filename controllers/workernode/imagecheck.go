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
	"regexp"
	"strconv"
	"strings"
	"text/template"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Masterminds/sprig/v3"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/utils/ptr"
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

// renderImageCheck renders the script of the check of NP-020 for a control plane of a network plugin. It looks for
// the CNI plugin portmap only when the network plugin is Cilium, which chains it (NP-146, NP-147). It does not depend
// on the version of the control plane: it reports the versions of the node, and judgeImageCheck compares them.
func renderImageCheck(plugin kubernetesimalv1alpha1.NetworkPlugin) ([]byte, error) {
	return renderScript("check-image.sh.tmpl", struct{ Portmap bool }{
		Portmap: plugin == kubernetesimalv1alpha1.NetworkPluginCilium,
	})
}

// imageCheckResult is what the check of NP-020 found: the node passed, waits for its control plane (NP-140), or
// failed.
type imageCheckResult int

const (
	imageCheckPassed imageCheckResult = iota
	imageCheckWaiting
	imageCheckFailed
)

func (r imageCheckResult) String() string {
	switch r {
	case imageCheckPassed:
		return "passed"
	case imageCheckWaiting:
		return "waiting"
	default:
		return "failed"
	}
}

// imageCheckVerdict is the result of the check of an image, with the message of the condition ImageChecked: the
// checks that failed, or the versions of a node that waits.
type imageCheckVerdict struct {
	result  imageCheckResult
	message string
}

const (
	// kubeletLine and kubeadmLine start the lines of the standard output of the check of an image that say what the
	// kubelet and kubeadm reported.
	kubeletLine = "kubelet-version: "
	kubeadmLine = "kubeadm-version: "
	// kubeletPrefix starts what kubelet --version prints before the version.
	kubeletPrefix = "Kubernetes "
	// maxReported is how many characters of what a program of the image reported go into a message.
	maxReported = 64
)

// versionPattern is the form of a Kubernetes version that NP-020 accepts: vMAJOR.MINOR.PATCH.
var versionPattern = regexp.MustCompile(`^v(0|[1-9][0-9]{0,8})\.(0|[1-9][0-9]{0,8})\.(0|[1-9][0-9]{0,8})$`)

// parseVersion returns the major and the minor version of a version of the form vMAJOR.MINOR.PATCH, and false for
// anything else.
func parseVersion(version string) (major, minor int, ok bool) {
	match := versionPattern.FindStringSubmatch(version)
	if match == nil {
		return 0, 0, false
	}
	// The pattern allows at most nine digits, which fit in an int.
	major, _ = strconv.Atoi(match[1])
	minor, _ = strconv.Atoi(match[2])
	return major, minor, true
}

// reportedBy returns what the line of the standard output of the check of an image that starts with a prefix says,
// with the characters other than printable ones replaced and cut, or nothing when there is no such line.
func reportedBy(stdout, prefix string) string {
	for _, line := range strings.Split(stdout, "\n") {
		if reported, ok := strings.CutPrefix(line, prefix); ok {
			reported = strings.Map(func(r rune) rune {
				if r == utf8.RuneError || !unicode.IsPrint(r) {
					return '?'
				}
				return r
			}, strings.TrimSpace(reported))
			if runes := []rune(reported); len(runes) > maxReported {
				reported = string(runes[:maxReported])
			}
			return reported
		}
	}
	return ""
}

// orNothing returns what a program reported, or "nothing" when it reported nothing.
func orNothing(reported string) string {
	if reported == "" {
		return "nothing"
	}
	return reported
}

// acceptedMinors names the minor versions that a control plane of a major and a minor version accepts (NP-020): its
// own and the one before it.
func acceptedMinors(major, minor int) string {
	if minor == 0 {
		return fmt.Sprintf("v%d.%d", major, minor)
	}
	return fmt.Sprintf("v%d.%d and v%d.%d", major, minor, major, minor-1)
}

// judgeImageCheck judges what the check of an image printed on its standard output and its standard error against the
// version that the control plane is at, which is empty while the control plane has reported none (NP-020, NP-140,
// NP-144). The node fails when the cgroup file system or containerd is not as required, or when its kubelet or its
// kubeadm reports nothing, something other than vMAJOR.MINOR.PATCH, another major version than the control plane, or
// a minor version more than one below it. Otherwise it waits when one of them is of a higher minor version than the
// control plane, or when the control plane has no version of that form, and it passes when neither applies. The
// patch versions are not compared.
func judgeImageCheck(controlPlaneVersion, stdout, stderr string) imageCheckVerdict {
	failed := failedChecks(stderr)
	cpMajor, cpMinor, cpKnown := parseVersion(controlPlaneVersion)
	kubelet, kubeadm := reportedBy(stdout, kubeletLine), reportedBy(stdout, kubeadmLine)
	ahead := false
	for _, program := range []struct {
		name, command, reported, version string
	}{
		{"kubelet", "kubelet --version", kubelet, strings.TrimPrefix(kubelet, kubeletPrefix)},
		{"kubeadm", "kubeadm version", kubeadm, kubeadm},
	} {
		major, minor, ok := parseVersion(program.version)
		if program.name == "kubelet" && !strings.HasPrefix(program.reported, kubeletPrefix) {
			ok = false
		}
		var accepted string
		if cpKnown {
			accepted = fmt.Sprintf(", and the control plane at %s accepts %s", controlPlaneVersion,
				acceptedMinors(cpMajor, cpMinor))
		}
		switch {
		case !ok:
			failed = append(failed, fmt.Sprintf("%s: %s reports %s, which is not a version of the form vMAJOR.MINOR.PATCH%s",
				program.name, program.command, orNothing(program.reported), accepted))
		case !cpKnown:
			// Nothing to compare with: the node waits, unless something else fails.
		case major != cpMajor || minor < cpMinor-1:
			failed = append(failed, fmt.Sprintf("%s: %s reports %s%s",
				program.name, program.command, program.reported, accepted))
		case minor > cpMinor:
			ahead = true
		}
	}
	switch {
	case len(failed) > 0:
		return imageCheckVerdict{result: imageCheckFailed, message: "the image failed the check: " + strings.Join(failed, "; ")}
	case !cpKnown:
		return imageCheckVerdict{result: imageCheckWaiting, message: fmt.Sprintf(
			"the kubelet reports %s and kubeadm reports %s, and the control plane has reported no version yet",
			strings.TrimPrefix(kubelet, kubeletPrefix), kubeadm)}
	case ahead:
		return imageCheckVerdict{result: imageCheckWaiting, message: fmt.Sprintf(
			"the kubelet reports %s and kubeadm reports %s, and the control plane is at %s",
			strings.TrimPrefix(kubelet, kubeletPrefix), kubeadm, controlPlaneVersion)}
	default:
		return imageCheckVerdict{result: imageCheckPassed}
	}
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

// outputScript runs a script as runScript does, and returns what it printed on its standard output.
func (r *Reconciler) outputScript(
	ctx context.Context,
	m *machine,
	script []byte,
	timeout time.Duration,
) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	return r.CommandRunner.Output(ctx, guest.LoginUser, m.privateKey, m.hostKey, m.address, sshPort, scriptCommand,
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

// reconcileImageCheck runs the check of NP-020 in the virtual machine of a node until it has a result, judges it
// against the version that the control plane is at when the node is checked (NP-144), and records the result in the
// condition ImageChecked. A node that has passed or failed is not checked again: a failed node is kept as it is
// (NP-021), also when the version of the control plane changes, and a node that passed is not judged again (NP-142).
// A node that waits for the control plane is checked again until it passes or fails (NP-140).
func (r *Reconciler) reconcileImageCheck(
	ctx context.Context,
	node *kubernetesimalv1alpha1.WorkerNode,
	cp *kubernetesimalv1alpha1.ControlPlane,
	status *kubernetesimalv1alpha1.WorkerNodeStatus,
) error {
	if status.HasImageCheckResult() {
		return nil
	}
	m, err := getMachine(ctx, r.Client, node)
	if err != nil {
		return err
	}
	script, err := renderImageCheck(cp.Spec.Network.Plugin)
	if err != nil {
		return err
	}
	stdout, err := r.outputScript(ctx, m, script, imageCheckTimeout)
	var stderr string
	if err != nil {
		// A script that failed has a result only when it named the checks that failed.
		var commandErr *ssh.CommandError
		if !stderrors.As(err, &commandErr) || len(failedChecks(commandErr.Stderr)) == 0 {
			return unreachable(ctx, "the check of the image", err)
		}
		stderr = commandErr.Stderr
	}
	verdict := judgeImageCheck(ptr.Deref(cp.Status.Version, ""), stdout, stderr)
	logger := log.FromContext(ctx)
	switch verdict.result {
	case imageCheckPassed:
		status.WithImageChecked(node.Generation, true, "").DeepCopyInto(status)
		logger.Info("The node passed the check of its image.")
	case imageCheckFailed:
		status.WithImageChecked(node.Generation, false, verdict.message).DeepCopyInto(status)
		logger.Info("The node failed the check of its image. It is kept, and does not join.",
			"reason", verdict.message)
	default:
		if status.WaitingForControlPlane() != verdict.message {
			logger.Info("The node waits for its control plane to be at a version that accepts it.",
				"reason", verdict.message)
		}
		status.WithImageCheckWaiting(node.Generation, verdict.message).DeepCopyInto(status)
	}
	return nil
}
