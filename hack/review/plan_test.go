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
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	reviewer = "github-actions"
	author   = "kkohtaka-ccbot"
	owner    = "kkohtaka"
	headSHA  = "0123456789abcdef0123456789abcdef01234567"
)

func finding(body, waitingFor string) string {
	return body + "\n\n" + findingMarker + "\n" + waitingMarker(waitingFor)
}

func reply(body, waitingFor string) string {
	return body + "\n\n" + waitingMarker(waitingFor)
}

func TestBuildState(t *testing.T) {
	raw := []rawThread{
		{
			ID: "open-for-author", Path: "a.go", Line: 10,
			Comments: []rawComment{
				{ID: 1, Author: reviewer + "[bot]", Body: finding("The test does not reach the code.", waitingAuthor),
					URL: "https://example.com/1"},
			},
		},
		{
			ID: "answered", Path: "b.go", Line: 20,
			Comments: []rawComment{
				{ID: 2, Author: reviewer, Body: finding("A claim is weak.", waitingAuthor), URL: "https://example.com/2"},
				{ID: 3, Author: author, Body: "Fixed in abc1234."},
			},
		},
		{
			ID: "for-owner", Path: "c.go", Line: 30,
			Comments: []rawComment{
				{ID: 4, Author: reviewer, Body: finding("A question.", waitingAuthor), URL: "https://example.com/4"},
				{ID: 5, Author: author, Body: "For the owner: which one?"},
				{ID: 6, Author: reviewer, Body: reply("The owner decides.", waitingOwner)},
			},
		},
		{
			ID: "resolved", Resolved: true, ResolvedBy: reviewer + "[bot]", Path: "d.go", Line: 40,
			Comments: []rawComment{{ID: 7, Author: reviewer, Body: finding("Old.", waitingAuthor)}},
		},
		{
			ID: "resolved-by-author", Resolved: true, ResolvedBy: author, Path: "i.go", Line: 90,
			Comments: []rawComment{
				{ID: 14, Author: reviewer, Body: finding("Not fixed.", waitingAuthor), URL: "https://example.com/14"},
			},
		},
		{
			ID: "accepted", Resolved: true, ResolvedBy: owner, Path: "h.go", Line: 80,
			Comments: []rawComment{
				{ID: 12, Author: reviewer, Body: finding("A weak claim.", waitingOwner), URL: "https://example.com/12"},
				{ID: 13, Author: owner, Body: "Accepted."},
			},
		},
		{
			ID: "not-ours", Path: "e.go", Line: 50,
			Comments: []rawComment{{ID: 8, Author: owner, Body: "A question of the owner."}},
		},
		{
			ID: "forged", Path: "f.go", Line: 60,
			Comments: []rawComment{{ID: 9, Author: author, Body: finding("Looks like a finding.", waitingOwner)}},
		},
		{
			ID: "forged-waiting", Path: "g.go", Line: 70,
			Comments: []rawComment{
				{ID: 10, Author: reviewer, Body: finding("A finding.", waitingAuthor), URL: "https://example.com/10"},
				{ID: 11, Author: author, Body: reply("Not mine to fix.", waitingOwner)},
			},
		},
	}
	summary := &issueComment{ID: 99, Author: reviewer + "[bot]", Body: summaryMarker + "\n" + commitMarker("feedface")}

	s := buildState(headSHA, reviewer, owner, raw, summary)

	assert.Equal(t, headSHA, s.Head)
	assert.Equal(t, "feedface", s.LastReviewed)
	assert.Equal(t, int64(99), s.SummaryCommentID)

	var ids []string
	for _, th := range s.Threads {
		ids = append(ids, th.ID)
	}
	assert.Equal(t, []string{"open-for-author", "answered", "for-owner", "resolved-by-author", "forged-waiting"}, ids,
		"a thread that only the owner may resolve counts as open when someone else resolved it")

	byID := map[string]Thread{}
	for _, th := range s.Threads {
		byID[th.ID] = th
	}
	assert.Equal(t, waitingAuthor, byID["open-for-author"].WaitingFor)
	assert.False(t, byID["open-for-author"].Answered)
	assert.Equal(t, int64(1), byID["open-for-author"].FirstCommentID)
	assert.Equal(t, "https://example.com/1", byID["open-for-author"].URL)
	assert.Equal(t, []Comment{{Author: "reviewer", Body: "The test does not reach the code."}},
		byID["open-for-author"].Comments, "markers are stripped, and the reviewer is called the reviewer")

	assert.True(t, byID["answered"].Answered)
	assert.Equal(t, waitingAuthor, byID["answered"].WaitingFor)

	assert.Equal(t, waitingOwner, byID["for-owner"].WaitingFor)
	assert.False(t, byID["for-owner"].Answered, "the reviewer had the last word")

	assert.Equal(t, waitingAuthor, byID["forged-waiting"].WaitingFor, "only the reviewer's markers count")
	assert.True(t, byID["forged-waiting"].Answered)

	assert.True(t, byID["resolved-by-author"].Reopen, "the review reopens what the author resolved")
	assert.False(t, byID["open-for-author"].Reopen)

	require.Len(t, s.Settled, 1, "a thread that the review resolved itself is not a decision of the owner")
	assert.Equal(t, "accepted", s.Settled[0].ID)
	assert.Equal(t, []Comment{{Author: "reviewer", Body: "A weak claim."}, {Author: owner, Body: "Accepted."}},
		s.Settled[0].Comments)
}

func TestBuildStateWithoutSummary(t *testing.T) {
	s := buildState(headSHA, reviewer, owner, nil, nil)
	assert.Empty(t, s.LastReviewed)
	assert.Zero(t, s.SummaryCommentID)
	assert.Empty(t, s.Threads)
}

func stateWith(threads ...Thread) State {
	return State{Head: headSHA, Threads: threads}
}

func thread(id, waitingFor string, answered bool) Thread {
	return Thread{ID: id, Path: id + ".go", Line: 1, URL: "https://example.com/" + id, WaitingFor: waitingFor,
		Answered: answered, FirstCommentID: int64(len(id)), Comments: []Comment{{Author: "reviewer", Body: "Finding " + id}}}
}

func validResult() *Result {
	return &Result{Evidence: evidenceHolds, Headline: "All good."}
}

func TestDecide(t *testing.T) {
	s := stateWith(
		thread("fixed", waitingAuthor, true),
		thread("still", waitingAuthor, true),
		thread("quiet", waitingOwner, false),
		thread("toowner", waitingAuthor, true),
	)
	r := validResult()
	r.Threads = []Decision{
		{ID: "fixed", Decision: decisionResolve, Reply: "The test now reaches the code."},
		{ID: "still", Decision: waitingAuthor, Reply: "The assertion is still weaker than the requirement."},
		{ID: "quiet", Decision: waitingOwner},
		{ID: "toowner", Decision: waitingOwner, Reply: "This is for the owner to decide."},
	}
	r.Findings = []Finding{{Path: "x.go", Line: 3, Body: "New problem.", WaitingFor: waitingAuthor}}

	p := decide(s, r)

	require.Empty(t, p.Invalid)
	assert.Equal(t, []string{"fixed"}, p.Resolves)
	assert.Equal(t, []Reply{
		{ThreadID: "fixed", CommentID: 5, Body: "The test now reaches the code."},
		{ThreadID: "still", CommentID: 5, Body: reply("The assertion is still weaker than the requirement.", waitingAuthor)},
		{ThreadID: "toowner", CommentID: 7, Body: reply("This is for the owner to decide.", waitingOwner)},
	}, p.Replies)
	assert.Equal(t, r.Findings, p.Findings)
	assert.Equal(t, []OpenItem{
		{URL: "https://example.com/still", Path: "still.go", Line: 1, WaitingFor: waitingAuthor, Title: "Finding still"},
		{URL: "https://example.com/quiet", Path: "quiet.go", Line: 1, WaitingFor: waitingOwner, Title: "Finding quiet"},
		{URL: "https://example.com/toowner", Path: "toowner.go", Line: 1, WaitingFor: waitingOwner, Title: "Finding toowner"},
	}, p.Open)
}

func TestDecideResolvesWithoutAReply(t *testing.T) {
	r := validResult()
	r.Threads = []Decision{{ID: "a", Decision: decisionResolve}}
	p := decide(stateWith(thread("a", waitingAuthor, true)), r)
	require.Empty(t, p.Invalid)
	assert.Equal(t, []string{"a"}, p.Resolves)
	assert.Empty(t, p.Replies)
	assert.Empty(t, p.Open)
}

// A thread that waited for the owner, and that the author answered with "For the owner:", still waits for the owner.
// The review has nothing to add, so it leaves the reply empty, and that is no reason to reject its result.
func TestDecideKeepsAnAnsweredThreadWithTheOwnerWithoutAReply(t *testing.T) {
	r := validResult()
	r.Threads = []Decision{{ID: "a", Decision: waitingOwner}}
	s := stateWith(thread("a", waitingOwner, true))
	p := decide(s, r)
	require.Empty(t, p.Invalid)
	assert.Empty(t, p.Replies)
	assert.Empty(t, p.Resolves)
	assert.Equal(t, []OpenItem{{URL: "https://example.com/a", Path: "a.go", Line: 1, WaitingFor: waitingOwner,
		Title: "Finding a"}}, p.Open)
	assert.Equal(t, Outcome{statusSuccess, "Nothing left for the author; 1 for the owner"},
		outcome(r, p.Open, p.Invalid, ""))
}

func TestDecideRejectsInvalidResults(t *testing.T) {
	for name, c := range map[string]struct {
		state  State
		result func(*Result)
		want   string
	}{
		"unknown evidence":     {stateWith(), func(r *Result) { r.Evidence = "fine" }, "evidence"},
		"a thread is left out": {stateWith(thread("a", waitingAuthor, false)), func(*Result) {}, `thread "a"`},
		"an unknown thread": {stateWith(), func(r *Result) {
			r.Threads = []Decision{{ID: "b", Decision: decisionResolve}}
		}, `thread "b"`},
		"a thread twice": {stateWith(thread("a", waitingAuthor, false)), func(r *Result) {
			r.Threads = []Decision{{ID: "a", Decision: decisionResolve}, {ID: "a", Decision: decisionResolve}}
		}, `thread "a"`},
		"an unknown decision": {stateWith(thread("a", waitingAuthor, false)), func(r *Result) {
			r.Threads = []Decision{{ID: "a", Decision: "later"}}
		}, `thread "a"`},
		"no reply to an answer": {stateWith(thread("a", waitingAuthor, true)), func(r *Result) {
			r.Threads = []Decision{{ID: "a", Decision: waitingAuthor}}
		}, `thread "a"`},
		"no reply to a change of hands": {stateWith(thread("a", waitingAuthor, false)), func(r *Result) {
			r.Threads = []Decision{{ID: "a", Decision: waitingOwner}}
		}, `thread "a"`},
		"no reply to an answered change of hands to the author": {stateWith(thread("a", waitingOwner, true)),
			func(r *Result) {
				r.Threads = []Decision{{ID: "a", Decision: waitingAuthor}}
			}, `thread "a"`},
		"a finding without a path": {stateWith(), func(r *Result) {
			r.Findings = []Finding{{Line: 1, Body: "x", WaitingFor: waitingAuthor}}
		}, "finding 1"},
		"a finding without a body": {stateWith(), func(r *Result) {
			r.Findings = []Finding{{Path: "x.go", Line: 1, WaitingFor: waitingAuthor}}
		}, "finding 1"},
		"a finding for nobody": {stateWith(), func(r *Result) {
			r.Findings = []Finding{{Path: "x.go", Line: 1, Body: "x", WaitingFor: "everyone"}}
		}, "finding 1"},
		"a finding on a negative line": {stateWith(), func(r *Result) {
			r.Findings = []Finding{{Path: "x.go", Line: -1, Body: "x", WaitingFor: waitingAuthor}}
		}, "finding 1"},
		"an unknown verification": {stateWith(), func(r *Result) {
			r.Requirements = []Requirement{{Requirement: "ETCD-001", Tests: "t", Verified: "maybe"}}
		}, "ETCD-001"},
		"evidence that holds with a weak claim": {stateWith(), func(r *Result) {
			r.Requirements = []Requirement{{Requirement: "ETCD-002", Tests: "t", Verified: verifiedWeak, Note: "n"}}
		}, "ETCD-002"},
		"evidence that holds with a claim that does not": {stateWith(), func(r *Result) {
			r.Requirements = []Requirement{{Requirement: "ETCD-003", Tests: "t", Verified: verifiedNo, Note: "n"}}
		}, "ETCD-003"},
	} {
		t.Run(name, func(t *testing.T) {
			r := validResult()
			c.result(r)
			p := decide(c.state, r)
			assert.Contains(t, p.Invalid, c.want)
			assert.Empty(t, p.Replies, "nothing is written for an invalid result")
			assert.Empty(t, p.Resolves)
			assert.Empty(t, p.Findings)
		})
	}
}

// weakClaim is a claim of ETCD-002 that is verified weakly, and names the finding that holds the gap.
func weakClaim(finding string) []Requirement {
	return []Requirement{{Requirement: "ETCD-002", Tests: "t", Verified: verifiedWeak, Note: "n", Finding: finding}}
}

func TestDecideAcceptsGapsThatAreHeld(t *testing.T) {
	settled := stateWith(thread("open", waitingOwner, false))
	settled.Settled = []Thread{thread("accepted", waitingOwner, false)}
	keepOpen := []Decision{{ID: "open", Decision: waitingOwner}}

	for name, r := range map[string]*Result{
		// The owner settles a finding by resolving its thread, also when the claim stays weak. A later run still
		// calls the claim weak, and has nothing open: that is not a contradiction.
		"a weak claim that the owner settled": {Evidence: evidenceHasGaps, Headline: "x",
			Requirements: weakClaim("accepted"), Threads: []Decision{{ID: "open", Decision: decisionResolve}}},
		"a weak claim with an open thread": {Evidence: evidenceHasGaps, Headline: "x",
			Requirements: weakClaim("open"), Threads: keepOpen},
		"a weak claim with a new finding": {Evidence: evidenceHasGaps, Headline: "x",
			Requirements: weakClaim("new:1"), Threads: keepOpen,
			Findings: []Finding{{Path: "x.go", Line: 1, Body: "A gap.", WaitingFor: waitingOwner}}},
		"gaps with an open thread": {Evidence: evidenceHasGaps, Headline: "x", Threads: keepOpen},
		"gaps with a new finding": {Evidence: evidenceHasGaps, Headline: "x",
			Threads:  []Decision{{ID: "open", Decision: decisionResolve}},
			Findings: []Finding{{Path: "x.go", Line: 1, Body: "A gap.", WaitingFor: waitingAuthor}}},
	} {
		t.Run(name, func(t *testing.T) {
			assert.Empty(t, decide(settled, r).Invalid)
		})
	}
}

func TestDecideRefusesGapsThatNothingHolds(t *testing.T) {
	s := stateWith(thread("open", waitingAuthor, false))
	s.Settled = []Thread{thread("accepted", waitingOwner, false)}
	resolve := []Decision{{ID: "open", Decision: decisionResolve}}

	for name, c := range map[string]struct {
		result *Result
		want   string
	}{
		// An old decision of the owner does not cover a new gap that nobody reported.
		"gaps next to an old decision": {&Result{Evidence: evidenceHasGaps, Headline: "x", Threads: resolve}, "gaps"},
		"a weak claim without a finding": {&Result{Evidence: evidenceHasGaps, Headline: "x",
			Requirements: weakClaim(""), Threads: resolve}, "ETCD-002"},
		"a weak claim with an unknown finding": {&Result{Evidence: evidenceHasGaps, Headline: "x",
			Requirements: weakClaim("elsewhere"), Threads: resolve}, "ETCD-002"},
		"a weak claim with a finding that the review resolves": {&Result{Evidence: evidenceHasGaps, Headline: "x",
			Requirements: weakClaim("open"), Threads: resolve}, "ETCD-002"},
		"a weak claim with a new finding that does not exist": {&Result{Evidence: evidenceHasGaps, Headline: "x",
			Requirements: weakClaim("new:2"), Threads: resolve,
			Findings: []Finding{{Path: "x.go", Line: 1, Body: "A gap.", WaitingFor: waitingAuthor}}}, "ETCD-002"},
		"a claim that is verified, with a finding for the author": {&Result{Evidence: evidenceHasGaps, Headline: "x",
			Requirements: []Requirement{{Requirement: "ETCD-003", Tests: "t", Verified: verifiedYes, Finding: "open"}},
			Threads:      []Decision{{ID: "open", Decision: waitingAuthor}}}, "ETCD-003"},
		"a claim that is verified, with a finding that the review resolves": {&Result{Evidence: evidenceHolds,
			Headline: "x", Requirements: verifiedClaim("open"), Threads: resolve}, "ETCD-003"},
		"a claim that is verified, with a new finding": {&Result{Evidence: evidenceHasGaps, Headline: "x",
			Requirements: verifiedClaim("new:1"), Threads: resolve,
			Findings: []Finding{{Path: "x.go", Line: 1, Body: "A gap.", WaitingFor: waitingAuthor}}}, "ETCD-003"},
		"a claim that is verified, with an unknown finding": {&Result{Evidence: evidenceHolds, Headline: "x",
			Requirements: verifiedClaim("elsewhere"), Threads: resolve}, "ETCD-003"},
	} {
		t.Run(name, func(t *testing.T) {
			assert.Contains(t, decide(s, c.result).Invalid, c.want)
		})
	}
}

// verifiedClaim is a claim of ETCD-003 that is verified, and names a finding.
func verifiedClaim(finding string) []Requirement {
	return []Requirement{{Requirement: "ETCD-003", Tests: "t", Verified: verifiedYes, Finding: finding}}
}

// The owner settled a thread about a claim by accepting the claim as it is. A later run calls the claim verified,
// and names the thread whose decision makes it so. That is no contradiction, and no reason to reject the result: a
// settled decision of the owner must never fail the review, as it did on #336.
func TestDecideAcceptsAVerifiedClaimThatTheOwnerHolds(t *testing.T) {
	settled := stateWith()
	settled.Settled = []Thread{thread("accepted", waitingOwner, false)}

	for name, c := range map[string]struct {
		state  State
		result *Result
	}{
		"a verified claim with a thread that the owner settled": {settled, &Result{Evidence: evidenceHolds,
			Headline: "x", Requirements: verifiedClaim("accepted"), Threads: []Decision{}}},
		"a verified claim with a thread that waits for the owner": {stateWith(thread("open", waitingOwner, false)),
			&Result{Evidence: evidenceHolds, Headline: "x", Requirements: verifiedClaim("open"),
				Threads: []Decision{{ID: "open", Decision: waitingOwner}}}},
	} {
		t.Run(name, func(t *testing.T) {
			r := c.result
			p := decide(c.state, r)
			require.Empty(t, p.Invalid)
			assert.Equal(t, statusSuccess, outcome(r, p.Open, p.Invalid, "").State)
		})
	}
}

func TestDecideKeepsEveryOpenThreadOpenForAnInvalidResult(t *testing.T) {
	r := validResult()
	r.Evidence = "fine"
	p := decide(stateWith(thread("a", waitingOwner, false)), r)
	require.NotEmpty(t, p.Invalid)
	assert.Equal(t, []OpenItem{{URL: "https://example.com/a", Path: "a.go", Line: 1, WaitingFor: waitingOwner,
		Title: "Finding a"}}, p.Open)
}

func TestOutcome(t *testing.T) {
	forAuthor := OpenItem{WaitingFor: waitingAuthor}
	forOwner := OpenItem{WaitingFor: waitingOwner}
	holds := validResult()
	doesNotHold := validResult()
	doesNotHold.Evidence = evidenceDoesNotHold

	for name, c := range map[string]struct {
		result  *Result
		open    []OpenItem
		invalid string
		skip    string
		state   string
		desc    string
	}{
		"nothing open":           {holds, nil, "", "", statusSuccess, "Nothing left for the author"},
		"only for the owner":     {holds, []OpenItem{forOwner, forOwner}, "", "", statusSuccess, "Nothing left for the author; 2 for the owner"},
		"for the author":         {holds, []OpenItem{forAuthor, forOwner}, "", "", statusFailure, "Waiting for the author: 1"},
		"evidence does not hold": {doesNotHold, nil, "", "", statusFailure, "Evidence does not hold"},
		"invalid result":         {holds, nil, "bad", "", statusFailure, "The result of the review is not valid"},
		"changes the review":     {nil, nil, "", skipChangesReview, statusSuccess, "Not reviewed: the pull request changes the review"},
		"no token":               {nil, nil, "", skipNoToken, statusFailure, "Not reviewed: the review has no token"},
		"no result":              {nil, nil, "", skipNoResult, statusFailure, "The review produced no result"},
	} {
		t.Run(name, func(t *testing.T) {
			o := outcome(c.result, c.open, c.invalid, c.skip)
			assert.Equal(t, c.state, o.State)
			assert.Equal(t, c.desc, o.Description)
		})
	}
}

func TestSummary(t *testing.T) {
	r := validResult()
	r.Headline = "Two claims are weak."
	r.Requirements = []Requirement{
		{Requirement: "ETCD-001", Tests: "api/v1alpha1/etcd_schema_test.go", Verified: verifiedYes},
		{Requirement: "ETCD-002", Tests: "a | b", Verified: verifiedWeak, Note: "only the default"},
	}
	r.Human = "No API change."
	open := []OpenItem{
		{URL: "https://example.com/1", Path: "a.go", Line: 3, WaitingFor: waitingAuthor, Title: "The test is weak.\nMore."},
		{URL: "https://example.com/2", Path: "b.go", Line: 0, WaitingFor: waitingOwner, Title: "Accept the claim?"},
	}
	o := outcome(r, open, "", "")

	s := summary(stateWith(), r, o, open, "", nil)

	assert.True(t, strings.HasPrefix(s, summaryMarker+"\n"+commitMarker(headSHA)+"\n"))
	assert.Contains(t, s, "## Review against the specification")
	assert.Contains(t, s, "`0123456`")
	assert.Contains(t, s, "**Verdict:** Waiting for the author: 1. Two claims are weak.")
	assert.Contains(t, s, "| ETCD-001 | api/v1alpha1/etcd_schema_test.go | Yes |")
	assert.Contains(t, s, `| ETCD-002 | a \| b | Weak: only the default |`)
	assert.Contains(t, s, "**Waiting for the author**\n\n- [a.go:3](https://example.com/1): The test is weak.")
	assert.NotContains(t, s, "More.")
	assert.Contains(t, s, "**Waiting for the owner**\n\n- [b.go](https://example.com/2): Accept the claim?")
	assert.Contains(t, s, "### What a human should look at\n\nNo API change.")
}

func TestSummaryWhenNothingIsOpen(t *testing.T) {
	r := validResult()
	s := summary(stateWith(), r, outcome(r, nil, "", ""), nil, "", nil)
	assert.Contains(t, s, "**Verdict:** Nothing left for the author. All good.")
	assert.Contains(t, s, "### Open threads\n\nNone.")
	assert.NotContains(t, s, "| Requirement |")
}

func TestSummaryOfAnInvalidResult(t *testing.T) {
	r := validResult()
	r.Evidence = "fine"
	s := summary(stateWith(), r, outcome(r, nil, "evidence is fine", ""), nil, "evidence is fine", nil)
	assert.Contains(t, s, "**Verdict:** The result of the review is not valid.")
	assert.Contains(t, s, "evidence is fine")
}

func TestSummaryOfASkippedReview(t *testing.T) {
	s := summary(stateWith(thread("a", waitingAuthor, false)), nil, outcome(nil, nil, "", skipNoResult), nil, "", nil)
	assert.Contains(t, s, "**Verdict:** The review produced no result.")
	assert.Contains(t, s, "Open threads were left as they are.")
}

func TestSummaryListsFindingsThatCouldNotBePosted(t *testing.T) {
	r := validResult()
	unplaced := []Finding{{Path: "gone.go", Line: 4, Body: "Lost finding.", WaitingFor: waitingAuthor}}
	o := outcome(r, []OpenItem{{WaitingFor: waitingAuthor}}, "", "")
	s := summary(stateWith(), r, o, nil, "", unplaced)
	assert.Contains(t, s, "### Findings that could not be posted on a line\n\n- gone.go:4 (for the author): Lost finding.")
}
