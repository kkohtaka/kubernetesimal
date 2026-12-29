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

package e2e

import (
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/kkohtaka/kubernetesimal/test/e2e/wait"
)

// comebackValue is the value that the test of ETCD-174 writes before it deletes the virtual machine of a member.
const comebackValue = "written before the virtual machine was gone"

// peerMember is one entry of a member list, with its peer URLs.
type peerMember struct {
	ID       string
	Name     string
	PeerURLs []string
}

// readPeerMemberList reads the member list of the cluster of the Etcd object name through its cluster Service,
// linearizable, with the peer URLs of the members.
func readPeerMemberList(p clientPod, name, clientSecret string) ([]peerMember, error) {
	out, err := p.run(curlPostCommand("MEMBERS", clusterTarget(name, "/v3/cluster/member/list"), clientSecret,
		`{"linearizable": true}`))
	if err != nil {
		return nil, err
	}
	ok, response, found := findResponse(out, "MEMBERS")
	if !found || !ok {
		return nil, fmt.Errorf("the member list cannot be read: %s", out)
	}
	var list struct {
		Members []struct {
			ID       string   `json:"ID"`
			Name     string   `json:"name"`
			PeerURLs []string `json:"peerURLs"`
		} `json:"members"`
	}
	if err := json.Unmarshal([]byte(response), &list); err != nil {
		return nil, fmt.Errorf("the cluster Service answered with something other than a member list: %w\n%s",
			err, response)
	}
	// curl succeeds on an error of the gateway of etcd too, such as that of a member that is stopping, whose body
	// has no members. The member that answers is in every member list it gives, so an empty one is no answer.
	if len(list.Members) == 0 {
		return nil, fmt.Errorf("the cluster Service answered with an empty member list: %s", response)
	}
	members := make([]peerMember, 0, len(list.Members))
	for _, m := range list.Members {
		members = append(members, peerMember{ID: m.ID, Name: m.Name, PeerURLs: m.PeerURLs})
	}
	return members, nil
}

// idsOf returns the identifiers of the entries of a member list, sorted.
func idsOf(members []peerMember) []string {
	var ids []string
	for _, m := range members {
		ids = append(ids, m.ID)
	}
	sort.Strings(ids)
	return ids
}

// machineUID returns the UID of the VirtualMachineInstance of a member, or nothing when it has none.
func machineUID(t *testing.T, member string) string {
	t.Helper()
	return strings.TrimSpace(mustOutput(t, kubectl("-n", etcdNamespace, "get", "virtualmachineinstance", member,
		"--ignore-not-found", "-o", "jsonpath={.metadata.uid}")))
}

// memberTLSSecret is what the test of ETCD-175 looks at in the Secret member-tls-<member> of a member.
type memberTLSSecret struct {
	ResourceVersion string
	PeerAddress     string
}

// readMemberTLSSecret reads the resource version of the Secret member-tls-<member> of a member and the IP address
// that its peer certificate names.
func readMemberTLSSecret(t *testing.T, member string) memberTLSSecret {
	t.Helper()
	raw := mustOutput(t, kubectl("-n", etcdNamespace, "get", "secret", "member-tls-"+member, "-o",
		`jsonpath={.metadata.resourceVersion} {.data.peer\.crt}`))
	version, encoded, ok := strings.Cut(strings.TrimSpace(raw), " ")
	if !ok {
		t.Fatalf("the Secret member-tls-%s has no peer certificate: %s", member, raw)
	}
	der, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		t.Fatal(err)
	}
	block, _ := pem.Decode(der)
	if block == nil {
		t.Fatalf("the peer certificate of the Secret member-tls-%s is not PEM", member)
	}
	certificate, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	if len(certificate.IPAddresses) != 1 {
		t.Fatalf("the peer certificate of the member %s names the addresses %v, want one", member,
			certificate.IPAddresses)
	}
	return memberTLSSecret{ResourceVersion: version, PeerAddress: certificate.IPAddresses[0].String()}
}

// serializableGet reads a key from the member of the Etcd object name at an address alone, with a serializable read,
// which the member answers from its own data.
func serializableGet(p clientPod, name, member, address, key, clientSecret string) (string, error) {
	data := fmt.Sprintf(`{"key": %q, "serializable": true}`, base64.StdEncoding.EncodeToString([]byte(key)))
	out, err := p.run(curlPostCommand("GET", memberTarget(name, member, address, "/v3/kv/range"), clientSecret, data))
	if err != nil {
		return "", err
	}
	ok, response, _ := findResponse(out, "GET")
	if !ok {
		return "", fmt.Errorf("the member %s does not answer the read: %s", member, out)
	}
	var result struct {
		KVs []struct {
			Value string `json:"value"`
		} `json:"kvs"`
	}
	if err := json.Unmarshal([]byte(response), &result); err != nil {
		return "", fmt.Errorf("the member %s answered with something other than a range: %w\n%s", member, err,
			response)
	}
	if len(result.KVs) == 0 {
		return "", fmt.Errorf("the member %s has no key %s: %s", member, key, response)
	}
	value, err := base64.StdEncoding.DecodeString(result.KVs[0].Value)
	return string(value), err
}

// comeback is what the test of ETCD-174 and ETCD-175 saw while the virtual machine of a member was deleted and the
// member came back.
type comeback struct {
	member string
	// replicas is the number of members of the cluster.
	replicas int
	// oldAddress and address are the addresses of the virtual machine before and after.
	oldAddress, address string
	// problems are what broke ETCD-174 while the member came back.
	problems []string
	// lists is how many member lists the cluster answered with while the member came back.
	lists int
	// unanswered is the first of the reads of the member list that got no member list while the member came back.
	unanswered error
	// value is what the member answered alone for the key written before, or the error of the read.
	value    string
	valueErr error
	// before and after are the Secret member-tls-<member> before and after.
	before, after memberTLSSecret
	// peerURLs is the peer URLs of the member in the member list after.
	peerURLs []string
	// members are the virtual machines of the cluster after.
	members []machine
}

// comeBack writes a key to the cluster of the Etcd object name, deletes the virtual machine of one of its members, and
// follows the member list until the member is ready again in a new virtual machine and the cluster has settled.
func comeBack(t *testing.T, name string, replicas int, member machine, clientSecret string) comeback {
	t.Helper()
	p := startClientPod(t, caSecretOf(name), clientSecret)
	key := "comeback-" + member.Name
	putKey(t, p, name, key, comebackValue)
	before, err := readPeerMemberList(p, name, clientSecret)
	if err != nil {
		t.Fatal(err)
	}
	result := comeback{member: member.Name, replicas: replicas, oldAddress: member.Address,
		before: readMemberTLSSecret(t, member.Name)}
	old := machineUID(t, member.Name)
	start := time.Now()
	mustOutput(t, kubectl("-n", etcdNamespace, "delete", "virtualmachineinstance", member.Name, "--wait=false"))

	wait.Poll{What: fmt.Sprintf("the member %s of the Etcd object %s to come back", member.Name, name),
		Within: memberReadyTimeout, Every: 2 * time.Second, Since: start}.Until(t, func() (bool, string) {
		if list, err := readPeerMemberList(p, name, clientSecret); err != nil {
			if result.unanswered == nil {
				result.unanswered = err
			}
		} else {
			result.lists++
			if len(list) != len(before) || !slices.Equal(idsOf(list), idsOf(before)) {
				result.problems = append(result.problems, fmt.Sprintf("the member list had the identifiers %v, "+
					"not %v, %v after the virtual machine was deleted", idsOf(list), idsOf(before),
					time.Since(start).Round(time.Second)))
			}
		}
		current := machineUID(t, member.Name)
		ready := false
		for _, n := range etcdNodes(t, name) {
			ready = ready || (n.Name == member.Name && n.Ready)
		}
		status := readEtcdStatus(t, name)
		return current != "" && current != old && ready && status.ReadyReplicas == replicas,
			fmt.Sprintf("virtual machine %q (deleted %q), member ready %v, %d ready replicas",
				current, old, ready, status.ReadyReplicas)
	})
	t.Logf("the member %s of the Etcd object %s was ready again in a new virtual machine %v after its virtual "+
		"machine was deleted", member.Name, name, time.Since(start).Round(time.Second))
	result.members = waitUntilSettledFor(t, name, replicas, changeSettleTime)
	for _, m := range result.members {
		if m.Name == member.Name {
			result.address = m.Address
		}
	}
	result.value, result.valueErr = serializableGet(p, name, member.Name, result.address, key, clientSecret)
	result.after = readMemberTLSSecret(t, member.Name)
	after, err := readPeerMemberList(p, name, clientSecret)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(idsOf(after), idsOf(before)) {
		result.problems = append(result.problems, fmt.Sprintf("the member list has the identifiers %v after the "+
			"member came back, not %v", idsOf(after), idsOf(before)))
	}
	for _, m := range after {
		if m.Name == member.Name {
			result.peerURLs = m.PeerURLs
		}
	}
	return result
}

// verifyCameBack checks ETCD-174 on what comeBack saw.
func verifyCameBack(t *testing.T, c comeback) {
	t.Helper()
	for _, problem := range c.problems {
		t.Error(problem)
	}
	t.Logf("the cluster answered %d member lists while the member %s came back", c.lists, c.member)
	if c.unanswered != nil {
		t.Logf("the first read of the member list that got none: %v", c.unanswered)
	}
	// A cluster of more than one member keeps its quorum while one member is gone, so it has to answer. One of one
	// member cannot answer until the member is back.
	if c.replicas > 1 && c.lists == 0 {
		t.Errorf("the cluster answered no member list while the member %s came back, so the identifiers were not "+
			"checked throughout", c.member)
	}
	if c.valueErr != nil {
		t.Errorf("the member %s that came back does not have the key written before: %v", c.member, c.valueErr)
	} else if c.value != comebackValue {
		t.Errorf("the member %s that came back has the value %q, want %q", c.member, c.value, comebackValue)
	}
}

// verifyNewAddress checks ETCD-175 on what comeBack saw: the peer URL of the member and the address in its peer
// certificate are the address of its new virtual machine, or the Secret is unchanged when the new virtual machine
// happened to get the address of the old one.
func verifyNewAddress(t *testing.T, c comeback) {
	t.Helper()
	want := []string{"https://" + c.address + ":2380"}
	if !slices.Equal(c.peerURLs, want) {
		t.Errorf("the member %s has the peer URLs %v in the member list, want %v", c.member, c.peerURLs, want)
	}
	if c.address == c.oldAddress {
		t.Logf("the new virtual machine of the member %s got the address %s of the old one", c.member, c.address)
		if c.after != c.before {
			t.Errorf("the Secret member-tls-%s changed although the address did not: %+v, then %+v", c.member,
				c.before, c.after)
		}
		return
	}
	if c.after.PeerAddress != c.address {
		t.Errorf("the peer certificate of the member %s names %s, not its new address %s", c.member,
			c.after.PeerAddress, c.address)
	}
}
