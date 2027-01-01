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
// They need the operator, which TestInstall installs. The virtual machines boot from the containerDisk of the boot
// image that E2E_BOOT_IMAGE selects, see bootImageDockerfile.
package e2e

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/kkohtaka/kubernetesimal/test/e2e/wait"
)

const (
	// etcdNamespace holds the Etcd objects of the tests, and nothing else of the operator. applyEtcd creates it.
	etcdNamespace = "e2e-etcd"

	// etcdVersion is the version that the tests ask for. It is not the default, so that ETCD-021 shows that the
	// operator follows spec.version.
	etcdVersion = "3.5.6"
	// etcdClientImage is the image of the Pods that connect to etcd.
	etcdClientImage = "curlimages/curl:8.11.1"
	// sshClientImage is the image of the Pods that connect to the SSH servers of members. It has ssh-keyscan.
	sshClientImage = "alpine/git:v2.47.2"

	// memberReadyTimeout is how long a cluster of one member may take to become ready. The experiments of ADR 0003
	// measured less than a minute on a hosted runner.
	memberReadyTimeout = 15 * time.Minute
	// settleTime is how long a cluster has to stay as it is before the tests look at it. It shows that no change of the
	// members starts once the cluster has its members: the operator used to replace the first member of every cluster
	// right after the cluster had become ready for the first time, which it no longer does (ETCD-028).
	settleTime = 90 * time.Second
	// deletionTimeout is how long deleting a cluster may take.
	deletionTimeout = 10 * time.Minute
	// scaleUpTimeout is how long adding two members to a cluster of one may take. The experiments of ADR 0003
	// measured less than a minute for a member on a hosted runner, and members are added one at a time.
	scaleUpTimeout = 15 * time.Minute
	// partOfLabel is the label of an EtcdNode object whose value is the name of its Etcd object.
	partOfLabel = "app.kubernetes.io/part-of"
)

// etcdStatus is what the tests read from the status of an Etcd object.
type etcdStatus struct {
	Phase         string `json:"phase"`
	ReadyReplicas int    `json:"readyReplicas"`
	Conditions    []struct {
		Type   string `json:"type"`
		Status string `json:"status"`
		Reason string `json:"reason"`
	} `json:"conditions"`
	Initialization struct {
		BecameReady bool `json:"becameReady"`
	} `json:"initialization"`
}

func (s etcdStatus) condition(conditionType string) string {
	for _, c := range s.Conditions {
		if c.Type == conditionType {
			return c.Status
		}
	}
	return ""
}

// reason returns the reason of a condition.
func (s etcdStatus) reason(conditionType string) string {
	for _, c := range s.Conditions {
		if c.Type == conditionType {
			return c.Reason
		}
	}
	return ""
}

// machine is a virtual machine in etcdNamespace.
type machine struct {
	Name     string
	UID      string
	Address  string
	Deleting bool
	Created  time.Time
}

// etcdMachineSelector selects the virtual machines of etcd members. The operator labels them so; the virtual machines
// of the nodes of a node pool have the name of their NodePool object under the same label instead.
const etcdMachineSelector = partOfLabel + "=etcd"

// machines lists the virtual machines of the etcd members in etcdNamespace. They all belong to Etcd objects of the
// tests.
func machines(t *testing.T) []machine {
	t.Helper()
	return machinesWith(t, etcdMachineSelector)
}

// machinesWith lists the virtual machines in etcdNamespace that a label selector selects.
func machinesWith(t *testing.T, selector string) []machine {
	t.Helper()
	raw := mustOutput(t, kubectl("-n", etcdNamespace, "get", "virtualmachineinstances", "-l", selector, "-o", "json"))
	result, err := parseMachines(raw)
	if err != nil {
		t.Fatal(err)
	}
	return result
}

// parseMachines reads the virtual machines of a list of VirtualMachineInstances in JSON.
func parseMachines(raw string) ([]machine, error) {
	var list struct {
		Items []struct {
			Metadata struct {
				Name              string    `json:"name"`
				UID               string    `json:"uid"`
				CreationTimestamp time.Time `json:"creationTimestamp"`
				DeletionTimestamp string    `json:"deletionTimestamp"`
			} `json:"metadata"`
			Status struct {
				Interfaces []struct {
					IPAddress string `json:"ipAddress"`
				} `json:"interfaces"`
			} `json:"status"`
		} `json:"items"`
	}
	if err := json.Unmarshal([]byte(raw), &list); err != nil {
		return nil, err
	}
	var result []machine
	for _, item := range list.Items {
		m := machine{
			Name:     item.Metadata.Name,
			UID:      item.Metadata.UID,
			Deleting: item.Metadata.DeletionTimestamp != "",
			Created:  item.Metadata.CreationTimestamp,
		}
		if len(item.Status.Interfaces) > 0 {
			m.Address = item.Status.Interfaces[0].IPAddress
		}
		result = append(result, m)
	}
	return result, nil
}

// machineRecord holds every virtual machine of etcd members that a test saw, by UID.
type machineRecord struct {
	mu   sync.Mutex
	seen map[string]machine
}

func newMachineRecord() *machineRecord {
	return &machineRecord{seen: map[string]machine{}}
}

func (r *machineRecord) add(machines []machine) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, m := range machines {
		if _, ok := r.seen[m.UID]; !ok {
			r.seen[m.UID] = m
		}
	}
}

// machines returns the virtual machines of the record, by name.
func (r *machineRecord) machines() []machine {
	r.mu.Lock()
	defer r.mu.Unlock()
	var result []machine
	for _, m := range r.seen {
		result = append(result, m)
	}
	sort.Slice(result, func(i, j int) bool { return result[i].Name < result[j].Name })
	return result
}

// recordMachines records the virtual machines of etcd members every five seconds, from now until the function that
// it returns is called, and returns the record.
func recordMachines(t *testing.T) func() *machineRecord {
	t.Helper()
	record := newMachineRecord()
	record.add(machines(t))
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-stop:
				return
			case <-time.After(5 * time.Second):
			}
			raw, err := output(kubectl("-n", etcdNamespace, "get", "virtualmachineinstances", "-l",
				etcdMachineSelector, "-o", "json"))
			if err != nil {
				continue
			}
			if current, err := parseMachines(raw); err == nil {
				record.add(current)
			}
		}
	}()
	var once sync.Once
	finish := func() *machineRecord {
		once.Do(func() {
			close(stop)
			<-done
			record.add(machines(t))
		})
		return record
	}
	t.Cleanup(func() { finish() })
	return finish
}

// verifyOnlyMembers reports every virtual machine of a record that is not one of the members of a cluster: creating a
// cluster, or adding members to it, creates no virtual machine of a member that does not stay (ETCD-028).
func verifyOnlyMembers(t *testing.T, record *machineRecord, members []machine) {
	t.Helper()
	kept := map[string]bool{}
	var names []string
	for _, m := range members {
		kept[m.UID] = true
		names = append(names, m.Name)
	}
	seen := record.machines()
	for _, m := range seen {
		if !kept[m.UID] {
			t.Errorf("the virtual machine %s (UID %s) was created and is not one of the members %v", m.Name, m.UID,
				names)
		}
	}
	if len(seen) != len(members) {
		t.Errorf("%d virtual machines were seen for the %d members %v", len(seen), len(members), names)
	}
}

// etcdNode is an EtcdNode object, which stands for one member.
type etcdNode struct {
	Name     string
	Ready    bool
	Deleting bool
	// DeletionTimestamp is when the deletion was requested, to the second, if it was.
	DeletionTimestamp time.Time
}

// etcdNodes lists the EtcdNode objects of the Etcd object name.
func etcdNodes(t *testing.T, name string) []etcdNode {
	t.Helper()
	var list struct {
		Items []struct {
			Metadata struct {
				Name              string `json:"name"`
				DeletionTimestamp string `json:"deletionTimestamp"`
			} `json:"metadata"`
			Status struct {
				Conditions []struct {
					Type   string `json:"type"`
					Status string `json:"status"`
				} `json:"conditions"`
			} `json:"status"`
		} `json:"items"`
	}
	raw := mustOutput(t, kubectl("-n", etcdNamespace, "get", "etcdnodes", "-l", partOfLabel+"="+name, "-o", "json"))
	if err := json.Unmarshal([]byte(raw), &list); err != nil {
		t.Fatal(err)
	}
	var result []etcdNode
	for _, item := range list.Items {
		n := etcdNode{Name: item.Metadata.Name, Deleting: item.Metadata.DeletionTimestamp != ""}
		if n.Deleting {
			deletion, err := time.Parse(time.RFC3339, item.Metadata.DeletionTimestamp)
			if err != nil {
				t.Fatalf("the deletion timestamp of the EtcdNode object %s cannot be read: %v", n.Name, err)
			}
			n.DeletionTimestamp = deletion
		}
		for _, c := range item.Status.Conditions {
			if c.Type == "Ready" {
				n.Ready = c.Status == "True"
			}
		}
		result = append(result, n)
	}
	return result
}

// createEtcd creates an Etcd object in etcdNamespace, with the boot image and a login password.
func createEtcd(t *testing.T, name string, replicas int) {
	t.Helper()
	createEtcdOfVersion(t, name, etcdVersion, replicas)
}

// createEtcdOfVersion is createEtcd with the given etcd version instead of etcdVersion.
func createEtcdOfVersion(t *testing.T, name, version string, replicas int) {
	t.Helper()
	applyEtcd(t, name, version, replicas, true, "")
}

// createEtcdOfSize is createEtcd with spec.virtualMachine of the given number of virtual CPUs and memory.
func createEtcdOfSize(t *testing.T, name string, replicas, cpus int, memory string) {
	t.Helper()
	applyEtcd(t, name, etcdVersion, replicas, true, sizeSpec(cpus, memory))
}

// createEtcdWithoutPassword is createEtcd without spec.loginPasswordSecretKeySelector.
func createEtcdWithoutPassword(t *testing.T, name string, replicas int) {
	t.Helper()
	applyEtcd(t, name, etcdVersion, replicas, false, "")
}

// applyEtcd creates an Etcd object in etcdNamespace, and the namespace if it does not exist yet. The object names the
// containerDisk of bootImage in spec.bootImage, and asks for a data disk of dataDiskSize. When withPassword is set, it also creates a Secret <name>-password with
// loginPassword that spec.loginPasswordSecretKeySelector names. extra is a fragment of JSON with more fields of the
// spec, each after a comma, or empty.
func applyEtcd(t *testing.T, name, version string, replicas int, withPassword bool, extra string) {
	t.Helper()
	objects := []string{fmt.Sprintf(`{"apiVersion": "v1", "kind": "Namespace", "metadata": {"name": %q}}`,
		etcdNamespace)}
	selector := ""
	if withPassword {
		objects = append(objects, fmt.Sprintf(`{"apiVersion": "v1", "kind": "Secret",
		"metadata": {"name": "%s-password", "namespace": %q},
		"stringData": {"password": %q}}`, name, etcdNamespace, loginPassword))
		selector = fmt.Sprintf(`,
			"loginPasswordSecretKeySelector": {"name": "%s-password", "key": "password"}`, name)
	}
	objects = append(objects, fmt.Sprintf(`{"apiVersion": "kubernetesimal.kkohtaka.org/v1alpha1", "kind": "Etcd",
		"metadata": {"name": %q, "namespace": %q},
		"spec": {"version": %q, "replicas": %d,
			"bootImage": {"containerDisk": {"image": %q}},
			"dataDisk": {"size": %q}%s%s}}`,
		name, etcdNamespace, version, replicas, bootImage(t), dataDiskSize, selector, extra))
	for _, object := range objects {
		apply := kubectl("apply", "-f", "-")
		apply.Stdin = strings.NewReader(object)
		mustOutput(t, apply)
	}
}

// bootImageDockerfile returns the Dockerfile that names the boot image of the virtual machines in its FROM line, by
// tag and digest, which is the one place where the image is pinned, and Dependabot proposes its updates. It is
// hack/e2e/boot-image/Dockerfile, the reference image of docs/specs/etcd/plan.md, when E2E_BOOT_IMAGE is empty, and
// hack/e2e/boot-image-<name>/Dockerfile, a second image, when it names one.
func bootImageDockerfile() string {
	if name := os.Getenv("E2E_BOOT_IMAGE"); name != "" {
		return "hack/e2e/boot-image-" + name + "/Dockerfile"
	}
	return "hack/e2e/boot-image/Dockerfile"
}

// bootImage returns the reference of the boot image of the virtual machines, as the FROM line of bootImageDockerfile
// names it: with its tag and its digest, which ETCD-008 accepts.
func bootImage(t *testing.T) string {
	t.Helper()
	dockerfile := bootImageDockerfile()
	data, err := os.ReadFile(filepath.Join(repositoryRoot, dockerfile))
	if err != nil {
		t.Fatalf("E2E_BOOT_IMAGE=%s names no boot image: %v", os.Getenv("E2E_BOOT_IMAGE"), err)
	}
	for _, line := range strings.Split(string(data), "\n") {
		if fields := strings.Fields(line); len(fields) >= 2 && fields[0] == "FROM" {
			return fields[1]
		}
	}
	t.Fatalf("%s names no image in a FROM line", dockerfile)
	return ""
}

// verifyBootImage checks ETCD-027 on the virtual machines of members: each boots from a containerDisk with exactly
// the reference of bootImage, attached as its first disk, and has no volume of a PersistentVolumeClaim but the claim
// data-<member> of its data disk (ETCD-172), so that what a member writes to its boot disk is not written to the image.
func verifyBootImage(t *testing.T, members []machine) {
	t.Helper()
	want := bootImage(t)
	for _, m := range members {
		var vmi struct {
			Spec struct {
				Domain struct {
					Devices struct {
						Disks []struct {
							Name string `json:"name"`
						} `json:"disks"`
					} `json:"devices"`
				} `json:"domain"`
				Volumes []struct {
					Name          string `json:"name"`
					ContainerDisk *struct {
						Image string `json:"image"`
					} `json:"containerDisk"`
					Ephemeral             any `json:"ephemeral"`
					PersistentVolumeClaim *struct {
						ClaimName string `json:"claimName"`
					} `json:"persistentVolumeClaim"`
					DataVolume any `json:"dataVolume"`
				} `json:"volumes"`
			} `json:"spec"`
		}
		raw := mustOutput(t, kubectl("-n", etcdNamespace, "get", "virtualmachineinstance", m.Name, "-o", "json"))
		if err := json.Unmarshal([]byte(raw), &vmi); err != nil {
			t.Fatalf("the virtual machine %s cannot be read: %v", m.Name, err)
		}
		var disks []string
		for _, v := range vmi.Spec.Volumes {
			if v.PersistentVolumeClaim != nil && v.PersistentVolumeClaim.ClaimName == dataDiskClaimOf(m.Name) {
				continue
			}
			if v.Ephemeral != nil || v.PersistentVolumeClaim != nil || v.DataVolume != nil {
				t.Errorf("the virtual machine %s has the volume %s of a PersistentVolumeClaim", m.Name, v.Name)
			}
			if v.ContainerDisk == nil {
				continue
			}
			disks = append(disks, v.Name)
			if v.ContainerDisk.Image != want {
				t.Errorf("the virtual machine %s boots from %s, not %s", m.Name, v.ContainerDisk.Image, want)
			}
		}
		if len(disks) != 1 {
			t.Errorf("the virtual machine %s has %d containerDisk volumes %v, not one", m.Name, len(disks), disks)
			continue
		}
		if d := vmi.Spec.Domain.Devices.Disks; len(d) == 0 || d[0].Name != disks[0] {
			t.Errorf("the first disk of the virtual machine %s is not the containerDisk %s", m.Name, disks[0])
		}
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

// waitUntilSettled waits until an Etcd object reports that all its replicas are ready, with the conditions Ready and
// MembersHealthy True, and has stayed so for settleTime with the same running virtual machines. It returns those
// virtual machines.
func waitUntilSettled(t *testing.T, name string, replicas int) []machine {
	t.Helper()
	return waitUntilSettledFor(t, name, replicas, settleTime)
}

// waitUntilSettledRecording is waitUntilSettled that also returns a record of every virtual machine of etcd members
// that it saw while it waited.
func waitUntilSettledRecording(t *testing.T, name string, replicas int) ([]machine, *machineRecord) {
	t.Helper()
	record := newMachineRecord()
	return settleRecording(t, name, replicas, settleTime, record), record
}

// waitUntilSettledFor is waitUntilSettled that waits for the time settle instead of settleTime.
func waitUntilSettledFor(t *testing.T, name string, replicas int, settle time.Duration) []machine {
	t.Helper()
	return settleRecording(t, name, replicas, settle, nil)
}

// settleRecording is waitUntilSettledFor that adds every virtual machine that it sees to a record, unless the record
// is nil.
func settleRecording(t *testing.T, name string, replicas int, settle time.Duration, record *machineRecord) []machine {
	t.Helper()
	start := time.Now()
	var (
		since    time.Time
		previous string
		result   []machine
	)
	wait.Poll{What: fmt.Sprintf("the Etcd object %s to settle with %d ready replicas", name, replicas),
		Within: memberReadyTimeout + settle, Every: 5 * time.Second}.Until(t, func() (bool, string) {
		status := readEtcdStatus(t, name)
		current := machines(t)
		if record != nil {
			record.add(current)
		}
		var names []string
		settled := status.Phase == "Running" && status.ReadyReplicas == replicas &&
			status.condition("Ready") == "True" && status.condition("MembersHealthy") == "True" &&
			status.reason("Ready") == "HealthCheckSucceeded" && status.reason("MembersHealthy") == "MembersHealthy" &&
			status.Initialization.BecameReady && len(current) == replicas
		for _, m := range current {
			names = append(names, m.Name)
			settled = settled && !m.Deleting && m.Address != ""
		}
		state := fmt.Sprintf("phase %q, %d ready replicas, condition Ready %q (%s), condition MembersHealthy %q (%s), "+
			"became ready %v, virtual machines %v",
			status.Phase, status.ReadyReplicas, status.condition("Ready"), status.reason("Ready"),
			status.condition("MembersHealthy"), status.reason("MembersHealthy"), status.Initialization.BecameReady, names)
		switch {
		case !settled:
			since = time.Time{}
		case since.IsZero() || state != previous:
			since = time.Now()
		case time.Since(since) >= settle:
			t.Logf("the Etcd object %s has settled at %s, %s after the wait started: %s", name,
				time.Now().UTC().Format(time.TimeOnly), time.Since(start).Round(time.Second), state)
			result = current
			return true, state
		}
		previous = state
		return false, state
	})
	return result
}

// runClient runs a shell script in a Pod of the image etcdClientImage in etcdNamespace, with the given Secrets mounted
// under /secrets/<name>, and returns what it printed.
func runClient(t *testing.T, script string, secrets ...string) string {
	t.Helper()
	return runPod(t, etcdClientImage, script, secrets...)
}

// runPod runs a shell script in a Pod of an image in etcdNamespace, with the given Secrets mounted under
// /secrets/<name>, and returns what it printed.
func runPod(t *testing.T, image, script string, secrets ...string) string {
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
		name, etcdNamespace, image, encodedScript, strings.Join(mounts, ","), strings.Join(volumes, ","))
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

// target is a URL of etcd on port 2379, together with what curl verifies the certificate of the server with.
type target struct {
	// host is the name in the URL. The certificate of the server has to be valid for it.
	host string
	// address is the address that curl connects to instead of resolving host, unless it is empty.
	address string
	// path is the path in the URL.
	path string
	// caSecret is the Secret ca-<name> of ETCD-010, whose certificate authority alone is trusted to have signed the
	// certificate of the server. It has to be mounted where the request runs.
	caSecret string
}

// caSecretOf is the Secret of the certificate authority of the Etcd object name.
func caSecretOf(name string) string {
	return "ca-" + name
}

// clusterTarget is path on the cluster Service of the Etcd object name, under the name <name>.<namespace>.svc.
func clusterTarget(name, path string) target {
	return target{host: fmt.Sprintf("%s.%s.svc", name, etcdNamespace), path: path, caSecret: caSecretOf(name)}
}

// memberTarget is path on the member of the Etcd object name, at the address of its virtual machine, under the name
// <member>.<namespace>.svc. The name of a member is the name of its EtcdNode object, of its Service, and of its
// virtual machine.
func memberTarget(name, member, address, path string) target {
	return target{
		host:     fmt.Sprintf("%s.%s.svc", member, etcdNamespace),
		address:  address,
		path:     path,
		caSecret: caSecretOf(name),
	}
}

// curlCommand is a request with curl that prints one line: the label and the response, or the label and FAILED.
// curl verifies the certificate of the server with the certificate authority of the target only, and for the name of
// the target.
func curlCommand(label string, to target, clientSecret string) string {
	return curlPostCommand(label, to, clientSecret, "")
}

// curlPostCommand is a curlCommand that posts data, unless data is empty. data must not contain a single quote.
func curlPostCommand(label string, to target, clientSecret, data string) string {
	options := curlOptions(to, clientSecret)
	if data != "" {
		options += fmt.Sprintf("--data '%s' ", data)
	}
	return fmt.Sprintf(`if response=$(curl -sS --max-time 10 %shttps://%s:2379%s 2>&1); then `+
		`echo "%s OK ${response}"; else echo "%s FAILED ${response}"; fi`+"\n",
		options, to.host, to.path, label, label)
}

// curlOptions are the options of curl that make a request to the target with the client certificate of clientSecret,
// unless it is empty.
func curlOptions(to target, clientSecret string) string {
	options := fmt.Sprintf("--cacert /secrets/%s/tls.crt ", to.caSecret)
	if to.address != "" {
		address := to.address
		if strings.Contains(address, ":") {
			address = "[" + address + "]"
		}
		options += fmt.Sprintf("--resolve %s:2379:%s ", to.host, address)
	}
	if clientSecret != "" {
		options += fmt.Sprintf("--cert /secrets/%[1]s/tls.crt --key /secrets/%[1]s/tls.key ", clientSecret)
	}
	return options
}

// curlCertificatesCommand is a request with curl to the target that prints, between the lines "<label> BEGIN" and
// "<label> END", what curl reports of the certificates that the server presented, the server's own first.
func curlCertificatesCommand(label string, to target, clientSecret string) string {
	return fmt.Sprintf(`echo "%s BEGIN"; curl -sS --max-time 10 -o /dev/null -w '%%{certs}' %shttps://%s:2379%s 2>&1; `+
		`echo; echo "%s END"`+"\n", label, curlOptions(to, clientSecret), to.host, to.path, label)
}

// presentedCertificate finds what a curlCertificatesCommand with the label printed, and returns the first certificate
// in it, which is the one of the server.
func presentedCertificate(out, label string) (*x509.Certificate, error) {
	_, rest, found := strings.Cut(out, label+" BEGIN\n")
	if !found {
		return nil, fmt.Errorf("the client printed nothing for %s", label)
	}
	report, _, found := strings.Cut(rest, label+" END")
	if !found {
		return nil, fmt.Errorf("the client printed no end for %s", label)
	}
	// curl writes each certificate after "Cert:" on the same line, where pem.Decode does not look for it.
	start := strings.Index(report, "-----BEGIN CERTIFICATE-----")
	if start < 0 {
		return nil, fmt.Errorf("curl reported no certificate for %s: %s", label, report)
	}
	block, _ := pem.Decode([]byte(report[start:]))
	if block == nil {
		return nil, fmt.Errorf("the certificate that curl reported for %s cannot be decoded: %s", label, report)
	}
	return x509.ParseCertificate(block.Bytes)
}

// readCACertificate reads the certificate of the certificate authority of ETCD-010 from the Secret ca-<name>.
func readCACertificate(t *testing.T, name string) *x509.Certificate {
	t.Helper()
	encoded := mustOutput(t, kubectl("-n", etcdNamespace, "get", "secret", caSecretOf(name),
		"-o", `jsonpath={.data.tls\.crt}`))
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(encoded))
	if err != nil {
		t.Fatalf("the Secret %s cannot be read: %v", caSecretOf(name), err)
	}
	block, _ := pem.Decode(raw)
	if block == nil {
		t.Fatalf("the Secret %s holds no certificate in PEM", caSecretOf(name))
	}
	ca, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		t.Fatalf("the certificate of the Secret %s cannot be parsed: %v", caSecretOf(name), err)
	}
	return ca
}

// hasServerAuth reports whether a certificate names server authentication, or any purpose, in its extended key usage.
// A certificate without that extension is not counted, although OpenSSL and Go accept it for any purpose.
func hasServerAuth(cert *x509.Certificate) bool {
	for _, usage := range cert.ExtKeyUsage {
		if usage == x509.ExtKeyUsageServerAuth || usage == x509.ExtKeyUsageAny {
			return true
		}
	}
	return false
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
func verifyClientAuthentication(t *testing.T, name string, members []machine, clientSecret string) {
	t.Helper()
	const foreignSecret = "foreign-client"
	createForeignClientSecret(t, foreignSecret)
	var script strings.Builder
	for _, m := range members {
		to := memberTarget(name, m.Name, m.Address, "/health")
		script.WriteString(curlCommand("CLIENT "+m.Name, to, clientSecret))
		script.WriteString(curlCommand("NONE "+m.Name, to, ""))
		script.WriteString(curlCommand("FOREIGN "+m.Name, to, foreignSecret))
	}
	out := runClient(t, script.String(), caSecretOf(name), clientSecret, foreignSecret)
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

// verifyServerCertificates checks ETCD-016 on every member, at the address of its virtual machine: curl verifies the
// certificate that the member presents with the certificate authority of ETCD-010 only, and accepts it under the name
// of the cluster Service, <name>.<namespace>.svc, and under the name of the member, <member>.<namespace>.svc. A name
// that is in no certificate is refused, which shows that curl verifies the names at all. The certificate that curl
// reports is then verified again in Go for both names and for server authentication, which it has to name in its
// extended key usage.
func verifyServerCertificates(t *testing.T, name string, members []machine, clientSecret string) {
	t.Helper()
	const unknownMember = "not-a-member"
	var script strings.Builder
	for _, m := range members {
		cluster := clusterTarget(name, "/health")
		cluster.address = m.Address
		script.WriteString(curlCommand("CLUSTER "+m.Name, cluster, clientSecret))
		script.WriteString(curlCommand("MEMBER "+m.Name, memberTarget(name, m.Name, m.Address, "/health"),
			clientSecret))
		script.WriteString(curlCommand("UNKNOWN "+m.Name, memberTarget(name, unknownMember, m.Address, "/health"),
			clientSecret))
		script.WriteString(curlCertificatesCommand("CERTIFICATE "+m.Name,
			memberTarget(name, m.Name, m.Address, "/health"), clientSecret))
	}
	out := runClient(t, script.String(), caSecretOf(name), clientSecret)
	roots := x509.NewCertPool()
	roots.AddCert(readCACertificate(t, name))
	for _, m := range members {
		if ok, response := responseOf(t, out, "CLUSTER "+m.Name); !ok {
			t.Errorf("the certificate of the member %s is not accepted for the name %s.%s.svc: %s",
				m.Name, name, etcdNamespace, response)
		}
		if ok, response := responseOf(t, out, "MEMBER "+m.Name); !ok {
			t.Errorf("the certificate of the member %s is not accepted for the name %s.%s.svc: %s",
				m.Name, m.Name, etcdNamespace, response)
		}
		// curl exits with 60 when it cannot verify the certificate of the server.
		ok, response := responseOf(t, out, "UNKNOWN "+m.Name)
		if ok {
			t.Errorf("the certificate of the member %s is accepted for the name %s.%s.svc, which is in no "+
				"certificate: %s", m.Name, unknownMember, etcdNamespace, response)
		} else if !strings.Contains(response, "(60)") {
			t.Errorf("the request to the member %s under the name %s.%s.svc failed, but not because the "+
				"certificate was refused: %s", m.Name, unknownMember, etcdNamespace, response)
		}

		cert, err := presentedCertificate(out, "CERTIFICATE "+m.Name)
		if err != nil {
			t.Errorf("the certificate of the member %s cannot be read: %v", m.Name, err)
			continue
		}
		if !hasServerAuth(cert) {
			t.Errorf("the certificate of the member %s does not name server authentication in its extended key "+
				"usage: %v", m.Name, cert.ExtKeyUsage)
		}
		for _, host := range []string{
			fmt.Sprintf("%s.%s.svc", name, etcdNamespace),
			fmt.Sprintf("%s.%s.svc", m.Name, etcdNamespace),
		} {
			if _, err := cert.Verify(x509.VerifyOptions{
				DNSName:   host,
				Roots:     roots,
				KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
			}); err != nil {
				t.Errorf("the certificate of the member %s is not valid for server authentication under the name "+
					"%s with the certificate authority of the Secret %s: %v", m.Name, host, caSecretOf(name), err)
			}
		}
	}
}

// verifyVersions checks ETCD-021: every member answers with the version of spec.version, which is want.
func verifyVersions(t *testing.T, name string, members []machine, clientSecret, want string) {
	t.Helper()
	var script strings.Builder
	for _, m := range members {
		script.WriteString(curlCommand("VERSION "+m.Name, memberTarget(name, m.Name, m.Address, "/version"),
			clientSecret))
	}
	out := runClient(t, script.String(), caSecretOf(name), clientSecret)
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
		if version.Server != want {
			t.Errorf("the member %s runs etcd %q, want %q", m.Name, version.Server, want)
		}
	}
}

// verifyClusterService checks ETCD-031: the cluster Service of the Etcd object name reaches a healthy member.
func verifyClusterService(t *testing.T, name, clientSecret string) {
	t.Helper()
	out := runClient(t, curlCommand("SERVICE", clusterTarget(name, "/health"), clientSecret), caSecretOf(name),
		clientSecret)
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

// verifySingleCluster checks ETCD-020: every member reports the same cluster identifier and the same member list, and
// that list has one started entry for each of the members.
func verifySingleCluster(t *testing.T, name string, members []machine, clientSecret string) {
	t.Helper()
	var script strings.Builder
	for _, m := range members {
		script.WriteString(curlPostCommand("MEMBERS "+m.Name,
			memberTarget(name, m.Name, m.Address, "/v3/cluster/member/list"), clientSecret, "{}"))
	}
	out := runClient(t, script.String(), caSecretOf(name), clientSecret)

	// The identifiers are 64-bit numbers, which etcd writes as strings in JSON. They are compared as they are written.
	type memberList struct {
		Header struct {
			ClusterID json.RawMessage `json:"cluster_id"`
		} `json:"header"`
		Members []struct {
			ID         json.RawMessage `json:"ID"`
			Name       string          `json:"name"`
			ClientURLs []string        `json:"clientURLs"`
		} `json:"members"`
	}
	clusters := map[string][]string{}
	lists := map[string][]string{}
	for _, m := range members {
		ok, response := responseOf(t, out, "MEMBERS "+m.Name)
		if !ok {
			t.Errorf("the member list cannot be read from the member %s: %s", m.Name, response)
			continue
		}
		var list memberList
		if err := json.Unmarshal([]byte(response), &list); err != nil {
			t.Errorf("the member %s answered with something other than a member list: %v\n%s", m.Name, err, response)
			continue
		}
		if len(list.Header.ClusterID) == 0 {
			t.Errorf("the member %s reported no cluster identifier: %s", m.Name, response)
			continue
		}
		clusters[string(list.Header.ClusterID)] = append(clusters[string(list.Header.ClusterID)], m.Name)

		if len(list.Members) != len(members) {
			t.Errorf("the member list of the member %s has %d entries, want %d: %s",
				m.Name, len(list.Members), len(members), response)
		}
		var ids []string
		for _, entry := range list.Members {
			ids = append(ids, string(entry.ID))
			// etcd lists a member that was added and has not started yet without a name and client URLs.
			if entry.Name == "" || len(entry.ClientURLs) == 0 {
				t.Errorf("the member list of the member %s has an entry that has not started: %s", m.Name, response)
			}
		}
		sort.Strings(ids)
		key := strings.Join(ids, ",")
		lists[key] = append(lists[key], m.Name)
	}
	if len(clusters) > 1 {
		t.Errorf("the members report different cluster identifiers: %v", clusters)
	}
	if len(lists) > 1 {
		t.Errorf("the members report different member lists: %v", lists)
	}
}

// watchScaleUp follows the EtcdNode objects of the Etcd object name until it has replicas of them and all of them are
// ready. It returns what broke ETCD-025 or ETCD-050 on the way: a member that was added while the member before it was
// not ready, as order saw it, more members than replicas, or a member of existing that was removed. It stops order.
//
// A member that is ready when the next one is added may be not ready for a moment afterwards. ETCD-025 allows that,
// and it happens when a second member joins a cluster of one: the cluster has no quorum until the second member has
// started (issue #563).
func watchScaleUp(t *testing.T, name string, replicas int, existing []string, order *memberOrder) []string {
	t.Helper()
	var problems []string
	seen, noted := map[string]bool{}, map[string]bool{}
	wait.Poll{What: fmt.Sprintf("the Etcd object %s to have %d ready members", name, replicas),
		Within: scaleUpTimeout, Every: 5 * time.Second}.Until(t, func() (bool, string) {
		nodes := etcdNodes(t, name)
		present := map[string]bool{}
		var active, notReady []string
		for _, n := range nodes {
			seen[n.Name] = true
			if n.Deleting {
				continue
			}
			present[n.Name] = true
			active = append(active, n.Name)
			if !n.Ready {
				notReady = append(notReady, n.Name)
			}
		}
		state := fmt.Sprintf("members %v, of which not ready %v", active, notReady)
		// Each kind of problem is recorded when it is first seen, with the state at that moment.
		note := func(kind, problem string) {
			if !noted[kind] {
				noted[kind] = true
				problems = append(problems, problem+": "+state)
			}
		}
		if len(active) > replicas {
			note("too many", fmt.Sprintf("more than %d members exist", replicas))
		}
		for _, n := range existing {
			if !present[n] {
				note("removed "+n, fmt.Sprintf("the existing member %s was removed", n))
			}
		}
		if len(active) == replicas && len(notReady) == 0 {
			t.Logf("the Etcd object %s has %d ready members, after %d EtcdNode objects in all: %s",
				name, replicas, len(seen), state)
			problems = append(problems, order.stop(active)...)
			t.Logf("the watch of the EtcdNode objects of the Etcd object %s saw %d events, and was resumed %d times",
				name, order.events, order.resumed)
			return true, state
		}
		return false, fmt.Sprintf("%s\nwhat went wrong before: %v", state, problems)
	})
	return problems
}

// logResourceUsage logs how much memory and CPU each node of the cluster uses, as its kubelet reports them. The nodes
// of the kind cluster share the runner, so this shows how close a test comes to the limits of the runner.
func logResourceUsage(t *testing.T) {
	t.Helper()
	for _, node := range strings.Fields(mustOutput(t, kubectl("get", "nodes", "-o",
		"jsonpath={.items[*].metadata.name}"))) {
		var summary struct {
			Node struct {
				CPU struct {
					UsageNanoCores uint64 `json:"usageNanoCores"`
				} `json:"cpu"`
				Memory struct {
					WorkingSetBytes uint64 `json:"workingSetBytes"`
					AvailableBytes  uint64 `json:"availableBytes"`
				} `json:"memory"`
			} `json:"node"`
		}
		raw, err := output(kubectl("get", "--raw", "/api/v1/nodes/"+node+"/proxy/stats/summary"))
		if err == nil {
			err = json.Unmarshal([]byte(raw), &summary)
		}
		if err != nil {
			// The usage is for the record only, so failing to read it fails nothing.
			t.Logf("the resource usage of the node %s cannot be read: %v", node, err)
			continue
		}
		const mebibyte = 1 << 20
		t.Logf("the node %s uses %d MiB of memory, with %d MiB available, and %.2f CPUs", node,
			summary.Node.Memory.WorkingSetBytes/mebibyte, summary.Node.Memory.AvailableBytes/mebibyte,
			float64(summary.Node.CPU.UsageNanoCores)/1e9)
	}
}

// verifyHostKeys checks ETCD-090: the SSH server of every member presents an Ed25519 host key, which is the public key
// in the Secret ssh-host-keypair-<member> that the operator generated, and no two members present the same key.
func verifyHostKeys(t *testing.T, members []machine) {
	t.Helper()
	verifyHostKeysWith(t, members, etcdSSHSecrets("").hostKeyPair)
}

// verifyHostKeysWith checks that the SSH server of every virtual machine presents an Ed25519 host key, which is the
// public key in the Secret that hostKeyPair names for it, and that no two of them present the same key.
func verifyHostKeysWith(t *testing.T, members []machine, hostKeyPair func(machine string) string) {
	t.Helper()
	if len(members) == 0 {
		t.Fatal("no member exists, so the host keys show nothing")
	}

	// ssh-keyscan prints a line "<address> <type> <key>" for every key that the server presents. A label in front of
	// each line tells the members apart.
	var script strings.Builder
	for _, m := range members {
		fmt.Fprintf(&script, "ssh-keyscan -t ed25519 -T 30 %s 2>/dev/null | sed 's/^/%s /'\n", m.Address, m.Name)
	}
	out := runPod(t, sshClientImage, script.String())

	presented := map[string][]ssh.PublicKey{}
	for _, line := range strings.Split(out, "\n") {
		// ssh-keyscan also prints a comment "# <address>:22 <banner>" for every server it reaches.
		fields := strings.Fields(line)
		if len(fields) != 4 || strings.HasPrefix(fields[1], "#") {
			continue
		}
		key, _, _, _, err := ssh.ParseAuthorizedKey([]byte(fields[2] + " " + fields[3]))
		if err != nil {
			t.Errorf("the member %s presented a host key that cannot be read: %q: %v", fields[0], line, err)
			continue
		}
		presented[fields[0]] = append(presented[fields[0]], key)
	}

	owners := map[string]string{}
	for _, m := range members {
		want := readPublicKey(t, hostKeyPair(m.Name))
		if want.Type() != ssh.KeyAlgoED25519 {
			t.Errorf("the Secret %s holds a key of the type %s, want %s",
				hostKeyPair(m.Name), want.Type(), ssh.KeyAlgoED25519)
		}

		keys := presented[m.Name]
		if len(keys) != 1 {
			t.Errorf("%s at %s presented %d Ed25519 host keys, want one", m.Name, m.Address, len(keys))
			continue
		}
		if !bytes.Equal(keys[0].Marshal(), want.Marshal()) {
			t.Errorf("%s presents the host key %s, want %s of its Secret",
				m.Name, ssh.FingerprintSHA256(keys[0]), ssh.FingerprintSHA256(want))
		}
		fingerprint := ssh.FingerprintSHA256(keys[0])
		if other, ok := owners[fingerprint]; ok {
			t.Errorf("%s and %s present the same host key %s", other, m.Name, fingerprint)
		}
		owners[fingerprint] = m.Name
	}
}

// verifyDeletion checks ETCD-070: deleting the Etcd object name deletes its virtual machines, its cluster Service, and
// the Secrets of ETCD-010 to ETCD-012, and the Etcd object is gone only after its virtual machines are.
func verifyDeletion(t *testing.T, name string) {
	t.Helper()
	if len(machines(t)) == 0 {
		t.Fatal("no virtual machine exists before the deletion, so its deletion shows nothing")
	}

	mustOutput(t, kubectl("-n", etcdNamespace, "delete", "etcd", name, "--wait=false"))

	deleted := time.Now()
	wait.Poll{What: fmt.Sprintf("the Etcd object %s to be gone after it was deleted", name),
		Within: deletionTimeout, Every: 5 * time.Second, Since: deleted}.Until(t, func() (bool, string) {
		// The Etcd object is looked at first: a machine that is still there afterwards shows that the object went
		// first.
		exists := present(t, "etcd", name)
		remaining := machines(t)
		if !exists && len(remaining) > 0 {
			t.Fatalf("the Etcd object %s was gone while virtual machines still existed: %v", name, remaining)
		}
		return !exists, fmt.Sprintf("the Etcd object still exists, with the virtual machines %v", remaining)
	})

	for _, object := range [][2]string{
		{"service", name},
		{"secret", "ca-" + name},
		{"secret", "api-client-" + name},
		{"secret", "peer-" + name},
	} {
		wait.Poll{What: fmt.Sprintf("the %s %s to be gone after the Etcd object was deleted", object[0], object[1]),
			Within: deletionTimeout, Every: 5 * time.Second, Since: deleted}.Until(t, func() (bool, string) {
			return !present(t, object[0], object[1]), "it still exists"
		})
	}
}

// present reports whether an object of a kind and a name exists in the namespace of the tests.
func present(t *testing.T, kind, name string) bool {
	t.Helper()
	out := mustOutput(t, kubectl("-n", etcdNamespace, "get", kind, name, "--ignore-not-found", "-o", "name"))
	return strings.TrimSpace(out) != ""
}

// TestEtcdOneMember creates an etcd cluster of one member, connects to it, and deletes it.
func TestEtcdOneMember(t *testing.T) {
	const name = "one"
	clientSecret := "api-client-" + name

	createEtcdOfSize(t, name, 1, sizedCPUs, sizedMemory)
	members, created := waitUntilSettledRecording(t, name, 1)

	t.Run("[ETCD-028] creating a cluster of one member creates one virtual machine, which stays", func(t *testing.T) {
		verifyOnlyMembers(t, created, members)
	})

	t.Run("[ETCD-226] the guest of the member has the virtual CPUs and the memory of spec.virtualMachine",
		func(t *testing.T) {
			verifyGuestSize(t, name, members, sizedCPUs, sizedMemory)
		})

	t.Run("[ETCD-233] [ETCD-113] the Etcd object has the condition DatabaseSizeWithinLimit, True with the reason "+
		"WithinLimit, from the answer of the member", func(t *testing.T) {
		verifyDatabaseWithinLimit(t, name)
	})

	t.Run("[ETCD-015] a member accepts the client certificate, and refuses a connection without a certificate or "+
		"with one of another authority", func(t *testing.T) {
		verifyClientAuthentication(t, name, members, clientSecret)
	})

	t.Run("[ETCD-016] every member presents a certificate of the certificate authority that is valid for the name "+
		"of the cluster Service and for its own name", func(t *testing.T) {
		verifyServerCertificates(t, name, members, clientSecret)
	})

	t.Run("[ETCD-021] every member runs the etcd version of spec.version", func(t *testing.T) {
		verifyVersions(t, name, members, clientSecret, etcdVersion)
	})

	t.Run("[ETCD-031] a client that connects to the cluster Service with the client certificate reaches a ready "+
		"member", func(t *testing.T) {
		verifyClusterService(t, name, clientSecret)
	})

	t.Run("[ETCD-132][ETCD-133][ETCD-134] every member presents the serving certificate of its Secret member-tls on "+
		"port 2379 and the peer certificate on port 2380, which refuses a connection without a certificate",
		func(t *testing.T) {
			verifyMemberPorts(t, name, members, clientSecret)
		})

	t.Run("[ETCD-137] neither the private key of the authority nor that of the client certificate is in a virtual "+
		"machine or in a cloud-init Secret", func(t *testing.T) {
		verifyNoAuthorityKey(t, name, members)
	})

	t.Run("[ETCD-140][ETCD-141][ETCD-142][ETCD-144] every member runs the downloaded etcd of spec.version as the "+
		"unit etcd.service, with its files in place and no etcdadm", func(t *testing.T) {
		verifyMemberSetup(t, name, members, etcdVersion)
	})

	t.Run("[ETCD-090] the SSH server of the member presents the Ed25519 host key that the operator generated for "+
		"it", func(t *testing.T) {
		verifyHostKeys(t, members)
	})

	t.Run("[ETCD-120][ETCD-122] the member has the login user with the key of the cluster, sudo, and bash, and no "+
		"other user runs a command with that key", func(t *testing.T) {
		verifyLoginUser(t, name, members)
	})

	t.Run("[ETCD-023] the password of the Secret is the console password of the login user", func(t *testing.T) {
		verifyConsolePassword(t, name, members)
	})

	t.Run("[ETCD-172] the member has its claim data-<member>, bound, which its virtual machine attaches as the disk "+
		"with the serial etcd-data", func(t *testing.T) {
		verifyDataDisks(t, members)
	})

	t.Run("[ETCD-173] the data directory of the member is an ext4 file system on its data disk, which is mounted "+
		"again after a reboot before etcd starts", func(t *testing.T) {
		rebootMember(t, name, members[0], clientSecret)
	})

	c := comeBack(t, name, 1, members[0], clientSecret)
	members = c.members

	t.Run("[ETCD-174] the member whose virtual machine was deleted comes back with its data, and the member list "+
		"keeps its identifier", func(t *testing.T) {
		verifyCameBack(t, c)
	})

	t.Run("[ETCD-175] the member that came back has the peer URL and the peer certificate of its new address",
		func(t *testing.T) {
			verifyNewAddress(t, c)
		})

	// TestEtcdThreeMembers deletes a cluster whose member answers. This cluster is deleted after its virtual machine
	// was paused, so that the deletion cannot depend on the member: it does not answer, etcd in it does not run, and
	// the cluster has no quorum.
	t.Run("[ETCD-070][ETCD-071] deleting the Etcd object whose virtual machine was paused first deletes the virtual "+
		"machine, the cluster Service, and the Secrets, and the Etcd object goes last", func(t *testing.T) {
		pauseMachines(t, name, members, clientSecret)
		verifyDeletion(t, name)
	})

	t.Run("[ETCD-180] the deletion of the Etcd object whose virtual machine was paused leaves no claim", func(t *testing.T) {
		verifyNoClaims(t)
	})
}

// verifyDatabaseWithinLimit waits until the Etcd object name has the condition DatabaseSizeWithinLimit True with the
// reason WithinLimit: the database of a new cluster is far below the warning size of its members (ETCD-233). The
// condition comes from the answer of a member to a status request, so it shows that the answer of a real etcd is read.
func verifyDatabaseWithinLimit(t *testing.T, name string) {
	t.Helper()
	wait.Poll{What: fmt.Sprintf("the Etcd object %s to have the condition DatabaseSizeWithinLimit", name),
		Within: 5 * time.Minute, Every: 5 * time.Second}.Until(t, func() (bool, string) {
		c := conditionOf(readEtcdUpgradeObject(t, "etcd", name).Status.Conditions, "DatabaseSizeWithinLimit")
		return c.Status == "True" && c.Reason == "WithinLimit", c.String()
	})
}

// pauseMachines pauses the virtual machines of the members of the Etcd object name through the pause subresource of
// KubeVirt, and checks that etcd in none of them answers any more. A paused virtual machine keeps existing, and its
// address stays, but nothing in it runs.
func pauseMachines(t *testing.T, name string, members []machine, clientSecret string) {
	t.Helper()
	var script strings.Builder
	for i, m := range members {
		pause := kubectl("replace", "--raw", fmt.Sprintf(
			"/apis/subresources.kubevirt.io/v1/namespaces/%s/virtualmachineinstances/%s/pause", etcdNamespace, m.Name),
			"-f", "-")
		pause.Stdin = strings.NewReader("{}")
		mustOutput(t, pause)
		mustOutput(t, kubectl("-n", etcdNamespace, "wait", "virtualmachineinstance", m.Name,
			"--for=condition=Paused", "--timeout=2m"))
		script.WriteString(curlCommand(fmt.Sprintf("MEMBER%d", i), memberTarget(name, m.Name, m.Address, "/health"),
			clientSecret))
	}
	out := runClient(t, script.String(), caSecretOf(name), clientSecret)
	for i, m := range members {
		if ok, response := responseOf(t, out, fmt.Sprintf("MEMBER%d", i)); ok {
			t.Fatalf("the member %s still answers after its virtual machine was paused: %s", m.Name, response)
		}
	}
	t.Logf("the virtual machines %v of the Etcd object %s are paused and do not answer", members, name)
}

// TestEtcdThreeMembers creates an etcd cluster of one member, scales it to three, connects to them, replaces them by
// changing the version, scales the cluster down to one member, and deletes it.
func TestEtcdThreeMembers(t *testing.T) {
	const name = "three"
	clientSecret := "api-client-" + name

	// INST-008 is about the time from here until the cluster has three ready members.
	operatorBefore := readOperatorContainer(t)
	usage := startOperatorUsage(t)
	// Without the Secret of spec.loginPasswordSecretKeySelector, which TestEtcdOneMember gives its cluster, so that
	// the tests see both cases of ETCD-023.
	createEtcdWithoutPassword(t, name, 1)
	before, created := waitUntilSettledRecording(t, name, 1)
	var existing []string
	for _, n := range etcdNodes(t, name) {
		existing = append(existing, n.Name)
	}
	if len(existing) != 1 {
		t.Fatalf("the Etcd object %s has the EtcdNode objects %v, want one", name, existing)
	}

	order := watchMemberOrder(t, name)
	scaling := recordMachines(t)
	mustOutput(t, kubectl("-n", etcdNamespace, "patch", "etcd", name, "--type=merge",
		"-p", `{"spec": {"replicas": 3}}`))
	problems := watchScaleUp(t, name, 3, existing, order)
	members := waitUntilSettled(t, name, 3)
	scaled := scaling()
	logResourceUsage(t)
	usage.stop(t, "creating a cluster of three members")
	operatorAfter := readOperatorContainer(t)

	t.Run("[INST-008] while it creates an etcd cluster of three members, the operator's container is not restarted",
		func(t *testing.T) {
			if operatorAfter.UID != operatorBefore.UID {
				t.Errorf("the operator's Pod %s was replaced by %s while it created the cluster",
					operatorBefore.Pod, operatorAfter.Pod)
			}
			if operatorAfter.RestartCount != operatorBefore.RestartCount {
				t.Errorf("the operator's container was restarted %d times while it created the cluster; the last "+
					"one ended with %s", operatorAfter.RestartCount-operatorBefore.RestartCount,
					operatorAfter.LastState)
			}
		})
	usage = startOperatorUsage(t)

	t.Run("[ETCD-025][ETCD-050] increasing the replicas adds members one at a time, each after the previous one is "+
		"ready, and keeps the member that exists", func(t *testing.T) {
		for _, problem := range problems {
			t.Error(problem)
		}
		kept := false
		for _, m := range members {
			kept = kept || m.Name == before[0].Name
		}
		if !kept {
			t.Errorf("the virtual machine %s of the existing member is gone: the members are %v", before[0].Name, members)
		}
	})

	t.Run("[ETCD-028] creating a cluster of one member creates one virtual machine, and increasing the replicas to "+
		"three creates the two virtual machines of the members that are added, all of which stay", func(t *testing.T) {
		verifyOnlyMembers(t, created, before)
		verifyOnlyMembers(t, scaled, members)
	})

	t.Run("[ETCD-020][ETCD-027] the three members form a single cluster, and boot from the containerDisk of "+
		"spec.bootImage", func(t *testing.T) {
		verifySingleCluster(t, name, members, clientSecret)
		verifyBootImage(t, members)
	})

	t.Run("[ETCD-172] every member has its claim data-<member>, bound, which its virtual machine attaches as the disk "+
		"with the serial etcd-data", func(t *testing.T) {
		verifyDataDisks(t, members)
	})

	t.Run("[ETCD-173] the data directory of every member is an ext4 file system on its data disk", func(t *testing.T) {
		verifyDataDiskMounts(t, name, members)
	})

	t.Run("[ETCD-015] every member accepts the client certificate, and refuses a connection without a certificate "+
		"or with one of another authority", func(t *testing.T) {
		verifyClientAuthentication(t, name, members, clientSecret)
	})

	t.Run("[ETCD-016] every member presents a certificate of the certificate authority that is valid for the name "+
		"of the cluster Service and for its own name", func(t *testing.T) {
		verifyServerCertificates(t, name, members, clientSecret)
	})

	t.Run("[ETCD-021] every member runs the etcd version of spec.version", func(t *testing.T) {
		verifyVersions(t, name, members, clientSecret, etcdVersion)
	})

	t.Run("[ETCD-031] a client that connects to the cluster Service with the client certificate reaches a ready "+
		"member", func(t *testing.T) {
		verifyClusterService(t, name, clientSecret)
	})

	t.Run("[ETCD-132][ETCD-133][ETCD-134] every member presents the serving certificate of its Secret member-tls on "+
		"port 2379 and the peer certificate on port 2380, which refuses a connection without a certificate",
		func(t *testing.T) {
			verifyMemberPorts(t, name, members, clientSecret)
		})

	t.Run("[ETCD-137] neither the private key of the authority nor that of the client certificate is in a virtual "+
		"machine or in a cloud-init Secret", func(t *testing.T) {
		verifyNoAuthorityKey(t, name, members)
	})

	t.Run("[ETCD-140][ETCD-141][ETCD-142][ETCD-144] every member runs the downloaded etcd of spec.version as the "+
		"unit etcd.service, with its files in place and no etcdadm", func(t *testing.T) {
		verifyMemberSetup(t, name, members, etcdVersion)
	})

	t.Run("[ETCD-151] no member of the cluster of three members is a learner", func(t *testing.T) {
		verifyNoLearner(t, name, members, clientSecret)
	})

	t.Run("[ETCD-090] the SSH server of every member presents the Ed25519 host key that the operator generated for "+
		"it, and no two members present the same key", func(t *testing.T) {
		verifyHostKeys(t, members)
	})

	t.Run("[ETCD-120][ETCD-122] every member has the login user with the key of the cluster, sudo, and bash, and no "+
		"other user runs a command with that key", func(t *testing.T) {
		verifyLoginUser(t, name, members)
	})

	t.Run("[ETCD-023] without the Secret of spec.loginPasswordSecretKeySelector, no user of a member has a password",
		func(t *testing.T) {
			verifyNoPassword(t, name, members)
		})

	c := comeBack(t, name, 3, members[1], clientSecret)
	members = c.members

	t.Run("[ETCD-174] a member whose virtual machine was deleted comes back with its data, and the member list "+
		"keeps the same identifiers and number of entries throughout", func(t *testing.T) {
		verifyCameBack(t, c)
	})

	t.Run("[ETCD-175] the member that came back has the peer URL and the peer certificate of its new address",
		func(t *testing.T) {
			verifyNewAddress(t, c)
		})

	// The replacement and the decrease follow, on the same cluster, so that its three members are brought up once.
	watcher := startClientPod(t, caSecretOf(name), clientSecret)

	t.Run("[ETCD-247] an etcd that the script of ETCD-244 stopped, while the operator does not run, starts again by "+
		"itself between 100 seconds and three minutes later, and the other members stay ready", func(t *testing.T) {
		verifyStoppedEtcdStartsAgain(t, name, members, watcher, clientSecret)
	})
	members = waitUntilSettledFor(t, name, 3, changeSettleTime)

	const key, value = "e2e", "written before the replacement"
	putKey(t, watcher, name, key, value)
	var old []string
	for _, n := range etcdNodes(t, name) {
		old = append(old, n.Name)
	}

	// The size of the members changes with the version, from the default size to more virtual CPUs, so that one
	// replacement shows both (ETCD-228).
	patchEtcd(t, name, fmt.Sprintf(`{"version": %q, "virtualMachine": {"cpus": %d}}`, etcdNewVersion,
		replacedCPUs))
	replacement := followChange(t, name, watcher, change{replicas: 3, replaced: old, checkReplacement: true})
	members = waitUntilSettledFor(t, name, 3, changeSettleTime)
	logResourceUsage(t)

	t.Run("[ETCD-060] [ETCD-228] changing spec.version and the size of the members replaces every member with a "+
		"new one", func(t *testing.T) {
		verifyReplaced(t, name, old, replacement, members)
	})

	t.Run("[ETCD-228] after the replacement, the guest of every member has the changed number of virtual CPUs, and "+
		"the default memory", func(t *testing.T) {
		verifyGuestSize(t, name, members, replacedCPUs, "2Gi")
	})

	t.Run("[ETCD-061] during the replacement, the cluster never has fewer than spec.replicas ready members, and "+
		"its member list never has more than one member more than spec.replicas", func(t *testing.T) {
		reportProblems(t, "ETCD-061", replacement)
		for _, dip := range replacement.readinessDips {
			t.Error(dip)
		}
		// The elections of a new leader that ETCD-061 allows are not failures, but a growing number of them should
		// be visible.
		t.Logf("%d observations were the election of a new leader after the removal of the old one, which "+
			"ETCD-061 allows", replacement.leaderChanges)
	})

	t.Run("[ETCD-243] during the replacement, the leadership moves at most once", func(t *testing.T) {
		checkOneMove(t, replacement)
	})

	t.Run("[ETCD-021] after the replacement, every member runs the changed version", func(t *testing.T) {
		verifyVersions(t, name, members, clientSecret, etcdNewVersion)
	})

	t.Run("[ETCD-020] after the replacement, the three members form a single cluster", func(t *testing.T) {
		verifySingleCluster(t, name, members, clientSecret)
	})

	t.Run("[ETCD-062] [ETCD-228] data written before the replacement can be read afterwards", func(t *testing.T) {
		if got, ok := getKey(t, watcher, name, key); !ok || got != value {
			t.Errorf("the key %s has the value %q (exists: %v) after the replacement, want %q", key, got, ok, value)
		}
	})

	// The virtual machine of one member is paused before the decrease, so that the decrease removes a member that does
	// not answer. A member whose virtual machine is deleted would come back with its data disk (ETCD-174).
	stopped := etcdNodes(t, name)[0].Name
	stopMember(t, name, stopped)

	patchEtcd(t, name, `{"replicas": 1}`)
	decrease := followChange(t, name, watcher, change{replicas: 1})
	members = waitUntilSettledFor(t, name, 1, changeSettleTime)

	t.Run("[ETCD-051] decreasing the replicas removes members one at a time, each after the previous one is gone "+
		"from the member list, until the cluster has that many", func(t *testing.T) {
		reportProblems(t, "ETCD-051", decrease)
		if len(decrease.removed) != 2 {
			t.Errorf("the members %v were removed, want two", decrease.removed)
		}
		verifySingleCluster(t, name, members, clientSecret)
	})

	t.Run("[ETCD-052] a member that is removed leaves the member list before its virtual machine is deleted",
		func(t *testing.T) {
			// Members are removed during the replacement as well as during the decrease.
			if len(replacement.removed)+len(decrease.removed) == 0 {
				t.Fatal("no member was removed, so the order of the removal shows nothing")
			}
			reportProblems(t, "ETCD-052", replacement, decrease)
		})

	t.Run("[ETCD-053] a member whose virtual machine does not answer is removed through the members that remain",
		func(t *testing.T) {
			removed := false
			for _, n := range decrease.removed {
				removed = removed || n == stopped
			}
			if !removed {
				t.Errorf("the member %s whose virtual machine was paused was not removed: the members %v were",
					stopped, decrease.removed)
			}
			members, err := readMemberList(watcher, name, clientSecret)
			if err != nil {
				t.Fatalf("the member list cannot be read: %v", err)
			}
			listed := memberNames(members)
			for _, n := range listed {
				if n == stopped {
					t.Errorf("the member %s whose virtual machine was paused is still in the member list %q",
						stopped, listed)
				}
			}
		})

	t.Run("[ETCD-179] the claims of the members that were removed are gone, and the remaining member keeps its claim",
		func(t *testing.T) {
			verifyClaimsOf(t, members)
		})

	t.Run("the remaining member still has the data", func(t *testing.T) {
		if got, ok := getKey(t, watcher, name, key); !ok || got != value {
			t.Errorf("the key %s has the value %q (exists: %v) after the decrease, want %q", key, got, ok, value)
		}
	})

	// The cluster has one member again here, after the decrease.
	t.Run("[ETCD-070] deleting the Etcd object deletes the virtual machine, the cluster Service, and the Secrets, "+
		"and the Etcd object goes last", func(t *testing.T) {
		verifyDeletion(t, name)
	})

	t.Run("[ETCD-180] the deletion of the Etcd object leaves no claim", func(t *testing.T) {
		verifyNoClaims(t)
	})
	usage.stop(t, "replacing, removing, and deleting the members")
	// TestEtcdNoRefusedRequests reads the log of the operator for refused requests after this test.
}

// stopMember pauses the virtual machine of the member node of the Etcd object name, and waits until the operator
// reports the member as not ready. Nothing runs in a paused virtual machine, so the member does not answer from then
// on, and its virtual machine keeps existing, so that the member does not come back.
func stopMember(t *testing.T, name, node string) {
	t.Helper()
	pause := kubectl("replace", "--raw", fmt.Sprintf(
		"/apis/subresources.kubevirt.io/v1/namespaces/%s/virtualmachineinstances/%s/pause", etcdNamespace, node),
		"-f", "-")
	pause.Stdin = strings.NewReader("{}")
	mustOutput(t, pause)
	mustOutput(t, kubectl("-n", etcdNamespace, "wait", "virtualmachineinstance", node,
		"--for=condition=Paused", "--timeout=2m"))
	wait.Poll{What: fmt.Sprintf("the paused member %s of the Etcd object %s to become not ready", node, name),
		Within: memberReadyTimeout, Every: 5 * time.Second}.Until(t, func() (bool, string) {
		for _, n := range etcdNodes(t, name) {
			if n.Name == node && !n.Ready {
				return true, ""
			}
		}
		return false, "the member is ready, or has no EtcdNode object"
	})
	t.Logf("the virtual machine of the member %s of the Etcd object %s is paused, and the member is not ready",
		node, name)
}
