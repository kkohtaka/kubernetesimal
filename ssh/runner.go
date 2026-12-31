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
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"golang.org/x/crypto/ssh"
)

// ConnectError says that a command was not run, because no SSH session with the machine could be set up. Its message
// is the message of the error it wraps.
type ConnectError struct {
	Err error
}

func (e *ConnectError) Error() string {
	return e.Err.Error()
}

func (e *ConnectError) Unwrap() error {
	return e.Err
}

// HostKeyError says that a command was not run, because the SSH server of the machine did not prove that it holds
// the host key that the machine was expected to have. The client did not authenticate to that server and sent it no
// command. Its message is the message of the error it wraps.
type HostKeyError struct {
	Err error
}

func (e *HostKeyError) Error() string {
	return e.Err.Error()
}

func (e *HostKeyError) Unwrap() error {
	return e.Err
}

// CommandError says that a command ran on the machine and failed, or did not finish in time. Stderr is what it wrote
// to its standard error. Its message is the message of the error it wraps.
type CommandError struct {
	Err    error
	Stderr string
}

func (e *CommandError) Error() string {
	return e.Err.Error()
}

func (e *CommandError) Unwrap() error {
	return e.Err
}

const (
	// DefaultConnectTimeout is how long a Runner waits for a machine to accept a connection and a login.
	DefaultConnectTimeout = 10 * time.Second
	// DefaultCommandTimeout is how long a Runner waits for a command. The commands that the operator runs download
	// etcd and start it, which takes a few minutes on a slow network.
	DefaultCommandTimeout = 10 * time.Minute
)

// noDeadline removes a deadline from a connection.
var noDeadline time.Time

// Runner runs commands on machines over SSH. A machine that does not answer costs it at most ConnectTimeout, and a
// command that does not finish at most CommandTimeout. A time limit of zero means the default.
type Runner struct {
	ConnectTimeout time.Duration
	CommandTimeout time.Duration
}

// NewRunner returns a Runner with the default time limits.
func NewRunner() *Runner {
	return &Runner{
		ConnectTimeout: DefaultConnectTimeout,
		CommandTimeout: DefaultCommandTimeout,
	}
}

// Run connects to a machine, logs in as user, and runs one command on it, with stdin as its standard input. hostKey is the public Ed25519 host key that the machine is
// expected to have, as a line of an authorized_keys file. Run returns an error before it dials when hostKey cannot be
// read, a HostKeyError when the SSH server of the machine did not prove that it holds hostKey, a ConnectError when it
// could not connect otherwise, and a CommandError when the command ran and failed, or did not finish in time.
func (r *Runner) Run(
	ctx context.Context,
	user string,
	privateKey, hostKey []byte,
	address string,
	port int,
	command string,
	stdin io.Reader,
) error {
	_, err := r.Output(ctx, user, privateKey, hostKey, address, port, command, stdin)
	return err
}

// Output runs a command as Run does, and returns what the command printed on its standard output, also when it
// failed.
func (r *Runner) Output(
	ctx context.Context,
	user string,
	privateKey, hostKey []byte,
	address string,
	port int,
	command string,
	stdin io.Reader,
) (string, error) {
	expected, _, _, _, err := ssh.ParseAuthorizedKey(hostKey)
	if err != nil {
		return "", fmt.Errorf("unable to parse the host key that the machine is expected to have: %w", err)
	}

	connectCtx, cancelConnect := context.WithTimeout(ctx, orDefault(r.ConnectTimeout, DefaultConnectTimeout))
	defer cancelConnect()
	client, closer, err := StartSSHConnection(connectCtx, user, privateKey, expected, address, port)
	if err != nil {
		var hostKeyErr *HostKeyError
		if errors.As(err, &hostKeyErr) {
			return "", hostKeyErr
		}
		return "", &ConnectError{Err: err}
	}
	defer closer()

	commandCtx, cancelCommand := context.WithTimeout(ctx, orDefault(r.CommandTimeout, DefaultCommandTimeout))
	defer cancelCommand()
	return outputOverSSHSession(commandCtx, client, command, stdin)
}

func orDefault(timeout, fallback time.Duration) time.Duration {
	if timeout > 0 {
		return timeout
	}
	return fallback
}
