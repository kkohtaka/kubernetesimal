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

// Command testshard splits the tests into shards that CI runs side by side, and checks that the shards together run
// every test exactly once.
//
// The packages of the module are dealt to a number of shards. Nothing lists them: every package that "go list ./..."
// finds lands in exactly one shard, so a new package needs no edit anywhere. The dealing balances an estimate of how
// long each package takes, which it reads from the package itself (see estimate).
//
// The end-to-end tests are split into the groups of hack/e2e/shards. Every shard runs the group "first", then its
// own tests, then the group "last", each in a cluster of its own. An extra group is not a shard: CI does not run it
// on a pull request, and 'make e2e-local' runs it after the shards. A test function that no group names fails the
// check, so a new one cannot be forgotten.
//
// Usage:
//
//	testshard packages -shards N -shard I    print the packages of shard I, from 1 to N, one per line
//	testshard check-packages [-shards N] [FILE...]
//	                                         check that the lists of packages that the shards ran, in FILEs, name
//	                                         every package of the module exactly once; without FILEs, deal the
//	                                         packages to N shards and check that
//	testshard merge-cover -o OUT FILE...     merge the coverage profiles of the shards into one
//	testshard e2e-groups                     print the groups of end-to-end tests in the order that they run
//	testshard e2e-shards                     print the names of the shards of end-to-end tests, without the
//	                                         extra groups
//	testshard e2e-run GROUP                  print the pattern for "go test -run" that selects the tests of GROUP
//	testshard check-e2e [-ran DIR]           check that every test function of test/e2e is in exactly one group;
//	                                         with -ran, also that the log DIR/<shard>.log of each shard shows that
//	                                         it ran exactly the groups first, its own, and last
//
// It runs from the root of the module.
package main

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
)

const (
	// envtestPackage is linked by every test that starts an API server of its own.
	envtestPackage = "sigs.k8s.io/controller-runtime/pkg/envtest"
	// controllersDir is the directory of the controllers of the operator in the module.
	controllersDir = "controllers"

	// operatorStart and operatorSpec are the estimated seconds that a package of specs that run the operator takes
	// to start, and to run one spec. They only rank the packages against each other: such specs mostly wait for the
	// operator, and took 15 to 50 seconds each in CI.
	operatorStart = 60
	operatorSpec  = 30

	// The groups of end-to-end tests that frame every shard.
	firstGroup = "first"
	lastGroup  = "last"
	// extraKeyword begins the line of a group that is not a shard.
	extraKeyword = "extra"
)

// pkg is a package of the module, with what the estimate of its duration needs.
type pkg struct {
	Path string
	// Dir is the directory of the package, and TestFiles the names of its test files in it.
	Dir       string
	TestFiles []string
	// Operator reports whether the test binary of the package links envtest and the controllers of the operator,
	// which means that its tests run the operator against an API server.
	Operator bool
}

// lister returns the packages of the module. Tests replace it.
var lister = listPackages

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, "usage: testshard packages|check-packages|merge-cover|e2e-groups|e2e-shards|e2e-run|"+
			"check-e2e ...")
		return 2
	}
	var err error
	switch command, rest := args[0], args[1:]; command {
	case "packages":
		err = runPackages(rest, stdout, stderr)
	case "check-packages":
		err = runCheckPackages(rest, stdout, stderr)
	case "merge-cover":
		err = runMergeCover(rest, stderr)
	case "e2e-groups", "e2e-shards", "e2e-run":
		err = runE2EGroups(command, rest, stdout, stderr)
	case "check-e2e":
		err = runCheckE2E(rest, stdout, stderr)
	default:
		err = usageError(fmt.Sprintf("unknown command %q", command))
	}
	var usage usageError
	switch {
	case err == nil:
		return 0
	case errors.Is(err, flag.ErrHelp), errors.As(err, &usage):
		if !errors.Is(err, flag.ErrHelp) {
			fmt.Fprintln(stderr, "testshard:", err)
		}
		return 2
	default:
		fmt.Fprintln(stderr, "testshard:", err)
		return 1
	}
}

// usageError is an error in how testshard was called, as opposed to a check that failed.
type usageError string

func (e usageError) Error() string { return string(e) }

func newFlags(name string, stderr io.Writer) *flag.FlagSet {
	flags := flag.NewFlagSet("testshard "+name, flag.ContinueOnError)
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
	return nil
}

func runPackages(args []string, stdout, stderr io.Writer) error {
	flags := newFlags("packages", stderr)
	shards := flags.Int("shards", 4, "number of shards")
	shard := flags.Int("shard", 0, "the shard to print, from 1 to -shards")
	if err := parseFlags(flags, args); err != nil {
		return err
	}
	if *shards < 1 || *shard < 1 || *shard > *shards {
		return usageError(fmt.Sprintf("-shard must be from 1 to -shards (%d), not %d", *shards, *shard))
	}
	packages, err := lister()
	if err != nil {
		return err
	}
	dealt, _ := deal(packages, *shards)
	for _, p := range dealt[*shard-1] {
		fmt.Fprintln(stdout, p)
	}
	return nil
}

func runCheckPackages(args []string, stdout, stderr io.Writer) error {
	flags := newFlags("check-packages", stderr)
	shards := flags.Int("shards", 4, "number of shards to deal to, when no lists are given")
	if err := parseFlags(flags, args); err != nil {
		return err
	}
	if *shards < 1 {
		return usageError("-shards must be at least 1")
	}
	packages, err := lister()
	if err != nil {
		return err
	}
	var lists []namedList
	if flags.NArg() == 0 {
		dealt, loads := deal(packages, *shards)
		for i, paths := range dealt {
			lists = append(lists, namedList{Name: fmt.Sprintf("shard %d", i+1), Paths: paths})
			fmt.Fprintf(stdout, "shard %d: %d packages, estimate %d s\n", i+1, len(paths), loads[i])
		}
	} else {
		for _, file := range flags.Args() {
			paths, err := readLines(file)
			if err != nil {
				return err
			}
			lists = append(lists, namedList{Name: file, Paths: paths})
		}
	}
	all := make([]string, 0, len(packages))
	for _, p := range packages {
		all = append(all, p.Path)
	}
	if problems := checkPartition(all, lists); len(problems) > 0 {
		return fmt.Errorf("the shards do not run every package exactly once:\n  %s", strings.Join(problems, "\n  "))
	}
	fmt.Fprintf(stdout, "%d shards run each of the %d packages exactly once.\n", len(lists), len(all))
	return nil
}

func runMergeCover(args []string, stderr io.Writer) error {
	flags := newFlags("merge-cover", stderr)
	out := flags.String("o", "", "the merged coverage profile to write")
	if err := parseFlags(flags, args); err != nil {
		return err
	}
	if *out == "" || flags.NArg() == 0 {
		return usageError("merge-cover needs -o and at least one profile")
	}
	merged, err := mergeProfiles(flags.Args())
	if err != nil {
		return err
	}
	return os.WriteFile(*out, merged, 0o600)
}

func runE2EGroups(command string, args []string, stdout, stderr io.Writer) error {
	flags := newFlags(command, stderr)
	definition := flags.String("definition", "hack/e2e/shards", "the file that defines the groups")
	if err := parseFlags(flags, args); err != nil {
		return err
	}
	groups, err := readGroups(*definition)
	if err != nil {
		return err
	}
	switch command {
	case "e2e-groups":
		for _, g := range groups.order() {
			fmt.Fprintln(stdout, g)
		}
	case "e2e-shards":
		for _, g := range groups.Shards {
			fmt.Fprintln(stdout, g)
		}
	default:
		if flags.NArg() != 1 {
			return usageError("e2e-run needs one group")
		}
		tests, ok := groups.Tests[flags.Arg(0)]
		if !ok {
			return usageError(fmt.Sprintf("%s defines no group %q; it has %s", *definition, flags.Arg(0),
				strings.Join(groups.order(), ", ")))
		}
		fmt.Fprintf(stdout, "^(%s)$\n", strings.Join(tests, "|"))
	}
	return nil
}

func runCheckE2E(args []string, stdout, stderr io.Writer) error {
	flags := newFlags("check-e2e", stderr)
	definition := flags.String("definition", "hack/e2e/shards", "the file that defines the groups")
	dir := flags.String("dir", "test/e2e", "the directory of the end-to-end tests")
	ran := flags.String("ran", "", "a directory with the log <shard>.log of every shard, to check what they ran")
	if err := parseFlags(flags, args); err != nil {
		return err
	}
	groups, err := readGroups(*definition)
	if err != nil {
		return err
	}
	tests, err := testFunctions(*dir)
	if err != nil {
		return err
	}
	problems := groups.check(tests)
	if *ran != "" && len(problems) == 0 {
		problems, err = groups.checkRan(*ran)
		if err != nil {
			return err
		}
	}
	if len(problems) > 0 {
		return fmt.Errorf("the end-to-end tests are not split as %s says:\n  %s", *definition,
			strings.Join(problems, "\n  "))
	}
	fmt.Fprintf(stdout, "Each of the %d test functions of %s is in exactly one group of %s.\n", len(tests), *dir,
		*definition)
	if *ran != "" {
		fmt.Fprintf(stdout, "Each of the %d shards ran the groups %s, its own, and %s, and nothing else.\n",
			len(groups.Shards), firstGroup, lastGroup)
	}
	return nil
}

// listPackages lists the packages of the module in the current directory with go list.
func listPackages() ([]pkg, error) {
	// One call lists the packages, and, with -test, the test binaries and what they link. A test binary is listed as
	// "<path>.test".
	const (
		sep    = "\x1f"
		format = "{{.ImportPath}}" + sep + "{{.ForTest}}" + sep + "{{.Dir}}" + sep + `{{join .TestGoFiles ","}}` + sep +
			`{{join .XTestGoFiles ","}}` + sep + `{{join .Deps ","}}`
	)
	cmd := exec.Command("go", "list", "-test", "-f", format, "./...")
	cmd.Stderr = os.Stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("go list: %w", err)
	}
	cmd = exec.Command("go", "list", "-m")
	cmd.Stderr = os.Stderr
	module, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("go list -m: %w", err)
	}
	return parseList(string(out), sep, strings.TrimSpace(string(module)))
}

// parseList reads the output of listPackages for the module of the path module.
func parseList(out, sep, module string) ([]pkg, error) {
	var packages []pkg
	operator := map[string]bool{}
	controllers := module + "/" + controllersDir + "/"
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		fields := strings.Split(line, sep)
		if len(fields) != 6 {
			return nil, fmt.Errorf("unexpected line from go list: %q", line)
		}
		path, forTest := fields[0], fields[1]
		switch {
		case strings.HasSuffix(path, ".test"):
			deps := strings.Split(fields[5], ",")
			operator[strings.TrimSuffix(path, ".test")] = slices.Contains(deps, envtestPackage) &&
				slices.ContainsFunc(deps, func(dep string) bool { return strings.HasPrefix(dep, controllers) })
		case forTest == "" && !strings.Contains(path, " "):
			p := pkg{Path: path, Dir: fields[2]}
			for _, files := range fields[3:5] {
				if files != "" {
					p.TestFiles = append(p.TestFiles, strings.Split(files, ",")...)
				}
			}
			packages = append(packages, p)
		}
	}
	for i := range packages {
		packages[i].Operator = operator[packages[i].Path]
	}
	return packages, nil
}

// estimate returns the estimated seconds that the tests of a package take. A package without tests takes none. One
// whose tests do not run the operator takes about a second: even the tests of the API's webhooks, which start an API
// server, take seconds. A package whose specs run the operator takes a start, and a time for each spec, which is
// counted as a call of It, Specify, or Entry in its test files. That count is not exact (a call in a loop makes
// several specs), but it ranks the big packages above the small ones, and it needs no list of packages or times.
func estimate(p pkg) int {
	if len(p.TestFiles) == 0 {
		return 0
	}
	if !p.Operator {
		return 1
	}
	return operatorStart + operatorSpec*countSpecs(p)
}

// countSpecs counts the calls of It, Specify, and Entry in the test files of a package. A file that does not parse
// counts as none: the compiler reports it.
func countSpecs(p pkg) int {
	n := 0
	fset := token.NewFileSet()
	for _, name := range p.TestFiles {
		file, err := parser.ParseFile(fset, filepath.Join(p.Dir, name), nil, parser.SkipObjectResolution)
		if err != nil {
			continue
		}
		ast.Inspect(file, func(node ast.Node) bool {
			call, ok := node.(*ast.CallExpr)
			if !ok {
				return true
			}
			var name string
			switch fun := call.Fun.(type) {
			case *ast.Ident:
				name = fun.Name
			case *ast.SelectorExpr:
				name = fun.Sel.Name
			}
			if name == "It" || name == "Specify" || name == "Entry" {
				n++
			}
			return true
		})
	}
	return n
}

// deal deals the packages to a number of shards, the longest first, each to the shard with the smallest estimate so
// far, the first of them on a tie. It is deterministic, so that every job of CI deals the same way. It returns the
// paths of the packages of each shard, the longest first, and the estimate of each shard.
func deal(packages []pkg, shards int) ([][]string, []int) {
	type weighted struct {
		path    string
		seconds int
	}
	sorted := make([]weighted, 0, len(packages))
	for _, p := range packages {
		sorted = append(sorted, weighted{path: p.Path, seconds: estimate(p)})
	}
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].seconds != sorted[j].seconds {
			return sorted[i].seconds > sorted[j].seconds
		}
		return sorted[i].path < sorted[j].path
	})
	dealt := make([][]string, shards)
	loads := make([]int, shards)
	for _, w := range sorted {
		smallest := 0
		for i := range loads {
			if loads[i] < loads[smallest] {
				smallest = i
			}
		}
		dealt[smallest] = append(dealt[smallest], w.path)
		loads[smallest] += w.seconds
	}
	return dealt, loads
}

// namedList is a list of package paths, and where it comes from.
type namedList struct {
	Name  string
	Paths []string
}

// checkPartition returns a problem for every package of all that no list names, that more than one list or one list
// more than once names, and for every package that a list names and all does not have.
func checkPartition(all []string, lists []namedList) []string {
	where := map[string][]string{}
	for _, l := range lists {
		for _, p := range l.Paths {
			where[p] = append(where[p], l.Name)
		}
	}
	var problems []string
	for _, p := range all {
		switch in := where[p]; len(in) {
		case 0:
			problems = append(problems, fmt.Sprintf("%s is in no shard", p))
		case 1:
		default:
			problems = append(problems, fmt.Sprintf("%s is in more than one shard: %s", p, strings.Join(in, ", ")))
		}
		delete(where, p)
	}
	extra := make([]string, 0, len(where))
	for p := range where {
		extra = append(extra, p)
	}
	sort.Strings(extra)
	for _, p := range extra {
		problems = append(problems, fmt.Sprintf("%s is in %s, but is not a package of the module", p,
			strings.Join(where[p], ", ")))
	}
	return problems
}

// readLines returns the lines of a file that are not empty.
func readLines(file string) ([]string, error) {
	data, err := os.ReadFile(filepath.Clean(file))
	if err != nil {
		return nil, err
	}
	var lines []string
	for _, line := range strings.Split(string(data), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			lines = append(lines, line)
		}
	}
	return lines, nil
}

// mergeProfiles merges coverage profiles of the same mode. A block that several profiles have stays in each, as
// in the profile of a single "go test" of several packages: the tools that read it count a block as covered when any
// of its lines is. An empty file, which a shard without packages leaves, adds nothing.
func mergeProfiles(files []string) ([]byte, error) {
	mode := ""
	var blocks strings.Builder
	for _, file := range files {
		data, err := os.ReadFile(filepath.Clean(file))
		if err != nil {
			return nil, err
		}
		if len(strings.TrimSpace(string(data))) == 0 {
			continue
		}
		first, rest, _ := strings.Cut(string(data), "\n")
		m, ok := strings.CutPrefix(first, "mode: ")
		if !ok {
			return nil, fmt.Errorf("%s is not a coverage profile: its first line is %q", file, first)
		}
		if mode != "" && m != mode {
			return nil, fmt.Errorf("%s has the mode %s, and an earlier profile %s", file, m, mode)
		}
		mode = m
		for _, line := range strings.Split(rest, "\n") {
			if strings.TrimSpace(line) != "" && !strings.HasPrefix(line, "mode:") {
				blocks.WriteString(line)
				blocks.WriteByte('\n')
			}
		}
	}
	if mode == "" {
		return nil, errors.New("none of the profiles has a mode line")
	}
	return []byte("mode: " + mode + "\n" + blocks.String()), nil
}

// groups are the groups of end-to-end tests of hack/e2e/shards.
type groups struct {
	// Shards are the names of the groups that are not first, last, or extra, in the order of the file.
	Shards []string
	// Extras are the names of the extra groups, in the order of the file. CI runs none of them as a shard, so the
	// check of the logs of the shards does not ask for them.
	Extras []string
	// Tests are the test functions of each group, in the order of the file.
	Tests map[string][]string
}

var groupName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)

// readGroups reads a definition of groups: one group a line, its name followed by its test functions. A line that
// begins with "extra" defines an extra group, whose name follows. A line that begins with # is a comment.
func readGroups(file string) (groups, error) {
	f, err := os.OpenInRoot(filepath.Dir(file), filepath.Base(file))
	if err != nil {
		return groups{}, err
	}
	defer func() { _ = f.Close() }()
	return parseGroups(f, file)
}

func parseGroups(r io.Reader, file string) (groups, error) {
	g := groups{Tests: map[string][]string{}}
	var problems []string
	scanner := bufio.NewScanner(r)
	for n := 1; scanner.Scan(); n++ {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if problem := g.add(n, strings.Fields(line)); problem != "" {
			problems = append(problems, problem)
		}
	}
	if err := scanner.Err(); err != nil {
		return groups{}, err
	}
	for _, name := range []string{firstGroup, lastGroup} {
		if _, ok := g.Tests[name]; !ok {
			problems = append(problems, fmt.Sprintf("there is no group %s", name))
		}
	}
	if len(g.Shards) == 0 {
		problems = append(problems, "there is no shard: every group is first, last, or extra")
	}
	if len(problems) > 0 {
		return groups{}, fmt.Errorf("%s:\n  %s", file, strings.Join(problems, "\n  "))
	}
	return g, nil
}

// add adds the group of the fields of line n of a definition, and returns what is wrong with it, or "".
func (g *groups) add(n int, fields []string) string {
	extra := fields[0] == extraKeyword
	if extra {
		fields = fields[1:]
	}
	if len(fields) == 0 {
		return fmt.Sprintf("line %d: the extra group has no name", n)
	}
	name, tests := fields[0], fields[1:]
	switch _, seen := g.Tests[name]; {
	case !groupName.MatchString(name) || name == extraKeyword:
		return fmt.Sprintf("line %d: %q is not a name of a group", n, name)
	case seen:
		return fmt.Sprintf("line %d: the group %s is defined twice", n, name)
	case len(tests) == 0:
		return fmt.Sprintf("line %d: the group %s has no tests", n, name)
	}
	g.Tests[name] = tests
	switch {
	case extra && (name == firstGroup || name == lastGroup):
		return fmt.Sprintf("line %d: the group %s cannot be extra", n, name)
	case extra:
		g.Extras = append(g.Extras, name)
	case name != firstGroup && name != lastGroup:
		g.Shards = append(g.Shards, name)
	}
	return ""
}

// order returns the names of the groups in the order that they run on one cluster: first, the shards, the extra
// groups, and last.
func (g groups) order() []string {
	return slices.Concat([]string{firstGroup}, g.Shards, g.Extras, []string{lastGroup})
}

// check returns a problem for every test function that no group or more than one group names, and for every name of
// a group that is not a test function.
func (g groups) check(tests []string) []string {
	in := map[string][]string{}
	for _, name := range g.order() {
		for _, t := range g.Tests[name] {
			in[t] = append(in[t], name)
		}
	}
	var problems []string
	for _, t := range tests {
		switch len(in[t]) {
		case 0:
			problems = append(problems, fmt.Sprintf("%s is in no group: add it to the group of a shard", t))
		case 1:
		default:
			problems = append(problems, fmt.Sprintf("%s is in more than one group: %s", t,
				strings.Join(in[t], ", ")))
		}
	}
	for _, name := range g.order() {
		for _, t := range g.Tests[name] {
			if !slices.Contains(tests, t) {
				problems = append(problems, fmt.Sprintf("the group %s names %s, which is not a test function", name, t))
			}
		}
	}
	return problems
}

// checkRan reads the log <shard>.log of every shard in dir, and returns a problem for every shard whose log is
// missing, or that did not run exactly the tests of first, its own group, and last.
func (g groups) checkRan(dir string) ([]string, error) {
	var problems []string
	for _, shard := range g.Shards {
		data, err := os.ReadFile(filepath.Clean(filepath.Join(dir, shard+".log")))
		if errors.Is(err, os.ErrNotExist) {
			problems = append(problems, fmt.Sprintf("the shard %s left no log: did it run?", shard))
			continue
		} else if err != nil {
			return nil, err
		}
		want := slices.Concat(g.Tests[firstGroup], g.Tests[shard], g.Tests[lastGroup])
		got := ranTests(string(data))
		for _, t := range want {
			if !slices.Contains(got, t) {
				problems = append(problems, fmt.Sprintf("the shard %s did not run %s", shard, t))
			}
		}
		for _, t := range got {
			if !slices.Contains(want, t) {
				problems = append(problems, fmt.Sprintf("the shard %s ran %s, which is not its test", shard, t))
			}
		}
	}
	return problems, nil
}

var runLine = regexp.MustCompile(`(?m)^=== RUN\s+(Test[^/\s]*)\s*$`)

// ranTests returns the top-level tests that the output of "go test -v" shows to have started, each once.
func ranTests(log string) []string {
	var tests []string
	for _, m := range runLine.FindAllStringSubmatch(log, -1) {
		if !slices.Contains(tests, m[1]) {
			tests = append(tests, m[1])
		}
	}
	return tests
}

// testFunctions returns the names of the test functions in the test files of a directory, whatever their build tags.
func testFunctions(dir string) ([]string, error) {
	files, err := filepath.Glob(filepath.Join(dir, "*_test.go"))
	if err != nil {
		return nil, err
	}
	if len(files) == 0 {
		return nil, fmt.Errorf("%s has no test files", dir)
	}
	var tests []string
	fset := token.NewFileSet()
	for _, name := range files {
		file, err := parser.ParseFile(fset, name, nil, parser.SkipObjectResolution)
		if err != nil {
			return nil, err
		}
		for _, decl := range file.Decls {
			if fn, ok := decl.(*ast.FuncDecl); ok && isTestFunction(fn) {
				tests = append(tests, fn.Name.Name)
			}
		}
	}
	sort.Strings(tests)
	return tests, nil
}

var testName = regexp.MustCompile(`^Test($|[^a-z])`)

// isTestFunction reports whether a declaration is a function that "go test" runs as a test: TestXxx(t *testing.T).
func isTestFunction(fn *ast.FuncDecl) bool {
	if fn.Recv != nil || !testName.MatchString(fn.Name.Name) || fn.Type.Params == nil ||
		len(fn.Type.Params.List) != 1 || fn.Type.Results != nil {
		return false
	}
	star, ok := fn.Type.Params.List[0].Type.(*ast.StarExpr)
	if !ok {
		return false
	}
	sel, ok := star.X.(*ast.SelectorExpr)
	return ok && sel.Sel.Name == "T"
}
