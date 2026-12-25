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

package ssh

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"io"

	"golang.org/x/crypto/ssh"
)

type KeyPairOption struct {
	BitSize int
	Random  io.Reader
}

func newDefaultKeyPairOption() *KeyPairOption {
	return &KeyPairOption{
		BitSize: 4096,
		Random:  rand.Reader,
	}
}

func newPrivateKeyPEM(privateKey *rsa.PrivateKey) []byte {
	der := x509.MarshalPKCS1PrivateKey(privateKey)
	block := pem.Block{
		Type:    "RSA PRIVATE KEY",
		Headers: nil,
		Bytes:   der,
	}
	return pem.EncodeToMemory(&block)
}

func GenerateKeyPair(opts ...func(*KeyPairOption)) ([]byte, []byte, error) {
	o := newDefaultKeyPairOption()
	for _, fn := range opts {
		fn(o)
	}

	privateKey, err := rsa.GenerateKey(o.Random, o.BitSize)
	if err != nil {
		return nil, nil, fmt.Errorf("couldn't generate a private key: %w", err)
	}

	publicKey, err := ssh.NewPublicKey(&privateKey.PublicKey)
	if err != nil {
		return nil, nil, fmt.Errorf("couldn't retrieve a public key from a private key: %w", err)
	}

	return newPrivateKeyPEM(privateKey), ssh.MarshalAuthorizedKey(publicKey), nil
}

// GenerateEd25519KeyPair generates an Ed25519 key pair from the randomness of random. It returns the private key as
// an OpenSSH PEM block, and the public key as a line of an authorized_keys file.
func GenerateEd25519KeyPair(random io.Reader) ([]byte, []byte, error) {
	publicKey, privateKey, err := ed25519.GenerateKey(random)
	if err != nil {
		return nil, nil, fmt.Errorf("unable to generate an Ed25519 key: %w", err)
	}
	block, err := ssh.MarshalPrivateKey(privateKey, "")
	if err != nil {
		return nil, nil, fmt.Errorf("unable to encode an Ed25519 private key: %w", err)
	}
	sshPublicKey, err := ssh.NewPublicKey(publicKey)
	if err != nil {
		return nil, nil, fmt.Errorf("unable to encode an Ed25519 public key: %w", err)
	}
	return pem.EncodeToMemory(block), ssh.MarshalAuthorizedKey(sshPublicKey), nil
}
