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
	"reflect"
	"strings"
	"testing"
	"time"
)

// rotationKeys returns four keys, each created an hour after the one before.
func rotationKeys(t *testing.T) (Key, Key, Key, Key) {
	t.Helper()
	return testKey(t, 41, created), testKey(t, 42, created.Add(time.Hour)),
		testKey(t, 43, created.Add(2*time.Hour)), testKey(t, 44, created.Add(3*time.Hour))
}

func encrypted(t *testing.T, writeKey Key, readKeys ...Key) Configuration {
	t.Helper()
	configuration, err := Encrypted(writeKey, readKeys...)
	if err != nil {
		t.Fatal(err)
	}
	return configuration
}

func TestCheckStepLetsOnlyTheNextFormsOfTheTableFollow(t *testing.T) {
	a, b, c, d := rotationKeys(t)
	for _, tc := range []struct {
		name     string
		from, to Configuration
		allowed  bool
	}{
		{name: "ReadKey to WriteKey with its key", from: ReadKey(a), to: WriteKey(a), allowed: true},
		{name: "ReadKey to WriteKey with another key", from: ReadKey(a), to: WriteKey(b)},
		{name: "ReadKey to Encrypted", from: ReadKey(a), to: encrypted(t, a)},
		{name: "ReadKey to itself", from: ReadKey(a), to: ReadKey(a)},
		{name: "WriteKey to Encrypted with its key", from: WriteKey(a), to: encrypted(t, a), allowed: true},
		{name: "WriteKey back to ReadKey", from: WriteKey(a), to: ReadKey(a)},
		{name: "WriteKey to Encrypted with another key", from: WriteKey(a), to: encrypted(t, b)},
		{name: "WriteKey to Encrypted with a key more", from: WriteKey(a), to: encrypted(t, a, b)},
		{name: "Encrypted back to WriteKey", from: encrypted(t, a), to: WriteKey(a)},
		{name: "Encrypted back to ReadKey", from: encrypted(t, a), to: ReadKey(a)},
		{name: "Encrypted to itself", from: encrypted(t, a, b), to: encrypted(t, a, b)},

		{name: "a new key as the last read key", from: encrypted(t, a), to: encrypted(t, a, b), allowed: true},
		{name: "a new key after read keys", from: encrypted(t, b, a), to: encrypted(t, b, a, c), allowed: true},
		{name: "a new key that is not later than the write key", from: encrypted(t, b), to: encrypted(t, b, a)},
		{name: "a new key that is not later than a read key", from: encrypted(t, a, c), to: encrypted(t, a, c, b)},
		{name: "a new key before the read keys", from: encrypted(t, a, b), to: encrypted(t, a, c, b)},
		{name: "a new key as the write key", from: encrypted(t, a), to: encrypted(t, b, a)},
		{name: "two new keys", from: encrypted(t, a), to: encrypted(t, a, b, c)},

		{name: "the last read key to the front", from: encrypted(t, a, b), to: encrypted(t, b, a), allowed: true},
		{name: "the last read key to the front, of three", from: encrypted(t, b, a, c), to: encrypted(t, c, b, a),
			allowed: true},
		{name: "the last read key to the front, which is earlier than the write key", from: encrypted(t, b, a),
			to: encrypted(t, a, b)},
		{name: "a read key that is not the last to the front", from: encrypted(t, a, c, b), to: encrypted(t, c, a, b)},
		{name: "the last read key to the front, with the earlier write key last", from: encrypted(t, a, b, c),
			to: encrypted(t, c, b, a)},
		{name: "the last read key to the front, without the earlier write key", from: encrypted(t, a, b),
			to: encrypted(t, b)},

		{name: "without a read key", from: encrypted(t, b, a), to: encrypted(t, b), allowed: true},
		{name: "without one of two read keys", from: encrypted(t, c, a, b), to: encrypted(t, c, b), allowed: true},
		{name: "without every read key", from: encrypted(t, c, a, b), to: encrypted(t, c), allowed: true},
		{name: "without the key of a rotation", from: encrypted(t, a, b), to: encrypted(t, a), allowed: true},
		{name: "without the write key", from: encrypted(t, b, a), to: encrypted(t, a)},
		{name: "without a read key, in another order", from: encrypted(t, d, a, b, c), to: encrypted(t, d, c, b)},
		{name: "a read key for another one", from: encrypted(t, b, a), to: encrypted(t, b, c)},
		{name: "without a read key and with a new one", from: encrypted(t, c, a, b), to: encrypted(t, c, b, d)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := CheckStep(tc.from, tc.to)
			if tc.allowed && err != nil {
				t.Errorf("the step from %v to %v was refused: %v", tc.from, tc.to, err)
			}
			if !tc.allowed && err == nil {
				t.Errorf("the step from %v to %v was allowed", tc.from, tc.to)
			}
			if err != nil {
				assertNoSecret(t, "the error", err.Error(), 41, 42, 43, 44)
			}
		})
	}
}

func TestEachStepGivesTheNextForm(t *testing.T) {
	a, b, c, _ := rotationKeys(t)
	for _, tc := range []struct {
		name string
		from Configuration
		step func(Configuration) (Configuration, error)
		want Configuration
	}{
		{name: "WithWriteKey", from: ReadKey(a), step: Configuration.WithWriteKey, want: WriteKey(a)},
		{name: "WithoutIdentity", from: WriteKey(a), step: Configuration.WithoutIdentity, want: encrypted(t, a)},
		{name: "WithNewReadKey", from: encrypted(t, b, a),
			step: func(from Configuration) (Configuration, error) { return from.WithNewReadKey(c) },
			want: encrypted(t, b, a, c)},
		{name: "WithLastReadKeyAsWriteKey", from: encrypted(t, b, a, c), step: Configuration.WithLastReadKeyAsWriteKey,
			want: encrypted(t, c, b, a)},
		{name: "WithoutReadKeys", from: encrypted(t, c, a, b),
			step: func(from Configuration) (Configuration, error) { return from.WithoutReadKeys(a.Name(), b.Name()) },
			want: encrypted(t, c)},
		{name: "WithoutReadKeys, one", from: encrypted(t, c, a, b),
			step: func(from Configuration) (Configuration, error) { return from.WithoutReadKeys(a.Name()) },
			want: encrypted(t, c, b)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := tc.step(tc.from)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("the step gives %v, want %v", got, tc.want)
			}
			if err := CheckStep(tc.from, got); err != nil {
				t.Errorf("CheckStep refuses the step: %v", err)
			}
		})
	}
}

func TestAStepRefusesAFormThatItDoesNotFollow(t *testing.T) {
	a, b, c, _ := rotationKeys(t)
	for _, tc := range []struct {
		name string
		from Configuration
		step func(Configuration) (Configuration, error)
	}{
		{name: "WithWriteKey of WriteKey", from: WriteKey(a), step: Configuration.WithWriteKey},
		{name: "WithWriteKey of Encrypted", from: encrypted(t, a), step: Configuration.WithWriteKey},
		{name: "WithoutIdentity of ReadKey", from: ReadKey(a), step: Configuration.WithoutIdentity},
		{name: "WithoutIdentity of Encrypted", from: encrypted(t, a), step: Configuration.WithoutIdentity},
		{name: "WithNewReadKey of WriteKey", from: WriteKey(a),
			step: func(from Configuration) (Configuration, error) { return from.WithNewReadKey(b) }},
		{name: "WithNewReadKey of an earlier key", from: encrypted(t, b),
			step: func(from Configuration) (Configuration, error) { return from.WithNewReadKey(a) }},
		{name: "WithNewReadKey of a key that it has", from: encrypted(t, a, b),
			step: func(from Configuration) (Configuration, error) { return from.WithNewReadKey(b) }},
		{name: "WithLastReadKeyAsWriteKey without a read key", from: encrypted(t, a),
			step: Configuration.WithLastReadKeyAsWriteKey},
		{name: "WithLastReadKeyAsWriteKey of an earlier key", from: encrypted(t, b, a),
			step: Configuration.WithLastReadKeyAsWriteKey},
		{name: "WithLastReadKeyAsWriteKey of WriteKey", from: WriteKey(a),
			step: Configuration.WithLastReadKeyAsWriteKey},
		{name: "WithoutReadKeys of the write key", from: encrypted(t, b, a),
			step: func(from Configuration) (Configuration, error) { return from.WithoutReadKeys(b.Name()) }},
		{name: "WithoutReadKeys of a key that it does not have", from: encrypted(t, b, a),
			step: func(from Configuration) (Configuration, error) { return from.WithoutReadKeys(c.Name()) }},
		{name: "WithoutReadKeys of no key", from: encrypted(t, b, a),
			step: func(from Configuration) (Configuration, error) { return from.WithoutReadKeys() }},
		{name: "WithoutReadKeys of WriteKey", from: WriteKey(a),
			step: func(from Configuration) (Configuration, error) { return from.WithoutReadKeys(a.Name()) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := tc.step(tc.from)
			if err == nil {
				t.Fatalf("the step gives %v", got)
			}
			assertNoSecret(t, "the error", err.Error(), 41, 42, 43)
		})
	}
}

func TestEncryptedRefusesAKeyTwice(t *testing.T) {
	a, b, _, _ := rotationKeys(t)
	if _, err := Encrypted(a, b, a); err == nil {
		t.Error("a configuration with a key twice was built")
	}
	if _, err := Encrypted(Key{}); err == nil {
		t.Error("a configuration with a key without a name was built")
	}
}

func TestRetiredKeysInTheAnnotation(t *testing.T) {
	a, b, c, _ := rotationKeys(t)
	if got := ParseRetiredKeys(""); len(got) != 0 {
		t.Errorf("an empty annotation names %v", got)
	}
	if got, want := ParseRetiredKeys(a.Name()+","+b.Name()+",,"+a.Name()+", "+c.Name()),
		[]string{a.Name(), b.Name(), c.Name()}; !reflect.DeepEqual(got, want) {
		t.Errorf("the annotation names %v, want %v", got, want)
	}
	if got := FormatRetiredKeys(nil); got != "" {
		t.Errorf("no retired key gives the annotation %q, want none", got)
	}
	if got, want := FormatRetiredKeys([]string{a.Name(), b.Name()}), a.Name()+","+b.Name(); got != want {
		t.Errorf("the annotation is %q, want %q", got, want)
	}
	if got := ParseRetiredKeys(FormatRetiredKeys([]string{b.Name(), a.Name()})); !reflect.DeepEqual(got,
		[]string{b.Name(), a.Name()}) {
		t.Errorf("the annotation does not keep the names and their order: %v", got)
	}
}

func TestWhichKeyCanBeRetired(t *testing.T) {
	a, b, c, d := rotationKeys(t)
	configuration := encrypted(t, c, a, b, d)
	for _, tc := range []struct {
		name          string
		configuration Configuration
		key           string
		allowed       bool
	}{
		{name: "a read key that is earlier than the write key", configuration: configuration, key: a.Name(),
			allowed: true},
		{name: "another one", configuration: configuration, key: b.Name(), allowed: true},
		{name: "the write key", configuration: configuration, key: c.Name()},
		{name: "a read key that is later than the write key", configuration: configuration, key: d.Name()},
		{name: "a key that the configuration does not have", configuration: encrypted(t, c, a), key: b.Name()},
		{name: "the key of ReadKey", configuration: ReadKey(a), key: a.Name()},
		{name: "the key of WriteKey", configuration: WriteKey(a), key: a.Name()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.configuration.CanRetire(tc.key)
			if tc.allowed != (err == nil) {
				t.Errorf("CanRetire(%s) = %v, want allowed %t", tc.key, err, tc.allowed)
			}
			if err != nil {
				assertNoSecret(t, "the error", err.Error(), 41, 42, 43, 44)
			}
		})
	}
}

func TestKeysInUseAreTheKeysThatAreNotRetired(t *testing.T) {
	a, b, c, d := rotationKeys(t)
	configuration := encrypted(t, c, a, b, d)
	for _, tc := range []struct {
		name    string
		retired []string
		want    []string
	}{
		{name: "none retired", want: []string{c.Name(), a.Name(), b.Name(), d.Name()}},
		{name: "one retired", retired: []string{a.Name()}, want: []string{c.Name(), b.Name(), d.Name()}},
		{name: "two retired, in another order", retired: []string{b.Name(), a.Name()},
			want: []string{c.Name(), d.Name()}},
		{name: "a retired key that the configuration does not have", retired: []string{"20250101000000-0000000000000000"},
			want: []string{c.Name(), a.Name(), b.Name(), d.Name()}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := configuration.KeysInUse(tc.retired); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("the keys in use are %v, want %v", got, tc.want)
			}
		})
	}
	if got := ReadKey(a).KeysInUse(nil); !reflect.DeepEqual(got, []string{a.Name()}) {
		t.Errorf("the keys in use of ReadKey are %v", got)
	}
	if !strings.Contains(sprintf("%v", configuration.KeysInUse(nil)), d.Name()) {
		t.Error("the key of a rotation is not in use")
	}
}
