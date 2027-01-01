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

package etcdnode

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"fmt"
	"net"
	"strings"
	"text/template"
	"time"

	"github.com/Masterminds/sprig/v3"
	"go.opentelemetry.io/otel/trace"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	kubevirtv1 "kubevirt.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/controller/errors"
	"github.com/kkohtaka/kubernetesimal/controllers/membership"
	"github.com/kkohtaka/kubernetesimal/etcdrelease"
	k8s_object "github.com/kkohtaka/kubernetesimal/k8s/object"
	k8s_secret "github.com/kkohtaka/kubernetesimal/k8s/secret"
	k8s_vmi "github.com/kkohtaka/kubernetesimal/k8s/vmi"
	"github.com/kkohtaka/kubernetesimal/observability/tracing"
	"github.com/kkohtaka/kubernetesimal/pki"
)

// The keys of the Secret member-tls-<member> (ETCD-131), which are also the names of the files in /etc/etcd/pki of
// the guest (ETCD-140).
const (
	memberTLSCACertificateKey     = "ca.crt"
	memberTLSServerCertificateKey = "server.crt"
	memberTLSServerPrivateKeyKey  = "server.key"
	memberTLSPeerCertificateKey   = "peer.crt"
	memberTLSPeerPrivateKeyKey    = "peer.key"
)

// setupCommand is the command that sets up a member. The setup script is its standard input, so that the private keys
// in it are never on a command line in the guest (ETCD-146).
const setupCommand = "sudo bash -s"

// newMemberTLSSecretName returns the name of the Secret that holds the certificates of a member.
func newMemberTLSSecretName(obj client.Object) string {
	return "member-tls-" + obj.GetName()
}

// memberTLS holds the certificates of a member and their private keys, in PEM, and the address of the member that the
// peer certificate names.
type memberTLS struct {
	caCertificate     []byte
	serverCertificate []byte
	serverPrivateKey  []byte
	peerCertificate   []byte
	peerPrivateKey    []byte
	address           string
}

func memberTLSOfSecret(secret *corev1.Secret) *memberTLS {
	return &memberTLS{
		caCertificate:     secret.Data[memberTLSCACertificateKey],
		serverCertificate: secret.Data[memberTLSServerCertificateKey],
		serverPrivateKey:  secret.Data[memberTLSServerPrivateKeyKey],
		peerCertificate:   secret.Data[memberTLSPeerCertificateKey],
		peerPrivateKey:    secret.Data[memberTLSPeerPrivateKeyKey],
	}
}

// peerAddressOf returns the IP address that a peer certificate in PEM names, or nothing when it cannot be read or
// names none.
func peerAddressOf(certificate []byte) string {
	block, _ := pem.Decode(certificate)
	if block == nil {
		return ""
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil || len(cert.IPAddresses) == 0 {
		return ""
	}
	return cert.IPAddresses[0].String()
}

// memberAddressOf returns the address of a member: the first IPv4 address that its VirtualMachineInstance reports, or
// nothing before it reports one.
func memberAddressOf(vmi *kubevirtv1.VirtualMachineInstance) string {
	for _, iface := range vmi.Status.Interfaces {
		candidates := iface.IPs
		if len(candidates) == 0 && iface.IP != "" {
			candidates = []string{iface.IP}
		}
		for _, candidate := range candidates {
			if ip := net.ParseIP(candidate); ip != nil && ip.To4() != nil {
				return candidate
			}
		}
	}
	return ""
}

// reconcileMemberCertificates returns the certificates of a member that is not set up yet, from its Secret
// member-tls-<member> (ETCD-131). It waits with a RequeueError until the virtual machine of the member has an address,
// and then issues the certificates with the authority of the cluster and creates the Secret, when the Secret does not
// exist. A Secret whose peer certificate names another address than the member has now is deleted and issued again
// on a later pass (ETCD-136). A Secret whose certificates are due is issued again at once (ETCD-197). A Secret of that
// name that the member does not own is a NotOwnedError (ETCD-102).
func reconcileMemberCertificates(
	ctx context.Context,
	c client.Client,
	scheme *runtime.Scheme,
	obj client.Object,
	spec *kubernetesimalv1alpha1.EtcdNodeSpec,
	status *kubernetesimalv1alpha1.EtcdNodeStatus,
	keySize int,
	validity time.Duration,
) (*memberTLS, error) {
	var span trace.Span
	ctx, span = tracing.FromContext(ctx).Start(ctx, "reconcileMemberCertificates")
	defer span.End()
	logger := log.FromContext(ctx)

	var vmi kubevirtv1.VirtualMachineInstance
	if err := c.Get(
		ctx,
		types.NamespacedName{Namespace: obj.GetNamespace(), Name: status.VirtualMachineInstanceRef.Name},
		&vmi,
	); err != nil {
		if apierrors.IsNotFound(err) {
			return nil, errors.NewRequeueError("waiting for a VirtualMachineInstance prepared").Wrap(err)
		}
		return nil, fmt.Errorf("unable to get a VirtualMachineInstance %s/%s: %w",
			obj.GetNamespace(), status.VirtualMachineInstanceRef.Name, err)
	}
	address := memberAddressOf(&vmi)
	if address == "" {
		// The watch of the VirtualMachineInstance wakes the reconciler when the address comes.
		return nil, errors.NewRequeueError("waiting for an address of the VirtualMachineInstance")
	}

	name := newMemberTLSSecretName(obj)
	var secret corev1.Secret
	err := c.Get(ctx, types.NamespacedName{Namespace: obj.GetNamespace(), Name: name}, &secret)
	if err == nil {
		if err := k8s_object.CheckOwned("Secret", &secret, obj); err != nil {
			return nil, err
		}
		tls := memberTLSOfSecret(&secret)
		tls.address = peerAddressOf(tls.peerCertificate)
		if tls.address == address {
			if !tls.isDue(validity, time.Now()) || !secret.DeletionTimestamp.IsZero() {
				return tls, nil
			}
			// The member is not set up with certificates that are due (ETCD-197).
			updated, err := reissueMemberCertificates(ctx, c, obj, spec, &secret, address, keySize, validity)
			if err != nil {
				return nil, err
			}
			logger.Info("The certificates of an etcd member were due, and were issued again before it is set up.",
				"name", name)
			tls = memberTLSOfSecret(updated)
			tls.address = address
			return tls, nil
		}
		// The member has not been set up, so nothing uses the certificates yet.
		if secret.DeletionTimestamp.IsZero() {
			if err := c.Delete(ctx, &secret); err != nil && !apierrors.IsNotFound(err) {
				return nil, fmt.Errorf("unable to delete the Secret %s: %w", name, err)
			}
			logger.Info("The certificates of an etcd member name another address, and are issued again.",
				"name", name, "certificate", tls.address, "address", address)
		}
		return nil, errors.NewRequeueError("waiting for the certificates of the etcd member to be issued again").
			WithDelay(time.Second)
	}
	if !apierrors.IsNotFound(err) {
		return nil, fmt.Errorf("unable to get the Secret %s: %w", name, err)
	}

	created, err := createMemberCertificates(ctx, c, scheme, obj, spec, address, keySize, validity)
	if err != nil {
		return nil, err
	}
	logger.Info("The certificates of an etcd member were issued.", "name", name, "address", address)
	// Another pass may have created the Secret first. Its certificates are the ones that count.
	tls := memberTLSOfSecret(created)
	tls.address = peerAddressOf(tls.peerCertificate)
	if tls.address != address {
		return nil, errors.NewRequeueError("waiting for the certificates of the etcd member to be issued again").
			WithDelay(time.Second)
	}
	return tls, nil
}

// isDue reports whether the serving or the peer certificate is due (the term "due"). A certificate that does not parse
// is due.
func (t *memberTLS) isDue(validity time.Duration, now time.Time) bool {
	serverDue, _ := pki.IsDuePEM(t.serverCertificate, validity, now)
	peerDue, _ := pki.IsDuePEM(t.peerCertificate, validity, now)
	return serverDue || peerDue
}

// dueAt returns when the first of the serving and the peer certificate becomes due.
func (t *memberTLS) dueAt(validity time.Duration, now time.Time) time.Time {
	_, serverAt := pki.IsDuePEM(t.serverCertificate, validity, now)
	_, peerAt := pki.IsDuePEM(t.peerCertificate, validity, now)
	if peerAt.Before(serverAt) {
		return peerAt
	}
	return serverAt
}

// issueMemberCertificates issues a serving and a peer certificate of a member at an address, with new private keys,
// valid for the validity from five minutes before now (ETCD-132, ETCD-133, ETCD-190). It also returns the certificate
// of the authority in PEM.
func issueMemberCertificates(
	ctx context.Context,
	c client.Client,
	obj client.Object,
	spec *kubernetesimalv1alpha1.EtcdNodeSpec,
	address string,
	keySize int,
	validity time.Duration,
) ([]byte, *pki.EtcdMemberCertificates, error) {
	caCertificatePEM, err := k8s_secret.GetValueFromSecretKeySelector(ctx, c, obj.GetNamespace(), &spec.CACertificateRef)
	if err != nil {
		if apierrors.IsNotFound(err) {
			return nil, nil, errors.NewRequeueError("waiting for a CA certificate prepared").Wrap(err)
		}
		return nil, nil, fmt.Errorf("unable to get a CA certificate: %w", err)
	}
	caCertificate, err := k8s_secret.GetCertificateFromSecretKeySelector(
		ctx, c, obj.GetNamespace(), &spec.CACertificateRef)
	if err != nil {
		return nil, nil, fmt.Errorf("unable to load a CA certificate: %w", err)
	}
	caPrivateKey, err := k8s_secret.GetPrivateKeyFromSecretKeySelector(ctx, c, obj.GetNamespace(), &spec.CAPrivateKeyRef)
	if err != nil {
		if apierrors.IsNotFound(err) {
			return nil, nil, errors.NewRequeueError("waiting for a CA private key prepared").Wrap(err)
		}
		return nil, nil, fmt.Errorf("unable to load a CA private key: %w", err)
	}

	clusterName, _ := membership.EtcdName(obj)
	if clusterName == "" {
		clusterName = spec.ServiceRef.Name
	}
	certificates, err := pki.IssueEtcdMemberCertificates(
		pki.EtcdMember{
			Name:      newPeerServiceName(obj),
			Cluster:   clusterName,
			Namespace: obj.GetNamespace(),
			Address:   net.ParseIP(address),
		},
		caCertificate,
		caPrivateKey,
		pki.WithKeySize(keySize),
		pki.WithValidity(validity),
		pki.WithBackdate(pki.EtcdCertificateBackdate),
	)
	if err != nil {
		return nil, nil, err
	}
	return caCertificatePEM, certificates, nil
}

// createMemberCertificates issues the certificates of a member at an address and creates its Secret
// member-tls-<member> with them, unless the Secret exists. It returns the Secret that exists then.
func createMemberCertificates(
	ctx context.Context,
	c client.Client,
	scheme *runtime.Scheme,
	obj client.Object,
	spec *kubernetesimalv1alpha1.EtcdNodeSpec,
	address string,
	keySize int,
	validity time.Duration,
) (*corev1.Secret, error) {
	caCertificatePEM, certificates, err := issueMemberCertificates(ctx, c, obj, spec, address, keySize, validity)
	if err != nil {
		return nil, err
	}
	name := newMemberTLSSecretName(obj)
	created, err := k8s_secret.CreateOnlyIfNotExist(
		ctx,
		obj,
		c,
		name,
		obj.GetNamespace(),
		k8s_object.WithOwner(obj, scheme),
		k8s_secret.WithDataWithKey(memberTLSCACertificateKey, caCertificatePEM),
		k8s_secret.WithDataWithKey(memberTLSServerCertificateKey, certificates.ServerCertificate),
		k8s_secret.WithDataWithKey(memberTLSServerPrivateKeyKey, certificates.ServerPrivateKey),
		k8s_secret.WithDataWithKey(memberTLSPeerCertificateKey, certificates.PeerCertificate),
		k8s_secret.WithDataWithKey(memberTLSPeerPrivateKeyKey, certificates.PeerPrivateKey),
	)
	if err != nil {
		return nil, fmt.Errorf("unable to create the Secret %s: %w", name, err)
	}
	return created, nil
}

// reissueMemberCertificates issues the certificates of a member at an address again, and writes them into its Secret
// member-tls-<member>, which it read before, with the resource version that it read, so that a concurrent change
// makes it read again. It returns the Secret as it wrote it.
func reissueMemberCertificates(
	ctx context.Context,
	c client.Client,
	obj client.Object,
	spec *kubernetesimalv1alpha1.EtcdNodeSpec,
	secret *corev1.Secret,
	address string,
	keySize int,
	validity time.Duration,
) (*corev1.Secret, error) {
	caCertificatePEM, certificates, err := issueMemberCertificates(ctx, c, obj, spec, address, keySize, validity)
	if err != nil {
		return nil, err
	}
	updated := secret.DeepCopy()
	if updated.Data == nil {
		updated.Data = map[string][]byte{}
	}
	updated.Data[memberTLSCACertificateKey] = caCertificatePEM
	updated.Data[memberTLSServerCertificateKey] = certificates.ServerCertificate
	updated.Data[memberTLSServerPrivateKeyKey] = certificates.ServerPrivateKey
	updated.Data[memberTLSPeerCertificateKey] = certificates.PeerCertificate
	updated.Data[memberTLSPeerPrivateKeyKey] = certificates.PeerPrivateKey
	if err := c.Update(ctx, updated); err != nil {
		if apierrors.IsConflict(err) || apierrors.IsNotFound(err) {
			return nil, errors.NewRequeueError("waiting for the Secret of the certificates of the etcd member to " +
				"settle").Wrap(err).WithDelay(time.Second)
		}
		return nil, fmt.Errorf("unable to update the Secret %s: %w", secret.Name, err)
	}
	return updated, nil
}

// finalizeMemberCertificates deletes the Secret member-tls-<member> of a member, which goes with the member
// (ETCD-136). A Secret of that name that the member does not control is not the operator's (ETCD-104), and is left
// as it is.
func finalizeMemberCertificates(ctx context.Context, c client.Client, obj client.Object) error {
	var span trace.Span
	ctx, span = tracing.FromContext(ctx).Start(ctx, "finalizeMemberCertificates")
	defer span.End()

	var secret corev1.Secret
	if err := c.Get(
		ctx,
		types.NamespacedName{Namespace: obj.GetNamespace(), Name: newMemberTLSSecretName(obj)},
		&secret,
	); err != nil {
		if apierrors.IsNotFound(err) {
			return nil
		}
		return fmt.Errorf("unable to get the Secret of the certificates of the etcd member: %w", err)
	}
	if !metav1.IsControlledBy(&secret, obj) {
		log.FromContext(ctx).Info("The Secret of the certificates of the etcd member is not owned by the operator, "+
			"and is left as it is.", "name", secret.Name)
		return nil
	}
	if err := c.Delete(ctx, &secret); err != nil {
		if apierrors.IsNotFound(err) {
			return nil
		}
		return fmt.Errorf("unable to delete the Secret of the certificates of the etcd member: %w", err)
	}
	log.FromContext(ctx).Info("The Secret of the certificates of the etcd member was deleted.", "name", secret.Name)
	return nil
}

// memberSetup is what the setup script of a member is rendered from.
type memberSetup struct {
	// Name is the name of the member in the member list.
	Name string
	// Address is the address of the member, which it advertises.
	Address string
	// Version is the etcd version, and Checksum the SHA-256 checksum of its release archive.
	Version  string
	Checksum string
	// InitialCluster is the value of initial-cluster: the members that etcd returned, and this one.
	InitialCluster string
	// InitialClusterState is "new" for the first member of a cluster, and "existing" for every other member.
	InitialClusterState string
	// InitialClusterToken keeps two clusters apart that start from the same configuration.
	InitialClusterToken string
	// TLS holds the certificates of the member.
	TLS *memberTLS
	// DataDisk is whether the member has a data disk, which holds the data directory of etcd (ETCD-173).
	DataDisk bool
	// ExpectData is whether the member has started before, so that its data disk holds the data of etcd. The script
	// then neither makes a file system nor starts etcd unless it finds that data (ETCD-177).
	ExpectData bool
	// Memory is the memory of the virtual machine of the member in bytes, from which the quota of etcd follows
	// (ETCD-231). Zero is a member without a memory given, which gets no quota, as one of up to 4Gi.
	Memory int64
}

// dataDiskPath is where the data disk of a member appears in its guest, by the serial number of k8s_vmi.WithDataDisk.
const dataDiskPath = "/dev/disk/by-id/virtio-" + k8s_vmi.DataDiskSerial

const (
	initialClusterStateNew      = "new"
	initialClusterStateExisting = "existing"
)

// setupFile is a file that the setup script writes, with its contents in base64.
type setupFile struct {
	Path    string
	Mode    string
	Content string
}

// encodeFile returns the contents of a file in base64, in lines of 76 characters, as base64 -d reads them.
func encodeFile(content []byte) string {
	encoded := base64.StdEncoding.EncodeToString(content)
	var lines []string
	for len(encoded) > 76 {
		lines = append(lines, encoded[:76])
		encoded = encoded[76:]
	}
	lines = append(lines, encoded)
	return strings.Join(lines, "\n")
}

func renderTemplate(name string, data any) ([]byte, error) {
	tmpl, err := template.New(name).Funcs(sprig.TxtFuncMap()).ParseFS(cloudConfigTemplates, "templates/"+name)
	if err != nil {
		return nil, fmt.Errorf("unable to parse the template %s: %w", name, err)
	}
	var buf bytes.Buffer
	if err := tmpl.Execute(&buf, data); err != nil {
		return nil, fmt.Errorf("unable to render the template %s: %w", name, err)
	}
	return buf.Bytes(), nil
}

// renderSetupScript renders the script that sets up a member, with the files that it writes in it: the certificates,
// the configuration of etcd, and the systemd unit (ETCD-140, ETCD-141).
func renderSetupScript(setup *memberSetup) ([]byte, error) {
	if setup.Checksum == "" {
		return nil, fmt.Errorf("no checksum is pinned for the etcd version %q", setup.Version)
	}
	config, err := renderTemplate("etcd.yaml.tmpl", &struct {
		Name                string
		ClientURL           string
		PeerURL             string
		InitialCluster      string
		InitialClusterState string
		InitialClusterToken string
		QuotaBackendBytes   int64
	}{
		Name:                setup.Name,
		ClientURL:           clientURLOf(setup.Address),
		PeerURL:             peerURLOf(setup.Address),
		InitialCluster:      setup.InitialCluster,
		InitialClusterState: setup.InitialClusterState,
		InitialClusterToken: setup.InitialClusterToken,
		QuotaBackendBytes:   quotaBackendBytes(setup.Memory),
	})
	if err != nil {
		return nil, err
	}
	unit, err := renderTemplate("etcd.service.tmpl", &struct{ DataDisk bool }{DataDisk: setup.DataDisk})
	if err != nil {
		return nil, err
	}
	var mountUnit string
	if setup.DataDisk {
		content, err := renderTemplate("var-lib-etcd.mount.tmpl", &struct{ DataDiskPath string }{
			DataDiskPath: dataDiskPath,
		})
		if err != nil {
			return nil, err
		}
		mountUnit = encodeFile(content)
	}
	files := []setupFile{
		{Path: "/etc/etcd/pki/ca.crt", Mode: "0644", Content: encodeFile(setup.TLS.caCertificate)},
		{Path: "/etc/etcd/pki/server.crt", Mode: "0644", Content: encodeFile(setup.TLS.serverCertificate)},
		{Path: "/etc/etcd/pki/server.key", Mode: "0600", Content: encodeFile(setup.TLS.serverPrivateKey)},
		{Path: "/etc/etcd/pki/peer.crt", Mode: "0644", Content: encodeFile(setup.TLS.peerCertificate)},
		{Path: "/etc/etcd/pki/peer.key", Mode: "0600", Content: encodeFile(setup.TLS.peerPrivateKey)},
		{Path: "/etc/etcd/etcd.yaml", Mode: "0644", Content: encodeFile(config)},
		{Path: "/etc/systemd/system/etcd.service", Mode: "0644", Content: encodeFile(unit)},
	}
	return renderTemplate("setup-member.sh.tmpl", &struct {
		Version      string
		ArchiveName  string
		ArchiveURL   string
		Checksum     string
		Files        []setupFile
		DataDisk     bool
		ExpectData   bool
		DataDiskPath string
		MountUnit    string
	}{
		Version:      setup.Version,
		ArchiveName:  etcdrelease.ArchiveName(setup.Version),
		ArchiveURL:   etcdrelease.ArchiveURL(setup.Version),
		Checksum:     setup.Checksum,
		Files:        files,
		DataDisk:     setup.DataDisk,
		ExpectData:   setup.ExpectData,
		DataDiskPath: dataDiskPath,
		MountUnit:    mountUnit,
	})
}

// rotationFile is a file that the script that replaces the certificates of a member writes, by its name in
// /etc/etcd/pki, with its contents in base64.
type rotationFile struct {
	Name    string
	Mode    string
	Content string
}

// renderRotationScript renders the script that replaces the serving and peer certificates of a member and their
// private keys in /etc/etcd/pki of its virtual machine (ETCD-193). Each private key is written before its certificate.
func renderRotationScript(tls *memberTLS) ([]byte, error) {
	return renderTemplate("rotate-certificates.sh.tmpl", &struct{ Files []rotationFile }{
		Files: []rotationFile{
			{Name: memberTLSServerPrivateKeyKey, Mode: "0600", Content: encodeFile(tls.serverPrivateKey)},
			{Name: memberTLSServerCertificateKey, Mode: "0644", Content: encodeFile(tls.serverCertificate)},
			{Name: memberTLSPeerPrivateKeyKey, Mode: "0600", Content: encodeFile(tls.peerPrivateKey)},
			{Name: memberTLSPeerCertificateKey, Mode: "0644", Content: encodeFile(tls.peerCertificate)},
		},
	})
}

// clientURLOf returns the client URL that a member at an address advertises (ETCD-140).
func clientURLOf(address string) string {
	return "https://" + net.JoinHostPort(address, "2379")
}

// peerURLOf returns the peer URL that a member at an address advertises (ETCD-140).
func peerURLOf(address string) string {
	return "https://" + net.JoinHostPort(address, "2380")
}
