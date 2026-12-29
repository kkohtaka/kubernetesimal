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
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.yaml.in/yaml/v3"
)

// The scheduled full conformance run has a runner of its own in a virtual machine on the local dev machine, which a
// timer registers for one run with a label that it makes up, and which must never run the code of a pull request
// (ADR 0011, ADR 0018). These tests keep the workflows of the repository to the rules that the runner relies on:
//
//   - No workflow names a self-hosted runner, so that no job of another workflow waits for any self-hosted runner.
//     So that the check can see every label, an expression in a runs-on may only read an entry of the matrix of the
//     job, whose values are written out in the workflow, or, in the workflow conformance, the input runner-label.
//     A job that calls a reusable workflow of another repository has no runs-on here, and is not checked.
//   - Only the workflow conformance has a runs-on that comes from an input, the label that the timer passes.
//   - The workflow conformance, when it exists, has workflow_dispatch as its only trigger, the one input
//     runner-label, a required string, and a job with the ID conformance: what the timer dispatches and expects.
//   - The workflow conformance-watch, when it exists, opens the issue that the job report of the workflow
//     conformance opens: its job watch has the same TITLE, so that there is one issue for both.

const (
	// workflowsDir is the directory of the workflows, relative to the root of the repository.
	workflowsDir = ".github/workflows"
	// conformanceWorkflow is the file of the workflow that the timer dispatches.
	conformanceWorkflow = "conformance.yaml"
	// conformanceInput is the one input of the workflow conformance, the label of the runner.
	conformanceInput = "runner-label"
	// conformanceJob is the ID of the job that runs on the runner of the timer.
	conformanceJob = "conformance"
	// reportJob is the ID of the job of the workflow conformance that opens the issue of a failure.
	reportJob = "report"
	// watchWorkflow is the file of the workflow that opens the issue when no run has succeeded lately.
	watchWorkflow = "conformance-watch.yaml"
	// watchJob is the ID of the job of the workflow conformance-watch that opens the issue.
	watchJob = "watch"
	// titleVariable is the environment variable of a job that holds the title of the issue.
	titleVariable = "TITLE"
)

var (
	// inputsExpression matches an expression that reads an input: inputs.<name>, inputs['<name>'], or
	// github.event.inputs.<name>.
	inputsExpression = regexp.MustCompile(`\$\{\{.*\binputs\b`)
	// matrixRead matches a runs-on that is nothing but a read of an entry of the matrix of the job.
	matrixRead = regexp.MustCompile(`^\$\{\{\s*matrix\.[A-Za-z0-9_-]+\s*\}\}$`)
	// inputRead is the runs-on of the job conformance: nothing but a read of the input runner-label.
	inputRead = regexp.MustCompile(`^\$\{\{\s*inputs\.runner-label\s*\}\}$`)
)

type workflowFile struct {
	On   yaml.Node              `yaml:"on"`
	Jobs map[string]workflowJob `yaml:"jobs"`
}

type workflowJob struct {
	RunsOn   yaml.Node         `yaml:"runs-on"`
	Env      map[string]string `yaml:"env"`
	Strategy struct {
		Matrix yaml.Node `yaml:"matrix"`
	} `yaml:"strategy"`
}

// scalars returns every scalar value under node: the string of runs-on, the labels of a list, or the group and the
// labels of a mapping.
func scalars(node *yaml.Node) []string {
	var values []string
	switch node.Kind {
	case yaml.ScalarNode:
		values = append(values, node.Value)
	case yaml.DocumentNode, yaml.SequenceNode:
		for _, child := range node.Content {
			values = append(values, scalars(child)...)
		}
	case yaml.MappingNode:
		for i := 1; i < len(node.Content); i += 2 {
			values = append(values, scalars(node.Content[i])...)
		}
	case yaml.AliasNode:
		values = append(values, scalars(node.Alias)...)
	}
	return values
}

// mapping returns the keys of a mapping node in their order, and their values.
func mapping(node *yaml.Node) ([]string, map[string]*yaml.Node) {
	values := map[string]*yaml.Node{}
	var keys []string
	if node.Kind != yaml.MappingNode {
		return nil, values
	}
	for i := 0; i+1 < len(node.Content); i += 2 {
		keys = append(keys, node.Content[i].Value)
		values[node.Content[i].Value] = node.Content[i+1]
	}
	return keys, values
}

// triggers returns the events of the key on of a workflow, in any of its three forms.
func triggers(on *yaml.Node) []string {
	if on.Kind == yaml.MappingNode {
		keys, _ := mapping(on)
		return keys
	}
	return scalars(on)
}

// checkWorkflows returns the problems of the workflows in dir, one a line, as the rules at the top of this file say.
func checkWorkflows(dir string) ([]string, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var problems []string
	workflows := map[string]*workflowFile{}
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || (filepath.Ext(name) != ".yaml" && filepath.Ext(name) != ".yml") {
			continue
		}
		data, err := root.ReadFile(name)
		if err != nil {
			return nil, err
		}
		var workflow workflowFile
		if err := yaml.Unmarshal(data, &workflow); err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		for _, id := range slices.Sorted(maps.Keys(workflow.Jobs)) {
			job := workflow.Jobs[id]
			labels := scalars(&job.RunsOn)
			for _, label := range labels {
				problems = append(problems, checkLabel(name, id, strings.TrimSpace(label), &job)...)
			}
		}
		if name == conformanceWorkflow {
			problems = append(problems, checkConformanceWorkflow(name, &workflow)...)
		}
		workflows[name] = &workflow
	}
	if watch, ok := workflows[watchWorkflow]; ok {
		problems = append(problems, checkWatchWorkflow(workflows[conformanceWorkflow], watch)...)
	}
	return problems, nil
}

// checkWatchWorkflow returns the problems of the workflow conformance-watch: it must open the same issue as the
// job report of the workflow conformance, which is nil when that workflow does not exist.
func checkWatchWorkflow(conformance, watch *workflowFile) []string {
	var want string
	if conformance != nil {
		want = conformance.Jobs[reportJob].Env[titleVariable]
	}
	if want == "" {
		return []string{fmt.Sprintf("%s: there is no %s of the job %s of %s to compare with", watchWorkflow,
			titleVariable, reportJob, conformanceWorkflow)}
	}
	job, ok := watch.Jobs[watchJob]
	if !ok {
		return []string{fmt.Sprintf("%s: there is no job with the ID %s", watchWorkflow, watchJob)}
	}
	if got := job.Env[titleVariable]; got != want {
		return []string{fmt.Sprintf("%s: the job %s opens the issue %q, not %q as the job %s of %s", watchWorkflow,
			watchJob, got, want, reportJob, conformanceWorkflow)}
	}
	return nil
}

// checkLabel returns the problems of one label of the runs-on of the job id of the workflow in the file name.
func checkLabel(name, id, label string, job *workflowJob) []string {
	switch {
	case strings.EqualFold(label, "self-hosted"):
		return []string{fmt.Sprintf("%s: the job %s names a self-hosted runner", name, id)}
	case !strings.Contains(label, "${{"):
		return nil
	case inputsExpression.MatchString(label) && name != conformanceWorkflow:
		return []string{fmt.Sprintf("%s: the job %s has a runs-on that comes from an input, which only %s may have",
			name, id, conformanceWorkflow)}
	case inputRead.MatchString(label) && name == conformanceWorkflow:
		return nil
	case matrixRead.MatchString(label):
		for _, value := range scalars(&job.Strategy.Matrix) {
			if strings.Contains(value, "${{") {
				return []string{fmt.Sprintf("%s: the job %s takes its runner from a matrix that an expression makes",
					name, id)}
			}
			if strings.Contains(strings.ToLower(value), "self-hosted") {
				return []string{fmt.Sprintf("%s: the job %s names a self-hosted runner in its matrix", name, id)}
			}
		}
		return nil
	}
	return []string{fmt.Sprintf("%s: the job %s has a runs-on with an expression %q that the check cannot follow",
		name, id, label)}
}

// checkConformanceWorkflow returns the problems of the workflow that the timer dispatches.
func checkConformanceWorkflow(name string, workflow *workflowFile) []string {
	var problems []string
	if events := triggers(&workflow.On); !slices.Equal(events, []string{"workflow_dispatch"}) {
		problems = append(problems, fmt.Sprintf("%s: the triggers are %v, not workflow_dispatch alone", name, events))
	}
	_, events := mapping(&workflow.On)
	var inputs map[string]*yaml.Node
	var names []string
	if dispatch, ok := events["workflow_dispatch"]; ok {
		_, settings := mapping(dispatch)
		if node, ok := settings["inputs"]; ok {
			names, inputs = mapping(node)
		}
	}
	if !slices.Equal(names, []string{conformanceInput}) {
		problems = append(problems, fmt.Sprintf("%s: the inputs of workflow_dispatch are %v, not %s alone", name,
			names, conformanceInput))
	}
	if input, ok := inputs[conformanceInput]; ok {
		_, settings := mapping(input)
		if required, ok := settings["required"]; !ok || required.Value != "true" {
			problems = append(problems, fmt.Sprintf("%s: the input %s is not required", name, conformanceInput))
		}
		if kind, ok := settings["type"]; !ok || kind.Value != "string" {
			problems = append(problems, fmt.Sprintf("%s: the input %s is not a string", name, conformanceInput))
		}
	}
	if _, ok := workflow.Jobs[conformanceJob]; !ok {
		problems = append(problems, fmt.Sprintf("%s: there is no job with the ID %s", name, conformanceJob))
	}
	return problems
}

// copyWorkflows copies the workflows of the repository into a new directory and returns it, without the workflow
// conformance, and the workflow conformance-watch that reports to its issue, unless withConformance is set.
func copyWorkflows(t *testing.T, withConformance bool) string {
	t.Helper()
	dir := t.TempDir()
	// Roots, so that the names that the directories list cannot reach outside of them.
	from, err := os.OpenRoot(filepath.Join("..", "..", workflowsDir))
	require.NoError(t, err)
	defer func() { _ = from.Close() }()
	to, err := os.OpenRoot(dir)
	require.NoError(t, err)
	defer func() { _ = to.Close() }()
	entries, err := fs.ReadDir(from.FS(), ".")
	require.NoError(t, err)
	for _, entry := range entries {
		if (entry.Name() == conformanceWorkflow || entry.Name() == watchWorkflow) && !withConformance {
			continue
		}
		data, err := from.ReadFile(entry.Name())
		require.NoError(t, err)
		require.NoError(t, to.WriteFile(entry.Name(), data, 0o600))
	}
	return dir
}

func TestTheWorkflowsOfThisRepositoryKeepToTheRulesOfTheConformanceRunner(t *testing.T) {
	problems, err := checkWorkflows(filepath.Join("..", "..", workflowsDir))
	require.NoError(t, err)
	assert.Empty(t, problems)
}

func TestTheWorkflowsKeepToTheRulesWithAndWithoutTheConformanceWorkflow(t *testing.T) {
	for _, withConformance := range []bool{false, true} {
		t.Run(fmt.Sprintf("with the workflow conformance: %v", withConformance), func(t *testing.T) {
			problems, err := checkWorkflows(copyWorkflows(t, withConformance))
			require.NoError(t, err)
			assert.Empty(t, problems)
		})
	}
}

func TestCheckWorkflowsReportsEveryBrokenRule(t *testing.T) {
	// The broken variants of the workflow conformance are made from the workflow itself.
	conformance, err := os.ReadFile(filepath.Join("..", "..", workflowsDir, conformanceWorkflow))
	require.NoError(t, err)
	// replaced returns the workflow conformance with old replaced by new, and fails when it does not contain old.
	replaced := func(old, new string) string {
		require.Contains(t, string(conformance), old)
		return strings.Replace(string(conformance), old, new, 1)
	}
	// other is a workflow that is not the workflow conformance, with the given job.
	other := func(job string) string {
		return "name: other\non:\n  push: {}\njobs:\n" + job
	}
	const dispatch = "on:\n  workflow_dispatch:\n    inputs:\n      runner-label:\n" +
		"        description: >-\n          The label of the runner that the timer on the local dev machine " +
		"registered for this run. Only the timer\n          knows it: a run started by hand never gets a runner.\n" +
		"        required: true\n        type: string\n"

	for _, tc := range []struct {
		name  string
		file  string
		data  string
		wants []string
	}{
		{
			name:  "another workflow names a self-hosted runner",
			file:  "other.yaml",
			data:  other("  build:\n    runs-on: self-hosted\n    steps: [{run: 'true'}]\n"),
			wants: []string{"other.yaml: the job build names a self-hosted runner"},
		},
		{
			name:  "another workflow names a self-hosted runner in a list of labels",
			file:  "other.yml",
			data:  other("  build:\n    runs-on: [Self-Hosted, linux]\n    steps: [{run: 'true'}]\n"),
			wants: []string{"other.yml: the job build names a self-hosted runner"},
		},
		{
			name: "another workflow names a self-hosted runner in the labels of a group",
			file: "other.yaml",
			data: other("  build:\n    runs-on:\n      group: runners\n      labels: [self-hosted]\n" +
				"    steps: [{run: 'true'}]\n"),
			wants: []string{"other.yaml: the job build names a self-hosted runner"},
		},
		{
			name: "another workflow names a self-hosted runner in its matrix",
			file: "other.yaml",
			data: other("  build:\n    strategy:\n      matrix:\n        os: [ubuntu-24.04, self-hosted]\n" +
				"    runs-on: ${{ matrix.os }}\n    steps: [{run: 'true'}]\n"),
			wants: []string{"other.yaml: the job build names a self-hosted runner in its matrix"},
		},
		{
			name: "another workflow names a self-hosted runner in an entry that the matrix includes",
			file: "other.yaml",
			data: other("  build:\n    strategy:\n      matrix:\n        os: [ubuntu-24.04]\n" +
				"        include:\n          - os: self-hosted\n    runs-on: ${{ matrix.os }}\n    steps: [{run: 'true'}]\n"),
			wants: []string{"other.yaml: the job build names a self-hosted runner in its matrix"},
		},
		{
			name: "another workflow takes its runner from a matrix that an expression makes",
			file: "other.yaml",
			data: other("  build:\n    strategy:\n      matrix: ${{ fromJSON(vars.MATRIX) }}\n" +
				"    runs-on: ${{ matrix.os }}\n    steps: [{run: 'true'}]\n"),
			wants: []string{"other.yaml: the job build takes its runner from a matrix that an expression makes"},
		},
		{
			name: "another workflow takes its runner from a variable",
			file: "other.yaml",
			data: other("  build:\n    runs-on: ${{ vars.RUNNER }}\n    steps: [{run: 'true'}]\n"),
			wants: []string{`other.yaml: the job build has a runs-on with an expression "${{ vars.RUNNER }}" that the ` +
				"check cannot follow"},
		},
		{
			name: "another workflow builds its runner with fromJSON",
			file: "other.yaml",
			data: other("  build:\n    runs-on:\n      group: ${{ fromJSON('\"runners\"') }}\n    steps: [{run: 'true'}]\n"),
			wants: []string{`other.yaml: the job build has a runs-on with an expression "${{ fromJSON('\"runners\"') }}" ` +
				"that the check cannot follow"},
		},
		{
			name: "the workflow conformance takes its runner from more than the input",
			file: conformanceWorkflow,
			data: replaced("runs-on: ${{ inputs.runner-label }}", "runs-on: ${{ inputs.runner-label || 'self-hosted' }}"),
			wants: []string{`conformance.yaml: the job conformance has a runs-on with an expression ` +
				`"${{ inputs.runner-label || 'self-hosted' }}" that the check cannot follow`},
		},
		{
			name:  "the workflow conformance adds self-hosted to the label",
			file:  conformanceWorkflow,
			data:  replaced("runs-on: ${{ inputs.runner-label }}", "runs-on: [self-hosted, '${{ inputs.runner-label }}']"),
			wants: []string{"conformance.yaml: the job conformance names a self-hosted runner"},
		},
		{
			name: "another workflow takes its runner from an input",
			file: "other.yaml",
			data: "name: other\n" + dispatch + "jobs:\n  build:\n    runs-on: ${{ inputs.runner-label }}\n" +
				"    steps: [{run: 'true'}]\n",
			wants: []string{"other.yaml: the job build has a runs-on that comes from an input, which only " +
				"conformance.yaml may have"},
		},
		{
			name: "another workflow takes its runner from an input of the event",
			file: "other.yaml",
			data: "name: other\n" + dispatch + "jobs:\n  build:\n" +
				"    runs-on: [\"${{ github.event.inputs['runner-label'] }}\"]\n    steps: [{run: 'true'}]\n",
			wants: []string{"other.yaml: the job build has a runs-on that comes from an input, which only " +
				"conformance.yaml may have"},
		},
		{
			name:  "the workflow conformance has a second trigger",
			file:  conformanceWorkflow,
			data:  replaced("on:\n  workflow_dispatch:\n", "on:\n  schedule:\n    - cron: '0 18 * * 2'\n  workflow_dispatch:\n"),
			wants: []string{"conformance.yaml: the triggers are [schedule workflow_dispatch], not workflow_dispatch alone"},
		},
		{
			name: "the workflow conformance runs on pull requests",
			file: conformanceWorkflow,
			data: replaced("permissions: {}\n", "  pull_request: {}\n\npermissions: {}\n"),
			wants: []string{
				"conformance.yaml: the triggers are [workflow_dispatch pull_request], not workflow_dispatch alone",
			},
		},
		{
			name: "the workflow conformance has a list of triggers",
			file: conformanceWorkflow,
			data: replaced(dispatch, "on: [workflow_dispatch, push]\n"),
			wants: []string{
				"conformance.yaml: the triggers are [workflow_dispatch push], not workflow_dispatch alone",
				"conformance.yaml: the inputs of workflow_dispatch are [], not runner-label alone",
			},
		},
		{
			name: "the workflow conformance runs on pushes alone",
			file: conformanceWorkflow,
			data: replaced(dispatch, "on: push\n"),
			wants: []string{
				"conformance.yaml: the triggers are [push], not workflow_dispatch alone",
				"conformance.yaml: the inputs of workflow_dispatch are [], not runner-label alone",
			},
		},
		{
			name:  "the workflow conformance has a second input",
			file:  conformanceWorkflow,
			data:  replaced("        type: string\n", "        type: string\n      ref:\n        type: string\n"),
			wants: []string{"conformance.yaml: the inputs of workflow_dispatch are [runner-label ref], not runner-label alone"},
		},
		{
			name: "the input of the workflow conformance has another name",
			file: conformanceWorkflow,
			data: strings.ReplaceAll(replaced("      runner-label:\n", "      label:\n"), "inputs.runner-label",
				"inputs.label"),
			wants: []string{
				`conformance.yaml: the job conformance has a runs-on with an expression "${{ inputs.label }}" that the ` +
					"check cannot follow",
				"conformance.yaml: the inputs of workflow_dispatch are [label], not runner-label alone",
			},
		},
		{
			name:  "the input of the workflow conformance is not required",
			file:  conformanceWorkflow,
			data:  replaced("        required: true\n", "        required: false\n"),
			wants: []string{"conformance.yaml: the input runner-label is not required"},
		},
		{
			name:  "the input of the workflow conformance is a choice",
			file:  conformanceWorkflow,
			data:  replaced("        type: string\n", "        type: choice\n        options: [a]\n"),
			wants: []string{"conformance.yaml: the input runner-label is not a string"},
		},
		{
			name:  "the job of the workflow conformance has another ID",
			file:  conformanceWorkflow,
			data:  strings.ReplaceAll(replaced("  conformance:\n", "  full:\n"), "needs.conformance.", "needs.full."),
			wants: []string{"conformance.yaml: there is no job with the ID conformance"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := copyWorkflows(t, true)
			writeFile(t, filepath.Join(dir, tc.file), tc.data)
			problems, err := checkWorkflows(dir)
			require.NoError(t, err)
			assert.Equal(t, tc.wants, problems)
		})
	}
}

func TestCheckWorkflowsFailsForWhatItCannotRead(t *testing.T) {
	_, err := checkWorkflows(filepath.Join(t.TempDir(), "missing"))
	require.Error(t, err)

	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "broken.yaml"), "jobs: [\n")
	_, err = checkWorkflows(dir)
	require.ErrorContains(t, err, "broken.yaml")

	// Files that are not workflows, and directories, are not read.
	dir = t.TempDir()
	writeFile(t, filepath.Join(dir, "README.md"), "jobs: [\n")
	require.NoError(t, os.Mkdir(filepath.Join(dir, "sub.yaml"), 0o750))
	problems, err := checkWorkflows(dir)
	require.NoError(t, err)
	assert.Empty(t, problems)
}

func TestCheckWorkflowsReportsAWatchWorkflowThatOpensAnotherIssue(t *testing.T) {
	const title = "The scheduled full conformance run fails or does not run"
	// watch is a workflow conformance-watch with the given job.
	watch := func(job string) string {
		return "name: conformance-watch\non:\n  schedule:\n    - cron: '41 0 * * *'\njobs:\n" + job
	}
	conformance, err := os.ReadFile(filepath.Join("..", "..", workflowsDir, conformanceWorkflow))
	require.NoError(t, err)
	require.Contains(t, string(conformance), "      TITLE: "+title+"\n")

	for _, tc := range []struct {
		name            string
		withConformance bool
		conformance     string
		watch           string
		wants           []string
	}{
		{
			name:            "the job watch opens the issue of the job report",
			withConformance: true,
			watch:           watch("  watch:\n    runs-on: ubuntu-24.04\n    env:\n      TITLE: " + title + "\n"),
		},
		{
			name:            "the job watch opens another issue",
			withConformance: true,
			watch:           watch("  watch:\n    runs-on: ubuntu-24.04\n    env:\n      TITLE: Conformance is broken\n"),
			wants: []string{`conformance-watch.yaml: the job watch opens the issue "Conformance is broken", not "` +
				title + `" as the job report of conformance.yaml`},
		},
		{
			name:            "the job watch names no issue",
			withConformance: true,
			watch:           watch("  watch:\n    runs-on: ubuntu-24.04\n"),
			wants: []string{`conformance-watch.yaml: the job watch opens the issue "", not "` + title +
				`" as the job report of conformance.yaml`},
		},
		{
			name:            "the job of the workflow conformance-watch has another ID",
			withConformance: true,
			watch:           watch("  check:\n    runs-on: ubuntu-24.04\n    env:\n      TITLE: " + title + "\n"),
			wants:           []string{"conformance-watch.yaml: there is no job with the ID watch"},
		},
		{
			name:  "the workflow conformance does not exist",
			watch: watch("  watch:\n    runs-on: ubuntu-24.04\n    env:\n      TITLE: " + title + "\n"),
			wants: []string{"conformance-watch.yaml: there is no TITLE of the job report of conformance.yaml to compare " +
				"with"},
		},
		{
			name:            "the job report of the workflow conformance names no issue",
			withConformance: true,
			conformance:     strings.Replace(string(conformance), "      TITLE: "+title+"\n", "", 1),
			watch:           watch("  watch:\n    runs-on: ubuntu-24.04\n    env:\n      TITLE: " + title + "\n"),
			wants: []string{"conformance-watch.yaml: there is no TITLE of the job report of conformance.yaml to compare " +
				"with"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := copyWorkflows(t, tc.withConformance)
			if tc.conformance != "" {
				writeFile(t, filepath.Join(dir, conformanceWorkflow), tc.conformance)
			}
			writeFile(t, filepath.Join(dir, watchWorkflow), tc.watch)
			problems, err := checkWorkflows(dir)
			require.NoError(t, err)
			assert.Equal(t, tc.wants, problems)
		})
	}
}
