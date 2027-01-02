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
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"sigs.k8s.io/yaml"

	"github.com/kkohtaka/kubernetesimal/test/e2e/wait"
)

const (
	// encryptedValuePrefix is how a value that the API server wrote with a key of the secretbox provider begins,
	// followed by the name of the key and a colon.
	encryptedValuePrefix = "k8s:enc:secretbox:v1:"
	// cp212Namespace is the namespace of the workload cluster of the objects of CP-212.
	cp212Namespace = "e2e-cp212"
	// cp212Group is the API group of the custom resource of CP-212, which the test defines.
	cp212Group = "cp212.e2e.kubernetesimal.kkohtaka.org"
)

// writeKeyName returns the name of the write key of the encryption configuration of the etcd cluster of
// TestControlPlane: the first key of its first provider, which has to be secretbox. It reads the names only and never
// prints the configuration.
func writeKeyName(t *testing.T) string {
	t.Helper()
	secret := "encryption-config-" + controlPlaneEtcd
	var config struct {
		Resources []struct {
			Providers []struct {
				Secretbox *struct {
					Keys []struct {
						Name string `json:"name"`
					} `json:"keys"`
				} `json:"secretbox"`
			} `json:"providers"`
		} `json:"resources"`
	}
	if err := yaml.Unmarshal(readSecretData(t, secret, "config.yaml"), &config); err != nil {
		t.Fatalf("config.yaml of the Secret %s is not an encryption configuration", secret)
	}
	if len(config.Resources) != 1 || len(config.Resources[0].Providers) == 0 ||
		config.Resources[0].Providers[0].Secretbox == nil || len(config.Resources[0].Providers[0].Secretbox.Keys) == 0 {
		t.Fatalf("config.yaml of the Secret %s has no secretbox provider with a key first", secret)
	}
	return config.Resources[0].Providers[0].Secretbox.Keys[0].Name
}

// shownValue returns the beginning of a value of the etcd cluster for a message: enough to see how it begins, and
// nothing of what an encrypted value holds beyond that.
func shownValue(value string) string {
	const shown = 64
	if len(value) > shown {
		return fmt.Sprintf("%q... (%d bytes)", value[:shown], len(value))
	}
	return fmt.Sprintf("%q", value)
}

// verifyEncryptedStorage verifies CP-212: a Secret, a ConfigMap, an Event, a Lease, and an object of a custom
// resource whose CustomResourceDefinition is created now, after the replicas started, are created with a marker in
// their data, and each is stored in the etcd cluster as a value that was written with the write key and that does
// not hold the marker.
func verifyEncryptedStorage(t *testing.T, c controlPlaneClients) {
	t.Helper()
	marker := fmt.Sprintf("cp212-marker-%d", time.Now().UnixNano())
	runWorkload(t, c.admin, fmt.Sprintf(`
kubectl create namespace %[1]s
cat <<EOF | kubectl apply -f -
apiVersion: apiextensions.k8s.io/v1
kind: CustomResourceDefinition
metadata:
  name: markers.%[2]s
spec:
  group: %[2]s
  scope: Namespaced
  names: {plural: markers, singular: marker, kind: Marker}
  versions:
  - name: v1
    served: true
    storage: true
    schema:
      openAPIV3Schema:
        type: object
        properties:
          spec: {type: object, x-kubernetes-preserve-unknown-fields: true}
EOF
kubectl wait --for condition=Established --timeout=60s crd/markers.%[2]s
cat <<EOF | kubectl apply -f -
apiVersion: v1
kind: Secret
metadata: {namespace: %[1]s, name: marked}
stringData: {marker: %[3]s}
---
apiVersion: v1
kind: ConfigMap
metadata: {namespace: %[1]s, name: marked}
data: {marker: %[3]s}
---
apiVersion: v1
kind: Event
metadata: {namespace: %[1]s, name: marked}
involvedObject: {apiVersion: v1, kind: ConfigMap, namespace: %[1]s, name: marked}
reason: Marked
message: %[3]s
type: Normal
---
apiVersion: coordination.k8s.io/v1
kind: Lease
metadata: {namespace: %[1]s, name: marked}
spec: {holderIdentity: %[3]s}
---
apiVersion: %[2]s/v1
kind: Marker
metadata: {namespace: %[1]s, name: marked}
spec: {marker: %[3]s}
EOF
`, cp212Namespace, cp212Group, marker))
	t.Cleanup(func() {
		if _, err := c.admin.run(fmt.Sprintf("kubectl delete namespace %s --wait=false; "+
			"kubectl delete crd markers.%s --wait=false", cp212Namespace, cp212Group)); err != nil {
			t.Logf("the objects of CP-212 could not be deleted: %v", err)
		}
	})

	writeKey := writeKeyName(t)
	for _, key := range []string{
		"/registry/secrets/" + cp212Namespace + "/marked",
		"/registry/configmaps/" + cp212Namespace + "/marked",
		"/registry/events/" + cp212Namespace + "/marked",
		"/registry/leases/" + cp212Namespace + "/marked",
		"/registry/" + cp212Group + "/markers/" + cp212Namespace + "/marked",
	} {
		value, found := getKey(t, c.other, controlPlaneEtcd, key)
		if !found {
			t.Errorf("the etcd cluster has no key %s for the object that was created through the API server", key)
			continue
		}
		if !strings.HasPrefix(value, encryptedValuePrefix+writeKey+":") {
			t.Errorf("the value of %s does not begin with %s%s: it begins %s", key, encryptedValuePrefix, writeKey,
				shownValue(value))
		}
		if strings.Contains(value, marker) {
			t.Errorf("the value of %s holds the data of the object in plain form: %s", key, shownValue(value))
		}
	}
}

// encryptedFormTimeout bounds the wait for the form Encrypted of a new control plane and for every replica to load it:
// the replicas load WriteKey, the operator checks a small database, writes Encrypted, and the kubelets and the API
// servers each take up to about a minute to see the change.
const encryptedFormTimeout = 10 * time.Minute

// encryptionForm reads the encryption configuration of the etcd cluster of TestControlPlane: the kinds of its
// providers in their order, and the SHA-256 of config.yaml as a replica reports it. It never prints the configuration.
func encryptionForm(t *testing.T) ([]string, string) {
	t.Helper()
	secret := "encryption-config-" + controlPlaneEtcd
	data := readSecretData(t, secret, "config.yaml")
	var config struct {
		Resources []struct {
			Providers []map[string]json.RawMessage `json:"providers"`
		} `json:"resources"`
	}
	if err := yaml.Unmarshal(data, &config); err != nil || len(config.Resources) != 1 {
		t.Fatalf("config.yaml of the Secret %s is not an encryption configuration", secret)
	}
	var kinds []string
	for _, provider := range config.Resources[0].Providers {
		for kind := range provider {
			kinds = append(kinds, kind)
		}
	}
	sum := sha256.Sum256(data)
	return kinds, "sha256:" + hex.EncodeToString(sum[:])
}

// lastSecretWrite returns the time of the last write of the Secret with the encryption keys, from its managed fields.
func lastSecretWrite(t *testing.T) time.Time {
	t.Helper()
	out := mustOutput(t, kubectl("-n", etcdNamespace, "get", "secret", "encryption-config-"+controlPlaneEtcd,
		"-o", "jsonpath={.metadata.managedFields[*].time}"))
	var last time.Time
	for _, field := range strings.Fields(out) {
		at, err := time.Parse(time.RFC3339, field)
		if err != nil {
			t.Fatalf("the managed fields of the Secret have the time %q: %v", field, err)
		}
		if at.After(last) {
			last = at
		}
	}
	return last
}

// apiServerReplica is a Pod of the API server of TestControlPlane with what tells whether it was restarted.
type apiServerReplica struct {
	name, address string
	started       time.Time
	restarts      int32
}

// apiServerReplicas lists the Pods of the API server of TestControlPlane that are not being deleted.
func apiServerReplicas(t *testing.T) []apiServerReplica {
	t.Helper()
	out := mustOutput(t, kubectl("-n", etcdNamespace, "get", "pods", "-o", "json", "-l",
		controlPlaneInstanceLabel+"="+controlPlaneName+","+controlPlaneComponentLabel+"=apiserver"))
	var list struct {
		Items []struct {
			Metadata struct {
				Name              string  `json:"name"`
				DeletionTimestamp *string `json:"deletionTimestamp"`
			} `json:"metadata"`
			Status struct {
				PodIP             string    `json:"podIP"`
				StartTime         time.Time `json:"startTime"`
				ContainerStatuses []struct {
					Name         string `json:"name"`
					RestartCount int32  `json:"restartCount"`
				} `json:"containerStatuses"`
			} `json:"status"`
		} `json:"items"`
	}
	if err := json.Unmarshal([]byte(out), &list); err != nil {
		t.Fatalf("the Pods of the API server cannot be read: %v", err)
	}
	var replicas []apiServerReplica
	for _, item := range list.Items {
		if item.Metadata.DeletionTimestamp != nil {
			continue
		}
		replica := apiServerReplica{name: item.Metadata.Name, address: item.Status.PodIP, started: item.Status.StartTime}
		for _, container := range item.Status.ContainerStatuses {
			if container.Name == "kube-apiserver" {
				replica.restarts = container.RestartCount
			}
		}
		replicas = append(replicas, replica)
	}
	return replicas
}

// loadedHashes asks every replica for the hash of the encryption configuration that it reports in its /metrics, with
// the administrator's certificate, at the address of its Pod, by Pod name.
func loadedHashes(t *testing.T, c controlPlaneClients, replicas []apiServerReplica) map[string]string {
	t.Helper()
	const metric = "apiserver_encryption_config_controller_last_config_info"
	var script strings.Builder
	script.WriteString("SERVER=$(cat /tmp/server)\n")
	for i, replica := range replicas {
		fmt.Fprintf(&script, "echo \"LOADED-%d $(curl -sS --max-time 10 --cacert /tmp/ca.crt --cert /tmp/admin.crt "+
			"--key /tmp/admin.key %s \"${SERVER}/metrics\" 2>&1 | grep '^%s' | tr -d '\\n')\"\n",
			i, resolveTo(componentPod{Address: replica.address}), metric)
	}
	out := c.admin.mustRun(t, script.String())
	hashes := map[string]string{}
	for i, replica := range replicas {
		for _, line := range strings.Split(out, "\n") {
			rest, ok := strings.CutPrefix(line, fmt.Sprintf("LOADED-%d ", i))
			if !ok {
				continue
			}
			// The label hash follows the label apiserver_id_hash, whose name also ends in hash, so the label is
			// found with the character before its name.
			for _, sep := range []string{`{hash="`, `,hash="`} {
				if _, after, found := strings.Cut(rest, sep); found {
					hashes[replica.name], _, _ = strings.Cut(after, `"`)
				}
			}
		}
	}
	return hashes
}

// verifyEncryptedForm verifies the reload of CP-212 and CP-224: the configuration of a new control plane comes to
// the form Encrypted, every replica that was started before that change reports its hash without a restart, and a
// plain value that is put into etcd under the key of a ConfigMap is not served.
func verifyEncryptedForm(t *testing.T, c controlPlaneClients) {
	t.Helper()
	var hash string
	wait.Poll{What: "the encryption configuration to come to the form Encrypted and every replica to load it",
		Within: encryptedFormTimeout, Every: 10 * time.Second}.Until(t, func() (bool, string) {
		kinds, current := encryptionForm(t)
		if !slices.Equal(kinds, []string{"secretbox"}) {
			return false, fmt.Sprintf("the providers are %v", kinds)
		}
		hash = current
		replicas := apiServerReplicas(t)
		loaded := loadedHashes(t, c, replicas)
		for _, replica := range replicas {
			if loaded[replica.name] != hash {
				return false, fmt.Sprintf("the replica %s reports %q, want %q", replica.name, loaded[replica.name], hash)
			}
		}
		return len(replicas) > 0, fmt.Sprintf("%d replicas report %s", len(replicas), hash)
	})

	changed := lastSecretWrite(t)
	var before int
	for _, replica := range apiServerReplicas(t) {
		if !replica.started.Before(changed) {
			continue
		}
		before++
		if replica.restarts != 0 {
			t.Errorf("the replica %s, started at %s before the change at %s, was restarted %d times",
				replica.name, replica.started, changed, replica.restarts)
		}
	}
	if before == 0 {
		t.Errorf("no replica of the API server was started before the configuration changed at %s, so no reload "+
			"was seen", changed)
	}
	t.Logf("%d replicas started before the change at %s report the form Encrypted without a restart", before, changed)

	// CP-224: a plain value under the key of a ConfigMap is not served. The value that the API server wrote is put
	// back afterwards, so that no later test lists an object that cannot be read.
	const key = "/registry/configmaps/e2e-cp224/plain"
	runWorkload(t, c.admin, `
kubectl create namespace e2e-cp224
kubectl -n e2e-cp224 create configmap plain --from-literal=key=value
`)
	t.Cleanup(func() {
		if _, err := c.admin.run("kubectl delete namespace e2e-cp224 --wait=false"); err != nil {
			t.Logf("the namespace e2e-cp224 could not be deleted: %v", err)
		}
	})
	original, found := getKey(t, c.other, controlPlaneEtcd, key)
	if !found {
		t.Fatalf("the etcd cluster has no key %s", key)
	}
	plain := `{"kind":"ConfigMap","apiVersion":"v1","metadata":{"name":"plain","namespace":"e2e-cp224",` +
		`"uid":"00000000-0000-0000-0000-000000000224"},"data":{"key":"plain"}}`
	putKey(t, c.other, controlPlaneEtcd, key, plain)
	out, err := c.admin.run("kubectl get --raw /api/v1/namespaces/e2e-cp224/configmaps/plain")
	putKey(t, c.other, controlPlaneEtcd, key, original)
	if err == nil {
		t.Errorf("the API server served the plain value of %s: %s", key, shownValue(out))
	} else {
		t.Logf("the request for the ConfigMap with a plain value failed, as it should: %v", err)
	}
}

// dataEncryptedWithin is the bound of the second sentence of CP-216.
const dataEncryptedWithin = 5 * time.Minute

// firstDataEncryptedEvent returns when the operator recorded the event DataEncrypted of CP-243 for the ControlPlane
// object of TestControlPlane, which it records when the condition comes to have the reason Encrypted for the first
// time, or false while there is none.
func firstDataEncryptedEvent(t *testing.T) (time.Time, bool) {
	t.Helper()
	out := mustOutput(t, kubectl("-n", etcdNamespace, "get", "events.events.k8s.io", "-o", "json"))
	var events struct {
		Items []struct {
			Reason    string    `json:"reason"`
			EventTime time.Time `json:"eventTime"`
			Regarding struct {
				Kind string `json:"kind"`
				Name string `json:"name"`
			} `json:"regarding"`
		} `json:"items"`
	}
	if err := json.Unmarshal([]byte(out), &events); err != nil {
		t.Fatalf("the events cannot be read: %v", err)
	}
	var first time.Time
	for _, event := range events.Items {
		if event.Regarding.Kind != "ControlPlane" || event.Regarding.Name != controlPlaneName ||
			event.Reason != "DataEncrypted" {
			continue
		}
		if first.IsZero() || event.EventTime.Before(first) {
			first = event.EventTime
		}
	}
	return first, !first.IsZero()
}

// verifyDataEncryptedInTime verifies the second sentence of CP-216 for the control plane of TestControlPlane, whose
// etcd cluster held no value before its first replica started: the condition DataEncrypted is True, and it came to
// the reason Encrypted, as the event of CP-243 records, within five minutes after the condition Available became True
// for the first time, which the test saw when it waited for it.
func verifyDataEncryptedInTime(t *testing.T, c controlPlaneClients) {
	t.Helper()
	wait.Poll{What: "the condition DataEncrypted to be True with the reason Encrypted",
		Within: time.Until(c.availableSince.Add(dataEncryptedWithin)) + time.Minute, Every: 10 * time.Second}.
		Until(t, func() (bool, string) {
			status, reason := readControlPlaneStatus(t).condition("DataEncrypted")
			return status == "True" && reason == "Encrypted", fmt.Sprintf("it is %q with the reason %q", status, reason)
		})
	at, ok := firstDataEncryptedEvent(t)
	if !ok {
		t.Fatal("the operator recorded no event DataEncrypted for the ControlPlane object")
	}
	if after := at.Sub(c.availableSince); after > dataEncryptedWithin {
		t.Errorf("the data was encrypted %s after the control plane became available, more than %s",
			after.Round(time.Second), dataEncryptedWithin)
	} else {
		t.Logf("the data was encrypted %s after the control plane became available", after.Round(time.Second))
	}
}

// cp239Namespace is the namespace of the workload cluster of the objects of CP-239.
const cp239Namespace = "e2e-cp239"

// secretVersion reads metadata.resourceVersion of the Secret with the encryption keys of TestControlPlane.
func secretVersion(t *testing.T) string {
	t.Helper()
	return strings.TrimSpace(mustOutput(t, kubectl("-n", etcdNamespace, "get", "secret",
		"encryption-config-"+controlPlaneEtcd, "-o", "jsonpath={.metadata.resourceVersion}")))
}

// verifyKeysOutliveControlPlane verifies CP-239 for the control plane of TestControlPlane: a Secret and a ConfigMap
// are created with a marker, the ControlPlane object is deleted and created again under the same name, and then the
// Secret with the encryption keys is unchanged, the condition DataEncrypted comes to be True with the reason
// Encrypted, and a client with the new administrator's kubeconfig reads both objects with their marker. It runs last,
// because the control plane that it creates has new authorities, which the clients of the test do not trust.
func verifyKeysOutliveControlPlane(t *testing.T, c controlPlaneClients) {
	t.Helper()
	marker := fmt.Sprintf("cp239-marker-%d", time.Now().UnixNano())
	runWorkload(t, c.admin, fmt.Sprintf(`
kubectl create namespace %[1]s
kubectl -n %[1]s create secret generic kept --from-literal=marker=%[2]s
kubectl -n %[1]s create configmap kept --from-literal=marker=%[2]s
`, cp239Namespace, marker))
	version := secretVersion(t)
	writeKey := writeKeyName(t)

	out, err := output(kubectl("-n", etcdNamespace, "delete", "controlplane", controlPlaneName, "--timeout=5m"))
	if err != nil {
		t.Fatalf("the ControlPlane object %s could not be deleted: %v\n%s", controlPlaneName, err, out)
	}
	if after := secretVersion(t); after != version {
		t.Errorf("the Secret with the encryption keys changed when the ControlPlane object was deleted: its "+
			"resourceVersion is %s, was %s", after, version)
	}

	createControlPlaneAt(t, "Cilium", controlPlaneVersion)
	waitUntilAvailable(t, controlPlaneAvailableTimeout)
	wait.Poll{What: "the condition DataEncrypted of the new ControlPlane object to be True with the reason Encrypted",
		Within: encryptedFormTimeout, Every: 10 * time.Second}.Until(t, func() (bool, string) {
		status, reason := readControlPlaneStatus(t).condition("DataEncrypted")
		return status == "True" && reason == "Encrypted", fmt.Sprintf("it is %q with the reason %q", status, reason)
	})
	if after := secretVersion(t); after != version {
		t.Errorf("the Secret with the encryption keys was changed for the new ControlPlane object: its "+
			"resourceVersion is %s, was %s", after, version)
	}
	if after := writeKeyName(t); after != writeKey {
		t.Errorf("the write key is %s for the new ControlPlane object, was %s", after, writeKey)
	}

	admin := startAdminClient(t)
	out = runWorkload(t, admin, fmt.Sprintf(`
echo "SECRET $(kubectl -n %[1]s get secret kept -o jsonpath='{.data.marker}' | base64 -d)"
echo "CONFIGMAP $(kubectl -n %[1]s get configmap kept -o jsonpath='{.data.marker}')"
`, cp239Namespace))
	for _, want := range []string{"SECRET " + marker, "CONFIGMAP " + marker} {
		if !strings.Contains(out, want) {
			t.Errorf("the new control plane did not serve the objects created before: want %q in\n%s", want, out)
		}
	}
}
