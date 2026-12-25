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

// Package etcdrelease names the release archives of etcd that the operator installs in the virtual machines of
// members, and pins their checksums. A version is supported when Checksums has it.
package etcdrelease

// DownloadURL is where the release archives of etcd are downloaded from: the releases of etcd on GitHub.
const DownloadURL = "https://github.com/etcd-io/etcd/releases/download"

// ArchiveName returns the name of the release archive of a version, without the "v", for linux on amd64.
func ArchiveName(version string) string {
	return "etcd-v" + version + "-linux-amd64.tar.gz"
}

// ArchiveURL returns the URL of the release archive of a version, without the "v".
func ArchiveURL(version string) string {
	return DownloadURL + "/v" + version + "/" + ArchiveName(version)
}

// Checksum returns the SHA-256 checksum of the release archive of a version, without the "v", in lower-case
// hexadecimal digits, and whether the version is supported.
func Checksum(version string) (string, bool) {
	sum, ok := Checksums[version]
	return sum, ok
}
