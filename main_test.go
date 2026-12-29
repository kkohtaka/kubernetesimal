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

// The tests of this file verify the specification in docs/specs/configuration, and INST-006 of docs/specs/install.
// They call the function that main calls, in the test process, except where the requirement is about the binary.

package main

import (
	"bytes"
	"context"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	collectortrace "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/proto"
	coordinationv1 "k8s.io/api/coordination/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/selection"
	"k8s.io/client-go/rest"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
)

// usageFlags runs the operator with --help and returns its status and the usage text of every flag it lists, by
// name.
func usageFlags(t *testing.T) (int, map[string]string) {
	t.Helper()
	var out bytes.Buffer
	status := run(context.Background(), []string{"--help"}, &out)
	flags := map[string]string{}
	var name string
	for _, line := range strings.Split(out.String(), "\n") {
		// The flag package prints "  -name type" and then the usage text, indented by a tab.
		if strings.HasPrefix(line, "  -") {
			name = strings.Fields(strings.TrimPrefix(line, "  -"))[0]
			flags[name] = ""
		} else if name != "" && strings.HasPrefix(strings.TrimLeft(line, " "), "\t") {
			flags[name] += strings.TrimSpace(line) + " "
		}
	}
	if len(flags) == 0 {
		t.Fatalf("--help listed no flags:\n%s", out.String())
	}
	return status, flags
}

func TestSettings(t *testing.T) {
	t.Run("[CONF-001] no flag names a file of settings", func(t *testing.T) {
		_, flags := usageFlags(t)
		for name, usage := range flags {
			// --kubeconfig names credentials for reaching the API server, which CONF-001 keeps.
			if name == "kubeconfig" {
				continue
			}
			// The usage of --zap-log-level says "configure", so only the name is checked for "config".
			if strings.Contains(name, "config") || strings.Contains(name, "file") ||
				strings.Contains(strings.ToLower(usage), "file") {
				t.Errorf("the flag --%s reads like it names a file of settings: %s", name, usage)
			}
		}
	})

	t.Run("[CONF-003] the operator accepts exactly the flags of the specification, with their defaults",
		func(t *testing.T) {
			want := map[string]string{
				"metrics-bind-address":        ":8080",
				"health-probe-bind-address":   ":8081",
				"leader-elect":                "false",
				"otel-collector-address":      "",
				"otel-collector-grpc-address": "",
				"kubeconfig":                  "",
				"zap-devel":                   "true",
				"zap-encoder":                 "",
				"zap-log-level":               "",
				"zap-stacktrace-level":        "",
				"zap-time-encoding":           "",
				"etcd-certificate-validity":   "8760h0m0s",
			}
			fs, _ := newFlagSet(io.Discard)
			got := map[string]string{}
			fs.VisitAll(func(f *flag.Flag) { got[f.Name] = f.DefValue })
			for name, def := range want {
				if value, found := got[name]; !found {
					t.Errorf("the operator does not accept --%s", name)
				} else if value != def {
					t.Errorf("the default of --%s is %q, want %q", name, value, def)
				}
			}
			for name := range got {
				if _, found := want[name]; !found {
					t.Errorf("the operator accepts --%s, which the specification does not list", name)
				}
			}

			status, listed := usageFlags(t)
			if status != 0 {
				t.Errorf("--help returned the status %d, want 0", status)
			}
			names := make([]string, 0, len(listed))
			for name := range listed {
				names = append(names, name)
			}
			sort.Strings(names)
			wantNames := make([]string, 0, len(want))
			for name := range want {
				wantNames = append(wantNames, name)
			}
			sort.Strings(wantNames)
			if strings.Join(names, ",") != strings.Join(wantNames, ",") {
				t.Errorf("--help lists %v, want %v", names, wantNames)
			}
		})
}

func TestEtcdCertificateValidity(t *testing.T) {
	t.Run("[ETCD-190] [ETCD-191] without the flag the validity is 365 days", func(t *testing.T) {
		fs, s := newFlagSet(io.Discard)
		if err := fs.Parse(nil); err != nil {
			t.Fatal(err)
		}
		if err := s.check(); err != nil {
			t.Errorf("the settings without flags are refused: %v", err)
		}
		if want := 8760 * time.Hour; s.etcdCertificateValidity != want {
			t.Errorf("the validity is %v, want %v", s.etcdCertificateValidity, want)
		}
	})

	for _, tc := range []struct {
		value string
		want  time.Duration
	}{
		{value: "10m", want: 10 * time.Minute},
		{value: "720h", want: 720 * time.Hour},
	} {
		t.Run("[ETCD-190] [ETCD-191] --etcd-certificate-validity="+tc.value+" is accepted", func(t *testing.T) {
			fs, s := newFlagSet(io.Discard)
			if err := fs.Parse([]string{"--etcd-certificate-validity=" + tc.value}); err != nil {
				t.Fatalf("the flag is refused: %v", err)
			}
			if err := s.check(); err != nil {
				t.Errorf("the validity %s is refused: %v", tc.value, err)
			}
			if s.etcdCertificateValidity != tc.want {
				t.Errorf("the validity is %v, want %v", s.etcdCertificateValidity, tc.want)
			}
		})
	}

	for _, value := range []string{"abc", "9m59s", "-1h", "0s"} {
		t.Run("[ETCD-191] the operator does not start with --etcd-certificate-validity="+value, func(t *testing.T) {
			// The kubeconfig names a server that does not answer, so that an operator that went on would fail later,
			// with another error.
			t.Setenv("KUBECONFIG", writeKubeconfig(t, "https://127.0.0.1:1"))
			var out bytes.Buffer
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			status := run(ctx, []string{"--etcd-certificate-validity=" + value,
				"--metrics-bind-address=0", "--health-probe-bind-address=0"}, &out)
			if status == 0 {
				t.Errorf("the operator exited with status 0")
			}
			if !strings.Contains(out.String(), "etcd-certificate-validity") {
				t.Errorf("the error output does not name the flag:\n%s", out.String())
			}
			if strings.Contains(out.String(), "not defined") {
				t.Errorf("the operator does not define the flag:\n%s", out.String())
			}
			if strings.Contains(out.String(), "starting manager") {
				t.Errorf("the operator started its manager:\n%s", out.String())
			}
		})
	}
}

// buildOperator builds the binary of the operator into a temporary directory and returns its path.
func buildOperator(t *testing.T) string {
	t.Helper()
	binary := filepath.Join(t.TempDir(), "manager")
	cmd := exec.Command("go", "build", "-o", binary, ".") //nolint:gosec // G204: the output is a temporary path of the test.
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("building the operator failed: %v\n%s", err, out)
	}
	return binary
}

// writeKubeconfig writes a kubeconfig that points at server, and returns its path.
func writeKubeconfig(t *testing.T, server string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "kubeconfig")
	kubeconfig := fmt.Sprintf(`apiVersion: v1
kind: Config
clusters:
- name: stub
  cluster:
    server: %s
users:
- name: stub
  user:
    token: stub
contexts:
- name: stub
  context:
    cluster: stub
    user: stub
current-context: stub
`, server)
	if err := os.WriteFile(path, []byte(kubeconfig), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestUndefinedFlags(t *testing.T) {
	binary := buildOperator(t)

	// The configuration file is one that the operator before CONF-002 accepted, so that the test shows the flag
	// being refused, not the file.
	settings := filepath.Join(t.TempDir(), "file.yaml")
	if err := os.WriteFile(settings,
		[]byte("apiVersion: kubernetesimal.kkohtaka.org/v1alpha1\nkind: KubernetesimalConfig\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name string
		flag string
		arg  string
	}{
		{name: "--config", flag: "config", arg: "--config=" + settings},
		{name: "another undefined flag", flag: "no-such-flag", arg: "--no-such-flag=1"},
	} {
		t.Run("[CONF-002] the operator refuses "+tc.name+" before it contacts the API server", func(t *testing.T) {
			var requests atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				requests.Add(1)
				http.Error(w, "this test expects no requests", http.StatusInternalServerError)
			}))
			defer server.Close()

			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()
			var stderr bytes.Buffer
			//nolint:gosec // G204: the binary is the one this test built, and the arguments are the test's own.
			cmd := exec.CommandContext(ctx, binary,
				"--kubeconfig="+writeKubeconfig(t, server.URL),
				"--metrics-bind-address=127.0.0.1:0",
				"--health-probe-bind-address=127.0.0.1:0",
				tc.arg)
			cmd.Stderr = &stderr
			err := cmd.Run()

			if ctx.Err() != nil {
				t.Fatalf("the operator did not exit within a minute:\n%s", stderr.String())
			}
			if err == nil || cmd.ProcessState.ExitCode() == 0 {
				t.Errorf("the operator exited with the status 0, want a non-zero status")
			}
			if !strings.Contains(stderr.String(), "-"+tc.flag) {
				t.Errorf("the error output does not name the flag %q:\n%s", tc.flag, stderr.String())
			}
			if n := requests.Load(); n != 0 {
				t.Errorf("the operator sent %d requests to the API server", n)
			}
		})
	}
}

// freeAddresses returns n loopback addresses with distinct ports that nothing listens on. It keeps every listener
// open until all the ports are chosen, so that the kernel cannot hand out the same port twice.
func freeAddresses(t *testing.T, n int) []string {
	t.Helper()
	addresses := make([]string, 0, n)
	for range n {
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = listener.Close() }()
		addresses = append(addresses, listener.Addr().String())
	}
	return addresses
}

// TestFreeAddresses checks the helper that chooses the addresses of the operator: the ports it returns are distinct,
// and free once it returns.
func TestFreeAddresses(t *testing.T) {
	for range 100 {
		addresses := freeAddresses(t, 2)
		if addresses[0] == addresses[1] {
			t.Fatalf("freeAddresses returned the same address twice: %v", addresses)
		}
		for _, address := range addresses {
			listener, err := net.Listen("tcp", address)
			if err != nil {
				t.Fatalf("the address %s is not free: %v", address, err)
			}
			_ = listener.Close()
		}
	}
}

// operator is the operator, run by the function that main calls, against the API server of envtest.
type operator struct {
	healthAddr string
	cancel     context.CancelFunc
	done       chan int
	output     *syncBuffer
}

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// startOperator runs the operator with args, and free addresses for its metrics and health endpoints, until
// /readyz answers. The operator stops when the test ends.
func startOperator(t *testing.T, kubeconfig string, args ...string) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	addresses := freeAddresses(t, 2)
	metricsAddr, healthAddr := addresses[0], addresses[1]
	o := &operator{
		healthAddr: healthAddr,
		cancel:     cancel,
		done:       make(chan int, 1),
		output:     &syncBuffer{},
	}
	args = append([]string{
		"--kubeconfig=" + kubeconfig,
		"--metrics-bind-address=" + metricsAddr,
		"--health-probe-bind-address=" + o.healthAddr,
	}, args...)
	go func() { o.done <- run(ctx, args, o.output) }()
	t.Cleanup(o.stop)

	deadline := time.Now().Add(time.Minute)
	for {
		select {
		case status := <-o.done:
			o.done <- status
			t.Fatalf("the operator exited with the status %d before /readyz answered:\n%s", status, o.output)
		default:
		}
		if response, err := http.Get("http://" + o.healthAddr + "/readyz"); err == nil {
			_ = response.Body.Close()
			if response.StatusCode == http.StatusOK {
				return
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("/readyz of the operator did not answer within a minute:\n%s", o.output)
		}
		time.Sleep(200 * time.Millisecond)
	}
}

func (o *operator) stop() {
	o.cancel()
	select {
	case status := <-o.done:
		o.done <- status
	case <-time.After(time.Minute):
	}
}

// spanCounter counts the spans that arrive at a collector stub.
type spanCounter struct {
	spans atomic.Int64
}

func (c *spanCounter) add(request *collectortrace.ExportTraceServiceRequest) {
	for _, resource := range request.GetResourceSpans() {
		for _, scope := range resource.GetScopeSpans() {
			c.spans.Add(int64(len(scope.GetSpans())))
		}
	}
}

// ServeHTTP answers what an OTLP exporter sends over HTTP.
func (c *spanCounter) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(r.Body)
	if err != nil || r.URL.Path != "/v1/traces" {
		http.Error(w, "not an export of traces", http.StatusBadRequest)
		return
	}
	var request collectortrace.ExportTraceServiceRequest
	if err := proto.Unmarshal(body, &request); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	c.add(&request)
	response, _ := proto.Marshal(&collectortrace.ExportTraceServiceResponse{})
	w.Header().Set("Content-Type", "application/x-protobuf")
	_, _ = w.Write(response)
}

type grpcSpanCounter struct {
	collectortrace.UnimplementedTraceServiceServer
	*spanCounter
}

// Export answers what an OTLP exporter sends over gRPC.
func (c grpcSpanCounter) Export(
	_ context.Context,
	request *collectortrace.ExportTraceServiceRequest,
) (*collectortrace.ExportTraceServiceResponse, error) {
	c.add(request)
	return &collectortrace.ExportTraceServiceResponse{}, nil
}

func TestOperator(t *testing.T) {
	testEnv := &envtest.Environment{
		CRDDirectoryPaths: []string{
			filepath.Join("config", "crd", "bases"),
			filepath.Join("test", "envtest", "harness", "testdata", "kubevirt"),
		},
		ErrorIfCRDPathMissing: true,
	}
	cfg, err := testEnv.Start()
	if err != nil {
		t.Fatalf("starting envtest failed: %v", err)
	}
	t.Cleanup(func() { _ = testEnv.Stop() })

	user, err := testEnv.AddUser(envtest.User{Name: "operator", Groups: []string{"system:masters"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	kubeconfigData, err := user.KubeConfig()
	if err != nil {
		t.Fatal(err)
	}
	kubeconfig := filepath.Join(t.TempDir(), "kubeconfig")
	if err := os.WriteFile(kubeconfig, kubeconfigData, 0o600); err != nil {
		t.Fatal(err)
	}

	c, err := client.New(cfg, client.Options{Scheme: scheme})
	if err != nil {
		t.Fatal(err)
	}

	t.Run("[CONF-004] started without --leader-elect, the operator creates no Lease", func(t *testing.T) {
		startOperator(t, kubeconfig)

		// The API server of envtest keeps Leases of its own, which carry this label. Every other Lease would come
		// from the operator.
		notAPIServer, err := labels.NewRequirement("apiserver.kubernetes.io/identity", selection.DoesNotExist, nil)
		if err != nil {
			t.Fatal(err)
		}
		// Leader election starts right after the manager does. Watch for a while, so that a Lease that is created
		// a moment after /readyz answers is seen too.
		for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(500 * time.Millisecond) {
			var leases coordinationv1.LeaseList
			if err := c.List(context.Background(), &leases,
				client.MatchingLabelsSelector{Selector: labels.NewSelector().Add(*notAPIServer)}); err != nil {
				t.Fatal(err)
			}
			for _, lease := range leases.Items {
				t.Fatalf("the Lease %s/%s exists", lease.Namespace, lease.Name)
			}
		}
	})

	t.Run("[INST-006] given the address of a collector, the operator sends its traces there", func(t *testing.T) {
		overHTTP := &spanCounter{}
		httpCollector := httptest.NewServer(overHTTP)
		defer httpCollector.Close()

		overGRPC := &spanCounter{}
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		grpcCollector := grpc.NewServer()
		collectortrace.RegisterTraceServiceServer(grpcCollector, grpcSpanCounter{spanCounter: overGRPC})
		go func() { _ = grpcCollector.Serve(listener) }()
		defer grpcCollector.Stop()

		startOperator(t, kubeconfig,
			"--otel-collector-address="+strings.TrimPrefix(httpCollector.URL, "http://"),
			"--otel-collector-grpc-address="+listener.Addr().String())

		// The operator records traces when it reconciles. Give it something to reconcile. The object does not
		// have to become a cluster.
		namespace := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "traces"}}
		if err := c.Create(context.Background(), namespace); err != nil {
			t.Fatal(err)
		}
		etcd := &kubernetesimalv1alpha1.Etcd{
			ObjectMeta: metav1.ObjectMeta{Namespace: namespace.Name, Name: "traces"},
			Spec: kubernetesimalv1alpha1.EtcdSpec{
				Version:  ptr.To("3.5.6"),
				Replicas: ptr.To(int32(1)),
				BootImage: &kubernetesimalv1alpha1.BootImage{
					PersistentVolumeClaim: &kubernetesimalv1alpha1.LocalPersistentVolumeClaimReference{
						Name: "missing",
					},
				},
				LoginPasswordSecretKeySelector: &corev1.SecretKeySelector{
					LocalObjectReference: corev1.LocalObjectReference{Name: "missing"},
					Key:                  "password",
				},
			},
		}
		if err := c.Create(context.Background(), etcd); err != nil {
			t.Fatal(err)
		}

		// Spans are sent in batches every few seconds.
		deadline := time.Now().Add(2 * time.Minute)
		for overHTTP.spans.Load() == 0 || overGRPC.spans.Load() == 0 {
			if time.Now().After(deadline) {
				t.Fatalf("within two minutes, %d spans arrived over HTTP and %d over gRPC, want some over each",
					overHTTP.spans.Load(), overGRPC.spans.Load())
			}
			time.Sleep(time.Second)
		}
	})
}

// TestLimitRequests checks that the operator keeps the client-side rate limit that controller-runtime applied before
// v0.18, whatever the configuration that controller-runtime loads says.
func TestLimitRequests(t *testing.T) {
	for _, loaded := range []rest.Config{{}, {QPS: -1}, {QPS: 5, Burst: 10}} {
		cfg := loaded
		limitRequests(&cfg)
		if cfg.QPS != 20 || cfg.Burst != 30 {
			t.Errorf("limitRequests(QPS %v, burst %v) = QPS %v, burst %v, want QPS 20, burst 30",
				loaded.QPS, loaded.Burst, cfg.QPS, cfg.Burst)
		}
	}
}
