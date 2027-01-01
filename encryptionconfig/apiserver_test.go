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

package encryptionconfig

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/runtime/schema"
	apiserverencryptionconfig "k8s.io/apiserver/pkg/server/options/encryptionconfig"
	"k8s.io/apiserver/pkg/storage/value"
)

// load loads a config.yaml as kube-apiserver loads the file of --encryption-provider-config with
// --encryption-provider-config-automatic-reload, and returns the transformer of every resource.
func load(t *testing.T, data []byte) (value.Transformer, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), SecretKey)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	loaded, err := apiserverencryptionconfig.LoadEncryptionConfig(context.Background(), path, true, "test")
	if err != nil {
		t.Fatalf("kube-apiserver does not load the configuration: %v", err)
	}
	transformer, ok := loaded.Transformers[schema.GroupResource{Group: "*", Resource: "*"}]
	if !ok || len(loaded.Transformers) != 1 {
		t.Fatalf("kube-apiserver loaded transformers for %v, want one for *.*", loaded.Transformers)
	}
	return transformer, loaded.EncryptionFileContentHash
}

const plainValue = "k8s\x00the value of an object"

var dataContext = value.DefaultContext("/registry/secrets/default/s")

func TestKubeAPIServerLoadsEachFormAndWritesAndReadsAsTheTableSays(t *testing.T) {
	ctx := context.Background()
	forms := theForms(t)
	first := testKey(t, 11, created)
	encrypted := forms[FormEncrypted]
	writeKey, _ := encrypted.WriteKey()

	for _, tc := range []struct {
		form Form
		// writesWith is the key whose prefix the value that the configuration writes begins with, or "" for plain.
		writesWith string
		// reads are the keys of the values that the configuration reads, and "" for a plain value.
		reads []string
	}{
		{form: FormReadKey, reads: []string{"", first.Name()}},
		{form: FormWriteKey, writesWith: first.Name(), reads: []string{"", first.Name()}},
		{form: FormEncrypted, writesWith: writeKey.Name(), reads: encrypted.KeyNames()},
	} {
		t.Run(string(tc.form), func(t *testing.T) {
			data, err := forms[tc.form].Marshal()
			if err != nil {
				t.Fatal(err)
			}
			transformer, hash := load(t, data)
			if hash != Hash(data) {
				t.Errorf("kube-apiserver reports the hash %q, Hash gives %q", hash, Hash(data))
			}

			stored, err := transformer.TransformToStorage(ctx, []byte(plainValue), dataContext)
			if err != nil {
				t.Fatal(err)
			}
			if tc.writesWith == "" {
				if string(stored) != plainValue {
					t.Errorf("the form writes %q, want the plain value", stored)
				}
			} else {
				prefix := "k8s:enc:secretbox:v1:" + tc.writesWith + ":"
				if !strings.HasPrefix(string(stored), prefix) {
					t.Errorf("the form writes a value that does not begin with %q", prefix)
				}
				if bytes.Contains(stored, []byte("the value of an object")) {
					t.Error("the form writes the data of the object in plain form")
				}
			}

			// A value of each key, and a plain one, as the keys that the form reads would have written them.
			valuesOf := map[string][]byte{"": []byte(plainValue)}
			for _, key := range encrypted.Keys() {
				other, err := Encrypted(key)
				if err != nil {
					t.Fatal(err)
				}
				otherData, err := other.Marshal()
				if err != nil {
					t.Fatal(err)
				}
				otherTransformer, _ := load(t, otherData)
				valuesOf[key.Name()], err = otherTransformer.TransformToStorage(ctx, []byte(plainValue), dataContext)
				if err != nil {
					t.Fatal(err)
				}
			}
			for name, stored := range valuesOf {
				read, _, err := transformer.TransformFromStorage(ctx, stored, dataContext)
				canRead := err == nil && string(read) == plainValue
				wantRead := false
				for _, reads := range tc.reads {
					wantRead = wantRead || reads == name
				}
				if canRead != wantRead {
					t.Errorf("the form reads a value of %q: %t (%v), want %t", name, canRead, err, wantRead)
				}
			}
		})
	}
}

func TestKubeAPIServerLoadsEveryStepOfARotation(t *testing.T) {
	first := testKey(t, 31, created)
	configuration := ReadKey(first)
	steps := []func(Configuration) (Configuration, error){
		Configuration.WithWriteKey,
		Configuration.WithoutIdentity,
		func(c Configuration) (Configuration, error) {
			return c.WithNewReadKey(testKey(t, 32, created.Add(24*time.Hour)))
		},
		Configuration.WithLastReadKeyAsWriteKey,
		func(c Configuration) (Configuration, error) { return c.WithoutReadKeys(first.Name()) },
	}
	for _, step := range steps {
		data, err := configuration.Marshal()
		if err != nil {
			t.Fatal(err)
		}
		load(t, data)
		if configuration, err = step(configuration); err != nil {
			t.Fatal(err)
		}
	}
	data, err := configuration.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	load(t, data)
}
