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
	"context"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	stderrors "errors"
	"fmt"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	bootstrapapi "k8s.io/cluster-bootstrap/token/api"
	bootstraputil "k8s.io/cluster-bootstrap/token/util"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/controller/errors"
	"github.com/kkohtaka/kubernetesimal/controllers/nodepool"
	"github.com/kkohtaka/kubernetesimal/ssh"
)

const (
	// WorkloadFieldManager is the field manager under which the controller writes into the workload cluster (NP-089).
	// It is not the one of reconciling a ControlPlane object.
	WorkloadFieldManager = "kubernetesimal-workernode-reconciler"
	// joiningGroup is the group of the bootstrap tokens with which nodes join (NP-082).
	joiningGroup = "system:bootstrappers:kubeadm:default-node-token"
	// tokenTTL is how long a bootstrap token is valid (NP-082).
	tokenTTL = 15 * time.Minute
	// joinTimeout is how long kubeadm join may take. A join took less than a minute in #508.
	joinTimeout = 3 * time.Minute
	// minJoinDelay and maxJoinDelay bound the delay before a failed join is tried again (NP-085).
	minJoinDelay = 30 * time.Second
	maxJoinDelay = 5 * time.Minute
	// nodeWait is how long the controller waits for the Node object after kubeadm join succeeded, before it tries
	// again.
	nodeWait = 5 * time.Minute
	// joinPollInterval is how often the controller looks for the Node object of a node that it has joined, so that it
	// deletes the token within a minute after the node has joined (NP-083).
	joinPollInterval = 10 * time.Second
	// clusterAuthoritySuffix is the suffix of the name of the Secret of the cluster authority of a control plane.
	clusterAuthoritySuffix = "-ca"
)

// joinParameters are the values of the script of the join.
type joinParameters struct {
	// Endpoint is the endpoint of the control plane, as host:port.
	Endpoint    string
	TokenID     string
	TokenSecret string
	// CACertHash is the hash of the public key of the cluster authority, as --discovery-token-ca-cert-hash takes it.
	CACertHash string
	NodeName   string
	// Reset says whether an earlier attempt ran, which kubeadm reset undoes first.
	Reset bool
}

// renderJoin renders the script of the join.
func renderJoin(join *joinParameters) ([]byte, error) {
	return renderScript("join.sh.tmpl", join)
}

// redact returns a text with the secret of the bootstrap token replaced. The script of the join replaces it in what it
// prints already; this is for whatever else reports the join.
func (join *joinParameters) redact(text string) string {
	if join.TokenSecret == "" {
		return text
	}
	return strings.ReplaceAll(text, join.TokenSecret, "<redacted>")
}

// kubeadmHint starts the line that kubeadm prints after every error, which says nothing of the error.
const kubeadmHint = "To see the stack trace of this error"

// lastLine returns the last line of a text that is neither blank nor the hint of kubeadm, without the spaces around
// it.
func lastLine(text string) string {
	lines := strings.Split(text, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if line := strings.TrimSpace(lines[i]); line != "" && !strings.HasPrefix(line, kubeadmHint) {
			return line
		}
	}
	return ""
}

// joinDelay returns how long the controller waits after the attempt of a number to join a node failed: 30 seconds
// after the first, doubling up to 5 minutes (NP-085).
func joinDelay(attempts int32) time.Duration {
	delay := minJoinDelay
	for i := int32(1); i < attempts && delay < maxJoinDelay; i++ {
		delay *= 2
	}
	return min(delay, maxJoinDelay)
}

// caCertHash returns the hash of the public key of a certificate in PEM, as --discovery-token-ca-cert-hash takes it.
func caCertHash(certificatePEM []byte) (string, error) {
	block, _ := pem.Decode(certificatePEM)
	if block == nil {
		return "", stderrors.New("no certificate in PEM")
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return "", fmt.Errorf("unable to read the certificate: %w", err)
	}
	sum := sha256.Sum256(cert.RawSubjectPublicKeyInfo)
	return "sha256:" + hex.EncodeToString(sum[:]), nil
}

// newBootstrapToken returns the bootstrap token Secret of a new token for a node (NP-082).
// It returns the ID and the secret of the token too, because the Secret that the API server returns does not have them
// in stringData.
func newBootstrapToken(
	node *kubernetesimalv1alpha1.WorkerNode,
	now time.Time,
) (id, secret string, token *corev1.Secret, err error) {
	generated, err := bootstraputil.GenerateBootstrapToken()
	if err != nil {
		return "", "", nil, fmt.Errorf("unable to generate a bootstrap token: %w", err)
	}
	id, secret, _ = strings.Cut(generated, ".")
	return id, secret, &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: metav1.NamespaceSystem,
			Name:      bootstraputil.BootstrapTokenSecretName(id),
		},
		Type: bootstrapapi.SecretTypeBootstrapToken,
		StringData: map[string]string{
			bootstrapapi.BootstrapTokenIDKey:               id,
			bootstrapapi.BootstrapTokenSecretKey:           secret,
			bootstrapapi.BootstrapTokenUsageAuthentication: "true",
			bootstrapapi.BootstrapTokenUsageSigningKey:     "true",
			bootstrapapi.BootstrapTokenExtraGroupsKey:      joiningGroup,
			bootstrapapi.BootstrapTokenDescriptionKey: fmt.Sprintf(
				"kubernetesimal: the node %s of the NodePool %s/%s", node.Name, node.Namespace, poolOf(node)),
			bootstrapapi.BootstrapTokenExpirationKey: now.Add(tokenTTL).UTC().Format(time.RFC3339),
		},
	}, nil
}

// poolOf returns the name of the NodePool object of a node.
func poolOf(node *kubernetesimalv1alpha1.WorkerNode) string {
	return node.Labels[nodepool.PoolLabel]
}

// deleteBootstrapToken deletes the bootstrap token of an ID from the workload cluster, unless it is gone.
func deleteBootstrapToken(ctx context.Context, workload client.Client, id string) error {
	secret := corev1.Secret{ObjectMeta: metav1.ObjectMeta{
		Namespace: metav1.NamespaceSystem,
		Name:      bootstraputil.BootstrapTokenSecretName(id),
	}}
	if err := workload.Delete(ctx, &secret); err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("unable to delete the bootstrap token %s: %w", id, err)
	}
	return nil
}

// reconcileJoin joins a node that has passed the check of its image to the workload cluster, while the control plane
// is available, and records it in the condition Joined. It reports whether the node has joined: whether its Node
// object exists.
func (r *Reconciler) reconcileJoin(
	ctx context.Context,
	node *kubernetesimalv1alpha1.WorkerNode,
	cp *kubernetesimalv1alpha1.ControlPlane,
	workload client.Client,
	status *kubernetesimalv1alpha1.WorkerNodeStatus,
) (bool, error) {
	var workloadNode corev1.Node
	err := workload.Get(ctx, client.ObjectKey{Name: node.Name}, &workloadNode)
	if err == nil {
		if !status.HasJoined() {
			log.FromContext(ctx).Info("The node has joined the workload cluster.")
		}
		status.WithJoined(node.Generation).DeepCopyInto(status)
		if status.BootstrapTokenID != "" {
			if err := deleteBootstrapToken(ctx, workload, status.BootstrapTokenID); err != nil {
				return true, err
			}
			status.BootstrapTokenID = ""
		}
		return true, nil
	}
	if !apierrors.IsNotFound(err) {
		return false, fmt.Errorf("unable to get the Node %s: %w", node.Name, err)
	}

	now := time.Now()
	if status.LastJoinAttemptTime != nil {
		wait := joinDelay(status.JoinAttempts)
		if status.IsWaitingForNode() {
			wait = nodeWait
		}
		if remaining := status.LastJoinAttemptTime.Add(wait).Sub(now); remaining > 0 {
			delay := min(remaining, joinPollInterval)
			if !status.IsWaitingForNode() {
				delay = remaining
			}
			return false, errors.NewRequeueError("waiting to join the node").WithDelay(delay)
		}
		if status.IsWaitingForNode() {
			status.WithJoinFailed(node.Generation, fmt.Sprintf(
				"kubeadm join succeeded, and the Node object did not appear within %v", nodeWait)).DeepCopyInto(status)
		}
	}

	join, err := r.prepareJoin(ctx, node, cp, workload, status)
	if err != nil {
		return false, err
	}
	m, err := getMachine(ctx, r.Client, node)
	if err != nil {
		return false, err
	}

	id, secret, token, err := newBootstrapToken(node, now)
	if err != nil {
		return false, err
	}
	if err := workload.Create(ctx, token, client.FieldOwner(WorkloadFieldManager)); err != nil {
		return false, fmt.Errorf("unable to create a bootstrap token: %w", err)
	}
	join.TokenID, join.TokenSecret = id, secret
	status.BootstrapTokenID = join.TokenID
	status.JoinAttempts++

	script, err := renderJoin(join)
	if err != nil {
		return false, err
	}
	log.FromContext(ctx).Info("Joining the node to the workload cluster.", "attempt", status.JoinAttempts)
	err = r.runScript(ctx, m, script, joinTimeout)
	// The delay before the next attempt counts from the end of this one (NP-085). The status keeps whole seconds
	// only, so the end is rounded up: rounded down, the next attempt could come up to a second early.
	status.LastJoinAttemptTime = &metav1.Time{Time: time.Now().Truncate(time.Second).Add(time.Second)}
	if err == nil {
		status.WithWaitingForNode(node.Generation).DeepCopyInto(status)
		return false, errors.NewRequeueError("waiting for the Node object").WithDelay(joinPollInterval)
	}
	var commandErr *ssh.CommandError
	if stderrors.As(err, &commandErr) {
		message := "kubeadm join failed"
		if line := join.redact(lastLine(commandErr.Stderr)); line != "" {
			message += ": " + line
		}
		status.WithJoinFailed(node.Generation, message).DeepCopyInto(status)
		delay := joinDelay(status.JoinAttempts)
		log.FromContext(ctx).Info("The join of the node failed, and is tried again.",
			"attempt", status.JoinAttempts, "delay", delay)
		return false, errors.NewRequeueError("waiting to join the node again").WithDelay(delay)
	}
	// The join did not run, so it is not a failed join. It is tried again after the delay of a failed one.
	return false, unreachable(ctx, "the join", stderrors.New(join.redact(err.Error())))
}

// prepareJoin returns what the join of a node needs from the control plane: its endpoint and the hash of its cluster
// authority (NP-084). It deletes the bootstrap token of the last attempt first, so that a node has one token at most.
func (r *Reconciler) prepareJoin(
	ctx context.Context,
	node *kubernetesimalv1alpha1.WorkerNode,
	cp *kubernetesimalv1alpha1.ControlPlane,
	workload client.Client,
	status *kubernetesimalv1alpha1.WorkerNodeStatus,
) (*joinParameters, error) {
	endpoint := cp.Spec.ControlPlaneEndpoint
	if endpoint == nil || endpoint.Host == "" {
		return nil, errors.NewRequeueError("waiting for the endpoint of the control plane").WithDelay(pollInterval)
	}
	var authority corev1.Secret
	if err := r.Get(ctx, client.ObjectKey{Namespace: cp.Namespace, Name: cp.Name + clusterAuthoritySuffix},
		&authority); err != nil {
		if apierrors.IsNotFound(err) {
			return nil, errors.NewRequeueError("waiting for the cluster authority of the control plane").
				Wrap(err).WithDelay(pollInterval)
		}
		return nil, fmt.Errorf("unable to get the cluster authority of the control plane: %w", err)
	}
	hash, err := caCertHash(authority.Data[corev1.TLSCertKey])
	if err != nil {
		return nil, fmt.Errorf("unable to read the cluster authority of the control plane: %w", err)
	}
	if status.BootstrapTokenID != "" {
		if err := deleteBootstrapToken(ctx, workload, status.BootstrapTokenID); err != nil {
			return nil, err
		}
		status.BootstrapTokenID = ""
	}
	return &joinParameters{
		Endpoint:   fmt.Sprintf("%s:%d", endpoint.Host, endpoint.Port),
		CACertHash: hash,
		NodeName:   node.Name,
		Reset:      status.JoinAttempts > 0,
	}, nil
}
