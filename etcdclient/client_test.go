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
	"unicode/utf8"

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
	// learner is what Status answers as whether the member is a learner.
	learner bool
	// refuse is the error with which the cluster refuses MemberAdd, MemberPromote, and MemberRemove, when it is set.
	refuse error
	// added holds the peer URLs and the learner flag of every MemberAdd, in order.
	added []*etcdserverpb.MemberAddRequest
	// promoted holds the IDs of every MemberPromote, in order.
	promoted []uint64
	// dbSize, dbSizeInUse, and errors are what Status answers as the database file size, the database size in use,
	// and the errors, among which etcd lists the alarms that are raised.
	dbSize      int64
	dbSizeInUse int64
	errors      []string
}

func (c *cluster) MemberAdd(
	_ context.Context,
	req *etcdserverpb.MemberAddRequest,
) (*etcdserverpb.MemberAddResponse, error) {
	if c.refuse != nil {
		return nil, c.refuse
	}
	c.added = append(c.added, req)
	member := &etcdserverpb.Member{ID: uint64(100 + len(c.added)), PeerURLs: req.PeerURLs, IsLearner: req.IsLearner}
	c.members = append(c.members, member)
	return &etcdserverpb.MemberAddResponse{Header: &etcdserverpb.ResponseHeader{}, Member: member, Members: c.members}, nil
}

func (c *cluster) MemberPromote(
	_ context.Context,
	req *etcdserverpb.MemberPromoteRequest,
) (*etcdserverpb.MemberPromoteResponse, error) {
	if c.refuse != nil {
		return nil, c.refuse
	}
	for _, member := range c.members {
		if member.ID == req.ID {
			c.promoted = append(c.promoted, req.ID)
			member.IsLearner = false
			return &etcdserverpb.MemberPromoteResponse{Header: &etcdserverpb.ResponseHeader{}, Members: c.members}, nil
		}
	}
	return nil, status.Error(codes.NotFound, "etcdserver: member not found")
}

func (c *cluster) MemberUpdate(
	_ context.Context,
	req *etcdserverpb.MemberUpdateRequest,
) (*etcdserverpb.MemberUpdateResponse, error) {
	if c.refuse != nil {
		return nil, c.refuse
	}
	for _, member := range c.members {
		if member.ID == req.ID {
			member.PeerURLs = req.PeerURLs
			return &etcdserverpb.MemberUpdateResponse{Header: &etcdserverpb.ResponseHeader{}, Members: c.members}, nil
		}
	}
	return nil, status.Error(codes.NotFound, "etcdserver: member not found")
}

func (c *cluster) MemberRemove(
	_ context.Context,
	req *etcdserverpb.MemberRemoveRequest,
) (*etcdserverpb.MemberRemoveResponse, error) {
	if c.refuse != nil {
		return nil, c.refuse
	}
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
	return &etcdserverpb.StatusResponse{Header: &etcdserverpb.ResponseHeader{}, Version: "3.5.1", Leader: c.leader,
		IsLearner: c.learner, DbSize: c.dbSize, DbSizeInUse: c.dbSizeInUse, Errors: c.errors}, nil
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

	healthy, _, err := etcdclient.New().Health(context.Background(), address, tlsConfig)
	require.NoError(t, err)
	assert.True(t, healthy)
}

func TestHealthIsFalseWhenTheEndpointAnswersAnError(t *testing.T) {
	address, tlsConfig := startHealthServer(t, http.StatusServiceUnavailable)

	healthy, _, err := etcdclient.New().Health(context.Background(), address, tlsConfig)
	require.NoError(t, err)
	assert.False(t, healthy)
}

func TestHealthIsFalseWhenNothingAnswers(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	address := listener.Addr().String()
	require.NoError(t, listener.Close())

	healthy, _, err := etcdclient.New().Health(context.Background(), address, nil)
	require.NoError(t, err)
	assert.False(t, healthy)
}

func TestHealthClosesItsConnection(t *testing.T) {
	address, tlsConfig, tracked := startTrackedHealthServer(t, http.StatusOK)

	healthy, _, err := etcdclient.New().Health(context.Background(), address, tlsConfig)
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

	_, err := etcdclient.New().MemberStatus(context.Background(), "https://"+address, tlsConfig)
	require.NoError(t, err)
	tracked.expectAllClosed(t)
}

func TestMemberStatusClosesItsConnectionWhenTheCallFails(t *testing.T) {
	address, tlsConfig, tracked := startTrackedCluster(t, nil)

	_, err := etcdclient.New().MemberStatus(context.Background(), "https://"+address, tlsConfig)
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

func TestMemberListReturnsThePeerURLsAndWhetherAMemberIsALearner(t *testing.T) {
	address, tlsConfig := startCluster(t, &cluster{members: []*etcdserverpb.Member{
		{ID: 1, Name: "member-a", PeerURLs: []string{"https://10.0.0.1:2380"}},
		{ID: 2, PeerURLs: []string{"https://10.0.0.2:2380"}, IsLearner: true},
	}})

	members, err := etcdclient.New().MemberList(context.Background(), address, tlsConfig)
	require.NoError(t, err)
	assert.Equal(t, []etcdclient.Member{
		{ID: 1, Name: "member-a", PeerURLs: []string{"https://10.0.0.1:2380"}},
		{ID: 2, PeerURLs: []string{"https://10.0.0.2:2380"}, IsLearner: true},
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

	_, err := etcdclient.New().MemberStatus(context.Background(), "https://"+address, tlsConfig)
	assert.NoError(t, err)
}

// TestMemberStatusReturnsTheSizesAndTheSpaceAlarms checks that the answer holds the two sizes of the database and the
// IDs of the members for which the answer lists the alarm NOSPACE, and no other alarm or error (ETCD-233). etcd lists
// an alarm among the errors in the text form of the protocol buffer AlarmMember: etcd 3.7 writes it with the text
// form of its current library, and the earlier minor versions with that of gogoproto.
func TestMemberStatusReturnsTheSizesAndTheSpaceAlarms(t *testing.T) {
	address, tlsConfig := startCluster(t, &cluster{
		dbSize:      3 << 30,
		dbSizeInUse: 1 << 30,
		errors: []string{
			"etcdserver: no leader",
			(&etcdserverpb.AlarmMember{MemberID: 0x8e9e05c52164694d, Alarm: etcdserverpb.AlarmType_NOSPACE}).String(),
			"memberID:12 alarm:NOSPACE ",
			"memberID:13 alarm:CORRUPT ",
			(&etcdserverpb.AlarmMember{MemberID: 14, Alarm: etcdserverpb.AlarmType_CORRUPT}).String(),
		},
	})

	status, err := etcdclient.New().MemberStatus(context.Background(), "https://"+address, tlsConfig)
	require.NoError(t, err)
	assert.Equal(t, etcdclient.Status{
		DBSize:      3 << 30,
		DBSizeInUse: 1 << 30,
		SpaceAlarms: []uint64{0x8e9e05c52164694d, 12},
	}, status)
}

func TestMemberStatusReturnsNoSpaceAlarmWhenNoneIsListed(t *testing.T) {
	address, tlsConfig := startCluster(t, &cluster{dbSize: 20480, dbSizeInUse: 16384})

	status, err := etcdclient.New().MemberStatus(context.Background(), "https://"+address, tlsConfig)
	require.NoError(t, err)
	assert.Equal(t, etcdclient.Status{DBSize: 20480, DBSizeInUse: 16384}, status)
}

func TestMemberStatusReportsAMemberThatDoesNotAnswerTheCall(t *testing.T) {
	address, tlsConfig := startCluster(t, nil)

	_, err := etcdclient.New().MemberStatus(context.Background(), "https://"+address, tlsConfig)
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

func TestMemberAddAsLearnerAddsALearnerWithThePeerURLs(t *testing.T) {
	c := &cluster{members: []*etcdserverpb.Member{
		{ID: 1, Name: "member-a", PeerURLs: []string{"https://10.0.0.1:2380"}},
	}}
	address, tlsConfig := startCluster(t, c)

	members, err := etcdclient.New().MemberAddAsLearner(context.Background(), address, tlsConfig,
		[]string{"https://10.0.0.2:2380"})
	require.NoError(t, err)
	require.Len(t, c.added, 1)
	assert.Equal(t, []string{"https://10.0.0.2:2380"}, c.added[0].PeerURLs)
	assert.True(t, c.added[0].IsLearner)
	assert.Equal(t, []etcdclient.Member{
		{ID: 1, Name: "member-a", PeerURLs: []string{"https://10.0.0.1:2380"}},
		{ID: 101, PeerURLs: []string{"https://10.0.0.2:2380"}, IsLearner: true},
	}, members)
}

func TestMemberPromotePromotesTheLearnerOfTheID(t *testing.T) {
	c := &cluster{members: []*etcdserverpb.Member{
		{ID: 1, Name: "member-a"},
		{ID: 2, Name: "member-b", IsLearner: true},
	}}
	address, tlsConfig := startCluster(t, c)

	require.NoError(t, etcdclient.New().MemberPromote(context.Background(), address, tlsConfig, 2))
	assert.Equal(t, []uint64{2}, c.promoted)
	assert.False(t, c.members[1].IsLearner)
}

func TestMemberPromoteReportsAMemberThatTheClusterDoesNotHave(t *testing.T) {
	address, tlsConfig := startCluster(t, &cluster{members: []*etcdserverpb.Member{{ID: 1, Name: "member-a"}}})

	err := etcdclient.New().MemberPromote(context.Background(), address, tlsConfig, 2)
	require.Error(t, err)
	assert.True(t, strings.HasPrefix(err.Error(), "unable to promote the etcd member 2: "), "got %v", err)
	assert.False(t, etcdclient.IsRefusedForNow(err))
}

func TestMemberUpdateChangesThePeerURLsOfTheMemberOfTheID(t *testing.T) {
	c := &cluster{members: []*etcdserverpb.Member{
		{ID: 1, Name: "member-a", PeerURLs: []string{"https://10.0.0.1:2380"}},
		{ID: 2, Name: "member-b", PeerURLs: []string{"https://10.0.0.2:2380"}},
	}}
	address, tlsConfig := startCluster(t, c)

	require.NoError(t, etcdclient.New().MemberUpdate(context.Background(), address, tlsConfig, 2,
		[]string{"https://10.0.0.3:2380"}))
	assert.Equal(t, []string{"https://10.0.0.1:2380"}, c.members[0].PeerURLs)
	assert.Equal(t, []string{"https://10.0.0.3:2380"}, c.members[1].PeerURLs)
}

func TestMemberUpdateReportsAMemberThatTheClusterDoesNotHave(t *testing.T) {
	address, tlsConfig := startCluster(t, &cluster{members: []*etcdserverpb.Member{{ID: 1, Name: "member-a"}}})

	err := etcdclient.New().MemberUpdate(context.Background(), address, tlsConfig, 2, []string{"https://10.0.0.3:2380"})
	require.Error(t, err)
	assert.True(t, strings.HasPrefix(err.Error(), "unable to update the etcd member 2: "), "got %v", err)
	assert.False(t, etcdclient.IsRefusedForNow(err))
}

func TestMemberUpdateReportsARefusalForNow(t *testing.T) {
	c := &cluster{members: []*etcdserverpb.Member{{ID: 1, Name: "member-a"}}, refuse: errUnhealthy}
	address, tlsConfig := startCluster(t, c)

	err := etcdclient.New().MemberUpdate(context.Background(), address, tlsConfig, 1, []string{"https://10.0.0.3:2380"})
	require.Error(t, err)
	assert.True(t, etcdclient.IsRefusedForNow(err), "got %v", err)
}

func TestMemberAddAsLearnerReportsAClusterThatDoesNotAnswerTheCall(t *testing.T) {
	address, tlsConfig := startCluster(t, nil)

	_, err := etcdclient.New().MemberAddAsLearner(context.Background(), address, tlsConfig,
		[]string{"https://10.0.0.2:2380"})
	require.Error(t, err)
	assert.True(t, strings.HasPrefix(err.Error(), "unable to add an etcd learner: "), "got %v", err)
	assert.False(t, etcdclient.IsRefusedForNow(err))
}

// The errors with which etcd refuses a change of the membership for a few seconds, as the gRPC server of etcd sends
// them: rpctypes.ErrGRPCUnhealthy and rpctypes.ErrGRPCMemberLearnerNotReady.
var (
	errUnhealthy       = status.Error(codes.Unavailable, "etcdserver: unhealthy cluster")
	errLearnerNotReady = status.Error(codes.FailedPrecondition,
		"etcdserver: can only promote a learner member which is in sync with leader")
	errNotLearner = status.Error(codes.FailedPrecondition, "etcdserver: can only promote a learner member")
)

func TestARefusalForNowIsToldApartFromOtherErrors(t *testing.T) {
	t.Run("an unhealthy cluster refuses an addition, a promotion, and a removal for now", func(t *testing.T) {
		c := &cluster{members: []*etcdserverpb.Member{{ID: 1, Name: "member-a"}}, refuse: errUnhealthy}
		address, tlsConfig := startCluster(t, c)
		client := etcdclient.New()

		_, err := client.MemberAddAsLearner(context.Background(), address, tlsConfig, []string{"https://10.0.0.2:2380"})
		require.Error(t, err)
		assert.True(t, etcdclient.IsRefusedForNow(err), "the addition: %v", err)

		err = client.MemberPromote(context.Background(), address, tlsConfig, 1)
		require.Error(t, err)
		assert.True(t, etcdclient.IsRefusedForNow(err), "the promotion: %v", err)

		err = client.MemberRemove(context.Background(), address, tlsConfig, 1)
		require.Error(t, err)
		assert.True(t, etcdclient.IsRefusedForNow(err), "the removal: %v", err)
	})

	t.Run("a learner that has not caught up is refused a promotion for now", func(t *testing.T) {
		c := &cluster{members: []*etcdserverpb.Member{{ID: 1, Name: "member-a", IsLearner: true}},
			refuse: errLearnerNotReady}
		address, tlsConfig := startCluster(t, c)

		err := etcdclient.New().MemberPromote(context.Background(), address, tlsConfig, 1)
		require.Error(t, err)
		assert.True(t, etcdclient.IsRefusedForNow(err), "got %v", err)
	})

	t.Run("another refusal is not one for now", func(t *testing.T) {
		c := &cluster{members: []*etcdserverpb.Member{{ID: 1, Name: "member-a"}}, refuse: errNotLearner}
		address, tlsConfig := startCluster(t, c)

		err := etcdclient.New().MemberPromote(context.Background(), address, tlsConfig, 1)
		require.Error(t, err)
		assert.False(t, etcdclient.IsRefusedForNow(err), "got %v", err)
		assert.False(t, etcdclient.IsRefusedForNow(nil))
	})
}

func TestLearnerReportsWhetherTheMemberIsALearner(t *testing.T) {
	for _, learner := range []bool{true, false} {
		address, tlsConfig := startCluster(t, &cluster{learner: learner})

		got, err := etcdclient.New().Learner(context.Background(), "https://"+address, tlsConfig)
		require.NoError(t, err)
		assert.Equal(t, learner, got)
	}
}

func TestLearnerReportsAMemberThatDoesNotAnswerTheCall(t *testing.T) {
	address, tlsConfig := startCluster(t, nil)

	_, err := etcdclient.New().Learner(context.Background(), "https://"+address, tlsConfig)
	assert.Error(t, err)
}

// startAnsweringHealthServer starts a server that answers /health with a status and a body.
func startAnsweringHealthServer(t *testing.T, status int, body string) (string, *tls.Config) {
	t.Helper()
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	server.StartTLS()
	t.Cleanup(server.Close)

	roots := x509.NewCertPool()
	roots.AddCert(server.Certificate())
	return strings.TrimPrefix(server.URL, "https://"), &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}
}

// startSilentServer starts a server that accepts connections and never answers on them.
func startSilentServer(t *testing.T) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	var mu sync.Mutex
	var held []net.Conn
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			mu.Lock()
			held = append(held, conn)
			mu.Unlock()
		}
	}()
	t.Cleanup(func() {
		_ = listener.Close()
		mu.Lock()
		defer mu.Unlock()
		for _, conn := range held {
			_ = conn.Close()
		}
	})
	return listener.Addr().String()
}

// whyNotHealthy checks the health at an address twice, each time with a connection of its own, and fails the test
// unless the address is not healthy both times, for the same reason. It returns the reason.
func whyNotHealthy(t *testing.T, address string, tlsConfig *tls.Config) string {
	t.Helper()
	var reasons []string
	for range 2 {
		healthy, why, err := etcdclient.New().Health(context.Background(), address, tlsConfig)
		require.NoError(t, err)
		require.False(t, healthy)
		reasons = append(reasons, why)
	}
	require.Equal(t, reasons[0], reasons[1], "the reason differs between two checks of the same cause")
	return reasons[0]
}

func TestHealthSaysWhyAMemberIsNotHealthy(t *testing.T) {
	t.Run("[ETCD-115] a connection that is refused", func(t *testing.T) {
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		require.NoError(t, err)
		address := listener.Addr().String()
		require.NoError(t, listener.Close())

		assert.Contains(t, whyNotHealthy(t, address, nil), "refused")
	})

	t.Run("[ETCD-115] a member that does not answer in time", func(t *testing.T) {
		_, tlsConfig := certificate(t)
		assert.Contains(t, whyNotHealthy(t, startSilentServer(t), tlsConfig), "did not answer in time")
	})

	t.Run("[ETCD-115] a member that answers /health that it has no leader", func(t *testing.T) {
		address, tlsConfig := startAnsweringHealthServer(t, http.StatusServiceUnavailable,
			`{"health":"false","reason":"RAFT NO LEADER"}`)
		why := whyNotHealthy(t, address, tlsConfig)
		assert.Contains(t, why, "/health")
		assert.Contains(t, why, "no leader")
	})

	t.Run("[ETCD-115] a member that answers /health that it is not healthy for another reason", func(t *testing.T) {
		address, tlsConfig := startAnsweringHealthServer(t, http.StatusServiceUnavailable,
			`{"health":"false","reason":"ALARM NOSPACE"}`)
		assert.Contains(t, whyNotHealthy(t, address, tlsConfig), "ALARM NOSPACE")
	})

	t.Run("[ETCD-115] a member that answers /health with an error and nothing else", func(t *testing.T) {
		address, tlsConfig := startAnsweringHealthServer(t, http.StatusInternalServerError, "")
		assert.Contains(t, whyNotHealthy(t, address, tlsConfig), "500")
	})

	t.Run("[ETCD-115] a member whose certificate is not signed by the authority", func(t *testing.T) {
		address, _ := startAnsweringHealthServer(t, http.StatusOK, "")
		why := whyNotHealthy(t, address, &tls.Config{RootCAs: x509.NewCertPool(), MinVersion: tls.VersionTLS12})
		assert.Contains(t, why, "certificate")
		assert.Contains(t, why, "authority")
	})

	t.Run("[ETCD-115] a member that does not accept the client certificate", func(t *testing.T) {
		server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
		}))
		server.TLS = &tls.Config{ClientAuth: tls.RequireAndVerifyClientCert, ClientCAs: x509.NewCertPool(),
			MinVersion: tls.VersionTLS12}
		server.StartTLS()
		t.Cleanup(server.Close)
		roots := x509.NewCertPool()
		roots.AddCert(server.Certificate())

		why := whyNotHealthy(t, strings.TrimPrefix(server.URL, "https://"),
			&tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12})
		assert.Contains(t, why, "client certificate")
	})

	t.Run("[ETCD-115] a member that is healthy has no reason", func(t *testing.T) {
		address, tlsConfig := startHealthServer(t, http.StatusOK)
		healthy, why, err := etcdclient.New().Health(context.Background(), address, tlsConfig)
		require.NoError(t, err)
		assert.True(t, healthy)
		assert.Empty(t, why)
	})
}

func TestHealthCutsALongReasonOnTheBoundaryOfACharacter(t *testing.T) {
	t.Run("[ETCD-115] a long reason of /health with characters of several bytes stays valid UTF-8", func(t *testing.T) {
		address, tlsConfig := startAnsweringHealthServer(t, http.StatusServiceUnavailable,
			`{"health":"false","reason":"x`+strings.Repeat("é", 300)+`"}`)
		why := whyNotHealthy(t, address, tlsConfig)
		assert.True(t, utf8.ValidString(why), "the reason %q is not valid UTF-8", why)
		assert.Less(t, len(why), 300, "the reason is not cut")
	})
}
