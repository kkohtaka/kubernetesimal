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

package main

import (
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	podsTest     = "[sig-node] Pods should be submitted and removed [Conformance] [NodeConformance]"
	emptyDirTest = "[sig-storage] EmptyDir volumes should support (root,0644,tmpfs) [LinuxOnly] [Conformance] [NodeConformance]"
	oidcTest     = "[sig-auth] ServiceAccounts ServiceAccountIssuerDiscovery should support OIDC discovery of service " +
		"account issuer [Conformance]"
	dnsTest = "[sig-network] DNS should provide DNS for ExternalName services [Conformance]"
)

func runCommand(t *testing.T, stdin string, args ...string) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := run(args, strings.NewReader(stdin), &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

func writeFile(t *testing.T, path, content string) string {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o750))
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
	return path
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Clean(path))
	require.NoError(t, err)
	return string(data)
}

func TestUsage(t *testing.T) {
	for _, args := range [][]string{
		nil,
		{"unknown"},
		{"focus", "-unknown"},
		{"focus", "extra"},
		{"check-list", "extra"},
		{"summary"},
		{"summary", "-junit", "testdata/junit-passed.xml"},
		{"withhold", "-dir", "x"},
		{"withhold", "-to", "x"},
		{"progress", "extra"},
	} {
		code, _, stderr := runCommand(t, "", args...)
		assert.Equal(t, 2, code, "%v", args)
		assert.NotEmpty(t, stderr, "%v", args)
	}
	code, _, _ := runCommand(t, "", "focus", "-h")
	assert.Equal(t, 2, code)
}

func TestFocusMatchesExactlyTheTestsOfTheList(t *testing.T) {
	code, stdout, stderr := runCommand(t, "", "focus", "-list", "testdata/list-two")
	require.Equal(t, 0, code, stderr)
	focus := strings.TrimSuffix(stdout, "\n")
	assert.NotContains(t, focus, "\n", "the expression is one line")
	re, err := regexp.Compile(focus)
	require.NoError(t, err)
	assert.True(t, re.MatchString(podsTest))
	assert.True(t, re.MatchString(emptyDirTest), "the parentheses and brackets of a name are matched literally")
	for _, other := range []string{
		"[sig-storage] EmptyDir volumes should support root,0644,tmpfs [LinuxOnly] [Conformance] [NodeConformance]",
		"[sig-node] Pods should be submitted and removed",
		oidcTest,
		"# A comment.",
	} {
		assert.False(t, re.MatchString(other), other)
	}

	code, _, stderr = runCommand(t, "", "focus", "-list", "testdata/missing")
	assert.Equal(t, 1, code)
	assert.Contains(t, stderr, "missing")
}

func TestFocusOfTheSmokeList(t *testing.T) {
	t.Chdir("../..")
	code, stdout, stderr := runCommand(t, "", "focus")
	require.Equal(t, 0, code, stderr)
	re, err := regexp.Compile(strings.TrimSpace(stdout))
	require.NoError(t, err)
	tests, err := readList(defaultList)
	require.NoError(t, err)
	for _, test := range tests {
		assert.True(t, re.MatchString(test.Name), test.Name)
	}
	assert.True(t, re.MatchString(oidcTest), "the test of OIDC discovery, which CP-036 makes pass, is in the list")
}

func TestCheckListOfTheSmokeList(t *testing.T) {
	t.Chdir("../..")
	code, stdout, stderr := runCommand(t, "", "check-list")
	require.Equal(t, 0, code, stderr)
	assert.Equal(t, "hack/conformance/smoke-tests lists 40 tests.\n", stdout)
}

func TestCheckListRejectsWhatTheSmokeSubsetCannotRun(t *testing.T) {
	code, _, stderr := runCommand(t, "", "check-list", "-list", "testdata/list-bad")
	assert.Equal(t, 1, code)
	for _, problem := range []string{
		"line 3: " + podsTest + " is also on line 2",
		"line 4: [sig-node] Pods should be submitted and removed is not a [Conformance] test",
		"line 5: [sig-apps] Daemon set [Serial] should run and stop simple daemon [Conformance] is [Serial]",
		"line 6: [sig-node] Something [Slow] [Conformance] is [Slow]",
		"line 7: [sig-node] Something else [Disruptive] [Conformance] is [Disruptive]",
	} {
		assert.Contains(t, stderr, problem)
	}
	assert.NotContains(t, stderr, "line 2:")

	code, _, stderr = runCommand(t, "", "check-list", "-list", "testdata/list-empty")
	assert.Equal(t, 1, code)
	assert.Contains(t, stderr, "lists no test")

	code, _, _ = runCommand(t, "", "check-list", "-list", "testdata/missing")
	assert.Equal(t, 1, code)
}

func TestSummaryOfARunThatPassed(t *testing.T) {
	out := filepath.Join(t.TempDir(), "summary.md")
	code, _, stderr := runCommand(t, "", "summary", "-junit", "testdata/junit-passed.xml", "-list",
		"testdata/list-two", "-mode", "smoke", "-version", "v1.37.0", "-o", out)
	require.Equal(t, 0, code, stderr)
	assert.Equal(t, `# Conformance tests: smoke

| | |
|---|---|
| Kubernetes version | v1.37.0 |
| Tests run | 2 |
| Passed | 2 |
| Failed | 0 |

All the tests that ran passed.
`, readFile(t, out))
}

func TestSummaryOfARunThatFailedNamesTheFailedTestsOnly(t *testing.T) {
	out := filepath.Join(t.TempDir(), "summary.md")
	code, _, stderr := runCommand(t, "", "summary", "-junit", "testdata/junit-failed.xml", "-mode", "full",
		"-o", out)
	require.Equal(t, 0, code, "failed tests are the exit code of hydrophone, not of the summary: %s", stderr)
	summary := readFile(t, out)
	assert.Equal(t, `# Conformance tests: full

| | |
|---|---|
| Tests run | 3 |
| Passed | 1 |
| Failed | 2 |

## Failed tests

- `+"`"+oidcTest+"`"+`
- `+"`"+dnsTest+"`"+`
`, summary)
	assert.NotContains(t, summary, "details", "the summary holds no message of a failure")
}

func TestSummaryFailsWhenTheTestsThatRanAreNotTheList(t *testing.T) {
	out := filepath.Join(t.TempDir(), "summary.md")
	code, _, stderr := runCommand(t, "", "summary", "-junit", "testdata/junit-failed.xml", "-list",
		"testdata/list-two", "-o", out)
	assert.Equal(t, 1, code)
	assert.Contains(t, stderr, "the tests that ran are not the tests of testdata/list-two")
	summary := readFile(t, out)
	assert.Contains(t, summary, "## Tests of the list that did not run\n\n- `"+emptyDirTest+"`\n")
	assert.Contains(t, summary, "## Tests that ran but are not in the list\n\n- `"+oidcTest+"`\n- `"+dnsTest+"`\n")
}

func TestSummaryFailsWhenNoTestRan(t *testing.T) {
	out := filepath.Join(t.TempDir(), "summary.md")
	code, _, stderr := runCommand(t, "", "summary", "-junit", "testdata/junit-none.xml", "-o", out)
	assert.Equal(t, 1, code)
	assert.Contains(t, stderr, "no test ran")
	assert.Contains(t, readFile(t, out), "No test ran.\n")
}

func TestSummaryWithoutAJUnitFileSaysThatTheRunDidNotFinish(t *testing.T) {
	for _, junit := range []string{"testdata/missing.xml", "testdata/junit-broken.xml"} {
		out := filepath.Join(t.TempDir(), "summary.md")
		code, _, stderr := runCommand(t, "", "summary", "-junit", junit, "-mode", "smoke", "-o", out)
		assert.Equal(t, 1, code, junit)
		assert.Contains(t, stderr, junit)
		assert.Equal(t, "# Conformance tests: smoke\n\nThe run left no readable JUnit file: it did not finish.\n",
			readFile(t, out), junit)
	}

	out := filepath.Join(t.TempDir(), "summary.md")
	code, _, _ := runCommand(t, "", "summary", "-junit", "testdata/junit-passed.xml", "-list", "testdata/missing",
		"-o", out)
	assert.Equal(t, 1, code)

	code, _, _ = runCommand(t, "", "summary", "-junit", "testdata/junit-passed.xml", "-o",
		filepath.Join(t.TempDir(), "missing", "summary.md"))
	assert.Equal(t, 1, code)
}

// results writes the files of a run into a new directory, and returns it.
func results(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "conformance-results")
	for name, content := range files {
		writeFile(t, filepath.Join(dir, name), content)
	}
	return dir
}

func TestWithholdKeepsCleanResults(t *testing.T) {
	dir := results(t, map[string]string{
		"summary.md":            "# Conformance tests\n",
		"e2e.log":               "line one\nline two\n",
		"diagnostics/nodes.txt": "node-1 Ready\n",
	})
	denylist := writeFile(t, filepath.Join(t.TempDir(), "denylist"), "\n   \nsecret.example\n")
	withheld := dir + ".withheld"
	code, stdout, stderr := runCommand(t, "", "withhold", "-dir", dir, "-to", withheld, "-denylist", denylist)
	require.Equal(t, 0, code, stderr)
	assert.Equal(t, "No file of "+dir+" matches the checks for secrets.\n", stdout)
	assert.NoDirExists(t, withheld)
	assert.Equal(t, "line one\nline two\n", readFile(t, filepath.Join(dir, "e2e.log")))
	assert.FileExists(t, filepath.Join(dir, "diagnostics", "nodes.txt"))
}

func TestWithholdMovesTheResultsAwayWhenAFileMatches(t *testing.T) {
	const (
		leaked   = "search lan.secret.example"
		keyLine  = "a line that names a PRIVATE KEY"
		keyData  = "    client-key-data: c2VjcmV0"
		certData = "    client-certificate-data: c2VjcmV0"
	)
	dir := results(t, map[string]string{
		"summary.md":                  "# Conformance tests\n",
		"e2e.log":                     "line one\n" + leaked + "\nline three\n" + keyLine + "\n",
		"junit_01.xml":                "<testsuites/>",
		"diagnostics/kubelet.log":     "a\nb\n" + keyData + "\n",
		"diagnostics/kubeconfig.yaml": certData,
	})
	denylist := writeFile(t, filepath.Join(t.TempDir(), "denylist"), "# a comment is a string, too\r\nlan.secret.example\n")
	withheld := dir + ".withheld"
	code, stdout, stderr := runCommand(t, "", "withhold", "-dir", dir, "-to", withheld, "-denylist", denylist)
	assert.Equal(t, 1, code)
	assert.Equal(t, "matched the checks for secrets; the results except summary.md are moved to "+withheld+"\n",
		strings.TrimPrefix(stderr, "conformance: "))
	assert.Equal(t, strings.Join([]string{
		"diagnostics/kubeconfig.yaml:1: looks like a private key or a credential of a kubeconfig",
		"diagnostics/kubelet.log:3: looks like a private key or a credential of a kubeconfig",
		"e2e.log:2: matches line 2 of the denylist",
		"e2e.log:4: looks like a private key or a credential of a kubeconfig",
		"",
	}, "\n"), stdout)
	for _, secret := range []string{leaked, "lan.secret.example", keyLine, keyData, certData, "c2VjcmV0"} {
		assert.NotContains(t, stdout+stderr, secret, "what matched is never written out")
	}

	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	require.Len(t, entries, 1)
	assert.Equal(t, "# Conformance tests\n\nThe other files of the results are withheld: they matched the checks "+
		"for secrets.\n", readFile(t, filepath.Join(dir, "summary.md")))
	assert.Equal(t, "line one\n"+leaked+"\nline three\n"+keyLine+"\n", readFile(t, filepath.Join(withheld, "e2e.log")))
	assert.FileExists(t, filepath.Join(withheld, "junit_01.xml"), "a clean file is withheld with the others")
	assert.FileExists(t, filepath.Join(withheld, "diagnostics", "kubelet.log"))
}

func TestWithholdAlsoWithholdsASummaryThatMatches(t *testing.T) {
	dir := results(t, map[string]string{
		"summary.md": "# Conformance tests\n\n- `secret.example`\n",
		"e2e.log":    "clean\n",
	})
	denylist := writeFile(t, filepath.Join(t.TempDir(), "denylist"), "secret.example\n")
	withheld := dir + ".withheld"
	code, stdout, _ := runCommand(t, "", "withhold", "-dir", dir, "-to", withheld, "-denylist", denylist)
	assert.Equal(t, 1, code)
	assert.Equal(t, "summary.md:3: matches line 1 of the denylist\n", stdout)
	assert.Equal(t, "# Conformance tests\n\nThe results are withheld: they matched the checks for secrets.\n",
		readFile(t, filepath.Join(dir, "summary.md")))
	assert.Equal(t, "# Conformance tests\n\n- `secret.example`\n", readFile(t, filepath.Join(withheld, "summary.md")))
	assert.FileExists(t, filepath.Join(withheld, "e2e.log"))
}

func TestWithholdWithoutADenylistChecksForSecrets(t *testing.T) {
	dir := results(t, map[string]string{"e2e.log": "the start of an EC PRIVATE KEY\n"})
	withheld := dir + ".withheld"
	code, stdout, _ := runCommand(t, "", "withhold", "-dir", dir, "-to", withheld)
	assert.Equal(t, 1, code)
	assert.Equal(t, "e2e.log:1: looks like a private key or a credential of a kubeconfig\n", stdout)
	assert.FileExists(t, filepath.Join(withheld, "e2e.log"))
	assert.Equal(t, "# Conformance tests\n\nThe results are withheld: they matched the checks for secrets.\n",
		readFile(t, filepath.Join(dir, "summary.md")), "a summary says why the results are missing")
}

func TestWithholdFailsOnWhatItCannotRead(t *testing.T) {
	dir := results(t, map[string]string{"e2e.log": "clean\n"})
	code, _, _ := runCommand(t, "", "withhold", "-dir", dir, "-to", dir+".withheld", "-denylist",
		filepath.Join(t.TempDir(), "missing"))
	assert.Equal(t, 1, code)

	code, _, _ = runCommand(t, "", "withhold", "-dir", filepath.Join(t.TempDir(), "missing"), "-to", dir+".withheld")
	assert.Equal(t, 1, code)

	dir = results(t, map[string]string{"e2e.log": "a PRIVATE KEY\n"})
	existing := writeFile(t, filepath.Join(t.TempDir(), "withheld"), "a file, not a directory")
	code, _, _ = runCommand(t, "", "withhold", "-dir", dir, "-to", existing)
	assert.Equal(t, 1, code)
}

func TestProgressPassesOnlyTheProgressAndTheResult(t *testing.T) {
	input := strings.Join([]string{
		"I1228 00:00:00.000000 1 log.go] the API endpoint and other details",
		"Will run 38 of 7200 specs",
		"[00:00:30] Progress: 0/38 tests completed (0.0%)",
		"• [FAILED] [20.000 seconds] a failure, with its message",
		"\x1b[1m[00:01:00] Progress: 20/38 tests completed (52.6%)\x1b[0m",
		"  a line that names a PRIVATE KEY",
		"Ran 38 of 7200 Specs in 254.700 seconds",
		"\x1b[1m\x1b[38;5;9mFAIL!\x1b[0m -- 37 Passed | 1 Failed | 0 Pending | 7162 Skipped",
		"SUCCESS! -- 38 Passed | 0 Failed | 0 Pending | 7162 Skipped",
		"time=\"2026-12-28T00:05:00Z\" level=info msg=\"Tests finished after 4m15s.\"",
		"Tests completed successfully.",
		"Tests failed (code 1).",
		"conformance-runner: hydrophone exited with code 1",
		"[00:06:00] Progress: 38/38 tests completed (100.0%)",
	}, "\n") + "\n"
	code, stdout, _ := runCommand(t, input, "progress")
	assert.Equal(t, 0, code, "the line of the runner ends the stream")
	assert.Equal(t, strings.Join([]string{
		"[00:00:30] Progress: 0/38 tests completed (0.0%)",
		"[00:01:00] Progress: 20/38 tests completed (52.6%)",
		"Ran 38 of 7200 Specs in 254.700 seconds",
		"FAIL! -- 37 Passed | 1 Failed | 0 Pending | 7162 Skipped",
		"SUCCESS! -- 38 Passed | 0 Failed | 0 Pending | 7162 Skipped",
		"Tests finished after 4m15s.",
		"Tests completed successfully.",
		"Tests failed (code 1).",
		"conformance-runner: hydrophone exited with code 1",
		"",
	}, "\n"), stdout)
}

func TestProgressReportsAStreamThatEndedEarly(t *testing.T) {
	code, stdout, _ := runCommand(t, "[00:00:30] Progress: 1/38 tests completed (2.6%)\nother", "progress")
	assert.Equal(t, 3, code, "the stream ended before the runner did")
	assert.Equal(t, "[00:00:30] Progress: 1/38 tests completed (2.6%)\n", stdout)
}
