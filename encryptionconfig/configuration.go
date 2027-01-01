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

package encryptionconfig

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"sigs.k8s.io/yaml"
)

const (
	apiVersion    = "apiserver.config.k8s.io/v1"
	kind          = "EncryptionConfiguration"
	allResources  = "*.*"
	secretboxName = "secretbox"
	identityName  = "identity"
)

// otherProviders are the providers of an EncryptionConfiguration other than secretbox and identity, which a message
// may name.
var otherProviders = []string{"aescbc", "aesgcm", "kms"}

// Configuration is an encryption configuration in one of the forms of CP-213. It formats as its form and the names
// of its keys.
type Configuration struct {
	form Form
	keys []Key
}

// ReadKey returns the configuration of the form ReadKey with a key.
func ReadKey(key Key) Configuration { return Configuration{form: FormReadKey, keys: []Key{key}} }

// WriteKey returns the configuration of the form WriteKey with a key.
func WriteKey(key Key) Configuration { return Configuration{form: FormWriteKey, keys: []Key{key}} }

// Encrypted returns the configuration of the form Encrypted with the write key and then the read keys.
func Encrypted(writeKey Key, readKeys ...Key) (Configuration, error) {
	keys := append([]Key{writeKey}, readKeys...)
	for i, key := range keys {
		if key.name == "" || key.secret == nil {
			return Configuration{}, errors.New("a key has no name")
		}
		for _, other := range keys[:i] {
			if other.name == key.name {
				return Configuration{}, fmt.Errorf("the key %s is in the configuration twice", key.name)
			}
		}
	}
	return Configuration{form: FormEncrypted, keys: keys}, nil
}

// Form returns the form of the configuration.
func (c Configuration) Form() Form { return c.form }

// Keys returns the keys of the secretbox provider, in their order.
func (c Configuration) Keys() []Key { return slices.Clone(c.keys) }

// KeyNames returns the names of the keys of the secretbox provider, in their order.
func (c Configuration) KeyNames() []string {
	names := make([]string, 0, len(c.keys))
	for _, key := range c.keys {
		names = append(names, key.name)
	}
	return names
}

// WriteKey returns the write key, and false in the form ReadKey, in which the replicas write plain data.
func (c Configuration) WriteKey() (Key, bool) {
	if c.form == FormReadKey || len(c.keys) == 0 {
		return Key{}, false
	}
	return c.keys[0], true
}

// ReadKeys returns the names of the keys that are not the write key, in their order.
func (c Configuration) ReadKeys() []string {
	names := c.KeyNames()
	if _, ok := c.WriteKey(); ok {
		names = names[1:]
	}
	if len(names) == 0 {
		return nil
	}
	return names
}

// ServesPlainData reports whether the configuration has the provider identity.
func (c Configuration) ServesPlainData() bool { return c.form == FormReadKey || c.form == FormWriteKey }

// Format prints the form and the names of the keys, such as Encrypted[<write key> <read key>].
func (c Configuration) Format(f fmt.State, _ rune) {
	_, _ = io.WriteString(f, string(c.form)+"["+strings.Join(c.KeyNames(), " ")+"]")
}

// The types of config.yaml, with the fields that the configurations of CP-210 have.
type (
	file struct {
		APIVersion string          `json:"apiVersion"`
		Kind       string          `json:"kind"`
		Resources  []fileResources `json:"resources"`
	}
	fileResources struct {
		Resources []string       `json:"resources"`
		Providers []fileProvider `json:"providers"`
	}
	fileProvider struct {
		Identity  *struct{}      `json:"identity,omitempty"`
		Secretbox *fileSecretbox `json:"secretbox,omitempty"`
	}
	fileSecretbox struct {
		Keys []fileKey `json:"keys"`
	}
	fileKey struct {
		Name   string `json:"name"`
		Secret string `json:"secret"`
	}
)

// Marshal returns the configuration as the config.yaml of the Secret.
func (c Configuration) Marshal() ([]byte, error) {
	if len(c.keys) == 0 {
		return nil, errors.New("the configuration has no key")
	}
	secretbox := fileProvider{Secretbox: &fileSecretbox{}}
	for _, key := range c.keys {
		secretbox.Secretbox.Keys = append(secretbox.Secretbox.Keys, fileKey{
			Name:   key.name,
			Secret: base64.StdEncoding.EncodeToString(key.bytes()),
		})
	}
	identity := fileProvider{Identity: &struct{}{}}
	var providers []fileProvider
	switch c.form {
	case FormReadKey:
		providers = []fileProvider{identity, secretbox}
	case FormWriteKey:
		providers = []fileProvider{secretbox, identity}
	case FormEncrypted:
		providers = []fileProvider{secretbox}
	default:
		return nil, fmt.Errorf("the configuration has no form of the operator: %q", c.form)
	}
	data, err := yaml.Marshal(file{
		APIVersion: apiVersion,
		Kind:       kind,
		Resources:  []fileResources{{Resources: []string{allResources}, Providers: providers}},
	})
	if err != nil {
		// The error of the encoder is not wrapped: it could quote a value.
		return nil, errors.New("unable to write the configuration as YAML")
	}
	return data, nil
}

// Parse reads a config.yaml. It returns an error, which says what is wrong without a byte of a key, when the data is
// not an encryption configuration of CP-210 in a form of CP-213, or holds a key whose name is not the one that CP-211
// gives its bytes.
//
// No error of the YAML decoder is wrapped, because such an error can quote the document.
func Parse(data []byte) (Configuration, error) {
	kinds, err := parseProviders(data)
	if err != nil {
		return Configuration{}, err
	}
	var strict file
	if err := yaml.UnmarshalStrict(data, &strict); err != nil {
		return Configuration{}, errors.New("config.yaml has a field that an EncryptionConfiguration of secretbox " +
			"and identity does not have")
	}
	var secretbox *fileSecretbox
	for _, provider := range strict.Resources[0].Providers {
		if provider.Secretbox != nil {
			secretbox = provider.Secretbox
		}
	}
	if secretbox != nil && len(secretbox.Keys) == 0 {
		return Configuration{}, errors.New("the secretbox provider of config.yaml has no key")
	}
	form, err := formOf(kinds)
	if err != nil {
		return Configuration{}, err
	}
	if form != FormEncrypted && len(secretbox.Keys) != 1 {
		return Configuration{}, fmt.Errorf("the form %s has one key, and config.yaml has %d", form,
			len(secretbox.Keys))
	}

	keys := make([]Key, 0, len(secretbox.Keys))
	for _, entry := range secretbox.Keys {
		secret, err := base64.StdEncoding.Strict().DecodeString(entry.Secret)
		if err != nil {
			return Configuration{}, fmt.Errorf("the key %s of config.yaml is not in base64", shortened(entry.Name))
		}
		key, err := parseKey(entry.Name, secret)
		if err != nil {
			return Configuration{}, err
		}
		keys = append(keys, key)
	}
	switch form {
	case FormReadKey:
		return ReadKey(keys[0]), nil
	case FormWriteKey:
		return WriteKey(keys[0]), nil
	default:
		return Encrypted(keys[0], keys[1:]...)
	}
}

// parseProviders checks what config.yaml has besides the keys, and returns the kinds of its providers in their
// order.
func parseProviders(data []byte) ([]string, error) {
	if len(bytes.TrimSpace(data)) == 0 {
		return nil, errors.New("config.yaml is empty, not an EncryptionConfiguration")
	}
	var loose struct {
		APIVersion string `json:"apiVersion"`
		Kind       string `json:"kind"`
		Resources  []struct {
			Resources []string                     `json:"resources"`
			Providers []map[string]json.RawMessage `json:"providers"`
		} `json:"resources"`
	}
	if err := yaml.Unmarshal(data, &loose); err != nil {
		return nil, errors.New("config.yaml is not YAML of an EncryptionConfiguration")
	}
	switch {
	case loose.APIVersion != apiVersion:
		return nil, errors.New("config.yaml has another apiVersion than " + apiVersion)
	case loose.Kind != kind:
		return nil, errors.New("config.yaml has another kind than " + kind)
	case len(loose.Resources) != 1:
		return nil, fmt.Errorf("config.yaml has %d entries of resources, not one", len(loose.Resources))
	case !slices.Equal(loose.Resources[0].Resources, []string{allResources}):
		return nil, errors.New("the entry of resources of config.yaml is not for the resources *.* alone")
	case len(loose.Resources[0].Providers) == 0:
		return nil, errors.New("the entry of resources of config.yaml has no provider")
	}
	var kinds []string
	for _, provider := range loose.Resources[0].Providers {
		if len(provider) != 1 {
			return nil, errors.New("a provider of config.yaml is not one kind of provider")
		}
		for name := range provider {
			switch {
			case name == secretboxName || name == identityName:
				kinds = append(kinds, name)
			case slices.Contains(otherProviders, name):
				return nil, fmt.Errorf("config.yaml has the provider %s, which the operator does not write", name)
			default:
				return nil, errors.New("config.yaml has a provider of an unknown kind")
			}
		}
	}
	return kinds, nil
}

// formOf returns the form of CP-213 that has the providers of these kinds, in their order.
func formOf(kinds []string) (Form, error) {
	switch strings.Join(kinds, ",") {
	case identityName + "," + secretboxName:
		return FormReadKey, nil
	case secretboxName + "," + identityName:
		return FormWriteKey, nil
	case secretboxName:
		return FormEncrypted, nil
	default:
		return "", fmt.Errorf("the providers %s of config.yaml are in no form of the operator "+
			"(ReadKey, WriteKey, Encrypted)", strings.Join(kinds, ", "))
	}
}

// latest returns the latest creation time of the keys of the configuration, and the name of that key.
func (c Configuration) latest() (time.Time, string) {
	var latest time.Time
	var name string
	for _, key := range c.keys {
		if created := key.Created(); name == "" || created.After(latest) {
			latest, name = created, key.name
		}
	}
	return latest, name
}

// NewKey creates a key for the configuration, as NewKey does, and returns ErrClockBehind when its name would not be
// later than that of every key of the configuration.
func (c Configuration) NewKey(random io.Reader, now time.Time) (Key, error) {
	latest, name := c.latest()
	if name != "" && !now.UTC().Truncate(time.Second).After(latest) {
		return Key{}, fmt.Errorf("%w: the key %s was created at %s", ErrClockBehind, name, latest.Format(time.RFC3339))
	}
	return NewKey(random, now)
}

// WithWriteKey returns the form WriteKey that follows the form ReadKey.
func (c Configuration) WithWriteKey() (Configuration, error) {
	if c.form != FormReadKey {
		return Configuration{}, fmt.Errorf("the form WriteKey follows ReadKey, not %s", c.form)
	}
	return WriteKey(c.keys[0]), nil
}

// WithoutIdentity returns the form Encrypted that follows the form WriteKey.
func (c Configuration) WithoutIdentity() (Configuration, error) {
	if c.form != FormWriteKey {
		return Configuration{}, fmt.Errorf("the form Encrypted without identity follows WriteKey, not %s", c.form)
	}
	return Encrypted(c.keys[0])
}

// WithNewReadKey returns the form Encrypted with a new key added as the last read key. The key has to be created
// later than every key of the configuration.
func (c Configuration) WithNewReadKey(key Key) (Configuration, error) {
	if c.form != FormEncrypted {
		return Configuration{}, fmt.Errorf("a key is added to the form Encrypted, not to %s", c.form)
	}
	if latest, name := c.latest(); !key.Created().After(latest) {
		return Configuration{}, fmt.Errorf("the new key %s is not later than the key %s", key.name, name)
	}
	return Encrypted(c.keys[0], append(slices.Clone(c.keys[1:]), key)...)
}

// WithLastReadKeyAsWriteKey returns the form Encrypted with the last read key moved to the front as the write key,
// where that key was created later than the write key. The earlier write key becomes the first read key.
func (c Configuration) WithLastReadKeyAsWriteKey() (Configuration, error) {
	if c.form != FormEncrypted || len(c.keys) < 2 {
		return Configuration{}, fmt.Errorf("the configuration %v has no read key to make the write key", c)
	}
	last := c.keys[len(c.keys)-1]
	if !last.Created().After(c.keys[0].Created()) {
		return Configuration{}, fmt.Errorf("the last read key %s is not later than the write key %s", last.name,
			c.keys[0].name)
	}
	return Encrypted(last, c.keys[:len(c.keys)-1]...)
}

// WithoutReadKeys returns the form Encrypted without the read keys of these names.
func (c Configuration) WithoutReadKeys(names ...string) (Configuration, error) {
	if c.form != FormEncrypted {
		return Configuration{}, fmt.Errorf("read keys are removed from the form Encrypted, not from %s", c.form)
	}
	if len(names) == 0 {
		return Configuration{}, errors.New("no read key to remove was named")
	}
	readKeys := c.ReadKeys()
	for _, name := range names {
		if !slices.Contains(readKeys, name) {
			return Configuration{}, fmt.Errorf("the key %s is no read key of %v", shortened(name), c)
		}
	}
	var kept []Key
	for _, key := range c.keys[1:] {
		if !slices.Contains(names, key.name) {
			kept = append(kept, key)
		}
	}
	return Encrypted(c.keys[0], kept...)
}

// CheckStep returns nil when the configuration to is one that the table of CP-213 lets follow the configuration
// from, and otherwise an error that says why not.
func CheckStep(from, to Configuration) error {
	refused := fmt.Errorf("the table of CP-213 does not let %v follow %v", to, from)
	var next Configuration
	var err error
	switch from.form {
	case FormReadKey:
		next, err = from.WithWriteKey()
	case FormWriteKey:
		next, err = from.WithoutIdentity()
	case FormEncrypted:
		if to.form != FormEncrypted || !followsEncrypted(from.keys, to.keys) {
			return refused
		}
		return nil
	default:
		return refused
	}
	if err != nil || to.form != next.form || !slices.Equal(to.KeyNames(), next.KeyNames()) {
		return refused
	}
	return nil
}

// followsEncrypted reports whether the keys of the form Encrypted to are the keys from after one of the changes of
// the table of CP-213.
func followsEncrypted(from, to []Key) bool {
	fromConfiguration := Configuration{form: FormEncrypted, keys: from}
	fromNames, toNames := fromConfiguration.KeyNames(), Configuration{keys: to}.KeyNames()
	switch {
	case len(toNames) == 0:
		return false
	case len(toNames) == len(fromNames)+1:
		// A new key added as the last read key.
		_, err := fromConfiguration.WithNewReadKey(to[len(to)-1])
		return err == nil && slices.Equal(toNames[:len(fromNames)], fromNames)
	case len(toNames) == len(fromNames):
		// The last read key moved to the front as the write key.
		next, err := fromConfiguration.WithLastReadKeyAsWriteKey()
		return err == nil && slices.Equal(toNames, next.KeyNames())
	case len(toNames) < len(fromNames):
		// Without one or more read keys: the write key stays, and the others keep their order.
		if toNames[0] != fromNames[0] {
			return false
		}
		rest := fromNames[1:]
		for _, name := range toNames[1:] {
			i := slices.Index(rest, name)
			if i < 0 {
				return false
			}
			rest = rest[i+1:]
		}
		return true
	default:
		return false
	}
}

// CanRetire returns nil when the key of a name can be retired: the configuration has the form Encrypted, and the key
// is a read key that was created earlier than the write key (CP-233).
func (c Configuration) CanRetire(name string) error {
	if c.form != FormEncrypted {
		return fmt.Errorf("a key of the form %s is not retired", c.form)
	}
	i := slices.Index(c.KeyNames(), name)
	switch {
	case i < 0:
		return fmt.Errorf("the key %s is not in %v", shortened(name), c)
	case i == 0:
		return fmt.Errorf("the key %s is the write key", name)
	case !c.keys[i].Created().Before(c.keys[0].Created()):
		return fmt.Errorf("the key %s was not created earlier than the write key %s", name, c.keys[0].name)
	}
	return nil
}

// KeysInUse returns the names of the keys of the configuration that are not retired, in the order of the
// configuration (CP-233).
func (c Configuration) KeysInUse(retired []string) []string {
	var names []string
	for _, name := range c.KeyNames() {
		if !slices.Contains(retired, name) {
			names = append(names, name)
		}
	}
	return names
}
