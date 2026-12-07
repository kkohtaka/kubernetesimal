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

package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeGitHub answers the calls of this tool the way GitHub does, for the pull request o/r#7, and records the writes.
type fakeGitHub struct {
	t *testing.T

	mu sync.Mutex
	// refuse names a call that GitHub refuses, as it does for a token without the permission: "reopen", "reply", or
	// "resolve".
	refuse   string
	threads  []map[string]any
	comments []map[string]any // issue comments
	writes   []string
	statuses []map[string]any
	nextID   int64
}

func newFakeGitHub(t *testing.T) *fakeGitHub {
	f := &fakeGitHub{t: t, nextID: 1000}
	server := httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(server.Close)

	api, graphql := apiURL, graphqlURL
	apiURL, graphqlURL = server.URL, server.URL+"/graphql"
	t.Cleanup(func() { apiURL, graphqlURL = api, graphql })

	t.Setenv("GH_TOKEN", "secret")
	t.Setenv("REVIEWER_LOGIN", "github-actions[bot]")
	return f
}

func (f *fakeGitHub) record(format string, args ...any) {
	f.writes = append(f.writes, fmt.Sprintf(format, args...))
}

func (f *fakeGitHub) id() int64 {
	f.nextID++
	return f.nextID
}

func (f *fakeGitHub) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if r.Header.Get("Authorization") != "Bearer secret" {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	var body map[string]any
	if r.Body != nil {
		data, _ := io.ReadAll(r.Body)
		if len(data) > 0 {
			require.NoError(f.t, json.Unmarshal(data, &body))
		}
	}
	reply := func(status int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(v)
	}

	switch {
	case r.Method == http.MethodPost && r.URL.Path == "/graphql":
		f.serveGraphQL(body, reply)

	case r.Method == http.MethodGet && r.URL.Path == "/repos/o/r/issues/7/comments":
		if r.URL.Query().Get("page") != "1" {
			reply(http.StatusOK, []any{})
			return
		}
		reply(http.StatusOK, f.comments)

	case r.Method == http.MethodPatch && strings.HasPrefix(r.URL.Path, "/repos/o/r/issues/comments/"):
		f.record("edit summary %s", strings.TrimPrefix(r.URL.Path, "/repos/o/r/issues/comments/"))
		f.record("summary:\n%s", body["body"])
		reply(http.StatusOK, map[string]any{"html_url": "https://example.com/summary"})

	case r.Method == http.MethodPost && r.URL.Path == "/repos/o/r/issues/7/comments":
		f.record("create summary")
		f.record("summary:\n%s", body["body"])
		reply(http.StatusCreated, map[string]any{"id": f.id(), "html_url": "https://example.com/summary"})

	case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/repos/o/r/pulls/7/comments/") &&
		strings.HasSuffix(r.URL.Path, "/replies"):
		f.serveReply(r.URL.Path, body, reply)

	case r.Method == http.MethodPost && r.URL.Path == "/repos/o/r/pulls/7/comments":
		f.serveReviewComment(body, reply)

	case r.Method == http.MethodPost && r.URL.Path == "/repos/o/r/statuses/"+headSHA:
		f.statuses = append(f.statuses, body)
		reply(http.StatusCreated, map[string]any{})

	default:
		f.t.Errorf("unexpected request %s %s", r.Method, r.URL.String())
		http.Error(w, "not found", http.StatusNotFound)
	}
}

func (f *fakeGitHub) serveReply(path string, body map[string]any, reply func(int, any)) {
	if f.refuse == "reply" {
		reply(http.StatusForbidden, map[string]any{"message": "Resource not accessible by integration"})
		return
	}
	id := strings.TrimSuffix(strings.TrimPrefix(path, "/repos/o/r/pulls/7/comments/"), "/replies")
	f.record("reply %s: %s", id, body["body"])
	reply(http.StatusCreated, map[string]any{"id": f.id(), "html_url": "https://example.com/reply"})
}

func (f *fakeGitHub) serveGraphQL(body map[string]any, reply func(int, any)) {
	query, _ := body["query"].(string)
	vars, _ := body["variables"].(map[string]any)
	refused := map[string]any{"errors": []any{map[string]any{"message": "Resource not accessible by integration"}}}
	switch {
	case strings.Contains(query, "unresolveReviewThread") && f.refuse == "reopen",
		strings.Contains(query, "mutation($threadId: ID!) { resolveReviewThread") && f.refuse == "resolve":
		reply(http.StatusOK, refused)
	case strings.Contains(query, "unresolveReviewThread"):
		f.record("reopen %s", vars["threadId"])
		reply(http.StatusOK, map[string]any{"data": map[string]any{"unresolveReviewThread": map[string]any{
			"thread": map[string]any{"isResolved": false}}}})
	case strings.Contains(query, "resolveReviewThread"):
		f.record("resolve %s", vars["threadId"])
		reply(http.StatusOK, map[string]any{"data": map[string]any{"resolveReviewThread": map[string]any{
			"thread": map[string]any{"isResolved": true}}}})
	case strings.Contains(query, "reviewThreads"):
		assert.Equal(f.t, "o", vars["owner"])
		assert.Equal(f.t, "r", vars["name"])
		assert.EqualValues(f.t, 7, vars["number"])
		reply(http.StatusOK, map[string]any{"data": map[string]any{"repository": map[string]any{
			"pullRequest": map[string]any{"reviewThreads": map[string]any{
				"pageInfo": map[string]any{"hasNextPage": false, "endCursor": nil},
				"nodes":    f.threads,
			}}}}})
	default:
		reply(http.StatusOK, map[string]any{"errors": []any{map[string]any{"message": "unknown query"}}})
	}
}

// serveReviewComment takes a new review comment. It refuses any comment on nowhere.go, and a comment on a line of
// file-only.go, the way GitHub refuses a comment on a line outside the diff.
func (f *fakeGitHub) serveReviewComment(body map[string]any, reply func(int, any)) {
	path, _ := body["path"].(string)
	_, onLine := body["line"]
	if path == "nowhere.go" || path == "file-only.go" && onLine {
		reply(http.StatusUnprocessableEntity, map[string]any{"message": "Validation Failed"})
		return
	}
	assert.Equal(f.t, headSHA, body["commit_id"])
	if onLine {
		assert.Equal(f.t, "RIGHT", body["side"])
		f.record("comment %s:%v: %s", path, body["line"], body["body"])
	} else {
		assert.Equal(f.t, "file", body["subject_type"])
		f.record("comment %s: %s", path, body["body"])
	}
	id := f.id()
	reply(http.StatusCreated, map[string]any{"id": id, "html_url": fmt.Sprintf("https://example.com/%d", id)})
}

func rawThreadNode(id, path string, line int, resolved bool, comments ...map[string]any) map[string]any {
	node := map[string]any{
		"id": id, "isResolved": resolved, "path": path, "line": line, "originalLine": line,
		"comments": map[string]any{"nodes": comments},
	}
	if resolved {
		node["resolvedBy"] = map[string]any{"login": "github-actions"}
	}
	return node
}

func rawCommentNode(id int64, login, body string) map[string]any {
	return map[string]any{"databaseId": id, "url": fmt.Sprintf("https://example.com/%d", id), "body": body,
		"author": map[string]any{"login": login}}
}

func runTool(t *testing.T, args ...string) (int, string) {
	t.Helper()
	var out bytes.Buffer
	code := run(args, &out, &out)
	return code, out.String()
}

func writeJSON(t *testing.T, v any) string {
	t.Helper()
	data, err := json.Marshal(v)
	require.NoError(t, err)
	path := filepath.Join(t.TempDir(), "result.json")
	require.NoError(t, os.WriteFile(path, data, 0o600))
	return path
}

func TestStateAndApply(t *testing.T) {
	f := newFakeGitHub(t)
	f.threads = []map[string]any{
		rawThreadNode("T1", "a.go", 10, false,
			rawCommentNode(11, "github-actions", finding("The test is weak.", waitingAuthor)),
			rawCommentNode(12, author, "Fixed in abc1234.")),
		rawThreadNode("T2", "b.go", 20, false,
			rawCommentNode(21, "github-actions", finding("A claim for the owner?", waitingAuthor)),
			rawCommentNode(22, author, "For the owner: accept the claim?")),
		rawThreadNode("T3", "c.go", 30, true, rawCommentNode(31, "github-actions", finding("Old.", waitingAuthor))),
	}
	f.comments = []map[string]any{
		{"id": 5, "user": map[string]any{"login": owner}, "body": summaryMarker + " written by someone else"},
		{"id": 6, "user": map[string]any{"login": "github-actions[bot]"}, "body": summaryMarker + "\n" + commitMarker("feedface")},
	}

	statePath := filepath.Join(t.TempDir(), "state.json")
	code, out := runTool(t, "state", "-repo", "o/r", "-pr", "7", "-head", headSHA, "-out", statePath)
	require.Equal(t, 0, code, out)

	var s State
	data, err := os.ReadFile(filepath.Clean(statePath))
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(data, &s))
	assert.Equal(t, "feedface", s.LastReviewed)
	assert.Equal(t, int64(6), s.SummaryCommentID)
	require.Len(t, s.Threads, 2)
	assert.Equal(t, "T1", s.Threads[0].ID)
	assert.True(t, s.Threads[0].Answered)

	result := &Result{
		Evidence: evidenceHasGaps,
		Headline: "One question for the owner.",
		Threads: []Decision{
			{ID: "T1", Decision: decisionResolve, Reply: "The fix holds."},
			{ID: "T2", Decision: waitingOwner, Reply: "The owner decides."},
		},
		Findings: []Finding{
			{Path: "d.go", Line: 4, Body: "On a line.", WaitingFor: waitingOwner},
			{Path: "file-only.go", Line: 9, Body: "Outside the diff.", WaitingFor: waitingOwner},
		},
		Human: "Nothing.",
	}
	code, out = runTool(t, "apply", "-repo", "o/r", "-pr", "7", "-state", statePath, "-result", writeJSON(t, result))
	require.Equal(t, 0, code, out)

	assert.Equal(t, []string{
		"reply 11: The fix holds.",
		"resolve T1",
		"reply 21: " + reply("The owner decides.", waitingOwner),
		"comment d.go:4: " + finding("On a line.", waitingOwner),
		"comment file-only.go: " + finding("Line 9: Outside the diff.", waitingOwner),
		"edit summary 6",
	}, f.writes[:6])
	require.Len(t, f.writes, 7)
	assert.Contains(t, f.writes[6], commitMarker(headSHA))
	assert.Contains(t, f.writes[6], "Nothing left for the author; 3 for the owner")

	require.Len(t, f.statuses, 1)
	assert.Equal(t, map[string]any{
		"state":       statusSuccess,
		"context":     statusContext,
		"description": "Nothing left for the author; 3 for the owner",
		"target_url":  "https://example.com/summary",
	}, f.statuses[0])
}

func TestApplyFailsWhileSomethingWaitsForTheAuthor(t *testing.T) {
	f := newFakeGitHub(t)
	statePath := writeJSON(t, State{Head: headSHA})
	result := &Result{Evidence: evidenceHasGaps, Headline: "x",
		Findings: []Finding{{Path: "nowhere.go", Line: 1, Body: "Lost.", WaitingFor: waitingOwner}}}

	code, out := runTool(t, "apply", "-repo", "o/r", "-pr", "7", "-state", statePath, "-result", writeJSON(t, result))

	assert.Equal(t, 1, code, out)
	require.Len(t, f.writes, 2, "neither the line nor the file took the comment")
	assert.Equal(t, "create summary", f.writes[0])
	assert.Contains(t, f.writes[1], "### Findings that could not be posted on a line")
	require.Len(t, f.statuses, 1)
	assert.Equal(t, statusFailure, f.statuses[0]["state"])
	assert.Equal(t, "Waiting for the author: 1", f.statuses[0]["description"])
}

func TestApplyWithoutAResult(t *testing.T) {
	f := newFakeGitHub(t)
	statePath := writeJSON(t, State{Head: headSHA, Threads: []Thread{thread("a", waitingAuthor, true)}})
	empty := filepath.Join(t.TempDir(), "empty.json")
	require.NoError(t, os.WriteFile(empty, nil, 0o600))

	code, out := runTool(t, "apply", "-repo", "o/r", "-pr", "7", "-state", statePath, "-result", empty)

	assert.Equal(t, 1, code, out)
	require.Len(t, f.statuses, 1)
	assert.Equal(t, statusFailure, f.statuses[0]["state"])
	assert.Equal(t, "The review produced no result", f.statuses[0]["description"])
	for _, w := range f.writes {
		assert.False(t, strings.HasPrefix(w, "reply") || strings.HasPrefix(w, "resolve"), w)
	}
}

func TestApplyOfAReviewThatWasSkipped(t *testing.T) {
	f := newFakeGitHub(t)
	statePath := writeJSON(t, State{Head: headSHA})

	code, out := runTool(t, "apply", "-repo", "o/r", "-pr", "7", "-state", statePath, "-skip", skipChangesReview)

	assert.Equal(t, 0, code, out)
	require.Len(t, f.statuses, 1)
	assert.Equal(t, statusSuccess, f.statuses[0]["state"])
}

func TestApplyOfAnInvalidResult(t *testing.T) {
	f := newFakeGitHub(t)
	statePath := writeJSON(t, State{Head: headSHA})
	path := filepath.Join(t.TempDir(), "bad.json")
	require.NoError(t, os.WriteFile(path, []byte(`{"evidence":`), 0o600))

	code, out := runTool(t, "apply", "-repo", "o/r", "-pr", "7", "-state", statePath, "-result", path)

	assert.Equal(t, 1, code, out)
	require.Len(t, f.statuses, 1)
	assert.Equal(t, "The result of the review is not valid", f.statuses[0]["description"])
}

func TestPending(t *testing.T) {
	f := newFakeGitHub(t)

	code, out := runTool(t, "pending", "-repo", "o/r", "-head", headSHA)

	assert.Equal(t, 0, code, out)
	require.Len(t, f.statuses, 1)
	assert.Equal(t, statusPending, f.statuses[0]["state"])
	assert.Equal(t, statusContext, f.statuses[0]["context"])
}

func TestUsageErrors(t *testing.T) {
	for name, args := range map[string][]string{
		"no command":       nil,
		"unknown command":  {"review"},
		"state without pr": {"state", "-repo", "o/r", "-head", headSHA, "-out", "x"},
		"bad repository":   {"pending", "-repo", "o", "-head", headSHA},
		"odd repository":   {"pending", "-repo", "o/r/../x", "-head", headSHA},
		"apply no state":   {"apply", "-repo", "o/r", "-pr", "7"},
		"unknown skip":     {"apply", "-repo", "o/r", "-pr", "7", "-state", "x", "-skip", "tired"},
	} {
		t.Run(name, func(t *testing.T) {
			_ = newFakeGitHub(t)
			code, _ := runTool(t, args...)
			assert.Equal(t, 2, code)
		})
	}
}

func TestAPIErrorsAreReported(t *testing.T) {
	_ = newFakeGitHub(t)
	t.Setenv("GH_TOKEN", "wrong")

	code, out := runTool(t, "pending", "-repo", "o/r", "-head", headSHA)

	assert.Equal(t, 2, code)
	assert.Contains(t, out, "401")
}

func TestApplyReopensWhatTheAuthorResolved(t *testing.T) {
	f := newFakeGitHub(t)
	reopened := thread("a", waitingAuthor, false)
	reopened.Reopen = true
	statePath := writeJSON(t, State{Head: headSHA, Threads: []Thread{reopened}})
	result := &Result{Evidence: evidenceHasGaps, Headline: "x",
		Threads: []Decision{{ID: "a", Decision: waitingAuthor, Reply: "Only the review or the owner resolves a thread."}}}

	code, out := runTool(t, "apply", "-repo", "o/r", "-pr", "7", "-state", statePath, "-result", writeJSON(t, result))

	assert.Equal(t, 1, code, out)
	require.GreaterOrEqual(t, len(f.writes), 2)
	assert.Equal(t, "reopen a", f.writes[0])
	assert.True(t, strings.HasPrefix(f.writes[1], "reply 1: Only the review"), f.writes[1])
}

func TestStateCountsOnlyTheOwnersResolutionsAsDecisions(t *testing.T) {
	f := newFakeGitHub(t)
	byAuthor := rawThreadNode("A", "a.go", 1, true, rawCommentNode(1, "github-actions", finding("x", waitingAuthor)))
	byAuthor["resolvedBy"] = map[string]any{"login": author}
	byOwner := rawThreadNode("O", "o.go", 1, true, rawCommentNode(2, "github-actions", finding("y", waitingOwner)))
	byOwner["resolvedBy"] = map[string]any{"login": "o"}
	f.threads = []map[string]any{byAuthor, byOwner}

	statePath := filepath.Join(t.TempDir(), "state.json")
	code, out := runTool(t, "state", "-repo", "o/r", "-pr", "7", "-head", headSHA, "-out", statePath)
	require.Equal(t, 0, code, out)

	var s State
	data, err := os.ReadFile(filepath.Clean(statePath))
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(data, &s))
	require.Len(t, s.Threads, 1)
	assert.Equal(t, "A", s.Threads[0].ID)
	assert.True(t, s.Threads[0].Reopen)
	require.Len(t, s.Settled, 1, "the owner of the repository o settles")
	assert.Equal(t, "O", s.Settled[0].ID)
}

func TestApplyMarksTheStatusWhenItCannotStart(t *testing.T) {
	for name, args := range map[string][]string{
		"no state file":  {"-state", "missing.json"},
		"no result file": {"-result", "missing.json"},
		"a broken state": {"-state", "broken"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFakeGitHub(t)
			dir := t.TempDir()
			broken := filepath.Join(dir, "broken.json")
			require.NoError(t, os.WriteFile(broken, []byte("{"), 0o600))
			state := writeJSON(t, State{Head: headSHA})
			flags := map[string]string{"-state": state, "-result": ""}
			for i := 0; i < len(args); i += 2 {
				switch args[i+1] {
				case "broken":
					flags[args[i]] = broken
				default:
					flags[args[i]] = filepath.Join(dir, args[i+1])
				}
			}
			cmd := []string{"apply", "-repo", "o/r", "-pr", "7", "-head", headSHA, "-state", flags["-state"]}
			if flags["-result"] != "" {
				cmd = append(cmd, "-result", flags["-result"])
			}

			code, _ := runTool(t, cmd...)

			assert.Equal(t, 2, code)
			require.Len(t, f.statuses, 1, "the status does not stay pending")
			assert.Equal(t, statusError, f.statuses[0]["state"])
		})
	}
}

func TestStateRefusesThreadsWithMoreCommentsThanItReads(t *testing.T) {
	f := newFakeGitHub(t)
	long := rawThreadNode("L", "l.go", 1, false, rawCommentNode(1, "github-actions", finding("x", waitingAuthor)))
	long["comments"].(map[string]any)["pageInfo"] = map[string]any{"hasNextPage": true}
	f.threads = []map[string]any{long}

	code, out := runTool(t, "state", "-repo", "o/r", "-pr", "7", "-head", headSHA,
		"-out", filepath.Join(t.TempDir(), "state.json"))

	assert.Equal(t, 2, code)
	assert.Contains(t, out, `thread "L"`)
}

func TestMissingToken(t *testing.T) {
	_ = newFakeGitHub(t)
	t.Setenv("GH_TOKEN", "")

	code, out := runTool(t, "pending", "-repo", "o/r", "-head", headSHA)

	assert.Equal(t, 2, code)
	assert.Contains(t, out, "GH_TOKEN")
}

func TestApplyMarksTheStatusWhenItCannotWrite(t *testing.T) {
	for _, tc := range []struct {
		refuse   string
		decision Decision
		reopen   bool
		want     string
	}{
		{refuse: "resolve", decision: Decision{ID: "a", Decision: decisionResolve},
			want: "review: resolve thread a: GraphQL: Resource not accessible by integration"},
		{refuse: "reopen", decision: Decision{ID: "a", Decision: waitingAuthor}, reopen: true,
			want: "review: reopen thread a: GraphQL: Resource not accessible by integration"},
		{refuse: "reply", decision: Decision{ID: "a", Decision: decisionResolve, Reply: "Fixed."},
			want: "review: reply in thread a: POST /repos/o/r/pulls/7/comments/1/replies: 403"},
	} {
		t.Run(tc.refuse, func(t *testing.T) {
			f := newFakeGitHub(t)
			f.refuse = tc.refuse
			th := thread("a", waitingAuthor, true)
			th.Reopen = tc.reopen
			statePath := writeJSON(t, State{Head: headSHA, Threads: []Thread{th}})
			result := &Result{Evidence: evidenceHolds, Headline: "x", Threads: []Decision{tc.decision}}

			code, out := runTool(t, "apply", "-repo", "o/r", "-pr", "7", "-state", statePath, "-result", writeJSON(t, result))

			assert.Equal(t, 2, code)
			assert.Contains(t, out, tc.want, "the error names the call and the thread")
			require.Len(t, f.statuses, 1, "the status does not stay pending")
			assert.Equal(t, statusError, f.statuses[0]["state"])
			assert.Equal(t, "The review could not write its result", f.statuses[0]["description"])
		})
	}
}
