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
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
)

// serialNumberLimit is the exclusive upper bound of the random serial numbers: they have up to 128 bits.
var serialNumberLimit = new(big.Int).Lsh(big.NewInt(1), 128)

// newSerialNumber returns a random positive serial number of up to 128 bits.
func newSerialNumber() (*big.Int, error) {
	for {
		n, err := rand.Int(rand.Reader, serialNumberLimit)
		if err != nil {
			return nil, fmt.Errorf("unable to generate a serial number: %w", err)
		}
		if n.Sign() > 0 {
			return n, nil
		}
	}
}

// CreateCertificateAuthority creates a self-signed certificate authority with the common name, and its private key.
// Unlike CreateCACertificateAndPrivateKey, it gives the certificate a random serial number. The certificate and the
// key are returned in PEM.
func CreateCertificateAuthority(commonName string, opts ...Option) ([]byte, []byte, error) {
	o := newOptions(opts)
	serialNumber, err := newSerialNumber()
	if err != nil {
		return nil, nil, err
	}
	notBefore, notAfter := o.window()
	template := &x509.Certificate{
		SerialNumber:          serialNumber,
		Subject:               pkix.Name{CommonName: commonName},
		NotBefore:             notBefore,
		NotAfter:              notAfter,
		IsCA:                  true,
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment | x509.KeyUsageCertSign,
		BasicConstraintsValid: true,
	}
	privKey, err := rsa.GenerateKey(rand.Reader, o.keySize)
	if err != nil {
		return nil, nil, err
	}
	certBytes, err := x509.CreateCertificate(rand.Reader, template, template, &privKey.PublicKey, privKey)
	if err != nil {
		return nil, nil, err
	}
	return encodePEM("CERTIFICATE", certBytes), encodePEM("RSA PRIVATE KEY", x509.MarshalPKCS1PrivateKey(privKey)), nil
}

// IssueServerCertificate creates a serving certificate and its private key, signed by the certificate authority. The
// certificate has the common name, and is valid for the DNS names and the IP addresses. It has a random serial number.
// The certificate and the key are returned in PEM.
func IssueServerCertificate(
	commonName string,
	dnsNames []string,
	ipAddresses []net.IP,
	caCert *x509.Certificate,
	caPrivKey *rsa.PrivateKey,
	opts ...Option,
) ([]byte, []byte, error) {
	return issueCertificate(&x509.Certificate{
		Subject:     pkix.Name{CommonName: commonName},
		DNSNames:    dnsNames,
		IPAddresses: ipAddresses,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}, caCert, caPrivKey, opts)
}

// IssueClientCertificate creates a client certificate and its private key, signed by the certificate authority. The
// certificate has the common name and the organizations, which Kubernetes reads as the user name and the groups. It has
// a random serial number. The certificate and the key are returned in PEM.
func IssueClientCertificate(
	commonName string,
	organizations []string,
	caCert *x509.Certificate,
	caPrivKey *rsa.PrivateKey,
	opts ...Option,
) ([]byte, []byte, error) {
	return issueCertificate(&x509.Certificate{
		Subject:     pkix.Name{CommonName: commonName, Organization: organizations},
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}, caCert, caPrivKey, opts)
}

// issueCertificate completes the template of a leaf certificate, creates its private key, and signs it with the
// certificate authority.
func issueCertificate(
	template *x509.Certificate,
	caCert *x509.Certificate,
	caPrivKey *rsa.PrivateKey,
	opts []Option,
) ([]byte, []byte, error) {
	o := newOptions(opts)
	serialNumber, err := newSerialNumber()
	if err != nil {
		return nil, nil, err
	}
	template.SerialNumber = serialNumber
	template.NotBefore, template.NotAfter = o.window()
	template.KeyUsage = x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment
	template.BasicConstraintsValid = true

	privKey, err := rsa.GenerateKey(rand.Reader, o.keySize)
	if err != nil {
		return nil, nil, err
	}
	certBytes, err := x509.CreateCertificate(rand.Reader, template, caCert, &privKey.PublicKey, caPrivKey)
	if err != nil {
		return nil, nil, err
	}
	return encodePEM("CERTIFICATE", certBytes), encodePEM("RSA PRIVATE KEY", x509.MarshalPKCS1PrivateKey(privKey)), nil
}

// CreateKeyPair creates an RSA key pair without a certificate, such as the one that signs the tokens of service
// accounts. The private key is returned in PKCS #1 PEM, and the public key in PKIX PEM.
func CreateKeyPair(opts ...Option) ([]byte, []byte, error) {
	privKey, err := rsa.GenerateKey(rand.Reader, newOptions(opts).keySize)
	if err != nil {
		return nil, nil, err
	}
	pubBytes, err := x509.MarshalPKIXPublicKey(&privKey.PublicKey)
	if err != nil {
		return nil, nil, err
	}
	return encodePEM("RSA PRIVATE KEY", x509.MarshalPKCS1PrivateKey(privKey)), encodePEM("PUBLIC KEY", pubBytes), nil
}

// encodePEM returns the bytes in one PEM block of the type.
func encodePEM(blockType string, b []byte) []byte {
	return pem.EncodeToMemory(&pem.Block{Type: blockType, Bytes: b})
}
