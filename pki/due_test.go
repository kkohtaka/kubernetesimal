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
	"net"
	"testing"
	"time"
)

func TestBackdateAndValidity(t *testing.T) {
	caCert, caKey := newTestCA(t)
	now := time.Date(2026, 12, 26, 9, 30, 0, 0, time.UTC)
	clock := func() time.Time { return now }

	for _, tc := range []struct {
		name                string
		opts                []Option
		wantFrom, wantUntil time.Time
	}{
		{name: "with a backdate and a validity", opts: []Option{WithBackdate(5 * time.Minute),
			WithValidity(365 * 24 * time.Hour)}, wantFrom: now.Add(-5 * time.Minute), wantUntil: now.Add(365 * 24 * time.Hour)},
		{name: "with a backdate and a short validity", opts: []Option{WithValidity(10 * time.Minute),
			WithBackdate(5 * time.Minute)}, wantFrom: now.Add(-5 * time.Minute), wantUntil: now.Add(10 * time.Minute)},
		{name: "with a backdate and the default validity", opts: []Option{WithBackdate(5 * time.Minute)},
			wantFrom: now.Add(-5 * time.Minute), wantUntil: now.AddDate(10, 0, 0)},
		{name: "with a backdate of zero", opts: []Option{WithBackdate(0), WithValidity(time.Hour)},
			wantFrom: now, wantUntil: now.Add(time.Hour)},
	} {
		t.Run("[ETCD-190] "+tc.name, func(t *testing.T) {
			opts := append([]Option{WithKeySize(testKeySize), WithClock(clock)}, tc.opts...)
			member := EtcdMember{Name: "m", Cluster: "c", Namespace: "n", Address: net.ParseIP("10.0.0.1")}
			memberCerts, err := IssueEtcdMemberCertificates(member, caCert, caKey, opts...)
			if err != nil {
				t.Fatal(err)
			}
			clientPEM, _, err := IssueClientCertificate("c", nil, caCert, caKey, opts...)
			if err != nil {
				t.Fatal(err)
			}
			for name, certPEM := range map[string][]byte{
				"client":  clientPEM,
				"serving": memberCerts.ServerCertificate,
				"peer":    memberCerts.PeerCertificate,
			} {
				cert := parseCertificate(t, certPEM)
				if !cert.NotBefore.Equal(tc.wantFrom) {
					t.Errorf("the %s certificate is valid from %v, want %v", name, cert.NotBefore, tc.wantFrom)
				}
				if !cert.NotAfter.Equal(tc.wantUntil) {
					t.Errorf("the %s certificate is valid until %v, want %v", name, cert.NotAfter, tc.wantUntil)
				}
			}
		})
	}
}

func TestIsDue(t *testing.T) {
	now := time.Date(2026, 12, 26, 9, 30, 0, 0, time.UTC)
	const validity = 30 * time.Hour
	for _, tc := range []struct {
		name     string
		notAfter time.Time
		want     bool
	}{
		{name: "just issued", notAfter: now.Add(validity), want: false},
		{name: "a third of the validity left", notAfter: now.Add(validity / 3), want: false},
		{name: "less than a third of the validity left", notAfter: now.Add(validity/3 - time.Second), want: true},
		{name: "expired", notAfter: now.Add(-time.Hour), want: true},
		{name: "valid for longer than the validity", notAfter: now.Add(validity + time.Second), want: true},
		{name: "valid for ten years", notAfter: now.AddDate(10, 0, 0), want: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cert := &x509.Certificate{NotAfter: tc.notAfter}
			if got := IsDue(cert, validity, now); got != tc.want {
				t.Errorf("IsDue of a certificate valid until %v at %v is %v, want %v", tc.notAfter, now, got, tc.want)
			}
		})
	}
}

func TestDueAt(t *testing.T) {
	notAfter := time.Date(2026, 12, 26, 9, 30, 0, 0, time.UTC)
	cert := &x509.Certificate{NotAfter: notAfter}
	if got, want := DueAt(cert, 30*time.Hour), notAfter.Add(-10*time.Hour); !got.Equal(want) {
		t.Errorf("DueAt is %v, want %v", got, want)
	}
	// The certificate is not due at the time that DueAt returns, and is due right after it.
	at := DueAt(cert, 30*time.Hour)
	if IsDue(cert, 30*time.Hour, at) {
		t.Error("the certificate is due at the time that DueAt returns")
	}
	if !IsDue(cert, 30*time.Hour, at.Add(time.Nanosecond)) {
		t.Error("the certificate is not due right after the time that DueAt returns")
	}
}

func TestIsDuePEM(t *testing.T) {
	caCert, caKey := newTestCA(t)
	now := time.Now()
	certPEM, _, err := IssueClientCertificate("c", nil, caCert, caKey, WithKeySize(testKeySize),
		WithValidity(time.Hour), WithClock(func() time.Time { return now }))
	if err != nil {
		t.Fatal(err)
	}
	if due, at := IsDuePEM(certPEM, time.Hour, now); due || !at.Equal(now.Truncate(time.Second).Add(40*time.Minute)) {
		t.Errorf("a certificate just issued is due %v at %v, want not due, due at %v", due, at,
			now.Truncate(time.Second).Add(40*time.Minute))
	}
	if due, at := IsDuePEM(certPEM, time.Hour, now.Add(41*time.Minute)); !due || !at.Equal(now.Add(41*time.Minute)) {
		t.Errorf("a certificate with less than a third of its validity left is due %v at %v, want due at once", due, at)
	}
	for name, data := range map[string][]byte{
		"empty":             nil,
		"not PEM":           []byte("not a certificate"),
		"not a certificate": []byte("-----BEGIN CERTIFICATE-----\nAAAA\n-----END CERTIFICATE-----\n"),
	} {
		if due, _ := IsDuePEM(data, time.Hour, now); !due {
			t.Errorf("a certificate that does not parse (%s) is not due", name)
		}
	}
}
