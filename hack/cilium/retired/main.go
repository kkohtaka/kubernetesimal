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

// Command retired appends to the list of retired add-on objects the objects that a new rendering of a network plugin
// no longer has (CP-208, decision 98 of docs/specs/controlplane/plan.md). 'make cilium-manifests' runs it with the
// rendering that it replaces and the new one.
//
// Objects are compared by kind, namespace, and name, so an object that moves to another apiVersion is not retired.
// Each object of the old rendering that the new one lacks, and that the list does not hold for the plugin yet, is
// appended as one line, with the apiVersion of the old rendering. No line is removed. A new rendering that has an
// object that the list holds for the plugin is refused, because the operator would delete what it writes.
//
// Usage: go run ./hack/cilium/retired -old OLD -new NEW -list LIST -plugin PLUGIN
//
// OLD may be missing, for the first rendering. LIST has to exist.
package main

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	utilyaml "k8s.io/apimachinery/pkg/util/yaml"
	"sigs.k8s.io/yaml"
)

// entry is one line of the list of retired add-on objects. Namespace is empty for an object without one, and Plugin
// is empty for the add-ons of every control plane.
type entry struct {
	APIVersion string `json:"apiVersion"`
	Kind       string `json:"kind"`
	Namespace  string `json:"namespace,omitempty"`
	Name       string `json:"name"`
	Plugin     string `json:"plugin,omitempty"`
}

// key names the object of an entry by kind, namespace, and name.
func (e entry) key() string {
	return e.Kind + " " + e.Namespace + "/" + e.Name
}

// line is the entry as one line of the list.
func (e entry) line() string {
	return fmt.Sprintf("- {apiVersion: %s, kind: %s, namespace: %s, name: %s, plugin: %s}\n",
		strconv.Quote(e.APIVersion), strconv.Quote(e.Kind), strconv.Quote(e.Namespace), strconv.Quote(e.Name),
		strconv.Quote(e.Plugin))
}

func main() {
	os.Exit(mainWithArgs(os.Args[1:]))
}

// mainWithArgs runs the command with the arguments, and returns its exit code.
func mainWithArgs(args []string) int {
	flags := flag.NewFlagSet("retired", flag.ContinueOnError)
	oldPath := flags.String("old", "", "the rendering that the new one replaces; may be missing")
	newPath := flags.String("new", "", "the new rendering")
	listPath := flags.String("list", "", "the list of retired add-on objects to append to")
	plugin := flags.String("plugin", "", "the network plugin of the renderings, such as Cilium")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	if *oldPath == "" || *newPath == "" || *listPath == "" || *plugin == "" {
		fmt.Fprintln(os.Stderr, "retired: -old, -new, -list, and -plugin are required")
		return 2
	}
	added, err := run(*oldPath, *newPath, *listPath, *plugin)
	if err != nil {
		fmt.Fprintln(os.Stderr, "retired:", err)
		return 1
	}
	fmt.Fprintf(os.Stderr, "retired: %d objects added to %s\n", added, *listPath)
	return 0
}

// run appends to the list at listPath the objects of the rendering at oldPath that the rendering at newPath lacks,
// for plugin, and returns how many it appended.
func run(oldPath, newPath, listPath, plugin string) (int, error) {
	list, err := readList(listPath)
	if err != nil {
		return 0, err
	}
	newObjects, err := readRendering(newPath)
	if err != nil {
		return 0, err
	}
	oldObjects, err := readRendering(oldPath)
	if errors.Is(err, fs.ErrNotExist) {
		oldObjects = nil
	} else if err != nil {
		return 0, err
	}

	listed := map[string]bool{}
	for _, e := range list {
		if e.Plugin == plugin {
			listed[e.key()] = true
		}
	}
	rendered := map[string]bool{}
	for _, e := range newObjects {
		if listed[e.key()] {
			return 0, fmt.Errorf("%s writes %s %s, which %s lists as retired", newPath, e.Kind,
				strings.TrimPrefix(e.Namespace+"/"+e.Name, "/"), listPath)
		}
		rendered[e.key()] = true
	}

	var lines strings.Builder
	added := 0
	for _, e := range oldObjects {
		if rendered[e.key()] || listed[e.key()] {
			continue
		}
		e.Plugin = plugin
		lines.WriteString(e.line())
		listed[e.key()] = true
		added++
	}
	if added == 0 {
		return 0, nil
	}

	content, err := os.ReadFile(filepath.Clean(listPath))
	if err != nil {
		return 0, err
	}
	text := lines.String()
	if len(content) > 0 && !bytes.HasSuffix(content, []byte("\n")) {
		text = "\n" + text
	}
	f, err := os.OpenFile(filepath.Clean(listPath), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		return 0, err
	}
	if _, err := f.WriteString(text); err != nil {
		_ = f.Close()
		return 0, err
	}
	if err := f.Close(); err != nil {
		return 0, err
	}
	return added, nil
}

// readList reads the list of retired add-on objects. A list of comments only is empty.
func readList(path string) ([]entry, error) {
	content, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		return nil, err
	}
	var list []entry
	if err := yaml.UnmarshalStrict(content, &list); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	for _, e := range list {
		if e.APIVersion == "" || e.Kind == "" || e.Name == "" {
			return nil, fmt.Errorf("%s: an entry without an apiVersion, a kind, or a name: %+v", path, e)
		}
	}
	return list, nil
}

// readRendering reads the objects of a rendering, in the order of the file, as entries without a plugin. Documents
// without content are skipped.
func readRendering(path string) ([]entry, error) {
	content, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		return nil, err
	}
	var objects []entry
	decoder := utilyaml.NewYAMLOrJSONDecoder(bytes.NewReader(content), 4096)
	for {
		var doc map[string]any
		if err := decoder.Decode(&doc); err != nil {
			if errors.Is(err, io.EOF) {
				return objects, nil
			}
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		if len(doc) == 0 {
			continue
		}
		obj := unstructured.Unstructured{Object: doc}
		e := entry{APIVersion: obj.GetAPIVersion(), Kind: obj.GetKind(), Namespace: obj.GetNamespace(), Name: obj.GetName()}
		if e.APIVersion == "" || e.Kind == "" || e.Name == "" {
			return nil, fmt.Errorf("%s: a document is not an object with an apiVersion, a kind, and a name", path)
		}
		objects = append(objects, e)
	}
}
