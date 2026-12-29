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
	"crypto/x509"
	"testing"
	"time"
)

func TestGracePeriod(t *testing.T) {
	for _, tc := range []struct {
		validity time.Duration
		want     time.Duration
	}{
		{validity: 10 * time.Minute, want: 10 * time.Minute / 12},
		{validity: time.Minute, want: 5 * time.Second},
		{validity: 12 * time.Hour, want: time.Hour},
		{validity: 11 * time.Hour, want: 55 * time.Minute},
		{validity: 365 * 24 * time.Hour, want: time.Hour},
	} {
		t.Run("[ETCD-217] "+tc.validity.String(), func(t *testing.T) {
			if got := GracePeriod(tc.validity); got != tc.want {
				t.Errorf("GracePeriod(%v) = %v, want %v", tc.validity, got, tc.want)
			}
		})
	}
}

func TestOverdue(t *testing.T) {
	end := time.Date(2027, 12, 29, 9, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name     string
		validity time.Duration
		// notAfter is the end of the validity of the certificate. It is end unless it is set.
		notAfter time.Time
		now      time.Time
		want     bool
	}{
		// With 365 days, a certificate is due 121 days and 16 hours before it expires, and overdue one hour later.
		{name: "365 days, long before due", validity: 365 * 24 * time.Hour, now: end.Add(-200 * 24 * time.Hour)},
		{name: "365 days, just before due", validity: 365 * 24 * time.Hour,
			now: end.Add(-(121*24 + 16) * time.Hour).Add(-time.Second)},
		{name: "365 days, just after due", validity: 365 * 24 * time.Hour,
			now: end.Add(-(121*24 + 16) * time.Hour).Add(time.Second)},
		{name: "365 days, just before overdue", validity: 365 * 24 * time.Hour,
			now: end.Add(-(121*24 + 15) * time.Hour).Add(-time.Second)},
		{name: "365 days, when overdue", validity: 365 * 24 * time.Hour,
			now: end.Add(-(121*24 + 15) * time.Hour), want: true},
		{name: "365 days, just after overdue", validity: 365 * 24 * time.Hour,
			now: end.Add(-(121*24 + 15) * time.Hour).Add(time.Second), want: true},
		{name: "365 days, just before expiry", validity: 365 * 24 * time.Hour, now: end.Add(-time.Second), want: true},
		{name: "365 days, after expiry", validity: 365 * 24 * time.Hour, now: end.Add(time.Hour), want: true},
		// With twelve hours, a certificate is due four hours before it expires, and overdue three hours before.
		{name: "12 hours, just after due", validity: 12 * time.Hour, now: end.Add(-4 * time.Hour).Add(time.Second)},
		{name: "12 hours, just before overdue", validity: 12 * time.Hour,
			now: end.Add(-3 * time.Hour).Add(-time.Second)},
		{name: "12 hours, just after overdue", validity: 12 * time.Hour,
			now: end.Add(-3 * time.Hour).Add(time.Second), want: true},
		{name: "12 hours, after expiry", validity: 12 * time.Hour, now: end.Add(time.Second), want: true},
		// With ten minutes, a certificate is due after 6 minutes 40 seconds, overdue after 7 minutes 30 seconds,
		// and expires after ten minutes.
		{name: "10 minutes, just after due", validity: 10 * time.Minute,
			now: end.Add(-10 * time.Minute).Add(6*time.Minute + 41*time.Second)},
		{name: "10 minutes, just before overdue", validity: 10 * time.Minute,
			now: end.Add(-10 * time.Minute).Add(7*time.Minute + 29*time.Second)},
		{name: "10 minutes, just after overdue", validity: 10 * time.Minute,
			now: end.Add(-10 * time.Minute).Add(7*time.Minute + 31*time.Second), want: true},
		{name: "10 minutes, after expiry", validity: 10 * time.Minute, now: end.Add(time.Minute), want: true},
		// A certificate that is due only because it is valid for longer than the validity is not overdue.
		{name: "ten years under 365 days, at once", validity: 365 * 24 * time.Hour,
			notAfter: end.AddDate(10, 0, 0), now: end},
		{name: "ten years under 10 minutes, at once", validity: 10 * time.Minute,
			notAfter: end.AddDate(10, 0, 0), now: end},
	} {
		t.Run("[ETCD-217] "+tc.name, func(t *testing.T) {
			notAfter := tc.notAfter
			if notAfter.IsZero() {
				notAfter = end
			}
			cert := &x509.Certificate{NotAfter: notAfter}
			if got := IsOverdue(cert, tc.validity, tc.now); got != tc.want {
				t.Errorf("IsOverdue(%v, %v, %v) = %v, want %v", notAfter, tc.validity, tc.now, got, tc.want)
			}
			overdueAt := OverdueAt(cert, tc.validity)
			if got := !tc.now.Before(overdueAt); got != tc.want {
				t.Errorf("OverdueAt(%v, %v) = %v, which says %v at %v, want %v", notAfter, tc.validity, overdueAt,
					got, tc.now, tc.want)
			}
			if !overdueAt.After(DueAt(cert, tc.validity)) {
				t.Errorf("OverdueAt(%v, %v) = %v is not after DueAt %v", notAfter, tc.validity, overdueAt,
					DueAt(cert, tc.validity))
			}
		})
	}
}
