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
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kkohtaka/kubernetesimal/test/e2e/election"
	"github.com/kkohtaka/kubernetesimal/test/e2e/wait"
)

// The end-to-end test of CP-024 of docs/specs/controlplane/spec.md: the etcd client certificate of the API server is
// replaced before it expires, without a restart of the API server. It runs in a test function of its own, because it
// waits about eight minutes for the certificate to become due, be replaced, and expire, and CI runs it in a shard of
// its own (hack/e2e/shards), beside the other tests of the control plane.

const (
	// rotationValidity is the value of --etcd-certificate-validity that TestControlPlaneCertificateRotation runs the
	// operator with, the shortest that ETCD-191 accepts, so that a certificate becomes due and expires within the
	// test (decision 59 of the etcd plan).
	rotationValidity = 10 * time.Minute
	// rotationBackdate is how long before it is issued a certificate becomes valid (ETCD-190).
	rotationBackdate = 5 * time.Minute
	// rotationWithin is the time within which CP-024 says that a due certificate is replaced.
	rotationWithin = time.Minute
	// rotationPollSlack is how much later than rotationWithin the test may see a replacement, for the interval at
	// which it reads the Secret.
	rotationPollSlack = 10 * time.Second
	// rotationProbeInterval is how often the client of CP-024 creates a Namespace in the workload cluster.
	rotationProbeInterval = 3 * time.Second
	// etcdRestartReadyTimeout is how long a member may take to be ready again after etcd was restarted in it.
	etcdRestartReadyTimeout = 2 * time.Minute
	// validityFlag is the flag of the operator that sets the validity (ETCD-190).
	validityFlag = "--etcd-certificate-validity"
)

// operatorArgs returns the index of the container manager in the Pod template of the operator, and its arguments.
func operatorArgs(t *testing.T) (int, []string) {
	t.Helper()
	var deployment struct {
		Spec struct {
			Template struct {
				Spec struct {
					Containers []struct {
						Name string   `json:"name"`
						Args []string `json:"args"`
					} `json:"containers"`
				} `json:"spec"`
			} `json:"template"`
		} `json:"spec"`
	}
	raw := mustOutput(t, kubectl("-n", operatorNamespace, "get", "deployment", operatorDeployment, "-o", "json"))
	if err := json.Unmarshal([]byte(raw), &deployment); err != nil {
		t.Fatal(err)
	}
	for i, c := range deployment.Spec.Template.Spec.Containers {
		if c.Name == "manager" {
			return i, c.Args
		}
	}
	t.Fatalf("the Deployment %s has no container manager", operatorDeployment)
	return 0, nil
}

// setOperatorValidity runs the operator with --etcd-certificate-validity set to a value, or without the flag when the
// value is empty, and waits until the Deployment of the operator has rolled out. That replaces the Pod of the operator
// and loses its log, so the log is kept first, up to the moment when the old Pod is gone: see keepOperatorLog. The
// cleanup of useShortValidity calls it too, after every cleanup that was registered later, so that what is kept
// covers the test and its cleanups.
func setOperatorValidity(t *testing.T, value string) {
	t.Helper()
	why := "before-the-default-validity"
	if value != "" {
		why = "before-the-validity-" + value
	}
	stop := keepOperatorLog(t, why)
	// The old Pod is gone once the rollout is over, so its log has ended or ends within moments. When the rollout
	// fails, the old Pod may stay, and its log is kept until now.
	rolledOut := false
	defer func() {
		if rolledOut {
			stop(30*time.Second, true)
		} else {
			stop(0, false)
		}
	}()
	index, args := operatorArgs(t)
	args = slices.DeleteFunc(args, func(arg string) bool { return strings.HasPrefix(arg, validityFlag+"=") })
	if value != "" {
		args = append(args, validityFlag+"="+value)
	}
	patch, err := json.Marshal([]map[string]any{{
		"op": "replace", "path": fmt.Sprintf("/spec/template/spec/containers/%d/args", index), "value": args,
	}})
	if err != nil {
		t.Fatal(err)
	}
	mustOutput(t, kubectl("-n", operatorNamespace, "patch", "deployment", operatorDeployment, "--type=json",
		"-p", string(patch)))
	if out, err := output(kubectl("-n", operatorNamespace, "rollout", "status", "deployment", operatorDeployment,
		"--timeout=5m")); err != nil {
		t.Fatalf("the operator did not roll out with %s=%s: %v\n%s", validityFlag, value, err, out)
	}
	// The rollout is complete once the new Pod is available, while the old one may still be shutting down. The tests
	// that come later look at every Pod of the operator, so the old one has to be gone.
	want := strings.TrimSpace(mustOutput(t, kubectl("-n", operatorNamespace, "get", "deployment", operatorDeployment,
		"-o", "jsonpath={.spec.replicas}")))
	wait.Poll{What: fmt.Sprintf("the operator to have %s Pods after it rolled out", want), Within: 2 * time.Minute,
		Every: 2 * time.Second}.Until(t, func() (bool, string) {
		pods := strings.Fields(mustOutput(t, kubectl("-n", operatorNamespace, "get", "pods", "-l", operatorSelector,
			"-o", "jsonpath={.items[*].metadata.name}")))
		return fmt.Sprint(len(pods)) == want, fmt.Sprintf("the Pods %v", pods)
	})
	rolledOut = true
}

// useShortValidity runs the operator with rotationValidity until the test ends.
func useShortValidity(t *testing.T) {
	t.Helper()
	t.Cleanup(func() { setOperatorValidity(t, "") })
	setOperatorValidity(t, rotationValidity.String())
}

// podIdentity is what shows that a Pod was restarted or replaced.
type podIdentity struct {
	UID      string
	Restarts int
}

// apiServerPods returns the Pods of the API server of the test, by name.
func apiServerPods(t *testing.T) map[string]podIdentity {
	t.Helper()
	var list struct {
		Items []struct {
			Metadata struct {
				Name string `json:"name"`
				UID  string `json:"uid"`
			} `json:"metadata"`
			Status struct {
				ContainerStatuses []struct {
					RestartCount int `json:"restartCount"`
				} `json:"containerStatuses"`
			} `json:"status"`
		} `json:"items"`
	}
	raw := mustOutput(t, kubectl("-n", etcdNamespace, "get", "pods", "-l",
		controlPlaneInstanceLabel+"="+controlPlaneName+","+controlPlaneComponentLabel+"=apiserver", "-o", "json"))
	if err := json.Unmarshal([]byte(raw), &list); err != nil {
		t.Fatal(err)
	}
	pods := map[string]podIdentity{}
	for _, item := range list.Items {
		p := podIdentity{UID: item.Metadata.UID}
		for _, c := range item.Status.ContainerStatuses {
			p.Restarts += c.RestartCount
		}
		pods[item.Metadata.Name] = p
	}
	return pods
}

// startCreationProbe starts the client of CP-024: a loop in the client with the administrator's kubeconfig that
// creates a Namespace in the workload cluster every few seconds, each with a connection of its own, and writes one line
// for each to a file in the format of namespaceProbe.
func startCreationProbe(t *testing.T, admin clientPod) namespaceProbe {
	t.Helper()
	p := namespaceProbe{admin: admin, file: fmt.Sprintf("/tmp/creation-%d", time.Now().UnixNano())}
	loop := fmt.Sprintf(`i=0
while [ ! -e %[1]s.stop ]; do
  i=$((i+1))
  sent=$(date +%%s)
  ( if out=$(kubectl create namespace "rotation-${sent}-${i}" --request-timeout=%[2]ds 2>&1); then
      echo "${sent} OK"; else echo "${sent} FAILED $(echo "${out}" | tr '\n' ' ')"; fi ) >>%[1]s &
  sleep %[3]d
done`, p.file, int(namespaceProbeTimeout.Seconds()), int(rotationProbeInterval.Seconds()))
	admin.mustRun(t, "touch "+p.file)
	loopCmd := kubectl("-n", etcdNamespace, "exec", admin.name, "--", "sh", "-c", loop)
	var loopOutput bytes.Buffer
	loopCmd.Stdout = &loopOutput
	loopCmd.Stderr = &loopOutput
	if err := loopCmd.Start(); err != nil {
		t.Fatalf("the client that creates Namespaces could not be started: %v", err)
	}
	t.Cleanup(func() {
		_, _ = admin.run("touch " + p.file + ".stop")
		done := make(chan error, 1)
		go func() { done <- loopCmd.Wait() }()
		select {
		case <-done:
		case <-time.After(30 * time.Second):
			_ = loopCmd.Process.Kill()
			<-done
		}
	})
	return p
}

// expectProbeSucceeded fails the test for every request of a probe that failed, unless CP-024 excepts them as
// expectExcused decides with the evidence, and when it had fewer answers than a number.
func expectProbeSucceeded(t *testing.T, p namespaceProbe, atLeast int, evidence func() election.Evidence) {
	t.Helper()
	results := p.results(t)
	var failed []string
	var requests []election.Request
	for _, r := range results {
		requests = append(requests, election.Request{Sent: r.sent, OK: r.ok, Error: r.error})
		if !r.ok {
			failed = append(failed, fmt.Sprintf("%s: %s", time.Unix(r.sent, 0).UTC().Format(time.TimeOnly), r.error))
		}
	}
	if len(failed) > 0 {
		expectExcused(t, fmt.Sprintf("%d of the %d requests of the client failed", len(failed), len(results)),
			failed, requests, namespaceProbeTimeout, evidence)
	}
	if len(results) < atLeast {
		t.Errorf("the client had %d answers, want at least %d", len(results), atLeast)
	}
}

// waitForCertificateReplaced waits until the certificate of a Secret has another serial number than a certificate,
// until within after since, and returns the new one and when the test saw it.
func waitForCertificateReplaced(t *testing.T, secret, what string, old []byte, since time.Time,
	within time.Duration) ([]byte, time.Time) {
	t.Helper()
	var current []byte
	wait.Poll{What: fmt.Sprintf("%s in the Secret %s to be replaced", what, secret), Within: within,
		Every: 5 * time.Second, Since: since}.Until(t, func() (bool, string) {
		current = readSecretData(t, secret, "tls.crt")
		return !bytes.Equal(current, old), fmt.Sprintf("not replaced since %v", since)
	})
	return current, time.Now()
}

// restartEtcdIn restarts etcd in the virtual machine of a member over SSH, and waits until every member of the cluster
// of the test is ready again.
func restartEtcdIn(t *testing.T, m machine) {
	t.Helper()
	sessions := runOverSSH(t, controlPlaneEtcd, []machine{m}, []string{loginUser},
		"sudo systemctl restart etcd.service\necho \"RESTARTED=$?\"\n")
	s := sessions[m.Name][loginUser]
	if got, _ := s.valueOf("RESTARTED"); s.exit != "0" || got != "0" {
		t.Fatalf("etcd could not be restarted in the member %s: exit %s\n%s", m.Name, s.exit, s.output)
	}
	// The status follows the members with the probes of the operator, every few seconds.
	time.Sleep(15 * time.Second)
	wait.Poll{What: fmt.Sprintf("the members to be all ready after etcd was restarted in %s", m.Name),
		Within: etcdRestartReadyTimeout, Every: 5 * time.Second}.Until(t, func() (bool, string) {
		status := readEtcdStatus(t, controlPlaneEtcd)
		return status.ReadyReplicas == controlPlaneEtcdReplicas && status.condition("MembersHealthy") == "True",
			fmt.Sprintf("%+v", status)
	})
}

// TestControlPlaneCertificateRotation creates an etcd cluster of three members and a control plane of two replicas on
// it, as TestControlPlane does, with the operator running with rotationValidity, and verifies that the certificates of
// the etcd layer are replaced before they expire.
func TestControlPlaneCertificateRotation(t *testing.T) {
	// The operator runs with the shortest validity of the certificates of the etcd layer from before the Etcd object
	// is created, so that CP-024 sees the etcd client certificate of the API server replaced and expire, and ETCD-193
	// to ETCD-196 the certificates of the members. It goes back to the default after the objects are deleted, since
	// this cleanup is registered first.
	useShortValidity(t)
	setUpControlPlane(t)
	c := controlPlaneClients{admin: startAdminClient(t)}

	// The replicas of the API server run undisturbed from their start until the certificate that they were started
	// with has expired.
	t.Run("[CP-024] [ETCD-193] [ETCD-194] [ETCD-195] [ETCD-196] the etcd client certificate of the API server and "+
		"the certificates of the etcd members are replaced within one minute after they become due, without a "+
		"restart of the API server or of etcd or a failed request, and the API server and every member work after "+
		"the replaced certificates have expired and etcd was restarted in every member", func(t *testing.T) {
		verifyEtcdClientRotation(t, c)
	})

	t.Run("[ETCD-217] [ETCD-220] [ETCD-221] the certificates of a member whose SSH server cannot be reached are "+
		"reported within one minute after they become overdue and before they expire, and the report clears once "+
		"they are replaced", func(t *testing.T) {
		verifyOverdueReport(t, controlPlaneEtcd)
	})
}

// verifyEtcdClientRotation verifies CP-024.
func verifyEtcdClientRotation(t *testing.T, c controlPlaneClients) {
	t.Helper()
	secret := controlPlaneName + "-apiserver-etcd-client"
	authority := readCACertificate(t, controlPlaneEtcd)
	oldPEM := readSecretData(t, secret, "tls.crt")
	old := parseCertificatePEM(t, "the Secret "+secret, oldPEM)
	if got, want := old.NotAfter.Sub(old.NotBefore), rotationBackdate+rotationValidity; got != want {
		t.Fatalf("the certificate of CP-015 is valid for %v, want %v (ETCD-190 with %s=%v)", got, want,
			validityFlag, rotationValidity)
	}
	pods := apiServerPods(t)
	if len(pods) != controlPlaneReplicas {
		t.Fatalf("the API server has the Pods %v, want %d", pods, controlPlaneReplicas)
	}
	generation := mustOutput(t, kubectl("-n", etcdNamespace, "get", "deployment", controlPlaneName+"-apiserver",
		"-o", "jsonpath={.metadata.generation}"))
	oldKey := readSecretData(t, secret, "tls.key")
	// The certificates of the members of the etcd cluster become due and expire in the same minutes (ETCD-193 to
	// ETCD-196).
	members := startMemberRotation(t, controlPlaneEtcd, controlPlaneEtcdReplicas)
	probe := startCreationProbe(t, c.admin)
	probeStarted := time.Now()

	dueAt := old.NotAfter.Add(-rotationValidity / 3)
	t.Logf("the certificate of CP-015 becomes due at %v and expires at %v", dueAt, old.NotAfter)
	newPEM, seen := waitForCertificateReplaced(t, secret, "the certificate of CP-015", oldPEM,
		dueAt, rotationWithin+rotationPollSlack)
	t.Logf("the certificate was replaced by %v", seen)
	replaced := parseCertificatePEM(t, "the Secret "+secret, newPEM)
	if replaced.Subject.CommonName != "kube-apiserver-etcd-client" {
		t.Errorf("the new certificate has the common name %q", replaced.Subject.CommonName)
	}
	if err := replaced.CheckSignatureFrom(authority); err != nil {
		t.Errorf("the new certificate is not signed by the etcd authority: %v", err)
	}
	if got, want := replaced.NotAfter.Sub(replaced.NotBefore), rotationBackdate+rotationValidity; got != want {
		t.Errorf("the new certificate is valid for %v, want %v", got, want)
	}
	if bytes.Equal(readSecretData(t, secret, "tls.key"), oldKey) {
		t.Error("the private key was not replaced")
	}

	members.verifyReplaced(t)

	// The certificate that the API server was started with expires, and the replicas keep running on the new one.
	if wait := time.Until(old.NotAfter.Add(30 * time.Second)); wait > 0 {
		t.Logf("waiting %v until the replaced certificate has expired", wait.Round(time.Second))
		time.Sleep(wait)
	}
	members.verifyAfterExpiry(t)
	probed := time.Since(probeStarted)
	c.admin.mustRun(t, "touch "+probe.file+".stop")
	// The last requests may still be on their way.
	time.Sleep(namespaceProbeTimeout + time.Second)
	// The loop sleeps between requests and starts kubectl for each, so it sends somewhat fewer than one per interval.
	expectProbeSucceeded(t, probe, int(probed/rotationProbeInterval)/2, members.evidence)
	if after := apiServerPods(t); fmt.Sprint(after) != fmt.Sprint(pods) {
		t.Errorf("the Pods of the API server changed while the certificate was replaced: before %v, after %v",
			pods, after)
	}
	if after := mustOutput(t, kubectl("-n", etcdNamespace, "get", "deployment", controlPlaneName+"-apiserver",
		"-o", "jsonpath={.metadata.generation}")); after != generation {
		t.Errorf("the Deployment of the API server changed from the generation %s to %s", generation, after)
	}

	// Restarting etcd closes the connections that the API server opened with the certificate that has expired.
	for _, m := range machines(t) {
		if m.Deleting {
			continue
		}
		t.Logf("restarting etcd in the member %s", m.Name)
		restartEtcdIn(t, m)
	}
	members.verifyIdentifiers(t)
	name := fmt.Sprintf("after-rotation-%d", time.Now().Unix())
	wait.Poll{What: "the API server to create and read a Namespace after etcd was restarted in every member",
		Within: etcdRestartReadyTimeout, Every: 5 * time.Second}.Until(t, func() (bool, string) {
		// A creation that was answered too late for the client may have created it.
		out, err := c.admin.run(fmt.Sprintf(
			"{ kubectl create namespace %[1]s || kubectl get namespace %[1]s; } >/dev/null && "+
				"kubectl get namespace %[1]s -o name", name))
		return err == nil && strings.Contains(out, "namespace/"+name), fmt.Sprintf("%v\n%s", err, out)
	})
	if after := apiServerPods(t); fmt.Sprint(after) != fmt.Sprint(pods) {
		t.Errorf("the Pods of the API server changed after etcd was restarted: before %v, after %v", pods, after)
	}
}
