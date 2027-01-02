//go:build e2e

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

// The tests of this file verify the specification in docs/specs/controlplane end to end: a real control plane on a
// real etcd cluster of three members, reached from Pods of the management cluster. They need the operator, which
// TestInstall installs, and the boot image in etcdNamespace, which hack/e2e/image.sh imports.
package e2e

import (
	"bytes"
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"net/netip"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/kkohtaka/kubernetesimal/test/e2e/wait"
)

const (
	// controlPlaneName is the name of the ControlPlane object of the test.
	controlPlaneName = "cp"
	// controlPlaneEtcd is the name of the Etcd object that the control plane keeps its state in.
	controlPlaneEtcd = "cp-etcd"
	// controlPlaneEtcdVersion is the etcd version of that Etcd object. Kubernetes v1.37.0 supports it, while the
	// default of spec.version is older than what Kubernetes supports: see the plan of docs/specs/controlplane.
	controlPlaneEtcdVersion = "3.7.5"
	// controlPlaneEtcdOtherVersion is the version that the test changes that Etcd object to while the client of
	// ETCD-210 runs, which replaces every member.
	controlPlaneEtcdOtherVersion = "3.7.4"
	// controlPlaneEtcdReplicas is the number of members of that etcd cluster (decision D12 of the plan).
	controlPlaneEtcdReplicas = 3
	// controlPlaneVersion is spec.version of the ControlPlane object, the Kubernetes version that the operator is
	// tested with.
	controlPlaneVersion = "v1.37.0"
	// controlPlaneReplicas is spec.replicas of the ControlPlane object (decision D9 of the plan).
	controlPlaneReplicas = 2
	// controlPlaneServiceCIDR is spec.network.serviceCIDR of the ControlPlane object. It does not overlap with the
	// Services (10.96.0.0/12), the Pods (192.168.0.0/16), or the nodes of the kind cluster of the tests.
	controlPlaneServiceCIDR = "10.128.0.0/16"
	// controlPlanePodCIDR is spec.network.podCIDR of the ControlPlane object. It overlaps neither controlPlaneServiceCIDR nor the Services, the Pods, or the nodes of the kind
	// cluster of the tests.
	controlPlanePodCIDR = "10.244.0.0/16"
	// controlPlaneServiceAddress is the first address of controlPlaneServiceCIDR after the network address.
	controlPlaneServiceAddress = "10.128.0.1"
	// controlPlaneWorkloadImage is the image of a Pod of the workload cluster. The workload cluster has no nodes, so
	// it is never pulled.
	controlPlaneWorkloadImage = "registry.k8s.io/pause:3.10"

	// controlPlaneAvailableTimeout is how long the control plane may take to become available once its etcd cluster
	// has settled. Issue #438 measured less than half a minute on a hosted runner, with the images not yet pulled.
	controlPlaneAvailableTimeout = 10 * time.Minute
	// controlPlaneReplaceTimeout is how long replacing every Pod of the control plane may take.
	controlPlaneReplaceTimeout = 5 * time.Minute
	// controlPlaneWithin is the time within which CP-040 and CP-041 say that something happens.
	controlPlaneWithin = time.Minute

	// The labels of the Pods of a control plane. The specification does not name them, since the objects that run
	// the components are not an interface; the test uses them only to find the Pods.
	controlPlaneInstanceLabel  = "app.kubernetes.io/instance"
	controlPlaneComponentLabel = "app.kubernetes.io/component"
)

// controlPlaneComponents are the values of controlPlaneComponentLabel of the three components.
var controlPlaneComponents = []string{"apiserver", "controller-manager", "scheduler"}

// controlPlaneHost is the endpoint name, <name>-apiserver.<namespace>.svc.
var controlPlaneHost = fmt.Sprintf("%s-apiserver.%s.svc", controlPlaneName, etcdNamespace)

// controlPlaneServer is the URL of the endpoint.
var controlPlaneServer = fmt.Sprintf("https://%s:6443", controlPlaneHost)

// controlPlaneStatus is what the test reads from the status of a ControlPlane object.
type controlPlaneStatus struct {
	ReadyReplicas int    `json:"readyReplicas"`
	Version       string `json:"version"`
	Conditions    []struct {
		Type               string    `json:"type"`
		Status             string    `json:"status"`
		Reason             string    `json:"reason"`
		Message            string    `json:"message"`
		LastTransitionTime time.Time `json:"lastTransitionTime"`
	} `json:"conditions"`
}

// condition returns the status of a condition and its reason, or empty strings when there is no such condition.
func (s controlPlaneStatus) condition(conditionType string) (string, string) {
	for _, c := range s.Conditions {
		if c.Type == conditionType {
			return c.Status, c.Reason
		}
	}
	return "", ""
}

// available returns the status of the condition Available, its reason, and when it last changed.
func (s controlPlaneStatus) available() (string, string, time.Time) {
	for _, c := range s.Conditions {
		if c.Type == "Available" {
			return c.Status, c.Reason, c.LastTransitionTime
		}
	}
	return "", "", time.Time{}
}

// subnetPattern finds podSubnet and serviceSubnet in the ClusterConfiguration of kubeadm.
var subnetPattern = regexp.MustCompile(`(?m)^\s*(podSubnet|serviceSubnet):\s*(\S+)\s*$`)

// checkManagementRanges fails the test when controlPlaneServiceCIDR or controlPlanePodCIDR overlaps the Pods, the
// Services, or the nodes of the kind cluster of the tests, which the specification of control planes requires of
// its environment.
func checkManagementRanges(t *testing.T) {
	t.Helper()
	var management []netip.Prefix
	configuration := mustOutput(t, kubectl("-n", "kube-system", "get", "configmap", "kubeadm-config",
		"-o", "jsonpath={.data.ClusterConfiguration}"))
	for _, match := range subnetPattern.FindAllStringSubmatch(configuration, -1) {
		for _, subnet := range strings.Split(match[2], ",") {
			prefix, err := netip.ParsePrefix(strings.Trim(subnet, `"'`))
			if err != nil {
				t.Fatalf("the %s %q of the kind cluster is not a network: %v", match[1], subnet, err)
			}
			management = append(management, prefix)
		}
	}
	if len(management) < 2 {
		t.Fatalf("the ranges of the Pods and the Services of the kind cluster cannot be read:\n%s", configuration)
	}
	addresses := mustOutput(t, kubectl("get", "nodes",
		"-o", `jsonpath={range .items[*].status.addresses[?(@.type=="InternalIP")]}{.address}{"\n"}{end}`))
	for _, address := range strings.Fields(addresses) {
		ip, err := netip.ParseAddr(address)
		if err != nil {
			t.Fatalf("the node address %q of the kind cluster is not an address: %v", address, err)
		}
		management = append(management, netip.PrefixFrom(ip, ip.BitLen()))
	}
	for _, own := range []string{controlPlaneServiceCIDR, controlPlanePodCIDR} {
		prefix := netip.MustParsePrefix(own)
		for _, other := range management {
			if prefix.Overlaps(other) {
				t.Fatalf("the range %s of the ControlPlane object overlaps %s of the kind cluster", prefix, other)
			}
		}
	}
}

// createControlPlaneAt creates the ControlPlane object of the test on the Etcd object controlPlaneEtcd, with the
// network plugin plugin and spec.version version.
func createControlPlaneAt(t *testing.T, plugin, version string) {
	t.Helper()
	object := fmt.Sprintf(`{"apiVersion": "kubernetesimal.kkohtaka.org/v1alpha1", "kind": "ControlPlane",
		"metadata": {"name": %q, "namespace": %q},
		"spec": {"version": %q, "replicas": %d, "etcdRef": {"name": %q},
		"network": {"serviceCIDR": %q, "podCIDR": %q, "plugin": %q}}}`,
		controlPlaneName, etcdNamespace, version, controlPlaneReplicas, controlPlaneEtcd,
		controlPlaneServiceCIDR, controlPlanePodCIDR, plugin)
	apply := kubectl("apply", "-f", "-")
	apply.Stdin = strings.NewReader(object)
	mustOutput(t, apply)
}

// readControlPlaneStatus reads the status of the ControlPlane object of the test.
func readControlPlaneStatus(t *testing.T) controlPlaneStatus {
	t.Helper()
	var status controlPlaneStatus
	raw := mustOutput(t, kubectl("-n", etcdNamespace, "get", "controlplane", controlPlaneName,
		"-o", "jsonpath={.status}"))
	if strings.TrimSpace(raw) == "" {
		return status
	}
	if err := json.Unmarshal([]byte(raw), &status); err != nil {
		t.Fatalf("the status of the ControlPlane object %s cannot be read: %v\n%s", controlPlaneName, err, raw)
	}
	return status
}

// waitUntilAvailable waits until the ControlPlane object of the test has the condition Available True and all its
// replicas are ready, and returns its status.
func waitUntilAvailable(t *testing.T, timeout time.Duration) controlPlaneStatus {
	t.Helper()
	var status controlPlaneStatus
	var state string
	wait.Poll{What: fmt.Sprintf("the ControlPlane object %s to become available", controlPlaneName),
		Within: timeout, Every: 5 * time.Second}.Until(t, func() (bool, string) {
		status = readControlPlaneStatus(t)
		available, reason, _ := status.available()
		state = fmt.Sprintf("condition Available %q (%s), %d ready replicas, version %q",
			available, reason, status.ReadyReplicas, status.Version)
		return available == "True" && status.ReadyReplicas == controlPlaneReplicas, state
	})
	t.Logf("the ControlPlane object %s is available: %s", controlPlaneName, state)
	return status
}

// componentPod is a Pod of the management cluster that runs a replica of a component of the control plane.
type componentPod struct {
	Name      string
	Component string
	Address   string
	Running   bool
	Ready     bool
	Deleting  bool
}

// componentPods lists the Pods of the component of the control plane of the test, or of all its components when
// component is empty.
func componentPods(t *testing.T, component string) []componentPod {
	t.Helper()
	return componentPodsOf(t, controlPlaneName, component)
}

// componentPodsOf lists the Pods of the component of the control plane of the ControlPlane object controlPlane of
// etcdNamespace, or of all its components when component is empty.
func componentPodsOf(t *testing.T, controlPlane, component string) []componentPod {
	t.Helper()
	selector := controlPlaneInstanceLabel + "=" + controlPlane
	if component != "" {
		selector += "," + controlPlaneComponentLabel + "=" + component
	}
	var list struct {
		Items []struct {
			Metadata struct {
				Name              string            `json:"name"`
				Labels            map[string]string `json:"labels"`
				DeletionTimestamp string            `json:"deletionTimestamp"`
			} `json:"metadata"`
			Status struct {
				Phase      string `json:"phase"`
				PodIP      string `json:"podIP"`
				Conditions []struct {
					Type   string `json:"type"`
					Status string `json:"status"`
				} `json:"conditions"`
			} `json:"status"`
		} `json:"items"`
	}
	raw := mustOutput(t, kubectl("-n", etcdNamespace, "get", "pods", "-l", selector, "-o", "json"))
	if err := json.Unmarshal([]byte(raw), &list); err != nil {
		t.Fatal(err)
	}
	var result []componentPod
	for _, item := range list.Items {
		p := componentPod{
			Name:      item.Metadata.Name,
			Component: item.Metadata.Labels[controlPlaneComponentLabel],
			Address:   item.Status.PodIP,
			Running:   item.Status.Phase == "Running",
			Deleting:  item.Metadata.DeletionTimestamp != "",
		}
		for _, c := range item.Status.Conditions {
			if c.Type == "Ready" {
				p.Ready = c.Status == "True"
			}
		}
		result = append(result, p)
	}
	return result
}

// readyAPIServers returns the Pods of the API server that are ready, and fails unless there are spec.replicas of them.
func readyAPIServers(t *testing.T) []componentPod {
	t.Helper()
	var ready []componentPod
	for _, p := range componentPods(t, "apiserver") {
		if p.Ready && !p.Deleting && p.Address != "" {
			ready = append(ready, p)
		}
	}
	if len(ready) != controlPlaneReplicas {
		t.Fatalf("the API server has the ready Pods %v, want %d", ready, controlPlaneReplicas)
	}
	return ready
}

// startAdminClient starts the client of CP-053: a Pod of the management cluster that has nothing but the
// administrator's kubeconfig. It mounts the Secret <name>-kubeconfig and nothing else, gets no token of the
// management cluster and no environment variables of its Services, and downloads kubectl of controlPlaneVersion
// before it becomes ready. kubectl in it uses the kubeconfig by default. It also writes the parts of the kubeconfig
// to files, for curl: the server to /tmp/server, the certificate authority to /tmp/ca.crt, and the client certificate
// and its key to /tmp/admin.crt and /tmp/admin.key. It runs until the cleanup of the test deletes it, however long
// the test takes: TestClusterUpgrade with the full conformance suite uses it after more than two hours (#744).
func startAdminClient(t *testing.T) clientPod {
	t.Helper()
	return startAdminClientOf(t, controlPlaneName)
}

// startAdminClientOf starts the client of startAdminClient for the ControlPlane object controlPlane of etcdNamespace,
// with the Secret <controlPlane>-kubeconfig.
func startAdminClientOf(t *testing.T, controlPlane string) clientPod {
	t.Helper()
	name := fmt.Sprintf("cp-admin-%d", time.Now().UnixNano())
	script := `set -e
case "$(uname -m)" in aarch64|arm64) arch=arm64 ;; *) arch=amd64 ;; esac
mkdir -p /tmp/bin
curl -fsSL --retry 5 -o /tmp/bin/kubectl "https://dl.k8s.io/release/` + controlPlaneVersion +
		`/bin/linux/${arch}/kubectl"
chmod +x /tmp/bin/kubectl
kubectl config view --minify --raw -o jsonpath='{.clusters[0].cluster.server}' >/tmp/server
kubectl config view --minify --raw -o jsonpath='{.clusters[0].cluster.certificate-authority-data}' \
  | base64 -d >/tmp/ca.crt
kubectl config view --minify --raw -o jsonpath='{.users[0].user.client-certificate-data}' | base64 -d >/tmp/admin.crt
kubectl config view --minify --raw -o jsonpath='{.users[0].user.client-key-data}' | base64 -d >/tmp/admin.key
touch /tmp/ready
exec sleep infinity`
	encodedScript, err := json.Marshal(script)
	if err != nil {
		t.Fatal(err)
	}
	kubeconfigSecret := controlPlane + "-kubeconfig"
	pod := fmt.Sprintf(`{"apiVersion": "v1", "kind": "Pod",
		"metadata": {"name": %q, "namespace": %q},
		"spec": {"restartPolicy": "Never", "terminationGracePeriodSeconds": 0,
			"automountServiceAccountToken": false, "enableServiceLinks": false,
			"containers": [{"name": "client", "image": %q, "command": ["sh", "-c", %s],
				"env": [{"name": "KUBECONFIG", "value": "/kubeconfig/value"}, {"name": "HOME", "value": "/tmp"},
					{"name": "PATH", "value": "/tmp/bin:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"}],
				"readinessProbe": {"exec": {"command": ["test", "-e", "/tmp/ready"]}, "periodSeconds": 2},
				"volumeMounts": [{"name": "kubeconfig", "mountPath": "/kubeconfig", "readOnly": true}]}],
			"volumes": [{"name": "kubeconfig", "secret": {"secretName": %q}}]}}`,
		name, etcdNamespace, etcdClientImage, encodedScript, kubeconfigSecret)
	apply := kubectl("apply", "-f", "-")
	apply.Stdin = strings.NewReader(pod)
	mustOutput(t, apply)
	t.Cleanup(func() {
		_, _ = output(kubectl("-n", etcdNamespace, "delete", "pod", name, "--wait=false"))
	})
	if out, err := output(kubectl("-n", etcdNamespace, "wait", "pod", name, "--for=condition=Ready",
		"--timeout=5m")); err != nil {
		log, _ := output(kubectl("-n", etcdNamespace, "logs", name, "--tail=-1"))
		t.Fatalf("the client with the administrator's kubeconfig did not become ready: %v\n%s\n%s", err, out, log)
	}
	return clientPod{name: name}
}

// httpCommand is a request with curl that prints one line: the label, the HTTP status, and the body on one line; or
// the label, FAILED, and the error. url may refer to variables of the shell, and must not contain a double quote.
func httpCommand(label, options, url string) string {
	return fmt.Sprintf(`if code=$(curl -sS --max-time 10 -o /tmp/body -w '%%{http_code}' %s "%s" 2>/tmp/error); then `+
		`echo "%s ${code} $(tr -d '\n' </tmp/body)"; else echo "%s FAILED $(tr -d '\n' </tmp/error)"; fi`+"\n",
		options, url, label, label)
}

// httpResponseOf finds the line that an httpCommand with the label printed, and returns the HTTP status, or FAILED,
// and the body, or the error.
func httpResponseOf(t *testing.T, out, label string) (string, string) {
	t.Helper()
	for _, line := range strings.Split(out, "\n") {
		if rest, ok := strings.CutPrefix(line, label+" "); ok {
			code, body, _ := strings.Cut(rest, " ")
			return code, body
		}
	}
	t.Fatalf("the client printed nothing for %s:\n%s", label, out)
	return "", ""
}

// resolveTo is the option of curl that connects to the endpoint name at the address of one Pod.
func resolveTo(p componentPod) string {
	return fmt.Sprintf("--resolve %s:6443:%s ", controlPlaneHost, p.Address)
}

// selfSubjectReview is the option of curl that posts a SelfSubjectReview, which tells who the API server takes the
// client for. Every authenticated user may create one.
const selfSubjectReview = `-X POST -H 'Content-Type: application/json' ` +
	`--data '{"apiVersion": "authentication.k8s.io/v1", "kind": "SelfSubjectReview"}' `

// selfSubjectReviewPath is the path at which a SelfSubjectReview is created.
const selfSubjectReviewPath = "/apis/authentication.k8s.io/v1/selfsubjectreviews"

// reviewedUser reads the user and the groups from the answer to a SelfSubjectReview.
func reviewedUser(t *testing.T, body string) (string, []string) {
	t.Helper()
	var review struct {
		Status struct {
			UserInfo struct {
				Username string   `json:"username"`
				Groups   []string `json:"groups"`
			} `json:"userInfo"`
		} `json:"status"`
	}
	if err := json.Unmarshal([]byte(body), &review); err != nil {
		t.Fatalf("the answer to a SelfSubjectReview cannot be read: %v\n%s", err, body)
	}
	return review.Status.UserInfo.Username, review.Status.UserInfo.Groups
}

// readSecretData reads one key of a Secret in etcdNamespace from the management cluster.
func readSecretData(t *testing.T, secret, key string) []byte {
	t.Helper()
	encoded := mustOutput(t, kubectl("-n", etcdNamespace, "get", "secret", secret,
		"-o", "jsonpath={.data."+strings.ReplaceAll(key, ".", `\.`)+"}"))
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(encoded))
	if err != nil {
		t.Fatalf("the key %s of the Secret %s cannot be read: %v", key, secret, err)
	}
	if len(raw) == 0 {
		t.Fatalf("the Secret %s has nothing under %s", secret, key)
	}
	return raw
}

// parseCertificatePEM parses the first certificate in PEM.
func parseCertificatePEM(t *testing.T, what string, data []byte) *x509.Certificate {
	t.Helper()
	for {
		var block *pem.Block
		block, data = pem.Decode(data)
		if block == nil {
			t.Fatalf("%s holds no certificate in PEM", what)
		}
		if block.Type != "CERTIFICATE" {
			continue
		}
		cert, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			t.Fatalf("the certificate of %s cannot be parsed: %v", what, err)
		}
		return cert
	}
}

// secretCertificate reads the certificate tls.crt of a Secret in etcdNamespace.
func secretCertificate(t *testing.T, secret string) *x509.Certificate {
	t.Helper()
	return parseCertificatePEM(t, "the Secret "+secret, readSecretData(t, secret, "tls.crt"))
}

// runWorkload runs a script with kubectl against the workload cluster in the client with the administrator's
// kubeconfig, which the test cannot go on without.
func runWorkload(t *testing.T, admin clientPod, script string) string {
	t.Helper()
	return admin.mustRun(t, "set -e\n"+script)
}

// workloadCreationTime reads metadata.creationTimestamp of an object of the workload cluster, and whether the object
// exists.
func workloadCreationTime(t *testing.T, admin clientPod, args ...string) (time.Time, bool) {
	t.Helper()
	out, err := admin.run("kubectl get " + strings.Join(args, " ") +
		" --ignore-not-found -o jsonpath='{.metadata.creationTimestamp}'")
	if err != nil {
		t.Fatalf("kubectl get %s failed in the workload cluster: %v", strings.Join(args, " "), err)
	}
	if strings.TrimSpace(out) == "" {
		return time.Time{}, false
	}
	created, err := time.Parse(time.RFC3339, strings.TrimSpace(out))
	if err != nil {
		t.Fatalf("the creation time of %s cannot be read: %v", strings.Join(args, " "), err)
	}
	return created, true
}

// waitForWorkloadObject waits up to timeout until an object of the workload cluster exists, and returns its creation
// time. It fails the test when the object does not appear.
func waitForWorkloadObject(t *testing.T, admin clientPod, timeout time.Duration, args ...string) time.Time {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		if created, ok := workloadCreationTime(t, admin, args...); ok {
			return created
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s does not exist in the workload cluster after %v", strings.Join(args, " "), timeout)
		}
		time.Sleep(2 * time.Second)
	}
}

// verifyRootCA checks that the ConfigMap kube-root-ca.crt of a namespace of the workload cluster holds the
// certificate of the cluster authority under ca.crt.
func verifyRootCA(t *testing.T, admin clientPod, namespace string, clusterCA *x509.Certificate) {
	t.Helper()
	out := runWorkload(t, admin, fmt.Sprintf(`kubectl -n %s get configmap kube-root-ca.crt -o jsonpath='{.data.ca\.crt}'`,
		namespace))
	got := parseCertificatePEM(t, "the ConfigMap kube-root-ca.crt of the namespace "+namespace, []byte(out))
	if !got.Equal(clusterCA) {
		t.Errorf("the ConfigMap kube-root-ca.crt of the namespace %s holds the certificate of %q, not the one of the "+
			"cluster authority", namespace, got.Subject)
	}
}

// lease is what the test reads of a Lease of the workload cluster.
type lease struct {
	Holder      string
	RenewTime   time.Time
	AcquireTime time.Time
}

// readLease reads a Lease of the namespace kube-system of the workload cluster.
func readLease(t *testing.T, admin clientPod, name string) lease {
	t.Helper()
	raw := runWorkload(t, admin, "kubectl -n kube-system get lease "+name+" -o json")
	l, err := parseLease(raw)
	if err != nil {
		t.Fatalf("the Lease %s cannot be read: %v\n%s", name, err, raw)
	}
	return l
}

// parseLease reads a Lease from its JSON.
func parseLease(raw string) (lease, error) {
	var object struct {
		Spec struct {
			HolderIdentity string `json:"holderIdentity"`
			RenewTime      string `json:"renewTime"`
			AcquireTime    string `json:"acquireTime"`
		} `json:"spec"`
	}
	if err := json.Unmarshal([]byte(raw), &object); err != nil {
		return lease{}, err
	}
	renewed, err := time.Parse(time.RFC3339Nano, object.Spec.RenewTime)
	if err != nil {
		return lease{}, fmt.Errorf("no renewal time that can be read: %w", err)
	}
	acquired, err := time.Parse(time.RFC3339Nano, object.Spec.AcquireTime)
	if err != nil {
		return lease{}, fmt.Errorf("no acquire time that can be read: %w", err)
	}
	return lease{Holder: object.Spec.HolderIdentity, RenewTime: renewed, AcquireTime: acquired}, nil
}

// verifyServiceAccountToken checks that a token is a JSON Web Token signed with RS256 by the private key of the
// public key in PEM, and returns its issuer and its subject.
func verifyServiceAccountToken(t *testing.T, token string, publicKeyPEM []byte) (string, string) {
	t.Helper()
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		t.Fatalf("the token is not a JSON Web Token of three parts: %q", token)
	}
	decode := func(part, what string) []byte {
		raw, err := base64.RawURLEncoding.DecodeString(part)
		if err != nil {
			t.Fatalf("the %s of the token cannot be decoded: %v", what, err)
		}
		return raw
	}
	var header struct {
		Algorithm string `json:"alg"`
	}
	if err := json.Unmarshal(decode(parts[0], "header"), &header); err != nil {
		t.Fatalf("the header of the token cannot be read: %v", err)
	}
	var claims struct {
		Issuer  string `json:"iss"`
		Subject string `json:"sub"`
	}
	if err := json.Unmarshal(decode(parts[1], "payload"), &claims); err != nil {
		t.Fatalf("the payload of the token cannot be read: %v", err)
	}
	block, _ := pem.Decode(publicKeyPEM)
	if block == nil {
		t.Fatal("the public key of the Secret <name>-sa is not in PEM")
	}
	parsed, err := x509.ParsePKIXPublicKey(block.Bytes)
	if err != nil {
		t.Fatalf("the public key of the Secret <name>-sa cannot be parsed: %v", err)
	}
	publicKey, ok := parsed.(*rsa.PublicKey)
	if !ok {
		t.Fatalf("the public key of the Secret <name>-sa is a %T, not an RSA key", parsed)
	}
	if header.Algorithm != "RS256" {
		t.Fatalf("the token is signed with %q, not with RS256 as an RSA key signs", header.Algorithm)
	}
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if err := rsa.VerifyPKCS1v15(publicKey, crypto.SHA256, digest[:], decode(parts[2], "signature")); err != nil {
		t.Errorf("the token does not verify with the public key of the Secret <name>-sa: %v", err)
	}
	return claims.Issuer, claims.Subject
}

// collectControlPlaneDiagnostics logs the ControlPlane object, the objects that run its components, and the logs of
// their Pods, including those of a container before its restart.
func collectControlPlaneDiagnostics(t *testing.T) {
	t.Helper()
	selector := controlPlaneInstanceLabel + "=" + controlPlaneName
	for _, args := range [][]string{
		{"get", "controlplane", controlPlaneName, "-o", "yaml"},
		{"get", "deployments,pods,services,endpointslices", "-l", selector, "-o", "wide"},
		{"describe", "pods", "-l", selector},
	} {
		out, _ := output(kubectl(append([]string{"-n", etcdNamespace}, args...)...))
		t.Logf("kubectl %s:\n%s", strings.Join(args, " "), out)
	}
	for _, p := range componentPods(t, "") {
		previous, err := output(kubectl("-n", etcdNamespace, "logs", p.Name, "--all-containers", "--previous",
			"--tail=200"))
		if err == nil {
			t.Logf("the log of the Pod %s before its last restart:\n%s", p.Name, previous)
		}
		current, _ := output(kubectl("-n", etcdNamespace, "logs", p.Name, "--all-containers", "--tail=300"))
		t.Logf("the log of the Pod %s:\n%s", p.Name, current)
	}
}

// controlPlaneClients are the clients of the control plane of TestControlPlane, and what they share.
// TestControlPlaneCertificateRotation sets only admin.
type controlPlaneClients struct {
	// admin is the client of CP-053, with nothing but the administrator's kubeconfig: see startAdminClient.
	admin clientPod
	// other is a client with what the administrator's kubeconfig does not hold, under /secrets/<name>: the
	// certificate of the front proxy, a certificate of another authority, the cluster authority, and the client
	// certificate of the Etcd object with its authority.
	other clientPod
	// otherCA is the option of curl in other that trusts the cluster authority only.
	otherCA string
	// foreignSecret is the Secret with the client certificate of another authority.
	foreignSecret string
	// proxySecret is the Secret with the client certificate of the front proxy.
	proxySecret string
	// clusterCA is the certificate of the cluster authority.
	clusterCA *x509.Certificate
	// availableSince is when the control plane became available, by its condition Available.
	availableSince time.Time
	// kubelet is the address of the stand-in kubelet of CP-142.
	kubelet string
	// agent is the stand-in agent of CP-172 to CP-175, which is connected to the konnectivity servers.
	agent standInAgent
}

// setUpControlPlane creates the Etcd object controlPlaneEtcd of three members and the ControlPlane object of the test
// with two replicas and the network plugin Cilium on it, deletes both when the test ends, and returns when the control
// plane became available, by
// its condition Available, with the members of the etcd cluster and a record of every virtual machine of etcd members
// that was seen until they settled. A cleanup that a test registers before it runs after the objects are deleted.
func setUpControlPlane(t *testing.T) (time.Time, []machine, *machineRecord) {
	t.Helper()
	record := recordMachines(t)
	// Without a node, Cilium has no Pod to run, and AddonsReady says NoNodes; nothing of Cilium is claimed here.
	startControlPlane(t, controlPlaneEtcdReplicas, "Cilium")
	members := waitUntilSettled(t, controlPlaneEtcd, controlPlaneEtcdReplicas)
	created := record()
	status := waitUntilAvailable(t, controlPlaneAvailableTimeout)
	_, _, availableSince := status.available()
	return availableSince, members, created
}

// startControlPlane creates the Etcd object controlPlaneEtcd of etcdReplicas members and the ControlPlane object of
// the test with two replicas and the network plugin plugin on it, and deletes both when the test ends. It does not wait for either. A cleanup that
// a test registers before it runs after the objects are deleted, and one that it registers after it runs before.
func startControlPlane(t *testing.T, etcdReplicas int, plugin string) {
	t.Helper()
	startControlPlaneAt(t, etcdReplicas, plugin, controlPlaneVersion)
}

// startControlPlaneAt is startControlPlane with spec.version of the ControlPlane object set to version.
func startControlPlaneAt(t *testing.T, etcdReplicas int, plugin, version string) {
	t.Helper()
	t.Cleanup(func() {
		// The control plane goes first, so that its API server does not lose the etcd cluster while it runs.
		if out, err := output(kubectl("-n", etcdNamespace, "delete", "controlplane", controlPlaneName,
			"--ignore-not-found", "--timeout=5m")); err != nil {
			t.Logf("the ControlPlane object %s could not be deleted: %v\n%s", controlPlaneName, err, out)
		}
		if out, err := output(kubectl("-n", etcdNamespace, "delete", "etcd", controlPlaneEtcd,
			"--ignore-not-found", "--timeout=10m")); err != nil {
			t.Logf("the Etcd object %s could not be deleted: %v\n%s", controlPlaneEtcd, err, out)
		}
	})
	// Registered after the deletion, so that it runs before it.
	t.Cleanup(func() {
		if t.Failed() {
			collectControlPlaneDiagnostics(t)
		}
	})

	// The ControlPlane object is created right after the Etcd object, while the etcd cluster is not ready yet: the
	// operator waits for it (CP-020).
	checkManagementRanges(t)
	createEtcdOfVersion(t, controlPlaneEtcd, controlPlaneEtcdVersion, etcdReplicas)
	createControlPlaneAt(t, plugin, version)
}

// TestControlPlane creates an etcd cluster of three members and a control plane of two replicas on it, and verifies
// from Pods of the management cluster what the API server, the controller manager, and the scheduler do. The
// replacement of the certificates is verified by TestControlPlaneCertificateRotation, on a control plane of its own.
func TestControlPlane(t *testing.T) {
	availableSince, etcdMembers, etcdMachines := setUpControlPlane(t)

	t.Run("[ETCD-028] creating the etcd cluster of three members of the control plane creates three virtual machines, "+
		"which stay", func(t *testing.T) {
		verifyOnlyMembers(t, etcdMachines, etcdMembers)
	})

	c := controlPlaneClients{admin: startAdminClient(t), availableSince: availableSince}
	c.clusterCA = secretCertificate(t, controlPlaneName+"-ca")
	server := strings.TrimSpace(c.admin.mustRun(t, "cat /tmp/server"))
	if server != controlPlaneServer {
		t.Fatalf("the administrator's kubeconfig names the server %q, want %q", server, controlPlaneServer)
	}
	c.foreignSecret = controlPlaneName + "-foreign-client"
	createForeignClientSecret(t, c.foreignSecret)
	c.proxySecret = controlPlaneName + "-front-proxy-client"
	c.other = startClientPod(t, controlPlaneName+"-ca", c.proxySecret, c.foreignSecret,
		caSecretOf(controlPlaneEtcd), "api-client-"+controlPlaneEtcd)
	c.otherCA = fmt.Sprintf("--cacert /secrets/%s-ca/tls.crt ", controlPlaneName)

	t.Run("[CP-053] a client in a Pod with nothing but the administrator's kubeconfig lists the namespaces, and may "+
		"create, change, and delete any object", func(t *testing.T) {
		verifyAdminClient(t, c)
	})

	t.Run("[CP-030] every replica of the API server answers /version with spec.version", func(t *testing.T) {
		verifyVersion(t, c)
	})

	t.Run("[CP-061] [CP-267] status.version is spec.version, and the condition VersionUpToDate is True with the "+
		"reason UpToDate", func(t *testing.T) {
		verifyVersionReported(t)
	})

	t.Run("[CP-031] a client that trusts only the cluster authority accepts the certificate of <name>-apiserver-tls "+
		"under the endpoint name", func(t *testing.T) {
		verifyServingCertificate(t, c)
	})

	t.Run("[CP-021] every replica of the API server reaches the etcd cluster, and keeps the objects of the workload "+
		"cluster in it", func(t *testing.T) {
		verifyEtcdStorage(t, c)
	})

	t.Run("[CP-212] a Secret, a ConfigMap, an Event, a Lease, and an object of a custom resource defined after the "+
		"replicas started are stored in the etcd cluster written with the write key, without their data in plain "+
		"form", func(t *testing.T) {
		verifyEncryptedStorage(t, c)
	})

	t.Run("[CP-212] [CP-224] every replica loads the form Encrypted of the encryption configuration by itself, "+
		"without a restart, and a plain value put into the etcd cluster under the key of a ConfigMap is not served",
		func(t *testing.T) {
			verifyEncryptedForm(t, c)
		})

	t.Run("[CP-216] [CP-243] the condition DataEncrypted comes to be True with the reason Encrypted within five "+
		"minutes after Available became True for the first time, as the event DataEncrypted records", func(t *testing.T) {
		verifyDataEncryptedInTime(t, c)
	})

	t.Run("[CP-032] the API server answers 403 without credentials, 401 to a certificate of another authority, and "+
		"403 to a ServiceAccount without bindings", func(t *testing.T) {
		verifyAccessControl(t, c)
	})

	t.Run("[CP-033] a token of the TokenRequest API has the issuer of the workload cluster, verifies with the public "+
		"key of <name>-sa, and is accepted by every replica", func(t *testing.T) {
		verifyServiceAccountTokens(t, c)
	})

	t.Run("[CP-036] every replica of the API server serves the discovery document of the service account issuer "+
		"with a JWKS URL that the certificate of <name>-apiserver-tls covers, and the public key of <name>-sa there",
		func(t *testing.T) {
			verifyIssuerDiscovery(t, c)
		})

	t.Run("[CP-034] the API server authenticates a front proxy with the front proxy authority and other clients "+
		"with the cluster authority, and publishes both in extension-apiserver-authentication", func(t *testing.T) {
		verifyFrontProxy(t, c)
	})

	t.Run("[CP-035] the Service kubernetes has the first address of spec.network.serviceCIDR, which the certificate "+
		"names, and Services get addresses from spec.network.serviceCIDR", func(t *testing.T) {
		verifyServiceAddresses(t, c)
	})

	t.Run("[CP-040] the controller manager gives every namespace the ServiceAccount default and the ConfigMap "+
		"kube-root-ca.crt within one minute", func(t *testing.T) {
		verifyControllerManager(t, c)
	})

	t.Run("[CP-041] the scheduler marks a Pod of a workload cluster without nodes Unschedulable within one minute",
		func(t *testing.T) {
			verifyScheduler(t, c)
		})

	t.Run("[CP-042] the Leases kube-controller-manager and kube-scheduler each name one running replica, and are "+
		"renewed", func(t *testing.T) {
		verifyLeases(t, c)
	})

	t.Run("[CP-120] a bootstrap token for authentication is taken by every replica for system:bootstrap:<id> in "+
		"system:bootstrappers, system:authenticated, and its extra groups; [CP-121] other bearer tokens of that "+
		"form are answered with 401", func(t *testing.T) {
		verifyBootstrapTokenAuthentication(t, c)
	})

	t.Run("[CP-122] the bootstrap tokens for signing sign cluster-info, following changes of the kubeconfig and of "+
		"the tokens; [CP-123] an expired bootstrap token is deleted within two minutes, and the others stay",
		func(t *testing.T) {
			verifyBootstrapSigningAndCleaning(t, c)
		})

	t.Run("[CP-150] [CP-151] [CP-152] [CP-153] the workload cluster has what kubeadm join reads: cluster-info for "+
		"clients without credentials, kubeadm-config, and kubelet-config, and kubeadm join --dry-run reads them with "+
		"a bootstrap token of the joining group", func(t *testing.T) {
		verifyObjectsForJoining(t, c)
	})

	t.Run("[CP-131] the client certificate of a kubelet requested with a bootstrap token of the joining group, and "+
		"its renewal by the node, are approved and signed by themselves, and no other request is", func(t *testing.T) {
		verifyAutomaticApproval(t, c)
	})

	t.Run("[CP-130] the controller manager signs an approved request of each signer with the cluster authority, "+
		"including the client certificate of a kubelet requested with a bootstrap token, and nothing that is not "+
		"approved", func(t *testing.T) {
		verifySigning(t, c)
	})

	t.Run("[CP-133] the controller manager writes a token, ca.crt, and namespace into a Secret of a ServiceAccount, "+
		"and every replica accepts the token", func(t *testing.T) {
		verifyServiceAccountTokenSecrets(t, c)
	})

	t.Run("[CP-171] every konnectivity server accepts connections on port 8132 of the Service under the endpoint "+
		"name with the certificate of <name>-apiserver-tls", func(t *testing.T) {
		verifyKonnectivityPort(t, c)
	})

	// Every connection of the API server to a kubelet goes through the tunnel (CP-171), so the stand-in kubelet is
	// reached through the stand-in agent, which names its address.
	c.kubelet = startStandInKubelet(t)
	c.agent = startTunnel(t, c)

	t.Run("[CP-172] a konnectivity server accepts an agent with a token of kube-system/konnectivity-agent and the "+
		"audience system:konnectivity-server, and no agent with a token of another ServiceAccount, of another "+
		"audience, or without a token", func(t *testing.T) {
		verifyAgentAuthentication(t, c)
	})

	t.Run("[CP-142] every replica of the API server reaches a kubelet at the internal address of its node with the "+
		"certificate of <name>-apiserver-kubelet-client", func(t *testing.T) {
		verifyKubeletClient(t, c)
	})

	t.Run("[CP-174] an agent is connected to the konnectivity server of every ready replica within one minute after "+
		"it becomes ready, and to a new replica within one minute after spec.replicas grows, without a replica "+
		"being restarted", func(t *testing.T) {
		verifyServerCount(t, c)
	})

	t.Run("[CP-171] [CP-175] [CP-176] every replica of the API server reaches a kubelet, a Pod, a Service, a webhook, "+
		"and an aggregated API server of the workload cluster through the tunnel, the last two at the endpoint of "+
		"their Service and not while it is not ready, and none of them without an agent",
		func(t *testing.T) {
			verifyTunnel(t, c)
		})

	t.Run("[CP-132] no private key of an authority or of the service accounts is in a Secret or a ConfigMap of the "+
		"workload cluster, or in the cloud-init data of a virtual machine", func(t *testing.T) {
		verifyNoKeyOutside(t, c)
	})

	t.Run("[CP-114] a node created without a range gets a /24 of spec.network.podCIDR within one minute, and no two "+
		"nodes that exist at the same time get overlapping ranges", func(t *testing.T) {
		verifyNodeRanges(t, c)
	})

	t.Run("[CP-191] the objects for joining and the add-on objects are the only objects of the workload cluster "+
		"with an entry of the operator in metadata.managedFields", func(t *testing.T) {
		verifyWritesOfTheOperator(t, c)
	})

	t.Run("[CP-070] [CP-071] with two replicas, the loss of one Pod of each component in turn fails no request of a "+
		"client that lists the Namespaces once a second later than 30 seconds after it, moves the Lease within one "+
		"minute, and is replaced within five minutes", func(t *testing.T) {
		verifyReplicaLoss(t, c)
	})

	t.Run("[UPG-021] [UPG-022] [UPG-023] [UPG-024] replacing the Pods of the control plane by a change of their "+
		"Deployments, with two replicas and with one, keeps spec.replicas of each component ready, fails no request "+
		"of a client that opens a new connection ten times a second until the control plane is available again, "+
		"completes a request that a stopping Pod of the API server accepted, ends an open watch without an error, "+
		"from where a new one starts, and moves the Leases of the controller manager and the scheduler to another "+
		"Pod within a minute after the Pod that held them stops",
		func(t *testing.T) {
			verifyRoll(t, c)
		})

	t.Run("[ETCD-210] [ETCD-239] [ETCD-240] [ETCD-243] while every member of the etcd cluster is replaced, a client "+
		"that lists ConfigMaps and patches a ConfigMap once a second gets an answer to every request but at most one "+
		"request to patch, in the moment in which the leadership moves once, and every write that succeeded is kept",
		func(t *testing.T) {
			verifyRequestsDuringReplacement(t, c)
		})

	t.Run("[CP-022] an object created through the API server is in the etcd cluster under /registry/, and is still "+
		"served after every replica of every component was replaced", func(t *testing.T) {
		verifyStateInEtcd(t, c)
	})

	// Last: the control plane that this creates has new authorities, which the clients above do not trust.
	t.Run("[CP-239] after the ControlPlane object is deleted and created again, the Secret with the encryption keys "+
		"is unchanged, the data comes to be Encrypted, and the API server serves a Secret and a ConfigMap created "+
		"before", func(t *testing.T) {
		verifyKeysOutliveControlPlane(t, c)
	})
}

// verifyAdminClient verifies CP-053.
func verifyAdminClient(t *testing.T, c controlPlaneClients) {
	t.Helper()
	out := runWorkload(t, c.admin, `kubectl get namespaces -o jsonpath='{range .items[*]}{.metadata.name}{"\n"}{end}'`)
	namespaces := strings.Fields(out)
	for _, want := range []string{"default", "kube-system", "kube-public", "kube-node-lease"} {
		if !slices.Contains(namespaces, want) {
			t.Errorf("kubectl get namespaces lists %v, without %s", namespaces, want)
		}
	}

	out = runWorkload(t, c.admin, `kubectl auth can-i '*' '*' --all-namespaces`)
	if strings.TrimSpace(out) != "yes" {
		t.Errorf("kubectl auth can-i '*' '*' --all-namespaces answers %q, want yes", out)
	}

	out = runWorkload(t, c.admin, `
kubectl create namespace e2e-cp053
kubectl -n e2e-cp053 create configmap settings --from-literal=key=created
kubectl -n e2e-cp053 patch configmap settings --type=merge -p '{"data": {"key": "changed"}}'
echo "VALUE $(kubectl -n e2e-cp053 get configmap settings -o jsonpath='{.data.key}')"
kubectl -n e2e-cp053 delete configmap settings --wait
echo "LEFT $(kubectl -n e2e-cp053 get configmaps --field-selector metadata.name=settings -o name)"
kubectl create clusterrole e2e-cp053 --verb=get --resource=pods
kubectl patch clusterrole e2e-cp053 --type=json -p '[{"op": "add", "path": "/rules/0/verbs/-", "value": "list"}]'
echo "VERBS $(kubectl get clusterrole e2e-cp053 -o jsonpath='{.rules[0].verbs}')"
kubectl delete clusterrole e2e-cp053 --wait
echo "LEFT-ROLE $(kubectl get clusterroles --field-selector metadata.name=e2e-cp053 -o name)"
kubectl delete namespace e2e-cp053 --wait=false
`)
	for _, want := range []string{"VALUE changed", `VERBS ["get","list"]`, "LEFT \n", "LEFT-ROLE \n"} {
		if !strings.Contains(out+"\n", want) {
			t.Errorf("creating, changing, and deleting a ConfigMap and a ClusterRole did not print %q:\n%s",
				want, out)
		}
	}
}

// verifyVersion verifies CP-030.
func verifyVersion(t *testing.T, c controlPlaneClients) {
	t.Helper()
	out := runWorkload(t, c.admin, "kubectl get --raw /version")
	var version struct {
		GitVersion string `json:"gitVersion"`
	}
	if err := json.Unmarshal([]byte(out), &version); err != nil {
		t.Fatalf("the answer to /version cannot be read: %v\n%s", err, out)
	}
	if version.GitVersion != controlPlaneVersion {
		t.Errorf("the API server answers /version with %q, want %q", version.GitVersion, controlPlaneVersion)
	}

	pods := readyAPIServers(t)
	var script strings.Builder
	for i, p := range pods {
		script.WriteString(httpCommand(fmt.Sprintf("VERSION-%d", i),
			"--cacert /tmp/ca.crt "+resolveTo(p), "${SERVER}/version"))
	}
	out = c.admin.mustRun(t, "SERVER=$(cat /tmp/server)\n"+script.String())
	for i, p := range pods {
		code, body := httpResponseOf(t, out, fmt.Sprintf("VERSION-%d", i))
		var replicaVersion struct {
			GitVersion string `json:"gitVersion"`
		}
		if code != "200" || json.Unmarshal([]byte(body), &replicaVersion) != nil ||
			replicaVersion.GitVersion != controlPlaneVersion {
			t.Errorf("the replica %s answers /version with %s %s, want 200 and %s",
				p.Name, code, body, controlPlaneVersion)
		}
	}
}

// verifyVersionReported verifies CP-061 and the row UpToDate of CP-267 on a control plane whose replicas all run
// spec.version and whose workload cluster the operator has written: within one minute, status.version is spec.version
// and the condition VersionUpToDate is True with the reason UpToDate.
func verifyVersionReported(t *testing.T) {
	t.Helper()
	wait.Poll{What: fmt.Sprintf("the ControlPlane object %s to report the version %s", controlPlaneName,
		controlPlaneVersion), Within: time.Minute, Every: 5 * time.Second}.Until(t, func() (bool, string) {
		status := readControlPlaneStatus(t)
		condition, reason := status.condition("VersionUpToDate")
		return status.Version == controlPlaneVersion && condition == "True" && reason == "UpToDate",
			fmt.Sprintf("version %q, condition VersionUpToDate %q (%s)", status.Version, condition, reason)
	})
}

// verifyServingCertificate verifies CP-031.
func verifyServingCertificate(t *testing.T, c controlPlaneClients) {
	t.Helper()
	const label = "CERTIFICATE"
	out := c.admin.mustRun(t, fmt.Sprintf(`SERVER=$(cat /tmp/server)
echo "%[1]s BEGIN"; curl -sS --max-time 10 --cacert /tmp/ca.crt -o /dev/null -w '%%{certs}' "${SERVER}/version" 2>&1
echo; echo "%[1]s END"
`, label))
	presented, err := presentedCertificate(out, label)
	if err != nil {
		t.Fatalf("the client trusting only the cluster authority did not accept the server: %v\n%s", err, out)
	}
	if want := secretCertificate(t, controlPlaneName+"-apiserver-tls"); !presented.Equal(want) {
		t.Errorf("the API server presents the certificate of %q with the serial number %s, not the one of the "+
			"Secret %s-apiserver-tls", presented.Subject, presented.SerialNumber, controlPlaneName)
	}
	roots := x509.NewCertPool()
	roots.AddCert(c.clusterCA)
	if _, err := presented.Verify(x509.VerifyOptions{
		DNSName:   controlPlaneHost,
		Roots:     roots,
		KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}); err != nil {
		t.Errorf("the presented certificate does not verify against the cluster authority for %s: %v",
			controlPlaneHost, err)
	}
}

// verifyEtcdStorage verifies CP-021.
func verifyEtcdStorage(t *testing.T, c controlPlaneClients) {
	t.Helper()
	pods := readyAPIServers(t)
	var script strings.Builder
	for i, p := range pods {
		script.WriteString(httpCommand(fmt.Sprintf("READY-%d", i),
			"--cacert /tmp/ca.crt "+resolveTo(p), "${SERVER}/readyz?verbose"))
	}
	out := c.admin.mustRun(t, "SERVER=$(cat /tmp/server)\n"+script.String())
	for i, p := range pods {
		code, body := httpResponseOf(t, out, fmt.Sprintf("READY-%d", i))
		if code != "200" || !strings.Contains(body, "[+]etcd ok") {
			t.Errorf("the replica %s answers /readyz?verbose with %s %s, want 200 and [+]etcd ok",
				p.Name, code, body)
		}
	}

	runWorkload(t, c.admin, "kubectl create namespace e2e-cp021")
	// The cluster Service of the Etcd object, verified with its authority only, for the name
	// <etcd>.<namespace>.svc.
	value, found := getKey(t, c.other, controlPlaneEtcd, "/registry/namespaces/e2e-cp021")
	if !found {
		t.Fatalf("the etcd cluster of the Etcd object %s has no key /registry/namespaces/e2e-cp021 for the "+
			"namespace that was created through the API server", controlPlaneEtcd)
	}
	// The value is encrypted (CP-212), so it is recognized by how it begins and not by the name it holds.
	if !strings.HasPrefix(value, encryptedValuePrefix) {
		t.Errorf("the key /registry/namespaces/e2e-cp021 does not hold a value that the API server wrote: it "+
			"begins %s", shownValue(value))
	}
}

// verifyAccessControl verifies CP-032.
func verifyAccessControl(t *testing.T, c controlPlaneClients) {
	t.Helper()
	out := c.admin.mustRun(t, `set -e
SERVER=$(cat /tmp/server)
kubectl create namespace e2e-cp032 >/dev/null
kubectl -n e2e-cp032 create serviceaccount unbound >/dev/null
TOKEN=$(kubectl -n e2e-cp032 create token unbound)
echo "BINDINGS $(kubectl get rolebindings,clusterrolebindings -A -o json | grep -c '"name": "unbound"' || true)"
`+httpCommand("NONE", "--cacert /tmp/ca.crt", "${SERVER}/api/v1/namespaces")+
		httpCommand("TOKEN", `--cacert /tmp/ca.crt -H "Authorization: Bearer ${TOKEN}"`,
			"${SERVER}/api/v1/namespaces/e2e-cp032/secrets"))
	if !strings.Contains(out, "BINDINGS 0\n") {
		t.Fatalf("a RoleBinding or a ClusterRoleBinding names the ServiceAccount unbound:\n%s", out)
	}
	if code, body := httpResponseOf(t, out, "NONE"); code != "403" {
		t.Errorf("a request for the Namespaces without credentials is answered with %s %s, want 403", code, body)
	}
	if code, body := httpResponseOf(t, out, "TOKEN"); code != "403" {
		t.Errorf("a request of a ServiceAccount without bindings for the Secrets of its namespace is answered "+
			"with %s %s, want 403", code, body)
	}

	out = c.other.mustRun(t, httpCommand("FOREIGN",
		c.otherCA+fmt.Sprintf("--cert /secrets/%[1]s/tls.crt --key /secrets/%[1]s/tls.key", c.foreignSecret),
		controlPlaneServer+"/api/v1/namespaces"))
	if code, body := httpResponseOf(t, out, "FOREIGN"); code != "401" {
		t.Errorf("a request with a client certificate of another authority is answered with %s %s, want 401",
			code, body)
	}
}

// verifyServiceAccountTokens verifies CP-033.
func verifyServiceAccountTokens(t *testing.T, c controlPlaneClients) {
	t.Helper()
	pods := readyAPIServers(t)
	var script strings.Builder
	script.WriteString(`set -e
SERVER=$(cat /tmp/server)
kubectl create namespace e2e-cp033 >/dev/null
kubectl -n e2e-cp033 create serviceaccount checker >/dev/null
TOKEN=$(kubectl -n e2e-cp033 create token checker)
echo "TOKEN ${TOKEN}"
`)
	for i, p := range pods {
		script.WriteString(httpCommand(fmt.Sprintf("REVIEW-%d", i),
			`--cacert /tmp/ca.crt -H "Authorization: Bearer ${TOKEN}" `+selfSubjectReview+resolveTo(p),
			"${SERVER}"+selfSubjectReviewPath))
	}
	out := c.admin.mustRun(t, script.String())
	var token string
	for _, line := range strings.Split(out, "\n") {
		if rest, ok := strings.CutPrefix(line, "TOKEN "); ok {
			token = rest
		}
	}
	const subject = "system:serviceaccount:e2e-cp033:checker"
	issuer, tokenSubject := verifyServiceAccountToken(t, token,
		readSecretData(t, controlPlaneName+"-sa", "tls.crt"))
	if issuer != "https://kubernetes.default.svc.cluster.local" {
		t.Errorf("the token has the issuer %q, want https://kubernetes.default.svc.cluster.local", issuer)
	}
	if tokenSubject != subject {
		t.Errorf("the token has the subject %q, want %q", tokenSubject, subject)
	}
	for i, p := range pods {
		code, body := httpResponseOf(t, out, fmt.Sprintf("REVIEW-%d", i))
		if code != "201" {
			t.Errorf("the replica %s answers the token with %s %s, want 201", p.Name, code, body)
			continue
		}
		if user, _ := reviewedUser(t, body); user != subject {
			t.Errorf("the replica %s takes the token for %q, want %q", p.Name, user, subject)
		}
	}
}

const (
	// serviceAccountIssuer is the issuer of the tokens of ServiceAccounts of the workload cluster (CP-033).
	serviceAccountIssuer = "https://kubernetes.default.svc.cluster.local"
	// serviceAccountJWKSURI is the jwks_uri of the discovery document of the issuer (CP-036).
	serviceAccountJWKSURI = serviceAccountIssuer + "/openid/v1/jwks"
	// issuerDiscoveryPath is the path of the discovery document of the issuer.
	issuerDiscoveryPath = "/.well-known/openid-configuration"
)

// jwksURIOf reads the discovery document of the service account issuer, and reports where it differs from CP-036.
// It returns the jwks_uri of the document.
func jwksURIOf(t *testing.T, where, body string) string {
	t.Helper()
	var document struct {
		Issuer  string `json:"issuer"`
		JWKSURI string `json:"jwks_uri"`
	}
	if err := json.Unmarshal([]byte(body), &document); err != nil {
		t.Errorf("%s answered with a discovery document that cannot be read: %v\n%s", where, err, body)
		return ""
	}
	if document.Issuer != serviceAccountIssuer {
		t.Errorf("%s names the issuer %q in the discovery document, want %s", where, document.Issuer,
			serviceAccountIssuer)
	}
	if document.JWKSURI != serviceAccountJWKSURI {
		t.Errorf("%s names the jwks_uri %q in the discovery document, want %s", where, document.JWKSURI,
			serviceAccountJWKSURI)
	}
	return document.JWKSURI
}

// expectOnlyKey checks that a JSON Web Key Set holds the RSA public key in PEM of the Secret <name>-sa, and no other
// key.
func expectOnlyKey(t *testing.T, where, body string, publicKeyPEM []byte) {
	t.Helper()
	block, _ := pem.Decode(publicKeyPEM)
	if block == nil {
		t.Fatal("the public key of the Secret <name>-sa is not in PEM")
	}
	parsed, err := x509.ParsePKIXPublicKey(block.Bytes)
	if err != nil {
		t.Fatalf("the public key of the Secret <name>-sa cannot be parsed: %v", err)
	}
	want, ok := parsed.(*rsa.PublicKey)
	if !ok {
		t.Fatalf("the public key of the Secret <name>-sa is a %T, not an RSA key", parsed)
	}
	var set struct {
		Keys []struct {
			Type     string `json:"kty"`
			Modulus  string `json:"n"`
			Exponent string `json:"e"`
		} `json:"keys"`
	}
	if err := json.Unmarshal([]byte(body), &set); err != nil {
		t.Errorf("%s answered with keys that cannot be read: %v\n%s", where, err, body)
		return
	}
	if len(set.Keys) != 1 {
		t.Errorf("%s answered with %d keys, want only the public key of <name>-sa: %s", where, len(set.Keys), body)
		return
	}
	key := set.Keys[0]
	modulus, errN := base64.RawURLEncoding.DecodeString(key.Modulus)
	exponent, errE := base64.RawURLEncoding.DecodeString(key.Exponent)
	if key.Type != "RSA" || errN != nil || errE != nil ||
		!bytes.Equal(modulus, want.N.Bytes()) ||
		!bytes.Equal(exponent, big.NewInt(int64(want.E)).Bytes()) {
		t.Errorf("%s answered with a key that is not the public key of <name>-sa: %s", where, body)
	}
}

// verifyIssuerDiscovery verifies CP-036 through every replica: with the token of a ServiceAccount and only the
// cluster authority, the client reads the discovery document under the name of the issuer, and the keys at its
// jwks_uri, each connected to one replica, so that curl verifies the certificate that the replica presents for the
// host of the URL.
func verifyIssuerDiscovery(t *testing.T, c controlPlaneClients) {
	t.Helper()
	pods := readyAPIServers(t)
	var script strings.Builder
	script.WriteString(`set -e
kubectl create namespace e2e-cp036 >/dev/null
kubectl -n e2e-cp036 create serviceaccount checker >/dev/null
TOKEN=$(kubectl -n e2e-cp036 create token checker)
`)
	host := strings.TrimPrefix(serviceAccountIssuer, "https://")
	for i, p := range pods {
		options := fmt.Sprintf(`--cacert /tmp/ca.crt -H "Authorization: Bearer ${TOKEN}" --connect-to %s:443:%s:6443 `,
			host, p.Address)
		script.WriteString(httpCommand(fmt.Sprintf("DISCOVERY-%d", i), options, serviceAccountIssuer+issuerDiscoveryPath))
		script.WriteString(httpCommand(fmt.Sprintf("JWKS-%d", i), options, serviceAccountJWKSURI))
	}
	out := c.admin.mustRun(t, script.String())
	publicKey := readSecretData(t, controlPlaneName+"-sa", "tls.crt")
	for i, p := range pods {
		where := "the replica " + p.Name
		if code, body := httpResponseOf(t, out, fmt.Sprintf("DISCOVERY-%d", i)); code != "200" {
			t.Errorf("%s answers the discovery document with %s %s, want 200", where, code, body)
		} else {
			jwksURIOf(t, where, body)
		}
		if code, body := httpResponseOf(t, out, fmt.Sprintf("JWKS-%d", i)); code != "200" {
			t.Errorf("%s answers %s with %s %s, want 200", where, serviceAccountJWKSURI, code, body)
		} else {
			expectOnlyKey(t, where, body, publicKey)
		}
	}
}

// verifyFrontProxy verifies CP-034.
func verifyFrontProxy(t *testing.T, c controlPlaneClients) {
	t.Helper()
	raw := runWorkload(t, c.admin, "kubectl -n kube-system get configmap extension-apiserver-authentication -o json")
	var configMap struct {
		Data map[string]string `json:"data"`
	}
	if err := json.Unmarshal([]byte(raw), &configMap); err != nil {
		t.Fatalf("the ConfigMap extension-apiserver-authentication cannot be read: %v\n%s", err, raw)
	}
	if got := parseCertificatePEM(t, "client-ca-file", []byte(configMap.Data["client-ca-file"])); !got.Equal(
		c.clusterCA) {
		t.Errorf("client-ca-file holds the certificate of %q, not the one of the cluster authority", got.Subject)
	}
	proxyCA := secretCertificate(t, controlPlaneName+"-proxy")
	if got := parseCertificatePEM(t, "requestheader-client-ca-file",
		[]byte(configMap.Data["requestheader-client-ca-file"])); !got.Equal(proxyCA) {
		t.Errorf("requestheader-client-ca-file holds the certificate of %q, not the one of the front proxy "+
			"authority", got.Subject)
	}
	var allowed []string
	if err := json.Unmarshal([]byte(configMap.Data["requestheader-allowed-names"]), &allowed); err != nil ||
		!slices.Equal(allowed, []string{"front-proxy-client"}) {
		t.Errorf("requestheader-allowed-names is %q, want [\"front-proxy-client\"]",
			configMap.Data["requestheader-allowed-names"])
	}

	const headers = `-H 'X-Remote-User: e2e-proxied-user' -H 'X-Remote-Group: e2e-proxied-group' `
	proxyCert := fmt.Sprintf("--cert /secrets/%[1]s/tls.crt --key /secrets/%[1]s/tls.key ", c.proxySecret)
	out := c.other.mustRun(t,
		httpCommand("PROXY", c.otherCA+proxyCert+headers+selfSubjectReview, controlPlaneServer+selfSubjectReviewPath)+
			httpCommand("PROXY-ALONE", c.otherCA+proxyCert+selfSubjectReview,
				controlPlaneServer+selfSubjectReviewPath))
	if code, body := httpResponseOf(t, out, "PROXY"); code != "201" {
		t.Errorf("a request of the front proxy for a user is answered with %s %s, want 201", code, body)
	} else if user, groups := reviewedUser(t, body); user != "e2e-proxied-user" ||
		!slices.Contains(groups, "e2e-proxied-group") {
		t.Errorf("a request of the front proxy for e2e-proxied-user in e2e-proxied-group is taken for %q in %v",
			user, groups)
	}
	// The certificate of the front proxy is not one of the cluster authority, so it does not authenticate a
	// client by itself.
	if code, body := httpResponseOf(t, out, "PROXY-ALONE"); code != "401" {
		t.Errorf("a request with the certificate of the front proxy and no user is answered with %s %s, want 401",
			code, body)
	}

	// A client of the cluster authority is not a front proxy: the headers do not change who it is.
	out = c.admin.mustRun(t, "SERVER=$(cat /tmp/server)\n"+httpCommand("ADMIN",
		"--cacert /tmp/ca.crt --cert /tmp/admin.crt --key /tmp/admin.key "+headers+selfSubjectReview,
		"${SERVER}"+selfSubjectReviewPath))
	if code, body := httpResponseOf(t, out, "ADMIN"); code != "201" {
		t.Errorf("a request with the administrator's certificate is answered with %s %s, want 201", code, body)
	} else if user, _ := reviewedUser(t, body); user != "kubernetes-admin" {
		t.Errorf("a request with the administrator's certificate and the headers of a front proxy is taken for "+
			"%q, want kubernetes-admin", user)
	}
}

// verifyServiceAddresses verifies CP-035.
func verifyServiceAddresses(t *testing.T, c controlPlaneClients) {
	t.Helper()
	out := runWorkload(t, c.admin, `
kubectl -n default get service kubernetes -o jsonpath='{.spec.clusterIP}{"\n"}'
kubectl create namespace e2e-cp035 >/dev/null
kubectl -n e2e-cp035 create service clusterip e2e --tcp=80:8080 >/dev/null
kubectl -n e2e-cp035 get service e2e -o jsonpath='{.spec.clusterIP}{"\n"}'
`)
	addresses := strings.Fields(out)
	if len(addresses) != 2 {
		t.Fatalf("the addresses of the Services cannot be read: %q", out)
	}
	if addresses[0] != controlPlaneServiceAddress {
		t.Errorf("the Service kubernetes has the address %s, want %s", addresses[0], controlPlaneServiceAddress)
	}
	_, network, err := net.ParseCIDR(controlPlaneServiceCIDR)
	if err != nil {
		t.Fatal(err)
	}
	if address := net.ParseIP(addresses[1]); address == nil || !network.Contains(address) {
		t.Errorf("a new Service has the address %s, outside %s", addresses[1], controlPlaneServiceCIDR)
	}
	serving := secretCertificate(t, controlPlaneName+"-apiserver-tls")
	if !slices.ContainsFunc(serving.IPAddresses, func(ip net.IP) bool {
		return ip.Equal(net.ParseIP(controlPlaneServiceAddress))
	}) {
		t.Errorf("the certificate of the API server names the addresses %v, without %s",
			serving.IPAddresses, controlPlaneServiceAddress)
	}
}

// verifyControllerManager verifies CP-040.
func verifyControllerManager(t *testing.T, c controlPlaneClients) {
	t.Helper()
	for _, namespace := range []string{"default", "kube-system"} {
		for _, object := range []string{"serviceaccount default", "configmap kube-root-ca.crt"} {
			created := waitForWorkloadObject(t, c.admin, controlPlaneWithin, "-n", namespace, object)
			if created.After(c.availableSince.Add(controlPlaneWithin)) {
				t.Errorf("the %s of the namespace %s was created at %v, more than %v after the control plane "+
					"became available at %v", object, namespace, created, controlPlaneWithin, c.availableSince)
			}
		}
		verifyRootCA(t, c.admin, namespace, c.clusterCA)
	}

	runWorkload(t, c.admin, "kubectl create namespace e2e-cp040")
	namespaceCreated := waitForWorkloadObject(t, c.admin, 0, "namespace", "e2e-cp040")
	for _, object := range []string{"serviceaccount default", "configmap kube-root-ca.crt"} {
		created := waitForWorkloadObject(t, c.admin, controlPlaneWithin+10*time.Second, "-n", "e2e-cp040", object)
		if created.Sub(namespaceCreated) > controlPlaneWithin {
			t.Errorf("the %s of a new namespace was created %v after the namespace, more than %v",
				object, created.Sub(namespaceCreated), controlPlaneWithin)
		}
	}
	verifyRootCA(t, c.admin, "e2e-cp040", c.clusterCA)
}

// nodeRanges are spec.podCIDR and spec.podCIDRs of a Node object of the workload cluster.
type nodeRanges struct {
	PodCIDR  string   `json:"podCIDR"`
	PodCIDRs []string `json:"podCIDRs"`
}

// createNode creates a Node object without a range in the workload cluster. No kubelet runs for it.
func createNode(t *testing.T, admin clientPod, name string) time.Time {
	t.Helper()
	runWorkload(t, admin, fmt.Sprintf(`kubectl apply -f - <<'EOF'
{"apiVersion": "v1", "kind": "Node", "metadata": {"name": %q}}
EOF`, name))
	return waitForWorkloadObject(t, admin, 0, "node", name)
}

// waitForNodeRange waits until a Node object of the workload cluster has a range, and checks that spec.podCIDR and
// spec.podCIDRs hold one network with the prefix length 24 inside controlPlanePodCIDR, which it returns. created is the
// creation time of the node as the API server recorded it, cut to the second. The time since then is taken after the
// range was read, so it is never shorter than the time the node waited for its range, and the check of one minute has
// no slack.
func waitForNodeRange(t *testing.T, admin clientPod, name string, created time.Time) netip.Prefix {
	t.Helper()
	cluster := netip.MustParsePrefix(controlPlanePodCIDR)
	deadline := created.Add(controlPlaneWithin)
	for {
		raw := runWorkload(t, admin, "kubectl get node "+name+" -o jsonpath='{.spec}'")
		var ranges nodeRanges
		if err := json.Unmarshal([]byte(raw), &ranges); err != nil {
			t.Fatalf("the spec of the node %s cannot be read: %v\n%s", name, err, raw)
		}
		if ranges.PodCIDR != "" {
			if len(ranges.PodCIDRs) != 1 || ranges.PodCIDRs[0] != ranges.PodCIDR {
				t.Fatalf("the node %s has spec.podCIDR %q and spec.podCIDRs %q, want one and the same network",
					name, ranges.PodCIDR, ranges.PodCIDRs)
			}
			network, err := netip.ParsePrefix(ranges.PodCIDR)
			if err != nil {
				t.Fatalf("the range %q of the node %s is not a network: %v", ranges.PodCIDR, name, err)
			}
			if network.Bits() != 24 || network.Masked() != network || !cluster.Contains(network.Addr()) {
				t.Fatalf("the node %s has the range %s, want a /24 inside %s", name, network, cluster)
			}
			if since := time.Since(created); since > controlPlaneWithin {
				t.Errorf("the node %s got its range %v after it was created, more than %v", name, since,
					controlPlaneWithin)
			}
			return network
		}
		if time.Now().After(deadline) {
			t.Fatalf("the node %s has no range %v after it was created: %s", name, controlPlaneWithin, raw)
		}
		time.Sleep(2 * time.Second)
	}
}

// expectNoOverlap checks that no two of the ranges of nodes overlap.
func expectNoOverlap(t *testing.T, ranges map[string]netip.Prefix) {
	t.Helper()
	for a, first := range ranges {
		for b, second := range ranges {
			if a < b && first.Overlaps(second) {
				t.Errorf("the nodes %s and %s have the overlapping ranges %s and %s", a, b, first, second)
			}
		}
	}
}

// verifyNodeRanges verifies CP-114: three Node objects without a kubelet get ranges, then one of them is deleted and
// another one created, which gets a range that overlaps neither of the two that are left.
func verifyNodeRanges(t *testing.T, c controlPlaneClients) {
	t.Helper()
	names := []string{"e2e-cp114-a", "e2e-cp114-b", "e2e-cp114-c", "e2e-cp114-d"}
	t.Cleanup(func() {
		if _, err := c.admin.run("kubectl delete node --ignore-not-found " + strings.Join(names, " ")); err != nil {
			t.Logf("the nodes of the test could not be deleted: %v", err)
		}
	})

	ranges := map[string]netip.Prefix{}
	created := map[string]time.Time{}
	for _, name := range names[:3] {
		created[name] = createNode(t, c.admin, name)
	}
	for _, name := range names[:3] {
		ranges[name] = waitForNodeRange(t, c.admin, name, created[name])
	}
	expectNoOverlap(t, ranges)

	runWorkload(t, c.admin, "kubectl delete node "+names[0])
	delete(ranges, names[0])
	created[names[3]] = createNode(t, c.admin, names[3])
	ranges[names[3]] = waitForNodeRange(t, c.admin, names[3], created[names[3]])
	expectNoOverlap(t, ranges)
}

// verifyScheduler verifies CP-041.
func verifyScheduler(t *testing.T, c controlPlaneClients) {
	t.Helper()
	runWorkload(t, c.admin, "kubectl create namespace e2e-cp041")
	// The API server refuses a Pod until the ServiceAccount of its namespace exists.
	waitForWorkloadObject(t, c.admin, controlPlaneWithin+10*time.Second, "-n", "e2e-cp041",
		"serviceaccount default")
	runWorkload(t, c.admin, "kubectl -n e2e-cp041 run pending --restart=Never --image="+controlPlaneWorkloadImage)
	var pod struct {
		Metadata struct {
			CreationTimestamp time.Time `json:"creationTimestamp"`
		} `json:"metadata"`
		Status struct {
			Conditions []struct {
				Type               string    `json:"type"`
				Status             string    `json:"status"`
				Reason             string    `json:"reason"`
				LastTransitionTime time.Time `json:"lastTransitionTime"`
			} `json:"conditions"`
		} `json:"status"`
	}
	wait.Poll{What: "the Pod to get the condition PodScheduled", Within: controlPlaneWithin + 10*time.Second,
		Every: 2 * time.Second}.Until(t, func() (bool, string) {
		raw := runWorkload(t, c.admin, "kubectl -n e2e-cp041 get pod pending -o json")
		if err := json.Unmarshal([]byte(raw), &pod); err != nil {
			t.Fatalf("the Pod cannot be read: %v\n%s", err, raw)
		}
		for _, condition := range pod.Status.Conditions {
			if condition.Type != "PodScheduled" {
				continue
			}
			if condition.Status != "False" || condition.Reason != "Unschedulable" {
				t.Fatalf("the Pod has the condition PodScheduled %s with the reason %q, want False and "+
					"Unschedulable", condition.Status, condition.Reason)
			}
			if after := condition.LastTransitionTime.Sub(pod.Metadata.CreationTimestamp); after > controlPlaneWithin {
				t.Errorf("the Pod became Unschedulable %v after it was created, more than %v",
					after, controlPlaneWithin)
			}
			return true, raw
		}
		return false, raw
	})
}

// verifyLeases verifies CP-042.
func verifyLeases(t *testing.T, c controlPlaneClients) {
	t.Helper()
	components := map[string]string{"kube-controller-manager": "controller-manager", "kube-scheduler": "scheduler"}
	first := map[string]lease{}
	for name, component := range components {
		first[name] = readLease(t, c.admin, name)
		holder, _, _ := strings.Cut(first[name].Holder, "_")
		var running []string
		for _, p := range componentPods(t, component) {
			if p.Running && !p.Deleting {
				running = append(running, p.Name)
			}
		}
		if !slices.Contains(running, holder) {
			t.Errorf("the Lease %s is held by %q, which is none of the running replicas %v of the %s",
				name, first[name].Holder, running, component)
		}
	}
	// The components renew their Leases every two seconds by default.
	time.Sleep(15 * time.Second)
	for name := range components {
		second := readLease(t, c.admin, name)
		if !second.RenewTime.After(first[name].RenewTime) {
			t.Errorf("the Lease %s was not renewed in 15 seconds: renewed at %v, then at %v",
				name, first[name].RenewTime, second.RenewTime)
		}
		if second.Holder != first[name].Holder {
			t.Errorf("the Lease %s changed its holder from %q to %q while every replica ran",
				name, first[name].Holder, second.Holder)
		}
	}
}

// verifyStateInEtcd verifies CP-022.
func verifyStateInEtcd(t *testing.T, c controlPlaneClients) {
	t.Helper()
	runWorkload(t, c.admin, `
kubectl create namespace e2e-cp022
kubectl -n e2e-cp022 create configmap kept --from-literal=key=before-the-loss
`)
	value, found := getKey(t, c.other, controlPlaneEtcd, "/registry/configmaps/e2e-cp022/kept")
	// The value is encrypted (CP-212), so it is recognized by how it begins and not by the data it holds.
	if !found || !strings.HasPrefix(value, encryptedValuePrefix) {
		t.Fatalf("the etcd cluster has no key /registry/configmaps/e2e-cp022/kept with the ConfigMap "+
			"(found %v): it begins %s", found, shownValue(value))
	}

	var old []string
	for _, p := range componentPods(t, "") {
		old = append(old, p.Name)
	}
	sort.Strings(old)
	if len(old) != len(controlPlaneComponents)*controlPlaneReplicas {
		t.Fatalf("the control plane has the Pods %v, want %d", old,
			len(controlPlaneComponents)*controlPlaneReplicas)
	}
	mustOutput(t, kubectl("-n", etcdNamespace, "delete", "pods", "--wait=false", "--grace-period=0",
		"-l", controlPlaneInstanceLabel+"="+controlPlaneName))
	t.Logf("deleted every Pod of the control plane: %v", old)

	wait.Poll{What: "the Pods of the control plane to be replaced", Within: controlPlaneReplaceTimeout,
		Every: 2 * time.Second}.Until(t, func() (bool, string) {
		pods := componentPods(t, "")
		counts := map[string]int{}
		replaced := true
		for _, p := range pods {
			if slices.Contains(old, p.Name) {
				replaced = false
				continue
			}
			if p.Ready && !p.Deleting {
				counts[p.Component]++
			}
		}
		for _, component := range controlPlaneComponents {
			replaced = replaced && counts[component] == controlPlaneReplicas
		}
		if replaced {
			t.Logf("every Pod of the control plane was replaced: %v", pods)
		}
		return replaced, fmt.Sprint(pods)
	})

	// The Service may take a moment to send connections to the new replicas only.
	var out string
	var err error
	for range 30 {
		out, err = c.admin.run("kubectl -n e2e-cp022 get configmap kept -o jsonpath='{.data.key}'")
		if err == nil {
			break
		}
		time.Sleep(time.Second)
	}
	if err != nil {
		t.Fatalf("the API server does not serve the ConfigMap after every replica was replaced: %v\n%s", err, out)
	}
	if out != "before-the-loss" {
		t.Errorf("the API server serves the ConfigMap with %q after every replica was replaced, want "+
			"before-the-loss", out)
	}
}

// verifyRequestsDuringReplacement changes spec.version of the Etcd object of the control plane by a patch version,
// which replaces every member, while the client of ETCD-210 runs against the API server, and checks ETCD-239,
// ETCD-240, and ETCD-243 against what the client and the members saw.
func verifyRequestsDuringReplacement(t *testing.T, c controlPlaneClients) {
	t.Helper()
	probe := startWriteProbe(t, c.admin)
	var old []string
	for _, n := range etcdNodes(t, controlPlaneEtcd) {
		old = append(old, n.Name)
	}

	from := time.Now()
	patchEtcd(t, controlPlaneEtcd, fmt.Sprintf(`{"version": %q}`, controlPlaneEtcdOtherVersion))
	record := followChange(t, controlPlaneEtcd, c.other,
		change{replicas: controlPlaneEtcdReplicas, replaced: old, checkReplacement: true})
	until := time.Now()
	waitUntilSettledFor(t, controlPlaneEtcd, controlPlaneEtcdReplicas, changeSettleTime)
	probe.stop(t)

	results := probe.results(t)
	check := checkWriteProbe(t, probe, results, from, until, record)
	for requirement, problems := range check.problems {
		for _, problem := range problems {
			t.Errorf("%s: %s", requirement, problem)
		}
	}
	checkOneMove(t, record)
	checkWritesKept(t, probe, results)
}
