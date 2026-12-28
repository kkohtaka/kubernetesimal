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

// Command conformance is the part of hack/conformance/run.sh that is worth a test: it turns the list of the smoke
// subset into the --focus of hydrophone, checks the list, summarizes the JUnit file of a run, keeps the results from
// being uploaded when they look like they hold a secret, and filters the console output of hydrophone down to its
// progress.
//
// Usage:
//
//	conformance focus [-list FILE]       print a regular expression that matches the tests of the list
//	conformance check-list [-list FILE]  check that the smoke subset can run the list with --parallel
//	conformance summary -junit FILE [-list FILE] [-mode MODE] [-version VERSION] -o FILE
//	                                     write the mode, the version, the counts, and the names of the failed tests
//	                                     as Markdown; fail when no test ran or, with -list, when the tests that ran
//	                                     are not exactly the tests of the list
//	conformance withhold -dir DIR -to DIR [-denylist FILE]
//	                                     check every file of DIR for private keys, credentials of a kubeconfig, and
//	                                     the lines of the denylist; on a match, move every file of DIR except a clean
//	                                     summary.md to the second DIR, and print the names and line numbers of the
//	                                     matches, never what matched
//	conformance progress                 copy from the input to the output only the progress and the result of a
//	                                     run; stop at the line that the runner Pod prints when hydrophone exits
//
// FILE of -list defaults to hack/conformance/smoke-tests. It runs from the root of the module.
package main

import (
	"bufio"
	"encoding/xml"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

const (
	// defaultList is the list of the smoke subset.
	defaultList = "hack/conformance/smoke-tests"
	// summaryFile is the name of the summary in the directory of the results, which may be uploaded even when the
	// other files are withheld.
	summaryFile = "summary.md"
	// itPrefix starts the name of a test in the JUnit file of the conformance image; the rest is the name of the test
	// as conformance.yaml has it.
	itPrefix = "[It] "
	// runnerDone starts the line that the runner Pod of run.sh prints once hydrophone has exited.
	runnerDone = "conformance-runner: hydrophone exited"
	// exitStreamEnded is the exit code of progress when its input ends before the line of the runner.
	exitStreamEnded = 3
)

// secretMarkers are the strings of a line that looks like a private key or a credential of a kubeconfig. They are
// the ones that hack/e2e/local.sh leaves out of the log of the operator.
var secretMarkers = []string{"PRIVATE KEY", "client-key-data", "client-certificate-data"}

func main() {
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

func run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, "usage: conformance focus|check-list|summary|withhold|progress ...")
		return 2
	}
	var err error
	switch command, rest := args[0], args[1:]; command {
	case "focus":
		err = runFocus(rest, stdout, stderr)
	case "check-list":
		err = runCheckList(rest, stdout, stderr)
	case "summary":
		err = runSummary(rest, stderr)
	case "withhold":
		err = runWithhold(rest, stdout, stderr)
	case "progress":
		err = runProgress(rest, stdin, stdout, stderr)
	default:
		err = usageError(fmt.Sprintf("unknown command %q", command))
	}
	var usage usageError
	var code exitCode
	switch {
	case err == nil:
		return 0
	case errors.Is(err, flag.ErrHelp), errors.As(err, &usage):
		if !errors.Is(err, flag.ErrHelp) {
			fmt.Fprintln(stderr, "conformance:", err)
		}
		return 2
	case errors.As(err, &code):
		return int(code)
	default:
		fmt.Fprintln(stderr, "conformance:", err)
		return 1
	}
}

// usageError is an error in how the command was called, as opposed to a check that failed.
type usageError string

func (e usageError) Error() string { return string(e) }

// exitCode is an exit code other than 1, with nothing to print.
type exitCode int

func (e exitCode) Error() string { return fmt.Sprintf("exit code %d", int(e)) }

func newFlags(name string, stderr io.Writer) *flag.FlagSet {
	flags := flag.NewFlagSet("conformance "+name, flag.ContinueOnError)
	flags.SetOutput(stderr)
	return flags
}

func parseFlags(flags *flag.FlagSet, args []string) error {
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return err
		}
		return usageError(err.Error())
	}
	if flags.NArg() > 0 {
		return usageError(fmt.Sprintf("%s takes no arguments, only flags", flags.Name()))
	}
	return nil
}

// listedTest is a test of a list, with the line of the list it is on.
type listedTest struct {
	Name string
	Line int
}

// readList reads a list of tests: one name a line, without the lines that are empty or start with #.
func readList(file string) ([]listedTest, error) {
	data, err := os.ReadFile(filepath.Clean(file))
	if err != nil {
		return nil, err
	}
	var tests []listedTest
	for i, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		tests = append(tests, listedTest{Name: line, Line: i + 1})
	}
	return tests, nil
}

func runFocus(args []string, stdout, stderr io.Writer) error {
	flags := newFlags("focus", stderr)
	list := flags.String("list", defaultList, "the list of tests")
	if err := parseFlags(flags, args); err != nil {
		return err
	}
	tests, err := readList(*list)
	if err != nil {
		return err
	}
	quoted := make([]string, 0, len(tests))
	for _, test := range tests {
		quoted = append(quoted, regexp.QuoteMeta(test.Name))
	}
	fmt.Fprintln(stdout, strings.Join(quoted, "|"))
	return nil
}

func runCheckList(args []string, stdout, stderr io.Writer) error {
	flags := newFlags("check-list", stderr)
	list := flags.String("list", defaultList, "the list of tests")
	if err := parseFlags(flags, args); err != nil {
		return err
	}
	tests, err := readList(*list)
	if err != nil {
		return err
	}
	if problems := checkList(tests); len(problems) > 0 {
		return fmt.Errorf("%s cannot be the smoke subset:\n  %s", *list, strings.Join(problems, "\n  "))
	}
	fmt.Fprintf(stdout, "%s lists %d tests.\n", *list, len(tests))
	return nil
}

// checkList returns what keeps a list from being run as the smoke subset: a test listed twice, a test that is not a
// conformance test, and a test that cannot run in parallel with the others or takes long.
func checkList(tests []listedTest) []string {
	if len(tests) == 0 {
		return []string{"it lists no test"}
	}
	var problems []string
	seen := map[string]int{}
	for _, test := range tests {
		if first, ok := seen[test.Name]; ok {
			problems = append(problems, fmt.Sprintf("line %d: %s is also on line %d", test.Line, test.Name, first))
			continue
		}
		seen[test.Name] = test.Line
		if !strings.Contains(test.Name, "[Conformance]") {
			problems = append(problems, fmt.Sprintf("line %d: %s is not a [Conformance] test", test.Line, test.Name))
		}
		for _, tag := range []string{"[Serial]", "[Slow]", "[Disruptive]"} {
			if strings.Contains(test.Name, tag) {
				problems = append(problems, fmt.Sprintf("line %d: %s is %s", test.Line, test.Name, tag))
			}
		}
	}
	return problems
}

// junitCase is a test case of a JUnit file of Ginkgo, as the conformance image writes it.
type junitCase struct {
	Name    string    `xml:"name,attr"`
	Status  string    `xml:"status,attr"`
	Failure *struct{} `xml:"failure"`
	Error   *struct{} `xml:"error"`
	Skipped *struct{} `xml:"skipped"`
}

// junitSuite is a test suite of a JUnit file; the root element is one, or a list of them.
type junitSuite struct {
	Suites []junitSuite `xml:"testsuite"`
	Cases  []junitCase  `xml:"testcase"`
}

func (s junitSuite) cases() []junitCase {
	cases := slices.Clone(s.Cases)
	for _, suite := range s.Suites {
		cases = append(cases, suite.cases()...)
	}
	return cases
}

// outcome is what a JUnit file says about the tests that ran.
type outcome struct {
	Passed []string
	Failed []string
}

func (o outcome) ran() []string { return append(slices.Clone(o.Passed), o.Failed...) }

// readJUnit reads the tests that ran from a JUnit file, by their names in conformance.yaml. The test cases that are
// not tests ("[SynchronizedBeforeSuite]", "[ReportAfterSuite] ...") and the tests that were skipped are left out.
func readJUnit(file string) (outcome, error) {
	data, err := os.ReadFile(filepath.Clean(file))
	if err != nil {
		return outcome{}, err
	}
	var root junitSuite
	if err := xml.Unmarshal(data, &root); err != nil {
		return outcome{}, fmt.Errorf("%s: %w", file, err)
	}
	var result outcome
	for _, c := range root.cases() {
		name, ok := strings.CutPrefix(c.Name, itPrefix)
		if !ok || c.Skipped != nil || c.Status == "skipped" || c.Status == "pending" {
			continue
		}
		if c.Failure != nil || c.Error != nil || (c.Status != "" && c.Status != "passed") {
			result.Failed = append(result.Failed, name)
		} else {
			result.Passed = append(result.Passed, name)
		}
	}
	return result, nil
}

func runSummary(args []string, stderr io.Writer) error {
	flags := newFlags("summary", stderr)
	junit := flags.String("junit", "", "the JUnit file of the run")
	list := flags.String("list", "", "the list of tests that the run must have run, exactly")
	mode := flags.String("mode", "", "the mode of the run, for the title: smoke or full")
	version := flags.String("version", "", "the version of Kubernetes under test")
	out := flags.String("o", "", "the Markdown file to write")
	if err := parseFlags(flags, args); err != nil {
		return err
	}
	if *junit == "" || *out == "" {
		return usageError("summary needs -junit and -o")
	}
	var listed []listedTest
	if *list != "" {
		var err error
		if listed, err = readList(*list); err != nil {
			return err
		}
	}

	var b strings.Builder
	b.WriteString("# Conformance tests")
	if *mode != "" {
		b.WriteString(": " + *mode)
	}
	b.WriteString("\n\n")
	result, readErr := readJUnit(*junit)
	if readErr != nil {
		b.WriteString("The run left no readable JUnit file: it did not finish.\n")
		if err := os.WriteFile(*out, []byte(b.String()), 0o600); err != nil {
			return err
		}
		return readErr
	}

	b.WriteString("| | |\n|---|---|\n")
	if *version != "" {
		fmt.Fprintf(&b, "| Kubernetes version | %s |\n", *version)
	}
	fmt.Fprintf(&b, "| Tests run | %d |\n| Passed | %d |\n| Failed | %d |\n\n", len(result.ran()),
		len(result.Passed), len(result.Failed))
	var problems []string
	switch {
	case len(result.ran()) == 0:
		b.WriteString("No test ran.\n")
		problems = append(problems, "no test ran")
	case len(result.Failed) == 0:
		b.WriteString("All the tests that ran passed.\n")
	default:
		writeNames(&b, "Failed tests", result.Failed)
	}
	if *list != "" {
		names := make([]string, 0, len(listed))
		for _, test := range listed {
			names = append(names, test.Name)
		}
		ran := result.ran()
		missing := difference(names, ran)
		extra := difference(ran, names)
		if len(missing) > 0 || len(extra) > 0 {
			writeNames(&b, "Tests of the list that did not run", missing)
			writeNames(&b, "Tests that ran but are not in the list", extra)
			problems = append(problems, "the tests that ran are not the tests of "+*list)
		}
	}
	if err := os.WriteFile(*out, []byte(b.String()), 0o600); err != nil {
		return err
	}
	if len(problems) > 0 {
		return errors.New(strings.Join(problems, "; "))
	}
	return nil
}

// writeNames writes a section of names of tests, unless there are none. Sections are separated by an empty line.
func writeNames(b *strings.Builder, title string, names []string) {
	if len(names) == 0 {
		return
	}
	if !strings.HasSuffix(b.String(), "\n\n") {
		b.WriteString("\n")
	}
	fmt.Fprintf(b, "## %s\n\n", title)
	for _, name := range names {
		fmt.Fprintf(b, "- `%s`\n", name)
	}
}

// difference returns the strings of a that are not in b, in the order of a.
func difference(a, b []string) []string {
	var out []string
	for _, s := range a {
		if !slices.Contains(b, s) {
			out = append(out, s)
		}
	}
	return out
}

func runWithhold(args []string, stdout, stderr io.Writer) error {
	flags := newFlags("withhold", stderr)
	dir := flags.String("dir", "", "the directory of the results")
	to := flags.String("to", "", "the directory to move the results to when a file matches")
	denylist := flags.String("denylist", "", "a file of strings, one a line, that the results must not contain")
	if err := parseFlags(flags, args); err != nil {
		return err
	}
	if *dir == "" || *to == "" {
		return usageError("withhold needs -dir and -to")
	}
	var denied []string
	if *denylist != "" {
		var err error
		if denied, err = readDenylist(*denylist); err != nil {
			return err
		}
	}
	matches, err := scan(*dir, denied)
	if err != nil {
		return err
	}
	if len(matches) == 0 {
		fmt.Fprintf(stdout, "No file of %s matches the checks for secrets.\n", *dir)
		return nil
	}
	summaryMatches := false
	for _, m := range matches {
		fmt.Fprintln(stdout, m)
		summaryMatches = summaryMatches || m.File == summaryFile
	}
	if err := moveResults(*dir, *to, summaryMatches); err != nil {
		return err
	}
	if summaryMatches {
		return fmt.Errorf("matched the checks for secrets; the results are moved to %s", *to)
	}
	return fmt.Errorf("matched the checks for secrets; the results except %s are moved to %s", summaryFile, *to)
}

// readDenylist reads the strings of a denylist, one a line. A line is taken as it is, without the end of the line;
// a line of nothing but spaces would match everything and is left out.
func readDenylist(file string) ([]string, error) {
	data, err := os.ReadFile(filepath.Clean(file))
	if err != nil {
		return nil, err
	}
	var denied []string
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSuffix(line, "\r")
		if strings.TrimSpace(line) == "" {
			denied = append(denied, "")
			continue
		}
		denied = append(denied, line)
	}
	return denied, nil
}

// match is a line of a file of the results that matched a check. It names the check, never the text of the line.
type match struct {
	File string
	Line int
	// Denied is the line of the denylist that matched, or 0 for a private key or a credential.
	Denied int
}

func (m match) String() string {
	if m.Denied == 0 {
		return fmt.Sprintf("%s:%d: looks like a private key or a credential of a kubeconfig", m.File, m.Line)
	}
	return fmt.Sprintf("%s:%d: matches line %d of the denylist", m.File, m.Line, m.Denied)
}

// scan checks every regular file under dir, in the order of their paths. Each line matches at most once.
func scan(dir string, denied []string) ([]match, error) {
	var matches []match
	err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || !entry.Type().IsRegular() {
			return err
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		found, err := scanFile(path, filepath.ToSlash(rel), denied)
		matches = append(matches, found...)
		return err
	})
	return matches, err
}

func scanFile(path, name string, denied []string) ([]match, error) {
	f, err := os.Open(filepath.Clean(path))
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	var matches []match
	reader := bufio.NewReader(f)
	for number := 1; ; number++ {
		line, err := reader.ReadString('\n')
		if line != "" {
			if m, ok := checkLine(line, denied); ok {
				m.File, m.Line = name, number
				matches = append(matches, m)
			}
		}
		if errors.Is(err, io.EOF) {
			return matches, nil
		}
		if err != nil {
			return matches, err
		}
	}
}

func checkLine(line string, denied []string) (match, bool) {
	for _, marker := range secretMarkers {
		if strings.Contains(line, marker) {
			return match{}, true
		}
	}
	for i, s := range denied {
		if s != "" && strings.Contains(line, s) {
			return match{Denied: i + 1}, true
		}
	}
	return match{}, false
}

// moveResults moves every entry of dir to the directory to, except the summary when it is clean, and leaves a
// summary in dir that says why the results are missing.
func moveResults(dir, to string, summaryMatches bool) error {
	if err := os.MkdirAll(to, 0o750); err != nil {
		return err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	keepSummary := false
	for _, entry := range entries {
		if entry.Name() == summaryFile && !summaryMatches {
			keepSummary = true
			continue
		}
		if err := os.Rename(filepath.Join(dir, entry.Name()), filepath.Join(to, entry.Name())); err != nil {
			return err
		}
	}
	summary := filepath.Join(dir, summaryFile)
	if !keepSummary {
		return os.WriteFile(summary, []byte("# Conformance tests\n\nThe results are withheld: they matched the checks "+
			"for secrets.\n"), 0o600)
	}
	f, err := os.OpenFile(filepath.Clean(summary), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	_, err = fmt.Fprint(f, "\nThe other files of the results are withheld: they matched the checks for secrets.\n")
	return errors.Join(err, f.Close())
}

var (
	// ansi matches the escape sequences of colors in the output of Ginkgo.
	ansi = regexp.MustCompile(`\x1b\[[0-9;]*m`)
	// progressLine matches the lines of a run that progress copies: the progress of hydrophone, and the result of
	// Ginkgo.
	progressLine = regexp.MustCompile(`^(\[\d\d:\d\d:\d\d\] Progress: \d+/\d+ tests completed|Ran \d+ of \d+ Specs in |` +
		`(SUCCESS|FAIL)! -- )`)
	// hydrophoneResult matches the messages of hydrophone about the end of the run, inside a line of its log.
	hydrophoneResult = regexp.MustCompile(`Tests (finished after [0-9hms.]+\.|completed successfully\.|failed \(code \d+\)\.)`)
)

func runProgress(args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	flags := newFlags("progress", stderr)
	if err := parseFlags(flags, args); err != nil {
		return err
	}
	reader := bufio.NewReader(stdin)
	for {
		line, err := reader.ReadString('\n')
		line = strings.TrimSpace(ansi.ReplaceAllString(line, ""))
		switch {
		case strings.HasPrefix(line, runnerDone):
			fmt.Fprintln(stdout, line)
			return nil
		case progressLine.MatchString(line):
			fmt.Fprintln(stdout, line)
		case hydrophoneResult.MatchString(line):
			fmt.Fprintln(stdout, hydrophoneResult.FindString(line))
		}
		if err != nil {
			return exitCode(exitStreamEnded)
		}
	}
}
