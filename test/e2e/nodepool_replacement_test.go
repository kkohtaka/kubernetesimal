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

// The checks of this file belong to TestNodePool: the replacement of the nodes when their image changes, from the
// containerDisk of the node image to a PersistentVolumeClaim that holds a second node image, the loss of the virtual
// machine of a node, the deletion of that PersistentVolumeClaim, and the agents of the tunnel while no konnectivity
// server runs.
package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

const (
	// secondNodeImageDockerfile names the second node image in its FROM line, by tag and digest.
	secondNodeImageDockerfile = "hack/e2e/node-image-second/Dockerfile"
	// nodeImageClaim is the DataVolume and the PersistentVolumeClaim into which hack/e2e/image.sh imports the second
	// node image, and which the node pool boots from after the replacement.
	nodeImageClaim = "node-image-second"
	// nodeImageClaimSize is the size of nodeImageClaim. The disk of the node image is 8 GiB (hack/nodeimage/build.sh),
	// and the importer keeps some of the claim for the file system.
	nodeImageClaimSize = "9Gi"
	// imageImportTimeout is how long installing the importer and importing the second node image may take, since the
	// test started it. The import of an image of the same size took about a minute on a hosted runner (issue #476).
	imageImportTimeout = 30 * time.Minute
	// replacementTimeout is how long replacing both nodes may take: two nodes boot, join, and become ready one after
	// the other, and two are drained.
	replacementTimeout = 30 * time.Minute
	// agentChangeTimeout is how long the agents of the tunnel may take to become not ready once no konnectivity
	// server runs.
	agentChangeTimeout = 2 * time.Minute
	// oneServerFor is how long the agents are asked for /readyz while one konnectivity server runs.
	oneServerFor = 30 * time.Second
	// markerFile is the file that the test writes on the boot disk of a node, for NP-012.
	markerFile = "/var/lib/kubernetesimal-e2e-marker"
)

// imageImport is a run of hack/e2e/image.sh in the background, which installs the Containerized Data Importer unless
// the cluster has it, and imports the second node image into nodeImageClaim.
type imageImport struct {
	done   chan struct{}
	output string
	err    error
	took   time.Duration
}

// startImageImport starts hack/e2e/image.sh for the second node image. It is stopped, if it still runs, when the test
// ends.
func startImageImport(t *testing.T) *imageImport {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	i := &imageImport{done: make(chan struct{})}
	cmd := exec.CommandContext(ctx, "hack/e2e/image.sh", secondNodeImageDockerfile, nodeImageClaim,
		nodeImageClaimSize)
	cmd.Dir = repositoryRoot
	began := time.Now()
	go func() {
		defer close(i.done)
		out, err := cmd.CombinedOutput()
		i.output, i.err, i.took = string(out), err, time.Since(began)
	}()
	t.Cleanup(func() {
		cancel()
		<-i.done
	})
	return i
}

// wait waits until the import has finished, and fails the test unless it succeeded within imageImportTimeout of its
// start.
func (i *imageImport) wait(t *testing.T, started time.Time) {
	t.Helper()
	select {
	case <-i.done:
	case <-time.After(time.Until(started.Add(imageImportTimeout))):
		t.Fatalf("hack/e2e/image.sh did not import %s within %v", secondNodeImageDockerfile, imageImportTimeout)
	}
	t.Logf("hack/e2e/image.sh took %v, and printed:\n%s", i.took, i.output)
	if i.err != nil {
		t.Fatalf("hack/e2e/image.sh failed to import %s: %v", secondNodeImageDockerfile, i.err)
	}
}

// prepareImageClaim waits for the import of the second node image, and leaves nodeImageClaim as a user's claim: the
// DataVolume is deleted and the claim kept, so that the importer neither owns the claim nor imports the image again
// once the claim is deleted (NP-014). It returns the fingerprint of the image in the claim, before any node used it.
func prepareImageClaim(t *testing.T, s *nodePoolSuite) string {
	t.Helper()
	s.image.wait(t, s.imageSince)
	source := strings.TrimSpace(mustOutput(t, kubectl("-n", etcdNamespace, "get", "datavolume", nodeImageClaim,
		"-o", "jsonpath={.spec.source.registry.url}")))
	t.Logf("the PersistentVolumeClaim %s holds %s, imported from %s", nodeImageClaim,
		nodeImageOf(t, secondNodeImageDockerfile), source)
	mustOutput(t, kubectl("-n", etcdNamespace, "delete", "datavolume", nodeImageClaim, "--cascade=orphan",
		"--timeout=2m"))
	phase := strings.TrimSpace(mustOutput(t, kubectl("-n", etcdNamespace, "get", "persistentvolumeclaim",
		nodeImageClaim, "-o", "jsonpath={.status.phase}")))
	if phase != "Bound" {
		t.Fatalf("the PersistentVolumeClaim %s is %q after the import, not Bound", nodeImageClaim, phase)
	}
	return claimFingerprint(t, nodeImageClaim)
}

// claimFingerprintBytes is how much of the start of a disk image claimFingerprint hashes. Hashing all of the 8 GiB
// of the disk of the node image took up to four minutes with the tools of clientImage.
const claimFingerprintBytes = 64 << 20

// claimFingerprint returns what shows that the disk image disk.img in a PersistentVolumeClaim of etcdNamespace has
// not been written to, read from a Pod that mounts the claim read-only: its size, its inode, the times of its last
// modification and of the last change of its inode, which any write changes, and the SHA-256 of its first
// claimFingerprintBytes, which hold its partition table and boot loader.
func claimFingerprint(t *testing.T, claim string) string {
	t.Helper()
	name := fmt.Sprintf("claim-fingerprint-%d", time.Now().UnixNano())
	applyManagementObject(t, map[string]any{
		"apiVersion": "v1", "kind": "Pod",
		"metadata": map[string]string{"name": name, "namespace": etcdNamespace},
		"spec": map[string]any{
			"restartPolicy": "Never",
			"containers": []map[string]any{{
				"name": "fingerprint", "image": clientImage,
				"command": []string{"sh", "-c", fmt.Sprintf(`set -e
ls -ln /claim
echo "STAT $(stat -c '%%s %%i %%y %%z' /claim/disk.img)"
echo "HEAD $(head -c %d /claim/disk.img | sha256sum | cut -d ' ' -f 1)"`, claimFingerprintBytes)},
				"volumeMounts": []map[string]any{{"name": "claim", "mountPath": "/claim", "readOnly": true}},
			}},
			"volumes": []map[string]any{{
				"name": "claim", "persistentVolumeClaim": map[string]any{"claimName": claim, "readOnly": true},
			}},
		},
	})
	t.Cleanup(func() {
		_, _ = output(kubectl("-n", etcdNamespace, "delete", "pod", name, "--wait=false"))
	})
	if out, err := output(kubectl("-n", etcdNamespace, "wait", "pod", name,
		"--for=jsonpath={.status.phase}=Succeeded", "--timeout=5m")); err != nil {
		logs, _ := output(kubectl("-n", etcdNamespace, "logs", name, "--tail=-1"))
		t.Fatalf("the disk image of the PersistentVolumeClaim %s could not be read: %v\n%s\n%s", claim, err, out,
			logs)
	}
	out := mustOutput(t, kubectl("-n", etcdNamespace, "logs", name, "--tail=-1"))
	stat, head := strings.Join(fieldsAfterLine(out, "STAT"), " "), strings.Join(fieldsAfterLine(out, "HEAD"), " ")
	if stat == "" || len(head) != 64 {
		t.Fatalf("the PersistentVolumeClaim %s holds no disk.img that can be read:\n%s", claim, out)
	}
	fingerprint := fmt.Sprintf("size, inode, modified, changed: %s; SHA-256 of the first %d MiB: %s", stat,
		claimFingerprintBytes>>20, head)
	t.Logf("the disk image of the PersistentVolumeClaim %s has %s:\n%s", claim, fingerprint, out)
	return fingerprint
}

// setNodePoolClaim sets spec.bootImage of a NodePool object to a PersistentVolumeClaim, and returns the generation
// that the change made.
func setNodePoolClaim(t *testing.T, name, claim string) int64 {
	t.Helper()
	out := mustOutput(t, kubectl("-n", etcdNamespace, "patch", "nodepool", name, "--type=merge",
		"-p", fmt.Sprintf(`{"spec": {"bootImage": {"containerDisk": null, "persistentVolumeClaim": {"name": %q}}}}`,
			claim), "-o", "jsonpath={.metadata.generation}"))
	var generation int64
	if _, err := fmt.Sscan(strings.TrimSpace(out), &generation); err != nil {
		t.Fatalf("the generation of the NodePool object %s cannot be read: %q", name, out)
	}
	return generation
}

// writeMarker writes markerFile with a content of its own on the boot disk of each virtual machine, and fails the
// test unless it reads it back.
func writeMarker(t *testing.T, nodes []machine) {
	t.Helper()
	sessions := runOverSSHWith(t, nodePoolSSHSecrets(), nodes, []string{loginUser},
		fmt.Sprintf(`echo "written by the end-to-end test on $(hostname)" | sudo -n tee %[1]s >/dev/null && sync
echo "MARKER=$(sudo -n cat %[1]s)"
`, markerFile))
	for _, n := range nodes {
		session := sessions[n.Name][loginUser]
		if marker, _ := session.valueOf("MARKER"); session.exit != "0" || !strings.Contains(marker, n.Name) {
			t.Fatalf("the marker could not be written on the node %s (exit %s):\n%s", n.Name, session.exit,
				session.output)
		}
	}
}

// verifyNoMarker verifies that markerFile is not on the boot disk of any of the virtual machines.
func verifyNoMarker(t *testing.T, nodes []machine) {
	t.Helper()
	sessions := runOverSSHWith(t, nodePoolSSHSecrets(), nodes, []string{loginUser}, fmt.Sprintf(
		`if sudo -n test -e %[1]s; then echo "MARKER=$(sudo -n cat %[1]s)"; else echo "MARKER=none"; fi
`, markerFile))
	for _, n := range nodes {
		session := sessions[n.Name][loginUser]
		marker, ok := session.valueOf("MARKER")
		if session.exit != "0" || !ok {
			t.Errorf("the node %s could not be checked for the marker (exit %s):\n%s", n.Name, session.exit,
				session.output)
		} else if marker != "none" {
			t.Errorf("the node %s has the marker %s that another node wrote: %q", n.Name, markerFile, marker)
		}
	}
}

// readyWorkerNodes returns the names of the WorkerNode objects that are not being deleted, and of those that also
// have the condition Ready True.
func readyWorkerNodes(nodes []workerNode) ([]string, []string) {
	var current, ready []string
	for _, n := range nodes {
		if n.Metadata.DeletionTimestamp != "" {
			continue
		}
		current = append(current, n.Metadata.Name)
		if conditionOf(n.Status.Conditions, "Ready").Status == "True" {
			ready = append(ready, n.Metadata.Name)
		}
	}
	return current, ready
}

// verifyReplacement verifies NP-030, NP-031, and NP-040. With the Deployment spread of two Pods and its
// PodDisruptionBudget of minAvailable 1 on the two nodes of the node pool, and a marker written on each of them,
// spec.bootImage changes from the containerDisk of the node image to nodeImageClaim. Sampled every few seconds until
// the replacement is done: the Deployment always has an available Pod, at least two nodes that are not being deleted
// are ready, at most three are not being deleted, and at most four virtual machines exist. At the end the node pool
// has two nodes, both new, whose Node objects are ready, the old Node objects are gone, BootImageUpToDate is True for
// the new generation, and the new nodes do not have the marker.
func verifyReplacement(t *testing.T, s *nodePoolSuite) {
	t.Helper()
	s.claimFingerprint = prepareImageClaim(t, s)
	const namespace = "e2e-np030"
	spreadDeployment(t, s.admin, namespace)
	old := workerNodeNames(workerNodes(t, nodePoolName))
	oldMachines := poolMachines(t, nodePoolName)
	if len(old) != nodePoolReplicas || len(oldMachines) != nodePoolReplicas {
		t.Fatalf("the node pool has the nodes %v and the virtual machines %v, want %d", old, oldMachines,
			nodePoolReplicas)
	}
	writeMarker(t, oldMachines)
	logResourceUsage(t)

	t.Logf("spec.bootImage becomes the PersistentVolumeClaim %s", nodeImageClaim)
	began := time.Now()
	generation := setNodePoolClaim(t, nodePoolName, nodeImageClaim)
	deadline := began.Add(replacementTimeout)
	var (
		violations []string
		report     time.Time
		peak       int
		samples    int
	)
	for {
		nodes := workerNodes(t, nodePoolName)
		current, ready := readyWorkerNodes(nodes)
		vms := poolMachines(t, nodePoolName)
		available, err := s.admin.run("kubectl -n " + namespace +
			" get deployment spread -o jsonpath='{.status.availableReplicas}'")
		available = strings.TrimSpace(available)
		samples++
		now := time.Now().Format(time.RFC3339)
		state := fmt.Sprintf("%s: %q available Pods of spread, nodes %v of which %v ready, virtual machines %v",
			now, available, current, ready, vms)
		if err != nil {
			// A read that fails is recorded, and counts as no violation.
			t.Logf("%s: the Deployment spread cannot be read: %v", now, err)
		} else if available == "" || available == "0" {
			violations = append(violations, "the Deployment spread had no available Pod: "+state)
		}
		if len(ready) < nodePoolReplicas {
			violations = append(violations, "fewer ready nodes than the desired number: "+state)
		}
		if len(current) > nodePoolReplicas+1 {
			violations = append(violations, "more nodes than the desired number plus one: "+state)
		}
		if len(vms) > nodePoolReplicas+2 {
			violations = append(violations, "more virtual machines than the desired number plus two: "+state)
		}
		if len(vms) > peak {
			peak = len(vms)
			t.Logf("%d virtual machines at %s", peak, now)
			if peak > nodePoolReplicas {
				logResourceUsage(t)
			}
		}

		pool, _ := readNodePool(t, nodePoolName)
		upToDate := conditionOf(pool.Status.Conditions, "BootImageUpToDate")
		replaced := len(nodes) == nodePoolReplicas && len(ready) == nodePoolReplicas && len(vms) == nodePoolReplicas &&
			upToDate.Status == "True" && upToDate.Reason == "NodesUpToDate" &&
			upToDate.ObservedGeneration >= generation
		for _, name := range current {
			if slices.Contains(old, name) {
				replaced = false
			}
		}
		if replaced {
			joined := workloadNodes(t, s.admin)
			for _, name := range old {
				if _, ok := joined[name]; ok {
					replaced = false
				}
			}
			for _, name := range current {
				if !joined[name].ready() {
					replaced = false
				}
			}
			if replaced {
				t.Logf("the nodes %v replaced %v in %v, in %d samples: %s", current, old,
					time.Since(began).Round(time.Second), samples, pool)
				break
			}
		}
		if time.Since(report) >= time.Minute {
			report = time.Now()
			t.Logf("waiting for the replacement: %s\nWorkerNode objects:\n%s\nNodePool: %s", state,
				describeWorkerNodes(nodes), pool)
		}
		if time.Now().After(deadline) {
			t.Fatalf("the nodes %v were not replaced within %v: %s\nWorkerNode objects:\n%s\nNodePool: %s", old,
				replacementTimeout, state, describeWorkerNodes(nodes), pool)
		}
		time.Sleep(time.Second)
	}
	for _, v := range violations {
		t.Error(v)
	}
	verifyNoMarker(t, poolMachines(t, nodePoolName))
	logResourceUsage(t)
}

// claimBootVolume is what the test reads of the volumes of a virtual machine that boots from a PersistentVolumeClaim.
type claimBootVolume struct {
	Spec struct {
		Domain struct {
			Devices struct {
				Disks []struct {
					Name string `json:"name"`
				} `json:"disks"`
			} `json:"devices"`
		} `json:"domain"`
		Volumes []struct {
			Name      string `json:"name"`
			Ephemeral *struct {
				PersistentVolumeClaim *struct {
					ClaimName string `json:"claimName"`
					ReadOnly  bool   `json:"readOnly"`
				} `json:"persistentVolumeClaim"`
			} `json:"ephemeral"`
			ContainerDisk         any `json:"containerDisk"`
			PersistentVolumeClaim any `json:"persistentVolumeClaim"`
			DataVolume            any `json:"dataVolume"`
		} `json:"volumes"`
	} `json:"spec"`
	Status struct {
		Phase string `json:"phase"`
	} `json:"status"`
}

// verifyClaimBoot verifies NP-011 on the nodes that replaced the old ones: both virtual machines run at the same time,
// each boots from an ephemeral volume of nodeImageClaim, a copy on write of the claim that KubeVirt attaches
// read-only, as its first and only boot disk, and neither has another volume of a claim or a containerDisk. Both Node
// objects are ready, and the disk image in the claim is the one that was imported.
func verifyClaimBoot(t *testing.T, s *nodePoolSuite) {
	t.Helper()
	nodes := poolMachines(t, nodePoolName)
	if len(nodes) != nodePoolReplicas {
		t.Fatalf("the node pool has the virtual machines %v, want %d", nodes, nodePoolReplicas)
	}
	joined := workloadNodes(t, s.admin)
	for _, m := range nodes {
		verifyBootsFromClaim(t, m)
		if !joined[m.Name].ready() {
			t.Errorf("the Node object %s is not ready", m.Name)
		}
	}
	if fingerprint := claimFingerprint(t, nodeImageClaim); fingerprint != s.claimFingerprint {
		t.Errorf("the disk image of the PersistentVolumeClaim %s has %s, and had %s after the import",
			nodeImageClaim, fingerprint, s.claimFingerprint)
	}
}

// verifyBootsFromClaim verifies that the virtual machine of a node runs, and boots from an ephemeral volume of
// nodeImageClaim, a copy on write of the claim that KubeVirt attaches read-only, as its first and only boot disk, with
// no other volume of a claim or a containerDisk.
func verifyBootsFromClaim(t *testing.T, m machine) {
	t.Helper()
	var vmi claimBootVolume
	raw := mustOutput(t, kubectl("-n", etcdNamespace, "get", "virtualmachineinstance", m.Name, "-o", "json"))
	if err := json.Unmarshal([]byte(raw), &vmi); err != nil {
		t.Fatalf("the virtual machine %s cannot be read: %v", m.Name, err)
	}
	if vmi.Status.Phase != "Running" || m.Deleting {
		t.Errorf("the virtual machine %s is %s (being deleted: %v), not running", m.Name, vmi.Status.Phase,
			m.Deleting)
	}
	var boot []string
	for _, v := range vmi.Spec.Volumes {
		if v.ContainerDisk != nil || v.PersistentVolumeClaim != nil || v.DataVolume != nil {
			t.Errorf("the virtual machine %s has the volume %s of a containerDisk or a claim that is not "+
				"ephemeral", m.Name, v.Name)
		}
		if v.Ephemeral == nil {
			continue
		}
		boot = append(boot, v.Name)
		if claim := v.Ephemeral.PersistentVolumeClaim; claim == nil || claim.ClaimName != nodeImageClaim ||
			!claim.ReadOnly {
			t.Errorf("the ephemeral volume %s of the virtual machine %s is %+v, not a read-only copy of %s",
				v.Name, m.Name, claim, nodeImageClaim)
		}
	}
	if len(boot) != 1 {
		t.Errorf("the virtual machine %s has %d ephemeral volumes %v, not one", m.Name, len(boot), boot)
	} else if d := vmi.Spec.Domain.Devices.Disks; len(d) == 0 || d[0].Name != boot[0] {
		t.Errorf("the first disk of the virtual machine %s is not the ephemeral volume %s", m.Name, boot[0])
	}
}

// verifyMachineLoss verifies NP-100 and NP-012. A marker is written on the boot disk of one node, and its virtual
// machine is deleted. Within one minute after the virtual machine is gone, the WorkerNode object of the node is being
// deleted or gone; a new node joins and becomes ready in its place, from the current spec.bootImage, the Node object
// of the lost node is deleted, and no virtual machine of the name of the lost node is started again. The marker is on
// neither the new node nor the other node, and the disk image in the claim is the one that was imported.
func verifyMachineLoss(t *testing.T, s *nodePoolSuite) {
	t.Helper()
	before := poolMachines(t, nodePoolName)
	if len(before) != nodePoolReplicas {
		t.Fatalf("the node pool has the virtual machines %v, want %d", before, nodePoolReplicas)
	}
	victim, other := before[0], before[1]
	writeMarker(t, []machine{victim})

	t.Logf("the virtual machine %s is deleted", victim.Name)
	mustOutput(t, kubectl("-n", etcdNamespace, "delete", "virtualmachineinstance", victim.Name, "--wait=false"))
	began := time.Now()
	deadline := began.Add(nodeJoinTimeout + nodeReadyTimeout)
	var (
		lost, removing time.Time
		restarted      []string
		replacement    string
		report         time.Time
	)
	for {
		now := time.Now()
		vms := poolMachines(t, nodePoolName)
		victimThere := false
		for _, m := range vms {
			if m.Name != victim.Name {
				continue
			}
			victimThere = true
			if m.UID != victim.UID {
				restarted = append(restarted, fmt.Sprintf("%s at %v", m.UID, now))
			}
		}
		if !victimThere && lost.IsZero() {
			lost = now
			t.Logf("the virtual machine %s is gone at %v", victim.Name, lost)
		}
		nodes := workerNodes(t, nodePoolName)
		victimNode := false
		for _, n := range nodes {
			if n.Metadata.Name == victim.Name {
				victimNode = true
				if n.Metadata.DeletionTimestamp != "" && removing.IsZero() {
					removing = now
					t.Logf("the WorkerNode object %s is being deleted at %v", victim.Name, removing)
				}
			}
		}
		if !victimNode && removing.IsZero() {
			removing = now
			t.Logf("the WorkerNode object %s is gone at %v", victim.Name, removing)
		}
		current, ready := readyWorkerNodes(nodes)
		for _, name := range current {
			if name != victim.Name && name != other.Name {
				replacement = name
			}
		}
		done := !victimThere && !victimNode && replacement != "" && len(current) == nodePoolReplicas &&
			len(ready) == nodePoolReplicas
		if done {
			joined := workloadNodes(t, s.admin)
			_, victimJoined := joined[victim.Name]
			pool, _ := readNodePool(t, nodePoolName)
			done = !victimJoined && joined[replacement].ready() && pool.Status.ReadyReplicas == nodePoolReplicas &&
				conditionOf(pool.Status.Conditions, "Ready").Status == "True"
			if done {
				t.Logf("the node %s replaced %s in %v: %s", replacement, victim.Name, time.Since(began).Round(
					time.Second), pool)
				break
			}
		}
		if time.Since(report) >= time.Minute {
			report = time.Now()
			t.Logf("waiting for a new node in place of %s: virtual machines %v\nWorkerNode objects:\n%s", victim.Name,
				vms, describeWorkerNodes(nodes))
		}
		if time.Now().After(deadline) {
			t.Fatalf("the node %s was not replaced within %v: virtual machines %v\nWorkerNode objects:\n%s",
				victim.Name, nodeJoinTimeout+nodeReadyTimeout, vms, describeWorkerNodes(nodes))
		}
		time.Sleep(2 * time.Second)
	}
	// The sampling may see the removal up to one interval late.
	if removing.After(lost.Add(nodePoolWithin + 2*time.Second)) {
		t.Errorf("the removal of the node %s started at %v, more than %v after its virtual machine was gone at %v",
			victim.Name, removing, nodePoolWithin, lost)
	}
	if len(restarted) > 0 {
		t.Errorf("the virtual machine %s was started again: %v", victim.Name, restarted)
	}

	var survivors []machine
	for _, m := range poolMachines(t, nodePoolName) {
		if m.Name == replacement || m.Name == other.Name {
			survivors = append(survivors, m)
		}
	}
	if len(survivors) != nodePoolReplicas {
		t.Errorf("the virtual machines of %s and %s are %v", replacement, other.Name, survivors)
	}
	for _, m := range survivors {
		if m.Name == replacement {
			verifyBootsFromClaim(t, m)
		}
	}
	verifyNoMarker(t, survivors)
	if fingerprint := claimFingerprint(t, nodeImageClaim); fingerprint != s.claimFingerprint {
		t.Errorf("the disk image of the PersistentVolumeClaim %s has %s, and had %s after the import",
			nodeImageClaim, fingerprint, s.claimFingerprint)
	}
	logResourceUsage(t)
}

// machinePhases reads the phase of each virtual machine of a node pool, and whether it is being deleted, by its name
// and UID.
func machinePhases(t *testing.T, pool string) map[string]string {
	t.Helper()
	out := mustOutput(t, kubectl("-n", etcdNamespace, "get", "virtualmachineinstances", "-l", partOfLabel+"="+pool,
		"-o", `jsonpath={range .items[*]}{.metadata.name}/{.metadata.uid} {.status.phase}{.metadata.deletionTimestamp}{"\n"}{end}`))
	phases := map[string]string{}
	for _, line := range strings.Split(out, "\n") {
		if fields := strings.Fields(line); len(fields) == 2 {
			phases[fields[0]] = fields[1]
		}
	}
	return phases
}

// verifyClaimDeletion verifies NP-014: once nodeImageClaim, which both nodes boot from, is deleted, the claim stays
// Terminating while the nodes use it, and for keptFor both virtual machines keep running with the same UIDs, both
// Node objects stay ready, the node pool keeps its two nodes, and the NodePool object stays Ready.
func verifyClaimDeletion(t *testing.T, s *nodePoolSuite) {
	t.Helper()
	want := map[string]string{}
	for _, m := range poolMachines(t, nodePoolName) {
		want[m.Name+"/"+m.UID] = "Running"
	}
	nodes := workerNodeNames(workerNodes(t, nodePoolName))
	if len(want) != nodePoolReplicas || len(nodes) != nodePoolReplicas {
		t.Fatalf("the node pool has the virtual machines %v and the nodes %v, want %d", want, nodes, nodePoolReplicas)
	}

	t.Logf("the PersistentVolumeClaim %s is deleted", nodeImageClaim)
	mustOutput(t, kubectl("-n", etcdNamespace, "delete", "persistentvolumeclaim", nodeImageClaim, "--wait=false"))
	s.claimDeleted = true
	until := time.Now().Add(keptFor)
	for checks := 0; time.Now().Before(until) || checks == 0; checks++ {
		deleting := strings.TrimSpace(mustOutput(t, kubectl("-n", etcdNamespace, "get", "persistentvolumeclaim",
			nodeImageClaim, "--ignore-not-found", "-o", "jsonpath={.metadata.name} {.metadata.deletionTimestamp}")))
		if fields := strings.Fields(deleting); len(fields) != 2 {
			t.Fatalf("the PersistentVolumeClaim %s is not Terminating while the nodes use it: %q", nodeImageClaim,
				deleting)
		}
		if phases := machinePhases(t, nodePoolName); fmt.Sprint(phases) != fmt.Sprint(want) {
			t.Fatalf("the virtual machines are %v, want %v", phases, want)
		}
		if now := workerNodeNames(workerNodes(t, nodePoolName)); !slices.Equal(now, nodes) {
			t.Fatalf("the node pool has the nodes %v, want %v", now, nodes)
		}
		joined := workloadNodes(t, s.admin)
		for _, name := range nodes {
			if !joined[name].ready() {
				t.Fatalf("the Node object %s is not ready", name)
			}
		}
		pool, _ := readNodePool(t, nodePoolName)
		if c := conditionOf(pool.Status.Conditions, "Ready"); c.Status != "True" ||
			pool.Status.ReadyReplicas != nodePoolReplicas {
			t.Fatalf("the NodePool object has %s", pool)
		}
		time.Sleep(5 * time.Second)
	}
	t.Logf("for %v, the virtual machines %v kept running and the nodes %v stayed ready", keptFor, want, nodes)
}

// agentReadiness asks the agent of the tunnel on each node for /readyz, on the network of the node, and returns the
// HTTP status of each answer, or 000 when there was none, by node.
func agentReadiness(t *testing.T, nodes []machine) map[string]string {
	t.Helper()
	sessions := runOverSSHWith(t, nodePoolSSHSecrets(), nodes, []string{loginUser}, fmt.Sprintf(
		"echo \"READYZ=$(curl -s -o /dev/null -w '%%{http_code}' --max-time 5 http://127.0.0.1:%d/readyz)\"\n",
		agentHealthPort))
	codes := map[string]string{}
	for _, n := range nodes {
		code, _ := sessions[n.Name][loginUser].valueOf("READYZ")
		codes[n.Name] = code
	}
	return codes
}

// agentReady tells whether an agent answered /readyz with 200.
func agentReady(code string) bool { return code == "200" }

// agentNotReady tells whether an agent answered /readyz with an HTTP status other than 200. No answer, such as 000
// from curl or nothing from a failed session, is neither ready nor not ready.
func agentNotReady(code string) bool {
	n, err := strconv.Atoi(code)
	return err == nil && len(code) == 3 && n >= 100 && n != 200
}

// waitForAgents waits until the answer of the agent on every node to /readyz is one that want accepts, and fails the
// test unless that happens within timeout.
func waitForAgents(t *testing.T, nodes []machine, want func(code string) bool, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		codes := agentReadiness(t, nodes)
		done := len(codes) == len(nodes)
		for _, code := range codes {
			if !want(code) {
				done = false
			}
		}
		if done {
			t.Logf("the agents answer /readyz with %v", codes)
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("within %v, the agents answer /readyz with %v", timeout, codes)
		}
		time.Sleep(5 * time.Second)
	}
}

// verifyAgentsStayReady verifies that the agent on every node answers /readyz with 200 each time it is asked, for d.
func verifyAgentsStayReady(t *testing.T, nodes []machine, d time.Duration) {
	t.Helper()
	until := time.Now().Add(d)
	for time.Now().Before(until) {
		for name, code := range agentReadiness(t, nodes) {
			if !agentReady(code) {
				t.Fatalf("the agent on %s answers /readyz with %q while a konnectivity server runs", name, code)
			}
		}
		time.Sleep(5 * time.Second)
	}
	t.Logf("the agents answered /readyz with 200 for %v", d)
}

// waitForPods waits until a Deployment of the management cluster has exactly n Pods, and fails the test unless that
// happens within five minutes.
func waitForPods(t *testing.T, namespace, name, selector string, n int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Minute)
	for {
		pods := strings.Fields(mustOutput(t, kubectl("-n", namespace, "get", "pods", "-l", selector, "-o", "name")))
		if len(pods) == n {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the Deployment %s has the Pods %v, want %d", name, pods, n)
		}
		time.Sleep(2 * time.Second)
	}
}

// scaleDeployment sets spec.replicas of a Deployment of the management cluster, and waits until it has no Pods when
// replicas is zero.
func scaleDeployment(t *testing.T, namespace, name, selector string, replicas int) {
	t.Helper()
	mustOutput(t, kubectl("-n", namespace, "scale", "deployment", name, fmt.Sprintf("--replicas=%d", replicas)))
	if replicas != 0 {
		return
	}
	waitForPods(t, namespace, name, selector, 0)
}

// stopOperator scales the Deployment of the operator to zero replicas, and waits until it has no Pods. That removes
// the Pod of the operator and loses its log, so the log is kept first, up to the moment when the Pod is gone: see
// keepOperatorLog.
func stopOperator(t *testing.T) {
	t.Helper()
	stop := keepOperatorLog(t, "before-the-operator-stops")
	// The Pod is gone once the scaling is over, so its log has ended or ends within moments. When the scaling fails,
	// the Pod may stay, and its log is kept until now.
	stopped := false
	defer func() {
		if stopped {
			stop(30*time.Second, true)
		} else {
			stop(0, false)
		}
	}()
	scaleDeployment(t, operatorNamespace, operatorDeployment, operatorSelector, 0)
	stopped = true
}

// verifyAgentsNeedServer verifies the part of CP-173 that says when the Pod of an agent is ready: the agent on each
// node answers /readyz with 200 while it is connected to at least one konnectivity server. The operator is stopped,
// and the Deployment of the API server, whose Pods run the konnectivity servers, is scaled down: with one replica, the
// agents keep answering 200; with none, every agent answers with an HTTP status other than 200. Once both run again,
// the control plane becomes available again, and so do the agents, the nodes, and the NodePool object.
func verifyAgentsNeedServer(t *testing.T, s *nodePoolSuite) {
	t.Helper()
	nodes := poolMachines(t, nodePoolName)
	if len(nodes) != nodePoolReplicas {
		t.Fatalf("the node pool has the virtual machines %v, want %d", nodes, nodePoolReplicas)
	}
	waitForAgents(t, nodes, agentReady, time.Minute)

	operatorReplicas := strings.TrimSpace(mustOutput(t, kubectl("-n", operatorNamespace, "get", "deployment",
		operatorDeployment, "-o", "jsonpath={.spec.replicas}")))
	var replicas int
	if _, err := fmt.Sscan(operatorReplicas, &replicas); err != nil || replicas < 1 {
		t.Fatalf("the operator has %q replicas", operatorReplicas)
	}
	apiServer := controlPlaneName + "-apiserver"
	apiServerSelector := controlPlaneInstanceLabel + "=" + controlPlaneName + "," + controlPlaneComponentLabel +
		"=apiserver"
	restored := false
	restore := func() {
		if restored {
			return
		}
		restored = true
		scaleDeployment(t, operatorNamespace, operatorDeployment, operatorSelector, replicas)
		scaleDeployment(t, etcdNamespace, apiServer, apiServerSelector, controlPlaneReplicas)
	}
	// The rest of the test needs both, whatever happens here.
	t.Cleanup(restore)

	t.Log("the operator stops, and the API server has one replica")
	stopOperator(t)
	scaleDeployment(t, etcdNamespace, apiServer, apiServerSelector, 1)
	waitForPods(t, etcdNamespace, apiServer, apiServerSelector, 1)
	verifyAgentsStayReady(t, nodes, oneServerFor)

	t.Log("the API server has no replicas")
	scaleDeployment(t, etcdNamespace, apiServer, apiServerSelector, 0)
	stopped := time.Now()
	waitForAgents(t, nodes, agentNotReady, agentChangeTimeout)
	t.Logf("no agent was ready %v after the last konnectivity server stopped", time.Since(stopped).Round(time.Second))

	t.Log("the operator and the API server run again")
	restore()
	if out, err := output(kubectl("-n", operatorNamespace, "rollout", "status", "deployment", operatorDeployment,
		"--timeout=5m")); err != nil {
		t.Fatalf("the operator did not roll out again: %v\n%s", err, out)
	}
	// The condition Available of the ControlPlane object kept its value while the operator was stopped, so the
	// replicas of the API server are waited for first.
	waitForReadyAPIServers(t, controlPlaneReplicas, controlPlaneAvailableTimeout)
	waitUntilAvailable(t, controlPlaneAvailableTimeout)
	waitForAgents(t, nodes, agentReady, nodeReadyTimeout)
	verifyNodesReady(t, s)
}
