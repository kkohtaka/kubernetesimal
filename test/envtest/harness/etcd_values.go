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

package harness

import (
	"context"
	"crypto/tls"
	"errors"
	"slices"
	"strings"

	"github.com/kkohtaka/kubernetesimal/etcdclient"
)

// Values serves a page of the keys and the values that PutValue put there for the address, as etcd would: at most
// limit keys under the prefix, from the key from on, in the order of the keys.
func (c *FakeEtcdClient) Values(
	ctx context.Context,
	address string,
	tlsConfig *tls.Config,
	prefix, from string,
	limit int64,
) (etcdclient.ValuesPage, error) {
	if err := c.record(ctx, EtcdMethodValues, address, tlsConfig); err != nil {
		return etcdclient.ValuesPage{}, err
	}
	if limit <= 0 {
		return etcdclient.ValuesPage{}, errors.New("the limit of a page is not positive")
	}
	if from == "" {
		from = prefix
	}

	c.Mu.Lock()
	defer c.Mu.Unlock()
	if c.failValues != nil {
		if err := c.failValues(address, from, tlsConfig); err != nil {
			return etcdclient.ValuesPage{}, err
		}
	}
	keys := make([]string, 0, len(c.values[address]))
	for key := range c.values[address] {
		if strings.HasPrefix(key, prefix) && key >= from {
			keys = append(keys, key)
		}
	}
	slices.Sort(keys)

	var page etcdclient.ValuesPage
	for i, key := range keys {
		if int64(i) == limit {
			page.Next = keys[i-1] + "\x00"
			break
		}
		value := c.values[address][key]
		page.Values = append(page.Values, etcdclient.Value{
			Key:    key,
			Prefix: slices.Clone(value[:min(len(value), etcdclient.ValuePrefixLength)]),
			Size:   len(value),
		})
		page.Bytes += int64(len(key) + len(value))
	}
	return page, nil
}

// PutValue puts a value under a key of the etcd cluster that is reached at an address, or replaces the value that is
// there.
func (c *FakeEtcdClient) PutValue(address, key string, value []byte) {
	c.Mu.Lock()
	defer c.Mu.Unlock()
	if c.values[address] == nil {
		c.values[address] = map[string][]byte{}
	}
	c.values[address][key] = slices.Clone(value)
}

// DeleteValue deletes a key of the etcd cluster that is reached at an address.
func (c *FakeEtcdClient) DeleteValue(address, key string) {
	c.Mu.Lock()
	defer c.Mu.Unlock()
	delete(c.values[address], key)
}

// ClearValues deletes every key of every etcd cluster.
func (c *FakeEtcdClient) ClearValues() {
	c.Mu.Lock()
	defer c.Mu.Unlock()
	c.values = map[string]map[string][]byte{}
}

// FailValues decides, from now on, whether a request for the page from a key of the etcd cluster at an address, made
// with a TLS configuration, fails, and with which error. nil makes no request fail.
func (c *FakeEtcdClient) FailValues(fail func(address, from string, tlsConfig *tls.Config) error) {
	c.Mu.Lock()
	defer c.Mu.Unlock()
	c.failValues = fail
}
