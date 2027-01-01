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
	"fmt"
	"time"

	clientv3 "go.etcd.io/etcd/client/v3"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// ValuePrefixLength is the number of the first bytes of a value that Values returns, which is enough for the prefix
// k8s:enc:secretbox:v1:<name of a key>: that the API server writes before a value that it encrypted.
const ValuePrefixLength = 64

// valuesTimeout is how long a request for a page of values may take. A page is about 4 MiB, and at most MaxPageSize.
const valuesTimeout = 30 * time.Second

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
	if limit <= 0 {
		return ValuesPage{}, fmt.Errorf("the limit of a page of values is %d, not positive", limit)
	}
	if from == "" {
		from = prefix
	}
	client, err := newClient(fmt.Sprintf("https://%s", address), tlsConfig, func(config *clientv3.Config) {
		config.MaxCallRecvMsgSize = MaxPageSize
	})
	if err != nil {
		return ValuesPage{}, fmt.Errorf("unable to create an etcd client: %w", err)
	}
	defer func() { _ = client.Close() }()

	getCtx, cancel := context.WithTimeout(ctx, valuesTimeout)
	defer cancel()
	resp, err := client.Get(getCtx, from,
		clientv3.WithRange(clientv3.GetPrefixRangeEnd(prefix)),
		clientv3.WithLimit(limit),
		clientv3.WithSort(clientv3.SortByKey, clientv3.SortAscend),
	)
	if err != nil {
		if status.Code(err) == codes.ResourceExhausted {
			return ValuesPage{}, fmt.Errorf("%w: %w", ErrPageTooLarge, err)
		}
		return ValuesPage{}, fmt.Errorf("unable to read the values under %s from %s: %w", prefix, address, err)
	}

	page := ValuesPage{Values: make([]Value, 0, len(resp.Kvs))}
	for _, kv := range resp.Kvs {
		// A copy of the first bytes, so that nothing refers to the value after this returns.
		first := kv.Value[:min(len(kv.Value), ValuePrefixLength)]
		page.Values = append(page.Values, Value{
			Key:    string(kv.Key),
			Prefix: append(make([]byte, 0, len(first)), first...),
			Size:   len(kv.Value),
		})
		page.Bytes += int64(len(kv.Key) + len(kv.Value))
	}
	if resp.More && len(resp.Kvs) > 0 {
		page.Next = string(resp.Kvs[len(resp.Kvs)-1].Key) + "\x00"
	}
	return page, nil
}
