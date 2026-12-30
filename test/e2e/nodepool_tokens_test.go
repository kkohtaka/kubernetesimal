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

// The watch of this file records every bootstrap token of the workload cluster for the check of NP-083 in
// TestNodePool, however short it lives.
package e2e

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/kkohtaka/kubernetesimal/test/e2e/wait"
)

const (
	// tokenWatchInterval is how often the test reads what the watch of the bootstrap tokens recorded, and lists the
	// tokens when it waits for none to be left.
	tokenWatchInterval = 3 * time.Second
	// tokenWatchSeconds is how long one request of the watch lasts, as the API server ends it, before the watch asks
	// again from the last resource version it saw.
	tokenWatchSeconds = 30
	// bootstrapTokenPrefix is the prefix of the name of the Secret of a bootstrap token, before its ID.
	bootstrapTokenPrefix = "bootstrap-token-"
)

// tokenWatchScript watches the Secrets of the bootstrap tokens of kube-system, with kubectl and the administrator's
// kubeconfig, until the file <file>.stop exists, and appends one line to <file> for each thing it learns, after the
// time of the Pod in seconds:
//
//   - LIST and the list of the tokens, once at the start, and again only after a GAP;
//   - EVENT and an event of a watch from the resource version of the list or of the last event, so that no token
//     created or deleted in between is missed, also when a request of the watch ends and another one starts;
//   - FAILED and why a list or a request of the watch failed, such as while the API server does not answer;
//   - GAP and why, when the API server says that the resource version is too old, in an event of the type ERROR or
//     in the status of the request.
//
// Bookmarks keep the resource version recent while no token changes.
const tokenWatchScript = `f=%[1]s
path='/api/v1/namespaces/kube-system/secrets?fieldSelector=type%%3Dbootstrap.kubernetes.io%%2Ftoken'
rv=
while [ ! -e "${f}.stop" ]; do
  if [ -z "${rv}" ]; then
    if list=$(kubectl get --raw "${path}" --request-timeout=5s 2>&1); then
      list=$(printf '%%s' "${list}" | tr -d '\n')
      rv=$(printf '%%s' "${list}" | sed -n 's/^[^}]*"resourceVersion":"\([0-9]*\)".*/\1/p')
      echo "$(date +%%s) LIST ${list}" >>"${f}"
    else
      echo "$(date +%%s) FAILED $(printf '%%s' "${list}" | tr '\n' ' ')" >>"${f}"
      sleep 1
      continue
    fi
  fi
  # Each request writes its events to the file at once, and also to a file of its own, so that what it ended with
  # is told apart from what earlier requests wrote.
  : >"${f}.request"
  kubectl get --raw "${path}&watch=1&allowWatchBookmarks=true&timeoutSeconds=%[2]d&resourceVersion=${rv}" \
    2>"${f}.err" | while IFS= read -r line; do
    line="$(date +%%s) EVENT ${line}"
    echo "${line}" >>"${f}"
    echo "${line}" >>"${f}.request"
  done
  # The API server says that the resource version is too old either with an event of the type ERROR, or with the
  # status of the request, which kubectl prints. Either way the watch lists again, and may have missed tokens.
  if grep -q '"type":"ERROR"' "${f}.request" ||
    grep -q -e '(Expired)' -e '(Gone)' -e 'too old resource version' "${f}.err"; then
    echo "$(date +%%s) GAP $(tr '\n' ' ' <"${f}.err")" >>"${f}"
    rv=
    continue
  fi
  # Another failure, such as while the API server does not answer, is recorded, and the watch asks again from the same
  # resource version.
  if [ -s "${f}.err" ]; then
    echo "$(date +%%s) FAILED $(tr '\n' ' ' <"${f}.err")" >>"${f}"
  fi
  next=$(tail -n 1 "${f}.request" | sed -n 's/.*"resourceVersion":"\([0-9]*\)".*/\1/p')
  if [ -n "${next}" ]; then rv=${next}; fi
  sleep 1
done
`

// tokenRecord is what the watch of the bootstrap tokens saw of one token, by the clock of the client Pod.
type tokenRecord struct {
	// name is the name of the Secret of the token, bootstrap-token-<id>.
	name        string
	description string
	// seen is when the watch first saw the token, and deleted when it saw the token deleted, if it did.
	seen, deleted time.Time
}

// id returns the ID of the token, which the user system:bootstrap:<id> of a request with it names.
func (r tokenRecord) id() string {
	return strings.TrimPrefix(r.name, bootstrapTokenPrefix)
}

// tokenWatch is a watch of the bootstrap tokens of the namespace kube-system of the workload cluster: a loop of
// tokenWatchScript in the client with the administrator's kubeconfig, which the test keeps running in a session of
// kubectl exec, and reads.
type tokenWatch struct {
	admin clientPod
	file  string
}

// tokenState is what the watch has recorded up to a moment.
type tokenState struct {
	// tokens are the tokens that the watch saw, by the name of their Secrets.
	tokens map[string]*tokenRecord
	// firstList is when the first list succeeded.
	firstList time.Time
	// gaps are when the watch had to list the tokens again, so that it may have missed a token.
	gaps []time.Time
	// lastFailure is the last line of a list that failed.
	lastFailure string
}

// startTokenWatch starts the watch of the bootstrap tokens, through the client with the administrator's kubeconfig.
// The watch stops when the test ends.
func startTokenWatch(t *testing.T, admin clientPod) *tokenWatch {
	t.Helper()
	w := &tokenWatch{admin: admin, file: fmt.Sprintf("/tmp/tokens-%d", time.Now().UnixNano())}
	admin.mustRun(t, "touch "+w.file)
	// The loop runs in the session of kubectl exec, which the test keeps open: a process that it left behind in the
	// background would end with the session.
	loop := kubectl("-n", etcdNamespace, "exec", admin.name, "--", "sh", "-c",
		fmt.Sprintf(tokenWatchScript, w.file, tokenWatchSeconds))
	var loopOutput bytes.Buffer
	loop.Stdout = &loopOutput
	loop.Stderr = &loopOutput
	if err := loop.Start(); err != nil {
		t.Fatalf("the watch of the bootstrap tokens could not be started: %v", err)
	}
	t.Cleanup(func() {
		_, _ = admin.run("touch " + w.file + ".stop")
		done := make(chan error, 1)
		go func() { done <- loop.Wait() }()
		var err error
		select {
		case err = <-done:
		case <-time.After(time.Duration(tokenWatchSeconds+15) * time.Second):
			_ = loop.Process.Kill()
			err = <-done
		}
		if err != nil || loopOutput.Len() > 0 {
			t.Logf("the session of the watch of the bootstrap tokens ended with %v, and printed:\n%s", err,
				loopOutput.String())
		}
	})
	return w
}

// read reads what the watch has recorded so far.
func (w *tokenWatch) read(t *testing.T) tokenState {
	t.Helper()
	return parseTokenWatch(t, w.admin.mustRun(t, "cat "+w.file))
}

// tokenItem is what the watch reads of the Secret of a token.
type tokenItem struct {
	Metadata struct {
		Name string `json:"name"`
	} `json:"metadata"`
	Data struct {
		Description []byte `json:"description"`
	} `json:"data"`
}

// parseTokenWatch reads the lines that tokenWatchScript wrote.
func parseTokenWatch(t *testing.T, out string) tokenState {
	t.Helper()
	state := tokenState{tokens: map[string]*tokenRecord{}}
	saw := func(item tokenItem, at time.Time) {
		if _, ok := state.tokens[item.Metadata.Name]; !ok {
			state.tokens[item.Metadata.Name] = &tokenRecord{
				name: item.Metadata.Name, description: string(item.Data.Description), seen: at,
			}
		}
	}
	for _, line := range strings.Split(out, "\n") {
		fields := strings.SplitN(line, " ", 3)
		if len(fields) < 2 {
			continue
		}
		seconds, err := strconv.ParseInt(fields[0], 10, 64)
		if err != nil {
			continue
		}
		at := time.Unix(seconds, 0)
		body := ""
		if len(fields) == 3 {
			body = fields[2]
		}
		switch fields[1] {
		case "LIST":
			var list struct {
				Items []tokenItem `json:"items"`
			}
			if err := json.Unmarshal([]byte(body), &list); err != nil {
				t.Fatalf("the watch of the bootstrap tokens recorded a list that cannot be read: %v\n%s", err, line)
			}
			if state.firstList.IsZero() {
				state.firstList = at
			}
			listed := map[string]bool{}
			for _, item := range list.Items {
				listed[item.Metadata.Name] = true
				saw(item, at)
			}
			// After a gap, a token that the list does not have was deleted before it.
			for name, r := range state.tokens {
				if !listed[name] && r.deleted.IsZero() {
					r.deleted = at
				}
			}
		case "EVENT":
			var event struct {
				Type   string    `json:"type"`
				Object tokenItem `json:"object"`
			}
			if err := json.Unmarshal([]byte(body), &event); err != nil {
				t.Fatalf("the watch of the bootstrap tokens recorded an event that cannot be read: %v\n%s", err,
					line)
			}
			switch event.Type {
			case "ADDED", "MODIFIED":
				saw(event.Object, at)
			case "DELETED":
				saw(event.Object, at)
				if r := state.tokens[event.Object.Metadata.Name]; r.deleted.IsZero() {
					r.deleted = at
				}
			}
		case "GAP":
			state.gaps = append(state.gaps, at)
		case "FAILED":
			state.lastFailure = line
		}
	}
	return state
}

// ofNode returns the tokens whose description names a node, as the operator describes the token of a node, in the
// order in which the watch saw them.
func (s tokenState) ofNode(node string) []tokenRecord {
	var records []tokenRecord
	for _, r := range s.tokens {
		if strings.Contains(r.description, "the node "+node+" of ") {
			records = append(records, *r)
		}
	}
	sort.Slice(records, func(i, j int) bool { return records[i].seen.Before(records[j].seen) })
	return records
}

// waitForList waits until the watch has listed the tokens, and returns when it did. It fails the test unless that
// happens within timeout.
func (w *tokenWatch) waitForList(t *testing.T, timeout time.Duration) time.Time {
	t.Helper()
	var state tokenState
	wait.Poll{What: "the watch of the tokens to list them", Within: timeout,
		Every: time.Second}.Until(t, func() (bool, string) {
		state = w.read(t)
		return !state.firstList.IsZero(), "the last list that failed: " + state.lastFailure
	})
	return state.firstList
}

// waitForNoToken waits until a list of the bootstrap tokens of kube-system finds none, and fails the test unless that
// happens within within.
func (w *tokenWatch) waitForNoToken(t *testing.T, within time.Duration) {
	t.Helper()
	wait.Poll{What: "no bootstrap token in the workload cluster", Within: within,
		Every: tokenWatchInterval}.Until(t, func() (bool, string) {
		out, err := w.admin.run("kubectl -n kube-system get secrets --field-selector type=bootstrap.kubernetes.io/token " +
			"-o jsonpath='{.items[*].metadata.name}'")
		return err == nil && strings.TrimSpace(out) == "", fmt.Sprintf("the bootstrap tokens %q (%v)", out, err)
	})
}

// verifyTokensDeleted verifies NP-083 with the watch of the bootstrap tokens, which listed them before the nodes were
// created: the watch saw a token of each node, with the ID of the user system:bootstrap:<id> that requested the client
// certificate of its kubelet, so that the node joined with that token of its own; and saw every token of a node
// deleted within one minute after the Node object of the node was created. Only the operator creates bootstrap tokens
// in this test, so none is left afterwards.
func verifyTokensDeleted(t *testing.T, s *nodePoolSuite) {
	t.Helper()
	joined := workloadNodes(t, s.admin)
	nodes := workerNodeNames(workerNodes(t, nodePoolName))
	var latest time.Time
	for _, name := range nodes {
		if created := joined[name].Metadata.CreationTimestamp; created.After(latest) {
			latest = created
		}
	}
	// The watch records a deletion as it happens, so it is read until it has seen every token of the nodes deleted,
	// or until the time that NP-083 allows the last of them is over.
	deadline := latest.Add(nodePoolWithin + clockSlack + tokenWatchInterval)
	var state tokenState
	for {
		state = s.tokens.read(t)
		deleted := true
		for _, name := range nodes {
			for _, r := range state.ofNode(name) {
				if r.deleted.IsZero() {
					deleted = false
				}
			}
		}
		if deleted || time.Now().After(deadline) {
			break
		}
		time.Sleep(tokenWatchInterval)
	}

	if len(state.gaps) > 0 {
		t.Errorf("the watch of the tokens had to list them again at %v, so it may have missed tokens", state.gaps)
	}
	requesters := bootstrapRequesters(t, s.admin)
	for _, name := range nodes {
		node, ok := joined[name]
		if !ok {
			t.Errorf("the node %s has no Node object", name)
			continue
		}
		created := node.Metadata.CreationTimestamp
		if !state.firstList.Before(created) {
			t.Errorf("the watch of the tokens first listed them at %v, not before the Node object %s was created at "+
				"%v, so it shows nothing; the last list that failed: %s", state.firstList, name, created,
				state.lastFailure)
		}
		records := state.ofNode(name)
		if len(records) == 0 {
			t.Errorf("the watch never saw a bootstrap token of the node %s", name)
		}
		used := false
		for _, r := range records {
			if slices.Contains(requesters[name], "system:bootstrap:"+r.id()) {
				used = true
			}
			switch {
			case r.deleted.IsZero():
				t.Errorf("the bootstrap token %s (%q) of the node %s was not deleted by %v, more than %v after its "+
					"Node object was created at %v", r.name, r.description, name, deadline, nodePoolWithin, created)
			case r.deleted.After(created.Add(nodePoolWithin + clockSlack)):
				t.Errorf("the bootstrap token %s (%q) of the node %s was deleted at %v, more than %v after its Node "+
					"object was created at %v", r.name, r.description, name, r.deleted, nodePoolWithin, created)
			}
			t.Logf("the bootstrap token %s (%q) was seen at %v and deleted at %v; the Node object %s was created "+
				"at %v", r.name, r.description, r.seen, r.deleted, name, created)
		}
		if len(records) > 0 && !used {
			t.Errorf("the client certificate of the node %s was requested as %v, with none of its bootstrap tokens",
				name, requesters[name])
		}
	}
	s.tokens.waitForNoToken(t, 3*tokenWatchInterval)
}
