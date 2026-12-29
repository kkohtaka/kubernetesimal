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

// Package wait holds the loop with which the end-to-end tests wait for a state: look, stop when the state is reached,
// log the state now and then, fail with the last state seen at the time limit, and look again after a while.
package wait

import "time"

// TB is the part of testing.TB that Poll uses.
type TB interface {
	Helper()
	Logf(format string, args ...any)
	Fatalf(format string, args ...any)
}

// Poll describes a wait: what it waits for, how long it may take, and how often it looks.
type Poll struct {
	// What is waited for, as in "waiting for the Etcd object x to settle".
	What string
	// Within is the time limit of the wait.
	Within time.Duration
	// Every is how long the wait sleeps between two looks.
	Every time.Duration
	// Since is when the time limit starts. The zero value means when Until is called.
	Since time.Time
}

// Until calls check until it reports that it is done, sleeping p.Every between two calls. check also describes the
// state that it saw. Until logs that state when check is first not done and then once a minute, and fails t with the
// last state when check is not done after p.Within. check runs in the goroutine of the caller, so it may fail t too.
func (p Poll) Until(t TB, check func() (done bool, state string)) {
	t.Helper()
	since := p.Since
	if since.IsZero() {
		since = time.Now()
	}
	deadline := since.Add(p.Within)
	var report time.Time
	for {
		done, state := check()
		if done {
			return
		}
		if time.Since(report) >= time.Minute {
			report = time.Now()
			t.Logf("waiting for %s: %s", p.What, state)
		}
		if time.Now().After(deadline) {
			t.Fatalf("gave up waiting for %s after %v; last seen: %s", p.What, p.Within, state)
		}
		time.Sleep(p.Every)
	}
}
