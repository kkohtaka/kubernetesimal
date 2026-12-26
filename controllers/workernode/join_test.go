/*
MIT License

Copyright (c) 2026 Kazumasa Kohtaka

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

package workernode

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"math/big"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kkohtaka/kubernetesimal/test/fakeimage"
)

// testJoin is the join of a node of the tests.
func testJoin(reset bool) *joinParameters {
	return &joinParameters{
		Endpoint:    "cluster-apiserver.default.svc:6443",
		TokenID:     "abcdef",
		TokenSecret: "0123456789abcdef",
		CACertHash:  "sha256:" + strings.Repeat("0a", 32),
		NodeName:    "pool-abc12-xyz34",
		Reset:       reset,
	}
}

// runJoin runs the script of the join on an image.
func runJoin(t *testing.T, image fakeimage.Image, join *joinParameters) *fakeimage.Result {
	t.Helper()
	script, err := renderJoin(join)
	if err != nil {
		t.Fatal(err)
	}
	result, err := image.Run(context.Background(), script)
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func TestJoinScript(t *testing.T) {
	wantJoin := []string{
		"join", "cluster-apiserver.default.svc:6443",
		"--token", "abcdef.0123456789abcdef",
		"--discovery-token-ca-cert-hash", "sha256:" + strings.Repeat("0a", 32),
		"--node-name", "pool-abc12-xyz34",
	}

	t.Run("[NP-081] [NP-084] [NP-080] the first attempt runs kubeadm join with the token, the hash of the authority, "+
		"and the name of the node", func(t *testing.T) {
		result := runJoin(t, fakeimage.Good(testVersion), testJoin(false))
		if result.ExitCode != 0 {
			t.Fatalf("the script exited with %d; stderr:\n%s", result.ExitCode, result.Stderr)
		}
		if len(result.Kubeadm) != 1 || !slices.Equal(result.Kubeadm[0], wantJoin) {
			t.Errorf("kubeadm ran with %q, want only %q", result.Kubeadm, wantJoin)
		}
	})

	t.Run("[NP-085] a later attempt runs kubeadm reset --force first", func(t *testing.T) {
		result := runJoin(t, fakeimage.Good(testVersion), testJoin(true))
		if result.ExitCode != 0 {
			t.Fatalf("the script exited with %d; stderr:\n%s", result.ExitCode, result.Stderr)
		}
		want := [][]string{{"reset", "--force"}, wantJoin}
		if len(result.Kubeadm) != 2 || !slices.Equal(result.Kubeadm[0], want[0]) ||
			!slices.Equal(result.Kubeadm[1], want[1]) {
			t.Errorf("kubeadm ran with %q, want %q", result.Kubeadm, want)
		}
	})

	t.Run("a failed join fails the script, and what it prints does not contain the secret of the token", func(t *testing.T) {
		image := fakeimage.Good(testVersion)
		image.JoinFailure = "couldn't validate the identity of the API Server"
		result := runJoin(t, image, testJoin(false))
		if result.ExitCode == 0 {
			t.Fatal("the script succeeded")
		}
		if strings.Contains(result.Stderr+result.Stdout, "0123456789abcdef") {
			t.Errorf("the output contains the secret of the token:\n%s%s", result.Stdout, result.Stderr)
		}
		if line := lastLine(result.Stderr); !strings.Contains(line, "couldn't validate the identity of the API Server") {
			t.Errorf("the last line of the standard error is %q", line)
		}
	})
}

func TestRedact(t *testing.T) {
	join := testJoin(false)
	for _, text := range []string{
		"token abcdef.0123456789abcdef is invalid",
		"secret 0123456789abcdef",
		"0123456789abcdef0123456789abcdef",
	} {
		if got := join.redact(text); strings.Contains(got, join.TokenSecret) {
			t.Errorf("redact(%q) = %q", text, got)
		}
	}
	if got := join.redact("nothing secret"); got != "nothing secret" {
		t.Errorf("redact changed a text without the secret into %q", got)
	}
}

func TestLastLine(t *testing.T) {
	for stderr, want := range map[string]string{
		"":                    "",
		"one":                 "one",
		"first\nlast\n":       "last",
		"first\nlast\n\n  \n": "last",
		"  padded line  \n":   "padded line",
		"first\r\nsecond\r\n": "second",
		// kubeadm ends every error with a hint, which says nothing of the error.
		"error execution phase preflight: none of the public keys are pinned\n" +
			"To see the stack trace of this error execute with --v=5 or higher\n": "error execution phase preflight: " +
			"none of the public keys are pinned",
	} {
		if got := lastLine(stderr); got != want {
			t.Errorf("lastLine(%q) = %q, want %q", stderr, got, want)
		}
	}
}

func TestJoinDelay(t *testing.T) {
	// [NP-085] at least 30 seconds and at most 5 minutes, doubling from one attempt to the next.
	want := []time.Duration{
		30 * time.Second, time.Minute, 2 * time.Minute, 4 * time.Minute, 5 * time.Minute, 5 * time.Minute,
	}
	for i, w := range want {
		if got := joinDelay(int32(i + 1)); got != w {
			t.Errorf("joinDelay(%d) = %v, want %v", i+1, got, w)
		}
	}
	for _, attempts := range []int32{0, 40, 1 << 30} {
		if got := joinDelay(attempts); got < 30*time.Second || got > 5*time.Minute {
			t.Errorf("joinDelay(%d) = %v", attempts, got)
		}
	}
}

func TestCACertHash(t *testing.T) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "kubernetes"},
		NotBefore:             time.Now(),
		NotAfter:              time.Now().Add(time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(cert.RawSubjectPublicKeyInfo)
	want := "sha256:" + hex.EncodeToString(sum[:])

	got, err := caCertHash(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
	if err != nil || got != want {
		t.Errorf("got %q and %v, want %q", got, err, want)
	}
	if _, err := caCertHash([]byte("not a certificate")); err == nil {
		t.Error("got no error for something that is not a certificate")
	}
}
