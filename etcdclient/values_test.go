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

package etcdclient_test

import (
	"bytes"
	"context"
	"net"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.etcd.io/etcd/api/v3/etcdserverpb"
	"go.etcd.io/etcd/api/v3/mvccpb"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"

	"github.com/kkohtaka/kubernetesimal/etcdclient"
)

// kv answers Range as etcd does, from keys and values that it holds, and records every request that it gets.
type kv struct {
	etcdserverpb.UnimplementedKVServer

	values map[string][]byte

	mu       sync.Mutex
	requests []*etcdserverpb.RangeRequest
	// writes counts the requests that would change something.
	writes int
}

func (s *kv) Range(_ context.Context, req *etcdserverpb.RangeRequest) (*etcdserverpb.RangeResponse, error) {
	s.mu.Lock()
	s.requests = append(s.requests, req)
	s.mu.Unlock()

	var keys []string
	for key := range s.values {
		if key >= string(req.Key) && (len(req.RangeEnd) == 0 || key < string(req.RangeEnd)) {
			keys = append(keys, key)
		}
	}
	slices.Sort(keys)
	resp := &etcdserverpb.RangeResponse{Header: &etcdserverpb.ResponseHeader{}, Count: int64(len(keys))}
	if req.Limit > 0 && int64(len(keys)) > req.Limit {
		keys = keys[:req.Limit]
		resp.More = true
	}
	for _, key := range keys {
		resp.Kvs = append(resp.Kvs, &mvccpb.KeyValue{Key: []byte(key), Value: s.values[key]})
	}
	return resp, nil
}

func (s *kv) Put(context.Context, *etcdserverpb.PutRequest) (*etcdserverpb.PutResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.writes++
	return &etcdserverpb.PutResponse{Header: &etcdserverpb.ResponseHeader{}}, nil
}

func (s *kv) DeleteRange(context.Context, *etcdserverpb.DeleteRangeRequest) (*etcdserverpb.DeleteRangeResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.writes++
	return &etcdserverpb.DeleteRangeResponse{Header: &etcdserverpb.ResponseHeader{}}, nil
}

func (s *kv) Txn(context.Context, *etcdserverpb.TxnRequest) (*etcdserverpb.TxnResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.writes++
	return &etcdserverpb.TxnResponse{Header: &etcdserverpb.ResponseHeader{}}, nil
}

// startKV serves the KV API of etcd over TLS, and counts the connections that the server holds open.
func startKV(t *testing.T, s *kv) (string, *connections) {
	t.Helper()
	serving, _ := certificate(t)
	inner, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	tracked := &connections{}
	listener := &trackingListener{Listener: inner, connections: tracked}
	server := grpc.NewServer(
		grpc.Creds(credentials.NewServerTLSFromCert(&serving)),
		grpc.MaxSendMsgSize(64<<20),
	)
	etcdserverpb.RegisterKVServer(server, s)
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(server.Stop)
	return listener.Addr().String(), tracked
}

func TestValuesReadsAPageOfTheKeysUnderAPrefix(t *testing.T) {
	encrypted := append([]byte("k8s:enc:secretbox:v1:20261230101500-3f9a1c0b7d2e4a55:"), bytes.Repeat([]byte{0xa5}, 200)...)
	s := &kv{values: map[string][]byte{
		"/registry/configmaps/default/a": []byte("k8s\x00short"),
		"/registry/configmaps/default/b": encrypted,
		"/registry/secrets/default/c":    []byte(""),
		"/registry/secrets/default/d":    []byte("k8s\x00d"),
		"/registry0":                     []byte("after the prefix"),
		"/other/key":                     []byte("before the prefix"),
		"compact_rev_key":                []byte("outside"),
	}}
	address, tracked := startKV(t, s)
	_, tlsConfig := certificate(t)
	ctx := context.Background()

	page, err := etcdclient.New().Values(ctx, address, tlsConfig, "/registry/", "", 3)
	require.NoError(t, err)
	assert.Equal(t, []etcdclient.Value{
		{Key: "/registry/configmaps/default/a", Prefix: []byte("k8s\x00short"), Size: 9},
		{Key: "/registry/configmaps/default/b", Prefix: encrypted[:etcdclient.ValuePrefixLength], Size: len(encrypted)},
		{Key: "/registry/secrets/default/c", Prefix: []byte{}, Size: 0},
	}, page.Values)
	assert.Equal(t, "/registry/secrets/default/c\x00", page.Next)
	assert.Equal(t, int64(len("/registry/configmaps/default/a")+9+len("/registry/configmaps/default/b")+
		len(encrypted)+len("/registry/secrets/default/c")), page.Bytes)
	for _, value := range page.Values {
		assert.LessOrEqual(t, cap(value.Prefix), etcdclient.ValuePrefixLength, "the value of %s is kept", value.Key)
	}

	last, err := etcdclient.New().Values(ctx, address, tlsConfig, "/registry/", page.Next, 3)
	require.NoError(t, err)
	assert.Equal(t, []etcdclient.Value{{Key: "/registry/secrets/default/d", Prefix: []byte("k8s\x00d"), Size: 6}}, last.Values)
	assert.Empty(t, last.Next, "the last page names a next one")

	s.mu.Lock()
	requests := slices.Clone(s.requests)
	writes := s.writes
	s.mu.Unlock()
	require.Len(t, requests, 2)
	assert.Equal(t, "/registry/", string(requests[0].Key))
	assert.Equal(t, "/registry0", string(requests[0].RangeEnd), "the range does not end with the prefix")
	assert.Equal(t, int64(3), requests[0].Limit)
	assert.Equal(t, "/registry/secrets/default/c\x00", string(requests[1].Key))
	assert.Equal(t, "/registry0", string(requests[1].RangeEnd))
	assert.False(t, requests[0].KeysOnly || requests[0].CountOnly, "the values are not asked for")
	assert.Zero(t, writes, "Values wrote to etcd")
	tracked.expectAllClosed(t)
}

func TestValuesOfAnEmptyPrefix(t *testing.T) {
	address, _ := startKV(t, &kv{values: map[string][]byte{"/other": []byte("x")}})
	_, tlsConfig := certificate(t)
	page, err := etcdclient.New().Values(context.Background(), address, tlsConfig, "/registry/", "", 10)
	require.NoError(t, err)
	assert.Empty(t, page.Values)
	assert.Empty(t, page.Next)
}

func TestValuesOfAPageThatEndsWithTheLastKey(t *testing.T) {
	address, _ := startKV(t, &kv{values: map[string][]byte{"/registry/a": []byte("x"), "/registry/b": []byte("y")}})
	_, tlsConfig := certificate(t)
	page, err := etcdclient.New().Values(context.Background(), address, tlsConfig, "/registry/", "", 2)
	require.NoError(t, err)
	assert.Len(t, page.Values, 2)
	assert.Empty(t, page.Next, "a page that holds the last key names a next one")
}

func TestValuesRecognizesAnAnswerThatIsTooLarge(t *testing.T) {
	address, tracked := startKV(t, &kv{values: map[string][]byte{
		"/registry/a": bytes.Repeat([]byte{'a'}, 20<<20),
		"/registry/b": bytes.Repeat([]byte{'b'}, 20<<20),
	}})
	_, tlsConfig := certificate(t)
	_, err := etcdclient.New().Values(context.Background(), address, tlsConfig, "/registry/", "", 10)
	require.Error(t, err)
	assert.True(t, etcdclient.IsPageTooLarge(err), "the error %q is not recognized as a page that is too large", err)

	page, err := etcdclient.New().Values(context.Background(), address, tlsConfig, "/registry/", "", 1)
	require.NoError(t, err, "a page of one value of 20 MiB is refused")
	assert.Equal(t, 20<<20, page.Values[0].Size)
	tracked.expectAllClosed(t)
}

func TestValuesFailsWhenTheClusterDoesNotAnswer(t *testing.T) {
	address, tlsConfig, tracked := startTrackedCluster(t, nil)
	_, err := etcdclient.New().Values(context.Background(), address, tlsConfig, "/registry/", "", 10)
	require.Error(t, err)
	assert.False(t, etcdclient.IsPageTooLarge(err))
	tracked.expectAllClosed(t)
}

func TestValuesRefusesALimitThatIsNotPositive(t *testing.T) {
	for _, limit := range []int64{0, -1} {
		_, err := etcdclient.New().Values(context.Background(), "127.0.0.1:1", nil, "/registry/", "", limit)
		assert.Error(t, err, "the limit %d was accepted", limit)
		assert.False(t, strings.Contains(err.Error(), "not implemented"), "Values is not implemented")
	}
}
