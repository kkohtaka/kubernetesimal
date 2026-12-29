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

// Package operatorlog names the files in which the end-to-end tests keep the log of a Pod of the operator before
// something may replace the Pod.
//
// The name is made from the name of the test, and the names of subtests are long: a name of more than 255 bytes is
// refused by the file system, and the log was lost (issue #702). So a name is cut to MaxFileNameLength bytes, and a
// name that is cut ends with a hash of what it was made from, so that different tests keep different names.
package operatorlog

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"strings"
	"time"
)

const (
	// Prefix begins the name of every file of a kept log, so that none can be taken for a file "operator-<pod>.log"
	// that the main workflow and hack/e2e/local.sh write for the Pods that are left.
	Prefix = "replaced-"
	// MaxFileNameLength is the length in bytes up to which FileName returns a name. 255 bytes is the longest name that
	// ext4, XFS, Btrfs, tmpfs, overlayfs, and APFS take, and NTFS takes 255 characters. A name is made only of ASCII
	// characters, so its bytes are its characters.
	MaxFileNameLength = 255
	// hashLength is the number of hexadecimal digits of the hash that ends a name that was cut.
	hashLength = 16
	// minTestLength is the least of the name of the test that a name keeps when only the name of the test is cut.
	minTestLength = 32
)

var unsafe = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

func clean(s string) string { return strings.Trim(unsafe.ReplaceAllString(s, "_"), "_") }

// FileName returns the name of the file of the log of a Pod of the operator: when it began to be kept, its number in
// this run of the tests, the test, why it is kept, and the Pod, so that the files sort in the order in which they
// were kept, also over the groups of hack/e2e/shards, which each run in a process of their own.
//
// A name longer than MaxFileNameLength is cut to that length. The name of the test is cut first, and why and the Pod
// are kept; only when they leave too little of the name of the test is the end of all three cut. Either way, the name
// then ends with a hash of the test, why, and the Pod, before ".log".
func FileName(at time.Time, number int32, test, why, pod string) string {
	head := fmt.Sprintf("%s%s-%02d-", Prefix, at.UTC().Format("20060102T150405Z"), number)
	cleanTest, tail := clean(test), "-"+clean(why)+"-"+clean(pod)
	if name := head + cleanTest + tail + ".log"; len(name) <= MaxFileNameLength {
		return name
	}
	sum := sha256.Sum256([]byte(strings.Join([]string{test, why, pod}, "\x00")))
	end := "-" + hex.EncodeToString(sum[:])[:hashLength] + ".log"
	if room := MaxFileNameLength - len(head) - len(tail) - len(end); room >= minTestLength {
		return head + cleanTest[:room] + tail + end
	}
	body := cleanTest + tail
	return head + body[:MaxFileNameLength-len(head)-len(end)] + end
}
