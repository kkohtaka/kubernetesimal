/*
MIT License

Copyright (c) 2026 Kazumasa Kohtaka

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

package intconv_test

import (
	"math"
	"testing"

	"github.com/kkohtaka/kubernetesimal/intconv"
)

func TestClampToInt32(t *testing.T) {
	for _, tc := range []struct {
		in   int
		want int32
	}{
		{in: 0, want: 0},
		{in: 3, want: 3},
		{in: -3, want: -3},
		{in: math.MaxInt32, want: math.MaxInt32},
		{in: math.MinInt32, want: math.MinInt32},
		{in: math.MaxInt32 + 1, want: math.MaxInt32},
		{in: math.MinInt32 - 1, want: math.MinInt32},
	} {
		if got := intconv.ClampToInt32(tc.in); got != tc.want {
			t.Errorf("ClampToInt32(%d) = %d, want %d", tc.in, got, tc.want)
		}
	}
}
