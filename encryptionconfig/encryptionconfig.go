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

// Package encryptionconfig builds and reads the encryption configuration of a control plane: the
// EncryptionConfiguration of kube-apiserver in the Secret encryption-config-<etcd> (CP-210), its forms and which form
// follows which (CP-213), the encryption keys and their names (CP-211), the retired keys (CP-233), and when a rotation
// is due (CP-231). It makes no request to anything.
//
// Nothing in this package prints a key: a Key formats, marshals, and logs as its name, and every error names keys by
// their names and fingerprints only.
package encryptionconfig

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
	"time"
)

const (
	// SecretKey is the key of the Secret that holds the encryption configuration.
	SecretKey = "config.yaml"
	// RetiredKeysAnnotation is the annotation of the Secret that names the retired keys, separated by commas
	// (CP-210, CP-233).
	RetiredKeysAnnotation = "kubernetesimal.kkohtaka.org/retired-encryption-keys"
	// KeySize is the number of bytes of an encryption key (CP-211).
	KeySize = 32

	// nameTimeLayout is the layout of the time in the name of a key.
	nameTimeLayout = "20060102150405"
	// fingerprintLength is the number of hexadecimal digits of the fingerprint in the name of a key.
	fingerprintLength = 16
)

// namePattern is the form of the name of a key, <time>-<fingerprint>.
var namePattern = regexp.MustCompile(`^[0-9]{14}-[0-9a-f]{16}$`)

// Form is one of the forms of the encryption configuration of CP-213.
type Form string

const (
	// FormReadKey has identity and then secretbox with one key: the replicas write plain data and read both.
	FormReadKey Form = "ReadKey"
	// FormWriteKey has secretbox with one key and then identity: the replicas write with the key and read both.
	FormWriteKey Form = "WriteKey"
	// FormEncrypted has secretbox alone, with the write key and the read keys.
	FormEncrypted Form = "Encrypted"
)

// ErrClockBehind says that a key cannot be created now, because its name would not be later than the name of every
// key of the configuration (CP-211), as after the clock went back.
var ErrClockBehind = errors.New("the clock is not later than the creation time of every key of the configuration")

// Key is an encryption key with its name. It formats, marshals, and logs as its name.
//
// Where fmt cannot call Format, as for a Key in an unexported field of a struct, it prints the fields of the Key. So
// the bytes are two pointers away: fmt prints a pointer in a field as an address, and where a verb does not fit a
// pointer it prints what the pointer points to, the struct sealed, whose own pointer it then prints as an address.
type Key struct {
	name   string
	secret *sealed
}

// sealed holds the bytes of a key.
type sealed struct {
	bytes *[KeySize]byte
}

// seal returns the bytes of a key behind two pointers.
func seal(secret [KeySize]byte) *sealed {
	return &sealed{bytes: &secret}
}

// Name returns the name of the key, <time>-<fingerprint>.
func (k Key) Name() string { return k.name }

// bytes returns the bytes of the key, or nil for the zero Key.
func (k Key) bytes() []byte {
	if k.secret == nil {
		return nil
	}
	return k.secret.bytes[:]
}

// Created returns the creation time of the key, the time in its name, or the zero time for a key without a name of
// the form of CP-211.
func (k Key) Created() time.Time {
	created, _, _ := ParseKeyName(k.name)
	return created
}

// Format prints the name of the key, whatever the verb.
func (k Key) Format(f fmt.State, _ rune) { _, _ = io.WriteString(f, k.name) }

// MarshalLog returns the name of the key, for loggers that know logr.Marshaler.
func (k Key) MarshalLog() any { return k.name }

// MarshalJSON returns the name of the key as a JSON string.
func (k Key) MarshalJSON() ([]byte, error) { return []byte(fmt.Sprintf("%q", k.name)), nil }

// NewKey creates a key of KeySize bytes, read from random, named for the time now.
func NewKey(random io.Reader, now time.Time) (Key, error) {
	var secret [KeySize]byte
	if _, err := io.ReadFull(random, secret[:]); err != nil {
		return Key{}, fmt.Errorf("unable to read %d random bytes for a key: %w", KeySize, err)
	}
	return Key{name: KeyName(secret[:], now), secret: seal(secret)}, nil
}

// KeyName returns the name that CP-211 gives a key of these bytes, created at a time.
func KeyName(secret []byte, created time.Time) string {
	return created.UTC().Format(nameTimeLayout) + "-" + Fingerprint(secret)
}

// Fingerprint returns the first 16 hexadecimal digits, in lower case, of the SHA-256 of the bytes of a key.
func Fingerprint(secret []byte) string {
	sum := sha256.Sum256(secret)
	return hex.EncodeToString(sum[:])[:fingerprintLength]
}

// ParseKeyName returns the creation time and the fingerprint in a name of a key, or an error when the name is not of
// the form <time>-<fingerprint>.
func ParseKeyName(name string) (time.Time, string, error) {
	if !namePattern.MatchString(name) {
		return time.Time{}, "", fmt.Errorf("the name %q of a key is not of the form <YYYYMMDDhhmmss>-<16 hexadecimal "+
			"digits in lower case>", shortened(name))
	}
	timePart, fingerprint, _ := strings.Cut(name, "-")
	created, err := time.ParseInLocation(nameTimeLayout, timePart, time.UTC)
	if err != nil {
		return time.Time{}, "", fmt.Errorf("the name %q of a key does not begin with a time", name)
	}
	return created, fingerprint, nil
}

// parseKey returns the key of a name and of the bytes of a configuration, or an error when the name is not the one
// that CP-211 gives the bytes.
func parseKey(name string, secret []byte) (Key, error) {
	if name == "" {
		return Key{}, errors.New("a key has no name")
	}
	if len(secret) != KeySize {
		return Key{}, fmt.Errorf("the key %s is %d bytes long, not 32 bytes", shortened(name), len(secret))
	}
	_, fingerprint, err := ParseKeyName(name)
	if err != nil {
		return Key{}, err
	}
	if actual := Fingerprint(secret); actual != fingerprint {
		return Key{}, fmt.Errorf("the key %s has the fingerprint %s, not the one in its name", name, actual)
	}
	var key [KeySize]byte
	copy(key[:], secret)
	return Key{name: name, secret: seal(key)}, nil
}

// shortened returns a name that a user wrote, cut to 64 bytes, for a message.
func shortened(name string) string {
	const most = 64
	if len(name) <= most {
		return name
	}
	return name[:most] + "..."
}

// Hash returns the hash that kube-apiserver reports for a configuration file with this content, in the metric
// apiserver_encryption_config_controller_last_config_info: "sha256:" and the SHA-256 in hexadecimal.
func Hash(data []byte) string {
	sum := sha256.Sum256(data)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// ParseRetiredKeys returns the names in the value of the annotation of the retired keys, in their order, without
// empty ones and without repeating one.
func ParseRetiredKeys(annotation string) []string {
	var names []string
	for _, name := range strings.Split(annotation, ",") {
		name = strings.TrimSpace(name)
		if name != "" && !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	return names
}

// FormatRetiredKeys returns the value of the annotation of the retired keys for the names, or "" for none, in which
// case the annotation is to be absent.
func FormatRetiredKeys(names []string) string {
	return strings.Join(names, ",")
}
