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
	"encoding/pem"
	"time"
)

const (
	// DefaultEtcdCertificateValidity is the validity of the leaf certificates of the etcd layer, unless the operator
	// is told otherwise (ETCD-190).
	DefaultEtcdCertificateValidity = 365 * 24 * time.Hour
	// EtcdCertificateBackdate is how long before it is issued a leaf certificate of the etcd layer becomes valid
	// (ETCD-190).
	EtcdCertificateBackdate = 5 * time.Minute
)

// IsDue reports whether a certificate is due for a validity at a time: less than a third of the validity is left until
// the end of its validity, or the end of its validity is more than the validity after the time.
func IsDue(cert *x509.Certificate, validity time.Duration, now time.Time) bool {
	left := cert.NotAfter.Sub(now)
	return left < validity/3 || left > validity
}

// DueAt returns the time after which a certificate that is not valid for longer than the validity is due.
func DueAt(cert *x509.Certificate, validity time.Duration) time.Time {
	return cert.NotAfter.Add(-validity / 3)
}

// IsDuePEM reports whether the first certificate in PEM is due for a validity at a time, as IsDue does, and the time
// after which it is due, which is the time itself when it is due already. Data that holds no certificate that parses
// is due, so that what holds it is repaired by the next replacement.
func IsDuePEM(data []byte, validity time.Duration, now time.Time) (bool, time.Time) {
	block, _ := pem.Decode(data)
	if block == nil || block.Type != "CERTIFICATE" {
		return true, now
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return true, now
	}
	if IsDue(cert, validity, now) {
		return true, now
	}
	return false, DueAt(cert, validity)
}
