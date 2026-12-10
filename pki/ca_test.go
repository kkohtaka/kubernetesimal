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
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"testing"
)

// keySizeOf returns the size in bits of an RSA private key in PEM.
func keySizeOf(t *testing.T, privateKeyPEM []byte) int {
	t.Helper()
	block, _ := pem.Decode(privateKeyPEM)
	if block == nil {
		t.Fatal("the private key is not in PEM")
	}
	key, err := x509.ParsePKCS1PrivateKey(block.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	return key.N.BitLen()
}

// parseCA returns the certificate and the private key of a certificate authority in PEM.
func parseCA(t *testing.T, certificatePEM, privateKeyPEM []byte) (*x509.Certificate, *rsa.PrivateKey) {
	t.Helper()
	block, _ := pem.Decode(certificatePEM)
	if block == nil {
		t.Fatal("the certificate is not in PEM")
	}
	certificate, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	block, _ = pem.Decode(privateKeyPEM)
	if block == nil {
		t.Fatal("the private key is not in PEM")
	}
	key, err := x509.ParsePKCS1PrivateKey(block.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	return certificate, key
}

func TestKeySize(t *testing.T) {
	for _, tc := range []struct {
		name string
		opts []Option
		want int
	}{
		{name: "by default", want: 4096},
		{name: "with a size of zero", opts: []Option{WithKeySize(0)}, want: 4096},
		{name: "with a size of 2048", opts: []Option{WithKeySize(2048)}, want: 2048},
	} {
		t.Run(tc.name, func(t *testing.T) {
			caPEM, caKeyPEM, err := CreateCACertificateAndPrivateKey("ca", tc.opts...)
			if err != nil {
				t.Fatal(err)
			}
			if got := keySizeOf(t, caKeyPEM); got != tc.want {
				t.Errorf("the key of the certificate authority has %d bits, want %d", got, tc.want)
			}

			caCert, caKey := parseCA(t, caPEM, caKeyPEM)
			_, keyPEM, err := CreateClientCertificateAndPrivateKey("client", caCert, caKey, tc.opts...)
			if err != nil {
				t.Fatal(err)
			}
			if got := keySizeOf(t, keyPEM); got != tc.want {
				t.Errorf("the key of the client certificate has %d bits, want %d", got, tc.want)
			}
		})
	}
}
