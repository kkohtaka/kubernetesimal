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

package ssh

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"

	"golang.org/x/crypto/ssh"
	"sigs.k8s.io/controller-runtime/pkg/log"
)

// StartSSHConnection connects to a machine and logs in as user. It gives up when the context ends, and the context should
// have a deadline: without one, a machine that accepts the connection and then says nothing is waited for forever.
//
// The SSH server of the machine is asked only for an Ed25519 host key, and has to prove that it holds hostKey during
// the key exchange. That comes before the client authenticates, so a server that does not prove it receives neither a
// signature nor a command, and StartSSHConnection returns a HostKeyError.
func StartSSHConnection(
	ctx context.Context,
	user string,
	privateKey []byte,
	hostKey ssh.PublicKey,
	address string,
	port int,
) (*ssh.Client, func(), error) {
	if hostKey == nil {
		return nil, nil, errors.New("no host key is expected of the machine")
	}
	signer, err := ssh.ParsePrivateKey(privateKey)
	if err != nil {
		return nil, nil, fmt.Errorf("unable to parse private key: %w", err)
	}

	checker := &hostKeyChecker{expected: hostKey}
	config := &ssh.ClientConfig{
		User: user,
		Auth: []ssh.AuthMethod{
			ssh.PublicKeys(signer),
		},
		HostKeyCallback: checker.check,
		// The machine may have host keys of other types as well. Only the expected one is asked for.
		HostKeyAlgorithms: []string{ssh.KeyAlgoED25519},
	}

	target := net.JoinHostPort(address, strconv.Itoa(port))
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", target)
	if err != nil {
		return nil, nil, fmt.Errorf("could not dial: %w", err)
	}
	// The handshake reads from the connection, which the deadline of the context has to end as well.
	if deadline, ok := ctx.Deadline(); ok {
		if err := conn.SetDeadline(deadline); err != nil {
			_ = conn.Close()
			return nil, nil, fmt.Errorf("could not dial: %w", err)
		}
	}
	clientConn, channels, requests, err := ssh.NewClientConn(conn, target, config)
	if err != nil {
		_ = conn.Close()
		if mismatch := checker.mismatch(); mismatch != nil {
			return nil, nil, &HostKeyError{Err: fmt.Errorf("could not dial: %w", mismatch)}
		}
		return nil, nil, fmt.Errorf("could not dial: %w", err)
	}
	// The deadline was for logging in. How long a command may take is up to RunCommandOverSSHSession.
	if err := conn.SetDeadline(noDeadline); err != nil {
		_ = clientConn.Close()
		return nil, nil, fmt.Errorf("could not dial: %w", err)
	}

	client := ssh.NewClient(clientConn, channels, requests)
	// The caller is done with the client when it calls this, and has nothing to do about a failure to close it.
	return client, func() { _ = client.Close() }, nil
}

// hostKeyChecker accepts only one host key, and remembers when a server presented another one.
type hostKeyChecker struct {
	expected ssh.PublicKey

	mu  sync.Mutex
	err error
}

func (c *hostKeyChecker) check(hostname string, remote net.Addr, key ssh.PublicKey) error {
	err := ssh.FixedHostKey(c.expected)(hostname, remote, key)
	if err != nil {
		c.mu.Lock()
		defer c.mu.Unlock()
		c.err = fmt.Errorf("the SSH server presented the host key %s, not the expected %s: %w",
			ssh.FingerprintSHA256(key), ssh.FingerprintSHA256(c.expected), err)
	}
	return err
}

// mismatch returns the error of a host key that was not the expected one, or nil.
func (c *hostKeyChecker) mismatch() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.err
}

// RunCommandOverSSHSession runs a command with stdin as its standard input, and waits for it. A nil stdin gives the
// command an empty standard input. When the context ends first, it closes the connection, which is the only way to
// stop waiting, and returns the error of the context.
//
// The standard input is not logged: it can hold private keys.
func RunCommandOverSSHSession(ctx context.Context, client *ssh.Client, cmd string, stdin io.Reader) error {
	_, err := outputOverSSHSession(ctx, client, cmd, stdin)
	return err
}

// outputOverSSHSession runs a command as RunCommandOverSSHSession does, and returns what it printed on its standard
// output, also when it failed.
func outputOverSSHSession(ctx context.Context, client *ssh.Client, cmd string, stdin io.Reader) (string, error) {
	logger := log.FromContext(ctx)

	session, err := client.NewSession()
	if err != nil {
		return "", fmt.Errorf("could not create SSH session: %w", err)
	}
	defer func() { _ = session.Close() }()

	var out, errOut bytes.Buffer
	session.Stdin = stdin
	session.Stdout = &out
	session.Stderr = &errOut

	done := make(chan error, 1)
	go func() { done <- session.Run(cmd) }()

	select {
	case err = <-done:
	case <-ctx.Done():
		_ = client.Close()
		// Closing the connection ends the command. What it returns then says nothing new.
		if runErr := <-done; runErr != nil {
			logger.V(4).Info("The command ended when its connection was closed.", "reason", runErr.Error())
		}
		err = ctx.Err()
	}
	if err != nil {
		var exitErr *ssh.ExitError
		if errors.As(err, &exitErr) {
			// The command ran and exited with a status other than zero, which the caller tells apart: the status can
			// mean a state of the machine rather than a failure. What it printed on its standard error is in the error.
			logger.V(1).Info("A command exited with a status other than zero.", "cmd", cmd,
				"status", exitErr.ExitStatus(), "errOut", errOut.String())
			return out.String(), &CommandError{
				Err:    fmt.Errorf("unable to complete a command: %w: %s", err, lastLines(errOut.String())),
				Stderr: errOut.String(),
			}
		}
		logger.Error(err, "Could not complete a command", "cmd", cmd, "errOut", errOut.String())
		return out.String(), &CommandError{
			Err:    fmt.Errorf("unable to complete a command: %w", err),
			Stderr: errOut.String(),
		}
	}
	logger.V(4).Info("Succeeded in completing a command", "cmd", cmd, "out", out.String())
	return out.String(), nil
}

// maxErrOut is how much of the end of what a command printed on its standard error goes into its error.
const maxErrOut = 1024

// lastLines returns the end of what a command printed on its standard error, at most maxErrOut bytes of it.
func lastLines(errOut string) string {
	errOut = strings.TrimSpace(errOut)
	if len(errOut) > maxErrOut {
		errOut = errOut[len(errOut)-maxErrOut:]
	}
	return errOut
}
