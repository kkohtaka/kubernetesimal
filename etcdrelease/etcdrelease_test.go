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

package etcdrelease_test

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	"sigs.k8s.io/yaml"

	"github.com/kkohtaka/kubernetesimal/etcdrelease"
)

// versionEnumOfCRD reads the enumeration of spec.version from the generated CRD of the Etcd kind.
func versionEnumOfCRD(t *testing.T) []string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "config", "crd", "bases", "kubernetesimal.kkohtaka.org_etcds.yaml"))
	require.NoError(t, err)
	var crd apiextensionsv1.CustomResourceDefinition
	require.NoError(t, yaml.Unmarshal(data, &crd))
	require.Len(t, crd.Spec.Versions, 1)
	version := crd.Spec.Versions[0].Schema.OpenAPIV3Schema.Properties["spec"].Properties["version"]
	var values []string
	for _, value := range version.Enum {
		var s string
		require.NoError(t, yaml.Unmarshal(value.Raw, &s), "a value of the enumeration is not a string: %s", value.Raw)
		values = append(values, s)
	}
	sort.Strings(values)
	return values
}

func TestTheSupportedVersionsAreTheEnumerationOfSpecVersion(t *testing.T) {
	t.Run("[ETCD-130] spec.version of the CRD accepts exactly the versions whose checksums are pinned", func(t *testing.T) {
		var pinned []string
		for version := range etcdrelease.Checksums {
			pinned = append(pinned, version)
		}
		sort.Strings(pinned)
		enum := versionEnumOfCRD(t)
		require.NotEmpty(t, enum, "the CRD has no enumeration of spec.version")
		assert.Equal(t, pinned, enum)
	})
}

func TestTheSupportedVersionsAreTheReleasesThatTheSpecificationNames(t *testing.T) {
	t.Run("[ETCD-130] every release of etcd from 3.5.0 to 3.5.37, 3.6.0 to 3.6.18, and 3.7.0 to 3.7.5 has a "+
		"checksum", func(t *testing.T) {
		for minor, last := range map[int]int{5: 37, 6: 18, 7: 5} {
			for patch := 0; patch <= last; patch++ {
				version := "3." + itoa(minor) + "." + itoa(patch)
				_, ok := etcdrelease.Checksum(version)
				assert.True(t, ok, "%s has no checksum", version)
			}
		}
	})
}

func itoa(i int) string {
	return strconv.Itoa(i)
}

var checksumPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

func TestEveryChecksumIsASHA256Checksum(t *testing.T) {
	for version, sum := range etcdrelease.Checksums {
		assert.Regexp(t, checksumPattern, sum, "the checksum of %s", version)
	}
}

func TestAVersionWithoutAPinnedChecksumIsNotSupported(t *testing.T) {
	for _, version := range []string{"3.4.20", "3.5.38", "3.8.0", "", "v3.5.1"} {
		_, ok := etcdrelease.Checksum(version)
		assert.False(t, ok, "%q is supported", version)
	}
}

func TestArchiveURLIsTheReleaseArchiveOnGitHub(t *testing.T) {
	assert.Equal(t, "etcd-v3.5.6-linux-amd64.tar.gz", etcdrelease.ArchiveName("3.5.6"))
	assert.Equal(t,
		"https://github.com/etcd-io/etcd/releases/download/v3.5.6/etcd-v3.5.6-linux-amd64.tar.gz",
		etcdrelease.ArchiveURL("3.5.6"))
}
