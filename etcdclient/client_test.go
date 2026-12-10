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
	"context"
	"crypto/tls"
	"crypto/x509"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.etcd.io/etcd/api/v3/etcdserverpb"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/status"

	"github.com/kkohtaka/kubernetesimal/etcdclient"
)

// certificate returns a serving certificate that is valid for 127.0.0.1, and a client configuration that trusts it.
// Both come from the test server of the standard library, which is not started.
func certificate(t *testing.T) (tls.Certificate, *tls.Config) {
	t.Helper()
	server := httptest.NewUnstartedServer(nil)
	server.StartTLS()
	t.Cleanup(server.Close)

	roots := x509.NewCertPool()
	roots.AddCert(server.Certificate())
	return server.TLS.Certificates[0], &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}
}

// connections counts the connections that a server holds open.
type connections struct {
	open atomic.Int64
}

// expectAllClosed checks that the server soon holds no connection open, that is, that the client has closed every
// connection that it opened.
func (c *connections) expectAllClosed(t *testing.T) {
	t.Helper()
	assert.Eventually(t, func() bool { return c.open.Load() == 0 }, 5*time.Second, 10*time.Millisecond,
		"the client left %d connections open", c.open.Load())
}

// trackingListener counts the connections that it accepts and that are not closed yet.
type trackingListener struct {
	net.Listener
	connections *connections
}

func (l *trackingListener) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	l.connections.open.Add(1)
	return &trackedConn{Conn: conn, connections: l.connections}, nil
}

type trackedConn struct {
	net.Conn
	connections *connections
	once        sync.Once
}

func (c *trackedConn) Close() error {
	c.once.Do(func() { c.connections.open.Add(-1) })
	return c.Conn.Close()
}

func startHealthServer(t *testing.T, status int) (string, *tls.Config) {
	t.Helper()
	address, tlsConfig, _ := startTrackedHealthServer(t, status)
	return address, tlsConfig
}

// startTrackedHealthServer is startHealthServer, and also counts the connections that the server holds open.
func startTrackedHealthServer(t *testing.T, status int) (string, *tls.Config, *connections) {
	t.Helper()
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/health" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.WriteHeader(status)
	}))
	tracked := &connections{}
	server.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		switch state {
		case http.StateNew:
			tracked.open.Add(1)
		case http.StateClosed, http.StateHijacked:
			tracked.open.Add(-1)
		}
	}
	server.StartTLS()
	t.Cleanup(server.Close)

	roots := x509.NewCertPool()
	roots.AddCert(server.Certificate())
	return strings.TrimPrefix(server.URL, "https://"), &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}, tracked
}

// cluster answers the two calls of the etcd API that the operator makes besides the health check.
type cluster struct {
	etcdserverpb.UnimplementedClusterServer
	etcdserverpb.UnimplementedMaintenanceServer

	members []*etcdserverpb.Member
	removed []uint64
	// leader is what Status answers as the leader, and what MoveLeader changes.
	leader uint64
}

func (c *cluster) MemberRemove(
	_ context.Context,
	req *etcdserverpb.MemberRemoveRequest,
) (*etcdserverpb.MemberRemoveResponse, error) {
	for i, member := range c.members {
		if member.ID == req.ID {
			c.removed = append(c.removed, req.ID)
			c.members = append(c.members[:i], c.members[i+1:]...)
			return &etcdserverpb.MemberRemoveResponse{Header: &etcdserverpb.ResponseHeader{}, Members: c.members}, nil
		}
	}
	return nil, status.Error(codes.NotFound, "etcdserver: member not found")
}

func (c *cluster) MemberList(context.Context, *etcdserverpb.MemberListRequest) (*etcdserverpb.MemberListResponse, error) {
	return &etcdserverpb.MemberListResponse{Header: &etcdserverpb.ResponseHeader{}, Members: c.members}, nil
}

func (c *cluster) Status(context.Context, *etcdserverpb.StatusRequest) (*etcdserverpb.StatusResponse, error) {
	return &etcdserverpb.StatusResponse{Header: &etcdserverpb.ResponseHeader{}, Version: "3.5.1", Leader: c.leader}, nil
}

func (c *cluster) MoveLeader(
	_ context.Context,
	req *etcdserverpb.MoveLeaderRequest,
) (*etcdserverpb.MoveLeaderResponse, error) {
	for _, member := range c.members {
		if member.ID == req.TargetID {
			c.leader = req.TargetID
			return &etcdserverpb.MoveLeaderResponse{Header: &etcdserverpb.ResponseHeader{}}, nil
		}
	}
	return nil, status.Error(codes.FailedPrecondition, "etcdserver: bad leader transferee")
}

// startCluster serves the etcd API over TLS. With a nil cluster, every call is answered as not implemented.
func startCluster(t *testing.T, c *cluster) (string, *tls.Config) {
	t.Helper()
	address, tlsConfig, _ := startTrackedCluster(t, c)
	return address, tlsConfig
}

// startTrackedCluster is startCluster, and also counts the connections that the server holds open.
func startTrackedCluster(t *testing.T, c *cluster) (string, *tls.Config, *connections) {
	t.Helper()
	serving, clientConfig := certificate(t)

	inner, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	tracked := &connections{}
	listener := &trackingListener{Listener: inner, connections: tracked}

	server := grpc.NewServer(grpc.Creds(credentials.NewServerTLSFromCert(&serving)))
	if c != nil {
		etcdserverpb.RegisterClusterServer(server, c)
		etcdserverpb.RegisterMaintenanceServer(server, c)
	} else {
		etcdserverpb.RegisterClusterServer(server, &etcdserverpb.UnimplementedClusterServer{})
		etcdserverpb.RegisterMaintenanceServer(server, &etcdserverpb.UnimplementedMaintenanceServer{})
	}
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(server.Stop)

	return listener.Addr().String(), clientConfig, tracked
}

func TestHealthIsTrueWhenTheEndpointAnswersOK(t *testing.T) {
	address, tlsConfig := startHealthServer(t, http.StatusOK)

	healthy, err := etcdclient.New().Health(context.Background(), address, tlsConfig)
	require.NoError(t, err)
	assert.True(t, healthy)
}

func TestHealthIsFalseWhenTheEndpointAnswersAnError(t *testing.T) {
	address, tlsConfig := startHealthServer(t, http.StatusServiceUnavailable)

	healthy, err := etcdclient.New().Health(context.Background(), address, tlsConfig)
	require.NoError(t, err)
	assert.False(t, healthy)
}

func TestHealthIsFalseWhenNothingAnswers(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	address := listener.Addr().String()
	require.NoError(t, listener.Close())

	healthy, err := etcdclient.New().Health(context.Background(), address, nil)
	require.NoError(t, err)
	assert.False(t, healthy)
}

func TestHealthClosesItsConnection(t *testing.T) {
	address, tlsConfig, tracked := startTrackedHealthServer(t, http.StatusOK)

	healthy, err := etcdclient.New().Health(context.Background(), address, tlsConfig)
	require.NoError(t, err)
	require.True(t, healthy)
	tracked.expectAllClosed(t)
}

func TestMemberListClosesItsConnection(t *testing.T) {
	address, tlsConfig, tracked := startTrackedCluster(t, &cluster{members: []*etcdserverpb.Member{{ID: 1}}})

	_, err := etcdclient.New().MemberList(context.Background(), address, tlsConfig)
	require.NoError(t, err)
	tracked.expectAllClosed(t)
}

func TestMemberListClosesItsConnectionWhenTheCallFails(t *testing.T) {
	address, tlsConfig, tracked := startTrackedCluster(t, nil)

	_, err := etcdclient.New().MemberList(context.Background(), address, tlsConfig)
	require.Error(t, err)
	tracked.expectAllClosed(t)
}

func TestMemberStatusClosesItsConnection(t *testing.T) {
	address, tlsConfig, tracked := startTrackedCluster(t, &cluster{})

	err := etcdclient.New().MemberStatus(context.Background(), "https://"+address, tlsConfig)
	require.NoError(t, err)
	tracked.expectAllClosed(t)
}

func TestMemberStatusClosesItsConnectionWhenTheCallFails(t *testing.T) {
	address, tlsConfig, tracked := startTrackedCluster(t, nil)

	err := etcdclient.New().MemberStatus(context.Background(), "https://"+address, tlsConfig)
	require.Error(t, err)
	tracked.expectAllClosed(t)
}

func TestMemberListReturnsTheMembersOfTheCluster(t *testing.T) {
	address, tlsConfig := startCluster(t, &cluster{members: []*etcdserverpb.Member{
		{ID: 1, Name: "member-a", ClientURLs: []string{"https://10.0.0.1:2379"}},
		{ID: 2, Name: "member-b", ClientURLs: []string{"https://10.0.0.2:2379", "https://member-b:2379"}},
	}})

	members, err := etcdclient.New().MemberList(context.Background(), address, tlsConfig)
	require.NoError(t, err)
	assert.Equal(t, []etcdclient.Member{
		{ID: 1, Name: "member-a", ClientURLs: []string{"https://10.0.0.1:2379"}},
		{ID: 2, Name: "member-b", ClientURLs: []string{"https://10.0.0.2:2379", "https://member-b:2379"}},
	}, members)
}

func TestMemberListReportsAClusterThatDoesNotAnswerTheCall(t *testing.T) {
	address, tlsConfig := startCluster(t, nil)

	_, err := etcdclient.New().MemberList(context.Background(), address, tlsConfig)
	require.Error(t, err)
	assert.True(t, strings.HasPrefix(err.Error(), "unable to list etcd members: "), "got %v", err)
}

func TestMemberStatusSucceedsWhenTheMemberAnswers(t *testing.T) {
	address, tlsConfig := startCluster(t, &cluster{})

	err := etcdclient.New().MemberStatus(context.Background(), "https://"+address, tlsConfig)
	assert.NoError(t, err)
}

func TestMemberStatusReportsAMemberThatDoesNotAnswerTheCall(t *testing.T) {
	address, tlsConfig := startCluster(t, nil)

	err := etcdclient.New().MemberStatus(context.Background(), "https://"+address, tlsConfig)
	assert.Error(t, err)
}

func TestMemberRemoveRemovesTheMemberOfTheID(t *testing.T) {
	c := &cluster{members: []*etcdserverpb.Member{
		{ID: 1, Name: "member-a"},
		{ID: 2, Name: "member-b"},
	}}
	address, tlsConfig := startCluster(t, c)

	err := etcdclient.New().MemberRemove(context.Background(), address, tlsConfig, 2)
	require.NoError(t, err)
	assert.Equal(t, []uint64{2}, c.removed)
}

func TestMemberRemoveReportsAMemberThatTheClusterDoesNotHave(t *testing.T) {
	address, tlsConfig := startCluster(t, &cluster{members: []*etcdserverpb.Member{{ID: 1, Name: "member-a"}}})

	err := etcdclient.New().MemberRemove(context.Background(), address, tlsConfig, 2)
	require.Error(t, err)
	assert.True(t, strings.HasPrefix(err.Error(), "unable to remove the etcd member 2: "), "got %v", err)
}

func TestLeaderReturnsTheLeaderThatTheMemberKnows(t *testing.T) {
	address, tlsConfig := startCluster(t, &cluster{leader: 7})

	leader, err := etcdclient.New().Leader(context.Background(), "https://"+address, tlsConfig)
	require.NoError(t, err)
	assert.Equal(t, uint64(7), leader)
}

func TestLeaderReportsAMemberThatDoesNotAnswerTheCall(t *testing.T) {
	address, tlsConfig := startCluster(t, nil)

	_, err := etcdclient.New().Leader(context.Background(), "https://"+address, tlsConfig)
	assert.Error(t, err)
}

func TestMoveLeaderMovesTheLeadershipToTheMemberOfTheID(t *testing.T) {
	c := &cluster{members: []*etcdserverpb.Member{{ID: 1, Name: "member-a"}, {ID: 2, Name: "member-b"}}, leader: 1}
	address, tlsConfig := startCluster(t, c)

	err := etcdclient.New().MoveLeader(context.Background(), "https://"+address, tlsConfig, 2)
	require.NoError(t, err)
	assert.Equal(t, uint64(2), c.leader)
}

func TestMoveLeaderReportsAMoveThatTheMemberRefuses(t *testing.T) {
	c := &cluster{members: []*etcdserverpb.Member{{ID: 1, Name: "member-a"}}, leader: 1}
	address, tlsConfig := startCluster(t, c)

	err := etcdclient.New().MoveLeader(context.Background(), "https://"+address, tlsConfig, 3)
	require.Error(t, err)
	assert.True(t, strings.HasPrefix(err.Error(), "unable to move the leadership to the etcd member 3: "), "got %v", err)
	assert.Equal(t, uint64(1), c.leader)
}
