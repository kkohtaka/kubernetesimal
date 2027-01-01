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
	"fmt"
	"strings"
	"testing"
	"time"

	"sigs.k8s.io/yaml"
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
