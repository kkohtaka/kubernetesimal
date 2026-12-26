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

// Package setupscript runs the script with which the operator sets up an etcd member, and the one with which it
// replaces the certificates of a member, as the guest would, under a temporary directory instead of the root of a
// virtual machine. curl, systemctl, restorecon, blkid, mkfs.ext4, and mountpoint are replaced by stubs that record how they are called; everything else, such as install, tar, sha256sum,
// and base64, is the tool of the machine that runs the tests. The script takes the directory from
// KUBERNETESIMAL_SETUP_ROOT.
//
// It also reads the files that a script writes and the version it installs, without running it.
package setupscript

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
)

// File is a file that a script writes.
type File struct {
	// Mode is the mode that the script gives the file, such as "0600".
	Mode string
	// Content is what the file holds.
	Content []byte
}

// Script is what a setup script says.
type Script struct {
	// Version is the etcd version that it installs, Checksum the checksum that it checks the archive against, and URL
	// where it downloads the archive from.
	Version  string
	Checksum string
	URL      string
	// Files holds the files that it writes, by their paths in the guest.
	Files map[string]File
	// ExpectData is whether it prepares a data disk on which it expects the data of etcd, as for a member that comes
	// back (ETCD-174, ETCD-177).
	ExpectData bool
}

var (
	assignment = regexp.MustCompile(`^(version|checksum|url)='([^']*)'$`)
	putLine    = regexp.MustCompile(`^put ([0-7]{4}) (/\S+) <<'KUBERNETESIMAL_FILE'$`)
	expectData = regexp.MustCompile(`^expect_data=(true|false)$`)
)

// Parse reads what a setup script says.
func Parse(script []byte) (*Script, error) {
	s := &Script{Files: map[string]File{}}
	scanner := bufio.NewScanner(bytes.NewReader(script))
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for scanner.Scan() {
		line := scanner.Text()
		if m := assignment.FindStringSubmatch(line); m != nil {
			switch m[1] {
			case "version":
				s.Version = m[2]
			case "checksum":
				s.Checksum = m[2]
			case "url":
				s.URL = m[2]
			}
			continue
		}
		if m := expectData.FindStringSubmatch(line); m != nil {
			s.ExpectData = m[1] == "true"
			continue
		}
		m := putLine.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		var encoded strings.Builder
		for scanner.Scan() && scanner.Text() != "KUBERNETESIMAL_FILE" {
			encoded.WriteString(scanner.Text())
		}
		content, err := base64.StdEncoding.DecodeString(encoded.String())
		if err != nil {
			return nil, fmt.Errorf("the file %s of the script is not in base64: %w", m[2], err)
		}
		s.Files[m[2]] = File{Mode: m[1], Content: content}
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	if s.Version == "" {
		return nil, fmt.Errorf("the script names no etcd version")
	}
	return s, nil
}

// Rotation is what a script that replaces the certificates of a member says (ETCD-193).
type Rotation struct {
	// Files holds the files that it writes, by their names in /etc/etcd/pki of the guest.
	Files map[string]File
	// Order holds the names of the files in the order in which it writes them.
	Order []string
}

// rotationPutLine is how a script that replaces the certificates of a member starts a file: by its name in
// /etc/etcd/pki, and its mode.
var rotationPutLine = regexp.MustCompile(`^put ([a-z.]+) ([0-7]{4}) <<'KUBERNETESIMAL_FILE'$`)

// IsRotation reports whether a script is one that replaces the certificates of a member, rather than a setup script.
func IsRotation(script []byte) bool {
	for _, line := range strings.Split(string(script), "\n") {
		if rotationPutLine.MatchString(line) {
			return true
		}
	}
	return false
}

// ParseRotation reads what a script that replaces the certificates of a member says.
func ParseRotation(script []byte) (*Rotation, error) {
	r := &Rotation{Files: map[string]File{}}
	scanner := bufio.NewScanner(bytes.NewReader(script))
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for scanner.Scan() {
		m := rotationPutLine.FindStringSubmatch(scanner.Text())
		if m == nil {
			continue
		}
		var encoded strings.Builder
		for scanner.Scan() && scanner.Text() != "KUBERNETESIMAL_FILE" {
			encoded.WriteString(scanner.Text())
		}
		content, err := base64.StdEncoding.DecodeString(encoded.String())
		if err != nil {
			return nil, fmt.Errorf("the file %s of the script is not in base64: %w", m[1], err)
		}
		r.Files[m[1]] = File{Mode: m[2], Content: content}
		r.Order = append(r.Order, m[1])
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	if len(r.Files) == 0 {
		return nil, fmt.Errorf("the script writes no certificate")
	}
	return r, nil
}

// Guest is a temporary directory that stands for the root of a virtual machine, with stubs of the tools that would
// reach outside of it.
type Guest struct {
	// Root is the directory that stands for the root of the virtual machine.
	Root string
	// Tmp is the temporary directory of the script.
	Tmp string

	bin     string
	log     string
	archive string
	// fileSystem is the type of the file system that blkid finds on the data disk, and nothing for none.
	fileSystem string
	// unmounted makes mountpoint report that nothing is mounted.
	unmounted bool
}

// DataDiskPath is where the data disk of a member appears in the guest, by the serial number that the operator gives
// it.
const DataDiskPath = "/dev/disk/by-id/virtio-etcd-data"

// stub records its name and its arguments in the log, one call per line, the arguments separated by tabs.
const stub = `#!/usr/bin/env bash
{ printf '%s' "$(basename "$0")"; printf '\t%s' "$@"; printf '\n'; } >> "${SETUPSCRIPT_LOG}"
`

// curlStub records the call, and writes the archive that the test serves to the file of -o, or fails as curl -f does
// on an error of the server when the test serves none.
const curlStub = stub + `out=""
while [ $# -gt 0 ]; do
  case "$1" in
    -o) out="$2"; shift 2 ;;
    *) shift ;;
  esac
done
if [ -z "${SETUPSCRIPT_ARCHIVE}" ]; then
  echo "curl: (22) The requested URL returned error: 404" >&2
  exit 22
fi
cp "${SETUPSCRIPT_ARCHIVE}" "${out}"
`

// blkidStub records the call, and prints the type of the file system of the data disk as "blkid -o value -s TYPE"
// does, or exits with 2 as blkid does when it finds none.
const blkidStub = stub + `if [ -z "${SETUPSCRIPT_FILE_SYSTEM}" ]; then
  exit 2
fi
echo "${SETUPSCRIPT_FILE_SYSTEM}"
`

// mountpointStub records the call, and exits as "mountpoint -q" does: with 0 when something is mounted, and with 32
// when the test says that nothing is.
const mountpointStub = stub + `if [ -n "${SETUPSCRIPT_UNMOUNTED}" ]; then
  exit 32
fi
`

// NewGuest makes a guest under a directory, which the caller removes.
func NewGuest(dir string) (*Guest, error) {
	g := &Guest{
		Root: filepath.Join(dir, "root"),
		Tmp:  filepath.Join(dir, "tmp"),
		bin:  filepath.Join(dir, "bin"),
		log:  filepath.Join(dir, "calls.log"),
	}
	for _, d := range []string{g.Root, g.Tmp, g.bin} {
		if err := os.MkdirAll(d, 0o750); err != nil {
			return nil, err
		}
	}
	for name, content := range map[string]string{
		"curl":       curlStub,
		"systemctl":  stub,
		"restorecon": stub,
		"blkid":      blkidStub,
		"mkfs.ext4":  stub,
		"mountpoint": mountpointStub,
	} {
		//nolint:gosec // G306: the script runs the stub, so it must be executable; it is in a directory of the test.
		if err := os.WriteFile(filepath.Join(g.bin, name), []byte(content), 0o700); err != nil {
			return nil, err
		}
	}
	return g, nil
}

// InstallEtcd puts a binary at /usr/local/bin/etcd of the guest whose --version prints the first line
// "etcd Version: <version>", as etcd does.
func (g *Guest) InstallEtcd(version string) error {
	dir := filepath.Join(g.Root, "usr", "local", "bin")
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return err
	}
	//nolint:gosec // G306: the script runs the binary, so it must be executable; it is in a directory of the test.
	return os.WriteFile(filepath.Join(dir, "etcd"), fakeEtcd(version), 0o700)
}

func fakeEtcd(version string) []byte {
	return []byte(fmt.Sprintf("#!/usr/bin/env bash\nprintf 'etcd Version: %s\\nGit SHA: fake\\n'\n", version))
}

// AttachDataDisk makes the data disk appear in the guest at DataDiskPath, with a file system of the given type on it,
// or with none when the type is empty.
func (g *Guest) AttachDataDisk(fileSystem string) error {
	path := g.Path(DataDiskPath)
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return err
	}
	g.fileSystem = fileSystem
	return os.WriteFile(path, nil, 0o600)
}

// Unmount makes mountpoint report from now on that nothing is mounted.
func (g *Guest) Unmount() {
	g.unmounted = true
}

// Serve makes curl write the archive at a path, from now on.
func (g *Guest) Serve(archive string) {
	g.archive = archive
}

// Run runs a script as the operator does, as the standard input of bash, and returns what it printed. The error is
// the one of bash when the script fails.
func (g *Guest) Run(script []byte) (string, error) {
	cmd := exec.Command("bash", "-s")
	cmd.Stdin = bytes.NewReader(script)
	cmd.Env = append(os.Environ(),
		"PATH="+g.bin+string(os.PathListSeparator)+os.Getenv("PATH"),
		"KUBERNETESIMAL_SETUP_ROOT="+g.Root,
		"TMPDIR="+g.Tmp,
		"SETUPSCRIPT_LOG="+g.log,
		"SETUPSCRIPT_ARCHIVE="+g.archive,
		"SETUPSCRIPT_FILE_SYSTEM="+g.fileSystem,
		"SETUPSCRIPT_UNMOUNTED="+unmounted(g.unmounted),
	)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func unmounted(u bool) string {
	if u {
		return "yes"
	}
	return ""
}

// AllCalls returns every call of every stub, in order, each as the name of the stub followed by its arguments.
func (g *Guest) AllCalls() ([][]string, error) {
	data, err := os.ReadFile(g.log)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var calls [][]string
	for _, line := range strings.Split(strings.TrimSuffix(string(data), "\n"), "\n") {
		calls = append(calls, strings.Split(line, "\t"))
	}
	return calls, nil
}

// Calls returns the arguments of every call of a stub, in order.
func (g *Guest) Calls(tool string) ([][]string, error) {
	data, err := os.ReadFile(g.log)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var calls [][]string
	for _, line := range strings.Split(strings.TrimSuffix(string(data), "\n"), "\n") {
		fields := strings.Split(line, "\t")
		if fields[0] == tool {
			calls = append(calls, fields[1:])
		}
	}
	return calls, nil
}

// Path returns the path in the directory of the guest of a path in the guest.
func (g *Guest) Path(path string) string {
	return filepath.Join(g.Root, filepath.FromSlash(path))
}

// BuildArchive writes a release archive of etcd for linux on amd64 of a version into a directory, as the releases of
// etcd lay it out, with an etcd that reports the version and an etcdctl. It returns the path of the archive and its
// SHA-256 checksum.
func BuildArchive(dir, version string) (string, string, error) {
	prefix := "etcd-v" + version + "-linux-amd64"
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, content := range map[string][]byte{
		prefix + "/etcd":      fakeEtcd(version),
		prefix + "/etcdctl":   []byte("#!/usr/bin/env bash\necho etcdctl\n"),
		prefix + "/etcdutl":   []byte("#!/usr/bin/env bash\necho etcdutl\n"),
		prefix + "/README.md": []byte("etcd\n"),
	} {
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o755, Size: int64(len(content))}); err != nil {
			return "", "", err
		}
		if _, err := tw.Write(content); err != nil {
			return "", "", err
		}
	}
	if err := tw.Close(); err != nil {
		return "", "", err
	}
	if err := gz.Close(); err != nil {
		return "", "", err
	}
	path := filepath.Join(dir, prefix+".tar.gz")
	if err := os.WriteFile(path, buf.Bytes(), 0o600); err != nil {
		return "", "", err
	}
	sum := sha256.Sum256(buf.Bytes())
	return path, hex.EncodeToString(sum[:]), nil
}
