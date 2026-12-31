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

// This file has what the tests need to follow a change of the members of a running cluster: a replacement or a
// decrease of the replicas.
package e2e

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/url"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/kkohtaka/kubernetesimal/test/e2e/minorupgrade"
	"github.com/kkohtaka/kubernetesimal/test/e2e/readiness"
	"github.com/kkohtaka/kubernetesimal/test/e2e/wait"
)

const (
	// etcdNewVersion is the version that a replacement changes spec.version to. etcd supports an upgrade to the next
	// patch version while the cluster runs.
	etcdNewVersion = "3.5.7"
	// changeTimeout is how long replacing three members, or removing two, may take. Adding two members took about a
	// minute on a hosted runner.
	changeTimeout = 15 * time.Minute
	// changeSettleTime is how long a cluster has to stay as it is after a change before the tests look at it. It is
	// shorter than settleTime, which shows once, after a cluster is created, that no change starts by itself.
	changeSettleTime = 15 * time.Second
)

// clientPod is a Pod in etcdNamespace that keeps running, with Secrets mounted under /secrets/<name>, in which the
// tests run curl many times in a row. Starting a Pod for each request, as runClient does, takes seconds, which is too
// slow to follow a change of the members.
type clientPod struct {
	name string
}

// startClientPod starts a clientPod and waits until it runs.
func startClientPod(t *testing.T, secrets ...string) clientPod {
	t.Helper()
	name := fmt.Sprintf("etcd-watcher-%d", time.Now().UnixNano())
	var volumes, mounts []string
	for _, secret := range secrets {
		volumes = append(volumes, fmt.Sprintf(`{"name": %q, "secret": {"secretName": %q}}`, secret, secret))
		mounts = append(mounts, fmt.Sprintf(`{"name": %q, "mountPath": "/secrets/%s", "readOnly": true}`,
			secret, secret))
	}
	pod := fmt.Sprintf(`{"apiVersion": "v1", "kind": "Pod",
		"metadata": {"name": %q, "namespace": %q},
		"spec": {"restartPolicy": "Never", "terminationGracePeriodSeconds": 0,
			"containers": [{"name": "client", "image": %q, "command": ["sleep", "7200"],
				"volumeMounts": [%s]}],
			"volumes": [%s]}}`,
		name, etcdNamespace, etcdClientImage, strings.Join(mounts, ","), strings.Join(volumes, ","))
	apply := kubectl("apply", "-f", "-")
	apply.Stdin = strings.NewReader(pod)
	mustOutput(t, apply)
	t.Cleanup(func() {
		_, _ = output(kubectl("-n", etcdNamespace, "delete", "pod", name, "--wait=false"))
	})
	mustOutput(t, kubectl("-n", etcdNamespace, "wait", "pod", name, "--for=condition=Ready", "--timeout=5m"))
	return clientPod{name: name}
}

// run runs a shell script in the Pod and returns what it printed on stdout.
func (p clientPod) run(script string) (string, error) {
	cmd := kubectl("-n", etcdNamespace, "exec", p.name, "--", "sh", "-c", script)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return stdout.String(), fmt.Errorf("%w: %s", err, stderr.String())
	}
	return stdout.String(), nil
}

// mustRun runs a shell script in the Pod that the test cannot go on without.
func (p clientPod) mustRun(t *testing.T, script string) string {
	t.Helper()
	out, err := p.run(script)
	if err != nil {
		t.Fatalf("the script failed in the Pod %s: %v\n%s\n%s", p.name, err, script, out)
	}
	return out
}

// findResponse finds the line that a curlCommand with the label printed, like responseOf, and reports whether the
// line was there at all instead of failing the test.
func findResponse(out, label string) (ok bool, response string, found bool) {
	for _, line := range strings.Split(out, "\n") {
		if response, cut := strings.CutPrefix(line, label+" OK "); cut {
			return true, response, true
		}
		if response, cut := strings.CutPrefix(line, label+" FAILED "); cut {
			return false, response, true
		}
	}
	return false, "", false
}

// listedMember is one entry of the member list of a cluster.
type listedMember struct {
	// Name is empty for a member that was added and has not started yet.
	Name string
	// ID is what the cluster knows the member by, in decimal, as the member list and the status of a member give it.
	ID string
	// ClientURL is the first client URL that the member advertises. It is empty for a member that has not started.
	ClientURL string
}

// memberNames returns the names of members, in their order.
func memberNames(members []listedMember) []string {
	names := make([]string, 0, len(members))
	for _, m := range members {
		names = append(names, m.Name)
	}
	return names
}

// readMemberList reads the member list of the cluster of the Etcd object name through its cluster Service. The
// request is linearizable, so that it does not return a list that the cluster has already changed.
func readMemberList(p clientPod, name, clientSecret string) ([]listedMember, error) {
	return readMemberListAt(p, clusterTarget(name, "/v3/cluster/member/list"), clientSecret)
}

// readMemberListThroughMembers reads the member list of the cluster of the Etcd object name from the first of the
// members that answers, at the client URL that it advertises. The request is linearizable, as in readMemberList, so
// that no member answers while the cluster has no leader.
func readMemberListThroughMembers(p clientPod, name string, members []listedMember, clientSecret string) (
	[]listedMember, error,
) {
	var errs []string
	for _, m := range members {
		u, err := url.Parse(m.ClientURL)
		if m.Name == "" || m.ClientURL == "" || err != nil || u.Hostname() == "" {
			continue
		}
		list, err := readMemberListAt(p, memberTarget(name, m.Name, u.Hostname(), "/v3/cluster/member/list"),
			clientSecret)
		if err == nil {
			return list, nil
		}
		errs = append(errs, fmt.Sprintf("%s: %v", m.Name, err))
	}
	return nil, fmt.Errorf("no member answers with the member list: %s", strings.Join(errs, "; "))
}

// readMemberListAt reads a member list, linearizable, from a target.
func readMemberListAt(p clientPod, to target, clientSecret string) ([]listedMember, error) {
	out, err := p.run(curlPostCommand("MEMBERS", to, clientSecret, `{"linearizable": true}`))
	if err != nil {
		return nil, err
	}
	ok, response, found := findResponse(out, "MEMBERS")
	if !found || !ok {
		return nil, fmt.Errorf("the member list cannot be read: %s", out)
	}
	var list struct {
		Members []struct {
			ID         string   `json:"ID"`
			Name       string   `json:"name"`
			ClientURLs []string `json:"clientURLs"`
		} `json:"members"`
	}
	if err := json.Unmarshal([]byte(response), &list); err != nil {
		return nil, fmt.Errorf("the cluster Service answered with something other than a member list: %w\n%s",
			err, response)
	}
	if len(list.Members) == 0 {
		return nil, fmt.Errorf("the cluster Service answered with an empty member list: %s", response)
	}
	members := make([]listedMember, 0, len(list.Members))
	for _, m := range list.Members {
		member := listedMember{Name: m.Name, ID: m.ID}
		if len(m.ClientURLs) > 0 {
			member.ClientURL = m.ClientURLs[0]
		}
		members = append(members, member)
	}
	return members, nil
}

// memberReadiness is what the members of a member list answered when they were asked whether they are ready.
type memberReadiness struct {
	// ready is the number of members whose own etcd answered that it is healthy.
	ready int
	// healthy holds, for each member, whether its own etcd answered that it is healthy.
	healthy []bool
	// answers holds, for each member, what it answered to the health check, which member it takes to be the leader,
	// by ID, and in which raft term.
	answers []string
	// leaderless holds, for each member, whether it answered that it has no leader, and recovered whether it then
	// answered that it is healthy when it was asked again, leaderAgainDelay after that answer.
	leaderless, recovered []bool
	// leaders holds, for each member, the ID of the member that it takes to be the leader, or nothing if it did not
	// say, and terms the raft term that it is in, or nothing if it did not say.
	leaders, terms []string
	// asked is when the members were asked, and answered when the last of them had answered.
	asked, answered time.Time
}

// clientHost returns the host of the client URL that a member advertises, or nothing if the member cannot be asked,
// because it has not started or advertises no client URL that can be read.
func clientHost(m listedMember) string {
	u, err := url.Parse(m.ClientURL)
	if m.Name == "" || m.ClientURL == "" || err != nil {
		return ""
	}
	return u.Hostname()
}

// leaderAgainDelay is how long after a member answered that it has no leader it is asked again, for the exception of
// ETCD-061: twice the election timeout of etcd. The members run with the election timeout of one second that etcd
// has by default, because controllers/etcdnode/templates/etcd.yaml.tmpl does not set it, and etcd waits at most
// twice that long before it starts an election.
const leaderAgainDelay = 2 * time.Second

// countReady asks each member of a member list of the Etcd object etcd, at the client URL that the member
// advertises, whether its own etcd is healthy, and which member it takes to be the leader. A member that answers that
// it has no leader is asked again, leaderAgainDelay after that answer, for the exception of ETCD-061. A member that
// cannot be asked, because it has not started or advertises no client URL that can be read, counts as not ready.
func countReady(p clientPod, etcd string, members []listedMember, clientSecret string) (memberReadiness, error) {
	var script strings.Builder
	hosts := make([]string, len(members))
	for i, m := range members {
		if hosts[i] = clientHost(m); hosts[i] == "" {
			continue
		}
		health := memberTarget(etcd, m.Name, hosts[i], "/health")
		script.WriteString(curlCommand(fmt.Sprintf("HEALTH %d", i), health, clientSecret))
		// curlCommand leaves the answer in response. The member is asked again in the background, so that the
		// other members are asked meanwhile, and the script waits for it at its end.
		script.WriteString(readiness.AskAgainIfLeaderless(leaderAgainDelay,
			strings.TrimSuffix(curlCommand(fmt.Sprintf("AGAIN %d", i), health, clientSecret), "\n")))
		script.WriteString(curlPostCommand(fmt.Sprintf("STATUS %d", i),
			memberTarget(etcd, m.Name, hosts[i], "/v3/maintenance/status"), clientSecret, "{}"))
	}
	r := memberReadiness{
		healthy:    make([]bool, len(members)),
		leaderless: make([]bool, len(members)),
		recovered:  make([]bool, len(members)),
		leaders:    make([]string, len(members)),
		terms:      make([]string, len(members)),
		asked:      time.Now(),
	}
	out := ""
	if script.Len() > 0 {
		script.WriteString("wait\n")
		var err error
		if out, err = p.run(script.String()); err != nil {
			return memberReadiness{}, err
		}
	}
	r.answered = time.Now()
	for i, m := range members {
		member := fmt.Sprintf("%s (ID %s)", m.Name, m.ID)
		if hosts[i] == "" {
			r.answers = append(r.answers, fmt.Sprintf("%s cannot be asked, because it advertises the client URL %q",
				member, m.ClientURL))
			continue
		}
		ok, response, _ := findResponse(out, fmt.Sprintf("HEALTH %d", i))
		healthy, reason := readiness.ParseHealth(ok, response)
		if healthy {
			r.ready++
			r.healthy[i] = true
		}
		answer := fmt.Sprintf("%s answered %q", member, response)
		if reason == readiness.NoLeader {
			r.leaderless[i] = true
			ok, again, found := findResponse(out, fmt.Sprintf("AGAIN %d", i))
			if !found {
				again = "nothing"
			}
			r.recovered[i], _ = readiness.ParseHealth(ok, again)
			answer += fmt.Sprintf(", answered %q when it was asked again %s later", again, leaderAgainDelay)
		}
		leader, term := "unknown", "unknown"
		if ok, status, _ := findResponse(out, fmt.Sprintf("STATUS %d", i)); ok {
			var s struct {
				Leader   string `json:"leader"`
				RaftTerm string `json:"raftTerm"`
			}
			if json.Unmarshal([]byte(status), &s) == nil {
				r.leaders[i], r.terms[i] = s.Leader, s.RaftTerm
				if s.Leader != "" {
					leader = s.Leader
				}
				if s.RaftTerm != "" {
					term = s.RaftTerm
				}
			}
		}
		r.answers = append(r.answers, fmt.Sprintf("%s, and takes %s to be the leader in raft term %s", answer,
			leader, term))
	}
	return r, nil
}

// change says what the members of a cluster are being changed to.
type change struct {
	// replicas is the number of members the cluster ends up with.
	replicas int
	// replaced holds the names of the members that the change replaces. The change is over only when none of them
	// is left.
	replaced []string
	// checkReplacement turns on what is checked of ETCD-061: at most replicas plus one members are in the member list,
	// and at least replicas of them are ready. See changeRecord.readinessDips.
	checkReplacement bool
	// within is how long the change may take, or changeTimeout if it is zero.
	within time.Duration
	// stopEarly, unless it is nil, ends the following of the change before it is over, at the first observation of
	// which it returns true.
	stopEarly func(o observation) bool
	// askVersions turns on asking every member that has started for /version at each observation, into
	// changeRecord.versions.
	askVersions bool
}

// changeRecord is what followChange saw.
type changeRecord struct {
	// problems holds what broke a requirement, by the requirement. Each kind of problem is recorded once, when it is
	// first seen, with the state at that moment.
	problems map[string][]string
	// removed holds the names of the members that were removed, in the order in which their removal started.
	removed []string
	// readinessDips holds the observations of a replacement in which fewer than replicas members were ready, with
	// what each member answered. ETCD-061 does not allow that.
	readinessDips []string
	// outOfDate is how many observations with fewer than replicas ready members were not recorded in readinessDips,
	// because the member list that they asked was already out of date. See checkReadiness.
	outOfDate int
	// leaderChanges is how many observations with fewer than replicas ready members were not recorded in
	// readinessDips, because they were the election of a new leader after the removal of the old one, which ETCD-061
	// allows. See checkReadiness.
	leaderChanges int
	// observations is how many times the members were looked at, and unreadable how many of those times the member
	// list could not be read.
	observations, unreadable int
	// leaders holds the leader that a healthy member named, each time one was asked, in order (ETCD-239).
	leaders []leaderSeen
	// leaderMoves holds every change of the leader that the healthy members named, in order (ETCD-243).
	leaderMoves []leaderMove
	// versions holds what the members answered to /version, in order, when change.askVersions is set.
	versions []minorupgrade.VersionAnswer
}

// leaderSeen is the ID of the leader that a healthy member named when it was asked at a time.
type leaderSeen struct {
	at time.Time
	id string
}

// leaderMove is a change of the leader from one member to another, which was first seen at a time.
type leaderMove struct {
	at       time.Time
	from, to string
}

// leaderAt returns the ID of the leader that a healthy member named last at or before a time, or nothing.
func (r changeRecord) leaderAt(at time.Time) string {
	id := ""
	for _, seen := range r.leaders {
		if seen.at.After(at) {
			break
		}
		id = seen.id
	}
	return id
}

// changeFollower holds what followChange has seen so far.
type changeFollower struct {
	t            *testing.T
	name         string
	clientSecret string
	pod          clientPod
	change       change
	record       changeRecord
	noted        map[string]bool
	replaced     map[string]bool
	// removalStarted is the observation in which the removal of a member was first seen.
	removalStarted map[string]int
	// removalRequested is when the deletion of the EtcdNode object of a member was requested, to the second, if
	// its object was seen while it was being deleted.
	removalRequested map[string]time.Time
	seenNodes        map[string]bool
	seenMachines     map[string]bool
	// lastListed is the last member list that could be read, and lastListAsked when it was asked for.
	lastListed    []listedMember
	lastListAsked time.Time
	// leader is the ID of the leader that a healthy member named the last time one did, and leaders what the members
	// said about the leader the last time it was logged.
	leader, leaders string
}

// observation is what one look at the members found.
type observation struct {
	nodes, active, notReady, leftOver []string
	// machineGone holds whether the virtual machine of a member is being deleted or gone, by name.
	machineGone map[string]bool
	listed      []string
	members     []listedMember
	listErr     error
	// listAsked is when the member list was asked for. The members in listed were in the member list at some moment
	// after that.
	listAsked time.Time
	state     string
}

// followChange follows the members of the Etcd object name while they change, until they are as c says. Each time,
// it reads the EtcdNode objects and the virtual machines first, and the member list of the cluster after that, so that
// a member in the member list was there after what the objects showed had happened. It records what broke:
//
//   - ETCD-051: the removal of a member started while a member whose removal started earlier, or at the same time,
//     was still in the member list. See startedWhileListed.
//   - ETCD-052: a member was in the member list while its virtual machine was being deleted or was gone.
//   - ETCD-061, when c.checkReplacement is set: more than c.replicas plus one members were in the member list.
//     Fewer than c.replicas ready members are recorded in readinessDips, unless the member list that was asked
//     turns out to have been out of date. See checkReadiness.
func followChange(t *testing.T, name string, p clientPod, c change) changeRecord {
	t.Helper()
	f := &changeFollower{
		t:                t,
		name:             name,
		clientSecret:     "api-client-" + name,
		pod:              p,
		change:           c,
		record:           changeRecord{problems: map[string][]string{}},
		noted:            map[string]bool{},
		replaced:         map[string]bool{},
		removalStarted:   map[string]int{},
		removalRequested: map[string]time.Time{},
		seenNodes:        map[string]bool{},
		seenMachines:     map[string]bool{},
	}
	for _, n := range c.replaced {
		f.replaced[n] = true
	}
	i := 0
	within := c.within
	if within == 0 {
		within = changeTimeout
	}
	wait.Poll{What: fmt.Sprintf("the Etcd object %s to change to %d members", name, c.replicas),
		Within: within, Every: time.Second}.Until(t, func() (bool, string) {
		o := f.observe(i)
		i++
		if o.listErr != nil {
			f.record.unreadable++
			t.Logf("the member list of the Etcd object %s cannot be read: %v", name, o.listErr)
			if c.checkReplacement && f.lastListed != nil {
				// Neither the cluster Service nor any member answers a linearizable member list, which is what a
				// cluster without a leader does. The members of the last member list are asked whether they are
				// ready, so that such a moment is counted and not skipped.
				f.checkReadiness(o, f.lastListed, f.lastListAsked, "no member answered with the member list, and "+
					"the members of the last member list that could be read were asked")
			}
		} else {
			f.check(o)
			f.lastListed, f.lastListAsked = o.members, o.listAsked
		}
		if c.askVersions && f.lastListed != nil {
			f.record.versions = append(f.record.versions, askVersions(f.pod, f.name, f.lastListed, f.clientSecret)...)
		}
		if c.stopEarly != nil && c.stopEarly(o) {
			t.Logf("the following of the Etcd object %s ends before the change is over, after %d observations: %s",
				name, f.record.observations, o.state)
			return true, o.state
		}
		if f.done(o) {
			t.Logf("the Etcd object %s has changed to %d members after %d observations, of which %d could not "+
				"read the member list, %d were out of date, and %d were the election of a new leader that ETCD-061 "+
				"allows: %s", name, c.replicas, f.record.observations, f.record.unreadable, f.record.outOfDate,
				f.record.leaderChanges, o.state)
			return true, o.state
		}
		return false, fmt.Sprintf("%s\nwhat went wrong before: %v", o.state, f.record.problems)
	})
	return f.record
}

// observe looks at the members once: at the EtcdNode objects and the virtual machines first, and then at the member
// list.
func (f *changeFollower) observe(i int) observation {
	f.record.observations++
	var o observation
	present := map[string]bool{}
	for _, n := range etcdNodes(f.t, f.name) {
		f.seenNodes[n.Name] = true
		present[n.Name] = true
		o.nodes = append(o.nodes, n.Name)
		if f.replaced[n.Name] {
			o.leftOver = append(o.leftOver, n.Name)
		}
		if n.Deleting {
			f.removalStarts(n.Name, i)
			if _, ok := f.removalRequested[n.Name]; !ok {
				f.removalRequested[n.Name] = n.DeletionTimestamp
			}
			continue
		}
		o.active = append(o.active, n.Name)
		if !n.Ready {
			o.notReady = append(o.notReady, n.Name)
		}
	}
	// A member whose EtcdNode object went away between two observations was removed as well.
	var vanished []string
	for n := range f.seenNodes {
		if !present[n] {
			vanished = append(vanished, n)
		}
	}
	sort.Strings(vanished)
	for _, n := range vanished {
		f.removalStarts(n, i)
	}

	o.machineGone = map[string]bool{}
	for n := range f.seenMachines {
		o.machineGone[n] = true
	}
	for _, m := range machines(f.t) {
		f.seenMachines[m.Name] = true
		o.machineGone[m.Name] = m.Deleting
	}

	o.listAsked = time.Now()
	o.members, o.listErr = readMemberList(f.pod, f.name, f.clientSecret)
	if o.listErr != nil && f.lastListed != nil {
		// The cluster Service does not answer at times while its endpoints change. The members of the last member
		// list are asked instead.
		members, err := readMemberListThroughMembers(f.pod, f.name, f.lastListed, f.clientSecret)
		if err == nil {
			f.t.Logf("the member list of the Etcd object %s cannot be read through its cluster Service, and was "+
				"read from a member: %v", f.name, o.listErr)
			o.members, o.listErr = members, nil
		} else {
			o.listErr = fmt.Errorf("%w; %v", o.listErr, err)
		}
	}
	o.listed = memberNames(o.members)
	o.state = fmt.Sprintf("EtcdNode objects %v, of which not ready %v, removals in order %v, member list %q",
		o.active, o.notReady, f.record.removed, o.listed)
	return o
}

// removalStarts records that the removal of the member name was first seen in the observation i, unless it was seen
// before.
func (f *changeFollower) removalStarts(name string, i int) {
	if _, ok := f.removalStarted[name]; !ok {
		f.removalStarted[name] = i
		f.record.removed = append(f.record.removed, name)
	}
}

// note records a problem of a requirement, unless a problem of the same kind was recorded before.
func (f *changeFollower) note(o observation, requirement, kind, problem string) {
	if !f.noted[kind] {
		f.noted[kind] = true
		f.record.problems[requirement] = append(f.record.problems[requirement], problem+": "+o.state)
	}
}

// check records what an observation with a readable member list shows to be broken.
func (f *changeFollower) check(o observation) {
	isListed := map[string]bool{}
	for _, n := range o.listed {
		isListed[n] = true
		if o.machineGone[n] {
			f.note(o, "ETCD-052", "052 "+n, fmt.Sprintf(
				"the member %s is in the member list after the deletion of its virtual machine started", n))
		}
	}
	for _, earlier := range f.record.removed {
		if !isListed[earlier] {
			continue
		}
		for _, later := range f.record.removed {
			if later != earlier && f.startedWhileListed(o, earlier, later, isListed[later]) {
				f.note(o, "ETCD-051", "051 "+later, fmt.Sprintf(
					"the removal of the member %s started while the member %s, whose removal started before or at "+
						"the same time, was in the member list", later, earlier))
			}
		}
	}
	if f.change.checkReplacement {
		f.checkReplacement(o)
	}
}

// startedWhileListed reports whether an observation shows that the removal of the member later started while the
// member earlier, whose removal had started as well, was in the member list. earlier is in the member list of the
// observation, and so is later if laterListed is set. Any of these shows it:
//
//   - Both are in the member list. Whichever of them started last started while the other one was in it.
//   - The removal of later was first seen in a later observation than that of earlier.
//   - The deletion of the EtcdNode object of later was requested in the same second as that of earlier or after it,
//     and earlier was in the member list at least a second after that. The deletion timestamps are rounded down to
//     the second, and the clock of the API server is that of the runner, because the cluster runs in containers on
//     it. This catches the removal of two members at once even when one of them left the member list before the two
//     removals were first seen.
func (f *changeFollower) startedWhileListed(o observation, earlier, later string, laterListed bool) bool {
	if laterListed || f.removalStarted[later] > f.removalStarted[earlier] {
		return true
	}
	earlierRequested, ok := f.removalRequested[earlier]
	if !ok {
		return false
	}
	laterRequested, ok := f.removalRequested[later]
	return ok && !laterRequested.Before(earlierRequested) && !o.listAsked.Before(laterRequested.Add(time.Second))
}

// checkReplacement records what an observation with a readable member list shows to break ETCD-061, and whether fewer
// than replicas of its members were ready.
func (f *changeFollower) checkReplacement(o observation) {
	replicas := f.change.replicas
	if len(o.listed) > replicas+1 {
		f.note(o, "ETCD-061", "061 too many", fmt.Sprintf("the member list has more than %d members", replicas+1))
	}
	f.checkReadiness(o, o.members, o.listAsked, "the members of the member list were asked")
}

// checkReadiness asks the members of a member list, which was asked for at listAsked, whether they are ready, and
// records whether fewer than replicas were. Every member of the list counts, the member that is being removed
// included, as long as it is in the list: a member that cannot be asked, or does not answer, is not ready.
//
// Before it records that fewer than replicas members were ready, it reads the member list again, because the list may
// have been out of date by the time its members were asked: a new member may have become ready, and an old one been
// removed and stopped, in between. The observation is not recorded if the list read again shows that, as
// readiness.OutOfDate decides. Nor is it recorded if it was the election of a new leader after the removal of the old
// one, which ETCD-061 allows, as readiness.LeaderChange decides: countReady asks a member that answered that it has
// no leader again for that.
func (f *changeFollower) checkReadiness(o observation, members []listedMember, listAsked time.Time, asked string) {
	replicas := f.change.replicas
	r, err := countReady(f.pod, f.name, members, f.clientSecret)
	if err != nil {
		f.t.Logf("the health of the members of the Etcd object %s cannot be read: %v", f.name, err)
		return
	}
	formerLeader := f.leader
	f.followLeader(members, r)
	if r.ready >= replicas {
		return
	}
	dip := fmt.Sprintf("only %d members were ready, fewer than %d; %s: %s; the member list was asked for at "+
		"%s, and its members were asked at %s and had answered at %s; %s", r.ready, replicas, asked,
		strings.Join(r.answers, ", "), timeOf(listAsked), timeOf(r.asked), timeOf(r.answered), o.state)
	again, earlier, later, ok := f.outOfDate(members, r)
	if ok {
		f.record.outOfDate++
		f.t.Logf("not recorded, because the member list was out of date: %s; %s", dip, again)
		return
	}
	dip += "; " + again
	if readiness.LeaderChange(replicas, earlier, later, formerLeader) {
		f.record.leaderChanges++
		f.t.Logf("not recorded, because it was the election of a new leader after the removal of the leader %s, "+
			"which ETCD-061 allows: %s", formerLeader, dip)
		f.logOperator(listAsked)
		return
	}
	f.t.Log(dip)
	f.record.readinessDips = append(f.record.readinessDips, dip)
	f.logOperator(listAsked)
}

// followLeader remembers the leader that the healthy members of a member list name, and logs what all the members
// said about the leader and their raft term whenever that changes, so that a leader change can be told from the log.
func (f *changeFollower) followLeader(members []listedMember, r memberReadiness) {
	names := map[string]string{}
	for _, m := range members {
		names[m.ID] = m.Name
	}
	said := make([]string, len(members))
	for i, m := range members {
		if clientHost(m) == "" {
			said[i] = fmt.Sprintf("%q (ID %s) has not started", m.Name, m.ID)
			continue
		}
		leader := "no leader"
		if r.leaders[i] != "" {
			leader = fmt.Sprintf("%s (ID %s)", names[r.leaders[i]], r.leaders[i])
		}
		term := r.terms[i]
		if term == "" {
			term = "unknown"
		}
		said[i] = fmt.Sprintf("%s takes %s to be the leader in raft term %s", m.Name, leader, term)
		if r.healthy[i] && r.leaders[i] != "" {
			if f.leader != "" && f.leader != r.leaders[i] {
				f.record.leaderMoves = append(f.record.leaderMoves, leaderMove{
					at: r.asked, from: names[f.leader], to: names[r.leaders[i]],
				})
			}
			f.leader = r.leaders[i]
			f.record.leaders = append(f.record.leaders, leaderSeen{at: r.asked, id: r.leaders[i]})
		}
	}
	if leaders := strings.Join(said, ", "); leaders != f.leaders {
		f.leaders = leaders
		f.t.Logf("the members of the Etcd object %s were asked at %s: %s", f.name, timeOf(r.asked), leaders)
	}
}

// logOperator logs what the operator logged about etcd members from a minute before since until now, so that a dip
// can be compared with what the operator did at the time.
func (f *changeFollower) logOperator(since time.Time) {
	f.t.Logf("the operator logged from %s:\n%s", timeOf(since.Add(-time.Minute)),
		operatorLogSince(since.Add(-time.Minute)))
}

// operatorLogLines is the most lines of the log of the operator that operatorLogSince returns.
const operatorLogLines = 400

var (
	// operatorLogNoise marks the lines of the log of the operator that operatorLogSince leaves out as noise.
	operatorLogNoise = []string{"etcd-client", "etcd-prober", "etcdnode-prober"}
	// secretSigns marks a line that looks like it holds a private key or a kubeconfig. The operator must never log
	// one, and operatorLogSince leaves such a line out all the same, because the log of a test may be public.
	secretSigns = []string{"PRIVATE KEY", "client-key-data", "client-certificate-data"}
)

// containsAny reports whether s contains any of the substrings.
func containsAny(s string, substrings []string) bool {
	for _, sub := range substrings {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}

// operatorLogSince returns the last operatorLogLines lines that the operator has logged since a time, each with the
// time at which it was logged. It leaves out the lines of the probers and of the etcd client, which log every few
// seconds while a member is not up, and the continuation lines of stack traces, as the diagnostics of the e2e job of
// .github/workflows/main.yaml do, and the lines with secretSigns. It returns why it cannot read the log instead of failing the test, because it only
// adds to what a test logs.
func operatorLogSince(since time.Time) string {
	return operatorLogBetween(since, time.Time{}, func(logged string) bool {
		return !containsAny(logged, operatorLogNoise)
	})
}

// operatorLogBetween is operatorLogSince with another filter: it keeps the lines logged until a time, unless that is
// zero, for which keep, given the line without the time, returns true. It leaves out the continuation lines of stack
// traces and the lines with secretSigns all the same.
func operatorLogBetween(since, until time.Time, keep func(logged string) bool) string {
	pods, err := output(kubectl("-n", operatorNamespace, "get", "pods", "-l", operatorSelector,
		"-o", "jsonpath={.items[*].metadata.name}"))
	if err != nil {
		return fmt.Sprintf("the Pods of the operator cannot be listed: %v\n%s", err, pods)
	}
	var lines []string
	for _, pod := range strings.Fields(pods) {
		out, err := output(kubectl("-n", operatorNamespace, "logs", pod, "--all-containers", "--timestamps",
			"--since-time="+since.UTC().Format(time.RFC3339)))
		if err != nil {
			lines = append(lines, fmt.Sprintf("the log of the Pod %s cannot be read: %v: %s", pod, err, out))
			continue
		}
		for _, line := range strings.Split(out, "\n") {
			stamp, logged, _ := strings.Cut(line, " ")
			if logged == "" || strings.TrimLeft(logged, " \t") != logged || !keep(logged) ||
				containsAny(logged, secretSigns) {
				continue
			}
			if at, err := time.Parse(time.RFC3339Nano, stamp); err == nil && !until.IsZero() && at.After(until) {
				continue
			}
			lines = append(lines, line)
		}
	}
	if len(lines) > operatorLogLines {
		lines = lines[len(lines)-operatorLogLines:]
	}
	return strings.Join(lines, "\n")
}

// outOfDate reads the member list again after the members of members answered as r says, asks the members that have
// started since whether they are ready, and reports whether the observation is out of date, as readiness.OutOfDate
// decides, with what it saw, and the two member lists that it gave readiness.OutOfDate.
func (f *changeFollower) outOfDate(members []listedMember, r memberReadiness) (
	string, []readiness.Member, []readiness.Member, bool,
) {
	earlier := make([]readiness.Member, len(members))
	for i, m := range members {
		earlier[i] = readiness.Member{
			ID:         m.ID,
			Started:    clientHost(m) != "",
			Ready:      r.healthy[i],
			Leaderless: r.leaderless[i],
			Recovered:  r.recovered[i],
		}
	}
	listAsked := time.Now()
	listed, err := readMemberList(f.pod, f.name, f.clientSecret)
	if err != nil {
		return fmt.Sprintf("the member list asked for again at %s cannot be read: %v", timeOf(listAsked), err),
			earlier, nil, false
	}
	later := make([]readiness.Member, len(listed))
	for i, m := range listed {
		later[i] = readiness.Member{ID: m.ID, Started: clientHost(m) != ""}
	}
	again := fmt.Sprintf("the member list asked for again at %s has the members %q", timeOf(listAsked),
		memberNames(listed))
	if ids := readiness.ToAskAgain(earlier, later); len(ids) > 0 {
		toAsk := map[string]bool{}
		for _, id := range ids {
			toAsk[id] = true
		}
		var started []listedMember
		var at []int
		for i, m := range listed {
			if toAsk[m.ID] {
				started = append(started, m)
				at = append(at, i)
			}
		}
		rr, err := countReady(f.pod, f.name, started, f.clientSecret)
		if err != nil {
			return fmt.Sprintf("%s, and the members that have started since cannot be asked: %v", again, err),
				earlier, nil, false
		}
		for j, i := range at {
			later[i].Ready = rr.healthy[j]
		}
		again += fmt.Sprintf(", and the members that have started since were asked at %s and had answered at %s: %s",
			timeOf(rr.asked), timeOf(rr.answered), strings.Join(rr.answers, ", "))
	}
	return again, earlier, later, readiness.OutOfDate(f.change.replicas, earlier, later)
}

// timeOf formats a time to the millisecond, in UTC, so that what the tests log can be ordered with the logs of the
// operator.
func timeOf(t time.Time) string {
	return t.UTC().Format("15:04:05.000")
}

// done reports whether an observation shows the change to be over: no member that is replaced is left, the cluster
// has as many EtcdNode objects as replicas, all ready and none being deleted, and its member list has as many members,
// all started.
func (f *changeFollower) done(o observation) bool {
	replicas := f.change.replicas
	if o.listErr != nil || len(o.leftOver) > 0 || len(o.nodes) != replicas || len(o.active) != replicas ||
		len(o.notReady) > 0 || len(o.listed) != replicas {
		return false
	}
	for _, n := range o.listed {
		if n == "" {
			return false
		}
	}
	return true
}

// putKey writes a key to the cluster of the Etcd object name through its cluster Service.
func putKey(t *testing.T, p clientPod, name, key, value string) {
	t.Helper()
	data := fmt.Sprintf(`{"key": %q, "value": %q}`, base64.StdEncoding.EncodeToString([]byte(key)),
		base64.StdEncoding.EncodeToString([]byte(value)))
	out := p.mustRun(t, curlPostCommand("PUT", clusterTarget(name, "/v3/kv/put"), "api-client-"+name, data))
	if ok, response, _ := findResponse(out, "PUT"); !ok || !strings.Contains(response, `"header"`) {
		t.Fatalf("the key %s cannot be written to the cluster: %s", key, out)
	}
}

// getKey reads a key from the cluster of the Etcd object name through its cluster Service, and returns its value and
// whether it exists.
func getKey(t *testing.T, p clientPod, name, key string) (string, bool) {
	t.Helper()
	data := fmt.Sprintf(`{"key": %q}`, base64.StdEncoding.EncodeToString([]byte(key)))
	out := p.mustRun(t, curlPostCommand("GET", clusterTarget(name, "/v3/kv/range"), "api-client-"+name, data))
	ok, response, _ := findResponse(out, "GET")
	if !ok {
		t.Fatalf("the key %s cannot be read from the cluster: %s", key, out)
	}
	var result struct {
		Header json.RawMessage `json:"header"`
		KVs    []struct {
			Value string `json:"value"`
		} `json:"kvs"`
	}
	if err := json.Unmarshal([]byte(response), &result); err != nil || len(result.Header) == 0 {
		t.Fatalf("the cluster answered the read of the key %s with something other than a range: %v\n%s",
			key, err, response)
	}
	if len(result.KVs) == 0 {
		return "", false
	}
	value, err := base64.StdEncoding.DecodeString(result.KVs[0].Value)
	if err != nil {
		t.Fatalf("the value of the key %s is not base64: %v\n%s", key, err, response)
	}
	return string(value), true
}

// verifyReplaced checks ETCD-060 after a replacement of the members old of the Etcd object name: all of them were
// removed, and none of them is among its EtcdNode objects or its virtual machines members.
func verifyReplaced(t *testing.T, name string, old []string, replacement changeRecord, members []machine) {
	t.Helper()
	if len(replacement.removed) < len(old) {
		t.Errorf("only the members %v were removed, want at least the %d members %v", replacement.removed,
			len(old), old)
	}
	var current []string
	for _, n := range etcdNodes(t, name) {
		current = append(current, n.Name)
	}
	for _, m := range members {
		current = append(current, m.Name)
	}
	for _, n := range current {
		for _, o := range old {
			if n == o {
				t.Errorf("the member %s is still there after the replacement: the members are %v", n, current)
			}
		}
	}
}

// patchEtcd changes the spec of the Etcd object name with a merge patch.
func patchEtcd(t *testing.T, name, spec string) {
	t.Helper()
	mustOutput(t, kubectl("-n", etcdNamespace, "patch", "etcd", name, "--type=merge", "-p", `{"spec": `+spec+`}`))
}

// reportProblems fails the test with each problem of the requirement in the records.
func reportProblems(t *testing.T, requirement string, records ...changeRecord) {
	t.Helper()
	for _, r := range records {
		for _, problem := range r.problems[requirement] {
			t.Error(problem)
		}
	}
}
