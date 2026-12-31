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

package ssh_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"errors"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/ssh"

	kssh "github.com/kkohtaka/kubernetesimal/ssh"
)

// server is an SSH server that accepts one public key and answers every command with a fixed exit status.
type server struct {
	host string
	port int
	// hostKey is the public host key of the server, as a line of an authorized_keys file.
	hostKey []byte

	// hang, when it is not nil, keeps the server from answering a command until it is closed.
	hang chan struct{}
	// stderr is what every command writes to its standard error. It is set under mu.
	stderr string
	// stdout is what every command writes to its standard output. It is set under mu.
	stdout string

	mu       sync.Mutex
	auths    int
	users    []string
	commands []string
	// stdins holds the standard input that each command received, in order.
	stdins []string
}

// authAttempts returns how many times a client tried to authenticate to the server, with any method.
func (s *server) authAttempts() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.auths
}

func (s *server) recorded() (users, commands []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.users...), append([]string(nil), s.commands...)
}

func startServer(t *testing.T, authorizedKey []byte, exitStatus uint32) *server {
	t.Helper()
	return startServerWithHostKeys(t, authorizedKey, exitStatus, newHostSigner(t))
}

// startServerWithHostKeys starts a server that presents host keys. Its hostKey is the first of them.
func startServerWithHostKeys(t *testing.T, authorizedKey []byte, exitStatus uint32, hostSigners ...ssh.Signer) *server {
	t.Helper()

	allowed, _, _, _, err := ssh.ParseAuthorizedKey(authorizedKey)
	require.NoError(t, err)

	s := &server{hostKey: ssh.MarshalAuthorizedKey(hostSigners[0].PublicKey())}
	config := &ssh.ServerConfig{
		AuthLogCallback: func(ssh.ConnMetadata, string, error) {
			s.mu.Lock()
			defer s.mu.Unlock()
			s.auths++
		},
		PublicKeyCallback: func(_ ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
			if !bytes.Equal(key.Marshal(), allowed.Marshal()) {
				return nil, errors.New("unknown public key")
			}
			return &ssh.Permissions{}, nil
		},
	}
	for _, hostSigner := range hostSigners {
		config.AddHostKey(hostSigner)
	}

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = listener.Close() })

	addr, ok := listener.Addr().(*net.TCPAddr)
	require.True(t, ok)
	s.host, s.port = addr.IP.String(), addr.Port

	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go s.serve(conn, config, exitStatus)
		}
	}()
	return s
}

func (s *server) serve(conn net.Conn, config *ssh.ServerConfig, exitStatus uint32) {
	defer func() { _ = conn.Close() }()

	serverConn, channels, requests, err := ssh.NewServerConn(conn, config)
	if err != nil {
		return
	}
	go ssh.DiscardRequests(requests)

	for newChannel := range channels {
		if newChannel.ChannelType() != "session" {
			_ = newChannel.Reject(ssh.UnknownChannelType, "only sessions are served")
			continue
		}
		channel, channelRequests, err := newChannel.Accept()
		if err != nil {
			return
		}
		for request := range channelRequests {
			if request.Type != "exec" {
				_ = request.Reply(false, nil)
				continue
			}
			var payload struct{ Command string }
			if err := ssh.Unmarshal(request.Payload, &payload); err != nil {
				_ = request.Reply(false, nil)
				continue
			}

			s.mu.Lock()
			s.users = append(s.users, serverConn.User())
			s.commands = append(s.commands, payload.Command)
			s.mu.Unlock()

			_ = request.Reply(true, nil)
			// The command reads its standard input to the end, which the client closes when it has sent it all.
			stdin, _ := io.ReadAll(channel)
			s.mu.Lock()
			s.stdins = append(s.stdins, string(stdin))
			s.mu.Unlock()
			if s.hang != nil {
				<-s.hang
			}
			s.mu.Lock()
			stderr, stdout := s.stderr, s.stdout
			s.mu.Unlock()
			if stdout != "" {
				_, _ = channel.Write([]byte(stdout))
			}
			if stderr != "" {
				_, _ = channel.Stderr().Write([]byte(stderr))
			}
			_, _ = channel.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{exitStatus}))
			_ = channel.Close()
		}
	}
}

// newHostSigner returns a new Ed25519 host key.
func newHostSigner(t *testing.T) ssh.Signer {
	t.Helper()
	_, hostKey, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	hostSigner, err := ssh.NewSignerFromKey(hostKey)
	require.NoError(t, err)
	return hostSigner
}

// newHostKey returns the public key of a new Ed25519 host key, as a line of an authorized_keys file.
func newHostKey(t *testing.T) []byte {
	t.Helper()
	return ssh.MarshalAuthorizedKey(newHostSigner(t).PublicKey())
}

// testUser is the user that the tests log in as, when the user does not matter to them.
const testUser = "kubernetesimal"

func newKeyPair(t *testing.T) (privateKey, publicKey []byte) {
	t.Helper()
	privateKey, publicKey, err := kssh.GenerateKeyPair(func(o *kssh.KeyPairOption) { o.BitSize = 2048 })
	require.NoError(t, err)
	return privateKey, publicKey
}

func TestRunnerRunsACommandOnTheMachine(t *testing.T) {
	privateKey, publicKey := newKeyPair(t)
	s := startServer(t, publicKey, 0)

	err := kssh.NewRunner().Run(context.Background(), testUser, privateKey, s.hostKey, s.host, s.port, "sudo /opt/bin/start-cluster.sh", nil)
	require.NoError(t, err)

	users, commands := s.recorded()
	assert.Equal(t, []string{testUser}, users)
	assert.Equal(t, []string{"sudo /opt/bin/start-cluster.sh"}, commands)
}

func TestRunnerGivesTheCommandItsStandardInput(t *testing.T) {
	privateKey, publicKey := newKeyPair(t)
	s := startServer(t, publicKey, 0)

	script := "#!/usr/bin/env bash\necho hello\n"
	err := kssh.NewRunner().Run(context.Background(), testUser, privateKey, s.hostKey, s.host, s.port, "sudo bash -s",
		strings.NewReader(script))
	require.NoError(t, err)

	_, commands := s.recorded()
	assert.Equal(t, []string{"sudo bash -s"}, commands)
	s.mu.Lock()
	defer s.mu.Unlock()
	assert.Equal(t, []string{script}, s.stdins)
}

func TestRunnerLogsInAsTheUserItIsGiven(t *testing.T) {
	t.Run("[ETCD-121] the machine sees the user that the Runner is given, and no other", func(t *testing.T) {
		privateKey, publicKey := newKeyPair(t)
		s := startServer(t, publicKey, 0)

		for _, user := range []string{"kubernetesimal", "fedora"} {
			err := kssh.NewRunner().Run(context.Background(), user, privateKey, s.hostKey, s.host, s.port, "true", nil)
			require.NoError(t, err)
		}

		users, _ := s.recorded()
		assert.Equal(t, []string{"kubernetesimal", "fedora"}, users)
	})
}

func TestRunnerReportsACommandThatFails(t *testing.T) {
	privateKey, publicKey := newKeyPair(t)
	s := startServer(t, publicKey, 1)

	err := kssh.NewRunner().Run(context.Background(), testUser, privateKey, s.hostKey, s.host, s.port, "false", nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unable to complete a command")

	var connectErr *kssh.ConnectError
	assert.False(t, errors.As(err, &connectErr), "a command that ran and failed is not a failure to connect")

	_, commands := s.recorded()
	assert.Equal(t, []string{"false"}, commands)
}

func TestRunnerReportsTheExitStatusOfACommandThatFails(t *testing.T) {
	privateKey, publicKey := newKeyPair(t)
	s := startServer(t, publicKey, 3)

	err := kssh.NewRunner().Run(context.Background(), testUser, privateKey, s.hostKey, s.host, s.port, "false", nil)
	require.Error(t, err)
	// The setup of an etcd member tells the exit status 3 apart (ETCD-177).
	var exited interface{ ExitStatus() int }
	require.True(t, errors.As(err, &exited), "the error does not carry the exit status: %v", err)
	assert.Equal(t, 3, exited.ExitStatus())
}

func TestRunnerReportsTheStandardErrorOfACommandThatFails(t *testing.T) {
	privateKey, publicKey := newKeyPair(t)
	s := startServer(t, publicKey, 1)
	s.mu.Lock()
	s.stderr = "first line\nlast line\n"
	s.mu.Unlock()

	err := kssh.NewRunner().Run(context.Background(), testUser, privateKey, s.hostKey, s.host, s.port, "false", nil)
	var commandErr *kssh.CommandError
	require.ErrorAs(t, err, &commandErr)
	assert.Equal(t, "first line\nlast line\n", commandErr.Stderr)
}

func TestRunnerReturnsTheStandardOutputOfACommand(t *testing.T) {
	privateKey, publicKey := newKeyPair(t)
	s := startServer(t, publicKey, 0)
	s.mu.Lock()
	s.stdout = "kubelet-version: Kubernetes v1.37.0\n"
	s.mu.Unlock()

	out, err := kssh.NewRunner().Output(context.Background(), testUser, privateKey, s.hostKey, s.host, s.port,
		"sudo bash -s", strings.NewReader("echo\n"))
	require.NoError(t, err)
	assert.Equal(t, "kubelet-version: Kubernetes v1.37.0\n", out)
	_, commands := s.recorded()
	assert.Equal(t, []string{"sudo bash -s"}, commands)
}

func TestRunnerReturnsTheStandardOutputOfACommandThatFails(t *testing.T) {
	privateKey, publicKey := newKeyPair(t)
	s := startServer(t, publicKey, 1)
	s.mu.Lock()
	s.stdout = "printed\n"
	s.stderr = "failed\n"
	s.mu.Unlock()

	out, err := kssh.NewRunner().Output(context.Background(), testUser, privateKey, s.hostKey, s.host, s.port, "false", nil)
	var commandErr *kssh.CommandError
	require.ErrorAs(t, err, &commandErr)
	assert.Equal(t, "failed\n", commandErr.Stderr)
	assert.Equal(t, "printed\n", out)
}

func TestRunnerOutputReportsAMachineThatRefusesTheKey(t *testing.T) {
	privateKey, _ := newKeyPair(t)
	_, otherPublicKey := newKeyPair(t)
	s := startServer(t, otherPublicKey, 0)

	out, err := kssh.NewRunner().Output(context.Background(), testUser, privateKey, s.hostKey, s.host, s.port, "true", nil)
	var connectErr *kssh.ConnectError
	require.ErrorAs(t, err, &connectErr)
	assert.Empty(t, out)
}

func TestRunnerReportsAMachineThatDoesNotAnswer(t *testing.T) {
	privateKey, _ := newKeyPair(t)

	// Take a port and release it, so that nothing listens on it.
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	addr, ok := listener.Addr().(*net.TCPAddr)
	require.True(t, ok)
	require.NoError(t, listener.Close())

	err = kssh.NewRunner().Run(context.Background(), testUser, privateKey, newHostKey(t), addr.IP.String(), addr.Port, "true", nil)
	require.Error(t, err)

	var connectErr *kssh.ConnectError
	require.True(t, errors.As(err, &connectErr), "got %v", err)
	assert.Contains(t, err.Error(), "could not dial")
	assert.Equal(t, connectErr.Err.Error(), err.Error(), "the message is the one of the underlying error")
}

func TestRunnerReportsAMachineThatRefusesTheKey(t *testing.T) {
	privateKey, _ := newKeyPair(t)
	_, otherPublicKey := newKeyPair(t)
	s := startServer(t, otherPublicKey, 0)

	err := kssh.NewRunner().Run(context.Background(), testUser, privateKey, s.hostKey, s.host, s.port, "true", nil)
	require.Error(t, err)

	var connectErr *kssh.ConnectError
	require.True(t, errors.As(err, &connectErr), "got %v", err)
	assert.Contains(t, err.Error(), "could not dial")

	_, commands := s.recorded()
	assert.Empty(t, commands)
}

func TestRunnerReportsAPrivateKeyItCannotRead(t *testing.T) {
	err := kssh.NewRunner().Run(context.Background(), testUser, []byte("not a key"), newHostKey(t), "127.0.0.1", 22, "true", nil)
	require.Error(t, err)

	var connectErr *kssh.ConnectError
	require.True(t, errors.As(err, &connectErr), "got %v", err)
	assert.Contains(t, err.Error(), "unable to parse private key")
}

// startSilentListener accepts connections and never says anything on them, like a machine whose SSH server hangs.
func startSilentListener(t *testing.T) (string, int) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)

	var (
		mu    sync.Mutex
		conns []net.Conn
	)
	t.Cleanup(func() {
		_ = listener.Close()
		mu.Lock()
		defer mu.Unlock()
		for _, conn := range conns {
			_ = conn.Close()
		}
	})
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			mu.Lock()
			conns = append(conns, conn)
			mu.Unlock()
		}
	}()

	addr, ok := listener.Addr().(*net.TCPAddr)
	require.True(t, ok)
	return addr.IP.String(), addr.Port
}

// within fails the test when f takes longer than the limit, and returns what f returned.
func within(t *testing.T, limit time.Duration, f func() error) error {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- f() }()
	select {
	case err := <-done:
		return err
	case <-time.After(limit):
		t.Fatalf("still running after %s", limit)
		return nil
	}
}

func TestRunnerGivesUpOnAMachineThatDoesNotCompleteTheConnection(t *testing.T) {
	t.Run("[ETCD-081] a machine that accepts a connection and says nothing is given up on", func(t *testing.T) {
		privateKey, _ := newKeyPair(t)
		host, port := startSilentListener(t)

		runner := kssh.NewRunner()
		runner.ConnectTimeout = 300 * time.Millisecond

		err := within(t, 5*time.Second, func() error {
			return runner.Run(context.Background(), testUser, privateKey, newHostKey(t), host, port, "true", nil)
		})
		require.Error(t, err)

		var connectErr *kssh.ConnectError
		require.True(t, errors.As(err, &connectErr), "got %v", err)
	})
}

func TestRunnerGivesUpOnACommandThatDoesNotFinish(t *testing.T) {
	t.Run("[ETCD-081] a command that does not finish is given up on", func(t *testing.T) {
		privateKey, publicKey := newKeyPair(t)
		s := startServer(t, publicKey, 0)
		s.hang = make(chan struct{})
		t.Cleanup(func() { close(s.hang) })

		runner := kssh.NewRunner()
		runner.CommandTimeout = 300 * time.Millisecond

		err := within(t, 5*time.Second, func() error {
			return runner.Run(context.Background(), testUser, privateKey, s.hostKey, s.host, s.port, "sleep infinity", nil)
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "unable to complete a command")
		assert.ErrorIs(t, err, context.DeadlineExceeded)

		var connectErr *kssh.ConnectError
		assert.False(t, errors.As(err, &connectErr), "the machine was reached, so this is not a failure to connect")

		_, commands := s.recorded()
		assert.Equal(t, []string{"sleep infinity"}, commands)
	})
}

func TestRunnerStopsWaitingForACommandWhenItIsCancelled(t *testing.T) {
	// This claims no requirement: here the caller gives up, not the time limits of the Runner.
	t.Run("a command is not waited for after the caller gave up", func(t *testing.T) {
		privateKey, publicKey := newKeyPair(t)
		s := startServer(t, publicKey, 0)
		s.hang = make(chan struct{})
		t.Cleanup(func() { close(s.hang) })

		ctx, cancel := context.WithCancel(context.Background())
		go func() {
			time.Sleep(300 * time.Millisecond)
			cancel()
		}()

		err := within(t, 5*time.Second, func() error {
			return kssh.NewRunner().Run(ctx, testUser, privateKey, s.hostKey, s.host, s.port, "sleep infinity", nil)
		})
		require.Error(t, err)
		assert.ErrorIs(t, err, context.Canceled)
	})
}

func TestRunnerWithoutTimeLimitsUsesTheDefaults(t *testing.T) {
	privateKey, publicKey := newKeyPair(t)
	s := startServer(t, publicKey, 0)

	// A limit of zero, or below, would end every connection before it starts.
	for _, runner := range []*kssh.Runner{
		{},
		{ConnectTimeout: -time.Second, CommandTimeout: -time.Second},
	} {
		err := runner.Run(context.Background(), testUser, privateKey, s.hostKey, s.host, s.port, "true", nil)
		require.NoError(t, err)
	}

	_, commands := s.recorded()
	assert.Equal(t, []string{"true", "true"}, commands)
}

func TestRunnerHasTimeLimitsUnlessToldOtherwise(t *testing.T) {
	runner := kssh.NewRunner()
	assert.Positive(t, runner.ConnectTimeout)
	assert.Positive(t, runner.CommandTimeout)
	assert.Greater(t, runner.CommandTimeout, runner.ConnectTimeout)
}

// newRSAHostSigner returns a new RSA host key.
func newRSAHostSigner(t *testing.T) ssh.Signer {
	t.Helper()
	privateKey, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	hostSigner, err := ssh.NewSignerFromKey(privateKey)
	require.NoError(t, err)
	return hostSigner
}

func TestRunnerChecksTheHostKeyOfTheMachine(t *testing.T) {
	t.Run("[ETCD-092] a command is run on a machine that proves that it holds the expected host key", func(t *testing.T) {
		privateKey, publicKey := newKeyPair(t)
		s := startServer(t, publicKey, 0)

		err := kssh.NewRunner().Run(context.Background(), testUser, privateKey, s.hostKey, s.host, s.port, "true", nil)
		require.NoError(t, err)

		_, commands := s.recorded()
		assert.Equal(t, []string{"true"}, commands)
	})

	t.Run("[ETCD-092] a command is run on a machine that also has host keys of other types", func(t *testing.T) {
		privateKey, publicKey := newKeyPair(t)
		expected := newHostSigner(t)
		s := startServerWithHostKeys(t, publicKey, 0, newRSAHostSigner(t), expected)

		err := kssh.NewRunner().Run(
			context.Background(), testUser, privateKey, ssh.MarshalAuthorizedKey(expected.PublicKey()), s.host, s.port, "true", nil)
		require.NoError(t, err)

		_, commands := s.recorded()
		assert.Equal(t, []string{"true"}, commands)
	})

	for _, tc := range []struct {
		name  string
		start func(t *testing.T, authorizedKey []byte) (s *server, expected []byte)
	}{
		{
			name: "the host key of another machine",
			start: func(t *testing.T, authorizedKey []byte) (*server, []byte) {
				other := startServer(t, authorizedKey, 0)
				return startServer(t, authorizedKey, 0), other.hostKey
			},
		},
		{
			name: "a host key that nobody expects",
			start: func(t *testing.T, authorizedKey []byte) (*server, []byte) {
				return startServer(t, authorizedKey, 0), newHostKey(t)
			},
		},
		{
			name: "a host key of the expected type next to one of another type",
			start: func(t *testing.T, authorizedKey []byte) (*server, []byte) {
				return startServerWithHostKeys(t, authorizedKey, 0, newRSAHostSigner(t), newHostSigner(t)), newHostKey(t)
			},
		},
	} {
		t.Run("[ETCD-092] a machine that presents "+tc.name+" is not authenticated to and gets no command",
			func(t *testing.T) {
				privateKey, publicKey := newKeyPair(t)
				s, expected := tc.start(t, publicKey)

				err := kssh.NewRunner().Run(context.Background(), testUser, privateKey, expected, s.host, s.port, "true", nil)
				require.Error(t, err)

				var hostKeyErr *kssh.HostKeyError
				require.True(t, errors.As(err, &hostKeyErr), "got %v", err)
				var connectErr *kssh.ConnectError
				assert.False(t, errors.As(err, &connectErr), "a wrong host key is not a failure to connect")
				assert.Equal(t, hostKeyErr.Err.Error(), err.Error(), "the message is the one of the underlying error")

				_, commands := s.recorded()
				assert.Zero(t, s.authAttempts(), "the client tried to authenticate")
				assert.Empty(t, commands)
			})
	}

	t.Run("[ETCD-092] a machine that presents only a host key of another type is not authenticated to and gets no "+
		"command", func(t *testing.T) {
		privateKey, publicKey := newKeyPair(t)
		s := startServerWithHostKeys(t, publicKey, 0, newRSAHostSigner(t))

		err := kssh.NewRunner().Run(context.Background(), testUser, privateKey, newHostKey(t), s.host, s.port, "true", nil)
		require.Error(t, err)

		_, commands := s.recorded()
		assert.Zero(t, s.authAttempts(), "the client tried to authenticate")
		assert.Empty(t, commands)
	})
}

// startCountingListener accepts connections, closes them at once, and counts them.
func startCountingListener(t *testing.T) (host string, port int, accepted func() int) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = listener.Close() })

	var (
		mu    sync.Mutex
		count int
	)
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			mu.Lock()
			count++
			mu.Unlock()
			_ = conn.Close()
		}
	}()

	addr, ok := listener.Addr().(*net.TCPAddr)
	require.True(t, ok)
	return addr.IP.String(), addr.Port, func() int {
		mu.Lock()
		defer mu.Unlock()
		return count
	}
}

func TestRunnerRefusesAHostKeyItCannotUse(t *testing.T) {
	for _, tc := range []struct {
		name    string
		hostKey []byte
	}{
		{name: "no host key", hostKey: nil},
		{name: "an empty host key", hostKey: []byte{}},
		{name: "a host key that cannot be read", hostKey: []byte("ssh-ed25519 not-a-key")},
	} {
		t.Run("[ETCD-092] "+tc.name+" is refused before anything is dialed", func(t *testing.T) {
			privateKey, _ := newKeyPair(t)
			host, port, accepted := startCountingListener(t)

			err := kssh.NewRunner().Run(context.Background(), testUser, privateKey, tc.hostKey, host, port, "true", nil)
			require.Error(t, err)
			assert.Contains(t, err.Error(), "host key")

			// A key that the operator cannot use is not a machine that is still booting.
			var connectErr *kssh.ConnectError
			assert.False(t, errors.As(err, &connectErr), "got %v", err)

			// Give a connection that was dialed the time to be accepted.
			time.Sleep(100 * time.Millisecond)
			assert.Zero(t, accepted(), "a connection was dialed")
		})
	}
}
