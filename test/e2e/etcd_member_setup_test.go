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
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

// The tests of this file look at how the operator sets up the members of an etcd cluster without etcdadm, with
// certificates that it issues (ETCD-132 to ETCD-134, ETCD-137, ETCD-140 to ETCD-144, and ETCD-151), in the virtual
// machines themselves.

// memberTLSSecretOf is the Secret that holds the certificates of a member.
func memberTLSSecretOf(member string) string {
	return "member-tls-" + member
}

// curlPeerCertificatesCommand is curlCertificatesCommand against port 2380 of a member, with the client certificate of
// clientSecret unless it is empty, which also prints "<label> EXIT <code>" with the exit code of curl. It speaks
// HTTP/1.1: the peer port of etcd answers its HTTP handlers only over HTTP/1.1, and curl that offers HTTP/2 fails
// after the TLS handshake with an error of the HTTP/2 framing layer.
func curlPeerCertificatesCommand(label string, to target, clientSecret string) string {
	options := fmt.Sprintf("--http1.1 --cacert /secrets/%s/tls.crt --resolve %s:2380:%s ", to.caSecret, to.host, to.address)
	if clientSecret != "" {
		options += fmt.Sprintf("--cert /secrets/%[1]s/tls.crt --key /secrets/%[1]s/tls.key ", clientSecret)
	}
	return fmt.Sprintf(`echo "%[1]s BEGIN"; curl -sS --max-time 10 -o /dev/null -w '%%{certs}' %[2]shttps://%[3]s:2380/version 2>&1; `+
		`code=$?; echo; echo "%[1]s END"; echo "%[1]s EXIT ${code}"`+"\n", label, options, to.host)
}

// exitOf returns the exit code that a command of curlPeerCertificatesCommand printed for a label.
func exitOf(out, label string) string {
	for _, line := range strings.Split(out, "\n") {
		if code, ok := strings.CutPrefix(line, label+" EXIT "); ok {
			return strings.TrimSpace(code)
		}
	}
	return ""
}

// verifyMemberPorts checks the certificates that every member presents on port 2379 and port 2380: they are the
// serving and the peer certificates of its Secret member-tls-<member>. A connection to port 2380 with the client
// certificate, which the authority signed, is accepted, and one without a certificate is refused.
func verifyMemberPorts(t *testing.T, name string, members []machine, clientSecret string) {
	t.Helper()
	var script strings.Builder
	for _, m := range members {
		to := memberTarget(name, m.Name, m.Address, "/version")
		script.WriteString(curlCertificatesCommand("CLIENT "+m.Name, to, clientSecret))
		script.WriteString(curlPeerCertificatesCommand("PEER "+m.Name, to, clientSecret))
		script.WriteString(curlPeerCertificatesCommand("ANONYMOUS "+m.Name, to, ""))
	}
	out := runClient(t, script.String(), caSecretOf(name), clientSecret)

	for _, m := range members {
		secret := memberTLSSecretOf(m.Name)
		for label, key := range map[string]string{"CLIENT " + m.Name: "server.crt", "PEER " + m.Name: "peer.crt"} {
			presented, err := presentedCertificate(out, label)
			if err != nil {
				t.Errorf("the member %s: %v", m.Name, err)
				continue
			}
			want := parseCertificatePEM(t, secret+" "+key, readSecretData(t, secret, key))
			if !bytes.Equal(presented.Raw, want.Raw) {
				t.Errorf("the member %s presents a certificate other than %s of %s (%s)",
					m.Name, key, secret, label)
			}
		}
		if code := exitOf(out, "PEER "+m.Name); code != "0" {
			t.Errorf("the member %s refused a connection to port 2380 with a certificate of the authority: "+
				"curl exited with %s", m.Name, code)
		}
		if code := exitOf(out, "ANONYMOUS "+m.Name); code == "0" || code == "" {
			t.Errorf("the member %s accepted a connection to port 2380 without a certificate: curl exited with %q",
				m.Name, code)
		}
	}
}

// middleLine returns a line from the middle of a PEM file, which is part of what it encodes.
func middleLine(t *testing.T, what string, data []byte) string {
	t.Helper()
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(lines) < 5 {
		t.Fatalf("%s is too short to search for", what)
	}
	return lines[len(lines)/2]
}

// verifyNoAuthorityKey checks that neither the private key of the authority nor that of the client certificate is in
// a virtual machine of the Etcd object name, nor in the cloud-init Secret of a member (ETCD-137).
func verifyNoAuthorityKey(t *testing.T, name string, members []machine) {
	t.Helper()
	guarded := map[string]string{
		"the private key of the authority": middleLine(t, caSecretOf(name),
			readSecretData(t, caSecretOf(name), "tls.key")),
		"the private key of the client certificate": middleLine(t, "api-client-"+name,
			readSecretData(t, "api-client-"+name, "tls.key")),
	}

	var script strings.Builder
	script.WriteString("found=0\n")
	for what, line := range guarded {
		fmt.Fprintf(&script, "if sudo grep -rlF -D skip -- '%s' /etc /opt /root /home /tmp /usr/local /var/lib /run "+
			"2>/dev/null; then echo 'FOUND %s'; found=1; fi\n", line, what)
	}
	script.WriteString("echo \"SEARCHED=${found}\"\n")
	sessions := runOverSSH(t, name, members, []string{loginUser}, script.String())
	for _, m := range members {
		s := sessions[m.Name][loginUser]
		searched, ok := s.valueOf("SEARCHED")
		if !ok {
			t.Errorf("the search on the member %s did not finish (exit %s):\n%s", m.Name, s.exit, s.output)
			continue
		}
		if searched != "0" {
			t.Errorf("the virtual machine of the member %s holds a private key that it must not:\n%s", m.Name, s.output)
		}
	}

	for _, m := range members {
		secret := "userdata-" + m.Name
		raw := mustOutput(t, kubectl("-n", etcdNamespace, "get", "secret", secret, "-o", "json"))
		var object struct {
			Data map[string][]byte `json:"data"`
		}
		if err := json.Unmarshal([]byte(raw), &object); err != nil {
			t.Fatalf("the Secret %s cannot be read: %v", secret, err)
		}
		if len(object.Data) == 0 {
			t.Errorf("the Secret %s holds nothing", secret)
		}
		for key, value := range object.Data {
			for what, line := range guarded {
				if strings.Contains(string(value), line) {
					t.Errorf("the key %s of the Secret %s holds %s", key, secret, what)
				}
			}
		}
	}
}

// memberSetupScript prints what ETCD-140 and ETCD-141 say about a member that is set up, one "<key>=<value>" line
// each.
const memberSetupScript = `
for f in /etc/etcd/pki/ca.crt /etc/etcd/pki/server.crt /etc/etcd/pki/server.key /etc/etcd/pki/peer.crt \
	/etc/etcd/pki/peer.key /etc/etcd/etcd.yaml /var/lib/etcd /usr/local/bin/etcd /usr/local/bin/etcdctl; do
	echo "STAT ${f}=$(sudo stat -c '%U %a %F' "${f}" 2>&1)"
done
echo "ENABLED=$(systemctl is-enabled etcd.service 2>&1)"
echo "ACTIVE=$(systemctl is-active etcd.service 2>&1)"
echo "RESTART=$(systemctl show -p Restart --value etcd.service 2>&1)"
pid=$(systemctl show -p MainPID --value etcd.service)
echo "EXE=$(sudo readlink "/proc/${pid}/exe" 2>&1)"
echo "CMDLINE=$(sudo tr '\0' ' ' < "/proc/${pid}/cmdline" 2>&1)"
echo "VERSION=$(/usr/local/bin/etcd --version 2>&1 | head -n 1)"
if command -v etcdadm >/dev/null 2>&1; then echo "ETCDADM=$(command -v etcdadm)"; else echo "ETCDADM=none"; fi
`

// verifyMemberSetup checks, in the virtual machine of every member, the files of ETCD-140, the unit of ETCD-141, the
// version of the binary that ETCD-142 downloads, and that no etcdadm is there (ETCD-144).
func verifyMemberSetup(t *testing.T, name string, members []machine, version string) {
	t.Helper()
	sessions := runOverSSH(t, name, members, []string{loginUser}, memberSetupScript)
	want := map[string]string{
		"STAT /etc/etcd/pki/ca.crt":     "root 644 regular file",
		"STAT /etc/etcd/pki/server.crt": "root 644 regular file",
		"STAT /etc/etcd/pki/server.key": "root 600 regular file",
		"STAT /etc/etcd/pki/peer.crt":   "root 644 regular file",
		"STAT /etc/etcd/pki/peer.key":   "root 600 regular file",
		"STAT /etc/etcd/etcd.yaml":      "root 644 regular file",
		"STAT /var/lib/etcd":            "root 700 directory",
		"STAT /usr/local/bin/etcd":      "root 755 regular file",
		"STAT /usr/local/bin/etcdctl":   "root 755 regular file",
		"ENABLED":                       "enabled",
		"ACTIVE":                        "active",
		"RESTART":                       "on-failure",
		"EXE":                           "/usr/local/bin/etcd",
		"VERSION":                       "etcd Version: " + version,
		"ETCDADM":                       "none",
	}
	for _, m := range members {
		s := sessions[m.Name][loginUser]
		if s.exit != "0" {
			t.Errorf("on the member %s, the script exited with %s:\n%s", m.Name, s.exit, s.output)
			continue
		}
		for key, value := range want {
			if got, _ := s.valueOf(key); got != value {
				t.Errorf("on the member %s, %s is %q, want %q", m.Name, key, got, value)
			}
		}
		if cmdline, _ := s.valueOf("CMDLINE"); strings.TrimSpace(cmdline) !=
			"/usr/local/bin/etcd --config-file=/etc/etcd/etcd.yaml" {
			t.Errorf("on the member %s, etcd runs as %q", m.Name, cmdline)
		}
	}
}

// verifyNoLearner checks that the member list of every member has no learner (ETCD-151).
func verifyNoLearner(t *testing.T, name string, members []machine, clientSecret string) {
	t.Helper()
	var script strings.Builder
	for _, m := range members {
		script.WriteString(curlPostCommand("MEMBERS "+m.Name,
			memberTarget(name, m.Name, m.Address, "/v3/cluster/member/list"), clientSecret, "{}"))
	}
	out := runClient(t, script.String(), caSecretOf(name), clientSecret)
	for _, m := range members {
		ok, response := responseOf(t, out, "MEMBERS "+m.Name)
		if !ok {
			t.Errorf("the member list cannot be read from the member %s: %s", m.Name, response)
			continue
		}
		var list struct {
			Members []struct {
				Name      string `json:"name"`
				IsLearner bool   `json:"isLearner"`
			} `json:"members"`
		}
		if err := json.Unmarshal([]byte(response), &list); err != nil {
			t.Errorf("the member %s answered with something other than a member list: %v\n%s", m.Name, err, response)
			continue
		}
		if len(list.Members) != len(members) {
			t.Errorf("the member list of the member %s has %d entries, want %d", m.Name, len(list.Members), len(members))
		}
		for _, entry := range list.Members {
			if entry.IsLearner {
				t.Errorf("the member list of the member %s has the learner %q: %s", m.Name, entry.Name, response)
			}
		}
	}
}
