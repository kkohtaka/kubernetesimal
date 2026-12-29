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

package wait

import (
	"fmt"
	"runtime"
	"testing"
	"time"
)

// recorder is a TB that records what is logged, and ends its goroutine at Fatalf as testing.T does.
type recorder struct{ logs, fatal []string }

func (r *recorder) Helper() {}

func (r *recorder) Logf(format string, args ...any) {
	r.logs = append(r.logs, fmt.Sprintf(format, args...))
}

func (r *recorder) Fatalf(format string, args ...any) {
	r.fatal = append(r.fatal, fmt.Sprintf(format, args...))
	runtime.Goexit()
}

// until calls p.Until with a check that is done at the call done, or never when done is 0, in a goroutine of its
// own, so that Fatalf can end it. It returns what was recorded and how many calls check got.
func until(p Poll, done int) (*recorder, int) {
	r, calls, finished := &recorder{}, 0, make(chan struct{})
	go func() {
		defer close(finished)
		p.Until(r, func() (bool, string) {
			calls++
			return calls == done, fmt.Sprintf("call %d", calls)
		})
	}()
	<-finished
	return r, calls
}

func TestUntil(t *testing.T) {
	// It looks until check is done, and logs the state at the first look, and not again within a minute.
	r, calls := until(Poll{What: "three calls", Within: time.Minute, Every: time.Millisecond}, 3)
	if want := "[waiting for three calls: call 1] [] 3"; fmt.Sprint(r.logs, r.fatal, calls) != want {
		t.Errorf("got %v %v %d, want %s", r.logs, r.fatal, calls, want)
	}

	// It looks until the time limit, and fails with the last state.
	r, calls = until(Poll{What: "nothing", Within: 20 * time.Millisecond, Every: 5 * time.Millisecond}, 0)
	if want := fmt.Sprintf("[gave up waiting for nothing after 20ms; last seen: call %d]", calls); calls < 2 ||
		fmt.Sprint(r.fatal) != want {
		t.Errorf("got %v after %d calls, want %s after more than one call", r.fatal, calls, want)
	}

	// The time limit starts at Since.
	r, calls = until(Poll{What: "nothing", Within: time.Minute, Every: time.Millisecond,
		Since: time.Now().Add(-time.Hour)}, 0)
	if want := "[gave up waiting for nothing after 1m0s; last seen: call 1] 1"; fmt.Sprint(r.fatal, calls) != want {
		t.Errorf("got %v %d, want %s", r.fatal, calls, want)
	}
}
