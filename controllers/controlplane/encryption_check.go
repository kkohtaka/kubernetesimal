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

package controlplane

import (
	"bytes"
	"context"
	"crypto/tls"
	"strings"
	"sync"
	"time"

	"k8s.io/apimachinery/pkg/types"

	"github.com/kkohtaka/kubernetesimal/etcdclient"
)

const (
	// checkPrefix is where the values of the workload cluster are in etcd.
	checkPrefix = "/registry/"
	// checkRate is how many bytes of values a check reads in a second at most (CP-220).
	checkRate = 4 << 20
	// checkPageBytes is the size that a check keeps its pages near (decision 130).
	checkPageBytes = 4 << 20
	// checkFirstPageKeys is how many keys the first page of a check asks for.
	checkFirstPageKeys = 10
	// checkRetryDelay is how long a check waits before it asks for a page that failed again.
	checkRetryDelay = 10 * time.Second
	// checkAgainDelay is how long after a check that did not pass the next one begins.
	checkAgainDelay = 10 * time.Minute
	// askAgainDelay is how long the answer of a replica that has not loaded the configuration of the Secret is used
	// before the replica is asked again (decision 133, "The Secret and the steps" of the plan).
	askAgainDelay = 15 * time.Second

	// plainValues is the name under which a check counts the values that are plain.
	plainValues = ""
	// otherValues is the name under which a check counts the values that another provider than secretbox wrote.
	otherValues = "k8s:enc:"
	// sealedValuePrefix is how a value begins that the API server wrote with a key of the secretbox provider, followed
	// by the name of the key and a colon.
	sealedValuePrefix = "k8s:enc:secretbox:v1:"
)

// notValues are the prefixes under /registry/ where the API server keeps what is no object and does not encrypt it:
// no value of the workload cluster is there.
var notValues = []string{"/registry/masterleases/", "/registry/peerserverleases/", "/registry/ranges/"}

// checkResult is what a check found: the number of values by what they were written with, under the name of the
// key, plainValues, or otherValues.
type checkResult struct {
	writeKey string
	values   map[string]int64
}

// stale returns the number of values that were not written with the write key.
func (r checkResult) stale() int64 {
	return r.staleAgainst(r.writeKey)
}

// staleAgainst returns the number of values that were not written with the key of the name writeKey.
func (r checkResult) staleAgainst(writeKey string) int64 {
	var stale int64
	for name, count := range r.values {
		if name != writeKey {
			stale += count
		}
	}
	return stale
}

// passed reports whether every value was written with the write key (CP-220).
func (r checkResult) passed() bool {
	return r.stale() == 0
}

// writtenWith returns what the value that begins with prefix was written with: the name of a key of the secretbox
// provider, otherValues for another provider, or plainValues.
func writtenWith(prefix []byte) string {
	if rest, ok := bytes.CutPrefix(prefix, []byte(sealedValuePrefix)); ok {
		if name, _, found := bytes.Cut(rest, []byte(":")); found {
			return string(name)
		}
		return otherValues
	}
	if bytes.HasPrefix(prefix, []byte(otherValues)) {
		return otherValues
	}
	return plainValues
}

// valuesReader reads a page of the values under a prefix from a key on, of at most limit keys.
type valuesReader func(ctx context.Context, prefix, from string, limit int64) (etcdclient.ValuesPage, error)

// sleeper pauses for a duration, and returns the error of the context when it is done first.
type sleeper func(ctx context.Context, d time.Duration) error

// sleep is the sleeper of the operator.
func sleep(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// runCheck reads every value of the workload cluster, one page at a time, and counts the values by what they were
// written with (CP-220). The first page asks for ten keys, and each next one for as many keys as keep it near 4 MiB
// at the size of the values of the page before. A page that is too large is asked for again with half the keys, and
// one that fails again after ten seconds. After each page it pauses for the time that its bytes are worth at 4 MiB a
// second. It keeps the counts and nothing of the values, and returns an error only when ctx is done.
func runCheck(ctx context.Context, read valuesReader, pause sleeper, writeKey string) (checkResult, error) {
	result := checkResult{writeKey: writeKey, values: map[string]int64{}}
	from, limit := "", int64(checkFirstPageKeys)
	for {
		page, err := read(ctx, checkPrefix, from, limit)
		if err != nil {
			if ctx.Err() != nil {
				return checkResult{}, ctx.Err()
			}
			if etcdclient.IsPageTooLarge(err) && limit > 1 {
				limit = max(1, limit/2)
				continue
			}
			if err := pause(ctx, checkRetryDelay); err != nil {
				return checkResult{}, err
			}
			continue
		}
		for _, value := range page.Values {
			if !isValue(value.Key) {
				continue
			}
			result.values[writtenWith(value.Prefix)]++
		}
		if page.Bytes > 0 {
			if err := pause(ctx, pageTime(page.Bytes)); err != nil {
				return checkResult{}, err
			}
		}
		if page.Next == "" {
			return result, nil
		}
		from = page.Next
		if n := int64(len(page.Values)); n > 0 && page.Bytes > 0 {
			limit = max(1, checkPageBytes/max(1, page.Bytes/n))
		}
	}
}

// pageTime returns the time that a page of a number of bytes is worth at checkRate, rounded up, so that a check never
// reads faster than that.
func pageTime(bytes int64) time.Duration {
	return time.Duration((bytes*int64(time.Second) + checkRate - 1) / checkRate)
}

// isValue reports whether a key of etcd holds a value of the workload cluster.
func isValue(key string) bool {
	for _, prefix := range notValues {
		if strings.HasPrefix(key, prefix) {
			return false
		}
	}
	return true
}

// reloadingReader returns a valuesReader that asks values for the pages with a TLS configuration, initial at first.
// After a page that failed, other than for being too large, it loads the configuration again for the next page, so
// that a check that is held up goes on with a certificate that was replaced meanwhile (CP-024). A configuration that
// cannot be loaded fails the page, and is loaded again for the next one.
func reloadingReader(
	values func(ctx context.Context, tlsConfig *tls.Config, prefix, from string, limit int64) (etcdclient.ValuesPage, error),
	load func(ctx context.Context) (*tls.Config, error),
	initial *tls.Config,
) valuesReader {
	tlsConfig, failed := initial, false
	return func(ctx context.Context, prefix, from string, limit int64) (etcdclient.ValuesPage, error) {
		if failed {
			loaded, err := load(ctx)
			if err != nil {
				return etcdclient.ValuesPage{}, err
			}
			tlsConfig, failed = loaded, false
		}
		page, err := values(ctx, tlsConfig, prefix, from, limit)
		failed = err != nil && !etcdclient.IsPageTooLarge(err)
		return page, err
	}
}

// checkOf is what a check was begun for: the ControlPlane object, the Etcd object that it named, and the hash of the
// configuration.
type checkOf struct {
	uid  types.UID
	etcd string
	hash string
}

// encryptionCheck is a check of the etcd cluster of a control plane that runs or has ended.
type encryptionCheck struct {
	checkOf
	// began is when it began, and ended when it ended.
	began, ended time.Time
	// done says that it has ended, with result.
	done   bool
	result checkResult
	// cancel stops it.
	cancel context.CancelFunc
}

// encryptionChecks runs at most one check at a time for each control plane, in the background, and remembers since
// when every replica of a control plane has reported a configuration. It is a Runnable of the manager, whose context
// stops the checks. Nothing of it outlives the process: after a restart, the operator checks again (CP-217).
type encryptionChecks struct {
	mu     sync.Mutex
	ctx    context.Context
	checks map[types.NamespacedName]*encryptionCheck
	// loaded is, for each control plane, the hash that every replica reported and since when, without a pass in
	// between in which one did not.
	loaded map[types.NamespacedName]loadedSince
	// waiting is, for each control plane, since when the configuration of a hash has waited for each replica, and
	// for which replicas the event EncryptionStalled was recorded (CP-243).
	waiting map[types.NamespacedName]*waitingReplicas
	// answers is, for each control plane, what its replicas answered about the configuration of a hash.
	answers map[types.NamespacedName]*replicaAnswers
}

// replicaAnswers is what the replicas of a control plane answered about the configuration of a hash, by the name and
// the address of their Pods. A replica that has loaded it keeps it until the Secret changes, because it loads only
// what the Secret holds, so it is not asked again: no request is made while every replica has loaded the
// configuration of the Secret. Another replica is asked again once its answer is askAgainDelay old.
type replicaAnswers struct {
	hash   string
	loaded map[string]bool
	asked  map[string]askedReplica
}

// askedReplica is what a replica that had not loaded the configuration answered, and when it was asked.
type askedReplica struct {
	at       time.Time
	hash     string
	answered bool
}

// answer returns what the replica of a Pod at an address has loaded for a control plane whose Secret holds the
// configuration of a hash, at now: from what it answered before while that holds, or from ask.
func (c *encryptionChecks) answer(
	key types.NamespacedName,
	hash, replica string,
	now time.Time,
	ask func() (string, bool),
) (string, bool) {
	c.mu.Lock()
	a := c.answers[key]
	if a == nil || a.hash != hash {
		a = &replicaAnswers{hash: hash, loaded: map[string]bool{}, asked: map[string]askedReplica{}}
		if c.answers == nil {
			c.answers = map[types.NamespacedName]*replicaAnswers{}
		}
		c.answers[key] = a
	}
	if a.loaded[replica] {
		c.mu.Unlock()
		return hash, true
	}
	if before, ok := a.asked[replica]; ok && now.Sub(before.at) < askAgainDelay {
		c.mu.Unlock()
		return before.hash, before.answered
	}
	c.mu.Unlock()

	loaded, answered := ask()

	c.mu.Lock()
	defer c.mu.Unlock()
	if c.answers[key] != a {
		return loaded, answered
	}
	if answered && loaded == hash {
		a.loaded[replica] = true
		delete(a.asked, replica)
	} else {
		a.asked[replica] = askedReplica{at: now, hash: loaded, answered: answered}
	}
	return loaded, answered
}

// keepAnswers forgets what the replicas of a control plane that are not in replicas answered.
func (c *encryptionChecks) keepAnswers(key types.NamespacedName, replicas map[string]bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	a := c.answers[key]
	if a == nil {
		return
	}
	for replica := range a.loaded {
		if !replicas[replica] {
			delete(a.loaded, replica)
		}
	}
	for replica := range a.asked {
		if !replicas[replica] {
			delete(a.asked, replica)
		}
	}
}

// waitingReplicas is since when the configuration of a hash has waited for each replica that has not loaded it.
type waitingReplicas struct {
	hash     string
	since    map[string]time.Time
	reported map[string]bool
}

// loadedSince is since when every replica of a control plane has reported a configuration.
type loadedSince struct {
	hash  string
	since time.Time
}

// Start keeps the checks running until ctx is done.
func (c *encryptionChecks) Start(ctx context.Context) error {
	c.mu.Lock()
	c.ctx = ctx
	c.mu.Unlock()
	<-ctx.Done()
	return nil
}

// context returns the context of the checks.
func (c *encryptionChecks) context() context.Context {
	if c.ctx == nil {
		return context.Background()
	}
	return c.ctx
}

// observeLoaded records whether every replica of a control plane reported the configuration of a hash at now, and
// returns since when they have, or the zero time when they have not.
func (c *encryptionChecks) observeLoaded(key types.NamespacedName, hash string, loaded bool, now time.Time) time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.loaded == nil {
		c.loaded = map[types.NamespacedName]loadedSince{}
	}
	if !loaded {
		delete(c.loaded, key)
		return time.Time{}
	}
	if current, ok := c.loaded[key]; ok && current.hash == hash {
		return current.since
	}
	c.loaded[key] = loadedSince{hash: hash, since: now}
	return now
}

// get returns a copy of the check of a control plane, or nil when there is none.
func (c *encryptionChecks) get(key types.NamespacedName) *encryptionCheck {
	c.mu.Lock()
	defer c.mu.Unlock()
	check, ok := c.checks[key]
	if !ok {
		return nil
	}
	copied := *check
	return &copied
}

// start begins a check of a control plane for what of says at now, unless one runs for the same: run reads etcd, and
// end tells the time at which it ended. A check that runs for another ControlPlane object of the same name, another
// Etcd object, or another configuration is stopped and replaced. It returns whether it began one.
func (c *encryptionChecks) start(
	key types.NamespacedName,
	of checkOf,
	now time.Time,
	run func(ctx context.Context) (checkResult, error),
	end func() time.Time,
) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if current, ok := c.checks[key]; ok && !current.done {
		if current.checkOf == of {
			return false
		}
		current.cancel()
	}
	if c.checks == nil {
		c.checks = map[types.NamespacedName]*encryptionCheck{}
	}
	ctx, cancel := context.WithCancel(c.context())
	check := &encryptionCheck{checkOf: of, began: now, cancel: cancel}
	c.checks[key] = check
	go func() {
		defer cancel()
		result, err := run(ctx)
		c.mu.Lock()
		defer c.mu.Unlock()
		if err != nil {
			// A check that cannot finish reports nothing, and the next pass begins another.
			if c.checks[key] == check {
				delete(c.checks, key)
			}
			return
		}
		check.result, check.done, check.ended = result, true, end()
	}()
	return true
}

// forget drops what is remembered of a control plane, once a check is no longer needed: when the form of the
// configuration needs none, and when the ControlPlane object is being deleted or is gone, so that nothing reads an
// etcd cluster that no ControlPlane object names (CP-246). A check that runs is stopped.
func (c *encryptionChecks) forget(key types.NamespacedName) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.forgetLocked(key)
}

// forgetOther forgets a control plane when its check was begun for another ControlPlane object of the same name or
// another Etcd object than the ones of uid and etcd.
func (c *encryptionChecks) forgetOther(key types.NamespacedName, uid types.UID, etcd string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if check, ok := c.checks[key]; ok && (check.uid != uid || check.etcd != etcd) {
		c.forgetLocked(key)
	}
}

// forgetLocked is forget with c.mu held.
func (c *encryptionChecks) forgetLocked(key types.NamespacedName) {
	if check, ok := c.checks[key]; ok {
		check.cancel()
		delete(c.checks, key)
	}
	delete(c.loaded, key)
	delete(c.waiting, key)
	delete(c.answers, key)
}

// stalled records that the configuration of a hash waits at now for the replicas of a control plane whose Pods are
// named, and returns those that it has waited for since stallDelay and that it has not returned before, in their
// order. A replica that no longer waits is forgotten, and another hash starts every wait again.
func (c *encryptionChecks) stalled(key types.NamespacedName, hash string, pods []string, now time.Time) []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(pods) == 0 {
		delete(c.waiting, key)
		return nil
	}
	if c.waiting == nil {
		c.waiting = map[types.NamespacedName]*waitingReplicas{}
	}
	w, ok := c.waiting[key]
	if !ok || w.hash != hash {
		w = &waitingReplicas{hash: hash, since: map[string]time.Time{}, reported: map[string]bool{}}
		c.waiting[key] = w
	}
	waitingNow := map[string]bool{}
	var stalled []string
	for _, pod := range pods {
		waitingNow[pod] = true
		since, ok := w.since[pod]
		if !ok {
			w.since[pod] = now
			continue
		}
		if !w.reported[pod] && now.Sub(since) >= stallDelay {
			w.reported[pod] = true
			stalled = append(stalled, pod)
		}
	}
	for pod := range w.since {
		if !waitingNow[pod] {
			delete(w.since, pod)
			delete(w.reported, pod)
		}
	}
	return stalled
}
