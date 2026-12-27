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
	"encoding/base64"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
)

const (
	// loginUser is the user that the operator creates in every member, ETCD-120.
	loginUser = "kubernetesimal"
	// loginPassword is the console password that createEtcd puts into the Secret of
	// spec.loginPasswordSecretKeySelector.
	loginPassword = "e2e-console-password"
)

// imageDefaultUsers are the default users of the boot images of hack/e2e, which cloud-init creates when a
// cloud-config does not list its users, by the value of E2E_BOOT_IMAGE that selects the boot image (see
// bootImageDockerfile): the reference image, Ubuntu 26.04, when it is empty, and the second image of
// hack/e2e/boot-image-<name>/Dockerfile otherwise.
// ETCD-122 says that the default user is not created.
var imageDefaultUsers = map[string]string{
	"":       "ubuntu",
	"fedora": "fedora",
}

// imageDefaultUser returns the default user of the boot image that E2E_BOOT_IMAGE selects.
func imageDefaultUser(t *testing.T) string {
	t.Helper()
	image := os.Getenv("E2E_BOOT_IMAGE")
	user, ok := imageDefaultUsers[image]
	if !ok {
		t.Fatalf("E2E_BOOT_IMAGE=%s names a boot image whose default user is not known: add it to imageDefaultUsers",
			image)
	}
	return user
}

// sshSession is what one SSH command printed on a member, and how it exited.
type sshSession struct {
	output string
	exit   string
}

// sshSecrets names the Secrets of the SSH keys of a group of virtual machines: the key pair that the operator logs in
// with, and the host key pair of each virtual machine by its name.
type sshSecrets struct {
	keyPair     string
	hostKeyPair func(machine string) string
}

// etcdSSHSecrets returns the Secrets of the SSH keys of the members of the Etcd object name: the key pair
// ssh-keypair-<name> of ETCD-012, and the host key pair ssh-host-keypair-<member> of ETCD-090.
func etcdSSHSecrets(name string) sshSecrets {
	return sshSecrets{
		keyPair:     "ssh-keypair-" + name,
		hostKeyPair: func(member string) string { return "ssh-host-keypair-" + member },
	}
}

// runOverSSH runs a shell script with bash on every member of the Etcd object name, over SSH as each of the users,
// with the private key of ETCD-012 in the Secret ssh-keypair-<name>. The client accepts only the host key of the
// member in its Secret ssh-host-keypair-<member> (ETCD-090), so that a session that runs shows the member itself. It
// returns what each session printed and how it exited, by member and user.
func runOverSSH(t *testing.T, name string, members []machine, users []string,
	script string) map[string]map[string]sshSession {
	t.Helper()
	return runOverSSHWith(t, etcdSSHSecrets(name), members, users, script)
}

// runOverSSHWith runs a shell script with bash on every virtual machine, over SSH as each of the users, with the
// private key of the key pair of secrets. The client accepts only the host key of each virtual machine in its host
// key pair of secrets, so that a session that runs shows that virtual machine itself. It returns what each session
// printed and how it exited, by virtual machine and user.
func runOverSSHWith(t *testing.T, secrets sshSecrets, members []machine, users []string,
	script string) map[string]map[string]sshSession {
	t.Helper()
	if len(members) == 0 {
		t.Fatal("no virtual machine exists, so logging in to one shows nothing")
	}
	keyPair := secrets.keyPair
	mounted := []string{keyPair}
	encoded := base64.StdEncoding.EncodeToString([]byte(script))

	// ssh refuses a private key that others can read, and the files of a mounted Secret can be read by everyone.
	var client strings.Builder
	fmt.Fprintf(&client, "install -m 0600 /secrets/%s/ssh-privatekey /tmp/id\n", keyPair)
	for _, m := range members {
		hostKeyPair := secrets.hostKeyPair(m.Name)
		mounted = append(mounted, hostKeyPair)
		fmt.Fprintf(&client, "printf '%%s %%s\\n' %s \"$(cat /secrets/%s/ssh-publickey)\" >>/tmp/known_hosts\n",
			m.Address, hostKeyPair)
	}
	for _, m := range members {
		for _, user := range users {
			label := m.Name + " " + user
			fmt.Fprintf(&client, "echo 'BEGIN %s'\n", label)
			fmt.Fprintf(&client, "echo %s | base64 -d | ssh -i /tmp/id -o BatchMode=yes -o IdentitiesOnly=yes "+
				"-o StrictHostKeyChecking=yes -o UserKnownHostsFile=/tmp/known_hosts -o ConnectTimeout=30 "+
				"%s@%s bash -s 2>&1\n", encoded, user, m.Address)
			fmt.Fprintf(&client, "echo \"END %s $?\"\n", label)
		}
	}
	out := runPod(t, sshClientImage, client.String(), mounted...)

	sessions := map[string]map[string]sshSession{}
	var (
		label   string
		current []string
	)
	for _, line := range strings.Split(out, "\n") {
		switch {
		case strings.HasPrefix(line, "BEGIN "):
			label = strings.TrimPrefix(line, "BEGIN ")
			current = nil
		case label != "" && strings.HasPrefix(line, "END "+label+" "):
			fields := strings.Fields(label)
			if sessions[fields[0]] == nil {
				sessions[fields[0]] = map[string]sshSession{}
			}
			sessions[fields[0]][fields[1]] = sshSession{
				output: strings.Join(current, "\n"),
				exit:   strings.TrimPrefix(line, "END "+label+" "),
			}
			label = ""
		case label != "":
			current = append(current, line)
		}
	}
	for _, m := range members {
		for _, user := range users {
			if _, ok := sessions[m.Name][user]; !ok {
				t.Fatalf("the client reported nothing for %s and the user %s", m.Name, user)
			}
		}
	}
	return sessions
}

// valueOf returns the value of the first line "<key>=<value>" of a session.
func (s sshSession) valueOf(key string) (string, bool) {
	for _, line := range strings.Split(s.output, "\n") {
		if value, ok := strings.CutPrefix(line, key+"="); ok {
			return value, true
		}
	}
	return "", false
}

// readPublicKey reads the public key in ssh-publickey of a Secret in etcdNamespace, a line of an authorized_keys
// file.
func readPublicKey(t *testing.T, secret string) ssh.PublicKey {
	t.Helper()
	raw := mustOutput(t, kubectl("-n", etcdNamespace, "get", "secret", secret,
		"-o", "jsonpath={.data.ssh-publickey}"))
	decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(raw))
	if err != nil {
		t.Fatalf("the Secret %s cannot be read: %v", secret, err)
	}
	key, _, _, _, err := ssh.ParseAuthorizedKey(decoded)
	if err != nil {
		t.Fatalf("ssh-publickey of the Secret %s is not an authorized_keys line: %v", secret, err)
	}
	return key
}

// loginUserScript returns the script that runs on a member as the login user, and prints what verifyLoginUser
// checks. defaultUser is the default user of the image.
func loginUserScript(defaultUser string) string {
	return `echo "WHOAMI=$(id -un)"
if sudo -n true; then echo "SUDO=ok"; else echo "SUDO=failed"; fi
echo "SUDO_USER=$(sudo -n id -un)"
echo "PASSWD=$(getent passwd ` + loginUser + `)"
if getent passwd ` + defaultUser + ` >/dev/null; then echo "DEFAULT_USER=exists"; else echo "DEFAULT_USER=none"; fi
getent passwd | awk -F: '$7 !~ /(nologin|false|sync|shutdown|halt)$/ {print "SHELL_USER=" $1}'
cat ~/.ssh/authorized_keys ~/.ssh/authorized_keys2 2>/dev/null | grep -v -e '^[[:space:]]*#' -e '^[[:space:]]*$' |
  sed 's/^/AUTHORIZED_KEY=/'
`
}

// otherUserScript runs on a member as a user other than the login user. It prints a marker only if it runs at all.
const otherUserScript = `echo "RAN_AS=$(id -un)"
`

// verifyLoginUser checks ETCD-120 and ETCD-122 on every member of the Etcd object name: as the login user, with the
// private key of ETCD-012, a command runs, sudo runs any command as root without asking for a password, the login
// shell is /bin/bash, and the authorized keys of the login user hold the public key of ETCD-012 and no other key. As
// root, as the default user of the boot image, and as every other user whose login shell can run a command, no
// command runs with that key, and the default user does not exist. A user whose shell is nologin or false cannot run
// a command over SSH with any key.
func verifyLoginUser(t *testing.T, name string, members []machine) {
	t.Helper()
	verifyLoginUserWith(t, etcdSSHSecrets(name), imageDefaultUser(t), true, members)
}

// verifyLoginUserWith is verifyLoginUser for every virtual machine of members, with the SSH keys of secrets and the
// default user of their image. It checks that the default user does not exist only when noDefaultUser is set.
func verifyLoginUserWith(t *testing.T, secrets sshSecrets, defaultUser string, noDefaultUser bool, members []machine) {
	t.Helper()
	want := readPublicKey(t, secrets.keyPair)
	login := runOverSSHWith(t, secrets, members, []string{loginUser}, loginUserScript(defaultUser))

	// Every user with a login shell on any virtual machine is tried, besides root and the default user of the image,
	// which cloud-init would have set up with the key.
	otherUsers := []string{"root", defaultUser}
	for _, m := range members {
		for _, line := range strings.Split(login[m.Name][loginUser].output, "\n") {
			user, ok := strings.CutPrefix(line, "SHELL_USER=")
			if ok && user != loginUser && !slices.Contains(otherUsers, user) {
				otherUsers = append(otherUsers, user)
			}
		}
	}
	t.Logf("trying the key of the Secret %s as the users %v", secrets.keyPair, otherUsers)
	others := runOverSSHWith(t, secrets, members, otherUsers, otherUserScript)

	for _, m := range members {
		s := login[m.Name][loginUser]
		if s.exit != "0" {
			t.Errorf("as %s on %s, the script exited with %s:\n%s", loginUser, m.Name, s.exit, s.output)
			continue
		}
		if who, _ := s.valueOf("WHOAMI"); who != loginUser {
			t.Errorf("on %s, the session of %s runs as %q", m.Name, loginUser, who)
		}
		if sudo, _ := s.valueOf("SUDO"); sudo != "ok" {
			t.Errorf("on %s, sudo -n true failed for %s:\n%s", m.Name, loginUser, s.output)
		}
		if root, _ := s.valueOf("SUDO_USER"); root != "root" {
			t.Errorf("on %s, sudo -n id -un printed %q for %s, want root", m.Name, root, loginUser)
		}
		passwd, _ := s.valueOf("PASSWD")
		fields := strings.Split(passwd, ":")
		if len(fields) != 7 || fields[0] != loginUser {
			t.Errorf("on %s, getent passwd %s printed %q", m.Name, loginUser, passwd)
		} else if fields[6] != "/bin/bash" {
			t.Errorf("on %s, the login shell of %s is %q, want /bin/bash", m.Name, loginUser, fields[6])
		}
		if def, _ := s.valueOf("DEFAULT_USER"); noDefaultUser && def != "none" {
			t.Errorf("on %s, the default user %s of the image exists (%q)", m.Name, defaultUser, def)
		}

		var keys []ssh.PublicKey
		for _, line := range strings.Split(s.output, "\n") {
			entry, ok := strings.CutPrefix(line, "AUTHORIZED_KEY=")
			if !ok {
				continue
			}
			key, _, _, _, err := ssh.ParseAuthorizedKey([]byte(entry))
			if err != nil {
				t.Errorf("on %s, the authorized keys of %s have a line that cannot be read: %q: %v",
					m.Name, loginUser, entry, err)
				continue
			}
			keys = append(keys, key)
		}
		if len(keys) != 1 {
			t.Errorf("on %s, the authorized keys of %s hold %d keys, want one", m.Name, loginUser, len(keys))
		} else if !bytes.Equal(keys[0].Marshal(), want.Marshal()) {
			t.Errorf("on %s, the authorized key of %s is %s, want %s of the Secret %s",
				m.Name, loginUser, ssh.FingerprintSHA256(keys[0]), ssh.FingerprintSHA256(want), secrets.keyPair)
		}

		for _, user := range otherUsers {
			o := others[m.Name][user]
			if ran, ok := o.valueOf("RAN_AS"); ok || o.exit == "0" {
				t.Errorf("on %s, a command ran over SSH as %s with the key of the Secret %s (as %q, exit "+
					"%s):\n%s", m.Name, user, secrets.keyPair, ran, o.exit, o.output)
			}
		}
	}
}

// consolePasswordScript runs on a member as the login user, and prints the entries of /etc/shadow, the user name and
// the password field of each, and whether the password field of the login user is what crypt makes of
// loginPassword with the salt of that field. It calls crypt of the C library, which knows the hashes that the image
// uses, from python3: every image that meets the contract has python3, since cloud-init runs on it, while perl is
// missing from some, such as Fedora Cloud. It also prints the day on which the account of the login user expires,
// empty for never, and the status of its password that passwd -S reports.
const consolePasswordScript = `sudo -n cat /etc/shadow | cut -d: -f1-3 | sed 's/^/SHADOW=/'
hash=$(sudo -n getent shadow ` + loginUser + ` | cut -d: -f2)
if [ -n "${hash}" ] && python3 -c '
import ctypes, ctypes.util, sys
for name in (ctypes.util.find_library("crypt"), "libcrypt.so.2", "libcrypt.so.1"):
    try:
        lib = ctypes.CDLL(name) if name else None
    except OSError:
        lib = None
    if lib is not None:
        break
else:
    sys.exit("no libcrypt was found")
lib.crypt.restype = ctypes.c_char_p
lib.crypt.argtypes = [ctypes.c_char_p, ctypes.c_char_p]
sys.exit(0 if lib.crypt(sys.argv[1].encode(), sys.argv[2].encode()) == sys.argv[2].encode() else 1)
' '` + loginPassword + `' "${hash}"; then
  echo "MATCHES=yes"
else
  echo "MATCHES=no"
fi
echo "ACCOUNT_EXPIRES=$(sudo -n getent shadow ` + loginUser + ` | cut -d: -f8)"
echo "PASSWD_STATUS=$(sudo -n passwd -S ` + loginUser + ` | cut -d' ' -f2)"
`

// shadowEntries returns the password field and the date of the last change of every entry "SHADOW=<user>:<password
// field>:<last change>" of a session, by user.
func shadowEntries(s sshSession) map[string][2]string {
	entries := map[string][2]string{}
	for _, line := range strings.Split(s.output, "\n") {
		entry, ok := strings.CutPrefix(line, "SHADOW=")
		if !ok {
			continue
		}
		fields := strings.SplitN(entry, ":", 3)
		for len(fields) < 3 {
			fields = append(fields, "")
		}
		entries[fields[0]] = [2]string{fields[1], fields[2]}
	}
	return entries
}

// locked reports whether a password field of /etc/shadow lets no password log in: it is not empty, and it starts
// with "!" or "*".
func locked(field string) bool {
	return field != "" && (strings.HasPrefix(field, "!") || strings.HasPrefix(field, "*"))
}

// verifyConsolePassword checks ETCD-023 on every member of the Etcd object name, which createEtcd created with the
// Secret of spec.loginPasswordSecretKeySelector: the entry of the login user in /etc/shadow is a hash of
// loginPassword, which logging in on the console checks, the password is neither locked nor has to be changed first,
// and the account does not expire. Logging in on the console itself is not tested, as the plan says.
func verifyConsolePassword(t *testing.T, name string, members []machine) {
	t.Helper()
	sessions := runOverSSH(t, name, members, []string{loginUser}, consolePasswordScript)
	for _, m := range members {
		s := sessions[m.Name][loginUser]
		if s.exit != "0" {
			t.Errorf("as %s on the member %s, the script exited with %s:\n%s", loginUser, m.Name, s.exit, s.output)
			continue
		}
		entry, ok := shadowEntries(s)[loginUser]
		if !ok {
			t.Errorf("on the member %s, /etc/shadow has no entry of %s", m.Name, loginUser)
			continue
		}
		if locked(entry[0]) || entry[0] == "" {
			t.Errorf("on the member %s, the password of %s is locked or empty", m.Name, loginUser)
		}
		if matches, _ := s.valueOf("MATCHES"); matches != "yes" {
			t.Errorf("on the member %s, the password of %s in /etc/shadow is not the one of the Secret %s-password",
				m.Name, loginUser, name)
		}
		// passwd -S reports P for a usable password, and L for a locked one or NP for none.
		if status, _ := s.valueOf("PASSWD_STATUS"); status != "P" {
			t.Errorf("on the member %s, passwd -S reports the password of %s as %q, want P", m.Name, loginUser, status)
		}
		if expires, _ := s.valueOf("ACCOUNT_EXPIRES"); expires != "" {
			t.Errorf("on the member %s, the account of %s expires on day %s", m.Name, loginUser, expires)
		}
		if entry[1] == "0" {
			t.Errorf("on the member %s, the password of %s has to be changed at the first login", m.Name, loginUser)
		}
	}
}

// verifyNoPassword checks ETCD-023 on every member of the Etcd object name, which has no
// spec.loginPasswordSecretKeySelector: no user of the member has a password, so every entry of /etc/shadow is locked.
func verifyNoPassword(t *testing.T, name string, members []machine) {
	t.Helper()
	sessions := runOverSSH(t, name, members, []string{loginUser}, consolePasswordScript)
	for _, m := range members {
		s := sessions[m.Name][loginUser]
		if s.exit != "0" {
			t.Errorf("as %s on the member %s, the script exited with %s:\n%s", loginUser, m.Name, s.exit, s.output)
			continue
		}
		entries := shadowEntries(s)
		if _, ok := entries[loginUser]; !ok {
			t.Errorf("on the member %s, /etc/shadow has no entry of %s", m.Name, loginUser)
		}
		for user, entry := range entries {
			if !locked(entry[0]) {
				t.Errorf("on the member %s, the user %s has a password, or an empty one, in /etc/shadow", m.Name, user)
			}
		}
	}
}
