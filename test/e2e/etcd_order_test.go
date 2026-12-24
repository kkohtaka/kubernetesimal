//go:build e2e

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

package e2e

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/url"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kkohtaka/kubernetesimal/test/e2e/scaleup"
)

// watchCatchUpTimeout bounds how long stopping a memberOrder waits for its watch to show the members that the test saw
// by listing them.
const watchCatchUpTimeout = 30 * time.Second

// etcdNodeObject is what the watch of a memberOrder reads from an EtcdNode object.
type etcdNodeObject struct {
	Metadata struct {
		Name              string    `json:"name"`
		ResourceVersion   string    `json:"resourceVersion"`
		CreationTimestamp time.Time `json:"creationTimestamp"`
		DeletionTimestamp string    `json:"deletionTimestamp"`
	} `json:"metadata"`
	Status struct {
		Conditions []struct {
			Type   string `json:"type"`
			Status string `json:"status"`
		} `json:"conditions"`
	} `json:"status"`
}

func (o etcdNodeObject) node() scaleup.Node {
	n := scaleup.Node{
		Name:     o.Metadata.Name,
		Created:  o.Metadata.CreationTimestamp,
		Deleting: o.Metadata.DeletionTimestamp != "",
	}
	for _, c := range o.Status.Conditions {
		if c.Type == "Ready" {
			n.Ready = c.Status == "True"
		}
	}
	return n
}

// memberOrder watches the EtcdNode objects of an Etcd object and checks ETCD-025 at every event that adds one: see
// package scaleup. Unlike the polls of watchScaleUp, the watch sees every change, in the order in which the API server
// made it.
type memberOrder struct {
	mu       sync.Mutex
	order    *scaleup.Order
	problems []string
	events   int
	resumed  int
	stopped  bool
	cmd      *exec.Cmd
	done     chan struct{}
}

// watchMemberOrder lists the EtcdNode objects of the Etcd object name and starts to watch them from there. Call it
// before the change whose members it checks, and stop the memberOrder that it returns.
func watchMemberOrder(t *testing.T, name string) *memberOrder {
	t.Helper()
	path := "/apis/kubernetesimal.kkohtaka.org/v1alpha1/namespaces/" + etcdNamespace + "/etcdnodes"
	selector := "labelSelector=" + url.QueryEscape(partOfLabel+"="+name)
	var list struct {
		Metadata struct {
			ResourceVersion string `json:"resourceVersion"`
		} `json:"metadata"`
		Items []etcdNodeObject `json:"items"`
	}
	if err := json.Unmarshal([]byte(mustOutput(t, kubectl("get", "--raw", path+"?"+selector))), &list); err != nil {
		t.Fatal(err)
	}
	var nodes []scaleup.Node
	for _, item := range list.Items {
		nodes = append(nodes, item.node())
	}
	m := &memberOrder{order: scaleup.NewOrder(nodes), done: make(chan struct{})}
	go m.run(path+"?watch=true&allowWatchBookmarks=true&"+selector, list.Metadata.ResourceVersion)
	t.Cleanup(func() { m.stop(nil) })
	return m
}

// run watches from the resource version rv until the memberOrder is stopped. When the API server ends a watch, as it
// does after a while, run watches again from the last resource version that it read, so that no event is missed. Any
// other end of the watch is a problem: the events after it would not be checked.
func (m *memberOrder) run(path, rv string) {
	defer close(m.done)
	for {
		m.mu.Lock()
		if m.stopped {
			m.mu.Unlock()
			return
		}
		cmd := kubectl("get", "--raw", path+"&resourceVersion="+url.QueryEscape(rv))
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		stdout, err := cmd.StdoutPipe()
		if err == nil {
			err = cmd.Start()
		}
		if err != nil {
			m.problems = append(m.problems, fmt.Sprintf("the watch of the EtcdNode objects did not start: %v", err))
			m.mu.Unlock()
			return
		}
		m.cmd = cmd
		m.mu.Unlock()

		failed := ""
		decoder := json.NewDecoder(stdout)
		for {
			var event struct {
				Type   string          `json:"type"`
				Object json.RawMessage `json:"object"`
			}
			if err := decoder.Decode(&event); err != nil {
				break
			}
			if event.Type == "ERROR" {
				// For example 410 Gone, when rv is too old to watch from.
				failed = string(event.Object)
				_ = cmd.Process.Kill()
				break
			}
			var object etcdNodeObject
			if err := json.Unmarshal(event.Object, &object); err != nil {
				failed = err.Error()
				_ = cmd.Process.Kill()
				break
			}
			rv = object.Metadata.ResourceVersion
			if event.Type == "BOOKMARK" {
				continue
			}
			m.mu.Lock()
			m.events++
			m.problems = append(m.problems, m.order.Apply(event.Type, object.node())...)
			m.mu.Unlock()
		}
		err = cmd.Wait()

		m.mu.Lock()
		switch {
		case m.stopped:
		case failed != "":
			m.problems = append(m.problems, "the watch of the EtcdNode objects failed: "+failed)
		case err != nil:
			m.problems = append(m.problems, fmt.Sprintf("the watch of the EtcdNode objects failed: %v: %s", err,
				strings.TrimSpace(stderr.String())))
		default:
			m.resumed++
			m.mu.Unlock()
			continue
		}
		m.mu.Unlock()
		return
	}
}

// stop waits until the watch has shown the members names, at most watchCatchUpTimeout, stops it, and returns what
// broke ETCD-025, together with any member of names that the watch did not show and any failure of the watch.
func (m *memberOrder) stop(names []string) []string {
	deadline := time.Now().Add(watchCatchUpTimeout)
	var missing []string
	for {
		m.mu.Lock()
		missing = nil
		for _, name := range names {
			if !m.order.Seen(name) {
				missing = append(missing, name)
			}
		}
		running := !m.stopped
		m.mu.Unlock()
		if len(missing) == 0 || !running || time.Now().After(deadline) {
			break
		}
		time.Sleep(time.Second)
	}

	m.mu.Lock()
	if !m.stopped {
		m.stopped = true
		if m.cmd != nil && m.cmd.Process != nil {
			_ = m.cmd.Process.Kill()
		}
	}
	m.mu.Unlock()
	<-m.done

	problems := append([]string(nil), m.problems...)
	for _, name := range missing {
		problems = append(problems, fmt.Sprintf("the watch of the EtcdNode objects did not show the member %s", name))
	}
	return problems
}
