//go:build e2e

/*
MIT License

Copyright (c) 2026 Kazumasa Kohtaka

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
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"k8s.io/cluster-bootstrap/token/jws"
)

// The checks of this file verify the requirements of the revision of M4 of docs/specs/controlplane that change how
// the components run, so that a node can join: bootstrap tokens (CP-120 to CP-123), signing (CP-130, CP-133), and
// reaching kubelets (CP-142), and the part of CP-132 about the workload cluster and virtual machines.
// TestControlPlane runs them on its control plane.

const (
	// bootstrapTokenWithin is the time within which CP-122 says that a key of cluster-info appears or disappears.
	bootstrapTokenWithin = time.Minute
	// bootstrapTokenCleanedWithin is the time within which CP-123 says that an expired bootstrap token is deleted.
	bootstrapTokenCleanedWithin = 2 * time.Minute
	// signedWithin is the time within which CP-130 and CP-133 say that a request is signed or a token is written.
	signedWithin = time.Minute
	// standInKubeletImage is the image of the stand-in kubelet of CP-142, which installs openssl when it starts.
	standInKubeletImage = "alpine:3.21"
	// standInKubeletPort is the port at which the stand-in kubelet serves, the default port of a kubelet.
	standInKubeletPort = 10250
)

// bootstrapToken is a bootstrap token of the workload cluster: its id and its secret.
type bootstrapToken struct {
	id, secret string
}

// String returns the token as a client sends it, <id>.<secret>.
func (b bootstrapToken) String() string {
	return b.id + "." + b.secret
}

// randomTokenPart returns n random characters of the alphabet of bootstrap tokens, [a-z0-9].
func randomTokenPart(t *testing.T, n int) string {
	t.Helper()
	const alphabet = "abcdefghijklmnopqrstuvwxyz0123456789"
	raw := make([]byte, n)
	if _, err := rand.Read(raw); err != nil {
		t.Fatal(err)
	}
	for i := range raw {
		raw[i] = alphabet[int(raw[i])%len(alphabet)]
	}
	return string(raw)
}

// newBootstrapToken returns a bootstrap token with a random id and secret.
func newBootstrapToken(t *testing.T) bootstrapToken {
	t.Helper()
	return bootstrapToken{id: randomTokenPart(t, 6), secret: randomTokenPart(t, 16)}
}

// createBootstrapToken creates the Secret of a bootstrap token in the workload cluster, with more keys from fields,
// such as its usages, its extra groups, and its expiration.
func createBootstrapToken(t *testing.T, admin clientPod, token bootstrapToken, fields map[string]string) {
	t.Helper()
	data := map[string]string{"token-id": token.id, "token-secret": token.secret}
	for key, value := range fields {
		data[key] = value
	}
	secret := map[string]any{
		"apiVersion": "v1",
		"kind":       "Secret",
		"metadata":   map[string]string{"name": "bootstrap-token-" + token.id, "namespace": "kube-system"},
		"type":       "bootstrap.kubernetes.io/token",
		"stringData": data,
	}
	applyWorkloadObject(t, admin, secret)
}

// applyWorkloadObject applies an object to the workload cluster with the administrator's kubeconfig.
func applyWorkloadObject(t *testing.T, admin clientPod, obj any) {
	t.Helper()
	raw, err := json.Marshal(obj)
	if err != nil {
		t.Fatal(err)
	}
	runWorkload(t, admin, "kubectl apply -f - <<'E2E_OBJECT'\n"+string(raw)+"\nE2E_OBJECT\n")
}

// expiration returns the value of the key expiration of a bootstrap token that expires at a time.
func expiration(at time.Time) string {
	return at.UTC().Format(time.RFC3339)
}

// verifyBootstrapTokenAuthentication verifies CP-120 and CP-121.
func verifyBootstrapTokenAuthentication(t *testing.T, c controlPlaneClients) {
	t.Helper()
	const extraGroup = "system:bootstrappers:e2e-cp120"
	valid := newBootstrapToken(t)
	createBootstrapToken(t, c.admin, valid, map[string]string{
		"usage-bootstrap-authentication": "true",
		"auth-extra-groups":              extraGroup,
	})
	wrongSecret := bootstrapToken{id: valid.id, secret: newBootstrapToken(t).secret}
	unknown := newBootstrapToken(t)
	expired := newBootstrapToken(t)
	createBootstrapToken(t, c.admin, expired, map[string]string{
		"usage-bootstrap-authentication": "true",
		"expiration":                     expiration(time.Now().Add(-time.Hour)),
	})
	withoutUsage := newBootstrapToken(t)
	createBootstrapToken(t, c.admin, withoutUsage, map[string]string{"auth-extra-groups": extraGroup})
	usageFalse := newBootstrapToken(t)
	createBootstrapToken(t, c.admin, usageFalse, map[string]string{"usage-bootstrap-authentication": "false"})

	pods := readyAPIServers(t)
	review := func(label string, token bootstrapToken, options string) string {
		return httpCommand(label, fmt.Sprintf(`--cacert /tmp/ca.crt -H "Authorization: Bearer %s" `, token)+
			selfSubjectReview+options, "${SERVER}"+selfSubjectReviewPath)
	}

	wantGroups := []string{"system:authenticated", "system:bootstrappers", extraGroup}
	wantUser := "system:bootstrap:" + valid.id
	// The API server reads bootstrap tokens from a cache of Secrets, so a new one may take a moment to be accepted.
	deadline := time.Now().Add(30 * time.Second)
	for {
		var script strings.Builder
		script.WriteString("SERVER=$(cat /tmp/server)\n")
		for i, p := range pods {
			script.WriteString(review(fmt.Sprintf("VALID-%d", i), valid, resolveTo(p)))
		}
		out := c.admin.mustRun(t, script.String())
		var failures []string
		for i, p := range pods {
			code, body := httpResponseOf(t, out, fmt.Sprintf("VALID-%d", i))
			if code != "201" {
				failures = append(failures, fmt.Sprintf("the replica %s answers the bootstrap token with %s %s, "+
					"want 201", p.Name, code, body))
				continue
			}
			user, groups := reviewedUser(t, body)
			sort.Strings(groups)
			if user != wantUser || !slices.Equal(groups, wantGroups) {
				failures = append(failures, fmt.Sprintf("the replica %s takes the bootstrap token for %q in %v, "+
					"want %q in %v", p.Name, user, groups, wantUser, wantGroups))
			}
		}
		if len(failures) == 0 {
			break
		}
		if time.Now().After(deadline) {
			for _, failure := range failures {
				t.Error(failure)
			}
			return
		}
		time.Sleep(2 * time.Second)
	}

	// The tokens were created together with the valid one, which every replica already accepts.
	cases := []struct {
		label, what string
		token       bootstrapToken
	}{
		{"UNKNOWN", "no bootstrap token has its id", unknown},
		{"WRONG-SECRET", "its secret differs from token-secret", wrongSecret},
		{"EXPIRED", "it expired an hour ago", expired},
		{"WITHOUT-USAGE", "it has no usage-bootstrap-authentication", withoutUsage},
		{"USAGE-FALSE", "its usage-bootstrap-authentication is false", usageFalse},
	}
	var script strings.Builder
	script.WriteString("SERVER=$(cat /tmp/server)\n")
	for _, cs := range cases {
		for i, p := range pods {
			script.WriteString(review(fmt.Sprintf("%s-%d", cs.label, i), cs.token, resolveTo(p)))
		}
	}
	out := c.admin.mustRun(t, script.String())
	for _, cs := range cases {
		for i, p := range pods {
			if code, body := httpResponseOf(t, out, fmt.Sprintf("%s-%d", cs.label, i)); code != "401" {
				t.Errorf("the replica %s answers a bootstrap token when %s with %s %s, want 401",
					p.Name, cs.what, code, body)
			}
		}
	}
}

// clusterInfo is what the test reads of the ConfigMap cluster-info of the namespace kube-public.
type clusterInfo struct {
	// kubeconfig is the value of the key kubeconfig.
	kubeconfig string
	// signatures are the values of the keys jws-kubeconfig-<id>, by id.
	signatures map[string]string
}

// readClusterInfo reads the ConfigMap cluster-info of the namespace kube-public of the workload cluster in one
// request, so that the signatures and the kubeconfig belong together.
func readClusterInfo(t *testing.T, admin clientPod) clusterInfo {
	t.Helper()
	raw := runWorkload(t, admin, "kubectl -n kube-public get configmap cluster-info -o json")
	var configMap struct {
		Data map[string]string `json:"data"`
	}
	if err := json.Unmarshal([]byte(raw), &configMap); err != nil {
		t.Fatalf("the ConfigMap cluster-info cannot be read: %v\n%s", err, raw)
	}
	info := clusterInfo{kubeconfig: configMap.Data["kubeconfig"], signatures: map[string]string{}}
	for key, value := range configMap.Data {
		if id, ok := strings.CutPrefix(key, "jws-kubeconfig-"); ok {
			info.signatures[id] = value
		}
	}
	return info
}

// verifyJWS checks that a signature of cluster-info is a JSON Web Signature in compact form with a detached payload,
// made with HS256 and the bootstrap token over the kubeconfig, as kubeadm join checks it.
func verifyJWS(info clusterInfo, token bootstrapToken) error {
	signature, ok := info.signatures[token.id]
	if !ok {
		return fmt.Errorf("cluster-info has no key jws-kubeconfig-%s", token.id)
	}
	parts := strings.Split(signature, ".")
	if len(parts) != 3 || parts[1] != "" {
		return fmt.Errorf("jws-kubeconfig-%s is not a JSON Web Signature with a detached payload: %q",
			token.id, signature)
	}
	header, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return fmt.Errorf("the header of jws-kubeconfig-%s cannot be decoded: %w", token.id, err)
	}
	var fields struct {
		Algorithm string `json:"alg"`
	}
	if err := json.Unmarshal(header, &fields); err != nil || fields.Algorithm != "HS256" {
		return fmt.Errorf("jws-kubeconfig-%s has the header %s, want the algorithm HS256", token.id, header)
	}
	if !jws.DetachedTokenIsValid(signature, info.kubeconfig, token.id, token.secret) {
		return fmt.Errorf("jws-kubeconfig-%s is not a signature of the kubeconfig with the token", token.id)
	}
	return nil
}

// waitForClusterInfo waits up to the bound of CP-122 until check accepts cluster-info. It fails the test with the last
// error of check when it does not.
func waitForClusterInfo(t *testing.T, admin clientPod, what string, check func(clusterInfo) error) {
	t.Helper()
	start := time.Now()
	for {
		err := check(readClusterInfo(t, admin))
		if err == nil {
			return
		}
		if time.Since(start) > bootstrapTokenWithin {
			t.Fatalf("%s not within %v: %v", what, bootstrapTokenWithin, err)
		}
		time.Sleep(2 * time.Second)
	}
}

// ensureClusterInfo creates the ConfigMap cluster-info of the namespace kube-public with a kubeconfig for the
// endpoint, unless it exists. The operator writes it from issue #517 on.
func ensureClusterInfo(t *testing.T, c controlPlaneClients) {
	t.Helper()
	if _, ok := workloadCreationTime(t, c.admin, "-n", "kube-public", "configmap", "cluster-info"); ok {
		return
	}
	authority := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: c.clusterCA.Raw})
	kubeconfig := fmt.Sprintf(`apiVersion: v1
kind: Config
clusters:
- name: ""
  cluster:
    server: %s
    certificate-authority-data: %s
contexts: null
users: null
current-context: ""
`, controlPlaneServer, base64.StdEncoding.EncodeToString(authority))
	applyWorkloadObject(t, c.admin, map[string]any{
		"apiVersion": "v1",
		"kind":       "ConfigMap",
		"metadata":   map[string]string{"name": "cluster-info", "namespace": "kube-public"},
		"data":       map[string]string{"kubeconfig": kubeconfig},
	})
}

// bootstrapTokenExists reports whether the Secret of a bootstrap token exists in the workload cluster.
func bootstrapTokenExists(t *testing.T, admin clientPod, token bootstrapToken) bool {
	t.Helper()
	_, ok := workloadCreationTime(t, admin, "-n", "kube-system", "secret", "bootstrap-token-"+token.id)
	return ok
}

// verifyBootstrapSigningAndCleaning verifies CP-122 and CP-123.
func verifyBootstrapSigningAndCleaning(t *testing.T, c controlPlaneClients) {
	t.Helper()
	ensureClusterInfo(t, c)

	// deleted is deleted by the test, expiring expires during the test, and stopped stops being for signing. Each
	// signs cluster-info until then. lasting has no expiration, and unsigned is not for signing. stopped expires in an
	// hour, so it shows that a token whose expiration has not passed is not deleted.
	deleted, expiring, stopped, lasting, unsigned := newBootstrapToken(t), newBootstrapToken(t),
		newBootstrapToken(t), newBootstrapToken(t), newBootstrapToken(t)
	createBootstrapToken(t, c.admin, deleted, map[string]string{"usage-bootstrap-signing": "true"})
	createBootstrapToken(t, c.admin, stopped, map[string]string{
		"usage-bootstrap-signing": "true",
		"expiration":              expiration(time.Now().Add(time.Hour)),
	})
	createBootstrapToken(t, c.admin, lasting, map[string]string{"usage-bootstrap-signing": "true"})
	createBootstrapToken(t, c.admin, unsigned, map[string]string{"usage-bootstrap-authentication": "true"})
	signing := []bootstrapToken{deleted, expiring, stopped, lasting}
	// The token that expires is created later, so that its key can be seen before it expires.
	signingAtFirst := []bootstrapToken{deleted, stopped, lasting}

	// onlyFrom checks that cluster-info is signed by each of tokens, and by no other token of the test.
	onlyFrom := func(tokens ...bootstrapToken) func(clusterInfo) error {
		return func(info clusterInfo) error {
			for _, token := range tokens {
				if err := verifyJWS(info, token); err != nil {
					return err
				}
			}
			for _, token := range append(slices.Clone(signing), unsigned) {
				if _, ok := info.signatures[token.id]; ok && !slices.Contains(tokens, token) {
					return fmt.Errorf("cluster-info still has the key jws-kubeconfig-%s", token.id)
				}
			}
			return nil
		}
	}
	// noOtherSignature checks that every key jws-kubeconfig-<id> belongs to one of the tokens of the test that sign.
	noOtherSignature := func(info clusterInfo) error {
		for id := range info.signatures {
			if !slices.ContainsFunc(signing, func(token bootstrapToken) bool { return token.id == id }) {
				return fmt.Errorf("cluster-info has the key jws-kubeconfig-%s of no bootstrap token for signing", id)
			}
		}
		return nil
	}

	waitForClusterInfo(t, c.admin, "the bootstrap tokens for signing signed cluster-info",
		onlyFrom(signingAtFirst...))
	if err := noOtherSignature(readClusterInfo(t, c.admin)); err != nil {
		t.Error(err)
	}

	runWorkload(t, c.admin, `kubectl -n kube-public patch configmap cluster-info --type=json `+
		`-p '[{"op": "replace", "path": "/data/kubeconfig", "value": "# changed by the end-to-end test\n"}]'`)
	waitForClusterInfo(t, c.admin, "the signatures followed a change of the kubeconfig",
		onlyFrom(signingAtFirst...))

	runWorkload(t, c.admin, "kubectl -n kube-system delete secret bootstrap-token-"+deleted.id)
	runWorkload(t, c.admin, "kubectl -n kube-system patch secret bootstrap-token-"+stopped.id+
		` --type=merge -p '{"stringData": {"usage-bootstrap-signing": "false"}}'`)
	waitForClusterInfo(t, c.admin, "the keys of a deleted bootstrap token and of one that "+
		"stopped being for signing disappeared", onlyFrom(lasting))

	expiresAt := time.Now().Add(90 * time.Second).Truncate(time.Second)
	createBootstrapToken(t, c.admin, expiring, map[string]string{
		"usage-bootstrap-signing": "true",
		"expiration":              expiration(expiresAt),
	})
	waitForClusterInfo(t, c.admin, "a bootstrap token that expires later signed cluster-info",
		onlyFrom(expiring, lasting))
	if time.Now().After(expiresAt) {
		t.Fatalf("the key of the bootstrap token that expires at %v was seen only after it expired", expiresAt)
	}

	if wait := time.Until(expiresAt); wait > 0 {
		time.Sleep(wait)
	}
	waitForClusterInfo(t, c.admin, "the key of an expired bootstrap token disappeared",
		onlyFrom(lasting))

	for bootstrapTokenExists(t, c.admin, expiring) {
		if time.Since(expiresAt) > bootstrapTokenCleanedWithin {
			t.Fatalf("the bootstrap token that expired at %v still exists %v later", expiresAt,
				bootstrapTokenCleanedWithin)
		}
		time.Sleep(2 * time.Second)
	}
	for _, token := range []bootstrapToken{lasting, unsigned, stopped} {
		if !bootstrapTokenExists(t, c.admin, token) {
			t.Errorf("the bootstrap token %s that has not expired was deleted", token.id)
		}
	}
	if err := noOtherSignature(readClusterInfo(t, c.admin)); err != nil {
		t.Error(err)
	}
}

// certificateRequest is a CertificateSigningRequest that the test creates, with the key it was made with.
type certificateRequest struct {
	name, signerName  string
	subject           pkix.Name
	dnsNames          []string
	ipAddresses       []net.IP
	usages            []string
	expirationSeconds int32
	key               crypto.Signer
}

// object returns the CertificateSigningRequest object of a request, with a new key.
func (r *certificateRequest) object(t *testing.T) map[string]any {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	r.key = key
	der, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{
		Subject:     r.subject,
		DNSNames:    r.dnsNames,
		IPAddresses: r.ipAddresses,
	}, key)
	if err != nil {
		t.Fatal(err)
	}
	spec := map[string]any{
		"request":    base64.StdEncoding.EncodeToString(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: der})),
		"signerName": r.signerName,
		"usages":     r.usages,
	}
	if r.expirationSeconds != 0 {
		spec["expirationSeconds"] = r.expirationSeconds
	}
	return map[string]any{
		"apiVersion": "certificates.k8s.io/v1",
		"kind":       "CertificateSigningRequest",
		"metadata":   map[string]string{"name": r.name},
		"spec":       spec,
	}
}

// issuedCertificate reads status.certificate of a CertificateSigningRequest of the workload cluster, and returns nil
// while it holds none.
func issuedCertificate(t *testing.T, admin clientPod, name string) *x509.Certificate {
	t.Helper()
	encoded := strings.TrimSpace(runWorkload(t, admin,
		"kubectl get csr "+name+" -o jsonpath='{.status.certificate}'"))
	if encoded == "" {
		return nil
	}
	raw, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		t.Fatalf("status.certificate of %s cannot be decoded: %v", name, err)
	}
	return parseCertificatePEM(t, "status.certificate of "+name, raw)
}

// verifySigning verifies CP-130, with the client certificate of a kubelet requested with a bootstrap token, as
// a node that joins requests it.
func verifySigning(t *testing.T, c controlPlaneClients) {
	t.Helper()
	// A group of bootstrap tokens other than the joining group, so that no automatic approval can interfere: the test
	// approves every request itself. It may create requests, as the joining group may (CP-153).
	const group = "system:bootstrappers:e2e-cp130"
	runWorkload(t, c.admin, "kubectl create clusterrolebinding e2e-cp130-bootstrap "+
		"--clusterrole=system:node-bootstrapper --group="+group)
	token := newBootstrapToken(t)
	createBootstrapToken(t, c.admin, token, map[string]string{
		"usage-bootstrap-authentication": "true",
		"auth-extra-groups":              group,
	})

	const node = "system:node:e2e-cp130-node"
	nodeSubject := pkix.Name{CommonName: node, Organization: []string{"system:nodes"}}
	clientSubject := pkix.Name{CommonName: "e2e-cp130-client", Organization: []string{"e2e-cp130"}}
	kubeletClient := &certificateRequest{
		name: "e2e-cp130-kubelet-client", signerName: "kubernetes.io/kube-apiserver-client-kubelet",
		subject: nodeSubject, usages: []string{"digital signature", "client auth"},
	}
	kubeletServing := &certificateRequest{
		name: "e2e-cp130-kubelet-serving", signerName: "kubernetes.io/kubelet-serving",
		subject: nodeSubject, dnsNames: []string{"e2e-cp130-node"}, ipAddresses: []net.IP{net.ParseIP("192.0.2.10")},
		usages: []string{"digital signature", "server auth"},
	}
	apiServerClient := &certificateRequest{
		name: "e2e-cp130-client", signerName: "kubernetes.io/kube-apiserver-client",
		subject: clientSubject, usages: []string{"digital signature", "client auth"},
	}
	shortLived := &certificateRequest{
		name: "e2e-cp130-short-lived", signerName: "kubernetes.io/kube-apiserver-client",
		subject: clientSubject, usages: []string{"digital signature", "client auth"}, expirationSeconds: 3600,
	}
	unapproved := &certificateRequest{
		name: "e2e-cp130-unapproved", signerName: "kubernetes.io/kube-apiserver-client",
		subject: clientSubject, usages: []string{"digital signature", "client auth"},
	}
	denied := &certificateRequest{
		name: "e2e-cp130-denied", signerName: "kubernetes.io/kube-apiserver-client",
		subject: clientSubject, usages: []string{"digital signature", "client auth"},
	}

	// The client certificate of a kubelet is requested with the bootstrap token, with nothing but the cluster
	// authority to trust. The API server may take a moment to accept a new token.
	body, err := json.Marshal(kubeletClient.object(t))
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(30 * time.Second)
	for {
		out := c.admin.mustRun(t, "SERVER=$(cat /tmp/server)\n"+httpCommand("CREATE",
			fmt.Sprintf(`--cacert /tmp/ca.crt -X POST -H 'Content-Type: application/json' `+
				`-H "Authorization: Bearer %s" --data '%s'`, token, body),
			"${SERVER}/apis/certificates.k8s.io/v1/certificatesigningrequests"))
		code, response := httpResponseOf(t, out, "CREATE")
		if code == "201" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("creating a CertificateSigningRequest with the bootstrap token is answered with %s %s, "+
				"want 201", code, response)
		}
		time.Sleep(2 * time.Second)
	}
	requestor := strings.TrimSpace(runWorkload(t, c.admin,
		"kubectl get csr "+kubeletClient.name+" -o jsonpath='{.spec.username}'"))
	if requestor != "system:bootstrap:"+token.id {
		t.Errorf("the request of the kubelet was created by %q, want system:bootstrap:%s", requestor, token.id)
	}
	for _, r := range []*certificateRequest{kubeletServing, apiServerClient, shortLived, unapproved, denied} {
		applyWorkloadObject(t, c.admin, r.object(t))
	}

	approved := []*certificateRequest{kubeletClient, kubeletServing, apiServerClient, shortLived}
	start := time.Now()
	from := start.Truncate(time.Second)
	var names []string
	for _, r := range approved {
		names = append(names, r.name)
	}
	runWorkload(t, c.admin, "kubectl certificate approve "+strings.Join(names, " "))
	runWorkload(t, c.admin, "kubectl certificate deny "+denied.name)

	for _, r := range approved {
		var certificate *x509.Certificate
		for certificate = issuedCertificate(t, c.admin, r.name); certificate == nil; certificate = issuedCertificate(
			t, c.admin, r.name) {
			if time.Since(start) > signedWithin {
				t.Fatalf("the approved request %s holds no certificate %v after it was approved", r.name, signedWithin)
			}
			time.Sleep(2 * time.Second)
		}
		to := time.Now().Truncate(time.Second).Add(time.Second)
		verifyIssued(t, c, r, certificate, from, to)
	}

	// Both have existed for longer than the approved ones took to be signed.
	for _, r := range []*certificateRequest{unapproved, denied} {
		if certificate := issuedCertificate(t, c.admin, r.name); certificate != nil {
			t.Errorf("the request %s that was not approved holds the certificate of %q", r.name, certificate.Subject)
		}
	}
}

// verifyIssued checks the certificate of an approved request against CP-130: signed by the cluster authority for the
// usage that was requested, with the subject and the public key of the request, valid from the time it was issued
// between from and to, or up to five minutes before, for 365 days or for spec.expirationSeconds.
func verifyIssued(
	t *testing.T, c controlPlaneClients, r *certificateRequest, certificate *x509.Certificate, from, to time.Time,
) {
	t.Helper()
	usage := x509.ExtKeyUsageClientAuth
	if slices.Contains(r.usages, "server auth") {
		usage = x509.ExtKeyUsageServerAuth
	}
	roots := x509.NewCertPool()
	roots.AddCert(c.clusterCA)
	options := x509.VerifyOptions{Roots: roots, KeyUsages: []x509.ExtKeyUsage{usage}, CurrentTime: time.Now()}
	if len(r.dnsNames) > 0 {
		options.DNSName = r.dnsNames[0]
	}
	if _, err := certificate.Verify(options); err != nil {
		t.Errorf("the certificate of %s does not verify against the cluster authority: %v", r.name, err)
	}
	if certificate.Subject.CommonName != r.subject.CommonName ||
		!slices.Equal(certificate.Subject.Organization, r.subject.Organization) {
		t.Errorf("the certificate of %s has the subject %q, want %q", r.name, certificate.Subject, r.subject)
	}
	if !r.key.Public().(interface{ Equal(crypto.PublicKey) bool }).Equal(certificate.PublicKey) {
		t.Errorf("the certificate of %s does not have the public key of the request", r.name)
	}
	validity := 365 * 24 * time.Hour
	if r.expirationSeconds != 0 {
		validity = time.Duration(r.expirationSeconds) * time.Second
	}
	earliest := from.Add(-5 * time.Minute)
	if certificate.NotBefore.Before(earliest) || certificate.NotBefore.After(to) {
		t.Errorf("the certificate of %s is valid from %v, want between %v and %v", r.name, certificate.NotBefore,
			earliest, to)
	}
	if start := certificate.NotAfter.Add(-validity); start.Before(earliest) || start.After(to) {
		t.Errorf("the certificate of %s is valid until %v, want %v after a time between %v and %v", r.name,
			certificate.NotAfter, validity, earliest, to)
	}
}

// verifyServiceAccountTokenSecrets verifies CP-133.
func verifyServiceAccountTokenSecrets(t *testing.T, c controlPlaneClients) {
	t.Helper()
	runWorkload(t, c.admin, "kubectl create namespace e2e-cp133 && kubectl -n e2e-cp133 create serviceaccount checker")
	applyWorkloadObject(t, c.admin, map[string]any{
		"apiVersion": "v1",
		"kind":       "Secret",
		"metadata": map[string]any{
			"name":        "checker-token",
			"namespace":   "e2e-cp133",
			"annotations": map[string]string{"kubernetes.io/service-account.name": "checker"},
		},
		"type": "kubernetes.io/service-account-token",
	})
	created := time.Now()
	var data map[string]string
	for {
		raw := runWorkload(t, c.admin, "kubectl -n e2e-cp133 get secret checker-token -o jsonpath='{.data}'")
		data = map[string]string{}
		if strings.TrimSpace(raw) != "" {
			if err := json.Unmarshal([]byte(raw), &data); err != nil {
				t.Fatalf("the data of the Secret cannot be read: %v\n%s", err, raw)
			}
		}
		if data["token"] != "" && data["ca.crt"] != "" && data["namespace"] != "" {
			break
		}
		if time.Since(created) > signedWithin {
			t.Fatalf("the Secret holds %v %v after it was created, want token, ca.crt, and namespace",
				slices.Sorted(func(yield func(string) bool) {
					for key := range data {
						if !yield(key) {
							return
						}
					}
				}), signedWithin)
		}
		time.Sleep(2 * time.Second)
	}
	decode := func(key string) string {
		raw, err := base64.StdEncoding.DecodeString(data[key])
		if err != nil {
			t.Fatalf("%s of the Secret cannot be decoded: %v", key, err)
		}
		return string(raw)
	}
	const subject = "system:serviceaccount:e2e-cp133:checker"
	token := decode("token")
	if _, tokenSubject := verifyServiceAccountToken(t, token,
		readSecretData(t, controlPlaneName+"-sa", "tls.crt")); tokenSubject != subject {
		t.Errorf("the token has the subject %q, want %q", tokenSubject, subject)
	}
	if got := parseCertificatePEM(t, "ca.crt of the Secret", []byte(decode("ca.crt"))); !got.Equal(c.clusterCA) {
		t.Errorf("ca.crt holds the certificate of %q, not the one of the cluster authority", got.Subject)
	}
	if namespace := decode("namespace"); namespace != "e2e-cp133" {
		t.Errorf("namespace is %q, want e2e-cp133", namespace)
	}

	pods := readyAPIServers(t)
	var script strings.Builder
	script.WriteString("SERVER=$(cat /tmp/server)\n")
	for i, p := range pods {
		script.WriteString(httpCommand(fmt.Sprintf("REVIEW-%d", i),
			fmt.Sprintf(`--cacert /tmp/ca.crt -H "Authorization: Bearer %s" `, token)+selfSubjectReview+resolveTo(p),
			"${SERVER}"+selfSubjectReviewPath))
	}
	out := c.admin.mustRun(t, script.String())
	for i, p := range pods {
		code, body := httpResponseOf(t, out, fmt.Sprintf("REVIEW-%d", i))
		if code != "201" {
			t.Errorf("the replica %s answers the token of the Secret with %s %s, want 201", p.Name, code, body)
			continue
		}
		if user, _ := reviewedUser(t, body); user != subject {
			t.Errorf("the replica %s takes the token of the Secret for %q, want %q", p.Name, user, subject)
		}
	}
}

// startStandInKubelet starts the stand-in kubelet of CP-142: a Pod of the management cluster that serves TLS on the
// port of a kubelet with a self-signed certificate, accepts only a client certificate that the cluster authority
// signed, and answers every request with a page that holds the client certificate in PEM (openssl s_server -www). It
// returns the address of the Pod.
func startStandInKubelet(t *testing.T) string {
	t.Helper()
	name := fmt.Sprintf("cp-stand-in-kubelet-%d", time.Now().UnixNano())
	script := fmt.Sprintf(`set -e
apk add --no-cache openssl >/dev/null
openssl req -x509 -newkey rsa:2048 -nodes -days 1 -subj /CN=stand-in-kubelet -keyout /tmp/kubelet.key \
  -out /tmp/kubelet.crt 2>/dev/null
exec openssl s_server -accept %d -cert /tmp/kubelet.crt -key /tmp/kubelet.key -CAfile /ca/tls.crt \
  -Verify 1 -verify_return_error -www`, standInKubeletPort)
	encodedScript, err := json.Marshal(script)
	if err != nil {
		t.Fatal(err)
	}
	pod := fmt.Sprintf(`{"apiVersion": "v1", "kind": "Pod",
		"metadata": {"name": %q, "namespace": %q},
		"spec": {"restartPolicy": "Never", "terminationGracePeriodSeconds": 0,
			"automountServiceAccountToken": false, "enableServiceLinks": false,
			"containers": [{"name": "kubelet", "image": %q, "command": ["sh", "-c", %s],
				"ports": [{"containerPort": %d}],
				"readinessProbe": {"tcpSocket": {"port": %d}, "periodSeconds": 2},
				"volumeMounts": [{"name": "ca", "mountPath": "/ca", "readOnly": true}]}],
			"volumes": [{"name": "ca", "secret": {"secretName": %q, "items": [{"key": "tls.crt", "path": "tls.crt"}]}}]}}`,
		name, etcdNamespace, standInKubeletImage, encodedScript, standInKubeletPort, standInKubeletPort,
		controlPlaneName+"-ca")
	apply := kubectl("apply", "-f", "-")
	apply.Stdin = strings.NewReader(pod)
	mustOutput(t, apply)
	t.Cleanup(func() {
		if t.Failed() {
			log, _ := output(kubectl("-n", etcdNamespace, "logs", name, "--tail=100"))
			t.Logf("the log of the stand-in kubelet:\n%s", log)
		}
		_, _ = output(kubectl("-n", etcdNamespace, "delete", "pod", name, "--wait=false"))
	})
	if out, err := output(kubectl("-n", etcdNamespace, "wait", "pod", name, "--for=condition=Ready",
		"--timeout=5m")); err != nil {
		log, _ := output(kubectl("-n", etcdNamespace, "logs", name, "--tail=-1"))
		t.Fatalf("the stand-in kubelet did not become ready: %v\n%s\n%s", err, out, log)
	}
	address := strings.TrimSpace(mustOutput(t, kubectl("-n", etcdNamespace, "get", "pod", name,
		"-o", "jsonpath={.status.podIP}")))
	if net.ParseIP(address) == nil {
		t.Fatalf("the stand-in kubelet has the address %q", address)
	}
	return address
}

// verifyKubeletClient verifies CP-142.
func verifyKubeletClient(t *testing.T, c controlPlaneClients) {
	t.Helper()
	address := startStandInKubelet(t)

	// A node whose internal address is the stand-in kubelet, with a host name that cannot be resolved before it and
	// an external address that nothing answers at, so that only the internal address leads to the stand-in.
	const node = "e2e-cp142-node"
	applyWorkloadObject(t, c.admin, map[string]any{
		"apiVersion": "v1", "kind": "Node", "metadata": map[string]string{"name": node},
	})
	status, err := json.Marshal(map[string]any{"status": map[string]any{
		"addresses": []map[string]string{
			{"type": "Hostname", "address": node + ".invalid"},
			{"type": "ExternalIP", "address": "192.0.2.1"},
			{"type": "InternalIP", "address": address},
		},
		"daemonEndpoints": map[string]any{"kubeletEndpoint": map[string]int{"Port": standInKubeletPort}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	runWorkload(t, c.admin, fmt.Sprintf("kubectl patch node %s --subresource=status --type=merge -p '%s'",
		node, status))
	runWorkload(t, c.admin, "kubectl create namespace e2e-cp142")
	waitForWorkloadObject(t, c.admin, controlPlaneWithin+10*time.Second, "-n", "e2e-cp142", "serviceaccount default")
	applyWorkloadObject(t, c.admin, map[string]any{
		"apiVersion": "v1", "kind": "Pod",
		"metadata": map[string]string{"name": "bound", "namespace": "e2e-cp142"},
		"spec": map[string]any{
			"nodeName":   node,
			"containers": []map[string]string{{"name": "workload", "image": controlPlaneWorkloadImage}},
		},
	})

	want := secretCertificate(t, controlPlaneName+"-apiserver-kubelet-client")
	pods := readyAPIServers(t)
	var script strings.Builder
	script.WriteString("SERVER=$(cat /tmp/server)\n")
	for i, p := range pods {
		label := fmt.Sprintf("LOGS-%d", i)
		fmt.Fprintf(&script, `echo "%[1]s BEGIN"
curl -sS --max-time 20 --cacert /tmp/ca.crt --cert /tmp/admin.crt --key /tmp/admin.key %[2]s`+
			`"${SERVER}/api/v1/namespaces/e2e-cp142/pods/bound/log?container=workload" 2>&1 || true
echo; echo "%[1]s END"
`, label, resolveTo(p))
	}
	out := c.admin.mustRun(t, script.String())
	for i, p := range pods {
		label := fmt.Sprintf("LOGS-%d", i)
		_, rest, _ := strings.Cut(out, label+" BEGIN\n")
		answer, _, _ := strings.Cut(rest, label+" END")
		var block *pem.Block
		if begin := strings.Index(answer, "-----BEGIN CERTIFICATE-----"); begin >= 0 {
			block, _ = pem.Decode([]byte(answer[begin:]))
		}
		if block == nil {
			t.Errorf("the replica %s did not reach the stand-in kubelet with a client certificate for the logs of a "+
				"Pod; it answered:\n%s", p.Name, answer)
			continue
		}
		presented, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			t.Errorf("the certificate that the replica %s presented cannot be parsed: %v", p.Name, err)
			continue
		}
		if !presented.Equal(want) {
			t.Errorf("the replica %s presented the certificate of %q with the serial number %s to the kubelet, not "+
				"the one of the Secret %s-apiserver-kubelet-client", p.Name, presented.Subject,
				presented.SerialNumber, controlPlaneName)
		}
	}
}

// privateKeysIn returns every private key in PEM in a value, wherever it is in the value, such as in a cloud-config.
func privateKeysIn(value []byte) []crypto.Signer {
	var keys []crypto.Signer
	for {
		var block *pem.Block
		block, value = pem.Decode(value)
		if block == nil {
			return keys
		}
		if key, err := x509.ParsePKCS1PrivateKey(block.Bytes); err == nil {
			keys = append(keys, key)
		} else if key, err := x509.ParsePKCS8PrivateKey(block.Bytes); err == nil {
			if signer, ok := key.(crypto.Signer); ok {
				keys = append(keys, signer)
			}
		} else if key, err := x509.ParseECPrivateKey(block.Bytes); err == nil {
			keys = append(keys, key)
		}
	}
}

// guardedKey is a private key that CP-132 keeps from the workload cluster and from virtual machines.
type guardedKey struct {
	name string
	key  crypto.Signer
}

// findGuardedKeys returns the names of the guarded keys that a value holds, compared by their public keys.
func findGuardedKeys(value []byte, guarded []guardedKey) []string {
	var found []string
	for _, key := range privateKeysIn(value) {
		for _, g := range guarded {
			if key.Public().(interface{ Equal(crypto.PublicKey) bool }).Equal(g.key.Public()) {
				found = append(found, g.name)
			}
		}
	}
	return found
}

// secretValues returns the values of the data of a Secret in etcdNamespace, decoded.
func secretValues(t *testing.T, name string) [][]byte {
	t.Helper()
	raw := mustOutput(t, kubectl("-n", etcdNamespace, "get", "secret", name, "-o", "jsonpath={.data}"))
	var data map[string]string
	if err := json.Unmarshal([]byte(raw), &data); err != nil {
		t.Fatalf("the data of the Secret %s cannot be read: %v", name, err)
	}
	var values [][]byte
	for key, encoded := range data {
		value, err := base64.StdEncoding.DecodeString(encoded)
		if err != nil {
			t.Fatalf("the key %s of the Secret %s cannot be decoded: %v", key, name, err)
		}
		values = append(values, value)
	}
	return values
}

// verifyNoKeyOutside verifies the part of CP-132 that the envtest cannot see: none of the private keys of the
// authorities and of the service accounts is in a Secret or a ConfigMap of the workload cluster, or in the cloud-init
// data of a virtual machine.
func verifyNoKeyOutside(t *testing.T, c controlPlaneClients) {
	t.Helper()
	guarded := readGuardedKeys(t)
	verifyNoKeyInWorkloadCluster(t, c, guarded)
	verifyNoKeyInVirtualMachines(t, guarded)
}

// readGuardedKeys reads the private keys of the authorities and of the service accounts of the control plane of the
// test, and the one of the authority of its Etcd object.
func readGuardedKeys(t *testing.T) []guardedKey {
	t.Helper()
	etcdKeyRef := strings.Fields(mustOutput(t, kubectl("-n", etcdNamespace, "get", "etcd", controlPlaneEtcd,
		"-o", "jsonpath={.status.caPrivateKeyRef.name} {.status.caPrivateKeyRef.key}")))
	if len(etcdKeyRef) != 2 {
		t.Fatalf("the Etcd object %s names no private key of its authority: %v", controlPlaneEtcd, etcdKeyRef)
	}
	var guarded []guardedKey
	for _, ref := range [][2]string{
		{controlPlaneName + "-ca", "tls.key"},
		{controlPlaneName + "-proxy", "tls.key"},
		{controlPlaneName + "-sa", "tls.key"},
		{etcdKeyRef[0], etcdKeyRef[1]},
	} {
		keys := privateKeysIn(readSecretData(t, ref[0], ref[1]))
		if len(keys) != 1 {
			t.Fatalf("the key %s of the Secret %s is not one private key", ref[1], ref[0])
		}
		guarded = append(guarded, guardedKey{name: ref[0] + "/" + ref[1], key: keys[0]})
	}
	return guarded
}

// workloadDataObject is a Secret or a ConfigMap of the workload cluster.
type workloadDataObject struct {
	Kind     string `json:"kind"`
	Metadata struct {
		Namespace string `json:"namespace"`
		Name      string `json:"name"`
	} `json:"metadata"`
	Data       map[string]string `json:"data"`
	BinaryData map[string]string `json:"binaryData"`
}

// values returns the values of an object by key, decoded.
func (o workloadDataObject) values(t *testing.T) map[string][]byte {
	t.Helper()
	decode := func(key, value string) []byte {
		decoded, err := base64.StdEncoding.DecodeString(value)
		if err != nil {
			t.Fatalf("the key %s of the %s %s/%s cannot be decoded: %v", key, o.Kind, o.Metadata.Namespace,
				o.Metadata.Name, err)
		}
		return decoded
	}
	values := map[string][]byte{}
	for key, value := range o.Data {
		if o.Kind == "Secret" {
			values[key] = decode(key, value)
		} else {
			values[key] = []byte(value)
		}
	}
	for key, value := range o.BinaryData {
		values[key] = decode(key, value)
	}
	return values
}

// verifyNoKeyInWorkloadCluster checks that no Secret and no ConfigMap of the workload cluster holds a guarded key.
func verifyNoKeyInWorkloadCluster(t *testing.T, c controlPlaneClients, guarded []guardedKey) {
	t.Helper()
	raw := runWorkload(t, c.admin, "kubectl get secrets,configmaps --all-namespaces -o json")
	var objects struct {
		Items []workloadDataObject `json:"items"`
	}
	if err := json.Unmarshal([]byte(raw), &objects); err != nil {
		t.Fatalf("the Secrets and the ConfigMaps of the workload cluster cannot be read: %v", err)
	}
	if len(objects.Items) == 0 {
		t.Fatal("the workload cluster has no Secrets and no ConfigMaps to look at")
	}
	for _, item := range objects.Items {
		for key, value := range item.values(t) {
			if found := findGuardedKeys(value, guarded); len(found) > 0 {
				t.Errorf("the key %s of the %s %s/%s of the workload cluster holds %v", key, item.Kind,
					item.Metadata.Namespace, item.Metadata.Name, found)
			}
		}
	}
}

// verifyNoKeyInVirtualMachines checks that the cloud-init data of no virtual machine in etcdNamespace holds a guarded
// key.
func verifyNoKeyInVirtualMachines(t *testing.T, guarded []guardedKey) {
	t.Helper()
	raw := mustOutput(t, kubectl("-n", etcdNamespace, "get", "virtualmachineinstances", "-o", "json"))
	var vmis struct {
		Items []struct {
			Metadata struct {
				Name string `json:"name"`
			} `json:"metadata"`
			Spec struct {
				Volumes []struct {
					CloudInitNoCloud     *cloudInitSource `json:"cloudInitNoCloud"`
					CloudInitConfigDrive *cloudInitSource `json:"cloudInitConfigDrive"`
				} `json:"volumes"`
			} `json:"spec"`
		} `json:"items"`
	}
	if err := json.Unmarshal([]byte(raw), &vmis); err != nil {
		t.Fatalf("the virtual machines cannot be read: %v", err)
	}
	if len(vmis.Items) == 0 {
		t.Fatal("there is no virtual machine to look at")
	}
	for _, vmi := range vmis.Items {
		var values [][]byte
		for _, volume := range vmi.Spec.Volumes {
			for _, source := range []*cloudInitSource{volume.CloudInitNoCloud, volume.CloudInitConfigDrive} {
				if source != nil {
					values = append(values, source.values(t)...)
				}
			}
		}
		if len(values) == 0 {
			t.Errorf("the virtual machine %s has no cloud-init data", vmi.Metadata.Name)
		}
		for _, value := range values {
			if found := findGuardedKeys(value, guarded); len(found) > 0 {
				t.Errorf("the virtual machine %s is given %v", vmi.Metadata.Name, found)
			}
		}
	}
}

// cloudInitSource is the cloud-init data of a volume of a virtual machine.
type cloudInitSource struct {
	UserData          string `json:"userData"`
	UserDataBase64    string `json:"userDataBase64"`
	NetworkData       string `json:"networkData"`
	NetworkDataBase64 string `json:"networkDataBase64"`
	UserDataSecretRef *struct {
		Name string `json:"name"`
	} `json:"secretRef"`
	NetworkDataSecretRef *struct {
		Name string `json:"name"`
	} `json:"networkDataSecretRef"`
}

// values returns the cloud-init data of a source, inline or from Secrets in etcdNamespace.
func (s *cloudInitSource) values(t *testing.T) [][]byte {
	t.Helper()
	values := [][]byte{[]byte(s.UserData), []byte(s.NetworkData)}
	for _, encoded := range []string{s.UserDataBase64, s.NetworkDataBase64} {
		decoded, err := base64.StdEncoding.DecodeString(encoded)
		if err != nil {
			t.Fatalf("the inline cloud-init data cannot be decoded: %v", err)
		}
		values = append(values, decoded)
	}
	if s.UserDataSecretRef != nil {
		values = append(values, secretValues(t, s.UserDataSecretRef.Name)...)
	}
	if s.NetworkDataSecretRef != nil {
		values = append(values, secretValues(t, s.NetworkDataSecretRef.Name)...)
	}
	return values
}
