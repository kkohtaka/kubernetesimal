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

// The tests of this file verify the specification in docs/specs/etcd, with real virtual machines and a real etcd.
// They need the operator, which TestInstall installs, and the boot image in the namespace etcdNamespace, which
// hack/e2e/image.sh imports.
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
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const (
	// etcdNamespace holds the Etcd objects of the tests, and nothing else of the operator. hack/e2e/image.yaml
	// creates it, together with the boot image.
	etcdNamespace = "e2e-etcd"
	// bootImageClaim is the PersistentVolumeClaim that holds the boot image.
	bootImageClaim = "fedora"
	// etcdVersion is the version that the tests ask for. It is not the default, so that ETCD-021 shows that the
	// operator follows spec.version.
	etcdVersion = "3.5.6"
	// etcdClientImage is the image of the Pods that connect to etcd.
	etcdClientImage = "curlimages/curl:8.11.1"

	// memberReadyTimeout is how long a cluster of one member may take to become ready. The experiments of ADR 0003
	// measured less than a minute on a hosted runner.
	memberReadyTimeout = 15 * time.Minute
	// settleTime is how long a cluster has to stay as it is before the tests look at it. The first member of a
	// cluster is replaced once, right after the cluster becomes ready for the first time: see the known limitations
	// of the specification.
	settleTime = 90 * time.Second
	// deletionTimeout is how long deleting a cluster of one member may take.
	deletionTimeout = 10 * time.Minute
)

// etcdStatus is what the tests read from the status of an Etcd object.
type etcdStatus struct {
	Phase         string `json:"phase"`
	ReadyReplicas int    `json:"readyReplicas"`
	Conditions    []struct {
		Type   string `json:"type"`
		Status string `json:"status"`
	} `json:"conditions"`
}

func (s etcdStatus) condition(conditionType string) string {
	for _, c := range s.Conditions {
		if c.Type == conditionType {
			return c.Status
		}
	}
	return ""
}

// machine is a virtual machine in etcdNamespace.
type machine struct {
	Name     string
	Address  string
	Deleting bool
}

// machines lists the virtual machines in etcdNamespace. They all belong to Etcd objects of the tests.
func machines(t *testing.T) []machine {
	t.Helper()
	var list struct {
		Items []struct {
			Metadata struct {
				Name              string `json:"name"`
				DeletionTimestamp string `json:"deletionTimestamp"`
			} `json:"metadata"`
			Status struct {
				Interfaces []struct {
					IPAddress string `json:"ipAddress"`
				} `json:"interfaces"`
			} `json:"status"`
		} `json:"items"`
	}
	raw := mustOutput(t, kubectl("-n", etcdNamespace, "get", "virtualmachineinstances", "-o", "json"))
	if err := json.Unmarshal([]byte(raw), &list); err != nil {
		t.Fatal(err)
	}
	var result []machine
	for _, item := range list.Items {
		m := machine{Name: item.Metadata.Name, Deleting: item.Metadata.DeletionTimestamp != ""}
		if len(item.Status.Interfaces) > 0 {
			m.Address = item.Status.Interfaces[0].IPAddress
		}
		result = append(result, m)
	}
	return result
}

// exists tells whether an object exists. It fails the test when kubectl fails for another reason.
func exists(t *testing.T, args ...string) bool {
	t.Helper()
	out, err := output(kubectl(append([]string{"-n", etcdNamespace, "get", "--ignore-not-found", "-o", "name"},
		args...)...))
	if err != nil {
		t.Fatalf("kubectl get %s failed: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(out) != ""
}

// createEtcd creates an Etcd object in etcdNamespace, with the boot image and a login password.
func createEtcd(t *testing.T, name string, replicas int) {
	t.Helper()
	password := fmt.Sprintf(`{"apiVersion": "v1", "kind": "Secret",
		"metadata": {"name": "%s-password", "namespace": %q},
		"stringData": {"password": "fedora"}}`, name, etcdNamespace)
	etcd := fmt.Sprintf(`{"apiVersion": "kubernetesimal.kkohtaka.org/v1alpha1", "kind": "Etcd",
		"metadata": {"name": %q, "namespace": %q},
		"spec": {"version": %q, "replicas": %d,
			"imagePersistentVolumeClaimRef": {"name": %q},
			"loginPasswordSecretKeySelector": {"name": "%s-password", "key": "password"}}}`,
		name, etcdNamespace, etcdVersion, replicas, bootImageClaim, name)
	for _, object := range []string{password, etcd} {
		apply := kubectl("apply", "-f", "-")
		apply.Stdin = strings.NewReader(object)
		mustOutput(t, apply)
	}
}

// readEtcdStatus reads the status of an Etcd object in etcdNamespace.
func readEtcdStatus(t *testing.T, name string) etcdStatus {
	t.Helper()
	var status etcdStatus
	raw := mustOutput(t, kubectl("-n", etcdNamespace, "get", "etcd", name, "-o", "jsonpath={.status}"))
	if strings.TrimSpace(raw) == "" {
		return status
	}
	if err := json.Unmarshal([]byte(raw), &status); err != nil {
		t.Fatalf("the status of the Etcd object %s cannot be read: %v\n%s", name, err, raw)
	}
	return status
}

// waitUntilSettled waits until an Etcd object reports that all its replicas are ready, and has stayed so for
// settleTime with the same running virtual machines. It returns those virtual machines.
func waitUntilSettled(t *testing.T, name string, replicas int) []machine {
	t.Helper()
	deadline := time.Now().Add(memberReadyTimeout + settleTime)
	var (
		since    time.Time
		previous string
		report   time.Time
	)
	for {
		status := readEtcdStatus(t, name)
		current := machines(t)
		var names []string
		settled := status.Phase == "Running" && status.ReadyReplicas == replicas &&
			status.condition("Ready") == "True" && len(current) == replicas
		for _, m := range current {
			names = append(names, m.Name)
			settled = settled && !m.Deleting && m.Address != ""
		}
		state := fmt.Sprintf("phase %q, %d ready replicas, condition Ready %q, virtual machines %v",
			status.Phase, status.ReadyReplicas, status.condition("Ready"), names)
		switch {
		case !settled:
			since = time.Time{}
		case since.IsZero() || state != previous:
			since = time.Now()
		case time.Since(since) >= settleTime:
			t.Logf("the Etcd object %s has settled: %s", name, state)
			return current
		}
		previous = state
		if time.Since(report) >= time.Minute {
			report = time.Now()
			t.Logf("waiting for the Etcd object %s to settle: %s", name, state)
		}
		if time.Now().After(deadline) {
			t.Fatalf("the Etcd object %s did not settle with %d ready replicas within %v: %s",
				name, replicas, memberReadyTimeout+settleTime, state)
		}
		time.Sleep(5 * time.Second)
	}
}

// runClient runs a shell script in a Pod in etcdNamespace, with the given Secrets mounted under /secrets/<name>, and
// returns what it printed.
func runClient(t *testing.T, script string, secrets ...string) string {
	t.Helper()
	name := fmt.Sprintf("etcd-client-%d", time.Now().UnixNano())
	var volumes, mounts []string
	for _, secret := range secrets {
		volumes = append(volumes, fmt.Sprintf(`{"name": %q, "secret": {"secretName": %q}}`, secret, secret))
		mounts = append(mounts, fmt.Sprintf(`{"name": %q, "mountPath": "/secrets/%s", "readOnly": true}`,
			secret, secret))
	}
	encodedScript, err := json.Marshal(script)
	if err != nil {
		t.Fatal(err)
	}
	pod := fmt.Sprintf(`{"apiVersion": "v1", "kind": "Pod",
		"metadata": {"name": %q, "namespace": %q},
		"spec": {"restartPolicy": "Never",
			"containers": [{"name": "client", "image": %q, "command": ["sh", "-c", %s],
				"volumeMounts": [%s]}],
			"volumes": [%s]}}`,
		name, etcdNamespace, etcdClientImage, encodedScript, strings.Join(mounts, ","), strings.Join(volumes, ","))
	apply := kubectl("apply", "-f", "-")
	apply.Stdin = strings.NewReader(pod)
	mustOutput(t, apply)
	t.Cleanup(func() {
		_, _ = output(kubectl("-n", etcdNamespace, "delete", "pod", name, "--wait=false"))
	})
	// The log is read after the client has finished: attaching to it loses the end of what it prints.
	mustOutput(t, kubectl("-n", etcdNamespace, "wait", "pod", name,
		"--for=jsonpath={.status.phase}=Succeeded", "--timeout=5m"))
	out := mustOutput(t, kubectl("-n", etcdNamespace, "logs", name, "--tail=-1"))
	t.Logf("the client reported:\n%s", out)
	return out
}

// createForeignClientSecret creates a Secret of the type kubernetes.io/tls with a client certificate that a
// certificate authority of its own signed, which no Etcd object knows.
func createForeignClientSecret(t *testing.T, name string) {
	t.Helper()
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	caTemplate := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "foreign-ca"},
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
	clientKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	clientTemplate := &x509.Certificate{
		SerialNumber: big.NewInt(2),
		Subject:      pkix.Name{CommonName: "root"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}
	clientDER, err := x509.CreateCertificate(rand.Reader, clientTemplate, ca, &clientKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	clientKeyDER, err := x509.MarshalECPrivateKey(clientKey)
	if err != nil {
		t.Fatal(err)
	}

	dir := t.TempDir()
	certFile, keyFile := filepath.Join(dir, "tls.crt"), filepath.Join(dir, "tls.key")
	if err := os.WriteFile(certFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: clientDER}),
		0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyFile, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: clientKeyDER}),
		0o600); err != nil {
		t.Fatal(err)
	}
	_, _ = output(kubectl("-n", etcdNamespace, "delete", "secret", name, "--ignore-not-found"))
	mustOutput(t, kubectl("-n", etcdNamespace, "create", "secret", "tls", name,
		"--cert", certFile, "--key", keyFile))
}

// curlCommand is a request with curl that prints one line: the label and the response, or the label and FAILED.
// The members' server certificates are not verified, because the operator does not verify them either: see the
// known limitations of the specification. What is verified here is the client side.
func curlCommand(label, url, clientSecret string) string {
	credentials := ""
	if clientSecret != "" {
		credentials = fmt.Sprintf("--cert /secrets/%[1]s/tls.crt --key /secrets/%[1]s/tls.key ", clientSecret)
	}
	return fmt.Sprintf(`if response=$(curl -sS -k --max-time 10 %s%s 2>&1); then echo "%s OK ${response}"; `+
		`else echo "%s FAILED ${response}"; fi`+"\n", credentials, url, label, label)
}

// responseOf finds the line that a curlCommand with the label printed, and returns whether the request succeeded and
// what it printed.
func responseOf(t *testing.T, out, label string) (bool, string) {
	t.Helper()
	for _, line := range strings.Split(out, "\n") {
		if response, ok := strings.CutPrefix(line, label+" OK "); ok {
			return true, response
		}
		if response, ok := strings.CutPrefix(line, label+" FAILED "); ok {
			return false, response
		}
	}
	t.Fatalf("the client printed nothing for %s", label)
	return false, ""
}

// verifyClientAuthentication checks ETCD-015 on every member: it accepts the client certificate of the Etcd object
// and refuses a connection without a certificate or with one of another authority.
func verifyClientAuthentication(t *testing.T, members []machine, clientSecret string) {
	t.Helper()
	const foreignSecret = "foreign-client"
	createForeignClientSecret(t, foreignSecret)
	var script strings.Builder
	for _, m := range members {
		url := fmt.Sprintf("https://%s:2379/health", m.Address)
		script.WriteString(curlCommand("CLIENT "+m.Name, url, clientSecret))
		script.WriteString(curlCommand("NONE "+m.Name, url, ""))
		script.WriteString(curlCommand("FOREIGN "+m.Name, url, foreignSecret))
	}
	out := runClient(t, script.String(), clientSecret, foreignSecret)
	for _, m := range members {
		// Without this, a refused connection could also mean that nothing listens.
		if ok, response := responseOf(t, out, "CLIENT "+m.Name); !ok {
			t.Errorf("the member %s did not accept the client certificate: %s", m.Name, response)
		}
		if ok, response := responseOf(t, out, "NONE "+m.Name); ok {
			t.Errorf("the member %s accepted a connection without a certificate: %s", m.Name, response)
		}
		if ok, response := responseOf(t, out, "FOREIGN "+m.Name); ok {
			t.Errorf("the member %s accepted a certificate of another authority: %s", m.Name, response)
		}
	}
}

// verifyVersions checks ETCD-021: every member answers with the version of spec.version.
func verifyVersions(t *testing.T, members []machine, clientSecret string) {
	t.Helper()
	var script strings.Builder
	for _, m := range members {
		script.WriteString(curlCommand("VERSION "+m.Name, fmt.Sprintf("https://%s:2379/version", m.Address),
			clientSecret))
	}
	out := runClient(t, script.String(), clientSecret)
	for _, m := range members {
		ok, response := responseOf(t, out, "VERSION "+m.Name)
		if !ok {
			t.Errorf("the version of the member %s cannot be read: %s", m.Name, response)
			continue
		}
		var version struct {
			Server string `json:"etcdserver"`
		}
		if err := json.Unmarshal([]byte(response), &version); err != nil {
			t.Errorf("the member %s answered with something other than a version: %v\n%s", m.Name, err, response)
			continue
		}
		if version.Server != etcdVersion {
			t.Errorf("the member %s runs etcd %q, want %q", m.Name, version.Server, etcdVersion)
		}
	}
}

// verifyClusterService checks ETCD-031: the cluster Service of the Etcd object name reaches a healthy member.
func verifyClusterService(t *testing.T, name, clientSecret string) {
	t.Helper()
	url := fmt.Sprintf("https://%s.%s.svc:2379/health", name, etcdNamespace)
	out := runClient(t, curlCommand("SERVICE", url, clientSecret), clientSecret)
	ok, response := responseOf(t, out, "SERVICE")
	if !ok {
		t.Fatalf("the cluster Service did not answer: %s", response)
	}
	var health struct {
		Health string `json:"health"`
	}
	if err := json.Unmarshal([]byte(response), &health); err != nil {
		t.Fatalf("the cluster Service answered with something other than the health of a member: %v\n%s",
			err, response)
	}
	if health.Health != "true" {
		t.Errorf("the member behind the cluster Service is not healthy: %s", response)
	}
}

// verifyDeletion checks ETCD-070: deleting the Etcd object name deletes its virtual machines, its cluster
// Service, and its Secrets, and the object is gone only after the virtual machines.
func verifyDeletion(t *testing.T, name string) {
	t.Helper()
	secrets := []string{"ca-" + name, "api-client-" + name, "ssh-keypair-" + name}
	for _, secret := range secrets {
		if !exists(t, "secret", secret) {
			t.Fatalf("the Secret %s does not exist before the deletion, so its deletion shows nothing", secret)
		}
	}
	if !exists(t, "service", name) {
		t.Fatal("the cluster Service does not exist before the deletion, so its deletion shows nothing")
	}

	mustOutput(t, kubectl("-n", etcdNamespace, "delete", "etcd", name, "--wait=false"))

	// The order is checked by looking often. The operator waits for its children in steps of several seconds,
	// so the object outlives the virtual machines by much longer than one look.
	deadline := time.Now().Add(deletionTimeout)
	for {
		etcdExists := exists(t, "etcd", name)
		remaining := machines(t)
		if !etcdExists && len(remaining) > 0 {
			t.Fatalf("the Etcd object is gone while virtual machines still exist: %v", remaining)
		}
		if !etcdExists {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the Etcd object was not gone within %v. Virtual machines: %v", deletionTimeout, remaining)
		}
		time.Sleep(time.Second)
	}

	// The Service goes with its owner, through the garbage collector, which may take a moment.
	deadline = time.Now().Add(2 * time.Minute)
	for {
		var left []string
		if exists(t, "service", name) {
			left = append(left, "Service/"+name)
		}
		for _, secret := range secrets {
			if exists(t, "secret", secret) {
				left = append(left, "Secret/"+secret)
			}
		}
		if len(left) == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("these objects still exist two minutes after the Etcd object is gone: %v", left)
		}
		time.Sleep(5 * time.Second)
	}
}

// TestEtcdOneMember creates an etcd cluster of one member, connects to it, and deletes it.
func TestEtcdOneMember(t *testing.T) {
	const name = "one"
	clientSecret := "api-client-" + name

	createEtcd(t, name, 1)
	members := waitUntilSettled(t, name, 1)

	t.Run("[ETCD-015] a member accepts the client certificate, and refuses a connection without a certificate or "+
		"with one of another authority", func(t *testing.T) {
		verifyClientAuthentication(t, members, clientSecret)
	})

	t.Run("[ETCD-021] every member runs the etcd version of spec.version", func(t *testing.T) {
		verifyVersions(t, members, clientSecret)
	})

	t.Run("[ETCD-031] a client that connects to the cluster Service with the client certificate reaches a ready "+
		"member", func(t *testing.T) {
		verifyClusterService(t, name, clientSecret)
	})

	t.Run("[ETCD-070] deleting the Etcd object deletes the virtual machine, the cluster Service, and the Secrets, "+
		"and the object is gone only after the virtual machine", func(t *testing.T) {
		verifyDeletion(t, name)
	})
}
