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
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

// The end-to-end step of ETCD-217, ETCD-220, and ETCD-221 of docs/specs/etcd/spec.md: a member whose SSH server cannot
// be reached keeps its certificates, which the condition CertificatesUpToDate reports before they expire, and the
// report clears once the member can be reached again. It runs in TestControlPlaneCertificateRotation, on the etcd
// cluster of the control plane, after the replacement of CP-024 and ETCD-193, with the operator running with
// rotationValidity.

const (
	// overdueGracePeriod is the grace period of the term "overdue" for rotationValidity: a twelfth of it.
	overdueGracePeriod = rotationValidity / 12
	// overdueReportWithin is the time within which ETCD-217 says that an overdue certificate is reported.
	overdueReportWithin = time.Minute
	// overdueClearWithin is the time within which ETCD-220 says that the report clears.
	overdueClearWithin = 5 * time.Minute
	// overdueLeadTime is the least time before the certificates of the member become due that the step blocks its SSH
	// server, so that no replacement succeeds before.
	overdueLeadTime = 2 * time.Minute
	// sshBlockPolicy is the NetworkPolicy that lets only etcd reach the Pod of the virtual machine of a member: its
	// ports 2379 and 2380, and not the SSH server on port 22.
	sshBlockPolicy = `{"apiVersion": "networking.k8s.io/v1", "kind": "NetworkPolicy",
		"metadata": {"name": %q, "namespace": %q},
		"spec": {"podSelector": {"matchLabels": {"vm.kubevirt.io/name": %q}}, "policyTypes": ["Ingress"],
			"ingress": [{"ports": [{"protocol": "TCP", "port": 2379}, {"protocol": "TCP", "port": 2380}]}]}}`
)

// certificateReport is what the step reads of the report of an Etcd object.
type certificateReport struct {
	ExpirationTime string `json:"certificatesExpirationTime"`
	Conditions     []struct {
		Type    string `json:"type"`
		Status  string `json:"status"`
		Reason  string `json:"reason"`
		Message string `json:"message"`
	} `json:"conditions"`
}

// readCertificateReport reads the condition CertificatesUpToDate and status.certificatesExpirationTime of an Etcd
// object, and the status, reason, and message of the condition.
func readCertificateReport(t *testing.T, name string) (string, string, string, time.Time) {
	t.Helper()
	var report certificateReport
	raw := mustOutput(t, kubectl("-n", etcdNamespace, "get", "etcd", name, "-o", "jsonpath={.status}"))
	if err := json.Unmarshal([]byte(raw), &report); err != nil {
		t.Fatalf("the status of the Etcd object %s cannot be read: %v\n%s", name, err, raw)
	}
	var expiration time.Time
	if report.ExpirationTime != "" {
		var err error
		if expiration, err = time.Parse(time.RFC3339, report.ExpirationTime); err != nil {
			t.Fatalf("status.certificatesExpirationTime %q of %s is not a time: %v", report.ExpirationTime, name, err)
		}
	}
	for _, c := range report.Conditions {
		if c.Type == "CertificatesUpToDate" {
			return c.Status, c.Reason, c.Message, expiration
		}
	}
	return "", "", "", expiration
}

// installedNotAfter reads the end of the certificates that a member uses, as its EtcdNode object records it.
func installedNotAfter(t *testing.T, member string) time.Time {
	t.Helper()
	raw := strings.TrimSpace(mustOutput(t, kubectl("-n", etcdNamespace, "get", "etcdnode", member,
		"-o", "jsonpath={.status.installedCertificateNotAfter}")))
	end, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		t.Fatalf("status.installedCertificateNotAfter %q of %s is not a time: %v", raw, member, err)
	}
	return end
}

// verifyOverdueReport blocks the SSH server of one member of the Etcd object name until the condition
// CertificatesUpToDate names it, which is to be within one minute after its certificates become overdue and before
// they expire, then lets it through again and waits for the condition to be True and the field to move on.
func verifyOverdueReport(t *testing.T, name string) {
	t.Helper()
	var member string
	for _, node := range etcdNodes(t, name) {
		if !node.Deleting {
			member = node.Name
			break
		}
	}
	if member == "" {
		t.Fatalf("the Etcd object %s has no member", name)
	}
	if status, reason, message, _ := readCertificateReport(t, name); status != "True" {
		t.Fatalf("CertificatesUpToDate of %s is %q (%s: %s) before the step", name, status, reason, message)
	}

	// The policy goes in well before the certificates of the member become due, so that they are not replaced.
	end := installedNotAfter(t, member)
	if time.Until(end.Add(-rotationValidity/3)) < overdueLeadTime {
		t.Logf("waiting for the certificates of %s, which end at %v, to be replaced first", member, end)
		deadline := end.Add(rotationWithin + rotationPollSlack)
		for installedNotAfter(t, member).Equal(end) {
			if time.Now().After(deadline) {
				t.Fatalf("the certificates of %s that end at %v were not replaced", member, end)
			}
			time.Sleep(5 * time.Second)
		}
		end = installedNotAfter(t, member)
	}

	policy := "block-ssh-" + member
	apply := kubectl("apply", "-f", "-")
	apply.Stdin = strings.NewReader(fmt.Sprintf(sshBlockPolicy, policy, etcdNamespace, member))
	mustOutput(t, apply)
	removed := false
	remove := func() {
		if !removed {
			mustOutput(t, kubectl("-n", etcdNamespace, "delete", "networkpolicy", policy, "--ignore-not-found"))
			removed = true
		}
	}
	t.Cleanup(remove)

	overdueAt := end.Add(-rotationValidity/3 + overdueGracePeriod)
	t.Logf("blocked the SSH server of %s, whose certificates become overdue at %v and expire at %v", member,
		overdueAt, end)
	deadline := overdueAt.Add(overdueReportWithin + rotationPollSlack)
	var expiration time.Time
	for {
		status, reason, message, current := readCertificateReport(t, name)
		if status == "False" {
			if reason != "MemberCertificatesOverdue" || !strings.Contains(message, member) ||
				!strings.Contains(message, end.UTC().Format(time.RFC3339)) {
				t.Fatalf("CertificatesUpToDate of %s is False with %s: %s, and does not name %s and %v", name,
					reason, message, member, end)
			}
			if time.Now().Before(overdueAt) {
				t.Fatalf("CertificatesUpToDate of %s became False at %v, before %v: %s", name, time.Now(),
					overdueAt, message)
			}
			t.Logf("CertificatesUpToDate became False at %v: %s", time.Now(), message)
			expiration = current
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("CertificatesUpToDate of %s is %q (%s) %v after the certificates of %s became overdue at %v",
				name, status, reason, overdueReportWithin, member, overdueAt)
		}
		time.Sleep(5 * time.Second)
	}
	if !time.Now().Before(end) {
		t.Errorf("the certificates of %s were reported after they had expired at %v", member, end)
	}
	if expiration.After(end) {
		t.Errorf("status.certificatesExpirationTime %v is after the end %v of the certificates of %s", expiration,
			end, member)
	}

	remove()
	deadline = time.Now().Add(overdueClearWithin + rotationPollSlack)
	for {
		status, reason, message, current := readCertificateReport(t, name)
		if status == "True" && current.After(expiration) {
			t.Logf("CertificatesUpToDate became True at %v, and the certificates expire first at %v", time.Now(),
				current)
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("CertificatesUpToDate of %s is %q (%s: %s) with the expiration %v, %v after the SSH server of "+
				"%s was let through again", name, status, reason, message, current, overdueClearWithin, member)
		}
		time.Sleep(5 * time.Second)
	}
}
