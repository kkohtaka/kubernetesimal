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

package etcdnode

import (
	"bytes"
	"context"
	"encoding/base64"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	kubevirtv1 "kubevirt.io/api/core/v1"
	"sigs.k8s.io/yaml"

	"github.com/kkohtaka/kubernetesimal/etcdrelease"
	"github.com/kkohtaka/kubernetesimal/test/setupscript"
)

// These tests run the setup script of a member with bash under a temporary root, with curl, systemctl, and restorecon
// replaced by stubs, as the plan's section "What reaches the guest" describes. The archive is a small one that the test
// builds, whose checksum the test pins in the script in place of the checksum of the real release.

// testVersion is the version of the archives of these tests. It has no pinned checksum, so a script for it can only
// come from a test.
const testVersion = "3.9.1"

// testMemberTLS returns certificates and keys that are told apart by their contents. They are not parsed.
func testMemberTLS() *memberTLS {
	return &memberTLS{
		caCertificate:     []byte("-----BEGIN CERTIFICATE-----\nca\n-----END CERTIFICATE-----\n"),
		serverCertificate: []byte("-----BEGIN CERTIFICATE-----\nserver\n-----END CERTIFICATE-----\n"),
		serverPrivateKey:  []byte("-----BEGIN RSA PRIVATE KEY-----\nserver key\n-----END RSA PRIVATE KEY-----\n"),
		peerCertificate:   []byte("-----BEGIN CERTIFICATE-----\npeer\n-----END CERTIFICATE-----\n"),
		peerPrivateKey:    []byte("-----BEGIN RSA PRIVATE KEY-----\npeer key\n-----END RSA PRIVATE KEY-----\n"),
		address:           "10.244.0.7",
	}
}

func testSetup(checksum string) *memberSetup {
	return &memberSetup{
		Name:                "etcd-abcde",
		Address:             "10.244.0.7",
		Version:             testVersion,
		Checksum:            checksum,
		InitialCluster:      "etcd-fghij=https://10.244.0.3:2380,etcd-abcde=https://10.244.0.7:2380",
		InitialClusterState: initialClusterStateExisting,
		InitialClusterToken: "etcd-uid",
		TLS:                 testMemberTLS(),
	}
}

// newGuest returns a guest that serves an archive of testVersion, and the checksum of that archive.
func newGuest(t *testing.T) (*setupscript.Guest, string) {
	t.Helper()
	dir := t.TempDir()
	guest, err := setupscript.NewGuest(dir)
	if err != nil {
		t.Fatal(err)
	}
	archive, checksum, err := setupscript.BuildArchive(dir, testVersion)
	if err != nil {
		t.Fatal(err)
	}
	guest.Serve(archive)
	return guest, checksum
}

func render(t *testing.T, setup *memberSetup) []byte {
	t.Helper()
	script, err := renderSetupScript(setup)
	if err != nil {
		t.Fatal(err)
	}
	return script
}

func run(t *testing.T, guest *setupscript.Guest, script []byte) {
	t.Helper()
	if out, err := guest.Run(script); err != nil {
		t.Fatalf("the script failed: %v\n%s", err, out)
	}
}

func calls(t *testing.T, guest *setupscript.Guest, tool string) [][]string {
	t.Helper()
	c, err := guest.Calls(tool)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// urlsOf returns the URLs that curl was called with: its arguments that start with https:// or http://.
func urlsOf(curlCalls [][]string) []string {
	var urls []string
	for _, call := range curlCalls {
		for _, arg := range call {
			if strings.HasPrefix(arg, "https://") || strings.HasPrefix(arg, "http://") {
				urls = append(urls, arg)
			}
		}
	}
	return urls
}

func versionOf(t *testing.T, guest *setupscript.Guest) string {
	t.Helper()
	// The binaries of the tests are scripts that print their version, which is read from them rather than run.
	content, err := os.ReadFile(guest.Path("/usr/local/bin/etcd"))
	if err != nil {
		return ""
	}
	found := fakeVersion.FindSubmatch(content)
	if found == nil {
		t.Fatalf("/usr/local/bin/etcd prints no version:\n%s", content)
	}
	return "etcd Version: " + string(found[1])
}

// fakeVersion finds the version that a binary of setupscript prints.
var fakeVersion = regexp.MustCompile(`etcd Version: ([0-9.]+)`)

func modeOf(t *testing.T, path string) os.FileMode {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return info.Mode().Perm()
}

func TestSetupScriptDownloadsEtcdWithAPinnedChecksum(t *testing.T) {
	t.Run("[ETCD-142][ETCD-144] without a binary, the archive of the version is downloaded, checked, and installed, "+
		"and nothing else is downloaded", func(t *testing.T) {
		guest, checksum := newGuest(t)
		run(t, guest, render(t, testSetup(checksum)))

		if got, want := urlsOf(calls(t, guest, "curl")), []string{etcdrelease.ArchiveURL(testVersion)}; !slices.Equal(got, want) {
			t.Errorf("curl downloaded %v, want %v", got, want)
		}
		if got := versionOf(t, guest); got != "etcd Version: "+testVersion {
			t.Errorf("/usr/local/bin/etcd reports %q", got)
		}
		for _, binary := range []string{"/usr/local/bin/etcd", "/usr/local/bin/etcdctl"} {
			if mode := modeOf(t, guest.Path(binary)); mode != 0o755 {
				t.Errorf("%s has the mode %o, want 755", binary, mode)
			}
		}
		if _, err := os.Stat(guest.Path("/usr/local/bin/etcdutl")); !os.IsNotExist(err) {
			t.Errorf("etcdutl was installed as well: %v", err)
		}
		entries, err := os.ReadDir(guest.Tmp)
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != 0 {
			t.Errorf("the script left %d entries in its temporary directory", len(entries))
		}
	})

	t.Run("[ETCD-142] an archive with another checksum is not installed, the script fails, and etcd is not started",
		func(t *testing.T) {
			guest, checksum := newGuest(t)
			other := strings.Repeat("0", len(checksum))
			if out, err := guest.Run(render(t, testSetup(other))); err == nil {
				t.Fatalf("the script succeeded with an archive of another checksum:\n%s", out)
			}
			if _, err := os.Stat(guest.Path("/usr/local/bin/etcd")); !os.IsNotExist(err) {
				t.Errorf("/usr/local/bin/etcd was installed: %v", err)
			}
			if _, err := os.Stat(guest.Path("/usr/local/bin/etcdctl")); !os.IsNotExist(err) {
				t.Errorf("/usr/local/bin/etcdctl was installed: %v", err)
			}
			if c := calls(t, guest, "systemctl"); len(c) != 0 {
				t.Errorf("systemctl was called: %v", c)
			}
		})

	t.Run("[ETCD-142] an archive that cannot be downloaded fails the script", func(t *testing.T) {
		guest, checksum := newGuest(t)
		guest.Serve("")
		if out, err := guest.Run(render(t, testSetup(checksum))); err == nil {
			t.Fatalf("the script succeeded without an archive:\n%s", out)
		}
		if c := calls(t, guest, "systemctl"); len(c) != 0 {
			t.Errorf("systemctl was called: %v", c)
		}
	})

}

func TestSetupScriptUsesTheBinaryOfTheVersion(t *testing.T) {
	t.Run("[ETCD-142] a binary that reports another version is replaced by the one of the archive", func(t *testing.T) {
		guest, checksum := newGuest(t)
		if err := guest.InstallEtcd("3.5.1"); err != nil {
			t.Fatal(err)
		}
		run(t, guest, render(t, testSetup(checksum)))
		if got := urlsOf(calls(t, guest, "curl")); len(got) != 1 {
			t.Errorf("curl downloaded %v, want the archive once", got)
		}
		if got := versionOf(t, guest); got != "etcd Version: "+testVersion {
			t.Errorf("/usr/local/bin/etcd reports %q", got)
		}
	})

	t.Run("[ETCD-143] a binary that reports the version is used as it is, and nothing is downloaded", func(t *testing.T) {
		guest, _ := newGuest(t)
		if err := guest.InstallEtcd(testVersion); err != nil {
			t.Fatal(err)
		}
		before, err := os.ReadFile(guest.Path("/usr/local/bin/etcd"))
		if err != nil {
			t.Fatal(err)
		}
		// The checksum does not match the binary, which is not checked.
		run(t, guest, render(t, testSetup(strings.Repeat("0", 64))))
		if c := calls(t, guest, "curl"); len(c) != 0 {
			t.Errorf("curl was called: %v", c)
		}
		after, err := os.ReadFile(guest.Path("/usr/local/bin/etcd"))
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(before, after) {
			t.Error("/usr/local/bin/etcd was replaced")
		}
	})

}

func TestSetupScriptDownloadsNothingElse(t *testing.T) {
	t.Run("[ETCD-144] the script downloads nothing but the archive, and has nothing of etcdadm", func(t *testing.T) {
		script := render(t, testSetup(strings.Repeat("0", 64)))
		if bytes.Contains(script, []byte("etcdadm")) {
			t.Error("the script mentions etcdadm")
		}
		parsed, err := setupscript.Parse(script)
		if err != nil {
			t.Fatal(err)
		}
		if parsed.URL != etcdrelease.ArchiveURL(testVersion) {
			t.Errorf("the script downloads %s", parsed.URL)
		}
	})

	t.Run("[ETCD-142] no script is rendered for a version without a pinned checksum", func(t *testing.T) {
		if _, err := renderSetupScript(testSetup("")); err == nil {
			t.Error("a script was rendered without a checksum")
		}
	})
}

func TestSetupScriptWritesTheFilesOfTheMember(t *testing.T) {
	guest, checksum := newGuest(t)
	// A data directory that exists with another mode, as on an image that has one.
	if err := os.MkdirAll(guest.Path("/var/lib/etcd"), 0o750); err != nil {
		t.Fatal(err)
	}
	setup := testSetup(checksum)
	run(t, guest, render(t, setup))

	t.Run("[ETCD-140] the certificates and the keys of the member are in /etc/etcd/pki, the keys readable only by "+
		"their owner", func(t *testing.T) {
		for path, want := range map[string]struct {
			content []byte
			mode    os.FileMode
		}{
			"/etc/etcd/pki/ca.crt":     {setup.TLS.caCertificate, 0o644},
			"/etc/etcd/pki/server.crt": {setup.TLS.serverCertificate, 0o644},
			"/etc/etcd/pki/server.key": {setup.TLS.serverPrivateKey, 0o600},
			"/etc/etcd/pki/peer.crt":   {setup.TLS.peerCertificate, 0o644},
			"/etc/etcd/pki/peer.key":   {setup.TLS.peerPrivateKey, 0o600},
		} {
			got, err := os.ReadFile(guest.Path(path))
			if err != nil {
				t.Errorf("%s: %v", path, err)
				continue
			}
			if !bytes.Equal(got, want.content) {
				t.Errorf("%s holds %q, want %q", path, got, want.content)
			}
			if mode := modeOf(t, guest.Path(path)); mode != want.mode {
				t.Errorf("%s has the mode %o, want %o", path, mode, want.mode)
			}
		}
	})

	t.Run("[ETCD-140] the data directory can be entered only by its owner", func(t *testing.T) {
		if mode := modeOf(t, guest.Path("/var/lib/etcd")); mode != 0o700 {
			t.Errorf("/var/lib/etcd has the mode %o, want 700", mode)
		}
	})

	t.Run("[ETCD-140] the configuration advertises the URLs of the address, under the name of the member, with the "+
		"files of the member", func(t *testing.T) {
		data, err := os.ReadFile(guest.Path("/etc/etcd/etcd.yaml"))
		if err != nil {
			t.Fatal(err)
		}
		var config map[string]any
		if err := yaml.Unmarshal(data, &config); err != nil {
			t.Fatal(err)
		}
		for key, want := range map[string]any{
			"name":                        "etcd-abcde",
			"data-dir":                    "/var/lib/etcd",
			"advertise-client-urls":       "https://10.244.0.7:2379",
			"initial-advertise-peer-urls": "https://10.244.0.7:2380",
			"initial-cluster":             setup.InitialCluster,
			"initial-cluster-state":       "existing",
			"initial-cluster-token":       "etcd-uid",
		} {
			if config[key] != want {
				t.Errorf("%s is %v, want %v", key, config[key], want)
			}
		}
		for _, section := range []string{"client-transport-security", "peer-transport-security"} {
			security, ok := config[section].(map[string]any)
			if !ok {
				t.Errorf("the configuration has no %s", section)
				continue
			}
			prefix := map[string]string{"client-transport-security": "server", "peer-transport-security": "peer"}[section]
			for key, want := range map[string]any{
				"cert-file":        "/etc/etcd/pki/" + prefix + ".crt",
				"key-file":         "/etc/etcd/pki/" + prefix + ".key",
				"trusted-ca-file":  "/etc/etcd/pki/ca.crt",
				"client-cert-auth": true,
			} {
				if security[key] != want {
					t.Errorf("%s.%s is %v, want %v", section, key, security[key], want)
				}
			}
		}
	})

	t.Run("[ETCD-141] etcd runs as the unit etcd.service, which is enabled and restarts etcd when it fails",
		func(t *testing.T) {
			unit, err := os.ReadFile(guest.Path("/etc/systemd/system/etcd.service"))
			if err != nil {
				t.Fatal(err)
			}
			for _, line := range []string{
				"Type=notify",
				"ExecStart=/usr/local/bin/etcd --config-file=/etc/etcd/etcd.yaml",
				"Restart=on-failure",
				"WantedBy=multi-user.target",
			} {
				if !containsLine(unit, line) {
					t.Errorf("the unit has no line %q:\n%s", line, unit)
				}
			}
			want := [][]string{{"daemon-reload"}, {"enable", "--now", "etcd.service"}}
			if got := calls(t, guest, "systemctl"); !equalCalls(got, want) {
				t.Errorf("systemctl was called with %v, want %v", got, want)
			}
		})

	t.Run("the files are labeled for SELinux where restorecon exists", func(t *testing.T) {
		if c := calls(t, guest, "restorecon"); len(c) != 1 {
			t.Errorf("restorecon was called %d times, want once", len(c))
		}
	})
}

func TestSetupScriptRunsAgainWithoutARestart(t *testing.T) {
	t.Run("[ETCD-145] running the script again downloads nothing and asks systemd for no restart", func(t *testing.T) {
		guest, checksum := newGuest(t)
		script := render(t, testSetup(checksum))
		run(t, guest, script)
		run(t, guest, script)

		if got := urlsOf(calls(t, guest, "curl")); len(got) != 1 {
			t.Errorf("curl downloaded %v, want the archive once over both runs", got)
		}
		for _, call := range calls(t, guest, "systemctl") {
			for _, arg := range call {
				if strings.Contains(arg, "restart") || arg == "stop" || arg == "reload" || arg == "kill" {
					t.Errorf("systemctl was called with %v", call)
				}
			}
		}
	})
}

func TestSetupScriptKeepsTheKeysOffTheCommandLine(t *testing.T) {
	t.Run("[ETCD-146] no line of the script outside of the files holds a private key, and no stub sees one",
		func(t *testing.T) {
			guest, checksum := newGuest(t)
			setup := testSetup(checksum)
			script := render(t, setup)
			run(t, guest, script)

			secrets := [][]byte{setup.TLS.serverPrivateKey, setup.TLS.peerPrivateKey}
			var forms [][]byte
			for _, secret := range secrets {
				forms = append(forms, secret, []byte(base64.StdEncoding.EncodeToString(secret)), []byte("PRIVATE KEY"))
			}
			inFile := false
			for _, line := range strings.Split(string(script), "\n") {
				switch {
				case strings.HasPrefix(line, "put ") && strings.HasSuffix(line, "<<'KUBERNETESIMAL_FILE'"):
					inFile = true
					continue
				case line == "KUBERNETESIMAL_FILE":
					inFile = false
					continue
				case inFile:
					continue
				}
				for _, form := range forms {
					if strings.Contains(line, string(form)) {
						t.Errorf("the line %q of the script holds a private key", line)
					}
				}
			}
			log, err := os.ReadFile(filepath.Join(filepath.Dir(guest.Root), "calls.log"))
			if err != nil {
				t.Fatal(err)
			}
			for _, form := range forms {
				if bytes.Contains(log, form) {
					t.Errorf("a tool was called with a private key")
				}
			}
		})
}

func TestProvisioningSetsUpNoMemberOfAVersionWithoutAPinnedChecksum(t *testing.T) {
	t.Run("[ETCD-142] nothing is run for a version without a pinned checksum, and the member is not set up",
		func(t *testing.T) {
			node, spec, status := removalNode()
			spec.AsFirstNode = true
			spec.Version = "3.4.20"
			objects := removalObjects(t)
			vmi := objects[6].(*kubevirtv1.VirtualMachineInstance)
			vmi.Status.Phase = kubevirtv1.Running
			c := removalClient(t, objects, "", "", false)
			runner := &stdinRunner{}

			err := provisionEtcdMember(context.Background(), c, c, runner, nil, node, spec, status, testMemberTLS())
			if err == nil || !strings.Contains(err.Error(), "3.4.20") {
				t.Errorf("got the error %v, want one that names the version", err)
			}
			if len(runner.stdins) != 0 {
				t.Errorf("ran %d commands, want none", len(runner.stdins))
			}
		})
}

// stdinRunner records the command and the standard input of every command that it is asked to run.
type stdinRunner struct {
	commands []string
	stdins   [][]byte
}

func (r *stdinRunner) Run(
	_ context.Context, _ string, _, _ []byte, _ string, _ int, command string, stdin io.Reader,
) error {
	var data []byte
	if stdin != nil {
		var err error
		if data, err = io.ReadAll(stdin); err != nil {
			return err
		}
	}
	r.commands = append(r.commands, command)
	r.stdins = append(r.stdins, data)
	return nil
}

func equalCalls(a, b [][]string) bool {
	return slices.EqualFunc(a, b, slices.Equal[[]string])
}

func containsLine(content []byte, line string) bool {
	for _, l := range strings.Split(string(content), "\n") {
		if strings.TrimSpace(l) == line {
			return true
		}
	}
	return false
}
