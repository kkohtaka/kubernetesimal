//go:build e2e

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

package e2e

import (
	"crypto/ecdsa"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"k8s.io/client-go/tools/clientcmd"
	"sigs.k8s.io/yaml"

	"github.com/kkohtaka/kubernetesimal/test/e2e/wait"
)

// The checks of this file verify the requirements of the revision of M4 of docs/specs/controlplane about the objects
// that kubeadm join reads in the workload cluster (CP-150 to CP-153, CP-191), and the automatic approval of the
// client certificates of kubelets that they allow (CP-131). TestControlPlane runs them on its control plane.

const (
	// joiningGroup is the joining group of the specification.
	joiningGroup = "system:bootstrappers:kubeadm:default-node-token"
	// joiningFieldManager is the field manager under which the operator writes into a workload cluster.
	joiningFieldManager = "kubernetesimal-controlplane-reconciler"
	// controlPlaneClusterDNS is the tenth address of controlPlaneServiceCIDR after the network address.
	controlPlaneClusterDNS = "10.128.0.10"
	// approvedWithin is how long the test waits for a request that is approved automatically. CP-131 gives no bound,
	// and the approver of the controller manager reacts to new requests.
	approvedWithin = time.Minute
)

// objectsForJoining are the objects for joining of the specification, as "<kind> <namespace>/<name>", or
// "<kind> <name>" for an object of no namespace.
var objectsForJoining = []string{
	"ConfigMap kube-public/cluster-info",
	"Role kube-public/kubeadm:bootstrap-signer-clusterinfo",
	"RoleBinding kube-public/kubeadm:bootstrap-signer-clusterinfo",
	"ConfigMap kube-system/kubeadm-config",
	"Role kube-system/kubeadm:nodes-kubeadm-config",
	"RoleBinding kube-system/kubeadm:nodes-kubeadm-config",
	"ConfigMap kube-system/kubelet-config",
	"Role kube-system/kubeadm:kubelet-config",
	"RoleBinding kube-system/kubeadm:kubelet-config",
	"ClusterRoleBinding kubeadm:kubelet-bootstrap",
	"ClusterRoleBinding kubeadm:node-autoapprove-bootstrap",
	"ClusterRoleBinding kubeadm:node-autoapprove-certificate-rotation",
	"ClusterRole kubeadm:get-nodes",
	"ClusterRoleBinding kubeadm:get-nodes",
	"ClusterRoleBinding kubernetesimal:apiserver-kubelet-client",
}

// addonObjects are the add-on objects of kube-proxy and CoreDNS (CP-160, CP-161), named as objectsForJoining are.
var addonObjects = []string{
	"ServiceAccount kube-system/kube-proxy",
	"ClusterRoleBinding kubeadm:node-proxier",
	"ConfigMap kube-system/kube-proxy",
	"DaemonSet kube-system/kube-proxy",
	"ServiceAccount kube-system/coredns",
	"ClusterRole system:coredns",
	"ClusterRoleBinding system:coredns",
	"ConfigMap kube-system/coredns",
	"Deployment kube-system/coredns",
	"Service kube-system/kube-dns",
}

// ciliumObjects are the objects of Cilium that the operator writes as add-on objects with Cilium (CP-203), named as in
// objectsForJoining.
var ciliumObjects = []string{
	"Namespace cilium-secrets",
	"ServiceAccount kube-system/cilium",
	"ServiceAccount kube-system/cilium-operator",
	"ConfigMap kube-system/cilium-config",
	"DaemonSet kube-system/cilium",
	"Deployment kube-system/cilium-operator",
	"ClusterRole cilium",
	"ClusterRole cilium-operator",
	"ClusterRoleBinding cilium",
	"ClusterRoleBinding cilium-operator",
	"Role kube-system/cilium-config-agent",
	"Role kube-system/cilium-operator-ztunnel",
	"RoleBinding kube-system/cilium-config-agent",
	"RoleBinding kube-system/cilium-operator-ztunnel",
	"Role cilium-secrets/cilium-tlsinterception-secrets",
	"RoleBinding cilium-secrets/cilium-tlsinterception-secrets",
}

// workloadObjectArgs returns the arguments of kubectl get for an object named as in objectsForJoining.
func workloadObjectArgs(object string) []string {
	kind, name, _ := strings.Cut(object, " ")
	args := []string{strings.ToLower(kind)}
	if namespace, local, ok := strings.Cut(name, "/"); ok {
		return append(args, "-n", namespace, "'"+local+"'")
	}
	return append(args, "'"+name+"'")
}

// waitForObjectsForJoining waits until every object for joining exists in the workload cluster, and checks that each
// was created within one minute after the control plane became available (CP-154).
func waitForObjectsForJoining(t *testing.T, c controlPlaneClients) {
	t.Helper()
	timeout := time.Until(c.availableSince.Add(time.Minute))
	if timeout < 10*time.Second {
		timeout = 10 * time.Second
	}
	for _, object := range objectsForJoining {
		created := waitForWorkloadObject(t, c.admin, timeout, workloadObjectArgs(object)...)
		// The creation time has whole seconds, and the condition may have become True in the second before.
		if limit := c.availableSince.Add(time.Minute + time.Second); created.After(limit) {
			t.Errorf("%s was created at %v, more than one minute after the control plane became available at %v",
				object, created, c.availableSince)
		}
	}
}

// workloadConfigMapData reads the data of a ConfigMap of the workload cluster.
func workloadConfigMapData(t *testing.T, admin clientPod, namespace, name string) map[string]string {
	t.Helper()
	raw := runWorkload(t, admin, fmt.Sprintf("kubectl -n %s get configmap %s -o json", namespace, name))
	var configMap struct {
		Data map[string]string `json:"data"`
	}
	if err := json.Unmarshal([]byte(raw), &configMap); err != nil {
		t.Fatalf("the ConfigMap %s/%s cannot be read: %v\n%s", namespace, name, err, raw)
	}
	return configMap.Data
}

// expectDocument checks that a YAML document has exactly the values of want.
func expectDocument(t *testing.T, what, document string, want map[string]any) {
	t.Helper()
	var got map[string]any
	if err := yaml.Unmarshal([]byte(document), &got); err != nil {
		t.Errorf("%s is not a YAML document: %v\n%s", what, err, document)
		return
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s is\n%s\nwant the values %v", what, document, want)
	}
}

// discoveryHash returns the hash of the public key of an authority, as kubeadm join takes it with
// --discovery-token-ca-cert-hash.
func discoveryHash(authority *x509.Certificate) string {
	sum := sha256.Sum256(authority.RawSubjectPublicKeyInfo)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// startKubeadmPod starts a Pod of the management cluster with the kubeadm binary of controlPlaneVersion and no
// credentials of the workload cluster, as a machine that joins has, and waits until it is ready. kubeadm join runs
// as root, so the Pod does.
func startKubeadmPod(t *testing.T) clientPod {
	t.Helper()
	name := fmt.Sprintf("cp-kubeadm-%d", time.Now().UnixNano())
	script := `set -e
case "$(uname -m)" in aarch64|arm64) arch=arm64 ;; *) arch=amd64 ;; esac
mkdir -p /tmp/bin
curl -fsSL --retry 5 -o /tmp/bin/kubeadm "https://dl.k8s.io/release/` + controlPlaneVersion +
		`/bin/linux/${arch}/kubeadm"
chmod +x /tmp/bin/kubeadm
touch /tmp/ready
exec sleep 7200`
	encodedScript, err := json.Marshal(script)
	if err != nil {
		t.Fatal(err)
	}
	pod := fmt.Sprintf(`{"apiVersion": "v1", "kind": "Pod",
		"metadata": {"name": %q, "namespace": %q},
		"spec": {"restartPolicy": "Never", "terminationGracePeriodSeconds": 0,
			"automountServiceAccountToken": false, "enableServiceLinks": false,
			"securityContext": {"runAsUser": 0, "runAsGroup": 0},
			"containers": [{"name": "kubeadm", "image": %q, "command": ["sh", "-c", %s],
				"env": [{"name": "HOME", "value": "/tmp"},
					{"name": "PATH", "value": "/tmp/bin:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"}],
				"readinessProbe": {"exec": {"command": ["test", "-e", "/tmp/ready"]}, "periodSeconds": 2}}]}}`,
		name, etcdNamespace, etcdClientImage, encodedScript)
	apply := kubectl("apply", "-f", "-")
	apply.Stdin = strings.NewReader(pod)
	mustOutput(t, apply)
	t.Cleanup(func() {
		_, _ = output(kubectl("-n", etcdNamespace, "delete", "pod", name, "--wait=false"))
	})
	if out, err := output(kubectl("-n", etcdNamespace, "wait", "pod", name, "--for=condition=Ready",
		"--timeout=5m")); err != nil {
		log, _ := output(kubectl("-n", etcdNamespace, "logs", name, "--tail=-1"))
		t.Fatalf("the Pod with kubeadm did not become ready: %v\n%s\n%s", err, out, log)
	}
	return clientPod{name: name}
}

// kubeadmJoin runs kubeadm join --dry-run against the endpoint in a Pod of startKubeadmPod, and returns what it
// printed and whether it succeeded.
func kubeadmJoin(t *testing.T, pod clientPod, token bootstrapToken, hash, node string) (string, bool) {
	t.Helper()
	out, err := pod.run(fmt.Sprintf(`kubeadm join %s:6443 --token %s --discovery-token-ca-cert-hash %s \
  --node-name %s --cri-socket unix:///var/run/containerd/containerd.sock --dry-run \
  --ignore-preflight-errors=all 2>&1`, controlPlaneHost, token, hash, node))
	return out, err == nil
}

// verifyObjectsForJoining verifies CP-150 to CP-153 from outside: what a client without credentials reads, the two
// documents, and that kubeadm join reads the objects with a bootstrap token of the joining group.
func verifyObjectsForJoining(t *testing.T, c controlPlaneClients) {
	t.Helper()
	waitForObjectsForJoining(t, c)

	// CP-150: a request without credentials, with nothing but the cluster authority to trust.
	out := c.admin.mustRun(t, "SERVER=$(cat /tmp/server)\n"+
		httpCommand("GET", "--cacert /tmp/ca.crt", "${SERVER}/api/v1/namespaces/kube-public/configmaps/cluster-info")+
		httpCommand("LIST", "--cacert /tmp/ca.crt", "${SERVER}/api/v1/namespaces/kube-public/configmaps"))
	if code, body := httpResponseOf(t, out, "GET"); code != "200" {
		t.Errorf("cluster-info is answered with %s %s without credentials, want 200", code, body)
	} else {
		var configMap struct {
			Data map[string]string `json:"data"`
		}
		if err := json.Unmarshal([]byte(body), &configMap); err != nil {
			t.Fatalf("cluster-info cannot be read: %v\n%s", err, body)
		}
		config, err := clientcmd.Load([]byte(configMap.Data["kubeconfig"]))
		if err != nil {
			t.Fatalf("the key kubeconfig of cluster-info is not a kubeconfig: %v", err)
		}
		if len(config.Clusters) != 1 || len(config.AuthInfos) != 0 {
			t.Errorf("the kubeconfig of cluster-info has %d clusters and %d users, want one cluster and no user",
				len(config.Clusters), len(config.AuthInfos))
		}
		for _, cluster := range config.Clusters {
			if cluster.Server != controlPlaneServer {
				t.Errorf("the kubeconfig of cluster-info names the server %q, want %q", cluster.Server,
					controlPlaneServer)
			}
			block, _ := pem.Decode(cluster.CertificateAuthorityData)
			if block == nil || string(block.Bytes) != string(c.clusterCA.Raw) {
				t.Error("the kubeconfig of cluster-info does not hold the certificate of the cluster authority")
			}
		}
	}
	if code, body := httpResponseOf(t, out, "LIST"); code != "403" {
		t.Errorf("the list of the ConfigMaps of kube-public is answered with %s %s without credentials, want 403",
			code, body)
	}

	// CP-151 and CP-152: the documents as kubeadm and the kubelet read them.
	expectDocument(t, "the ClusterConfiguration of kubeadm-config",
		workloadConfigMapData(t, c.admin, "kube-system", "kubeadm-config")["ClusterConfiguration"],
		map[string]any{
			"apiVersion":           "kubeadm.k8s.io/v1beta4",
			"kind":                 "ClusterConfiguration",
			"clusterName":          controlPlaneName,
			"kubernetesVersion":    controlPlaneVersion,
			"controlPlaneEndpoint": controlPlaneHost + ":6443",
			"networking": map[string]any{
				"serviceSubnet": controlPlaneServiceCIDR,
				"podSubnet":     controlPlanePodCIDR,
				"dnsDomain":     "cluster.local",
			},
		})
	expectDocument(t, "the KubeletConfiguration of kubelet-config",
		workloadConfigMapData(t, c.admin, "kube-system", "kubelet-config")["kubelet"],
		map[string]any{
			"apiVersion": "kubelet.config.k8s.io/v1beta1",
			"kind":       "KubeletConfiguration",
			"authentication": map[string]any{
				"anonymous": map[string]any{"enabled": false},
				"webhook":   map[string]any{"enabled": true},
				"x509":      map[string]any{"clientCAFile": "/etc/kubernetes/pki/ca.crt"},
			},
			"authorization":      map[string]any{"mode": "Webhook"},
			"cgroupDriver":       "systemd",
			"clusterDNS":         []any{controlPlaneClusterDNS},
			"clusterDomain":      "cluster.local",
			"rotateCertificates": true,
		})

	// CP-150 to CP-153: kubeadm join discovers the cluster with a bootstrap token of the joining group, checks the
	// signature of cluster-info and the authority, and reads kubeadm-config and kubelet-config with the token.
	token := newBootstrapToken(t)
	createBootstrapToken(t, c.admin, token, map[string]string{
		"usage-bootstrap-authentication": "true",
		"usage-bootstrap-signing":        "true",
		"auth-extra-groups":              joiningGroup,
		"expiration":                     expiration(time.Now().Add(time.Hour)),
	})
	// The token signs cluster-info, so it goes when the check ends, and the other checks of signatures do not see it.
	defer runWorkload(t, c.admin, "kubectl -n kube-system delete secret bootstrap-token-"+token.id)
	waitForClusterInfo(t, c.admin, "the bootstrap token of kubeadm join signed cluster-info",
		func(info clusterInfo) error { return verifyJWS(info, token) })
	machine := startKubeadmPod(t)
	joined, ok := kubeadmJoin(t, machine, token, discoveryHash(c.clusterCA), "e2e-cp150-node")
	if !ok {
		t.Fatalf("kubeadm join --dry-run with a bootstrap token of the joining group failed:\n%s", joined)
	}
	for _, want := range []string{"kubeadm-config", "kubelet-config"} {
		if !strings.Contains(joined, want) {
			t.Errorf("kubeadm join --dry-run did not read %s:\n%s", want, joined)
		}
	}
	t.Logf("kubeadm join --dry-run:\n%s", joined)

	// The same join with the hash of another key is refused, so that the success above shows the check of the
	// authority.
	other := *c.clusterCA
	other.RawSubjectPublicKeyInfo = append([]byte{}, c.clusterCA.RawSubjectPublicKeyInfo...)
	other.RawSubjectPublicKeyInfo[len(other.RawSubjectPublicKeyInfo)-1] ^= 0xff
	if refused, ok := kubeadmJoin(t, machine, token, discoveryHash(&other), "e2e-cp150-node"); ok {
		t.Errorf("kubeadm join --dry-run with the hash of another key succeeded:\n%s", refused)
	}
}

// csrCondition reads the type of the first condition of a CertificateSigningRequest of the workload cluster, such as
// Approved, and its reason, or "" while it has none.
func csrCondition(t *testing.T, admin clientPod, name string) (string, string) {
	t.Helper()
	out := strings.TrimSpace(runWorkload(t, admin, "kubectl get csr "+name+
		" -o jsonpath='{.status.conditions[0].type} {.status.conditions[0].reason}'"))
	conditionType, reason, _ := strings.Cut(out, " ")
	return conditionType, reason
}

// tryCreateRequestWith creates a CertificateSigningRequest through the endpoint with the options of curl that
// authenticate, and returns the HTTP status and the body of the answer.
func tryCreateRequestWith(t *testing.T, admin clientPod, r *certificateRequest, auth string) (string, string) {
	t.Helper()
	body, err := json.Marshal(r.object(t))
	if err != nil {
		t.Fatal(err)
	}
	out := admin.mustRun(t, "SERVER=$(cat /tmp/server)\n"+httpCommand("CREATE",
		fmt.Sprintf(`--cacert /tmp/ca.crt -X POST -H 'Content-Type: application/json' %s --data '%s'`, auth, body),
		"${SERVER}/apis/certificates.k8s.io/v1/certificatesigningrequests"))
	return httpResponseOf(t, out, "CREATE")
}

// createRequestWith creates a CertificateSigningRequest as tryCreateRequestWith does, and fails the test unless it is
// created. The API server may take a moment to accept a new token.
func createRequestWith(t *testing.T, admin clientPod, r *certificateRequest, auth string) {
	t.Helper()
	wait.Poll{What: fmt.Sprintf("the CertificateSigningRequest %s to be created", r.name), Within: 30 * time.Second,
		Every: 2 * time.Second}.Until(t, func() (bool, string) {
		code, response := tryCreateRequestWith(t, admin, r, auth)
		return code == "201", fmt.Sprintf("answered with %s %s, want 201", code, response)
	})
}

// writeFileInPod writes a file into the client with the administrator's kubeconfig.
func writeFileInPod(t *testing.T, admin clientPod, path string, content []byte) {
	t.Helper()
	admin.mustRun(t, fmt.Sprintf("cat >%s <<'E2E_FILE'\n%s\nE2E_FILE\n", path, strings.TrimSpace(string(content))))
}

// waitForAutomaticApproval waits until a request is approved by the controller manager and holds a certificate, and
// returns the certificate. start is when the request was about to be created: the controller manager may approve and
// sign it as soon as it exists, before this function is called.
func waitForAutomaticApproval(
	t *testing.T, c controlPlaneClients, r *certificateRequest, start time.Time,
) *x509.Certificate {
	t.Helper()
	from := start.Truncate(time.Second)
	wait.Poll{What: fmt.Sprintf("the request %s to be approved", r.name), Within: approvedWithin,
		Every: 2 * time.Second, Since: start}.Until(t, func() (bool, string) {
		conditionType, reason := csrCondition(t, c.admin, r.name)
		if conditionType == "Approved" {
			if reason != "AutoApproved" {
				t.Errorf("the request %s was approved with the reason %q, want AutoApproved", r.name, reason)
			}
			return true, ""
		}
		if conditionType != "" {
			t.Fatalf("the request %s has the condition %s %s, want Approved", r.name, conditionType, reason)
		}
		return false, "it has no condition"
	})
	var certificate *x509.Certificate
	wait.Poll{What: fmt.Sprintf("the approved request %s to hold a certificate", r.name),
		Within: approvedWithin + signedWithin, Every: 2 * time.Second, Since: start}.Until(t, func() (bool, string) {
		certificate = issuedCertificate(t, c.admin, r.name)
		return certificate != nil, "it holds no certificate"
	})
	to := time.Now().Truncate(time.Second).Add(time.Second)
	verifyIssued(t, c, r, certificate, from, to)
	return certificate
}

// verifyAutomaticApproval verifies CP-131: the client certificate of a kubelet that a bootstrap token of the joining
// group requests, and its renewal by the node, are approved by themselves, and nothing else is.
func verifyAutomaticApproval(t *testing.T, c controlPlaneClients) {
	t.Helper()
	waitForObjectsForJoining(t, c)
	joining := newBootstrapToken(t)
	createBootstrapToken(t, c.admin, joining, map[string]string{
		"usage-bootstrap-authentication": "true",
		"auth-extra-groups":              joiningGroup,
		"expiration":                     expiration(time.Now().Add(time.Hour)),
	})
	// A bootstrap token outside the joining group, which may create requests, as the joining group may.
	const otherGroup = "system:bootstrappers:e2e-cp131"
	runWorkload(t, c.admin, "kubectl create clusterrolebinding e2e-cp131-bootstrap "+
		"--clusterrole=system:node-bootstrapper --group="+otherGroup)
	other := newBootstrapToken(t)
	createBootstrapToken(t, c.admin, other, map[string]string{
		"usage-bootstrap-authentication": "true",
		"auth-extra-groups":              otherGroup,
		"expiration":                     expiration(time.Now().Add(time.Hour)),
	})

	const node = "system:node:e2e-cp131-node"
	nodeSubject := pkix.Name{CommonName: node, Organization: []string{"system:nodes"}}
	kubeletClient := func(name string) *certificateRequest {
		return &certificateRequest{
			name: name, signerName: "kubernetes.io/kube-apiserver-client-kubelet", subject: nodeSubject,
			usages: []string{"digital signature", "key encipherment", "client auth"},
		}
	}

	// The first client certificate of the node, with the token of the joining group.
	first := kubeletClient("e2e-cp131-first")
	start := time.Now()
	createRequestWith(t, c.admin, first, fmt.Sprintf(`-H "Authorization: Bearer %s"`, joining))
	certificate := waitForAutomaticApproval(t, c, first, start)
	if certificate.Subject.CommonName != node {
		t.Fatalf("the certificate of the node is for %q, want %q", certificate.Subject.CommonName, node)
	}

	// The renewal, with the certificate that came out of the first request.
	keyDER, err := x509.MarshalECPrivateKey(first.key.(*ecdsa.PrivateKey))
	if err != nil {
		t.Fatal(err)
	}
	writeFileInPod(t, c.admin, "/tmp/e2e-cp131-node.crt",
		pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: certificate.Raw}))
	writeFileInPod(t, c.admin, "/tmp/e2e-cp131-node.key",
		pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}))
	const asNode = "--cert /tmp/e2e-cp131-node.crt --key /tmp/e2e-cp131-node.key"
	renewal := kubeletClient("e2e-cp131-renewal")
	start = time.Now()
	createRequestWith(t, c.admin, renewal, asNode)
	waitForAutomaticApproval(t, c, renewal, start)

	// A node cannot even ask for the client certificate of another node: the API server refuses the request.
	otherNode := kubeletClient("e2e-cp131-other-node")
	otherNode.subject = pkix.Name{CommonName: "system:node:e2e-cp131-other", Organization: []string{"system:nodes"}}
	if code, body := tryCreateRequestWith(t, c.admin, otherNode, asNode); code != "403" {
		t.Errorf("a node asked for the client certificate of another node, and was answered with %s %s, want 403",
			code, body)
	}

	// Requests that stay without an approval.
	outsideGroup := kubeletClient("e2e-cp131-outside-group")
	notInNodes := kubeletClient("e2e-cp131-not-in-nodes")
	notInNodes.subject = pkix.Name{CommonName: node}
	serving := &certificateRequest{
		name: "e2e-cp131-serving", signerName: "kubernetes.io/kubelet-serving", subject: nodeSubject,
		dnsNames: []string{"e2e-cp131-node"}, usages: []string{"digital signature", "server auth"},
	}
	client := &certificateRequest{
		name: "e2e-cp131-client", signerName: "kubernetes.io/kube-apiserver-client",
		subject: pkix.Name{CommonName: "e2e-cp131-client"}, usages: []string{"digital signature", "client auth"},
	}
	clientOfNode := &certificateRequest{
		name: "e2e-cp131-client-of-node", signerName: "kubernetes.io/kube-apiserver-client", subject: nodeSubject,
		usages: []string{"digital signature", "client auth"},
	}
	createRequestWith(t, c.admin, notInNodes, fmt.Sprintf(`-H "Authorization: Bearer %s"`, joining))
	createRequestWith(t, c.admin, outsideGroup, fmt.Sprintf(`-H "Authorization: Bearer %s"`, other))
	createRequestWith(t, c.admin, serving, asNode)
	createRequestWith(t, c.admin, client, fmt.Sprintf(`-H "Authorization: Bearer %s"`, joining))
	createRequestWith(t, c.admin, clientOfNode, asNode)
	// Created after the renewal, which was approved within moments, so that the approver has looked at them when
	// this has passed.
	time.Sleep(30 * time.Second)
	unapproved := []*certificateRequest{notInNodes, outsideGroup, serving, client, clientOfNode}
	var names []string
	for _, r := range unapproved {
		names = append(names, r.name)
		if conditionType, reason := csrCondition(t, c.admin, r.name); conditionType != "" {
			t.Errorf("the request %s has the condition %s %s, want none", r.name, conditionType, reason)
		}
	}

	// They are approved once someone approves them, as CP-131 says.
	runWorkload(t, c.admin, "kubectl certificate approve "+strings.Join(names, " "))
	for _, r := range unapproved {
		if conditionType, _ := csrCondition(t, c.admin, r.name); conditionType != "Approved" {
			t.Errorf("the request %s is not approved after the test approved it", r.name)
		}
	}
}

// verifyWritesOfTheOperator verifies CP-191: every object of the workload cluster with an entry of the operator in
// metadata.managedFields is an object of the control plane in the workload cluster, an object for joining or an
// add-on object, of kube-proxy and CoreDNS, of Cilium, or of the tunnel, and every object for joining has one. The
// control plane of TestControlPlane, its only caller, has Cilium.
func verifyWritesOfTheOperator(t *testing.T, c controlPlaneClients) {
	t.Helper()
	waitForObjectsForJoining(t, c)
	for _, object := range slices.Concat(addonObjects, ciliumObjects, tunnelObjects) {
		waitForWorkloadObject(t, c.admin, time.Minute, workloadObjectArgs(object)...)
	}
	checkWritesOfTheOperator(t, workloadObjects(t, c.admin))
}

// workloadObject is what the checks of CP-191 and CP-209 read of an object of the workload cluster.
type workloadObject struct {
	APIVersion string `json:"apiVersion"`
	Kind       string `json:"kind"`
	Metadata   struct {
		Namespace     string `json:"namespace"`
		Name          string `json:"name"`
		ManagedFields []struct {
			Manager string `json:"manager"`
		} `json:"managedFields"`
	} `json:"metadata"`
}

// String names an object as objectsForJoining does.
func (o workloadObject) String() string {
	if o.Metadata.Namespace != "" {
		return o.Kind + " " + o.Metadata.Namespace + "/" + o.Metadata.Name
	}
	return o.Kind + " " + o.Metadata.Name
}

// writtenByTheOperator reports whether an object has an entry of the operator in metadata.managedFields.
func (o workloadObject) writtenByTheOperator() bool {
	for _, entry := range o.Metadata.ManagedFields {
		if entry.Manager == joiningFieldManager {
			return true
		}
	}
	return false
}

// workloadObjects lists every object of every kind of the workload cluster that can be listed, with its managed
// fields.
func workloadObjects(t *testing.T, admin clientPod) []workloadObject {
	t.Helper()
	out := runWorkload(t, admin, `for resource in $(kubectl api-resources --verbs=list -o name); do
  kubectl get "${resource}" --all-namespaces --show-managed-fields -o json
done`)
	decoder := json.NewDecoder(strings.NewReader(out))
	var objects []workloadObject
	for decoder.More() {
		var list struct {
			Items []workloadObject `json:"items"`
		}
		if err := decoder.Decode(&list); err != nil {
			t.Fatalf("the objects of the workload cluster cannot be read: %v", err)
		}
		objects = append(objects, list.Items...)
	}
	return objects
}

// checkWritesOfTheOperator checks CP-191 on the objects of the workload cluster: every object with an entry of the
// operator is an object for joining or an add-on object, and every object for joining has one.
func checkWritesOfTheOperator(t *testing.T, objects []workloadObject) {
	t.Helper()
	var managed []string
	for _, object := range objects {
		if object.writtenByTheOperator() {
			managed = append(managed, object.String())
		}
	}
	// An object that the operator writes with no field of its own, such as a ServiceAccount of the add-ons, has no
	// entry of it. Every object for joining has fields for joining, and so an entry.
	allowed := slices.Concat(objectsForJoining, addonObjects, ciliumObjects, tunnelObjects)
	for _, name := range managed {
		if !slices.Contains(allowed, name) {
			t.Errorf("%s has an entry of the operator, and is no object of the control plane in the workload cluster",
				name)
		}
	}
	for _, name := range objectsForJoining {
		if !slices.Contains(managed, name) {
			t.Errorf("the object for joining %s has no entry of the operator", name)
		}
	}
}
