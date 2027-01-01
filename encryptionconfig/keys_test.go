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
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"strings"
	"testing"
	"time"
)

// created is the creation time of the first test key. The keys of the tests are named for it and for later times.
var created = time.Date(2026, 12, 30, 10, 15, 0, 0, time.UTC)

// testSecret returns the 32 bytes of a test key, a pattern that no random number generator gives and that differs for
// each seed.
func testSecret(seed byte) []byte {
	secret := make([]byte, KeySize)
	for i := range secret {
		secret[i] = seed ^ byte(i*7)
	}
	return secret
}

// testKey returns the test key of a seed, created at a time, through NewKey.
func testKey(t *testing.T, seed byte, at time.Time) Key {
	t.Helper()
	key, err := NewKey(bytes.NewReader(testSecret(seed)), at)
	if err != nil {
		t.Fatalf("NewKey: %v", err)
	}
	return key
}

// assertNoSecret fails when text holds the bytes of a key of one of the seeds in any form that the package could print
// them in: raw, in base64, or in hexadecimal.
func assertNoSecret(t *testing.T, what, text string, seeds ...byte) {
	t.Helper()
	for _, seed := range seeds {
		secret := testSecret(seed)
		for form, encoded := range map[string]string{
			"raw":              string(secret),
			"base64":           base64.StdEncoding.EncodeToString(secret),
			"base64 unpadded":  base64.RawStdEncoding.EncodeToString(secret),
			"base64 URL":       base64.URLEncoding.EncodeToString(secret),
			"hexadecimal":      hex.EncodeToString(secret),
			"a part in base64": base64.StdEncoding.EncodeToString(secret)[:16],
			"a part in hex":    hex.EncodeToString(secret)[:16],
			"decimal":          strings.Trim(fmt.Sprintf("%d", secret), "[]"),
			"Go syntax":        strings.TrimPrefix(fmt.Sprintf("%#v", secret), "[]byte"),
			"Go syntax, array": strings.TrimPrefix(fmt.Sprintf("%#v", [KeySize]byte(secret)), "[32]uint8"),
		} {
			if strings.Contains(text, encoded) {
				t.Errorf("%s holds the key of seed %d (%s): %q", what, seed, form, text)
			}
		}
	}
}

func TestNewKeyIsNamedForItsTimeAndItsFingerprint(t *testing.T) {
	at := time.Date(2026, 12, 30, 19, 15, 0, 123456789, time.FixedZone("JST", 9*60*60))
	key := testKey(t, 1, at)
	sum := sha256.Sum256(testSecret(1))
	want := "20261230101500-" + hex.EncodeToString(sum[:])[:16]
	if key.Name() != want {
		t.Errorf("the key is named %q, want %q: the time in UTC to the second, and 16 digits of its SHA-256", key.Name(), want)
	}
	if !bytes.Equal(key.bytes(), testSecret(1)) {
		t.Error("the key does not hold the bytes that were read")
	}
	if !key.Created().Equal(time.Date(2026, 12, 30, 10, 15, 0, 0, time.UTC)) {
		t.Errorf("the key was created at %v, want the time of its name", key.Created())
	}
	if got := KeyName(testSecret(1), at); got != want {
		t.Errorf("KeyName = %q, want %q", got, want)
	}
	if got := Fingerprint(testSecret(1)); got != hex.EncodeToString(sum[:])[:16] {
		t.Errorf("Fingerprint = %q, want the first 16 hexadecimal digits of the SHA-256", got)
	}
}

func TestNewKeyReadsThirtyTwoBytes(t *testing.T) {
	random := bytes.NewReader(append(testSecret(2), testSecret(3)...))
	first, err := NewKey(random, created)
	if err != nil {
		t.Fatal(err)
	}
	second, err := NewKey(random, created)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(first.bytes(), testSecret(2)) || !bytes.Equal(second.bytes(), testSecret(3)) {
		t.Error("each key is not the next 32 bytes of the random number generator")
	}
	if first.Name() == second.Name() {
		t.Error("two keys of the same time have the same name")
	}
}

func TestNewKeyFailsWhenTheRandomNumberGeneratorGivesTooFewBytes(t *testing.T) {
	_, err := NewKey(bytes.NewReader(testSecret(4)[:31]), created)
	if err == nil {
		t.Fatal("a key was created from 31 bytes")
	}
	assertNoSecret(t, "the error", err.Error(), 4)
}

func TestParseKeyName(t *testing.T) {
	createdAt, fingerprint, err := ParseKeyName("20261230101500-3f9a1c0b7d2e4a55")
	if err != nil {
		t.Fatal(err)
	}
	if !createdAt.Equal(created) || createdAt.Location() != time.UTC {
		t.Errorf("the creation time is %v, want %v in UTC", createdAt, created)
	}
	if fingerprint != "3f9a1c0b7d2e4a55" {
		t.Errorf("the fingerprint is %q", fingerprint)
	}

	for _, name := range []string{
		"",
		"20261230101500",
		"20261230101500-",
		"20261230101500-3f9a1c0b7d2e4a5",
		"20261230101500-3f9a1c0b7d2e4a555",
		"20261230101500-3F9A1C0B7D2E4A55",
		"20261230101500-3f9a1c0b7d2e4g55",
		"2026123010150-3f9a1c0b7d2e4a55",
		"202612301015000-3f9a1c0b7d2e4a55",
		"20261330101500-3f9a1c0b7d2e4a55",
		"20261230251500-3f9a1c0b7d2e4a55",
		"20261230101500_3f9a1c0b7d2e4a55",
		" 20261230101500-3f9a1c0b7d2e4a55",
		"key1",
	} {
		if _, _, err := ParseKeyName(name); err == nil {
			t.Errorf("the name %q was accepted", name)
		}
	}
}

func TestANewKeyOfAConfigurationIsLaterThanEveryKeyOfIt(t *testing.T) {
	earlier := testKey(t, 5, created)
	latest := testKey(t, 6, created.Add(time.Hour))
	configuration, err := Encrypted(earlier, latest)
	if err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name    string
		now     time.Time
		allowed bool
	}{
		{name: "a second after the latest key", now: created.Add(time.Hour + time.Second), allowed: true},
		{name: "a day after the latest key", now: created.Add(25 * time.Hour), allowed: true},
		{name: "in the second of the latest key", now: created.Add(time.Hour + 999*time.Millisecond)},
		{name: "at the time of the latest key", now: created.Add(time.Hour)},
		{name: "between the two keys, as after the clock went back", now: created.Add(time.Minute)},
		{name: "before every key", now: created.Add(-time.Hour)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			key, err := configuration.NewKey(bytes.NewReader(testSecret(7)), tc.now)
			if !tc.allowed {
				if err == nil {
					t.Fatalf("the key %s was created", key.Name())
				}
				if !strings.Contains(err.Error(), ErrClockBehind.Error()) {
					t.Errorf("the error %q does not say that the clock is behind", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !key.Created().After(latest.Created()) {
				t.Errorf("the key was created at %v, not later than %v", key.Created(), latest.Created())
			}
		})
	}
}

func TestAKeyPrintsAsItsNameOnly(t *testing.T) {
	key := testKey(t, 8, created)
	for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q", "%x", "%X", "%d"} {
		got := sprintf(verb, key)
		assertNoSecret(t, "the key printed with "+verb, got, 8)
		if !strings.Contains(got, key.Name()) {
			t.Errorf("the key printed with %s is %q, without its name", verb, got)
		}
	}
	for _, verb := range []string{"%v", "%+v", "%#v"} {
		got := sprintf(verb, struct{ Keys []Key }{Keys: []Key{key}})
		assertNoSecret(t, "a struct with the key printed with "+verb, got, 8)
	}
	// fmt cannot call Format on a value in an unexported field, and prints what the value holds.
	for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%x", "%d"} {
		got := sprintf(verb, struct{ key Key }{key: key})
		assertNoSecret(t, "a struct with the key in an unexported field printed with "+verb, got, 8)
		got = sprintf(verb, struct{ keys []Key }{keys: []Key{key}})
		assertNoSecret(t, "a struct with the key in an unexported list printed with "+verb, got, 8)
	}
	marshaled, err := key.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	if string(marshaled) != `"`+key.Name()+`"` {
		t.Errorf("the key marshals as %s, want its name", marshaled)
	}
	if key.MarshalLog() != key.Name() {
		t.Errorf("the key logs as %v, want its name", key.MarshalLog())
	}
}
