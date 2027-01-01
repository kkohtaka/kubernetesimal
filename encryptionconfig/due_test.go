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
	"fmt"
	"testing"
	"time"
)

// nameWithFingerprint returns the name of a key that was created at the time of created, with a fingerprint.
func nameWithFingerprint(fingerprint string) string {
	return created.Format("20060102150405") + "-" + fingerprint
}

func TestDueTimeIsBetweenTheIntervalAndElevenTenthsOfItAfterTheCreationTime(t *testing.T) {
	for _, interval := range []time.Duration{168 * time.Hour, 2160 * time.Hour, 8760 * time.Hour, 200*time.Hour + 30*time.Minute + 15*time.Second} {
		for _, tc := range []struct {
			fingerprint string
			offset      time.Duration
		}{
			{fingerprint: "0000000000000000", offset: 0},
			{fingerprint: "8000000000000000", offset: (interval / 20).Truncate(time.Second)},
			{fingerprint: "ffffffffffffffff", offset: (interval/10 - 1).Truncate(time.Second)},
		} {
			t.Run(fmt.Sprintf("[CP-231] an interval of %v and the fingerprint %s", interval, tc.fingerprint), func(t *testing.T) {
				name := nameWithFingerprint(tc.fingerprint)
				due, err := DueTime(name, interval, nil)
				if err != nil {
					t.Fatal(err)
				}
				if want := created.Add(interval + tc.offset); !due.Equal(want) {
					t.Errorf("the rotation is due at %v, want %v", due, want)
				}
				if due.Before(created.Add(interval)) || !due.Before(created.Add(interval+interval/10)) {
					t.Errorf("the rotation is due at %v, not from the interval to less than eleven tenths of it", due)
				}
				spread, err := Spread(name, interval)
				if err != nil {
					t.Fatal(err)
				}
				if spread != tc.offset {
					t.Errorf("the spread is %v, want %v", spread, tc.offset)
				}
			})
		}
	}
}

func TestDueTimeIsTheSameForAKeyEveryTime(t *testing.T) {
	t.Run("[CP-231] the due time of a key is taken from its name alone", func(t *testing.T) {
		name := testKey(t, 51, created).Name()
		first, err := DueTime(name, 2160*time.Hour, nil)
		if err != nil {
			t.Fatal(err)
		}
		for range 3 {
			again, err := DueTime(name, 2160*time.Hour, nil)
			if err != nil {
				t.Fatal(err)
			}
			if !again.Equal(first) {
				t.Fatalf("the rotation of the same key is due at %v and at %v", first, again)
			}
		}
	})
}

func TestDueTimesOfKeysThatWereCreatedTogetherAreSpreadOverATenthOfTheInterval(t *testing.T) {
	t.Run("[CP-231] a thousand keys of one second", func(t *testing.T) {
		const interval = 2160 * time.Hour
		// The window of a tenth of the interval, cut into ten parts, and how many keys are due in each.
		var parts [10]int
		for i := range 1000 {
			// The fingerprints of a thousand keys, as the SHA-256 of their bytes gives them.
			name := nameWithFingerprint(Fingerprint([]byte(fmt.Sprint(i))))
			due, err := DueTime(name, interval, nil)
			if err != nil {
				t.Fatal(err)
			}
			offset := due.Sub(created.Add(interval))
			if offset < 0 || offset >= interval/10 {
				t.Fatalf("the key %s is due %v after the interval, outside of a tenth of it", name, offset)
			}
			parts[offset*10/(interval/10)]++
		}
		for i, n := range parts {
			// 100 are expected in each part; fewer than 50 would be a spread that bunches the rotations.
			if n < 50 {
				t.Errorf("%d of 1000 keys are due in the part %d of the window of a tenth of the interval: %v", n, i, parts)
			}
		}
	})
}

func TestDueTimeWithRotateKeysOlderThan(t *testing.T) {
	const interval = 2160 * time.Hour
	name := nameWithFingerprint("8000000000000000")
	scheduled := created.Add(interval + interval/20)
	at := func(d time.Duration) *time.Time {
		t := created.Add(d)
		return &t
	}
	for _, tc := range []struct {
		name                string
		rotateKeysOlderThan *time.Time
		want                time.Time
	}{
		{name: "without the field", want: scheduled},
		{name: "a day before the creation time", rotateKeysOlderThan: at(-24 * time.Hour), want: scheduled},
		{name: "a second before the creation time", rotateKeysOlderThan: at(-time.Second), want: scheduled},
		{name: "at the creation time", rotateKeysOlderThan: at(0), want: scheduled},
		{name: "half a second after the creation time", rotateKeysOlderThan: at(500 * time.Millisecond),
			want: created.Add(500 * time.Millisecond)},
		{name: "a second after the creation time", rotateKeysOlderThan: at(time.Second), want: created.Add(time.Second)},
		{name: "a week after the creation time", rotateKeysOlderThan: at(168 * time.Hour),
			want: created.Add(168 * time.Hour)},
		{name: "at the scheduled time", rotateKeysOlderThan: &scheduled, want: scheduled},
		{name: "after the scheduled time", rotateKeysOlderThan: at(interval + interval/10), want: scheduled},
	} {
		t.Run("[CP-231] "+tc.name, func(t *testing.T) {
			due, err := DueTime(name, interval, tc.rotateKeysOlderThan)
			if err != nil {
				t.Fatal(err)
			}
			if !due.Equal(tc.want) {
				t.Errorf("the rotation is due at %v, want %v", due, tc.want)
			}
		})
	}
}

func TestTheSameRotateKeysOlderThanAsksForNothingOnceTheKeyOfTheRotationExists(t *testing.T) {
	const interval = 2160 * time.Hour
	requested := created.Add(24 * time.Hour)
	for _, tc := range []struct {
		name    string
		created time.Time
	}{
		{name: "a key that was created in the second of the field", created: requested.Add(900 * time.Millisecond)},
		{name: "a key that was created a minute later", created: requested.Add(time.Minute)},
	} {
		t.Run("[CP-231] "+tc.name, func(t *testing.T) {
			key := testKey(t, 52, tc.created)
			due, err := DueTime(key.Name(), interval, &requested)
			if err != nil {
				t.Fatal(err)
			}
			if !due.After(key.Created().Add(interval - time.Second)) {
				t.Errorf("the rotation of the new key is due at %v, not by its interval", due)
			}
		})
	}
}

func TestDueTimeRefusesWhatIsNoNameOrNoInterval(t *testing.T) {
	for _, tc := range []struct {
		name     string
		key      string
		interval time.Duration
	}{
		{name: "a name that is not of the form of CP-211", key: "key1", interval: 2160 * time.Hour},
		{name: "an empty name", key: "", interval: 2160 * time.Hour},
		{name: "an interval of zero", key: nameWithFingerprint("8000000000000000")},
		{name: "a negative interval", key: nameWithFingerprint("8000000000000000"), interval: -time.Hour},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if due, err := DueTime(tc.key, tc.interval, nil); err == nil {
				t.Errorf("the rotation is due at %v", due)
			}
			if spread, err := Spread(tc.key, tc.interval); err == nil {
				t.Errorf("the spread is %v", spread)
			}
		})
	}
}
