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

package etcdclient

import (
	"context"
	"crypto/tls"
	"errors"
)

// ValuePrefixLength is the number of the first bytes of a value that Values returns, which is enough for the prefix
// k8s:enc:secretbox:v1:<name of a key>: that the API server writes before a value that it encrypted.
const ValuePrefixLength = 64

// MaxPageSize is the largest answer to a request for a page that the client accepts, in bytes.
const MaxPageSize = 32 << 20

// Value is a key of etcd with what Values keeps of its value.
type Value struct {
	Key string
	// Prefix is a copy of the first ValuePrefixLength bytes of the value, or of all of it when it is shorter.
	Prefix []byte
	// Size is the size of the value in bytes.
	Size int
}

// ValuesPage is one page of keys that Values read.
type ValuesPage struct {
	// Values are the keys of the page, in their order.
	Values []Value
	// Next is the key to ask for the next page from, or "" when the page was the last one under the prefix.
	Next string
	// Bytes is the size of the keys and the values of the page, in bytes.
	Bytes int64
}

// ErrPageTooLarge says that the answer to a request for a page was larger than MaxPageSize.
var ErrPageTooLarge = errors.New("the answer of etcd is larger than the client accepts")

// IsPageTooLarge reports whether an error says that the answer to a request for a page was too large.
func IsPageTooLarge(err error) bool {
	return errors.Is(err, ErrPageTooLarge)
}

func (c *Client) Values(
	ctx context.Context,
	address string,
	tlsConfig *tls.Config,
	prefix, from string,
	limit int64,
) (ValuesPage, error) {
	return ValuesPage{}, errors.New("not implemented")
}
