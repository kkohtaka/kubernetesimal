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
	"errors"
	"math"
	"math/bits"
	"strconv"
	"time"
)

// spreadDivisor makes the spread of a rotation less than a tenth of the interval (CP-231, decision 153).
const spreadDivisor = 10

// Spread returns the offset of the scheduled rotation of the key of a name: the interval times a fraction from 0 to
// less than a tenth that is taken from the fingerprint in the name, in whole seconds.
func Spread(writeKey string, interval time.Duration) (time.Duration, error) {
	if interval <= 0 {
		return 0, errors.New("the interval of the rotation is not positive")
	}
	_, fingerprint, err := ParseKeyName(writeKey)
	if err != nil {
		return 0, err
	}
	// ParseKeyName accepts only 16 hexadecimal digits, which are a number of 64 bits.
	fraction, err := strconv.ParseUint(fingerprint, 16, 64)
	if err != nil {
		return 0, err
	}
	// The window times the fingerprint, divided by 2^64: from 0 to less than the window.
	offset, _ := bits.Mul64(uint64(interval/spreadDivisor), fraction)
	if offset > math.MaxInt64 {
		// Cannot happen: the offset is less than the window, which is a positive Duration.
		return 0, errors.New("the spread of the rotation does not fit a duration")
	}
	return time.Duration(offset).Truncate(time.Second), nil
}

// DueTime returns when a rotation of the write key of a name is due (CP-231): the creation time of the key plus the
// interval plus the spread of the key, or rotateKeysOlderThan when the key was created before it, whichever is
// earlier.
func DueTime(writeKey string, interval time.Duration, rotateKeysOlderThan *time.Time) (time.Time, error) {
	spread, err := Spread(writeKey, interval)
	if err != nil {
		return time.Time{}, err
	}
	created, _, err := ParseKeyName(writeKey)
	if err != nil {
		return time.Time{}, err
	}
	scheduled := created.Add(interval + spread)
	if rotateKeysOlderThan != nil && rotateKeysOlderThan.After(created) && rotateKeysOlderThan.Before(scheduled) {
		return *rotateKeysOlderThan, nil
	}
	return scheduled, nil
}
