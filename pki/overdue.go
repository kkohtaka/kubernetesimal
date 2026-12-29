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
	"time"
)

// maxGracePeriod is the longest grace period: one hour, longer than every wait of the operator between two attempts to
// replace a certificate.
const maxGracePeriod = time.Hour

// GracePeriod returns the grace period for a validity: one hour, or a twelfth of the validity when that is less.
func GracePeriod(validity time.Duration) time.Duration {
	return min(maxGracePeriod, validity/12)
}

// OverdueAt returns the time from which a certificate is overdue for a validity: when it has been due for the grace
// period because less than a third of the validity was left. A certificate that is due only because the end of its
// validity is more than the validity away is not overdue for that reason, so the time does not depend on it.
func OverdueAt(cert *x509.Certificate, validity time.Duration) time.Time {
	return DueAt(cert, validity).Add(GracePeriod(validity))
}

// IsOverdue reports whether a certificate is overdue for a validity at a time. It stays overdue after it has expired.
func IsOverdue(cert *x509.Certificate, validity time.Duration, now time.Time) bool {
	return !now.Before(OverdueAt(cert, validity))
}
