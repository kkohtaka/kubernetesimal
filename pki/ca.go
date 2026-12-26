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

package pki

import (
	"time"
)

// DefaultKeySize is the size in bits of the RSA private keys that this package creates, unless it is told otherwise.
const DefaultKeySize = 4096

// Option changes how a certificate and its private key are created.
type Option func(*options)

type options struct {
	keySize  int
	validity time.Duration
	backdate time.Duration
	now      func() time.Time
}

// WithValidity makes a certificate valid for a duration from the time it is created. A duration of zero or less means
// the default, ten years.
func WithValidity(d time.Duration) Option {
	return func(o *options) {
		if d > 0 {
			o.validity = d
		}
	}
}

// WithBackdate makes a certificate valid from a duration before the time it is created, so that a clock that is a
// little behind accepts it. The end of its validity stays the validity after the time it is created. A duration of
// zero or less means none.
func WithBackdate(d time.Duration) Option {
	return func(o *options) {
		if d > 0 {
			o.backdate = d
		}
	}
}

// WithClock makes a certificate valid from the time that now returns instead of the current time. A nil function means
// the current time.
func WithClock(now func() time.Time) Option {
	return func(o *options) {
		if now != nil {
			o.now = now
		}
	}
}

// WithKeySize makes the RSA private key have a size in bits. A size of zero means DefaultKeySize.
func WithKeySize(bits int) Option {
	return func(o *options) {
		if bits != 0 {
			o.keySize = bits
		}
	}
}

// window returns when a certificate becomes valid and when it stops being valid: from the backdate before the time of
// the clock, until the validity after that time, or ten years after it by default.
func (o *options) window() (time.Time, time.Time) {
	now := o.now()
	if o.validity > 0 {
		return now.Add(-o.backdate), now.Add(o.validity)
	}
	return now.Add(-o.backdate), now.AddDate(10, 0, 0)
}

func newOptions(opts []Option) *options {
	o := &options{keySize: DefaultKeySize, now: time.Now}
	for _, opt := range opts {
		opt(o)
	}
	return o
}
