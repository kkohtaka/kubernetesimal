/*
MIT License

Copyright (c) 2026 Kazumasa Kohtaka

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

package etcd

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/kkohtaka/kubernetesimal/etcdclient"
)

// memberDatabase is what the prober learned of the database of a counted member in one check: the name of the member,
// its memory in bytes, and its answer to the status request.
type memberDatabase struct {
	name   string
	memory int64
	status etcdclient.Status
}

// warningSize returns the warning size of a member of some memory, in bytes.
func warningSize(memory int64) int64 {
	return 0
}

// databaseReport returns the reason and the message of the condition DatabaseSizeWithinLimit from the answers of the
// counted members, the names of the members that the operator runs by their member IDs, and the stored condition, or
// false when no member is counted.
func databaseReport(
	counted []memberDatabase,
	runs map[uint64]string,
	stored *metav1.Condition,
) (string, string, bool) {
	return "", "", false
}

// databaseNames returns the names of the members that a message of the condition DatabaseSizeWithinLimit names.
func databaseNames(message string) []string {
	return nil
}

// notifiesDatabase reports whether a change of the condition DatabaseSizeWithinLimit records the event of ETCD-236.
func notifiesDatabase(old, current *metav1.Condition) bool {
	return false
}
