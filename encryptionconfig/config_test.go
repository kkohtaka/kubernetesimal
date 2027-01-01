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
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"reflect"
	"strings"
	"testing"
	"time"
)

// theForms returns a configuration of each form, with keys of the seeds 11 to 13.
func theForms(t *testing.T) map[Form]Configuration {
	t.Helper()
	first := testKey(t, 11, created)
	encrypted, err := Encrypted(
		testKey(t, 12, created.Add(time.Hour)),
		first,
		testKey(t, 13, created.Add(2*time.Hour)),
	)
	if err != nil {
		t.Fatal(err)
	}
	return map[Form]Configuration{
		FormReadKey:   ReadKey(first),
		FormWriteKey:  WriteKey(first),
		FormEncrypted: encrypted,
	}
}

func TestEachFormHasItsProvidersAndKeys(t *testing.T) {
	forms := theForms(t)
	first := testKey(t, 11, created)
	for _, tc := range []struct {
		form      Form
		keys      []string
		writeKey  string
		readKeys  []string
		plainData bool
	}{
		{form: FormReadKey, keys: []string{first.Name()}, readKeys: []string{first.Name()}, plainData: true},
		{form: FormWriteKey, keys: []string{first.Name()}, writeKey: first.Name(), plainData: true},
		{
			form:     FormEncrypted,
			keys:     forms[FormEncrypted].KeyNames(),
			writeKey: testKey(t, 12, created.Add(time.Hour)).Name(),
			readKeys: []string{first.Name(), testKey(t, 13, created.Add(2*time.Hour)).Name()},
		},
	} {
		t.Run(string(tc.form), func(t *testing.T) {
			configuration := forms[tc.form]
			if configuration.Form() != tc.form {
				t.Errorf("the form is %q", configuration.Form())
			}
			if len(tc.keys) != len(configuration.Keys()) || !reflect.DeepEqual(configuration.KeyNames(), tc.keys) {
				t.Errorf("the keys are %v, want %v", configuration.KeyNames(), tc.keys)
			}
			writeKey, ok := configuration.WriteKey()
			if ok != (tc.writeKey != "") || writeKey.Name() != tc.writeKey {
				t.Errorf("the write key is %q (%t), want %q", writeKey.Name(), ok, tc.writeKey)
			}
			if !reflect.DeepEqual(configuration.ReadKeys(), tc.readKeys) {
				t.Errorf("the read keys are %v, want %v", configuration.ReadKeys(), tc.readKeys)
			}
			if configuration.ServesPlainData() != tc.plainData {
				t.Errorf("ServesPlainData is %t", configuration.ServesPlainData())
			}
		})
	}
}

func TestMarshalWritesTheProvidersOfEachFormInTheirOrder(t *testing.T) {
	forms := theForms(t)
	entry := func(seed byte, at time.Time) string {
		return "      - name: " + KeyName(testSecret(seed), at) + "\n" +
			"        secret: " + base64.StdEncoding.EncodeToString(testSecret(seed)) + "\n"
	}
	header := "apiVersion: apiserver.config.k8s.io/v1\nkind: EncryptionConfiguration\nresources:\n" +
		"- providers:\n"
	footer := "  resources:\n  - '*.*'\n"
	for form, want := range map[Form]string{
		FormReadKey: header + "  - identity: {}\n  - secretbox:\n      keys:\n" + entry(11, created) + footer,
		FormWriteKey: header + "  - secretbox:\n      keys:\n" + entry(11, created) + "  - identity: {}\n" +
			footer,
		FormEncrypted: header + "  - secretbox:\n      keys:\n" + entry(12, created.Add(time.Hour)) +
			entry(11, created) + entry(13, created.Add(2*time.Hour)) + footer,
	} {
		t.Run(string(form), func(t *testing.T) {
			data, err := forms[form].Marshal()
			if err != nil {
				t.Fatal(err)
			}
			if string(data) != want {
				t.Errorf("config.yaml is\n%s\nwant\n%s", data, want)
			}
		})
	}
}

func TestParseReadsWhatMarshalWrites(t *testing.T) {
	for form, configuration := range theForms(t) {
		t.Run(string(form), func(t *testing.T) {
			data, err := configuration.Marshal()
			if err != nil {
				t.Fatal(err)
			}
			parsed, err := Parse(data)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(parsed, configuration) {
				t.Errorf("parsed %v, want %v", parsed, configuration)
			}
		})
	}
}

func TestHashIsWhatKubeAPIServerReports(t *testing.T) {
	data := []byte("apiVersion: apiserver.config.k8s.io/v1\n")
	sum := sha256.Sum256(data)
	if got, want := Hash(data), "sha256:"+hex.EncodeToString(sum[:]); got != want {
		t.Errorf("Hash = %q, want %q", got, want)
	}
}

// secretboxEntry is one key of a secretbox provider in config.yaml.
func secretboxEntry(name string, secret []byte) string {
	return "      - name: " + name + "\n        secret: " + base64.StdEncoding.EncodeToString(secret) + "\n"
}

func TestParseRefusesWhatIsNoConfigurationOfAForm(t *testing.T) {
	key := secretboxEntry(KeyName(testSecret(21), created), testSecret(21))
	other := secretboxEntry(KeyName(testSecret(22), created.Add(time.Hour)), testSecret(22))
	secretbox := "  - secretbox:\n      keys:\n" + key
	header := "apiVersion: apiserver.config.k8s.io/v1\nkind: EncryptionConfiguration\nresources:\n"
	withProviders := func(providers string) string {
		return header + "- resources:\n  - '*.*'\n  providers:\n" + providers
	}
	secret := base64.StdEncoding.EncodeToString(testSecret(21))

	for _, tc := range []struct {
		name, data, says string
	}{
		{name: "empty", data: "", says: "EncryptionConfiguration"},
		{name: "not YAML", data: "apiVersion: [" + secret, says: "EncryptionConfiguration"},
		{name: "another kind", data: strings.Replace(withProviders(secretbox), "EncryptionConfiguration", "Secret", 1),
			says: "kind"},
		{name: "another API version", data: strings.Replace(withProviders(secretbox), "/v1\n", "/v1alpha1\n", 1),
			says: "apiVersion"},
		{name: "an unknown field", data: withProviders(secretbox) + "unknown: " + secret + "\n", says: "field"},
		{name: "no entry of resources", data: header, says: "resources"},
		{name: "two entries of resources", data: withProviders(secretbox) + "- resources:\n  - secrets\n  providers:\n" +
			secretbox, says: "resources"},
		{name: "resources other than *.*", data: strings.Replace(withProviders(secretbox), "'*.*'", "secrets", 1),
			says: "*.*"},
		{name: "*.* and another resource", data: strings.Replace(withProviders(secretbox), "'*.*'",
			"'*.*'\n  - secrets", 1), says: "*.*"},
		{name: "no provider", data: withProviders(""), says: "provider"},
		{name: "identity alone", data: withProviders("  - identity: {}\n"), says: "form"},
		{name: "another provider", data: withProviders(strings.Replace(secretbox, "secretbox", "aescbc", 1)),
			says: "aescbc"},
		{name: "a provider with two kinds", data: withProviders("  - identity: {}\n    secretbox:\n      keys:\n" + key),
			says: "provider"},
		{name: "two secretbox providers", data: withProviders(secretbox + "  - secretbox:\n      keys:\n" + other),
			says: "form"},
		{name: "identity twice", data: withProviders("  - identity: {}\n" + secretbox + "  - identity: {}\n"),
			says: "form"},
		{name: "secretbox without keys", data: withProviders("  - secretbox:\n      keys: []\n"), says: "key"},
		{name: "ReadKey with two keys", data: withProviders("  - identity: {}\n" + secretbox + other), says: "form"},
		{name: "WriteKey with two keys", data: withProviders(secretbox + other + "  - identity: {}\n"), says: "form"},
		{name: "a key that is no base64", data: withProviders("  - secretbox:\n      keys:\n      - name: " +
			KeyName(testSecret(21), created) + "\n        secret: '" + secret + "!'\n"), says: "base64"},
		{name: "a key of 16 bytes", data: withProviders("  - secretbox:\n      keys:\n" +
			secretboxEntry(KeyName(testSecret(21)[:16], created), testSecret(21)[:16])), says: "32 bytes"},
		{name: "a key under the name of another key", data: withProviders("  - secretbox:\n      keys:\n" +
			secretboxEntry(KeyName(testSecret(22), created), testSecret(21))), says: Fingerprint(testSecret(21))},
		{name: "a key under a name that is not of the form of CP-211", data: withProviders("  - secretbox:\n" +
			"      keys:\n" + secretboxEntry("key1", testSecret(21))), says: "key1"},
		{name: "a key without a name", data: withProviders("  - secretbox:\n      keys:\n" +
			secretboxEntry("", testSecret(21))), says: "name"},
		{name: "a key twice", data: withProviders("  - secretbox:\n      keys:\n" + key + key), says: "twice"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Parse([]byte(tc.data))
			if err == nil {
				t.Fatal("the configuration was accepted")
			}
			if !strings.Contains(err.Error(), tc.says) {
				t.Errorf("the error %q does not say %q", err, tc.says)
			}
			assertNoSecret(t, "the error", err.Error(), 21, 22)
		})
	}
}

func TestAConfigurationPrintsTheNamesOfItsKeysOnly(t *testing.T) {
	for form, configuration := range theForms(t) {
		for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%x", "%d"} {
			got := sprintf(verb, configuration)
			assertNoSecret(t, string(form)+" printed with "+verb, got, 11, 12, 13)
			if !strings.Contains(got, string(form)) {
				t.Errorf("%s printed with %s is %q, without its form", form, verb, got)
			}
			for _, name := range configuration.KeyNames() {
				if !strings.Contains(got, name) {
					t.Errorf("%s printed with %s is %q, without the key %s", form, verb, got, name)
				}
			}
			// fmt cannot call Format on a value in an unexported field, and prints what the value holds.
			got = sprintf(verb, struct{ configuration Configuration }{configuration: configuration})
			assertNoSecret(t, string(form)+" in an unexported field printed with "+verb, got, 11, 12, 13)
		}
	}
}
