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
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const (
	// keptOperatorLogs is where a test keeps the log of each Pod of the operator that it may replace, relative to the
	// root of the repository. The main workflow uploads this directory when a shard fails, next to the log of the
	// operator that is left at the end (its steps "Keep the log of the operator" and "Upload the log of the operator"),
	// and hack/e2e/local.sh copies it into the directory that it keeps for a failed run.
	keptOperatorLogs = "e2e-operator-logs"
	// keptOperatorLogPrefix begins the name of every file that keepOperatorLog writes, so that none can be taken for a
	// file "operator-<pod>.log" that the workflow and hack/e2e/local.sh write for the Pods that are left.
	keptOperatorLogPrefix = "replaced-"
	// operatorLogStartTimeout bounds the wait for the log of a Pod to begin to stream, and the read of the log of
	// its previous container.
	operatorLogStartTimeout = 15 * time.Second
	// operatorLogFollowTimeout bounds how long the log of a Pod is followed in all, so that following it can never
	// hold a test up for long, whatever happens to the Pod.
	operatorLogFollowTimeout = 15 * time.Minute
)

// keptOperatorLogCount counts the logs that keepOperatorLog has begun to keep in this run of the tests, for the names of
// their files.
var keptOperatorLogCount atomic.Int32

// keptOperatorLogName returns the name of the file of the log of a Pod of the operator: when it began to be kept, its
// number in this run of the tests, the test, why it is kept, and the Pod, so that the files sort in the order in which
// they were kept, also over the groups of hack/e2e/shards, which each run in a process of their own.
func keptOperatorLogName(at time.Time, number int32, test, why, pod string) string {
	unsafe := regexp.MustCompile(`[^A-Za-z0-9._-]+`)
	clean := func(s string) string { return strings.Trim(unsafe.ReplaceAllString(s, "_"), "_") }
	return fmt.Sprintf("%s%s-%02d-%s-%s-%s.log", keptOperatorLogPrefix, at.UTC().Format("20060102T150405Z"), number,
		clean(test), clean(why), clean(pod))
}

// writeKeptLines copies the lines of a log from r to w, without the lines with secretSigns, as the step "Keep the log
// of the operator" of the main workflow does, and closes started once the first line has been copied. Each line is
// written at once, so that what was copied stays in the file even when the test binary is stopped by its deadline.
func writeKeptLines(w io.Writer, r io.Reader, started chan<- struct{}) error {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
	once := sync.Once{}
	for scanner.Scan() {
		once.Do(func() { close(started) })
		line := scanner.Text()
		if containsAny(line, secretSigns) {
			continue
		}
		if _, err := io.WriteString(w, line+"\n"); err != nil {
			return err
		}
	}
	return scanner.Err()
}

// followedLog is the log of one Pod of the operator that keepOperatorLog follows.
type followedLog struct {
	pod    string
	path   string
	cancel context.CancelFunc
	done   chan struct{}
	err    error
}

// keepOperatorLog keeps the log of every Pod of the operator, before something that may replace them: the log of the
// previous container of each, when there is one, and then the log of its container from the start, followed until
// the container ends or the function that it returns is called. That function waits at most wait for the logs to
// end, which they do when the Pods go away, and then stops following them. A log that does not end within wait is
// logged as a warning when warnIfNotEnded is true.
//
// Keeping the log never fails the test and never holds it up for longer than its bounds: whatever goes wrong is
// logged as a warning, and the test goes on.
func keepOperatorLog(t *testing.T, why string) (stop func(wait time.Duration, warnIfNotEnded bool)) {
	t.Helper()
	warn := func(format string, args ...any) {
		t.Helper()
		t.Logf("warning: the log of the operator is not kept in full %s: %s", why, fmt.Sprintf(format, args...))
	}
	dir := filepath.Join(repositoryRoot, keptOperatorLogs)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		warn("%v", err)
		return func(time.Duration, bool) {}
	}
	ctx, cancel := context.WithTimeout(context.Background(), operatorLogStartTimeout)
	pods, err := output(exec.CommandContext(ctx, "kubectl", "-n", operatorNamespace, "get", "pods",
		"-l", operatorSelector, "-o", "jsonpath={.items[*].metadata.name}"))
	cancel()
	if err != nil {
		warn("the Pods cannot be listed: %v: %s", err, strings.TrimSpace(pods))
		return func(time.Duration, bool) {}
	}

	var logs []*followedLog
	for _, pod := range strings.Fields(pods) {
		if l := followOperatorLog(t, dir, why, pod, warn); l != nil {
			logs = append(logs, l)
		}
	}
	return func(wait time.Duration, warnIfNotEnded bool) {
		t.Helper()
		deadline := time.After(wait)
		for _, l := range logs {
			select {
			case <-l.done:
			case <-deadline:
			}
			select {
			case <-l.done:
			default:
				if warnIfNotEnded {
					warn("the log of the Pod %s did not end within %s, so it is kept only until now", l.pod, wait)
				}
				l.cancel()
				<-l.done
			}
			if l.err != nil {
				warn("the log of the Pod %s cannot be read to its end: %v", l.pod, l.err)
			}
			t.Logf("the log of the operator Pod %s %s is kept in %s", l.pod, why, l.path)
		}
	}
}

// followOperatorLog writes the log of the previous container of a Pod of the operator into a file of its own in dir,
// and starts to follow the log of its current container into the same file. It returns nil when it cannot.
func followOperatorLog(t *testing.T, dir, why, pod string, warn func(string, ...any)) *followedLog {
	t.Helper()
	path := filepath.Join(dir, keptOperatorLogName(time.Now(), keptOperatorLogCount.Add(1), t.Name(), why, pod))
	file, err := os.Create(path)
	if err != nil {
		warn("%v", err)
		return nil
	}

	// The log of a previous container exists only after a restart, so an error here means nothing.
	ctx, cancel := context.WithTimeout(context.Background(), operatorLogStartTimeout)
	previous := exec.CommandContext(ctx, "kubectl", "-n", operatorNamespace, "logs", pod, "--all-containers",
		"--timestamps", "--previous")
	if out, err := previous.Output(); err == nil {
		_ = writeKeptLines(file, strings.NewReader(string(out)), make(chan struct{}))
	}
	cancel()

	ctx, cancel = context.WithTimeout(context.Background(), operatorLogFollowTimeout)
	follow := exec.CommandContext(ctx, "kubectl", "-n", operatorNamespace, "logs", pod, "--all-containers",
		"--timestamps", "--tail=-1", "--follow")
	var stderr bytes.Buffer
	follow.Stderr = &stderr
	stdout, err := follow.StdoutPipe()
	if err == nil {
		err = follow.Start()
	}
	if err != nil {
		cancel()
		_ = file.Close()
		warn("the log of the Pod %s cannot be followed: %v", pod, err)
		return nil
	}
	l := &followedLog{pod: pod, path: path, cancel: cancel, done: make(chan struct{})}
	started := make(chan struct{})
	go func() {
		defer close(l.done)
		defer func() { _ = file.Close() }()
		defer cancel()
		copyErr := writeKeptLines(file, stdout, started)
		waitErr := follow.Wait()
		switch {
		case errors.Is(ctx.Err(), context.Canceled):
			// The caller stopped following the log, and has said so if it should not have.
		case errors.Is(ctx.Err(), context.DeadlineExceeded):
			l.err = fmt.Errorf("it was followed for %s, the most it may be", operatorLogFollowTimeout)
		case waitErr != nil:
			l.err = fmt.Errorf("%w: %s", waitErr, strings.TrimSpace(stderr.String()))
		default:
			l.err = copyErr
		}
	}()
	// The log is read from its start whenever kubectl begins to read it, as long as the Pod is there, so this wait
	// only makes it likely that the Pod is still there when kubectl looks for it.
	select {
	case <-started:
	case <-l.done:
	case <-time.After(operatorLogStartTimeout):
		warn("the log of the Pod %s did not begin to stream within %s", pod, operatorLogStartTimeout)
	}
	return l
}
