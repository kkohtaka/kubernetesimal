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
	"fmt"
	"regexp"
	"strings"
)

// Markers in the comments that the review writes. They are HTML comments, so that GitHub does not show them. Only
// comments by the reviewer count, so that nobody else can pose as the review by writing a marker.
const (
	findingMarker = "<!-- review:finding -->"
	summaryMarker = "<!-- review:summary -->"
)

// Who a thread waits for, and what the reviewer decided about it.
const (
	waitingAuthor   = "author"
	waitingOwner    = "owner"
	decisionResolve = "resolve"
)

// The reviewer's judgment of the evidence as a whole.
const (
	evidenceHolds       = "holds"
	evidenceHasGaps     = "has_gaps"
	evidenceDoesNotHold = "does_not_hold"
)

// How well a test verifies the requirement that it claims.
const (
	verifiedYes  = "yes"
	verifiedWeak = "weak"
	verifiedNo   = "no"
)

// The commit status that says whether anything is left for the author.
const (
	statusContext = "Review result"
	statusSuccess = "success"
	statusFailure = "failure"
	statusPending = "pending"
	statusError   = "error"
)

// Why the review did not judge the pull request.
const (
	skipChangesReview = "changes-review"
	skipNoToken       = "no-token"
	skipNoResult      = "no-result"
)

var (
	waitingPattern = regexp.MustCompile(`<!-- review:waiting=(author|owner) -->`)
	commitPattern  = regexp.MustCompile(`<!-- review:commit=([0-9a-f]+) -->`)
	markerPattern  = regexp.MustCompile(`\s*<!-- review:[^>]*-->`)
)

func waitingMarker(waitingFor string) string {
	return "<!-- review:waiting=" + waitingFor + " -->"
}

func commitMarker(sha string) string {
	return "<!-- review:commit=" + sha + " -->"
}

// Comment is one comment of a thread, as the reviewer is shown it.
type Comment struct {
	Author string `json:"author"`
	Body   string `json:"body"`
}

// Thread is an open thread that the review started.
type Thread struct {
	ID         string    `json:"id"`
	Path       string    `json:"path"`
	Line       int       `json:"line"`
	URL        string    `json:"url"`
	WaitingFor string    `json:"waitingFor"`
	Answered   bool      `json:"answered"`
	Comments   []Comment `json:"comments"`
	// Reopen says that someone other than the review or the owner resolved the thread. The review reopens it.
	Reopen bool `json:"reopen"`

	FirstCommentID int64 `json:"firstCommentId"`
}

// State is what the review finds on the pull request before it runs. Settled are the threads of the review that
// the owner of the repository resolved: the owner's decisions.
type State struct {
	Head             string   `json:"head"`
	LastReviewed     string   `json:"lastReviewed"`
	Threads          []Thread `json:"threads"`
	Settled          []Thread `json:"settled"`
	SummaryCommentID int64    `json:"summaryCommentId"`
}

// Requirement is one row of the table of claimed requirements. A claim that is not verified names the finding that
// holds the gap: the id of an open or settled thread, or "new:N" for the Nth new finding.
type Requirement struct {
	Requirement string `json:"requirement"`
	Tests       string `json:"tests"`
	Verified    string `json:"verified"`
	Note        string `json:"note"`
	Finding     string `json:"finding"`
}

// Decision is what the reviewer decided about an open thread.
type Decision struct {
	ID       string `json:"id"`
	Decision string `json:"decision"`
	Reply    string `json:"reply"`
}

// Finding is a new finding of the reviewer. Line zero means the file as a whole.
type Finding struct {
	Path       string `json:"path"`
	Line       int    `json:"line"`
	Body       string `json:"body"`
	WaitingFor string `json:"waitingFor"`
}

// Result is what the reviewer returns.
type Result struct {
	Evidence     string        `json:"evidence"`
	Headline     string        `json:"headline"`
	Requirements []Requirement `json:"requirements"`
	Threads      []Decision    `json:"threads"`
	Findings     []Finding     `json:"findings"`
	Human        string        `json:"human"`
}

// Reply is a comment to add to a thread.
type Reply struct {
	ThreadID  string
	CommentID int64
	Body      string
}

// OpenItem is a finding that stays open after the review.
type OpenItem struct {
	URL        string
	Path       string
	Line       int
	WaitingFor string
	Title      string
}

// Plan is what the tool writes for a result.
type Plan struct {
	Replies  []Reply
	Resolves []string
	Findings []Finding
	Open     []OpenItem
	Invalid  string
}

// Outcome is the commit status that the review sets.
type Outcome struct {
	State       string
	Description string
}

type rawComment struct {
	ID     int64
	Author string
	Body   string
	URL    string
}

type rawThread struct {
	ID         string
	Resolved   bool
	ResolvedBy string
	Path       string
	Line       int
	Comments   []rawComment
}

type issueComment struct {
	ID     int64
	Author string
	Body   string
}

func sameLogin(a, b string) bool {
	return strings.TrimSuffix(a, "[bot]") == strings.TrimSuffix(b, "[bot]")
}

func stripMarkers(body string) string {
	return strings.TrimSpace(markerPattern.ReplaceAllString(body, ""))
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(s), "\n")
	return strings.TrimSpace(line)
}

// buildState keeps the open threads that the reviewer started, and finds out who each one waits for. A thread that
// the owner resolved is settled. A thread that anyone else but the review resolved counts as open.
func buildState(head, reviewer, owner string, raw []rawThread, summary *issueComment) State {
	s := State{Head: head, Threads: []Thread{}, Settled: []Thread{}}
	if summary != nil {
		s.SummaryCommentID = summary.ID
		if m := commitPattern.FindStringSubmatch(summary.Body); m != nil {
			s.LastReviewed = m[1]
		}
	}
	for _, r := range raw {
		if len(r.Comments) == 0 {
			continue
		}
		first := r.Comments[0]
		if !sameLogin(first.Author, reviewer) || !strings.Contains(first.Body, findingMarker) {
			continue
		}
		if r.Resolved && sameLogin(r.ResolvedBy, reviewer) {
			continue
		}
		t := Thread{ID: r.ID, Path: r.Path, Line: r.Line, URL: first.URL, WaitingFor: waitingAuthor,
			FirstCommentID: first.ID}
		last := -1
		for i, c := range r.Comments {
			author := c.Author
			if sameLogin(c.Author, reviewer) {
				author = "reviewer"
				last = i
				if m := waitingPattern.FindStringSubmatch(c.Body); m != nil {
					t.WaitingFor = m[1]
				}
			}
			t.Comments = append(t.Comments, Comment{Author: author, Body: stripMarkers(c.Body)})
		}
		t.Answered = last < len(r.Comments)-1
		switch {
		case r.Resolved && sameLogin(r.ResolvedBy, owner):
			s.Settled = append(s.Settled, t)
			continue
		case r.Resolved:
			t.Reopen = true
		}
		s.Threads = append(s.Threads, t)
	}
	return s
}

func openItem(t Thread, waitingFor string) OpenItem {
	title := ""
	if len(t.Comments) > 0 {
		title = t.Comments[0].Body
	}
	return OpenItem{URL: t.URL, Path: t.Path, Line: t.Line, WaitingFor: waitingFor, Title: title}
}

func allOpen(s State) []OpenItem {
	var open []OpenItem
	for _, t := range s.Threads {
		open = append(open, openItem(t, t.WaitingFor))
	}
	return open
}

// validate says what is wrong with a result, or nothing.
func validate(s State, r *Result) string {
	var problems []string
	switch r.Evidence {
	case evidenceHolds, evidenceHasGaps, evidenceDoesNotHold:
	default:
		problems = append(problems, fmt.Sprintf("evidence must be %s, %s, or %s, not %q",
			evidenceHolds, evidenceHasGaps, evidenceDoesNotHold, r.Evidence))
	}
	for _, req := range r.Requirements {
		switch req.Verified {
		case verifiedYes, verifiedWeak, verifiedNo:
		default:
			problems = append(problems, fmt.Sprintf("requirement %q: verified must be %s, %s, or %s, not %q",
				req.Requirement, verifiedYes, verifiedWeak, verifiedNo, req.Verified))
		}
	}
	problems = append(problems, validateThreads(s, r.Threads)...)
	problems = append(problems, validateFindings(r.Findings)...)
	problems = append(problems, validateGaps(s, r)...)
	return strings.Join(problems, "; ")
}

// validateGaps checks that every gap is held by something that can be settled: a claim that is not verified names
// an open thread, a thread that the owner settled, or a new finding, and evidence with gaps but no such claim keeps a
// finding open. A gap in the summary alone would pass unnoticed. A claim that is verified names no finding, or the
// thread of the owner that makes it verified: one that the owner settled by accepting the claim, or one that waits
// for the owner. It never names a finding that the author still has to fix, or one that does not exist.
func validateGaps(s State, r *Result) []string {
	var problems []string
	open := map[string]bool{}
	forOwner := map[string]bool{}
	for _, d := range r.Threads {
		if d.Decision == waitingAuthor || d.Decision == waitingOwner {
			open[d.ID] = true
		}
		if d.Decision == waitingOwner {
			forOwner[d.ID] = true
		}
	}
	settled := map[string]bool{}
	for _, t := range s.Settled {
		settled[t.ID] = true
	}
	weak := false
	for _, req := range r.Requirements {
		if req.Verified == verifiedYes {
			problems = append(problems, validateVerifiedClaim(req, settled, forOwner)...)
			continue
		}
		weak = true
		if r.Evidence == evidenceHolds {
			problems = append(problems, fmt.Sprintf("requirement %q is verified %q, so the evidence does not hold",
				req.Requirement, req.Verified))
		}
		var n int
		isNew := false
		if _, err := fmt.Sscanf(req.Finding, "new:%d", &n); err == nil {
			isNew = n >= 1 && n <= len(r.Findings) && req.Finding == fmt.Sprintf("new:%d", n)
		}
		if !open[req.Finding] && !settled[req.Finding] && !isNew {
			problems = append(problems, fmt.Sprintf(
				"requirement %q is verified %q, and names %q, which is no open thread, settled thread, or new finding",
				req.Requirement, req.Verified, req.Finding))
		}
	}
	if r.Evidence != evidenceHolds && !weak && len(open) == 0 && len(r.Findings) == 0 {
		problems = append(problems, "the evidence has gaps, but no finding stays open")
	}
	return problems
}

// validateVerifiedClaim checks that a claim that is verified names no finding, or a thread whose decision by the
// owner makes it verified.
func validateVerifiedClaim(req Requirement, settled, forOwner map[string]bool) []string {
	if req.Finding == "" || settled[req.Finding] || forOwner[req.Finding] {
		return nil
	}
	return []string{fmt.Sprintf(
		"requirement %q is verified, and names %q, which is no settled thread or thread for the owner",
		req.Requirement, req.Finding)}
}

// validateThreads checks that every open thread is settled once, and that a reply comes where one is due: when the
// thread changes hands, and after an answer to a thread that stays with the author. A thread that waited for the
// owner and still does needs no reply, even when someone answered it: the author's "For the owner:" leaves nothing
// for the review to add, and the review must not fail while the owner has not decided.
func validateThreads(s State, decisions []Decision) []string {
	var problems []string
	threads := map[string]Thread{}
	for _, t := range s.Threads {
		threads[t.ID] = t
	}
	seen := map[string]bool{}
	for _, d := range decisions {
		t, ok := threads[d.ID]
		switch {
		case !ok:
			problems = append(problems, fmt.Sprintf("thread %q is not open", d.ID))
			continue
		case seen[d.ID]:
			problems = append(problems, fmt.Sprintf("thread %q is settled twice", d.ID))
			continue
		}
		seen[d.ID] = true
		switch d.Decision {
		case decisionResolve:
		case waitingAuthor, waitingOwner:
			changesHands := d.Decision != t.WaitingFor
			if strings.TrimSpace(d.Reply) == "" && (changesHands || (t.Answered && d.Decision == waitingAuthor)) {
				problems = append(problems, fmt.Sprintf("thread %q needs a reply", d.ID))
			}
		default:
			problems = append(problems, fmt.Sprintf("thread %q: unknown decision %q", d.ID, d.Decision))
		}
	}
	for _, t := range s.Threads {
		if !seen[t.ID] {
			problems = append(problems, fmt.Sprintf("thread %q is not settled", t.ID))
		}
	}
	return problems
}

func validateFindings(findings []Finding) []string {
	var problems []string
	for i, f := range findings {
		switch {
		case strings.TrimSpace(f.Path) == "":
			problems = append(problems, fmt.Sprintf("finding %d has no path", i+1))
		case strings.TrimSpace(f.Body) == "":
			problems = append(problems, fmt.Sprintf("finding %d has no body", i+1))
		case f.Line < 0:
			problems = append(problems, fmt.Sprintf("finding %d has a negative line", i+1))
		case f.WaitingFor != waitingAuthor && f.WaitingFor != waitingOwner:
			problems = append(problems, fmt.Sprintf("finding %d waits for %q, not the author or the owner", i+1, f.WaitingFor))
		}
	}
	return problems
}

// decide turns a result into what has to be written. An invalid result writes nothing to the threads.
func decide(s State, r *Result) Plan {
	if invalid := validate(s, r); invalid != "" {
		return Plan{Invalid: invalid, Open: allOpen(s)}
	}
	decisions := map[string]Decision{}
	for _, d := range r.Threads {
		decisions[d.ID] = d
	}
	var p Plan
	for _, t := range s.Threads {
		d := decisions[t.ID]
		reply := strings.TrimSpace(d.Reply)
		if d.Decision == decisionResolve {
			if reply != "" {
				p.Replies = append(p.Replies, Reply{ThreadID: t.ID, CommentID: t.FirstCommentID, Body: reply})
			}
			p.Resolves = append(p.Resolves, t.ID)
			continue
		}
		if reply != "" {
			p.Replies = append(p.Replies, Reply{ThreadID: t.ID, CommentID: t.FirstCommentID,
				Body: reply + "\n\n" + waitingMarker(d.Decision)})
		}
		p.Open = append(p.Open, openItem(t, d.Decision))
	}
	p.Findings = r.Findings
	return p
}

// outcome decides the commit status. Findings for the owner do not fail it: the rule that conversations have to be
// resolved keeps the pull request from being merged until the owner has settled them.
func outcome(r *Result, open []OpenItem, invalid, skip string) Outcome {
	switch skip {
	case skipChangesReview:
		return Outcome{statusSuccess, "Not reviewed: the pull request changes the review"}
	case skipNoToken:
		return Outcome{statusFailure, "Not reviewed: the review has no token"}
	case skipNoResult:
		return Outcome{statusFailure, "The review produced no result"}
	}
	if invalid != "" {
		return Outcome{statusFailure, "The result of the review is not valid"}
	}
	var forAuthor, forOwner int
	for _, o := range open {
		if o.WaitingFor == waitingOwner {
			forOwner++
		} else {
			forAuthor++
		}
	}
	switch {
	case r.Evidence == evidenceDoesNotHold:
		return Outcome{statusFailure, "Evidence does not hold"}
	case forAuthor > 0:
		return Outcome{statusFailure, fmt.Sprintf("Waiting for the author: %d", forAuthor)}
	case forOwner > 0:
		return Outcome{statusSuccess, fmt.Sprintf("Nothing left for the author; %d for the owner", forOwner)}
	default:
		return Outcome{statusSuccess, "Nothing left for the author"}
	}
}

func cell(s string) string {
	return strings.ReplaceAll(strings.ReplaceAll(strings.TrimSpace(s), "|", `\|`), "\n", " ")
}

func location(path string, line int) string {
	if line > 0 {
		return fmt.Sprintf("%s:%d", path, line)
	}
	return path
}

// summary is the one comment of the review on the pull request. It names the commit that it judged.
func summary(s State, r *Result, o Outcome, open []OpenItem, invalid string, unplaced []Finding) string {
	var b strings.Builder
	short := s.Head
	if len(short) > 7 {
		short = short[:7]
	}
	fmt.Fprintf(&b, "%s\n%s\n\n## Review against the specification\n\nReviewed commit: `%s`.\n\n",
		summaryMarker, commitMarker(s.Head), short)

	verdict := "**Verdict:** " + o.Description + "."
	if r != nil && invalid == "" && strings.TrimSpace(r.Headline) != "" {
		verdict += " " + strings.TrimSpace(r.Headline)
	}
	b.WriteString(verdict + "\n")

	switch {
	case r == nil:
		if len(s.Threads) > 0 {
			b.WriteString("\nOpen threads were left as they are.\n")
		}
		return b.String()
	case invalid != "":
		fmt.Fprintf(&b, "\nNothing was posted or resolved, and open threads were left as they are: %s\n", invalid)
		return b.String()
	}

	if len(r.Requirements) > 0 {
		b.WriteString("\n| Requirement | Tests | Verified? |\n|---|---|---|\n")
		for _, req := range r.Requirements {
			verified := map[string]string{verifiedYes: "Yes", verifiedWeak: "Weak", verifiedNo: "No"}[req.Verified]
			if note := cell(req.Note); note != "" && req.Verified != verifiedYes {
				verified += ": " + note
			}
			fmt.Fprintf(&b, "| %s | %s | %s |\n", cell(req.Requirement), cell(req.Tests), verified)
		}
	}

	b.WriteString("\n### Open threads\n\n")
	if len(open) == 0 {
		b.WriteString("None.\n")
	}
	for _, group := range []struct{ waitingFor, title string }{
		{waitingAuthor, "Waiting for the author"},
		{waitingOwner, "Waiting for the owner"},
	} {
		var items []string
		for _, o := range open {
			if o.WaitingFor == group.waitingFor {
				items = append(items, fmt.Sprintf("- [%s](%s): %s", location(o.Path, o.Line), o.URL, firstLine(o.Title)))
			}
		}
		if len(items) > 0 {
			fmt.Fprintf(&b, "**%s**\n\n%s\n\n", group.title, strings.Join(items, "\n"))
		}
	}

	if len(unplaced) > 0 {
		b.WriteString("\n### Findings that could not be posted on a line\n\n")
		for _, f := range unplaced {
			fmt.Fprintf(&b, "- %s (for the %s): %s\n", location(f.Path, f.Line), f.WaitingFor, firstLine(f.Body))
		}
		b.WriteString("\nThey count as waiting for the author until a review posts them.\n")
	}

	human := strings.TrimSpace(r.Human)
	if human == "" {
		human = "Nothing."
	}
	fmt.Fprintf(&b, "\n### What a human should look at\n\n%s\n", human)
	return b.String()
}
