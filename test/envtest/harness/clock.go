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

package harness

import (
	"sync"
	"time"

	"k8s.io/utils/clock"
)

// FakeClock is the clock that the operator is given. It runs as the real clock does, but a test may move it forward
// by any duration, so that the operator sees a time that the test decides, for example a day close to the end of the
// validity of a certificate. Every reading is the current time plus that duration.
type FakeClock struct {
	mu     sync.Mutex
	offset time.Duration
}

var _ clock.PassiveClock = (*FakeClock)(nil)

func newFakeClock() *FakeClock {
	return &FakeClock{}
}

// Now returns the current time plus the duration that the clock was moved by.
func (c *FakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return time.Now().Add(c.offset)
}

// Since returns the time elapsed since t on the clock.
func (c *FakeClock) Since(t time.Time) time.Duration {
	return c.Now().Sub(t)
}

// MoveTo moves the clock so that it reads t now, and runs on from there.
func (c *FakeClock) MoveTo(t time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.offset = time.Until(t)
}

// reset makes the clock read the current time again.
func (c *FakeClock) reset() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.offset = 0
}
