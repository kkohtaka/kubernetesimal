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

package joining

import (
	"context"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/discovery"
	"k8s.io/client-go/metadata"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/yaml"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/ssh"
	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
	"github.com/kkohtaka/kubernetesimal/test/envtest/nodepools/nptest"
	"github.com/kkohtaka/kubernetesimal/test/fakeimage"
)

// These specs claim what envtest can show of joining a node: NP-080 to NP-085 and NP-089. The machines run the scripts
// of the operator on a fake image, whose kubeadm records how it was run. A join that succeeds makes the Node object of
// the node, ready, as the kubelet of a node that has joined would.

const (
	// joiningGroup is the group of the bootstrap tokens of kubeadm.
	joiningGroup = "system:bootstrappers:kubeadm:default-node-token"
	// controlPlaneFieldManager is the field manager under which reconciling a ControlPlane object writes into the
	// workload cluster (CP-191).
	controlPlaneFieldManager = "kubernetesimal-controlplane-reconciler"
	// nodeFieldManager is the field manager under which the controller of the nodes of node pools writes into the
	// workload cluster (NP-089).
	nodeFieldManager = "kubernetesimal-workernode-reconciler"
)

// joinRun is one run of kubeadm join in the virtual machine of a node.
type joinRun struct {
	node string
	// args are the arguments of kubeadm join.
	args []string
	// reset says whether kubeadm reset --force ran before it, in the same script.
	reset bool
	// token is the bootstrap token Secret of the workload cluster that the token names, as it was when the join ran,
	// or nil when there was none.
	token *corev1.Secret
	at    time.Time
}

// flag returns the value of a flag of the run, or "".
func (r joinRun) flag(name string) string {
	for i := 0; i+1 < len(r.args); i++ {
		if r.args[i] == name {
			return r.args[i+1]
		}
	}
	return ""
}

// tokenID returns the ID of the bootstrap token of the run.
func (r joinRun) tokenID() string {
	id, _, _ := strings.Cut(r.flag("--token"), ".")
	return id
}

// tokenSecret returns the secret of the bootstrap token of the run.
func (r joinRun) tokenSecret() string {
	_, secret, _ := strings.Cut(r.flag("--token"), ".")
	return secret
}

// joins records the runs of kubeadm join.
type joins struct {
	mu   sync.Mutex
	runs []joinRun
}

func (j *joins) of(node string) []joinRun {
	j.mu.Lock()
	defer j.mu.Unlock()
	var runs []joinRun
	for _, run := range j.runs {
		if run.node == node {
			runs = append(runs, run)
		}
	}
	return runs
}

// count returns a function that counts the runs of kubeadm join of a node.
func (j *joins) count(node string) func() int {
	return func() int { return len(j.of(node)) }
}

// tokenSecretName returns the name of the bootstrap token Secret of an ID.
func tokenSecretName(id string) string {
	return "bootstrap-token-" + id
}

// getToken reads the bootstrap token Secret of an ID from the workload cluster, or returns nil when it does not exist.
func getToken(ctx context.Context, id string) (*corev1.Secret, error) {
	var secret corev1.Secret
	err := nptest.Workload().Get(ctx, client.ObjectKey{Namespace: "kube-system", Name: tokenSecretName(id)}, &secret)
	if apierrors.IsNotFound(err) {
		return nil, nil
	}
	return &secret, err
}

// makeReadyNode creates the Node object of a name in the workload cluster, ready and with the label of its host name,
// as the kubelet of a node that has joined does. The API server of envtest records no metadata.managedFields, even of
// later writes, for a Node object that was created with nothing but a name. It is called from the answers of the fake
// machines, so it returns an error rather than failing.
func makeReadyNode(ctx context.Context, name string) error {
	node := corev1.Node{ObjectMeta: metav1.ObjectMeta{
		Name:   name,
		Labels: map[string]string{corev1.LabelHostname: name},
	}}
	if err := nptest.Workload().Create(ctx, &node); err != nil && !apierrors.IsAlreadyExists(err) {
		return err
	}
	if err := nptest.Workload().Get(ctx, client.ObjectKeyFromObject(&node), &node); err != nil {
		return err
	}
	node.Status.Conditions = []corev1.NodeCondition{{
		Type:               corev1.NodeReady,
		Status:             corev1.ConditionTrue,
		Reason:             "KubeletReady",
		LastHeartbeatTime:  metav1.Now(),
		LastTransitionTime: metav1.Now(),
	}}
	return nptest.Workload().Status().Update(ctx, &node)
}

// joinOn makes the machines of the nodes of a NodePool object run every command on an image, from now on, and records
// each run of kubeadm join. A join that succeeds makes the Node object of the node, ready, unless makeNodes is false.
// The commands of other machines succeed.
func joinOn(
	ctx context.Context,
	pool *kubernetesimalv1alpha1.NodePool,
	image fakeimage.Image,
	makeNodes bool,
) *joins {
	recorded := &joins{}
	harness.Machines.Answer(func(call harness.CommandCall) error {
		addresses, err := nptest.NodeAddresses(ctx, pool)
		if err != nil {
			return err
		}
		node, ok := addresses[call.Address]
		if !ok {
			return nil
		}
		result, err := image.Run(ctx, call.Stdin)
		if err != nil {
			return err
		}
		joined := false
		for i, args := range result.Kubeadm {
			if len(args) == 0 || args[0] != "join" {
				continue
			}
			run := joinRun{node: node, args: args, at: time.Now()}
			for _, before := range result.Kubeadm[:i] {
				if slices.Equal(before, []string{"reset", "--force"}) {
					run.reset = true
				}
			}
			if run.token, err = getToken(ctx, run.tokenID()); err != nil {
				return err
			}
			recorded.mu.Lock()
			recorded.runs = append(recorded.runs, run)
			recorded.mu.Unlock()
			joined = true
		}
		if result.ExitCode != 0 {
			return &ssh.CommandError{
				Err:    fmt.Errorf("unable to complete a command: Process exited with status %d", result.ExitCode),
				Stderr: result.Stderr,
			}
		}
		if joined && makeNodes {
			return makeReadyNode(ctx, node)
		}
		return nil
	})
	return recorded
}

// authorityHash returns the hash of the public key of the cluster authority of the control plane of a namespace, in
// the form of --discovery-token-ca-cert-hash.
func authorityHash(ctx context.Context, namespace string) string {
	secret := harness.WaitForSecret(ctx, namespace, nptest.ControlPlaneName+"-ca")
	block, _ := pem.Decode(secret.Data[corev1.TLSCertKey])
	ExpectWithOffset(1, block).NotTo(BeNil(), "the Secret %s-ca holds no certificate", nptest.ControlPlaneName)
	cert, err := x509.ParseCertificate(block.Bytes)
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
	sum := sha256.Sum256(cert.RawSubjectPublicKeyInfo)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// managedBy lists every object of every kind of the workload cluster, and returns the names of those whose
// metadata.managedFields has an entry of a field manager, by field manager, as harness.WorkloadCall names them.
func managedBy(ctx context.Context) map[string][]string {
	config := harness.WorkloadClusters.Config()
	discoveryClient, err := discovery.NewDiscoveryClientForConfig(config)
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
	lists, err := discoveryClient.ServerPreferredResources()
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
	metadataClient, err := metadata.NewForConfig(config)
	ExpectWithOffset(1, err).NotTo(HaveOccurred())

	managed := map[string][]string{}
	for _, list := range lists {
		gv, err := schema.ParseGroupVersion(list.GroupVersion)
		ExpectWithOffset(1, err).NotTo(HaveOccurred())
		for _, resource := range list.APIResources {
			if !slices.Contains(resource.Verbs, "list") {
				continue
			}
			objects, err := metadataClient.Resource(gv.WithResource(resource.Name)).List(ctx, metav1.ListOptions{})
			ExpectWithOffset(1, err).NotTo(HaveOccurred(), "listing %s", resource.Name)
			for _, obj := range objects.Items {
				for _, entry := range obj.ManagedFields {
					name := harness.WorkloadObjectName(resource.Kind, obj.Namespace, obj.Name)
					if !slices.Contains(managed[entry.Manager], name) {
						managed[entry.Manager] = append(managed[entry.Manager], name)
					}
				}
			}
		}
	}
	return managed
}

var _ = Describe("Joining a node", func() {
	var (
		ctx       context.Context
		namespace string
	)

	BeforeEach(func() {
		ctx = context.Background()
		namespace = nptest.SetUp(ctx)
	})

	// joiningPool creates an available control plane, and a node pool of a number of nodes whose machines run their
	// commands on an image.
	joiningPool := func(replicas int32, image fakeimage.Image, makeNodes bool) (*kubernetesimalv1alpha1.NodePool, []string, *joins) {
		nptest.AvailableControlPlane(ctx, namespace)
		pool := nptest.NewPool(ctx, namespace, replicas, nptest.ContainerDisk(nptest.NodeImage))
		recorded := joinOn(ctx, pool, image, makeNodes)
		return pool, nptest.WaitForMachines(ctx, pool, int(replicas)), recorded
	}

	It("[NP-081] [NP-082] [NP-084] [NP-080] joins each node after its check, over SSH as the login user, with kubeadm "+
		"join, a bootstrap token of its own, the hash of the cluster authority, and the name of the node", func() {
		pool, names, recorded := joiningPool(2, fakeimage.Good(harness.ControlPlaneVersion), true)
		Eventually(nptest.PoolStatus(ctx, pool), nptest.Within, harness.Interval).Should(SatisfyAll(
			nptest.HaveCounts(2, 2),
			nptest.HaveReady(kubernetesimalv1alpha1.NodePoolReasonNodesReady, Not(BeNil())),
		))
		hash := authorityHash(ctx, namespace)

		ids := map[string]string{}
		for _, name := range names {
			runs := recorded.of(name)
			Expect(runs).To(HaveLen(1), "the node was joined more than once")
			run := runs[0]

			// After the check, as the login user.
			calls := nptest.CallsToNode(ctx, pool, name)
			check := slices.IndexFunc(calls, nptest.IsImageCheck)
			join := slices.IndexFunc(calls, nptest.IsJoin)
			Expect(check).To(BeNumerically(">=", 0))
			Expect(join).To(BeNumerically(">", check), "the node was joined before its check")
			Expect(calls[join].User).To(Equal(harness.LoginUser))

			Expect(run.args[1]).To(Equal(endpointOf(ctx, namespace)))
			Expect(run.flag("--node-name")).To(Equal(name))
			Expect(run.flag("--discovery-token-ca-cert-hash")).To(Equal(hash))
			Expect(run.args).NotTo(ContainElement("--discovery-token-unsafe-skip-ca-verification"))

			// A bootstrap token of the workload cluster, for this node alone.
			Expect(run.token).NotTo(BeNil(), "no bootstrap token Secret had the token of the join")
			Expect(ids).NotTo(HaveKey(run.tokenID()), "two nodes were joined with the same token")
			ids[run.tokenID()] = name
			token := run.token
			Expect(token.Type).To(Equal(corev1.SecretType("bootstrap.kubernetes.io/token")))
			Expect(token.Data).To(HaveLen(7))
			Expect(token.Data).To(SatisfyAll(
				HaveKeyWithValue("token-id", []byte(run.tokenID())),
				HaveKeyWithValue("token-secret", []byte(run.tokenSecret())),
				HaveKeyWithValue("usage-bootstrap-authentication", []byte("true")),
				HaveKeyWithValue("usage-bootstrap-signing", []byte("true")),
				HaveKeyWithValue("auth-extra-groups", []byte(joiningGroup)),
				HaveKey("description"),
				HaveKey("expiration"),
			))
			description := string(token.Data["description"])
			Expect(description).To(SatisfyAll(
				ContainSubstring(namespace), ContainSubstring(pool.Name), ContainSubstring(name)))
			expiration, err := time.Parse(time.RFC3339, string(token.Data["expiration"]))
			Expect(err).NotTo(HaveOccurred())
			// The creation time has seconds only.
			Expect(expiration).To(BeTemporally("<=", token.CreationTimestamp.Add(15*time.Minute+time.Second)))
			Expect(expiration).To(BeTemporally(">", run.at))
		}
	})

	It("[NP-083] deletes the bootstrap token of a node within a minute after the node has joined", func() {
		pool, names, recorded := joiningPool(1, fakeimage.Good(harness.ControlPlaneVersion), true)
		Eventually(recorded.count(names[0]), nptest.Within, harness.Interval).Should(Equal(1))
		run := recorded.of(names[0])[0]
		Expect(run.token).NotTo(BeNil())

		Eventually(func() (*corev1.Secret, error) { return getToken(ctx, run.tokenID()) }, nptest.Within, harness.Interval).
			Should(BeNil(), "the bootstrap token of a node that has joined is still there")
		Eventually(func() (string, error) {
			node, err := nptest.WorkerNode(ctx, namespace, names[0])()
			return node.Status.BootstrapTokenID, err
		}, harness.Timeout, harness.Interval).Should(BeEmpty())
		// The pool counts the ready node in a write of its own, after the one of the WorkerNode above.
		Eventually(nptest.PoolStatus(ctx, pool), nptest.Within, harness.Interval).Should(nptest.HaveCounts(1, 1))
	})

	It("[NP-081] does not join a node that has passed its check while the control plane is not available, and joins "+
		"it once the control plane is available again", func() {
		nptest.AvailableControlPlane(ctx, namespace)
		pool := nptest.NewPool(ctx, namespace, 1, nptest.ContainerDisk(nptest.NodeImage))
		// The machines cannot be reached yet, so the node is not checked while the control plane is available.
		harness.Machines.Answer(func(harness.CommandCall) error {
			return errors.New("could not dial: connection refused")
		})
		name := nptest.WaitForMachines(ctx, pool, 1)[0]
		nptest.MakeUnavailable(ctx, namespace)

		recorded := joinOn(ctx, pool, fakeimage.Good(harness.ControlPlaneVersion), true)
		Eventually(func() (*metav1.Condition, error) {
			node, err := nptest.WorkerNode(ctx, namespace, name)()
			return node.Status.ImageCheck(), err
		}, nptest.Within, harness.Interval).Should(HaveField("Status", metav1.ConditionTrue))
		nodeCreates := func() int {
			n := 0
			for _, write := range nptest.WritesFor(namespace) {
				if write.Caller == harness.WorkerNodeCaller && write.Request == "Create" {
					n++
				}
			}
			return n
		}
		Consistently(recorded.count(name), nptest.NoProgressFor, harness.Interval).Should(BeZero(),
			"the node was joined while the control plane was not available")
		Expect(nodeCreates()).To(BeZero(), "a bootstrap token was created while the control plane was not available")

		nptest.MakeAvailable(ctx, namespace)
		Eventually(recorded.count(name), nptest.Within, harness.Interval).Should(Equal(1))
		Expect(nodeCreates()).To(Equal(1))
	})

	It("[NP-085] [NP-084] tries a failed join again after 30 seconds or more, with kubeadm reset first and a new "+
		"token, and neither removes the node nor fails its check", func() {
		image := fakeimage.Good(harness.ControlPlaneVersion)
		// What kubeadm says when cluster-info names another authority than the hash pins.
		image.JoinFailure = "cluster CA found in cluster-info ConfigMap is invalid: none of the public keys are pinned"
		pool, names, recorded := joiningPool(1, image, true)
		name := names[0]
		uids, err := nptest.MachineUIDs(ctx, pool)()
		Expect(err).NotTo(HaveOccurred())

		Eventually(recorded.count(name), nptest.Within, harness.Interval).Should(Equal(1))
		Eventually(nptest.PoolStatus(ctx, pool), nptest.Within, harness.Interval).Should(nptest.HaveReady(
			kubernetesimalv1alpha1.NodePoolReasonJoinFailed,
			SatisfyAll(ContainSubstring(name), ContainSubstring("none of the public keys are pinned")),
		))
		Eventually(recorded.count(name), 2*nptest.Within, harness.Interval).Should(BeNumerically(">=", 2))

		runs := recorded.of(name)
		Expect(runs[0].reset).To(BeFalse(), "the first attempt ran kubeadm reset")
		Expect(runs[1].reset).To(BeTrue(), "the second attempt did not undo the first with kubeadm reset")
		Expect(runs[1].at.Sub(runs[0].at)).To(BeNumerically(">=", 30*time.Second))
		Expect(runs[1].tokenID()).NotTo(Equal(runs[0].tokenID()), "the second attempt reused the token")
		Expect(runs[1].token).NotTo(BeNil())
		Expect(getToken(ctx, runs[0].tokenID())).To(BeNil(), "the token of the failed attempt is still there")

		Expect(nptest.MachineUIDs(ctx, pool)()).To(Equal(uids))
		Expect(nptest.WorkerNodes(ctx, namespace)()).To(HaveLen(1))
		node, err := nptest.WorkerNode(ctx, namespace, name)()
		Expect(err).NotTo(HaveOccurred())
		Expect(node.Status.ImageCheck()).To(HaveField("Status", metav1.ConditionTrue))

		// Once the join succeeds, the node becomes ready.
		joinOn(ctx, pool, fakeimage.Good(harness.ControlPlaneVersion), true)
		Eventually(nptest.PoolStatus(ctx, pool), 2*nptest.Within, harness.Interval).Should(SatisfyAll(
			nptest.HaveCounts(1, 1),
			nptest.HaveReady(kubernetesimalv1alpha1.NodePoolReasonNodesReady, Not(BeNil())),
		))
	})

	It("[NP-089] writes into the workload cluster only the bootstrap tokens of its nodes, the cordon and the "+
		"deletion of the Node of a node that it removes, and the evictions of the Pods on it, under a field manager "+
		"of its own", func() {
		pool, names, recorded := joiningPool(2, fakeimage.Good(harness.ControlPlaneVersion), true)
		Eventually(nptest.PoolStatus(ctx, pool), nptest.Within, harness.Interval).Should(nptest.HaveCounts(2, 2))
		for _, name := range names {
			Eventually(func() (string, error) {
				node, err := nptest.WorkerNode(ctx, namespace, name)()
				return node.Status.BootstrapTokenID, err
			}, nptest.Within, harness.Interval).Should(BeEmpty())
		}

		// A scale-down drains one of the nodes and removes it. Each node has a Pod, and is held while its virtual
		// machine is being deleted, so that the Node of the removed one can be read after its drain.
		nptest.WorkloadNamespace(ctx, namespace)
		releases := map[string]func(){}
		for _, name := range names {
			nptest.PodOn(ctx, namespace, "pod-"+name, name, nptest.ReplicaSetPod)
			releases[name] = nptest.HoldMachine(ctx, namespace, name)
		}
		nptest.Scale(ctx, pool, 1)
		var removed, kept string
		Eventually(func(g Gomega) {
			removed, kept = "", ""
			for _, name := range names {
				node, err := nptest.NodeObject(ctx, name)()
				g.Expect(err).NotTo(HaveOccurred())
				g.Expect(node).NotTo(BeNil())
				if node.Spec.Unschedulable {
					removed = name
				} else {
					kept = name
				}
			}
			g.Expect(removed).NotTo(BeEmpty(), "no Node is marked unschedulable")
			g.Expect(kept).NotTo(BeEmpty(), "every Node is marked unschedulable")
		}, nptest.Within, harness.Interval).Should(Succeed())
		Eventually(nptest.PodState(ctx, namespace, "pod-"+removed), nptest.Within, harness.Interval).Should(nptest.BeEvicted())
		nptest.RemovePod(ctx, namespace, "pod-"+removed)
		Eventually(nptest.MachineState(ctx, namespace, removed), nptest.Within, harness.Interval).Should(Equal(nptest.MachineDeleting))
		// The cordon was written under the field manager of the nodes.
		cordoned, err := nptest.NodeObject(ctx, removed)()
		Expect(err).NotTo(HaveOccurred())
		Expect(cordoned).NotTo(BeNil())
		Expect(cordoned.ManagedFields).To(ContainElement(SatisfyAll(
			HaveField("Manager", nodeFieldManager),
			HaveField("FieldsV1.Raw", WithTransform(func(raw []byte) string { return string(raw) },
				ContainSubstring(`"f:unschedulable"`))),
		)))
		releases[removed]()
		Eventually(nptest.NodeObject(ctx, removed), nptest.Within, harness.Interval).Should(BeNil())
		Eventually(nptest.WorkerNodeExists(ctx, namespace, removed), nptest.Within, harness.Interval).Should(BeFalse())

		// Every write of the controller of the nodes, of any kind and under any field manager, is the creation or the
		// deletion of a bootstrap token Secret of a node of the pool, the cordon or the deletion of the Node of the
		// removed node, or the eviction of the Pod on it. The other writes into this workload cluster are those of
		// reconciling the ControlPlane object.
		var tokens []string
		for _, name := range names {
			for _, run := range recorded.of(name) {
				tokens = append(tokens, harness.WorkloadObjectName("Secret", "kube-system", tokenSecretName(run.tokenID())))
			}
		}
		removedNode := harness.WorkloadObjectName("Node", "", removed)
		nodeWrites := nptest.NodeWritesFor(namespace)
		Expect(nodeWrites).NotTo(BeEmpty())
		var drainWrites []string
		for _, write := range nodeWrites {
			switch {
			case write.Request == "Create" && slices.Contains(tokens, write.Object):
			case write.Request == "Delete" && slices.Contains(tokens, write.Object):
			case write.Request == "Patch" && write.Object == removedNode,
				write.Request == "Delete" && write.Object == removedNode,
				write.Request == "SubResourceCreate" && write.Object == nptest.EvictionOf(namespace, "pod-"+removed):
				drainWrites = append(drainWrites, write.Request)
			default:
				Fail(fmt.Sprintf("the node controller wrote %s with %s", write.Object, write.Request))
			}
		}
		Expect(drainWrites).To(ContainElements("Patch", "SubResourceCreate", "Delete"))
		Expect(nptest.NodeObject(ctx, kept)()).To(nptest.BeSchedulable())
		Expect(nptest.PodState(ctx, namespace, "pod-"+kept)()).To(nptest.BeUntouched())

		// The tokens were written under a field manager of their own, not the one of reconciling a ControlPlane.
		for _, name := range names {
			token := recorded.of(name)[0].token
			Expect(token).NotTo(BeNil())
			var managers []string
			for _, entry := range token.ManagedFields {
				managers = append(managers, entry.Manager)
			}
			Expect(managers).To(ConsistOf(nodeFieldManager))
		}
		// No other object of the workload cluster carries the field manager of the nodes than bootstrap tokens and
		// Nodes of node pools, which the specs of this suite name "pool-<namespace>", and no bootstrap token carries
		// the one of reconciling a ControlPlane. Other specs share the workload cluster, and may leave a Node that
		// was drained when they ended.
		managed := managedBy(ctx)
		for _, object := range managed[nodeFieldManager] {
			Expect(object).To(Or(HavePrefix("Secret kube-system/bootstrap-token-"), HavePrefix("Node pool-")),
				"the field manager %s wrote %s", nodeFieldManager, object)
		}
		for _, object := range managed[controlPlaneFieldManager] {
			Expect(object).NotTo(HavePrefix("Secret kube-system/bootstrap-token-"),
				"the field manager %s wrote %s", controlPlaneFieldManager, object)
		}
	})

	It("does not write the secret of a bootstrap token to a status, a condition, an event, or a log", func() {
		harness.OperatorErrors.Capture(namespace)
		image := fakeimage.Good(harness.ControlPlaneVersion)
		image.JoinFailure = "couldn't validate the identity of the API Server"
		pool, names, recorded := joiningPool(1, image, true)
		Eventually(recorded.count(names[0]), 2*nptest.Within, harness.Interval).Should(BeNumerically(">=", 2))
		Eventually(nptest.PoolStatus(ctx, pool), nptest.Within, harness.Interval).Should(nptest.HaveReady(
			kubernetesimalv1alpha1.NodePoolReasonJoinFailed, ContainSubstring("couldn't validate")))

		var secrets []string
		for _, run := range recorded.of(names[0]) {
			Expect(run.tokenSecret()).NotTo(BeEmpty())
			secrets = append(secrets, run.tokenSecret())
		}
		expectNone := func(what string, text string) {
			for _, secret := range secrets {
				ExpectWithOffset(1, text).NotTo(ContainSubstring(secret), "%s holds the secret of a bootstrap token", what)
			}
		}

		node, err := nptest.WorkerNode(ctx, namespace, names[0])()
		Expect(err).NotTo(HaveOccurred())
		nodeYAML, err := yaml.Marshal(node)
		Expect(err).NotTo(HaveOccurred())
		expectNone("the WorkerNode object", string(nodeYAML))
		current, err := nptest.GetPool(ctx, pool)()
		Expect(err).NotTo(HaveOccurred())
		poolYAML, err := yaml.Marshal(current)
		Expect(err).NotTo(HaveOccurred())
		expectNone("the NodePool object", string(poolYAML))

		var events corev1.EventList
		Expect(harness.K8sClient.List(ctx, &events, client.InNamespace(namespace))).To(Succeed())
		for i := range events.Items {
			expectNone("an event", events.Items[i].Message+" "+events.Items[i].Reason)
		}
		lines := harness.OperatorErrors.Captured(namespace)
		Expect(lines).NotTo(BeEmpty(), "nothing was logged about the namespace")
		for _, line := range lines {
			expectNone("a log line", line)
		}
	})
})

// endpointOf returns the endpoint of the control plane of a namespace, as host:port.
func endpointOf(ctx context.Context, namespace string) string {
	var cp kubernetesimalv1alpha1.ControlPlane
	EventuallyWithOffset(1, func() (*kubernetesimalv1alpha1.APIEndpoint, error) {
		err := harness.K8sClient.Get(ctx, client.ObjectKey{Namespace: namespace, Name: nptest.ControlPlaneName}, &cp)
		return cp.Spec.ControlPlaneEndpoint, err
	}, harness.Timeout, harness.Interval).ShouldNot(BeNil())
	return fmt.Sprintf("%s:%d", cp.Spec.ControlPlaneEndpoint.Host, cp.Spec.ControlPlaneEndpoint.Port)
}
