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

package controlplane

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/types"

	"github.com/kkohtaka/kubernetesimal/etcdclient"
)

// These unit tests claim CP-220 for what a check does with etcd: the values that it reads and how it sorts them, one
// request at a time, the pages and the pace, and the memory that it needs, which does not grow with the size of the
// database. The counts of a check in the status come with the condition and the status of the control plane.

const (
	testWriteKey = "20270101000000-0123456789abcdef"
	testOldKey   = "20261231000000-fedcba9876543210"
)

// fakeValues is an etcd cluster of values that are made on demand, so that a database of any size costs the test no
// memory. Value i of n has the key /registry/v/<i> with the width of n, the size size, and begins with prefix(i).
type fakeValues struct {
	n      int
	size   int
	prefix func(i int) string
	// extra are keys that are served before the others, with their values.
	extra map[string]string

	// requests are the pages that were asked for.
	requests []fakeRequest
	// inFlight is the number of requests that are being answered, and maxInFlight its maximum.
	inFlight, maxInFlight int
	// fail decides whether the request for a page fails.
	fail func(request int, from string, limit int64) error
}

type fakeRequest struct {
	from  string
	limit int64
	bytes int64
}

func (f *fakeValues) key(i int) string {
	return fmt.Sprintf("/registry/v/%0*d", len(fmt.Sprint(f.n)), i)
}

func (f *fakeValues) read(_ context.Context, prefix, from string, limit int64) (etcdclient.ValuesPage, error) {
	f.inFlight++
	defer func() { f.inFlight-- }()
	f.maxInFlight = max(f.maxInFlight, f.inFlight)
	if prefix != "/registry/" {
		return etcdclient.ValuesPage{}, fmt.Errorf("asked for the prefix %q", prefix)
	}
	if f.fail != nil {
		if err := f.fail(len(f.requests), from, limit); err != nil {
			f.requests = append(f.requests, fakeRequest{from: from, limit: limit})
			return etcdclient.ValuesPage{}, err
		}
	}
	var page etcdclient.ValuesPage
	add := func(key string, prefix string, size int) bool {
		if key < from || (from == "" && !strings.HasPrefix(key, "/registry/")) {
			return true
		}
		if int64(len(page.Values)) == limit {
			page.Next = page.Values[len(page.Values)-1].Key + "\x00"
			return false
		}
		page.Values = append(page.Values, etcdclient.Value{
			Key: key, Prefix: []byte(prefix[:min(len(prefix), etcdclient.ValuePrefixLength)]), Size: size,
		})
		page.Bytes += int64(len(key) + size)
		return true
	}
	// The extra keys sort before /registry/v/.
	for _, key := range sortedKeys(f.extra) {
		if !add(key, f.extra[key], len(f.extra[key])) {
			f.requests = append(f.requests, fakeRequest{from: from, limit: limit, bytes: page.Bytes})
			return page, nil
		}
	}
	// The keys of the values sort by their index, so the first one to serve is found without reading the others.
	for i := sort.Search(f.n, func(i int) bool { return f.key(i) >= from }); i < f.n; i++ {
		if !add(f.key(i), f.prefix(i), f.size) {
			break
		}
	}
	f.requests = append(f.requests, fakeRequest{from: from, limit: limit, bytes: page.Bytes})
	return page, nil
}

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}

// fakeSleep records the pauses of a check instead of taking them.
type fakeSleep struct {
	pauses []time.Duration
}

func (s *fakeSleep) sleep(ctx context.Context, d time.Duration) error {
	s.pauses = append(s.pauses, d)
	return ctx.Err()
}

func (s *fakeSleep) total() time.Duration {
	var total time.Duration
	for _, d := range s.pauses {
		total += d
	}
	return total
}

func written(key string) func(int) string {
	return func(int) string { return "k8s:enc:secretbox:v1:" + key + ":" + strings.Repeat("x", 80) }
}

func runTestCheck(t *testing.T, values *fakeValues, sleep *fakeSleep) checkResult {
	t.Helper()
	result, err := runCheck(context.Background(), values.read, sleep.sleep, testWriteKey)
	if err != nil {
		t.Fatalf("the check failed: %v", err)
	}
	return result
}

func TestCheckSortsTheValues(t *testing.T) {
	t.Run("[CP-220] a check that finds only values written with the write key passes", func(t *testing.T) {
		result := runTestCheck(t, &fakeValues{n: 25, size: 100, prefix: written(testWriteKey)}, &fakeSleep{})
		if !result.passed() || result.values[testWriteKey] != 25 || result.stale() != 0 {
			t.Errorf("the check found %v, want 25 values of the write key and a pass", result.values)
		}
	})
	t.Run("[CP-220] plain values and values of another key are counted by how they begin", func(t *testing.T) {
		values := &fakeValues{n: 30, size: 100, prefix: func(i int) string {
			switch i % 3 {
			case 0:
				return written(testWriteKey)(i)
			case 1:
				return written(testOldKey)(i)
			default:
				return "\x6b\x38\x73\x00plain protobuf"
			}
		}}
		result := runTestCheck(t, values, &fakeSleep{})
		if result.passed() {
			t.Error("a check with plain values and values of another key passed")
		}
		if result.values[testWriteKey] != 10 || result.values[testOldKey] != 10 || result.values[plainValues] != 10 ||
			result.stale() != 20 {
			t.Errorf("the check found %v, want 10 of each and 20 stale", result.values)
		}
	})
	t.Run("[CP-220] a value of another provider than secretbox is not written with a key", func(t *testing.T) {
		result := runTestCheck(t, &fakeValues{n: 3, size: 100, prefix: func(int) string {
			return "k8s:enc:aescbc:v1:" + testWriteKey + ":xxxx"
		}}, &fakeSleep{})
		if result.passed() || result.values[testWriteKey] != 0 {
			t.Errorf("the check found %v, want no value of the write key", result.values)
		}
	})
	t.Run("[CP-220] what the API server keeps that is no object is not a value", func(t *testing.T) {
		values := &fakeValues{n: 5, size: 100, prefix: written(testWriteKey), extra: map[string]string{
			"/registry/masterleases/192.0.2.1":            "plain",
			"/registry/peerserverleases/apiserver-abcdef": "plain",
			"/registry/ranges/serviceips":                 "plain",
			"/registry/ranges/servicenodeports":           "plain",
		}}
		result := runTestCheck(t, values, &fakeSleep{})
		if !result.passed() || result.values[plainValues] != 0 {
			t.Errorf("the check found %v, want only the values of the write key", result.values)
		}
	})
}

func TestCheckReadsInPagesAtItsPace(t *testing.T) {
	t.Run("[CP-220] the first page asks for ten keys, and the next ones stay near 4 MiB", func(t *testing.T) {
		values := &fakeValues{n: 20000, size: 1024, prefix: written(testWriteKey)}
		runTestCheck(t, values, &fakeSleep{})
		if values.requests[0].limit != 10 || values.requests[0].from != "" {
			t.Errorf("the first page was %+v, want 10 keys from the beginning", values.requests[0])
		}
		for i, request := range values.requests[1 : len(values.requests)-1] {
			if request.bytes < 3<<20 || request.bytes > 5<<20 {
				t.Errorf("page %d has %d bytes, not near 4 MiB", i+1, request.bytes)
			}
		}
	})
	t.Run("[CP-220] values of 1.5 MiB make pages of a few keys", func(t *testing.T) {
		values := &fakeValues{n: 50, size: 3 << 19, prefix: written(testWriteKey)}
		result := runTestCheck(t, values, &fakeSleep{})
		if result.values[testWriteKey] != 50 {
			t.Errorf("the check found %v, want 50 values", result.values)
		}
		for i, request := range values.requests[1:] {
			if request.bytes > 6<<20 {
				t.Errorf("page %d has %d bytes, more than 4 MiB and one value", i+1, request.bytes)
			}
		}
	})
}

func TestCheckAsksForAPageAgain(t *testing.T) {
	t.Run("[CP-220] a page that is too large is asked for again with half the keys", func(t *testing.T) {
		values := &fakeValues{n: 100, size: 100, prefix: written(testWriteKey)}
		values.fail = func(request int, _ string, _ int64) error {
			if request == 1 {
				return fmt.Errorf("the page: %w", etcdclient.ErrPageTooLarge)
			}
			return nil
		}
		sleep := &fakeSleep{}
		result := runTestCheck(t, values, sleep)
		if values.requests[2].from != values.requests[1].from || values.requests[2].limit*2 != values.requests[1].limit {
			t.Errorf("after a page that was too large, asked for %+v, then %+v", values.requests[1], values.requests[2])
		}
		if result.values[testWriteKey] != 100 {
			t.Errorf("the check found %v, want 100 values", result.values)
		}
	})
	t.Run("[CP-220] a page that fails is asked for again after ten seconds", func(t *testing.T) {
		values := &fakeValues{n: 100, size: 100, prefix: written(testWriteKey)}
		values.fail = func(request int, _ string, _ int64) error {
			if request == 1 || request == 2 {
				return errors.New("unavailable")
			}
			return nil
		}
		sleep := &fakeSleep{}
		result := runTestCheck(t, values, sleep)
		tens := 0
		for _, pause := range sleep.pauses {
			if pause == 10*time.Second {
				tens++
			}
		}
		if tens != 2 || values.requests[3].from != values.requests[1].from {
			t.Errorf("the pauses were %v and the requests %+v, want two of ten seconds and the same page again",
				sleep.pauses, values.requests)
		}
		if result.values[testWriteKey] != 100 {
			t.Errorf("the check found %v, want 100 values", result.values)
		}
	})
	t.Run("[CP-220] a check that is stopped reports nothing", func(t *testing.T) {
		values := &fakeValues{n: 100, size: 100, prefix: written(testWriteKey)}
		values.fail = func(int, string, int64) error { return errors.New("unavailable") }
		ctx, cancel := context.WithCancel(context.Background())
		stop := func(ctx context.Context, d time.Duration) error {
			cancel()
			return ctx.Err()
		}
		if _, err := runCheck(ctx, values.read, stop, testWriteKey); err == nil {
			t.Error("a check that was stopped reported a result")
		}
	})
}

func TestCheckKeepsItsPace(t *testing.T) {
	t.Run("[CP-220] it reads at most 4 MiB in a second, one request at a time", func(t *testing.T) {
		values := &fakeValues{n: 20000, size: 1024, prefix: written(testWriteKey)}
		sleep := &fakeSleep{}
		runTestCheck(t, values, sleep)
		var read int64
		for _, request := range values.requests {
			read += request.bytes
		}
		if want := time.Duration(float64(read) / (4 << 20) * float64(time.Second)); sleep.total() < want {
			t.Errorf("read %d bytes with pauses of %v, want at least %v", read, sleep.total(), want)
		}
		// Each page is paid for before the next one is asked for.
		if len(sleep.pauses) < len(values.requests)-1 {
			t.Errorf("%d pauses for %d pages", len(sleep.pauses), len(values.requests))
		}
		if values.maxInFlight != 1 {
			t.Errorf("%d requests were made at the same time", values.maxInFlight)
		}
	})
}

func TestCheckNeedsNoMoreMemoryForALargerDatabase(t *testing.T) {
	// 20 MiB and 2 GiB of values of 1.5 MiB, and of 1 KiB. What a check keeps is its counts, whatever the number of
	// values, and what it asks for at a time is a page of about 4 MiB.
	for _, size := range []int{3 << 19, 1 << 10} {
		for _, total := range []int{20 << 20, 2 << 30} {
			t.Run(fmt.Sprintf("[CP-220] %d bytes of values of %d bytes", total, size), func(t *testing.T) {
				values := &fakeValues{n: total / size, size: size, prefix: written(testWriteKey)}
				result := runTestCheck(t, values, &fakeSleep{})
				if len(result.values) != 1 {
					t.Errorf("the check keeps %d counts, want 1", len(result.values))
				}
				// The first page asks for ten keys, whatever their size (decision 130), and the next ones stay near
				// 4 MiB.
				if first := values.requests[0]; first.limit != checkFirstPageKeys {
					t.Errorf("the first page asked for %d keys", first.limit)
				}
				for i, request := range values.requests[1:] {
					if request.bytes > (4<<20)+int64(3<<19)+int64(size) {
						t.Errorf("page %d has %d bytes", i+1, request.bytes)
					}
				}
			})
		}
	}
}

// blockingCheck is the run of a check that goes on until its context is done, and tells when that happened.
type blockingCheck struct {
	begun, stopped chan struct{}
}

func newBlockingCheck() *blockingCheck {
	return &blockingCheck{begun: make(chan struct{}), stopped: make(chan struct{})}
}

func (b *blockingCheck) run(ctx context.Context) (checkResult, error) {
	close(b.begun)
	<-ctx.Done()
	close(b.stopped)
	return checkResult{}, ctx.Err()
}

// expectStopped waits a little for a check to be stopped.
func (b *blockingCheck) expectStopped(t *testing.T, what string) {
	t.Helper()
	select {
	case <-b.stopped:
	case <-time.After(5 * time.Second):
		t.Errorf("%s was not stopped", what)
	}
}

// expectRunning checks that a check has begun and has not been stopped.
func (b *blockingCheck) expectRunning(t *testing.T, what string) {
	t.Helper()
	<-b.begun
	select {
	case <-b.stopped:
		t.Errorf("%s was stopped", what)
	case <-time.After(100 * time.Millisecond):
	}
}

func TestChecksEndWithWhatTheyWereBegunFor(t *testing.T) {
	key := types.NamespacedName{Namespace: "ns", Name: "first"}
	begunFor := checkOf{uid: "uid-1", etcd: "etcd", hash: "sha256:1"}
	now := time.Now()
	end := func() time.Time { return now }

	t.Run("a running check is stopped and dropped when it is forgotten", func(t *testing.T) {
		checks := &encryptionChecks{}
		running := newBlockingCheck()
		if !checks.start(key, begunFor, now, running.run, end) {
			t.Fatal("no check was begun")
		}
		<-running.begun
		checks.forget(key)
		running.expectStopped(t, "the forgotten check")
		if checks.get(key) != nil {
			t.Error("the forgotten check is still remembered")
		}
	})
	t.Run("the check that runs is not begun again for the same object, etcd cluster, and configuration",
		func(t *testing.T) {
			checks := &encryptionChecks{}
			running := newBlockingCheck()
			checks.start(key, begunFor, now, running.run, end)
			if checks.start(key, begunFor, now, newBlockingCheck().run, end) {
				t.Error("a second check was begun")
			}
			running.expectRunning(t, "the running check")
			checks.forget(key)
		})
	for _, other := range []struct {
		name string
		of   checkOf
	}{
		{"another ControlPlane object of the same name", checkOf{uid: "uid-2", etcd: "etcd", hash: "sha256:1"}},
		{"another Etcd object", checkOf{uid: "uid-1", etcd: "other", hash: "sha256:1"}},
		{"another configuration", checkOf{uid: "uid-1", etcd: "etcd", hash: "sha256:2"}},
	} {
		t.Run("a running check is stopped and replaced by one for "+other.name, func(t *testing.T) {
			checks := &encryptionChecks{}
			running := newBlockingCheck()
			checks.start(key, begunFor, now, running.run, end)
			<-running.begun
			next := newBlockingCheck()
			if !checks.start(key, other.of, now, next.run, end) {
				t.Fatal("no check was begun for " + other.name)
			}
			running.expectStopped(t, "the check that was begun before")
			if check := checks.get(key); check == nil || check.checkOf != other.of {
				t.Errorf("the check is %+v, want one for %+v", check, other.of)
			}
			next.expectRunning(t, "the new check")
			checks.forget(key)
		})
	}
	t.Run("a running check is stopped when the ControlPlane object or its etcdRef is another", func(t *testing.T) {
		checks := &encryptionChecks{}
		running := newBlockingCheck()
		checks.start(key, begunFor, now, running.run, end)
		checks.forgetOther(key, begunFor.uid, begunFor.etcd)
		running.expectRunning(t, "the check of the same object and etcd cluster")
		checks.forgetOther(key, begunFor.uid, "other")
		running.expectStopped(t, "the check of another etcd cluster")

		checks.start(key, begunFor, now, newBlockingCheck().run, end)
		again := checks.get(key)
		if again == nil {
			t.Fatal("no check was begun again")
		}
		checks.forgetOther(key, "uid-2", begunFor.etcd)
		if checks.get(key) != nil {
			t.Error("the check of another ControlPlane object is still remembered")
		}
	})
}

func TestCheckReadsItsCertificateAgainAfterAFailedPage(t *testing.T) {
	first := &tls.Config{ServerName: "first", MinVersion: tls.VersionTLS12}
	second := &tls.Config{ServerName: "second", MinVersion: tls.VersionTLS12}

	// pages answers a page with the configuration that it was asked with, and fails the pages that fail says.
	type request struct {
		config *tls.Config
		from   string
	}
	newReader := func(fail func(request int) error, load func(ctx context.Context) (*tls.Config, error)) (
		valuesReader, *[]request,
	) {
		var requests []request
		values := func(_ context.Context, config *tls.Config, _, from string, _ int64) (etcdclient.ValuesPage, error) {
			requests = append(requests, request{config: config, from: from})
			if err := fail(len(requests) - 1); err != nil {
				return etcdclient.ValuesPage{}, err
			}
			return etcdclient.ValuesPage{}, nil
		}
		return reloadingReader(values, load, first), &requests
	}

	t.Run("[CP-220] after a page that failed, the next one is asked for with the certificate that is there then",
		func(t *testing.T) {
			loads := 0
			read, requests := newReader(func(request int) error {
				if request == 0 {
					return errors.New("the certificate expired")
				}
				return nil
			}, func(context.Context) (*tls.Config, error) {
				loads++
				return second, nil
			})
			ctx := context.Background()
			for range 3 {
				_, _ = read(ctx, checkPrefix, "", 10)
			}
			if got := *requests; got[0].config != first || got[1].config != second || got[2].config != second {
				t.Errorf("the pages were asked for with %v, %v, %v, want first, second, second",
					got[0].config.ServerName, got[1].config.ServerName, got[2].config.ServerName)
			}
			if loads != 1 {
				t.Errorf("the certificate was read %d times, want once, after the page that failed", loads)
			}
		})
	t.Run("[CP-220] a page that is too large does not read the certificate again", func(t *testing.T) {
		loads := 0
		read, requests := newReader(func(request int) error {
			if request == 0 {
				return fmt.Errorf("the page: %w", etcdclient.ErrPageTooLarge)
			}
			return nil
		}, func(context.Context) (*tls.Config, error) {
			loads++
			return second, nil
		})
		ctx := context.Background()
		_, _ = read(ctx, checkPrefix, "", 10)
		_, _ = read(ctx, checkPrefix, "", 5)
		if loads != 0 || (*requests)[1].config != first {
			t.Errorf("the certificate was read %d times, want none", loads)
		}
	})
	t.Run("[CP-220] a certificate that cannot be read fails the page, and is read again for the next one",
		func(t *testing.T) {
			loads := 0
			read, requests := newReader(func(request int) error {
				if request == 0 {
					return errors.New("the certificate expired")
				}
				return nil
			}, func(context.Context) (*tls.Config, error) {
				loads++
				if loads == 1 {
					return nil, errors.New("the Secret does not exist")
				}
				return second, nil
			})
			ctx := context.Background()
			_, _ = read(ctx, checkPrefix, "", 10)
			if _, err := read(ctx, checkPrefix, "", 10); err == nil {
				t.Error("a page was answered although the certificate could not be read")
			}
			if _, err := read(ctx, checkPrefix, "", 10); err != nil {
				t.Errorf("the page failed: %v", err)
			}
			if got := *requests; len(got) != 2 || got[1].config != second {
				t.Errorf("the requests were %+v, want two, the second with the certificate read again", got)
			}
		})
}
