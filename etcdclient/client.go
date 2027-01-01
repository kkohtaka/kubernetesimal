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

// Package etcdclient is how the operator talks to etcd. The controllers use the interface, so that tests can replace
// etcd.
package etcdclient

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"go.etcd.io/etcd/api/v3/etcdserverpb"
	"go.etcd.io/etcd/api/v3/v3rpc/rpctypes"
	clientv3 "go.etcd.io/etcd/client/v3"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"sigs.k8s.io/controller-runtime/pkg/log"

	"github.com/kkohtaka/kubernetesimal/net/http"
)

const (
	defaultRequestTimeout = 5 * time.Second

	defaultMemberStatusTimeout = time.Second
)

// Member is a member of an etcd cluster, as the cluster lists it.
type Member struct {
	// ID is what the cluster knows the member by, and what MemberRemove takes.
	ID uint64
	// Name is empty while the member has not started.
	Name       string
	ClientURLs []string
	PeerURLs   []string
	// IsLearner says that the member is a learner, which does not count for the quorum.
	IsLearner bool
}

// ErrRefusedForNow says that etcd refused a change of the membership for a moment: because a member has started too
// recently, with the error "etcdserver: unhealthy cluster", or because a learner has not caught up with the leader
// yet. The same change can succeed seconds later.
var ErrRefusedForNow = errors.New("etcd refused the change of the membership for now")

// IsRefusedForNow reports whether an error says that etcd refused a change of the membership for now.
func IsRefusedForNow(err error) bool {
	return errors.Is(err, ErrRefusedForNow)
}

// membershipError wraps an error of a change of the membership in ErrRefusedForNow when etcd refused the change for
// now.
func membershipError(err error) error {
	if errors.Is(err, rpctypes.ErrUnhealthy) || errors.Is(err, rpctypes.ErrMemberLearnerNotReady) {
		return fmt.Errorf("%w: %w", ErrRefusedForNow, err)
	}
	return err
}

func membersOf(members []*etcdserverpb.Member) []Member {
	result := make([]Member, 0, len(members))
	for _, member := range members {
		result = append(result, Member{
			ID:         member.ID,
			Name:       member.Name,
			ClientURLs: member.GetClientURLs(),
			PeerURLs:   member.GetPeerURLs(),
			IsLearner:  member.IsLearner,
		})
	}
	return result
}

// Status is what a member answers to a status request: the sizes of its database, and the space alarms that are
// raised in the cluster (ETCD-233).
type Status struct {
	// DBSize is the database file size of the member, dbSize in the answer, in bytes.
	DBSize int64
	// DBSizeInUse is the database size in use of the member, dbSizeInUse in the answer, in bytes.
	DBSizeInUse int64
	// SpaceAlarms holds the IDs of the members for which the answer lists the alarm NOSPACE, in the order of the
	// answer.
	SpaceAlarms []uint64
}

// Interface is what the operator asks of etcd.
type Interface interface {
	// Health reports whether the health endpoint at an address, given as host:port, answers that etcd is healthy,
	// and, when it does not, why. An address that does not answer is not healthy, and is not an error. The reason is
	// the same from one call to the next while the cause is the same (ETCD-115).
	Health(ctx context.Context, address string, tlsConfig *tls.Config) (bool, string, error)

	// MemberList returns the members of the cluster that is reached at an address, given as host:port.
	MemberList(ctx context.Context, address string, tlsConfig *tls.Config) ([]Member, error)

	// MemberStatus asks the member at a client URL for its status, and returns its answer, or an error when it does
	// not answer.
	MemberStatus(ctx context.Context, clientURL string, tlsConfig *tls.Config) (Status, error)

	// MemberRemove removes the member of an ID from the cluster that is reached at an address, given as host:port.
	// An error that IsRefusedForNow recognizes says that etcd refused the removal for now.
	MemberRemove(ctx context.Context, address string, tlsConfig *tls.Config, id uint64) error

	// MemberAddAsLearner adds a learner with peer URLs to the cluster that is reached at an address, given as
	// host:port, and returns the members of the cluster, the learner included. An error that IsRefusedForNow
	// recognizes says that etcd refused the addition for now.
	MemberAddAsLearner(ctx context.Context, address string, tlsConfig *tls.Config, peerURLs []string) ([]Member, error)

	// MemberPromote promotes the learner of an ID in the cluster that is reached at an address, given as host:port,
	// to a voting member. An error that IsRefusedForNow recognizes says that etcd refused the promotion for now.
	MemberPromote(ctx context.Context, address string, tlsConfig *tls.Config, id uint64) error

	// MemberUpdate changes the peer URLs of the member of an ID, through the cluster or the member that is reached at
	// an address, given as host:port. An error that IsRefusedForNow recognizes says that etcd refused the change for
	// now.
	MemberUpdate(ctx context.Context, address string, tlsConfig *tls.Config, id uint64, peerURLs []string) error

	// ServingCertificate returns the certificate that the server at an address, given as host:port, presents in a TLS
	// handshake, which it verifies against the RootCAs of the TLS configuration under its ServerName.
	ServingCertificate(ctx context.Context, address string, tlsConfig *tls.Config) (*x509.Certificate, error)

	// Learner asks the member at a client URL whether it is a learner, and returns an error when it does not answer.
	Learner(ctx context.Context, clientURL string, tlsConfig *tls.Config) (bool, error)

	// Leader asks the member at a client URL which member it takes to be the leader of its cluster, and returns the
	// ID of that member, or 0 when it knows of no leader. It returns an error when the member does not answer.
	Leader(ctx context.Context, clientURL string, tlsConfig *tls.Config) (uint64, error)

	// MoveLeader asks the member at a client URL, which has to be the leader of its cluster, to hand the leadership
	// to the member of an ID.
	MoveLeader(ctx context.Context, clientURL string, tlsConfig *tls.Config, transfereeID uint64) error

	// ClusterVersion returns the cluster version that etcd behind an address reports, as etcdcluster in the answer to
	// a request for /version, such as 3.6.0. It returns what etcd answers, also when that is not a version, such as
	// not_decided.
	ClusterVersion(ctx context.Context, address string, tlsConfig *tls.Config) (string, error)

	// Values reads one page of the keys under a prefix from the cluster that is reached at an address, given as
	// host:port: at most limit keys, in the order of the keys, from the key from on, or from the prefix when from is
	// empty. It returns each key with the first ValuePrefixLength bytes and the size of its value, and keeps nothing
	// else of the values. It writes nothing. An error that IsPageTooLarge recognizes says that the answer was larger
	// than the client accepts, and that the page is to be asked for with fewer keys.
	Values(ctx context.Context, address string, tlsConfig *tls.Config, prefix, from string, limit int64) (ValuesPage, error)
}

// Client talks to etcd over the network.
type Client struct{}

var _ Interface = (*Client)(nil)

// New returns a Client.
func New() *Client {
	return &Client{}
}

// newClient returns an etcd client of one endpoint. When the TLS configuration names a server, the client verifies
// the certificate of the server under that name. The etcd client by itself verifies it under the host of the endpoint
// and ignores ServerName, but the operator reaches etcd through the address of a Service, and the certificates of
// members are valid for the name of the Service, not for its address.
//
// Options change the configuration of the etcd client before it is created.
func newClient(endpoint string, tlsConfig *tls.Config, options ...func(*clientv3.Config)) (*clientv3.Client, error) {
	config := clientv3.Config{
		Endpoints: []string{endpoint},
		TLS:       tlsConfig,
	}
	if tlsConfig != nil && tlsConfig.ServerName != "" {
		// The dial options of the configuration come after the credentials of the etcd client, so these replace them.
		config.DialOptions = []grpc.DialOption{
			grpc.WithTransportCredentials(serverNameCredentials{
				TransportCredentials: credentials.NewTLS(tlsConfig),
				serverName:           tlsConfig.ServerName,
			}),
		}
	}
	for _, option := range options {
		option(&config)
	}
	return clientv3.New(config)
}

// serverNameCredentials are TLS credentials that verify the server under a fixed name, whatever authority the
// connection is made for.
type serverNameCredentials struct {
	credentials.TransportCredentials
	serverName string
}

func (c serverNameCredentials) ClientHandshake(
	ctx context.Context,
	_ string,
	conn net.Conn,
) (net.Conn, credentials.AuthInfo, error) {
	return c.TransportCredentials.ClientHandshake(ctx, c.serverName, conn)
}

func (c serverNameCredentials) Clone() credentials.TransportCredentials {
	return serverNameCredentials{TransportCredentials: c.TransportCredentials.Clone(), serverName: c.serverName}
}

func (c *Client) Health(ctx context.Context, address string, tlsConfig *tls.Config) (bool, string, error) {
	return http.NewProber(
		fmt.Sprintf("https://%s/health", address),
		http.WithTLSConfig(tlsConfig),
		http.WithAnswerDescriber(describeHealth),
	).Probe(ctx)
}

// noLeader is the reason with which /health of etcd answers that the member has no leader.
const noLeader = "RAFT NO LEADER"

// maxHealthReasonLength is the most of the reason of an answer of /health that describeHealth repeats.
const maxHealthReasonLength = 200

// describeHealth says why an answer of /health says that etcd is not healthy, from the reason that etcd gives in its
// body, such as {"health":"false","reason":"RAFT NO LEADER"}. etcd gives a fixed reason for each cause.
func describeHealth(statusCode int, body []byte) string {
	var answer struct {
		Reason string `json:"reason"`
	}
	if err := json.Unmarshal(body, &answer); err != nil || answer.Reason == "" {
		return fmt.Sprintf("/health answered with the HTTP status %d", statusCode)
	}
	if strings.Contains(answer.Reason, noLeader) {
		return "/health answered that the member has no leader"
	}
	reason := answer.Reason
	if len(reason) > maxHealthReasonLength {
		// Cut on the boundary of a character, so that the message stays valid UTF-8.
		reason = reason[:maxHealthReasonLength]
		for !utf8.ValidString(reason) {
			reason = reason[:len(reason)-1]
		}
	}
	return fmt.Sprintf("/health answered that the member is not healthy: %s", reason)
}

func (c *Client) MemberList(ctx context.Context, address string, tlsConfig *tls.Config) ([]Member, error) {
	client, err := newClient(fmt.Sprintf("https://%s", address), tlsConfig)
	if err != nil {
		return nil, fmt.Errorf("unable to create an etcd client: %w", err)
	}
	defer func() { _ = client.Close() }()

	listMemberCtx, listMemberCancel := context.WithTimeout(ctx, defaultRequestTimeout)
	resp, err := client.MemberList(listMemberCtx)
	listMemberCancel()
	if err != nil {
		return nil, fmt.Errorf("unable to list etcd members: %w", err)
	}
	log.FromContext(ctx).V(4).Info("List etcd members.", "members", resp.Members)

	return membersOf(resp.Members), nil
}

func (c *Client) MemberStatus(ctx context.Context, clientURL string, tlsConfig *tls.Config) (Status, error) {
	logger := log.FromContext(ctx)

	client, err := newClient(clientURL, tlsConfig)
	if err != nil {
		logger.Error(err, "Creating an etcd client to check member's health was failed.")
		return Status{}, err
	}
	defer func() { _ = client.Close() }()

	statusCtx, statusCancel := context.WithTimeout(ctx, defaultMemberStatusTimeout)
	defer statusCancel()
	resp, err := client.Status(statusCtx, clientURL)
	if err != nil {
		logger.V(4).Error(err, "Checking a status of an etcd member was failed.")
		return Status{}, err
	}
	return Status{DBSize: resp.DbSize, DBSizeInUse: resp.DbSizeInUse, SpaceAlarms: spaceAlarms(resp.Errors)}, nil
}

// spaceAlarmPattern matches an alarm NOSPACE among the errors of the answer to a status request, where etcd lists each
// alarm in the text form of the protocol buffer AlarmMember, such as "memberID:12 alarm:NOSPACE". The text form
// differs in its spaces between the libraries that the minor versions of etcd use.
var spaceAlarmPattern = regexp.MustCompile(`^\s*memberID:\s*(\d+)\s+alarm:\s*NOSPACE\s*$`)

// spaceAlarms returns the IDs of the members for which the errors of the answer to a status request list the alarm
// NOSPACE, in their order.
func spaceAlarms(errs []string) []uint64 {
	var ids []uint64
	for _, e := range errs {
		match := spaceAlarmPattern.FindStringSubmatch(e)
		if match == nil {
			continue
		}
		if id, err := strconv.ParseUint(match[1], 10, 64); err == nil {
			ids = append(ids, id)
		}
	}
	return ids
}

func (c *Client) MemberRemove(ctx context.Context, address string, tlsConfig *tls.Config, id uint64) error {
	client, err := newClient(fmt.Sprintf("https://%s", address), tlsConfig)
	if err != nil {
		return fmt.Errorf("unable to create an etcd client: %w", err)
	}
	defer func() { _ = client.Close() }()

	removeCtx, removeCancel := context.WithTimeout(ctx, defaultRequestTimeout)
	defer removeCancel()
	if _, err := client.MemberRemove(removeCtx, id); err != nil {
		return fmt.Errorf("unable to remove the etcd member %x: %w", id, membershipError(err))
	}
	return nil
}

func (c *Client) MemberAddAsLearner(
	ctx context.Context,
	address string,
	tlsConfig *tls.Config,
	peerURLs []string,
) ([]Member, error) {
	client, err := newClient(fmt.Sprintf("https://%s", address), tlsConfig)
	if err != nil {
		return nil, fmt.Errorf("unable to create an etcd client: %w", err)
	}
	defer func() { _ = client.Close() }()

	addCtx, addCancel := context.WithTimeout(ctx, defaultRequestTimeout)
	defer addCancel()
	resp, err := client.MemberAddAsLearner(addCtx, peerURLs)
	if err != nil {
		return nil, fmt.Errorf("unable to add an etcd learner: %w", membershipError(err))
	}
	return membersOf(resp.Members), nil
}

func (c *Client) MemberPromote(ctx context.Context, address string, tlsConfig *tls.Config, id uint64) error {
	client, err := newClient(fmt.Sprintf("https://%s", address), tlsConfig)
	if err != nil {
		return fmt.Errorf("unable to create an etcd client: %w", err)
	}
	defer func() { _ = client.Close() }()

	promoteCtx, promoteCancel := context.WithTimeout(ctx, defaultRequestTimeout)
	defer promoteCancel()
	if _, err := client.MemberPromote(promoteCtx, id); err != nil {
		return fmt.Errorf("unable to promote the etcd member %x: %w", id, membershipError(err))
	}
	return nil
}

func (c *Client) MemberUpdate(
	ctx context.Context,
	address string,
	tlsConfig *tls.Config,
	id uint64,
	peerURLs []string,
) error {
	client, err := newClient(fmt.Sprintf("https://%s", address), tlsConfig)
	if err != nil {
		return fmt.Errorf("unable to create an etcd client: %w", err)
	}
	defer func() { _ = client.Close() }()

	updateCtx, updateCancel := context.WithTimeout(ctx, defaultRequestTimeout)
	defer updateCancel()
	if _, err := client.MemberUpdate(updateCtx, id, peerURLs); err != nil {
		return fmt.Errorf("unable to update the etcd member %x: %w", id, membershipError(err))
	}
	return nil
}

func (c *Client) ServingCertificate(
	ctx context.Context,
	address string,
	tlsConfig *tls.Config,
) (*x509.Certificate, error) {
	// A plain TLS handshake, not gRPC, so that the certificate is verified under the ServerName alone and not also
	// under the address that it connects to.
	dialer := &tls.Dialer{NetDialer: &net.Dialer{Timeout: defaultRequestTimeout}, Config: tlsConfig.Clone()}
	dialCtx, cancel := context.WithTimeout(ctx, defaultRequestTimeout)
	defer cancel()
	conn, err := dialer.DialContext(dialCtx, "tcp", address)
	if err != nil {
		return nil, fmt.Errorf("unable to make a TLS handshake with %s: %w", address, err)
	}
	defer func() { _ = conn.Close() }()
	tlsConn, ok := conn.(*tls.Conn)
	if !ok {
		return nil, fmt.Errorf("the connection to %s is not a TLS connection", address)
	}
	certificates := tlsConn.ConnectionState().PeerCertificates
	if len(certificates) == 0 {
		return nil, fmt.Errorf("the server at %s presented no certificate", address)
	}
	return certificates[0], nil
}

func (c *Client) Learner(ctx context.Context, clientURL string, tlsConfig *tls.Config) (bool, error) {
	client, err := newClient(clientURL, tlsConfig)
	if err != nil {
		return false, fmt.Errorf("unable to create an etcd client: %w", err)
	}
	defer func() { _ = client.Close() }()

	statusCtx, statusCancel := context.WithTimeout(ctx, defaultMemberStatusTimeout)
	defer statusCancel()
	resp, err := client.Status(statusCtx, clientURL)
	if err != nil {
		return false, fmt.Errorf("unable to get the status of the etcd member at %s: %w", clientURL, err)
	}
	return resp.IsLearner, nil
}

func (c *Client) Leader(ctx context.Context, clientURL string, tlsConfig *tls.Config) (uint64, error) {
	client, err := newClient(clientURL, tlsConfig)
	if err != nil {
		return 0, fmt.Errorf("unable to create an etcd client: %w", err)
	}
	defer func() { _ = client.Close() }()

	statusCtx, statusCancel := context.WithTimeout(ctx, defaultRequestTimeout)
	defer statusCancel()
	resp, err := client.Status(statusCtx, clientURL)
	if err != nil {
		return 0, fmt.Errorf("unable to get the status of the etcd member at %s: %w", clientURL, err)
	}
	return resp.Leader, nil
}

func (c *Client) MoveLeader(ctx context.Context, clientURL string, tlsConfig *tls.Config, transfereeID uint64) error {
	client, err := newClient(clientURL, tlsConfig)
	if err != nil {
		return fmt.Errorf("unable to create an etcd client: %w", err)
	}
	defer func() { _ = client.Close() }()

	moveCtx, moveCancel := context.WithTimeout(ctx, defaultRequestTimeout)
	defer moveCancel()
	if _, err := client.MoveLeader(moveCtx, transfereeID); err != nil {
		return fmt.Errorf("unable to move the leadership to the etcd member %x: %w", transfereeID, err)
	}
	return nil
}
