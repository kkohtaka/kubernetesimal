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
	"errors"
	"fmt"
	"io"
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
)

var errNotImplemented = errors.New("not implemented")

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
type Key struct {
	name   string
	secret []byte
}

// Name returns the name of the key, <time>-<fingerprint>.
func (k Key) Name() string { return k.name }

// bytes returns the bytes of the key.
func (k Key) bytes() []byte { return k.secret }

// Created returns the creation time of the key, the time in its name.
func (k Key) Created() time.Time { return time.Time{} }

// Format prints the name of the key, whatever the verb.
func (k Key) Format(f fmt.State, _ rune) { _, _ = io.WriteString(f, k.name) }

// MarshalLog returns the name of the key, for loggers that know logr.Marshaler.
func (k Key) MarshalLog() any { return k.name }

// MarshalJSON returns the name of the key as a JSON string.
func (k Key) MarshalJSON() ([]byte, error) { return nil, errNotImplemented }

// NewKey creates a key of KeySize bytes, read from random, named for the time now.
func NewKey(random io.Reader, now time.Time) (Key, error) { return Key{}, errNotImplemented }

// KeyName returns the name that CP-211 gives a key of these bytes, created at a time.
func KeyName(secret []byte, created time.Time) string { return "" }

// Fingerprint returns the first 16 hexadecimal digits, in lower case, of the SHA-256 of the bytes of a key.
func Fingerprint(secret []byte) string { return "" }

// ParseKeyName returns the creation time and the fingerprint in a name of a key, or an error when the name is not of
// the form <time>-<fingerprint>.
func ParseKeyName(name string) (time.Time, string, error) { return time.Time{}, "", errNotImplemented }

// Configuration is an encryption configuration in one of the forms of CP-213. It formats as its form and the names
// of its keys.
type Configuration struct {
	form Form
	keys []Key
}

// ReadKey returns the configuration of the form ReadKey with a key.
func ReadKey(key Key) Configuration { return Configuration{} }

// WriteKey returns the configuration of the form WriteKey with a key.
func WriteKey(key Key) Configuration { return Configuration{} }

// Encrypted returns the configuration of the form Encrypted with the write key and then the read keys.
func Encrypted(writeKey Key, readKeys ...Key) (Configuration, error) {
	return Configuration{}, errNotImplemented
}

// Form returns the form of the configuration.
func (c Configuration) Form() Form { return c.form }

// Keys returns the keys of the secretbox provider, in their order.
func (c Configuration) Keys() []Key { return nil }

// KeyNames returns the names of the keys of the secretbox provider, in their order.
func (c Configuration) KeyNames() []string { return nil }

// WriteKey returns the write key, and false in the form ReadKey, in which the replicas write plain data.
func (c Configuration) WriteKey() (Key, bool) { return Key{}, false }

// ReadKeys returns the names of the keys that are not the write key, in their order.
func (c Configuration) ReadKeys() []string { return nil }

// ServesPlainData reports whether the configuration has the provider identity.
func (c Configuration) ServesPlainData() bool { return false }

// Format prints the form and the names of the keys, such as Encrypted[<write key> <read key>].
func (c Configuration) Format(f fmt.State, _ rune) {}

// Marshal returns the configuration as the config.yaml of the Secret.
func (c Configuration) Marshal() ([]byte, error) { return nil, errNotImplemented }

// Parse reads a config.yaml. It returns an error, which says what is wrong without a byte of a key, when the data is
// not an encryption configuration of CP-210 in a form of CP-213, or holds a key whose name is not the one that CP-211
// gives its bytes.
func Parse(data []byte) (Configuration, error) { return Configuration{}, errNotImplemented }

// Hash returns the hash that kube-apiserver reports for a configuration file with this content, in the metric
// apiserver_encryption_config_controller_last_config_info: "sha256:" and the SHA-256 in hexadecimal.
func Hash(data []byte) string { return "" }

// NewKey creates a key for the configuration, as NewKey does, and returns ErrClockBehind when its name would not be
// later than that of every key of the configuration.
func (c Configuration) NewKey(random io.Reader, now time.Time) (Key, error) {
	return Key{}, errNotImplemented
}

// WithWriteKey returns the form WriteKey that follows the form ReadKey.
func (c Configuration) WithWriteKey() (Configuration, error) {
	return Configuration{}, errNotImplemented
}

// WithoutIdentity returns the form Encrypted that follows the form WriteKey.
func (c Configuration) WithoutIdentity() (Configuration, error) {
	return Configuration{}, errNotImplemented
}

// WithNewReadKey returns the form Encrypted with a new key added as the last read key. The key has to be created
// later than every key of the configuration.
func (c Configuration) WithNewReadKey(key Key) (Configuration, error) {
	return Configuration{}, errNotImplemented
}

// WithLastReadKeyAsWriteKey returns the form Encrypted with the last read key moved to the front as the write key,
// where that key was created later than the write key. The earlier write key becomes the first read key.
func (c Configuration) WithLastReadKeyAsWriteKey() (Configuration, error) {
	return Configuration{}, errNotImplemented
}

// WithoutReadKeys returns the form Encrypted without the read keys of these names.
func (c Configuration) WithoutReadKeys(names ...string) (Configuration, error) {
	return Configuration{}, errNotImplemented
}

// CheckStep returns nil when the configuration to is one that the table of CP-213 lets follow the configuration
// from, and otherwise an error that says why not.
func CheckStep(from, to Configuration) error { return errNotImplemented }

// ParseRetiredKeys returns the names in the value of the annotation of the retired keys, in their order, without
// empty ones and without repeating one.
func ParseRetiredKeys(annotation string) []string { return nil }

// FormatRetiredKeys returns the value of the annotation of the retired keys for the names, or "" for none, in which
// case the annotation is to be absent.
func FormatRetiredKeys(names []string) string { return "" }

// CanRetire returns nil when the key of a name can be retired: the configuration has the form Encrypted, and the key
// is a read key that was created earlier than the write key (CP-233).
func (c Configuration) CanRetire(name string) error { return errNotImplemented }

// KeysInUse returns the names of the keys of the configuration that are not retired, in the order of the
// configuration (CP-233).
func (c Configuration) KeysInUse(retired []string) []string { return nil }

// DueTime returns when a rotation of the write key of a name is due (CP-231): the creation time of the key plus the
// interval plus the spread of the key, or rotateKeysOlderThan when the key was created before it, whichever is
// earlier.
func DueTime(writeKey string, interval time.Duration, rotateKeysOlderThan *time.Time) (time.Time, error) {
	return time.Time{}, errNotImplemented
}

// Spread returns the offset of the scheduled rotation of the key of a name: the interval times a fraction from 0 to
// less than a tenth that is taken from the fingerprint in the name, in whole seconds.
func Spread(writeKey string, interval time.Duration) (time.Duration, error) {
	return 0, errNotImplemented
}
