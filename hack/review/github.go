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
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

// client talks to the REST and GraphQL APIs of GitHub with the token of the job.
type client struct {
	api     string
	graphql string
	token   string
	http    *http.Client
}

type apiError struct {
	Method string
	Path   string
	Status int
	Body   string
}

func (e *apiError) Error() string {
	return fmt.Sprintf("%s %s: %d %s", e.Method, e.Path, e.Status, e.Body)
}

// The endpoints of GitHub. Tests point them at a fake.
var (
	apiURL     = "https://api.github.com"
	graphqlURL = "https://api.github.com/graphql"
)

func newClient() (*client, error) {
	token := os.Getenv("GH_TOKEN")
	if token == "" {
		return nil, errors.New("GH_TOKEN is not set")
	}
	return &client{api: apiURL, graphql: graphqlURL, token: token, http: &http.Client{Timeout: 30 * time.Second}}, nil
}

func (c *client) send(method, url string, body, out any) error {
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(data)
	}
	// The host is apiURL or graphqlURL, which are fixed. Only the path varies, built from the repository and the
	// number of the pull request, which parseFlags checks.
	req, err := http.NewRequest(method, url, reader) //nolint:gosec // G704: the host is fixed, see above.
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req) //nolint:gosec // G704: the host is fixed, see NewRequest above.
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if resp.StatusCode >= 300 {
		return &apiError{Method: method, Path: strings.TrimPrefix(url, c.api), Status: resp.StatusCode,
			Body: strings.TrimSpace(string(data))}
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(data, out)
}

func (c *client) rest(method, path string, body, out any) error {
	return c.send(method, c.api+path, body, out)
}

func (c *client) query(query string, variables map[string]any, out any) error {
	var resp struct {
		Data   json.RawMessage `json:"data"`
		Errors []struct {
			Message string `json:"message"`
		} `json:"errors"`
	}
	if err := c.send(http.MethodPost, c.graphql, map[string]any{"query": query, "variables": variables}, &resp); err != nil {
		return err
	}
	if len(resp.Errors) > 0 {
		var messages []string
		for _, e := range resp.Errors {
			messages = append(messages, e.Message)
		}
		return fmt.Errorf("GraphQL: %s", strings.Join(messages, "; "))
	}
	return json.Unmarshal(resp.Data, out)
}

const threadsQuery = `query($owner: String!, $name: String!, $number: Int!, $after: String) {
  repository(owner: $owner, name: $name) {
    pullRequest(number: $number) {
      reviewThreads(first: 100, after: $after) {
        pageInfo { hasNextPage endCursor }
        nodes {
          id isResolved resolvedBy { login } path line originalLine
          comments(first: 100) { pageInfo { hasNextPage } nodes { databaseId url body author { login } } }
        }
      }
    }
  }
}`

func (c *client) reviewThreads(owner, name string, number int) ([]rawThread, error) {
	var threads []rawThread
	var after any
	for {
		var data struct {
			Repository struct {
				PullRequest struct {
					ReviewThreads struct {
						PageInfo struct {
							HasNextPage bool   `json:"hasNextPage"`
							EndCursor   string `json:"endCursor"`
						} `json:"pageInfo"`
						Nodes []struct {
							ID         string `json:"id"`
							IsResolved bool   `json:"isResolved"`
							ResolvedBy *struct {
								Login string `json:"login"`
							} `json:"resolvedBy"`
							Path         string `json:"path"`
							Line         *int   `json:"line"`
							OriginalLine *int   `json:"originalLine"`
							Comments     struct {
								PageInfo struct {
									HasNextPage bool `json:"hasNextPage"`
								} `json:"pageInfo"`
								Nodes []struct {
									DatabaseID int64  `json:"databaseId"`
									URL        string `json:"url"`
									Body       string `json:"body"`
									Author     *struct {
										Login string `json:"login"`
									} `json:"author"`
								} `json:"nodes"`
							} `json:"comments"`
						} `json:"nodes"`
					} `json:"reviewThreads"`
				} `json:"pullRequest"`
			} `json:"repository"`
		}
		vars := map[string]any{"owner": owner, "name": name, "number": number, "after": after}
		if err := c.query(threadsQuery, vars, &data); err != nil {
			return nil, err
		}
		page := data.Repository.PullRequest.ReviewThreads
		for _, n := range page.Nodes {
			// The last comments decide who a thread waits for. Rather than guess without them, give up.
			if n.Comments.PageInfo.HasNextPage {
				return nil, fmt.Errorf("thread %q has more than 100 comments, which this tool does not read", n.ID)
			}
			t := rawThread{ID: n.ID, Resolved: n.IsResolved, Path: n.Path}
			if n.ResolvedBy != nil {
				t.ResolvedBy = n.ResolvedBy.Login
			}
			switch {
			case n.Line != nil:
				t.Line = *n.Line
			case n.OriginalLine != nil:
				t.Line = *n.OriginalLine
			}
			for _, cm := range n.Comments.Nodes {
				author := ""
				if cm.Author != nil {
					author = cm.Author.Login
				}
				t.Comments = append(t.Comments, rawComment{ID: cm.DatabaseID, Author: author, Body: cm.Body, URL: cm.URL})
			}
			threads = append(threads, t)
		}
		if !page.PageInfo.HasNextPage {
			return threads, nil
		}
		after = page.PageInfo.EndCursor
	}
}

func (c *client) issueComments(owner, name string, number int) ([]issueComment, error) {
	var all []issueComment
	for page := 1; ; page++ {
		var comments []struct {
			ID   int64  `json:"id"`
			Body string `json:"body"`
			User struct {
				Login string `json:"login"`
			} `json:"user"`
		}
		path := fmt.Sprintf("/repos/%s/%s/issues/%d/comments?per_page=100&page=%d", owner, name, number, page)
		if err := c.rest(http.MethodGet, path, nil, &comments); err != nil {
			return nil, err
		}
		if len(comments) == 0 {
			return all, nil
		}
		for _, cm := range comments {
			all = append(all, issueComment{ID: cm.ID, Author: cm.User.Login, Body: cm.Body})
		}
	}
}

func (c *client) reply(owner, name string, number int, commentID int64, body string) error {
	path := fmt.Sprintf("/repos/%s/%s/pulls/%d/comments/%d/replies", owner, name, number, commentID)
	return c.rest(http.MethodPost, path, map[string]any{"body": body}, nil)
}

func (c *client) resolve(threadID string) error {
	var out any
	return c.query(`mutation($threadId: ID!) { resolveReviewThread(input: {threadId: $threadId}) { thread { isResolved } } }`,
		map[string]any{"threadId": threadID}, &out)
}

func (c *client) reopen(threadID string) error {
	var out any
	return c.query(`mutation($threadId: ID!) { unresolveReviewThread(input: {threadId: $threadId}) { thread { isResolved } } }`,
		map[string]any{"threadId": threadID}, &out)
}

func findingBody(body, waitingFor string) string {
	return strings.TrimSpace(body) + "\n\n" + findingMarker + "\n" + waitingMarker(waitingFor)
}

// comment posts a finding on its line, or on its file when GitHub does not take the line, which happens for a line
// outside the diff. It reports false when GitHub takes neither.
func (c *client) comment(owner, name string, number int, head string, f Finding) (string, bool, error) {
	path := fmt.Sprintf("/repos/%s/%s/pulls/%d/comments", owner, name, number)
	var created struct {
		HTMLURL string `json:"html_url"`
	}
	unprocessable := func(err error) bool {
		var e *apiError
		return errors.As(err, &e) && e.Status == http.StatusUnprocessableEntity
	}
	if f.Line > 0 {
		err := c.rest(http.MethodPost, path, map[string]any{
			"body": findingBody(f.Body, f.WaitingFor), "commit_id": head, "path": f.Path, "line": f.Line, "side": "RIGHT",
		}, &created)
		if err == nil {
			return created.HTMLURL, true, nil
		}
		if !unprocessable(err) {
			return "", false, err
		}
	}
	body := f.Body
	if f.Line > 0 {
		body = fmt.Sprintf("Line %d: %s", f.Line, strings.TrimSpace(f.Body))
	}
	err := c.rest(http.MethodPost, path, map[string]any{
		"body": findingBody(body, f.WaitingFor), "commit_id": head, "path": f.Path, "subject_type": "file",
	}, &created)
	switch {
	case err == nil:
		return created.HTMLURL, true, nil
	case unprocessable(err):
		return "", false, nil
	default:
		return "", false, err
	}
}

func (c *client) upsertSummary(owner, name string, number int, id int64, body string) (string, error) {
	var out struct {
		HTMLURL string `json:"html_url"`
	}
	if id > 0 {
		path := fmt.Sprintf("/repos/%s/%s/issues/comments/%d", owner, name, id)
		err := c.rest(http.MethodPatch, path, map[string]any{"body": body}, &out)
		return out.HTMLURL, err
	}
	path := fmt.Sprintf("/repos/%s/%s/issues/%d/comments", owner, name, number)
	err := c.rest(http.MethodPost, path, map[string]any{"body": body}, &out)
	return out.HTMLURL, err
}

func (c *client) setStatus(owner, name, sha, state, description, targetURL string) error {
	if len(description) > 140 {
		description = description[:139] + "…"
	}
	body := map[string]any{"state": state, "context": statusContext, "description": description}
	if targetURL != "" {
		body["target_url"] = targetURL
	}
	return c.rest(http.MethodPost, fmt.Sprintf("/repos/%s/%s/statuses/%s", owner, name, sha), body, nil)
}
