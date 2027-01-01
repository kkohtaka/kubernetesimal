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

package etcdnode

const (
	// quotaFollowsMemoryAbove is the memory above which the quota of etcd of a member follows its memory (ETCD-231).
	quotaFollowsMemoryAbove = int64(4) << 30
	// largestQuota is the largest quota of etcd that a member gets, 8 GiB, which etcd suggests as the largest for
	// normal environments.
	largestQuota = int64(8) << 30
)

// quotaFor returns the quota of etcd, in bytes, of a member with a memory in bytes, and whether the configuration of
// etcd sets it (ETCD-231). A member of more than 4Gi gets half of its memory, rounded down, and at most 8 GiB. A member
// of up to 4Gi gets none, so that it keeps etcd's default of 2 GiB and the configuration of a member from before the
// quota, byte for byte (ETCD-232).
func quotaFor(memory int64) (int64, bool) {
	if memory <= quotaFollowsMemoryAbove {
		return 0, false
	}
	return min(memory/2, largestQuota), true
}

// quotaBackendBytes returns the value of quota-backend-bytes in the configuration of etcd of a member with a memory in
// bytes, or zero when the configuration does not set it.
func quotaBackendBytes(memory int64) int64 {
	quota, set := quotaFor(memory)
	if !set {
		return 0
	}
	return quota
}
