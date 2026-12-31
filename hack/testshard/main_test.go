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
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakePackages are packages as listPackages returns them, with the test files in testdata/specs.
var fakePackages = []pkg{
	{Path: "m/big", Dir: "testdata/specs", TestFiles: []string{"big_test.go"}, Operator: true},
	{Path: "m/small", Dir: "testdata/specs", TestFiles: []string{"small_test.go"}, Operator: true},
	{Path: "m/webhooks", Dir: "testdata/specs", TestFiles: []string{"big_test.go"}},
	{Path: "m/unit", Dir: "testdata/specs", TestFiles: []string{"unit_test.go"}},
	{Path: "m/notests", Dir: "testdata/specs"},
	{Path: "m/broken", Dir: "testdata/specs", TestFiles: []string{"missing_test.go"}, Operator: true},
}

func useFakePackages(t *testing.T) {
	t.Helper()
	saved := lister
	lister = func() ([]pkg, error) { return fakePackages, nil }
	t.Cleanup(func() { lister = saved })
}

func runCommand(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := run(args, &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

func TestEstimate(t *testing.T) {
	// big_test.go calls It, Specify, and Entry five times in total, small_test.go once.
	assert.Equal(t, operatorStart+5*operatorSpec, estimate(fakePackages[0]))
	assert.Equal(t, operatorStart+operatorSpec, estimate(fakePackages[1]))
	assert.Equal(t, 1, estimate(fakePackages[2]), "tests that do not run the operator take about a second")
	assert.Equal(t, 1, estimate(fakePackages[3]))
	assert.Equal(t, 0, estimate(fakePackages[4]), "a package without tests runs nothing")
	assert.Equal(t, operatorStart, estimate(fakePackages[5]), "a file that does not parse counts no specs")
}

func TestDealPutsEveryPackageInExactlyOneShard(t *testing.T) {
	var packages []pkg
	for i := range 40 {
		packages = append(packages, pkg{Path: fmt.Sprintf("m/p%02d", i), Dir: "testdata/specs",
			TestFiles: []string{"big_test.go"}, Operator: i%3 == 0})
	}
	all := make([]string, 0, len(packages))
	for _, p := range packages {
		all = append(all, p.Path)
	}
	for shards := 1; shards <= 7; shards++ {
		dealt, loads := deal(packages, shards)
		require.Len(t, dealt, shards)
		require.Len(t, loads, shards)
		var lists []namedList
		for i, paths := range dealt {
			lists = append(lists, namedList{Name: fmt.Sprint(i + 1), Paths: paths})
		}
		assert.Empty(t, checkPartition(all, lists), "%d shards", shards)
		again, _ := deal(packages, shards)
		assert.Equal(t, dealt, again, "dealing is deterministic")
	}
}

func TestDealBalancesTheEstimates(t *testing.T) {
	dealt, loads := deal(fakePackages, 2)
	// The big package fills one shard, and everything else goes to the other.
	assert.Equal(t, [][]string{{"m/big"}, {"m/small", "m/broken", "m/unit", "m/webhooks", "m/notests"}}, dealt)
	assert.Equal(t, []int{operatorStart + 5*operatorSpec, 2*operatorStart + operatorSpec + 2}, loads)

	dealt, _ = deal(fakePackages, 8)
	assert.Equal(t, []string{"m/big"}, dealt[0])
	assert.Empty(t, dealt[7], "a shard may get no package when there are more shards than packages")
}

func TestCheckPartition(t *testing.T) {
	all := []string{"m/a", "m/b", "m/c"}
	assert.Empty(t, checkPartition(all, []namedList{{"1", []string{"m/a"}}, {"2", []string{"m/c", "m/b"}}}))
	assert.Equal(t, []string{
		"m/a is in more than one shard: 1, 2",
		"m/b is in no shard",
		"m/c is in more than one shard: 2, 2",
		"m/gone is in 1, but is not a package of the module",
	}, checkPartition(all, []namedList{{"1", []string{"m/a", "m/gone"}}, {"2", []string{"m/a", "m/c", "m/c"}}}))
}

func TestParseList(t *testing.T) {
	const sep = "|"
	out := strings.Join([]string{
		"m|||||",
		"m/a||/src/a|a_test.go|ax_test.go|x",
		"m/a [m/a.test]|m/a|/src/a|a_test.go||x",
		"m/a_test [m/a.test]|m/a|/src/a|||x",
		"m/a.test||/src/a|||m/a," + envtestPackage + ",m/controllers/etcd",
		"m/b||/src/b|b_test.go||",
		"m/b.test||/src/b|||m/b," + envtestPackage,
		"m/c||/src/c|c_test.go||",
		"m/c.test||/src/c|||m/b,m/controllers/etcd",
	}, "\n")
	packages, err := parseList(out, sep, "m")
	require.NoError(t, err)
	assert.Equal(t, []pkg{
		{Path: "m"},
		{Path: "m/a", Dir: "/src/a", TestFiles: []string{"a_test.go", "ax_test.go"}, Operator: true},
		{Path: "m/b", Dir: "/src/b", TestFiles: []string{"b_test.go"}},
		{Path: "m/c", Dir: "/src/c", TestFiles: []string{"c_test.go"}},
	}, packages)

	_, err = parseList("m|a", sep, "m")
	assert.ErrorContains(t, err, "unexpected line")
}

func TestListPackagesOfThisModule(t *testing.T) {
	t.Chdir("../..")
	packages, err := listPackages()
	require.NoError(t, err)
	byPath := map[string]pkg{}
	for _, p := range packages {
		byPath[p.Path] = p
	}
	require.Contains(t, byPath, "github.com/kkohtaka/kubernetesimal/hack/testshard")
	assert.False(t, byPath["github.com/kkohtaka/kubernetesimal/hack/testshard"].Operator)
	assert.Contains(t, byPath["github.com/kkohtaka/kubernetesimal/hack/testshard"].TestFiles, "main_test.go")
	assert.NotContains(t, byPath, "github.com/kkohtaka/kubernetesimal/test/e2e",
		"the end-to-end tests need the build tag e2e, and are not run by the test shards")

	// Every package of the module is in exactly one of the shards of CI.
	all := make([]string, 0, len(packages))
	for _, p := range packages {
		all = append(all, p.Path)
	}
	dealt, _ := deal(packages, 4)
	var lists []namedList
	for i, paths := range dealt {
		lists = append(lists, namedList{Name: fmt.Sprint(i + 1), Paths: paths})
	}
	assert.Empty(t, checkPartition(all, lists))
}

func TestPackagesCommand(t *testing.T) {
	useFakePackages(t)
	code, stdout, _ := runCommand(t, "packages", "-shards", "2", "-shard", "2")
	assert.Equal(t, 0, code)
	assert.Equal(t, "m/small\nm/broken\nm/unit\nm/webhooks\nm/notests\n", stdout)

	for _, args := range [][]string{
		{"packages", "-shards", "2", "-shard", "3"},
		{"packages", "-shards", "2"},
		{"packages", "-shard", "1", "-shards", "0"},
		{"packages", "-unknown"},
	} {
		code, _, stderr := runCommand(t, args...)
		assert.Equal(t, 2, code, "%v", args)
		assert.NotEmpty(t, stderr, "%v", args)
	}
}

func TestCheckPackagesCommand(t *testing.T) {
	useFakePackages(t)
	code, stdout, _ := runCommand(t, "check-packages", "-shards", "3")
	assert.Equal(t, 0, code)
	assert.Contains(t, stdout, "3 shards run each of the 6 packages exactly once.")
	assert.Contains(t, stdout, "shard 1: 1 packages")

	dir := t.TempDir()
	write := func(name, content string) string {
		path := filepath.Join(dir, name)
		require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
		return path
	}
	one := write("one", "m/big\nm/small\n\n")
	two := write("two", "m/webhooks\nm/unit\nm/notests\n")
	three := write("three", "m/broken\n")
	code, stdout, _ = runCommand(t, "check-packages", one, two, three)
	assert.Equal(t, 0, code)
	assert.Contains(t, stdout, "3 shards run each of the 6 packages exactly once.")

	// A shard that did not run, or a package in two shards.
	code, _, stderr := runCommand(t, "check-packages", one, two)
	assert.Equal(t, 1, code)
	assert.Contains(t, stderr, "m/broken is in no shard")
	twice := write("twice", "m/broken\nm/unit\n")
	code, _, stderr = runCommand(t, "check-packages", one, two, twice)
	assert.Equal(t, 1, code)
	assert.Contains(t, stderr, "m/unit is in more than one shard: "+two+", "+twice)

	code, _, _ = runCommand(t, "check-packages", filepath.Join(dir, "missing"))
	assert.Equal(t, 1, code)
	code, _, _ = runCommand(t, "check-packages", "-shards", "0")
	assert.Equal(t, 2, code)
}

func TestListerErrors(t *testing.T) {
	saved := lister
	lister = func() ([]pkg, error) { return nil, fmt.Errorf("no go") }
	t.Cleanup(func() { lister = saved })
	for _, args := range [][]string{{"packages", "-shard", "1"}, {"check-packages"}} {
		code, _, stderr := runCommand(t, args...)
		assert.Equal(t, 1, code)
		assert.Contains(t, stderr, "no go")
	}
}

func TestMergeCover(t *testing.T) {
	dir := t.TempDir()
	write := func(name, content string) string {
		path := filepath.Join(dir, name)
		require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
		return path
	}
	a := write("a.out", "mode: set\nm/x.go:1.1,2.2 1 0\nm/y.go:1.1,2.2 1 1\n")
	b := write("b.out", "mode: set\nm/x.go:1.1,2.2 1 1\n\n")
	empty := write("empty.out", "")
	out := filepath.Join(dir, "cover.out")

	code, _, _ := runCommand(t, "merge-cover", "-o", out, a, empty, b)
	require.Equal(t, 0, code)
	merged, err := os.ReadFile(filepath.Clean(out))
	require.NoError(t, err)
	assert.Equal(t, "mode: set\nm/x.go:1.1,2.2 1 0\nm/y.go:1.1,2.2 1 1\nm/x.go:1.1,2.2 1 1\n", string(merged))

	atomic := write("atomic.out", "mode: atomic\nm/x.go:1.1,2.2 1 3\n")
	code, _, stderr := runCommand(t, "merge-cover", "-o", out, a, atomic)
	assert.Equal(t, 1, code)
	assert.Contains(t, stderr, "has the mode atomic, and an earlier profile set")

	notProfile := write("not.out", "m/x.go:1.1,2.2 1 3\n")
	code, _, stderr = runCommand(t, "merge-cover", "-o", out, notProfile)
	assert.Equal(t, 1, code)
	assert.Contains(t, stderr, "is not a coverage profile")

	code, _, stderr = runCommand(t, "merge-cover", "-o", out, empty)
	assert.Equal(t, 1, code)
	assert.Contains(t, stderr, "none of the profiles has a mode line")

	code, _, _ = runCommand(t, "merge-cover", "-o", out, filepath.Join(dir, "missing.out"))
	assert.Equal(t, 1, code)
	code, _, _ = runCommand(t, "merge-cover", a)
	assert.Equal(t, 2, code)
}

const definition = `# A comment.
first TestInstall

one TestA
two TestB TestC
extra three TestD
last TestEnd
`

func writeDefinition(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "shards")
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
	return path
}

func TestParseGroups(t *testing.T) {
	g, err := parseGroups(strings.NewReader(definition), "shards")
	require.NoError(t, err)
	assert.Equal(t, []string{"one", "two"}, g.Shards)
	assert.Equal(t, []string{"three"}, g.Extras)
	assert.Equal(t, []string{"first", "one", "two", "three", "last"}, g.order())
	assert.Equal(t, []string{"TestB", "TestC"}, g.Tests["two"])
	assert.Equal(t, []string{"TestD"}, g.Tests["three"])

	_, err = parseGroups(strings.NewReader("Bad TestA\none TestA\none TestB\nempty\nextra\n"+
		"extra TestE\nextra first TestF\n"), "shards")
	require.Error(t, err)
	for _, want := range []string{
		`line 1: "Bad" is not a name of a group`,
		"line 3: the group one is defined twice",
		"line 4: the group empty has no tests",
		"line 5: the extra group has no name",
		`line 6: "TestE" is not a name of a group`,
		"line 7: the group first cannot be extra",
		"there is no group last",
	} {
		assert.ErrorContains(t, err, want)
	}
	_, err = parseGroups(strings.NewReader(extraKeyword+" "+extraKeyword+" TestA\n"), "shards")
	assert.ErrorContains(t, err, `"extra" is not a name of a group`)
	_, err = parseGroups(strings.NewReader("first TestA\nextra other TestC\nlast TestB\n"), "shards")
	assert.ErrorContains(t, err, "there is no shard")
}

func TestCheckGroups(t *testing.T) {
	g, err := parseGroups(strings.NewReader(definition), "shards")
	require.NoError(t, err)
	assert.Empty(t, g.check([]string{"TestA", "TestB", "TestC", "TestD", "TestEnd", "TestInstall"}))
	assert.Equal(t, []string{
		"TestNew is in no group: add it to the group of a shard",
		"the group two names TestC, which is not a test function",
		"the group three names TestD, which is not a test function",
	}, g.check([]string{"TestA", "TestB", "TestEnd", "TestInstall", "TestNew"}))

	g, err = parseGroups(strings.NewReader("first TestInstall\none TestA TestInstall\nlast TestEnd\n"), "shards")
	require.NoError(t, err)
	assert.Equal(t, []string{"TestInstall is in more than one group: first, one"},
		g.check([]string{"TestA", "TestEnd", "TestInstall"}))
}

func TestTestFunctions(t *testing.T) {
	tests, err := testFunctions("testdata/e2e")
	require.NoError(t, err)
	assert.Equal(t, []string{"Test", "TestEnd", "TestInstall", "TestOne", "TestTwo"}, tests)

	_, err = testFunctions("testdata/specs/none")
	assert.ErrorContains(t, err, "has no test files")
	_, err = testFunctions("testdata/broken")
	assert.Error(t, err)
}

func TestE2EGroupCommands(t *testing.T) {
	def := writeDefinition(t, definition)
	code, stdout, _ := runCommand(t, "e2e-groups", "-definition", def)
	assert.Equal(t, 0, code)
	assert.Equal(t, "first\none\ntwo\nthree\nlast\n", stdout)

	// An extra group is not a shard.
	code, stdout, _ = runCommand(t, "e2e-shards", "-definition", def)
	assert.Equal(t, 0, code)
	assert.Equal(t, "one\ntwo\n", stdout)

	code, stdout, _ = runCommand(t, "e2e-run", "-definition", def, "two")
	assert.Equal(t, 0, code)
	assert.Equal(t, "^(TestB|TestC)$\n", stdout)
	code, stdout, _ = runCommand(t, "e2e-run", "-definition", def, "three")
	assert.Equal(t, 0, code)
	assert.Equal(t, "^(TestD)$\n", stdout)

	// A group that does not exist never gives an empty pattern, which would run every test.
	code, stdout, stderr := runCommand(t, "e2e-run", "-definition", def, "four")
	assert.Equal(t, 2, code)
	assert.Empty(t, stdout)
	assert.Contains(t, stderr, `defines no group "four"; it has first, one, two, three, last`)

	code, _, _ = runCommand(t, "e2e-run", "-definition", def)
	assert.Equal(t, 2, code)
	code, _, _ = runCommand(t, "e2e-groups", "-definition", filepath.Join(t.TempDir(), "missing"))
	assert.Equal(t, 1, code)
	code, _, _ = runCommand(t, "e2e-groups", "-h")
	assert.Equal(t, 2, code)
}

func TestCheckE2ECommand(t *testing.T) {
	def := writeDefinition(t, "first TestInstall\none TestOne\ntwo TestTwo Test\nlast TestEnd\n")
	code, stdout, stderr := runCommand(t, "check-e2e", "-definition", def, "-dir", "testdata/e2e")
	assert.Equal(t, 0, code, stderr)
	assert.Contains(t, stdout, "Each of the 5 test functions of testdata/e2e is in exactly one group")

	// A new test function that no group names fails the check.
	forgotten := writeDefinition(t, "first TestInstall\none TestOne\ntwo TestTwo\nlast TestEnd\n")
	code, _, stderr = runCommand(t, "check-e2e", "-definition", forgotten, "-dir", "testdata/e2e")
	assert.Equal(t, 1, code)
	assert.Contains(t, stderr, "Test is in no group")

	ran := t.TempDir()
	log := func(shard string, tests ...string) {
		var b strings.Builder
		for _, test := range tests {
			fmt.Fprintf(&b, "=== RUN   %s\n=== RUN   %s/a_subtest\n--- PASS: %s (1.00s)\n", test, test, test)
		}
		require.NoError(t, os.WriteFile(filepath.Join(ran, shard+".log"), []byte(b.String()), 0o600))
	}
	log("one", "TestInstall", "TestOne", "TestEnd")
	code, _, stderr = runCommand(t, "check-e2e", "-definition", def, "-dir", "testdata/e2e", "-ran", ran)
	assert.Equal(t, 1, code)
	assert.Contains(t, stderr, "the shard two left no log")

	log("two", "TestInstall", "TestTwo", "TestOne")
	code, _, stderr = runCommand(t, "check-e2e", "-definition", def, "-dir", "testdata/e2e", "-ran", ran)
	assert.Equal(t, 1, code)
	assert.Contains(t, stderr, "the shard two did not run Test\n")
	assert.Contains(t, stderr, "the shard two did not run TestEnd")
	assert.Contains(t, stderr, "the shard two ran TestOne, which is not its test")

	log("two", "TestInstall", "TestTwo", "Test", "TestEnd")
	code, stdout, stderr = runCommand(t, "check-e2e", "-definition", def, "-dir", "testdata/e2e", "-ran", ran)
	assert.Equal(t, 0, code, stderr)
	assert.Contains(t, stdout, "Each of the 2 shards ran the groups first, its own, and last, and nothing else.")

	// An extra group leaves no log in CI, and none is asked for.
	extra := writeDefinition(t, "first TestInstall\none TestOne\ntwo TestTwo\nextra three Test\nlast TestEnd\n")
	log("two", "TestInstall", "TestTwo", "TestEnd")
	code, stdout, stderr = runCommand(t, "check-e2e", "-definition", extra, "-dir", "testdata/e2e", "-ran", ran)
	assert.Equal(t, 0, code, stderr)
	assert.Contains(t, stdout, "Each of the 5 test functions of testdata/e2e is in exactly one group")
	assert.Contains(t, stdout, "Each of the 2 shards ran the groups first, its own, and last, and nothing else.")

	code, _, _ = runCommand(t, "check-e2e", "-definition", def, "-dir", "testdata/specs/none")
	assert.Equal(t, 1, code)
	code, _, _ = runCommand(t, "check-e2e", "-definition", filepath.Join(t.TempDir(), "missing"))
	assert.Equal(t, 1, code)
	code, _, _ = runCommand(t, "check-e2e", "-unknown")
	assert.Equal(t, 2, code)
}

// TestTheEndToEndTestsOfThisRepositoryAreInGroups is the check that a new end-to-end test cannot be forgotten: it
// fails until hack/e2e/shards names it.
func TestTheEndToEndTestsOfThisRepositoryAreInGroups(t *testing.T) {
	t.Chdir("../..")
	code, stdout, stderr := runCommand(t, "check-e2e")
	assert.Equal(t, 0, code, stderr)
	assert.Contains(t, stdout, "is in exactly one group of hack/e2e/shards")
}

func TestUsage(t *testing.T) {
	code, _, stderr := runCommand(t)
	assert.Equal(t, 2, code)
	assert.Contains(t, stderr, "usage:")
	code, _, stderr = runCommand(t, "unknown")
	assert.Equal(t, 2, code)
	assert.Contains(t, stderr, `unknown command "unknown"`)
}
