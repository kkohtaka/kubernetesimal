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
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/kkohtaka/kubernetesimal/test/e2e/wait"
)

// The checks of this file verify the requirements of the revision of issue #513 of docs/specs/controlplane about the
// tunnel, as far as a workload cluster without nodes shows them (CP-171 to CP-176): the konnectivity servers next to
// the API server, which accept agents on port 8132, and the connections of the API server into the workload cluster,
// which go through them. TestControlPlane runs them on its control plane.
//
// The workload cluster has no nodes, so no agent of the DaemonSet of CP-173 runs. A stand-in agent takes its place:
// a Pod of the management cluster that runs the agent of the table of the add-ons with a token of the ServiceAccount
// konnectivity-agent, the way the DaemonSet runs it, and names the address of the stand-in kubelet of CP-142. The
// servers of the stand-in's connections are Pods of the management cluster too, which the API server could reach
// without the tunnel. That the connections go through the tunnel is shown by stopping the stand-in agent, after which
// each of them fails. The agents of the DaemonSet on real nodes are verified by the end-to-end test of node pools.

const (
	// konnectivityAgentImage is the image of the agent of the table of the add-ons.
	konnectivityAgentImage = "registry.k8s.io/kas-network-proxy/proxy-agent:v0.37.3"
	// konnectivityPort is the port of the Service of the API server at which the konnectivity servers accept agents.
	konnectivityPort = 8132
	// konnectivityAudience is the audience of the tokens with which agents authenticate.
	konnectivityAudience = "system:konnectivity-server"
	// agentHealthPort is the port at which the agent answers /readyz, its default.
	agentHealthPort = 8093
	// tunnelServerImage is the image of the servers that the API server reaches through the tunnel: agnhost of the
	// end-to-end tests of Kubernetes, which serves HTTP and HTTPS (netexec) and an admission webhook (webhook).
	tunnelServerImage = "registry.k8s.io/e2e-test-images/agnhost:2.68.0"
	// tunnelNamespace is the namespace of the workload cluster of the objects of CP-175.
	tunnelNamespace = "e2e-cp175"
	// tunnelNode is the node of the workload cluster whose kubelet is the stand-in kubelet.
	tunnelNode = "e2e-cp175-node"
	// tunnelAPIGroup is the group of the API that an aggregated API server serves through the tunnel.
	tunnelAPIGroup = "e2e.kubernetesimal.kkohtaka.org"
	// tunnelWithin is the bound of CP-174.
	tunnelWithin = time.Minute
	// notAcceptedFor is how long an agent that the servers do not accept is watched to stay unconnected.
	notAcceptedFor = time.Minute
)

// tunnelObjects are the objects of the tunnel in the workload cluster (CP-172, CP-173), as objectsForJoining names
// the objects for joining.
var tunnelObjects = []string{
	"ClusterRoleBinding kubernetesimal:konnectivity-server",
	"Role kube-system/kubernetesimal:konnectivity-server",
	"RoleBinding kube-system/kubernetesimal:konnectivity-server",
	"ServiceAccount kube-system/konnectivity-agent",
	"Role kube-system/kubernetesimal:konnectivity-agent",
	"RoleBinding kube-system/kubernetesimal:konnectivity-agent",
	"ConfigMap kube-system/konnectivity-agent",
	"DaemonSet kube-system/konnectivity-agent",
}

// applyManagementObject applies an object to the management cluster.
func applyManagementObject(t *testing.T, obj any) {
	t.Helper()
	raw, err := json.Marshal(obj)
	if err != nil {
		t.Fatal(err)
	}
	apply := kubectl("apply", "-f", "-")
	apply.Stdin = strings.NewReader(string(raw))
	mustOutput(t, apply)
}

// startManagementPod creates a Pod of etcdNamespace with a name prefix, a spec, and labels, and waits until it is
// ready, unless wait is false. It returns the name and the address of the Pod. The Pod is deleted when the test ends.
func startManagementPod(t *testing.T, prefix string, spec map[string]any, wait bool) (string, string) {
	t.Helper()
	name := fmt.Sprintf("%s-%d", prefix, time.Now().UnixNano())
	spec["restartPolicy"] = "Never"
	spec["terminationGracePeriodSeconds"] = 0
	spec["enableServiceLinks"] = false
	if _, ok := spec["automountServiceAccountToken"]; !ok {
		spec["automountServiceAccountToken"] = false
	}
	applyManagementObject(t, map[string]any{
		"apiVersion": "v1", "kind": "Pod",
		"metadata": map[string]any{"name": name, "namespace": etcdNamespace},
		"spec":     spec,
	})
	t.Cleanup(func() {
		if t.Failed() {
			log, _ := output(kubectl("-n", etcdNamespace, "logs", name, "--all-containers", "--tail=100"))
			t.Logf("the log of the Pod %s:\n%s", name, log)
		}
		_, _ = output(kubectl("-n", etcdNamespace, "delete", "pod", name, "--wait=false"))
	})
	if !wait {
		return name, ""
	}
	if out, err := output(kubectl("-n", etcdNamespace, "wait", "pod", name, "--for=condition=Ready",
		"--timeout=5m")); err != nil {
		log, _ := output(kubectl("-n", etcdNamespace, "logs", name, "--all-containers", "--tail=-1"))
		t.Fatalf("the Pod %s did not become ready: %v\n%s\n%s", name, err, out, log)
	}
	return name, podAddress(t, name)
}

// podAddress reads the address of a Pod of etcdNamespace.
func podAddress(t *testing.T, name string) string {
	t.Helper()
	address := strings.TrimSpace(mustOutput(t, kubectl("-n", etcdNamespace, "get", "pod", name,
		"-o", "jsonpath={.status.podIP}")))
	if net.ParseIP(address) == nil {
		t.Fatalf("the Pod %s has the address %q", name, address)
	}
	return address
}

// podReady reads whether a Pod of etcdNamespace has the condition Ready True.
func podReady(t *testing.T, name string) bool {
	t.Helper()
	out, err := output(kubectl("-n", etcdNamespace, "get", "pod", name,
		"-o", `jsonpath={.status.conditions[?(@.type=="Ready")].status}`))
	if err != nil {
		t.Fatalf("the Pod %s cannot be read: %v\n%s", name, err, out)
	}
	return strings.TrimSpace(out) == "True"
}

// agentCredentials are what a stand-in agent authenticates with, in a Secret of etcdNamespace: the token that it
// presents to the konnectivity servers, if any, and the kubeconfig with which it counts the servers' Leases.
type agentCredentials struct {
	secret   string
	hasToken bool
}

// createToken requests a token of a ServiceAccount of kube-system of the workload cluster with an audience, or with
// the audience of the API server when audience is empty.
func createToken(t *testing.T, admin clientPod, serviceAccount, audience string) string {
	t.Helper()
	args := fmt.Sprintf("kubectl -n kube-system create token %s --duration=4h", serviceAccount)
	if audience != "" {
		args += " --audience=" + audience
	}
	return strings.TrimSpace(runWorkload(t, admin, args))
}

// createAgentCredentials creates the Secret of the credentials of a stand-in agent: token, when it is not empty, the
// certificate of the cluster authority, and a kubeconfig for the endpoint with a token of konnectivity-agent for the
// API server.
func createAgentCredentials(t *testing.T, c controlPlaneClients, name, token string) agentCredentials {
	t.Helper()
	leaseToken := createToken(t, c.admin, "konnectivity-agent", "")
	kubeconfig := fmt.Sprintf(`apiVersion: v1
kind: Config
clusters:
- name: workload
  cluster:
    server: %s
    certificate-authority: /agent/ca.crt
contexts:
- name: agent
  context:
    cluster: workload
    user: agent
current-context: agent
users:
- name: agent
  user:
    token: %s
`, controlPlaneServer, leaseToken)
	data := map[string]string{
		"ca.crt":     string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: c.clusterCA.Raw})),
		"kubeconfig": kubeconfig,
	}
	if token != "" {
		data["token"] = token
	}
	_, _ = output(kubectl("-n", etcdNamespace, "delete", "secret", name, "--ignore-not-found"))
	applyManagementObject(t, map[string]any{
		"apiVersion": "v1", "kind": "Secret",
		"metadata":   map[string]any{"name": name, "namespace": etcdNamespace},
		"stringData": data,
	})
	t.Cleanup(func() {
		_, _ = output(kubectl("-n", etcdNamespace, "delete", "secret", name, "--ignore-not-found"))
	})
	return agentCredentials{secret: name, hasToken: token != ""}
}

// standInAgent is a stand-in agent that runs.
type standInAgent struct {
	name string
	// readySince is when the test saw the Pod of the agent become ready.
	readySince time.Time
}

// startStandInAgent starts a stand-in agent with credentials, which names the address of the stand-in kubelet as the
// address it serves, and waits until it is ready when wait is true. The agent is ready while it is connected to at
// least one konnectivity server.
func startStandInAgent(t *testing.T, prefix string, credentials agentCredentials, kubelet string,
	wait bool) standInAgent {
	t.Helper()
	args := []string{
		"--logtostderr=true",
		"--proxy-server-host=" + controlPlaneHost,
		fmt.Sprintf("--proxy-server-port=%d", konnectivityPort),
		"--ca-cert=/agent/ca.crt",
		"--agent-identifiers=ipv4=" + kubelet,
		"--count-server-leases",
		"--lease-namespace=kube-system",
		"--kubeconfig=/agent/kubeconfig",
		fmt.Sprintf("--health-server-port=%d", agentHealthPort),
	}
	if credentials.hasToken {
		args = append(args, "--service-account-token-path=/agent/token")
	}
	name, _ := startManagementPod(t, prefix, map[string]any{
		"containers": []map[string]any{{
			"name": "agent", "image": konnectivityAgentImage, "args": args,
			"readinessProbe": map[string]any{
				"httpGet":       map[string]any{"path": "/readyz", "port": agentHealthPort},
				"periodSeconds": 2,
			},
			"volumeMounts": []map[string]any{{"name": "agent", "mountPath": "/agent", "readOnly": true}},
		}},
		"volumes": []map[string]any{{"name": "agent", "secret": map[string]any{"secretName": credentials.secret}}},
	}, wait)
	return standInAgent{name: name, readySince: time.Now()}
}

// stop deletes the Pod of a stand-in agent and waits until it is gone.
func (a standInAgent) stop(t *testing.T) {
	t.Helper()
	mustOutput(t, kubectl("-n", etcdNamespace, "delete", "pod", a.name, "--ignore-not-found", "--timeout=2m"))
}

// startTunnel starts the stand-in agent with a token of the ServiceAccount konnectivity-agent of kube-system with
// the audience of the konnectivity servers. The test cannot go on without it.
func startTunnel(t *testing.T, c controlPlaneClients) standInAgent {
	t.Helper()
	waitForWorkloadObject(t, c.admin, tunnelWithin+10*time.Second, "-n", "kube-system",
		"serviceaccount", "konnectivity-agent")
	waitForWorkloadObject(t, c.admin, tunnelWithin+10*time.Second, "-n", "kube-system",
		"rolebinding", "kubernetesimal:konnectivity-agent")
	credentials := createAgentCredentials(t, c, "cp-stand-in-agent",
		createToken(t, c.admin, "konnectivity-agent", konnectivityAudience))
	return startStandInAgent(t, "cp-stand-in-agent", credentials, c.kubelet, true)
}

// verifyKonnectivityPort verifies the part of CP-171 about the port: every konnectivity server accepts connections
// on port 8132 of the Service under the endpoint name, and presents the certificate of CP-013, which a client that
// trusts only the cluster authority accepts.
func verifyKonnectivityPort(t *testing.T, c controlPlaneClients) {
	t.Helper()
	want := secretCertificate(t, controlPlaneName+"-apiserver-tls")
	targets := map[string]string{"the Service": ""}
	for _, p := range readyAPIServers(t) {
		targets["the replica "+p.Name] = fmt.Sprintf("--resolve %s:%d:%s ", controlPlaneHost, konnectivityPort,
			p.Address)
	}
	for what, resolve := range targets {
		// curl verifies the certificate under the endpoint name with the cluster authority only, and prints the
		// certificate that the server presented. What the server answers after the handshake does not matter.
		out, _ := c.admin.run(fmt.Sprintf(`curl -sS --max-time 10 --cacert /tmp/ca.crt %s-o /dev/null `+
			`-w '%%{ssl_verify_result}\n%%{certs}' https://%s:%d/ 2>/tmp/error; echo; cat /tmp/error`,
			resolve, controlPlaneHost, konnectivityPort))
		verifyResult, rest, _ := strings.Cut(out, "\n")
		if strings.TrimSpace(verifyResult) != "0" {
			t.Errorf("%s does not present a certificate on port %d that the cluster authority verifies under %s: "+
				"%s", what, konnectivityPort, controlPlaneHost, out)
			continue
		}
		var block *pem.Block
		if begin := strings.Index(rest, "-----BEGIN"); begin >= 0 {
			block, _ = pem.Decode([]byte(rest[begin:]))
		}
		if block == nil {
			t.Errorf("%s presented no certificate that curl could print: %s", what, out)
			continue
		}
		presented, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			t.Errorf("the certificate that %s presented cannot be parsed: %v", what, err)
			continue
		}
		if !presented.Equal(want) {
			t.Errorf("%s presented the certificate of %q on port %d, not the one of the Secret %s-apiserver-tls",
				what, presented.Subject, konnectivityPort, controlPlaneName)
		}
	}
}

// verifyAgentAuthentication verifies CP-172: the stand-in agent, with a token of konnectivity-agent and the audience
// of the servers, is connected, and agents with a token of another ServiceAccount, with a token of another audience,
// or without a token, stay unconnected.
func verifyAgentAuthentication(t *testing.T, c controlPlaneClients) {
	t.Helper()
	if !podReady(t, c.agent.name) {
		t.Errorf("the stand-in agent with a token of kube-system/konnectivity-agent and the audience %s is not "+
			"connected", konnectivityAudience)
	}
	var rejected []standInAgent
	for what, token := range map[string]string{
		"another-sa":       createToken(t, c.admin, "default", konnectivityAudience),
		"another-audience": createToken(t, c.admin, "konnectivity-agent", ""),
		"no-token":         "",
	} {
		credentials := createAgentCredentials(t, c, "cp-agent-"+what, token)
		rejected = append(rejected, startStandInAgent(t, "cp-agent-"+what, credentials, c.kubelet, false))
	}
	deadline := time.Now().Add(notAcceptedFor)
	for time.Now().Before(deadline) {
		for _, a := range rejected {
			if podReady(t, a.name) {
				t.Fatalf("the agent %s is connected to a konnectivity server", a.name)
			}
		}
		time.Sleep(2 * time.Second)
	}
	for _, a := range rejected {
		log, _ := output(kubectl("-n", etcdNamespace, "logs", a.name, "--tail=5"))
		t.Logf("the last lines of the log of the agent %s, which was not accepted:\n%s", a.name, log)
		a.stop(t)
	}
}

// kubeletLogsCommand is a request through a replica of the API server for the logs of the Pod of the workload cluster
// on the node of the stand-in kubelet. The stand-in answers with a page that holds the client certificate of the API
// server.
func kubeletLogsCommand(label string, p componentPod, namespace, pod string) string {
	return httpCommand(label, "--cacert /tmp/ca.crt --cert /tmp/admin.crt --key /tmp/admin.key "+resolveTo(p),
		fmt.Sprintf("${SERVER}/api/v1/namespaces/%s/pods/%s/log", namespace, pod))
}

// reachesKubelet reads whether the answer of a kubeletLogsCommand comes from the stand-in kubelet.
func reachesKubelet(code, body string) bool {
	return code == "200" && strings.Contains(body, "BEGIN CERTIFICATE")
}

// readyAPIServerPods returns the Pods of the API server that are ready and not being deleted.
func readyAPIServerPods(t *testing.T) []componentPod {
	t.Helper()
	var ready []componentPod
	for _, p := range componentPods(t, "apiserver") {
		if p.Ready && !p.Deleting && p.Address != "" {
			ready = append(ready, p)
		}
	}
	return ready
}

// restartsOf reads the number of restarts of every container of a Pod of etcdNamespace, by name.
func restartsOf(t *testing.T, pod string) string {
	t.Helper()
	return strings.TrimSpace(mustOutput(t, kubectl("-n", etcdNamespace, "get", "pod", pod, "-o",
		`jsonpath={range .status.containerStatuses[*]}{.name}={.restartCount} {end}`)))
}

// waitThroughEveryReplica waits until a request through every replica of pods for the logs of a Pod on the node of
// the stand-in kubelet reaches the stand-in, and fails the test unless that happens within tunnelWithin after since.
func waitThroughEveryReplica(t *testing.T, c controlPlaneClients, pods []componentPod, namespace, pod string,
	since time.Time) {
	t.Helper()
	wait.Poll{What: "every replica to reach the stand-in kubelet through the stand-in agent", Within: tunnelWithin,
		Every: 2 * time.Second, Since: since}.Until(t, func() (bool, string) {
		var script strings.Builder
		script.WriteString("SERVER=$(cat /tmp/server)\n")
		for i, p := range pods {
			script.WriteString(kubeletLogsCommand(fmt.Sprintf("LOGS-%d", i), p, namespace, pod))
		}
		out := c.admin.mustRun(t, script.String())
		var unreached []string
		for i, p := range pods {
			if code, body := httpResponseOf(t, out, fmt.Sprintf("LOGS-%d", i)); !reachesKubelet(code, body) {
				unreached = append(unreached, fmt.Sprintf("%s: %s %s", p.Name, code, body))
			}
		}
		return len(unreached) == 0, "these replicas did not reach it:\n" + strings.Join(unreached, "\n")
	})
}

// createKubeletNode creates a node of the workload cluster whose internal address and kubelet port are those of the
// stand-in kubelet, and a Pod on it that tolerates every taint, so that it stays on the node without a kubelet.
func createKubeletNode(t *testing.T, c controlPlaneClients, node, namespace, pod string) {
	t.Helper()
	applyWorkloadObject(t, c.admin, map[string]any{
		"apiVersion": "v1", "kind": "Node", "metadata": map[string]string{"name": node},
	})
	status, err := json.Marshal(map[string]any{"status": map[string]any{
		"addresses":       []map[string]string{{"type": "InternalIP", "address": c.kubelet}},
		"daemonEndpoints": map[string]any{"kubeletEndpoint": map[string]int{"Port": standInKubeletPort}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	runWorkload(t, c.admin, fmt.Sprintf("kubectl patch node %s --subresource=status --type=merge -p '%s'",
		node, status))
	if _, exists := workloadCreationTime(t, c.admin, "namespace", namespace); !exists {
		runWorkload(t, c.admin, "kubectl create namespace "+namespace)
	}
	waitForWorkloadObject(t, c.admin, controlPlaneWithin+10*time.Second, "-n", namespace, "serviceaccount default")
	applyWorkloadObject(t, c.admin, map[string]any{
		"apiVersion": "v1", "kind": "Pod",
		"metadata": map[string]string{"name": pod, "namespace": namespace},
		"spec": map[string]any{
			"nodeName":    node,
			"tolerations": []map[string]string{{"operator": "Exists"}},
			"containers":  []map[string]string{{"name": "workload", "image": controlPlaneWorkloadImage}},
		},
	})
}

// setControlPlaneReplicas sets spec.replicas of the ControlPlane object of the test.
func setControlPlaneReplicas(t *testing.T, replicas int) {
	t.Helper()
	mustOutput(t, kubectl("-n", etcdNamespace, "patch", "controlplane", controlPlaneName, "--type=merge",
		"-p", fmt.Sprintf(`{"spec": {"replicas": %d}}`, replicas)))
}

// waitForReadyAPIServers waits until exactly n Pods of the API server are ready and none is being deleted, and
// returns them.
func waitForReadyAPIServers(t *testing.T, n int, timeout time.Duration) []componentPod {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		all := componentPods(t, "apiserver")
		ready := readyAPIServerPods(t)
		if len(ready) == n && len(all) == n {
			return ready
		}
		if time.Now().After(deadline) {
			t.Fatalf("the API server has the Pods %+v, want %d ready ones", all, n)
		}
		time.Sleep(2 * time.Second)
	}
}

// verifyServerCount verifies CP-174 with the stand-in agent: within one minute after it became ready, it is connected
// to the konnectivity server of every ready replica, and within one minute after a new replica becomes ready, when
// spec.replicas goes from two to three, it is connected to that one too, without a replica of the API server being
// restarted. A replica is connected when a request through it reaches the stand-in kubelet, which it can only
// through an agent.
func verifyServerCount(t *testing.T, c controlPlaneClients) {
	t.Helper()
	const node, namespace, pod = tunnelNode + "-count", tunnelNamespace + "-count", "bound"
	createKubeletNode(t, c, node, namespace, pod)

	t.Log("the stand-in agent is connected to every ready replica within one minute after it became ready")
	before := readyAPIServerPods(t)
	waitThroughEveryReplica(t, c, before, namespace, pod, c.agent.readySince)
	restarts := map[string]string{}
	for _, p := range before {
		restarts[p.Name] = restartsOf(t, p.Name)
	}

	t.Log("spec.replicas becomes three")
	setControlPlaneReplicas(t, controlPlaneReplicas+1)
	t.Cleanup(func() {
		setControlPlaneReplicas(t, controlPlaneReplicas)
		waitForReadyAPIServers(t, controlPlaneReplicas, controlPlaneReplaceTimeout)
		waitUntilAvailable(t, controlPlaneReplaceTimeout)
	})
	after := waitForReadyAPIServers(t, controlPlaneReplicas+1, controlPlaneReplaceTimeout)
	readySince := time.Now()
	waitThroughEveryReplica(t, c, after, namespace, pod, readySince)

	t.Log("no replica that was ready was restarted")
	names := map[string]bool{}
	for _, p := range after {
		names[p.Name] = true
	}
	for _, p := range before {
		if !names[p.Name] {
			t.Errorf("the replica %s of the API server was replaced when spec.replicas changed", p.Name)
			continue
		}
		if now := restartsOf(t, p.Name); now != restarts[p.Name] {
			t.Errorf("the containers of the replica %s were restarted when spec.replicas changed: %s, then %s",
				p.Name, restarts[p.Name], now)
		}
	}
	if !podReady(t, c.agent.name) {
		t.Error("the stand-in agent is not connected")
	}
}

// tunnelCertificate creates an authority and a serving certificate of it for names, and returns the certificate of
// the authority in PEM, and the serving certificate and its key in PEM.
func tunnelCertificate(t *testing.T, names ...string) (string, string, string) {
	t.Helper()
	newKey := func() *ecdsa.PrivateKey {
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		return key
	}
	caKey, servingKey := newKey(), newKey()
	caTemplate := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "e2e-tunnel-ca"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
		IsCA:                  true,
		BasicConstraintsValid: true,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTemplate, caTemplate, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	ca, err := x509.ParseCertificate(caDER)
	if err != nil {
		t.Fatal(err)
	}
	servingDER, err := x509.CreateCertificate(rand.Reader, &x509.Certificate{
		SerialNumber: big.NewInt(2),
		Subject:      pkix.Name{CommonName: names[0]},
		DNSNames:     names,
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}, ca, &servingKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalECPrivateKey(servingKey)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER})),
		string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: servingDER})),
		string(pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}))
}

// tunnelRequest is a request through a replica of the API server that goes into the workload cluster, and how to
// tell from the answer that it got there.
type tunnelRequest struct {
	what    string
	options string
	path    string
	reached func(code, body string) bool
}

// startTunnelServers starts the servers of verifyTunnel in Pods of the management cluster: an HTTP server, a
// validating webhook, and an aggregated API server, the last two with a certificate for the names of the Services
// webhookService and apiService of tunnelNamespace. It returns the certificate of the authority that signed it, and
// the addresses of the three Pods.
//
// The webhook and the aggregated API server are reached through Services of the type ClusterIP without a selector,
// whose EndpointSlices name the address of their Pod (tunnelEndpointSlice). Nothing answers the address of such a
// Service in spec.network.serviceCIDR, since the workload cluster has no node and so no kube-proxy, so a request that
// reaches them connected to the address of the endpoint (CP-176), which only the agent can open a connection to. The
// API server verifies their certificates under the names of those Services.
func startTunnelServers(t *testing.T, webhookService, apiService string) (caPEM, httpAddress, webhookAddress,
	apiAddress string) {
	t.Helper()
	authority, certificatePEM, keyPEM := tunnelCertificate(t, webhookService+"."+tunnelNamespace+".svc",
		apiService+"."+tunnelNamespace+".svc")
	const servingCertificates = "cp-tunnel-serving"
	applyManagementObject(t, map[string]any{
		"apiVersion": "v1", "kind": "Secret", "type": "kubernetes.io/tls",
		"metadata":   map[string]any{"name": servingCertificates, "namespace": etcdNamespace},
		"stringData": map[string]string{"tls.crt": certificatePEM, "tls.key": keyPEM},
	})
	t.Cleanup(func() {
		_, _ = output(kubectl("-n", etcdNamespace, "delete", "secret", servingCertificates, "--ignore-not-found"))
	})
	serving := []map[string]any{{"name": "serving", "secret": map[string]any{"secretName": servingCertificates}}}
	servingMount := []map[string]any{{"name": "serving", "mountPath": "/serving", "readOnly": true}}
	_, httpAddress = startManagementPod(t, "cp-tunnel-http", map[string]any{
		"containers": []map[string]any{{
			"name": "http", "image": tunnelServerImage, "args": []string{"netexec", "--http-port=8080", "--udp-port=-1"},
			"readinessProbe": map[string]any{"tcpSocket": map[string]any{"port": 8080}, "periodSeconds": 2},
		}},
	}, true)
	_, webhookAddress = startManagementPod(t, "cp-tunnel-webhook", map[string]any{
		"containers": []map[string]any{{
			"name": "webhook", "image": tunnelServerImage,
			"args": []string{"webhook", "--port=8443", "--tls-cert-file=/serving/tls.crt",
				"--tls-private-key-file=/serving/tls.key"},
			"readinessProbe": map[string]any{"tcpSocket": map[string]any{"port": 8443}, "periodSeconds": 2},
			"volumeMounts":   servingMount,
		}},
		"volumes": serving,
	}, true)
	_, apiAddress = startManagementPod(t, "cp-tunnel-api", map[string]any{
		"containers": []map[string]any{{
			"name": "api", "image": tunnelServerImage,
			"args": []string{"netexec", "--http-port=8443", "--udp-port=-1", "--tls-cert-file=/serving/tls.crt",
				"--tls-private-key-file=/serving/tls.key"},
			"readinessProbe": map[string]any{"tcpSocket": map[string]any{"port": 8443}, "periodSeconds": 2},
			"volumeMounts":   servingMount,
		}},
		"volumes": serving,
	}, true)

	return authority, httpAddress, webhookAddress, apiAddress
}

// tunnelServicePort is the name of the port of the Services of the webhook and of the aggregated API server of
// verifyTunnel, and of the port of their EndpointSlices, which the API server matches by name.
const tunnelServicePort = "https"

// tunnelService is the Service name of tunnelNamespace of the type serviceType, without a selector, whose port
// tunnelServicePort is 8443.
func tunnelService(name, serviceType string) map[string]any {
	return map[string]any{
		"apiVersion": "v1", "kind": "Service",
		"metadata": map[string]string{"name": name, "namespace": tunnelNamespace},
		"spec": map[string]any{
			"type":  serviceType,
			"ports": []map[string]any{{"name": tunnelServicePort, "port": 8443, "targetPort": 8443}},
		},
	}
}

// tunnelEndpointSlice is the EndpointSlice of the Service name of tunnelNamespace, which has no selector: one endpoint
// at address on port 8443, marked as ready or not.
func tunnelEndpointSlice(name, address string, ready bool) map[string]any {
	return map[string]any{
		"apiVersion": "discovery.k8s.io/v1", "kind": "EndpointSlice",
		"metadata": map[string]any{
			"name": name, "namespace": tunnelNamespace,
			"labels": map[string]string{"kubernetes.io/service-name": name},
		},
		"addressType": "IPv4",
		"endpoints": []map[string]any{{
			"addresses": []string{address}, "conditions": map[string]bool{"ready": ready},
		}},
		"ports": []map[string]any{{"name": tunnelServicePort, "port": 8443, "protocol": "TCP"}},
	}
}

// waitForTunnelRequests asks every replica for each of requests until each request through each replica reaches its
// server when reached is true, or none does when it is false, and fails the test with failure and the requests that
// answered otherwise when that does not happen within within.
func waitForTunnelRequests(t *testing.T, ask func() map[string]map[string][2]string, requests []tunnelRequest,
	reached bool, within time.Duration, failure string) {
	t.Helper()
	what := "each request through each replica to reach its server"
	if !reached {
		what = "no request through any replica to reach its server"
	}
	wait.Poll{What: what, Within: within, Every: 5 * time.Second}.Until(t, func() (bool, string) {
		var otherwise []string
		for name, answers := range ask() {
			for _, r := range requests {
				if a := answers[r.what]; r.reached(a[0], a[1]) != reached {
					otherwise = append(otherwise, fmt.Sprintf("%s through %s: %s %s", r.what, name, a[0], a[1]))
				}
			}
		}
		return len(otherwise) == 0, failure + ":\n" + strings.Join(otherwise, "\n")
	})
}

// verifyTunnel verifies CP-175, CP-176, and the part of CP-171 about the connections with the stand-in agent: through
// every replica, the API server reaches the stand-in kubelet, a Pod for pods/proxy, a Service for services/proxy, a
// validating webhook, and an aggregated API server, each of which is a Pod of the management cluster. The webhook and
// the aggregated API server are reached at the address of the endpoint of their Services, and not while that endpoint
// is not ready, when the APIService is not Available either; their Services have no selector and the types ClusterIP,
// NodePort, and LoadBalancer in turn. Once the stand-in agent is stopped, each of these requests fails, so they went through the tunnel.
func verifyTunnel(t *testing.T, c controlPlaneClients) {
	t.Helper()
	createKubeletNode(t, c, tunnelNode, tunnelNamespace, "bound")
	webhookService, apiService := tunnelNamespace+"-webhook", tunnelNamespace+"-api"
	caPEM, httpAddress, webhookAddress, apiAddress := startTunnelServers(t, webhookService, apiService)

	// The objects of the workload cluster that lead to them. The webhook and the aggregated API server are reached
	// through Services without a selector whose EndpointSlices name the address of their Pod, as startTunnelServers
	// says.
	const deniedNamespace = tunnelNamespace + "-denied"
	t.Cleanup(func() {
		_, _ = c.admin.run("kubectl delete validatingwebhookconfiguration " + tunnelNamespace + " --ignore-not-found; " +
			"kubectl delete apiservice v1." + tunnelAPIGroup + " --ignore-not-found; " +
			"kubectl delete namespace " + deniedNamespace + " --ignore-not-found --wait=false")
	})
	runWorkload(t, c.admin, "kubectl create namespace "+deniedNamespace+" && kubectl label namespace "+
		deniedNamespace+" "+tunnelNamespace+"=webhook")
	applyWorkloadObject(t, c.admin, map[string]any{
		"apiVersion": "v1", "kind": "Pod",
		"metadata": map[string]string{"name": "proxied", "namespace": tunnelNamespace},
		"spec": map[string]any{
			"nodeName":    tunnelNode,
			"tolerations": []map[string]string{{"operator": "Exists"}},
			"containers": []map[string]any{{
				"name": "http", "image": tunnelServerImage, "ports": []map[string]int{{"containerPort": 8080}},
			}},
		},
	})
	podStatus, err := json.Marshal(map[string]any{"status": map[string]any{
		"phase": "Running", "podIP": httpAddress, "podIPs": []map[string]string{{"ip": httpAddress}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	runWorkload(t, c.admin, fmt.Sprintf("kubectl -n %s patch pod proxied --subresource=status --type=merge -p '%s'",
		tunnelNamespace, podStatus))
	// The API server proxies a Service only to an endpoint that names, in targetRef, a Pod with that address.
	proxiedPod := map[string]string{"kind": "Pod", "name": "proxied", "namespace": tunnelNamespace}
	applyWorkloadObject(t, c.admin, map[string]any{
		"apiVersion": "v1", "kind": "Service",
		"metadata": map[string]string{"name": "proxied", "namespace": tunnelNamespace},
		"spec":     map[string]any{"ports": []map[string]any{{"name": "http", "port": 8080}}},
	})
	applyWorkloadObject(t, c.admin, map[string]any{
		"apiVersion": "v1", "kind": "Endpoints",
		"metadata": map[string]string{"name": "proxied", "namespace": tunnelNamespace},
		"subsets": []map[string]any{{
			"addresses": []map[string]any{{"ip": httpAddress, "targetRef": proxiedPod}},
			"ports":     []map[string]any{{"name": "http", "port": 8080}},
		}},
	})
	applyWorkloadObject(t, c.admin, map[string]any{
		"apiVersion": "discovery.k8s.io/v1", "kind": "EndpointSlice",
		"metadata": map[string]any{
			"name": "proxied", "namespace": tunnelNamespace,
			"labels": map[string]string{"kubernetes.io/service-name": "proxied"},
		},
		"addressType": "IPv4",
		"endpoints": []map[string]any{{
			"addresses": []string{httpAddress}, "conditions": map[string]bool{"ready": true},
			"targetRef": proxiedPod,
		}},
		"ports": []map[string]any{{"name": "http", "port": 8080, "protocol": "TCP"}},
	})
	endpoints := map[string]string{webhookService: webhookAddress, apiService: apiAddress}
	for name, address := range endpoints {
		applyWorkloadObject(t, c.admin, tunnelService(name, "ClusterIP"))
		applyWorkloadObject(t, c.admin, tunnelEndpointSlice(name, address, true))
	}
	caBundle := []byte(caPEM)
	applyWorkloadObject(t, c.admin, map[string]any{
		"apiVersion": "admissionregistration.k8s.io/v1", "kind": "ValidatingWebhookConfiguration",
		"metadata": map[string]string{"name": tunnelNamespace},
		"webhooks": []map[string]any{{
			"name": "deny." + tunnelAPIGroup,
			"clientConfig": map[string]any{
				"service": map[string]any{
					"namespace": tunnelNamespace, "name": webhookService, "path": "/always-deny", "port": 8443,
				},
				"caBundle": caBundle,
			},
			"rules": []map[string]any{{
				"operations": []string{"CREATE"}, "apiGroups": []string{""}, "apiVersions": []string{"v1"},
				"resources": []string{"configmaps"},
			}},
			"namespaceSelector":       map[string]any{"matchLabels": map[string]string{tunnelNamespace: "webhook"}},
			"failurePolicy":           "Fail",
			"sideEffects":             "None",
			"admissionReviewVersions": []string{"v1"},
			"timeoutSeconds":          10,
		}},
	})
	applyWorkloadObject(t, c.admin, map[string]any{
		"apiVersion": "apiregistration.k8s.io/v1", "kind": "APIService",
		"metadata": map[string]string{"name": "v1." + tunnelAPIGroup},
		"spec": map[string]any{
			"group": tunnelAPIGroup, "version": "v1", "groupPriorityMinimum": 1000, "versionPriority": 15,
			"service":  map[string]any{"namespace": tunnelNamespace, "name": apiService, "port": 8443},
			"caBundle": caBundle,
		},
	})

	admin := "--cacert /tmp/ca.crt --cert /tmp/admin.crt --key /tmp/admin.key "
	requests := []tunnelRequest{
		{
			what: "the logs of a Pod on the node of the stand-in kubelet", options: admin,
			path:    fmt.Sprintf("/api/v1/namespaces/%s/pods/bound/log", tunnelNamespace),
			reached: reachesKubelet,
		},
		{
			what: "pods/proxy to a Pod", options: admin,
			path: fmt.Sprintf("/api/v1/namespaces/%s/pods/proxied:8080/proxy/hostname", tunnelNamespace),
			reached: func(code, body string) bool {
				return code == "200" && strings.HasPrefix(body, "cp-tunnel-http-")
			},
		},
		{
			what: "services/proxy to a Service", options: admin,
			path: fmt.Sprintf("/api/v1/namespaces/%s/services/proxied:http/proxy/hostname", tunnelNamespace),
			reached: func(code, body string) bool {
				return code == "200" && strings.HasPrefix(body, "cp-tunnel-http-")
			},
		},
		{
			what: "a validating webhook that denies",
			options: admin + `-X POST -H 'Content-Type: application/json' --data '{"apiVersion": "v1", ` +
				`"kind": "ConfigMap", "metadata": {"generateName": "denied-"}}' `,
			path: fmt.Sprintf("/api/v1/namespaces/%s/configmaps", deniedNamespace),
			reached: func(code, body string) bool {
				return code == "400" && strings.Contains(body, `admission webhook \"deny.`+tunnelAPIGroup+
					`\" denied the request`)
			},
		},
		{
			what: "an aggregated API server", options: admin,
			path: "/apis/" + tunnelAPIGroup + "/v1",
			reached: func(code, body string) bool {
				return code == "200" && strings.HasPrefix(body, "NOW:")
			},
		},
	}

	pods := readyAPIServers(t)
	ask := func() map[string]map[string][2]string {
		var script strings.Builder
		script.WriteString("SERVER=$(cat /tmp/server)\n")
		for i, p := range pods {
			for j, r := range requests {
				script.WriteString(httpCommand(fmt.Sprintf("R-%d-%d", i, j), r.options+resolveTo(p), "${SERVER}"+r.path))
			}
		}
		out := c.admin.mustRun(t, script.String())
		answers := map[string]map[string][2]string{}
		for i, p := range pods {
			answers[p.Name] = map[string][2]string{}
			for j, r := range requests {
				code, body := httpResponseOf(t, out, fmt.Sprintf("R-%d-%d", i, j))
				answers[p.Name][r.what] = [2]string{code, body}
			}
		}
		return answers
	}

	t.Log("every replica reaches each server through the stand-in agent")
	waitForTunnelRequests(t, ask, requests, true, 2*tunnelWithin,
		"these requests did not reach their servers through the tunnel")

	t.Log("while the endpoints of the webhook and of the aggregated API server are not ready, calls to them fail")
	for name, address := range endpoints {
		applyWorkloadObject(t, c.admin, tunnelEndpointSlice(name, address, false))
	}
	withoutEndpoint := []tunnelRequest{
		{
			what: "a validating webhook that denies", options: requests[3].options, path: requests[3].path,
			reached: func(code, body string) bool {
				return code == "500" && strings.Contains(body, "no endpoints available for service")
			},
		},
		{
			what: "an aggregated API server", options: requests[4].options, path: requests[4].path,
			reached: func(code, _ string) bool { return code == "503" },
		},
	}
	waitForTunnelRequests(t, ask, withoutEndpoint, true, tunnelWithin,
		"these requests did not fail as CP-176 says while the endpoint of their Service was not ready")
	available := func() string {
		return strings.TrimSpace(runWorkload(t, c.admin, "kubectl get apiservice v1."+tunnelAPIGroup+
			` -o jsonpath='{.status.conditions[?(@.type=="Available")].status}'`))
	}
	wait.Poll{What: "the APIService to have the condition Available False while the endpoint of its Service is " +
		"not ready", Within: tunnelWithin, Every: time.Second}.Until(t, func() (bool, string) {
		status := available()
		return status == "False", fmt.Sprintf("condition Available %q", status)
	})
	for name, address := range endpoints {
		applyWorkloadObject(t, c.admin, tunnelEndpointSlice(name, address, true))
	}
	waitForTunnelRequests(t, ask, requests, true, tunnelWithin,
		"these requests did not reach their servers again once the endpoint of their Service was ready")

	for _, serviceType := range []string{"NodePort", "LoadBalancer"} {
		t.Logf("the webhook and the aggregated API server are reached through Services of the type %s", serviceType)
		for name := range endpoints {
			applyWorkloadObject(t, c.admin, tunnelService(name, serviceType))
		}
		waitForTunnelRequests(t, ask, requests, true, tunnelWithin, "these requests did not reach their servers "+
			"through Services of the type "+serviceType)
	}

	t.Log("once the stand-in agent is stopped, each request fails")
	c.agent.stop(t)
	waitForTunnelRequests(t, ask, requests, false, tunnelWithin,
		"these requests still reached their servers without an agent, so they did not go through the tunnel")
}
