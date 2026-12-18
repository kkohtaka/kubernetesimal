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
	"bytes"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"time"
)

// DefaultKeySize is the size in bits of the RSA private keys that this package creates, unless it is told otherwise.
const DefaultKeySize = 4096

// Option changes how a certificate and its private key are created.
type Option func(*options)

type options struct {
	keySize  int
	validity time.Duration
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

// window returns when a certificate becomes valid and when it stops being valid: from the time of the clock, for the
// validity, or for ten years by default.
func (o *options) window() (time.Time, time.Time) {
	notBefore := o.now()
	if o.validity > 0 {
		return notBefore, notBefore.Add(o.validity)
	}
	return notBefore, notBefore.AddDate(10, 0, 0)
}

func newOptions(opts []Option) *options {
	o := &options{keySize: DefaultKeySize, now: time.Now}
	for _, opt := range opts {
		opt(o)
	}
	return o
}

// CreateCACertificateAndPrivateKey creates a pair of self-signed certificate and private key for certificate authority
// with the specified common name.
func CreateCACertificateAndPrivateKey(name string, opts ...Option) ([]byte, []byte, error) {
	o := newOptions(opts)
	notBefore, notAfter := o.window()
	ca := &x509.Certificate{
		SerialNumber: big.NewInt(2019),
		Subject: pkix.Name{
			CommonName: name,
		},
		Issuer: pkix.Name{
			CommonName: name,
		},
		NotBefore:             notBefore,
		NotAfter:              notAfter,
		IsCA:                  true,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth, x509.ExtKeyUsageServerAuth},
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		BasicConstraintsValid: true,
	}

	caPrivKey, err := rsa.GenerateKey(rand.Reader, o.keySize)
	if err != nil {
		return nil, nil, err
	}

	caBytes, err := x509.CreateCertificate(rand.Reader, ca, ca, &caPrivKey.PublicKey, caPrivKey)
	if err != nil {
		return nil, nil, err
	}

	caPEM := new(bytes.Buffer)
	if err := pem.Encode(caPEM, &pem.Block{
		Type:  "CERTIFICATE",
		Bytes: caBytes,
	}); err != nil {
		return nil, nil, err
	}

	caPrivKeyPEM := new(bytes.Buffer)
	if err := pem.Encode(caPrivKeyPEM, &pem.Block{
		Type:  "RSA PRIVATE KEY",
		Bytes: x509.MarshalPKCS1PrivateKey(caPrivKey),
	}); err != nil {
		return nil, nil, err
	}

	return caPEM.Bytes(), caPrivKeyPEM.Bytes(), nil
}

// CreateClientCertificateAndPrivateKey creates a pair of client certificate and private key signed by the specified CA.
func CreateClientCertificateAndPrivateKey(
	name string,
	caCert *x509.Certificate,
	caPrivKey *rsa.PrivateKey,
	opts ...Option,
) ([]byte, []byte, error) {
	o := newOptions(opts)
	notBefore, notAfter := o.window()
	cert := &x509.Certificate{
		SerialNumber: big.NewInt(2019),
		Subject: pkix.Name{
			CommonName: name,
		},
		Issuer: pkix.Name{
			CommonName: name,
		},
		NotBefore:             notBefore,
		NotAfter:              notAfter,
		IsCA:                  false,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		BasicConstraintsValid: true,
	}

	certPrivKey, err := rsa.GenerateKey(rand.Reader, o.keySize)
	if err != nil {
		return nil, nil, err
	}

	certBytes, err := x509.CreateCertificate(rand.Reader, cert, caCert, &certPrivKey.PublicKey, caPrivKey)
	if err != nil {
		return nil, nil, err
	}

	certPEM := new(bytes.Buffer)
	if err := pem.Encode(certPEM, &pem.Block{
		Type:  "CERTIFICATE",
		Bytes: certBytes,
	}); err != nil {
		return nil, nil, err
	}

	certPrivKeyPEM := new(bytes.Buffer)
	if err := pem.Encode(certPrivKeyPEM, &pem.Block{
		Type:  "RSA PRIVATE KEY",
		Bytes: x509.MarshalPKCS1PrivateKey(certPrivKey),
	}); err != nil {
		return nil, nil, err
	}

	return certPEM.Bytes(), certPrivKeyPEM.Bytes(), nil
}
