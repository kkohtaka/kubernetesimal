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

package apiserverclient

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	nethttp "net/http"
	"time"
)

const (
	// loadedEncryptionConfigMetric is the metric in which kube-apiserver reports the hash of the encryption
	// configuration that it has loaded, with the labels apiserver_id_hash and hash, as the experiment of issue #820
	// found it in v1.37.0.
	loadedEncryptionConfigMetric = "apiserver_encryption_config_controller_last_config_info"
	// hashLabel is the label of the metric that holds the hash.
	hashLabel = "hash"
	// metricsTimeout is how long a request for /metrics may take. The answer of kube-apiserver is about 3 MB.
	metricsTimeout = 30 * time.Second
	// maxMetricsLine is the longest line of /metrics that is read.
	maxMetricsLine = 1 << 20
)

func (c *Client) LoadedEncryptionConfig(
	ctx context.Context,
	address, serverName string,
	tlsConfig *tls.Config,
) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, metricsTimeout)
	defer cancel()
	req, err := nethttp.NewRequestWithContext(ctx, nethttp.MethodGet, "https://"+address+"/metrics", nil)
	if err != nil {
		return "", err
	}
	// The text format, which every version of kube-apiserver answers with, and which is read line by line.
	req.Header.Set("Accept", "text/plain;version=0.0.4")
	verified := tlsConfig.Clone()
	if verified == nil {
		verified = &tls.Config{MinVersion: tls.VersionTLS12}
	}
	verified.ServerName = serverName
	// A transport of its own is used for one request only, so it keeps no connection open afterwards.
	transport := &nethttp.Transport{TLSClientConfig: verified, DisableKeepAlives: true}
	defer transport.CloseIdleConnections()
	resp, err := (&nethttp.Client{Transport: transport}).Do(req)
	if err != nil {
		return "", fmt.Errorf("unable to ask %s for its metrics: %w", address, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != nethttp.StatusOK {
		return "", fmt.Errorf("%s answered a request for its metrics with the HTTP status %d", address, resp.StatusCode)
	}

	hash, err := readLoadedEncryptionConfig(bufio.NewScanner(resp.Body))
	if err != nil {
		return "", fmt.Errorf("unable to read the metrics of %s: %w", address, err)
	}
	return hash, nil
}

// readLoadedEncryptionConfig reads the metrics line by line, keeping one line at a time, and returns the value of the
// label hash of the one series of the metric, or "" when there is none.
func readLoadedEncryptionConfig(scanner *bufio.Scanner) (string, error) {
	scanner.Buffer(make([]byte, 0, 64<<10), maxMetricsLine)
	name := []byte(loadedEncryptionConfigMetric)
	hash := ""
	found := false
	for scanner.Scan() {
		line := scanner.Bytes()
		rest, ok := bytes.CutPrefix(line, name)
		if !ok || len(rest) == 0 || (rest[0] != '{' && rest[0] != ' ') {
			continue
		}
		if found {
			return "", errors.New("more than one series of " + loadedEncryptionConfigMetric)
		}
		found = true
		labels, err := parseLabels(rest)
		if err != nil {
			return "", fmt.Errorf("the series of %s cannot be read: %w", loadedEncryptionConfigMetric, err)
		}
		if hash, ok = labels[hashLabel]; !ok {
			return "", errors.New("the series of " + loadedEncryptionConfigMetric + " has no label " + hashLabel)
		}
	}
	if err := scanner.Err(); err != nil {
		return "", err
	}
	return hash, nil
}

// parseLabels reads the labels of a series of the text format, from what follows the name of the metric, such as
// {a="b",c="d"} 1.
func parseLabels(s []byte) (map[string]string, error) {
	labels := map[string]string{}
	s = skipSpaces(s)
	if len(s) == 0 || s[0] != '{' {
		return labels, nil
	}
	s = s[1:]
	for {
		s = skipSpaces(s)
		if len(s) > 0 && s[0] == '}' {
			return labels, nil
		}
		label, rest, err := readLabelName(s)
		if err != nil {
			return nil, err
		}
		rest = skipSpaces(rest)
		if len(rest) < 2 || rest[0] != '=' {
			return nil, fmt.Errorf("the label %s has no value", label)
		}
		value, rest, err := readLabelValue(skipSpaces(rest[1:]))
		if err != nil {
			return nil, fmt.Errorf("the value of the label %s: %w", label, err)
		}
		labels[label] = value
		s = skipSpaces(rest)
		if len(s) > 0 && s[0] == ',' {
			s = s[1:]
		}
	}
}

// skipSpaces returns s without the spaces and tabs that it begins with.
func skipSpaces(s []byte) []byte {
	return bytes.TrimLeft(s, " \t")
}

// readLabelName reads the name of a label, and returns it with what follows it.
func readLabelName(s []byte) (string, []byte, error) {
	end := 0
	for end < len(s) && (s[end] == '_' || s[end] >= 'a' && s[end] <= 'z' || s[end] >= 'A' && s[end] <= 'Z' ||
		end > 0 && s[end] >= '0' && s[end] <= '9') {
		end++
	}
	if end == 0 {
		return "", nil, errors.New("a label has no name")
	}
	return string(s[:end]), s[end:], nil
}

// readLabelValue reads a quoted value of a label, with its escapes, and returns it with what follows it.
func readLabelValue(s []byte) (string, []byte, error) {
	if len(s) == 0 || s[0] != '"' {
		return "", nil, errors.New("it is not quoted")
	}
	s = s[1:]
	var value []byte
	for len(s) > 0 {
		switch {
		case s[0] == '"':
			return string(value), s[1:], nil
		case s[0] == '\\' && len(s) > 1:
			if s[1] == 'n' {
				value = append(value, '\n')
			} else {
				value = append(value, s[1])
			}
			s = s[2:]
		default:
			value = append(value, s[0])
			s = s[1:]
		}
	}
	return "", nil, errors.New("it does not end")
}
