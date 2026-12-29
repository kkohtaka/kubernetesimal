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

package etcdrelease_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/kkohtaka/kubernetesimal/etcdrelease"
)

func TestCompareVersionsComparesTheirPartsAsNumbers(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want int
	}{
		{"3.5.9", "3.5.10", -1},
		{"3.5.10", "3.5.9", 1},
		{"3.5.37", "3.6.0", -1},
		{"3.10.0", "3.9.5", 1},
		{"4.0.0", "3.7.5", 1},
		{"3.6.18", "3.6.18", 0},
	} {
		got, ok := etcdrelease.CompareVersions(c.a, c.b)
		assert.True(t, ok, "%s and %s", c.a, c.b)
		assert.Equal(t, c.want, got, "%s and %s", c.a, c.b)
	}
}

func TestCompareVersionsFailsForWhatIsNotAVersion(t *testing.T) {
	for _, c := range [][2]string{
		{"not_decided", "3.6.0"}, {"3.6.0", ""}, {"3.6", "3.6.0"}, {"3.6.0.1", "3.6.0"}, {"v3.6.0", "3.6.0"},
		{"3.6.x", "3.6.0"}, {"3.-1.0", "3.6.0"},
	} {
		_, ok := etcdrelease.CompareVersions(c[0], c[1])
		assert.False(t, ok, "%s and %s", c[0], c[1])
	}
}

func TestMinorVersionIsMajorAndMinor(t *testing.T) {
	minor, ok := etcdrelease.MinorVersion("3.6.18")
	assert.True(t, ok)
	assert.Equal(t, "3.6", minor)

	minor, ok = etcdrelease.MinorVersion("3.10.0")
	assert.True(t, ok)
	assert.Equal(t, "3.10", minor)

	for _, version := range []string{"not_decided", "", "3.6", "v3.6.0"} {
		_, ok := etcdrelease.MinorVersion(version)
		assert.False(t, ok, version)
	}
}
