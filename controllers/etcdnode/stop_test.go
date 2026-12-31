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

import (
	"bytes"
	"os"
	"testing"
)

// TestStopEtcdScript compares the script that stops etcd with the golden file testdata/stop-etcd.sh. The script arms a
// transient timer of systemd that starts etcd.service again 120 seconds later, before it stops the unit, so that an
// etcd that was stopped and not removed starts again by itself (ETCD-247), and it stops the unit etcd.service, which is
// the unit of etcd in members of both kinds (ETCD-244, ETCD-163).
func TestStopEtcdScript(t *testing.T) {
	t.Run("[ETCD-247] [ETCD-244] the script arms the timer before it stops etcd.service", func(t *testing.T) {
		want, err := os.ReadFile("testdata/stop-etcd.sh")
		if err != nil {
			t.Fatal(err)
		}
		got := StopEtcdScript()
		if !bytes.Equal(got, want) {
			t.Errorf("the script that stops etcd is\n%s\nwant\n%s", got, want)
		}
		timer := bytes.Index(got, []byte("systemd-run --unit=etcd-comeback --on-active=120 systemctl start etcd.service"))
		stop := bytes.Index(got, []byte("\nsystemctl stop etcd.service"))
		if timer < 0 || stop < 0 || timer > stop {
			t.Errorf("the script does not arm the timer before it stops etcd.service:\n%s", got)
		}
	})
}
