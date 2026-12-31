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

// Package harness runs every controller of the operator against the API server of envtest, registered by the package
// wiring as main.go registers them, for the envtest suites under test/envtest.
//
// envtest has no KubeVirt, no virtual machines, no etcd, and no API server of a control plane. Four fakes stand in
// for them:
//
//   - KubeVirt plays the part of KubeVirt: it reports the VirtualMachineInstance objects that the operator creates
//     as running.
//   - Machines is the command runner that the operator is given instead of SSH. It records the commands.
//   - EtcdCluster is the etcd client that the operator is given. Tests decide what it answers.
//   - APIServers is the client of the API servers of control planes that the operator is given. Tests decide what
//     it answers.
//
// A fifth fake, Writes, sits between the operator and the API server and lets a test make the operator's writes
// fail. A sixth, GarbageCollector, finishes the deletions of Deployments in the foreground, which the garbage collector
// of Kubernetes would finish once their Pods are gone. A seventh, Clock, is the clock that the control plane reconciler
// is given. It runs as the real clock does, until a test moves it forward. An eighth, WorkloadClusters, stands in for
// the workload clusters of control planes with a second API server of envtest. A ninth, ManagementAddresses, gives the
// control plane reconciler the addresses of the management cluster that a test chooses.
//
// What the fakes cannot show, such as a virtual machine that boots and an etcd that forms a cluster, is left to the
// end-to-end tests.
//
// Each suite is a package of its own, so that go test runs the suites in parallel. Each starts its own envtest and
// its own operator, and has its own fakes.
package harness

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
	"go.opentelemetry.io/otel/trace/noop"
	k8sruntime "k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	"k8s.io/utils/ptr"
	kubevirtv1 "kubevirt.io/api/core/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/config"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
	logf "sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/controllers/controlplane"
	"github.com/kkohtaka/kubernetesimal/controllers/wiring"
	//+kubebuilder:scaffold:imports
)

var (
	K8sClient client.Client
	TestEnv   *envtest.Environment

	suiteCtx    context.Context
	suiteCancel context.CancelFunc

	KubeVirt    *FakeKubeVirt
	Machines    *FakeCommandRunner
	EtcdCluster *FakeEtcdClient
	APIServers  *FakeAPIServer
	Writes      *FakeWriteFailures
	// GarbageCollector finishes the deletions of Deployments in the foreground.
	GarbageCollector *FakeGarbageCollector
	// Clock is the clock of the control plane reconciler, which a test may move forward.
	Clock *FakeClock
	// WorkloadClusters are the workload clusters of the control planes.
	WorkloadClusters *FakeWorkloadClusters
	// ManagementAddresses are the addresses of the management cluster that the control plane reconciler sees.
	ManagementAddresses *FakeManagementAddresses

	// OperatorErrors records the errors that the operator logs.
	OperatorErrors = &ErrorRecorder{}

	// stopManager stops the manager that runs the operator, and returns once it has stopped.
	stopManager func()

	// SystemAuthority is a certificate authority that the operating system of the operator trusts in this suite.
	SystemAuthority *CertificateAuthority

	// certificateValidity is the validity that the reconcilers are given, as main.go gives them the value of
	// --etcd-certificate-validity. Zero gives them none, which means the default of 365 days.
	certificateValidity time.Duration

	// addonSources replace the rendering of Cilium, the list of retired add-on objects, and the configuration of the
	// add-ons that the control plane reconciler embeds or builds, as a later release of the operator would bring other ones. Nil gives the embedded ones, as
	// main.go does.
	addonSources *controlplane.AddonSources
)

// startManager starts a manager with every controller of the operator, wired as main.go wires them, and the fake
// KubeVirt. The fakes are kept from one manager to the next, so that a test can restart the operator without losing
// what the fakes recorded.
func startManager() {
	stopManager = runManager(newManager(managerOptions{}))
}

// managerOptions are what tells the managers of the harness apart.
type managerOptions struct {
	// leaderElectionNamespace, when it is not empty, turns on the leader election of main.go, with the Lease in this
	// namespace.
	leaderElectionNamespace string
	// onWrite, when it is not nil, is told of every write of the operator to the API server of the management
	// cluster, before it is made.
	onWrite func(what string)
}

// newManager returns a manager with every controller of the operator, wired as main.go wires them, and the fakes that
// run as controllers.
func newManager(options managerOptions) ctrl.Manager {
	// The suite does not turn on the recovery of panics that main.go turns on, so that a panic in a reconciler
	// ends the suite, and every test shows that the operator does not panic.
	mgr, err := ctrl.NewManager(TestEnv.Config, ctrl.Options{
		Scheme:                  K8sClient.Scheme(),
		LeaderElection:          options.leaderElectionNamespace != "",
		LeaderElectionID:        OperatorLeaderElectionID,
		LeaderElectionNamespace: options.leaderElectionNamespace,
		Metrics:                 metricsserver.Options{BindAddress: "0"},
		// controller-runtime refuses a controller whose name a controller of any earlier manager of the process
		// used, and a test may restart the operator.
		Controller: config.Controller{SkipNameValidation: ptr.To(true)},
		// As main.go sets it.
		Client: client.Options{Cache: &client.CacheOptions{EnableReadYourWritesConsistency: ptr.To(true)}},
		NewClient: func(config *rest.Config, opts client.Options) (client.Client, error) {
			c, err := client.NewWithWatch(config, opts)
			if err != nil {
				return nil, err
			}
			c = interceptor.NewClient(c, Writes.Funcs())
			if options.onWrite != nil {
				c = interceptor.NewClient(c, recordingWrites(options.onWrite))
			}
			return c, nil
		},
	})
	gomega.ExpectWithOffset(2, err).NotTo(gomega.HaveOccurred())

	if options.onWrite == nil {
		KubeVirt.SetClient(mgr.GetClient())
	} else {
		// The fake KubeVirt writes through the client of the test, so that only the operator's writes are recorded,
		// and two managers that record their writes do not share the client of one of them.
		KubeVirt.SetClient(K8sClient)
	}
	gomega.ExpectWithOffset(2, KubeVirt.SetupWithManager(mgr)).To(gomega.Succeed())
	gomega.ExpectWithOffset(2, GarbageCollector.SetupWithManager(mgr)).To(gomega.Succeed())

	// The operator creates RSA keys of 4096 bits for every Etcd and ControlPlane object, which takes seconds each. The
	// suite creates so many of them that it uses keys of 2048 bits, which no test depends on.
	role, kind, err := wiring.Register(mgr, wiring.Dependencies{
		TracerProvider:              noop.NewTracerProvider(),
		CommandRunner:               Machines,
		EtcdClient:                  EtcdCluster,
		APIServerClient:             APIServers,
		ControlPlaneWorkloadClients: WorkloadClusters,
		WorkerNodeWorkloadClients:   WorkloadClusters.As(WorkerNodeCaller),
		ManagementAddresses:         ManagementAddresses,
		Clock:                       Clock,
		CertificateValidity:         certificateValidity,
		KeySize:                     2048,
		ControlPlaneAddonSources:    addonSources,
	})
	gomega.ExpectWithOffset(2, err).NotTo(gomega.HaveOccurred(), "unable to create %s %s", role, kind)
	return mgr
}

// runManager starts a manager and returns the function that stops it and returns once it has stopped.
func runManager(mgr ctrl.Manager) (stop func()) {
	ctx, cancel := context.WithCancel(suiteCtx)
	done := make(chan struct{})
	go func() {
		defer ginkgo.GinkgoRecover()
		defer close(done)
		gomega.Expect(mgr.Start(ctx)).To(gomega.Succeed())
	}()
	return func() {
		cancel()
		<-done
	}
}

// recordingWrites tells onWrite of every write that a client makes.
func recordingWrites(onWrite func(what string)) interceptor.Funcs {
	return interceptor.Funcs{
		Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
			onWrite(describeWrite("Create", obj))
			return c.Create(ctx, obj, opts...)
		},
		Update: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
			onWrite(describeWrite("Update", obj))
			return c.Update(ctx, obj, opts...)
		},
		Patch: func(
			ctx context.Context, c client.WithWatch, obj client.Object, patch client.Patch, opts ...client.PatchOption,
		) error {
			onWrite(describeWrite("Patch", obj))
			return c.Patch(ctx, obj, patch, opts...)
		},
		Apply: func(
			ctx context.Context, c client.WithWatch, obj k8sruntime.ApplyConfiguration, opts ...client.ApplyOption,
		) error {
			namespace, name, kind, _ := applyTarget(obj)
			onWrite(fmt.Sprintf("Apply %s %s/%s", kind, namespace, name))
			return c.Apply(ctx, obj, opts...)
		},
		Delete: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
			onWrite(describeWrite("Delete", obj))
			return c.Delete(ctx, obj, opts...)
		},
		DeleteAllOf: func(
			ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.DeleteAllOfOption,
		) error {
			onWrite(describeWrite("DeleteAllOf", obj))
			return c.DeleteAllOf(ctx, obj, opts...)
		},
		SubResourceCreate: func(
			ctx context.Context, c client.Client, subResource string, obj, subResourceObj client.Object,
			opts ...client.SubResourceCreateOption,
		) error {
			onWrite(describeWrite("Create "+subResource+" of", obj))
			return c.SubResource(subResource).Create(ctx, obj, subResourceObj, opts...)
		},
		SubResourceUpdate: func(
			ctx context.Context, c client.Client, subResource string, obj client.Object,
			opts ...client.SubResourceUpdateOption,
		) error {
			onWrite(describeWrite("Update "+subResource+" of", obj))
			return c.SubResource(subResource).Update(ctx, obj, opts...)
		},
		SubResourcePatch: func(
			ctx context.Context, c client.Client, subResource string, obj client.Object, patch client.Patch,
			opts ...client.SubResourcePatchOption,
		) error {
			onWrite(describeWrite("Patch "+subResource+" of", obj))
			return c.SubResource(subResource).Patch(ctx, obj, patch, opts...)
		},
		SubResourceApply: func(
			ctx context.Context, c client.Client, subResource string, obj k8sruntime.ApplyConfiguration,
			opts ...client.SubResourceApplyOption,
		) error {
			namespace, name, kind, _ := applyTarget(obj)
			onWrite(fmt.Sprintf("Apply %s of %s %s/%s", subResource, kind, namespace, name))
			return c.SubResource(subResource).Apply(ctx, obj, opts...)
		},
	}
}

// RestartManager stops the operator and starts it again, as a restart of its process does: nothing that it holds in
// memory is kept.
func RestartManager() {
	stopManager()
	startManager()
}

// RestartManagerWithValidity restarts the operator as RestartManager does, with a validity of the certificates of the
// etcd layer, the client certificates and those of members, as --etcd-certificate-validity gives it. Unlike the flag, it may be shorter than ten minutes, so that a
// test sees certificates become due within its timeouts. Zero restarts it with the default of 365 days. The validity
// stays until a test restarts the operator with another one.
func RestartManagerWithValidity(validity time.Duration) {
	stopManager()
	certificateValidity = validity
	startManager()
}

// RestartManagerWithAddonSources restarts the operator as RestartManager does, with a rendering of Cilium, a list of
// retired add-on objects, or a configuration of the add-ons in place of those that the operator embeds or builds, as a
// release of the operator with other ones would start (CP-193, CP-207, CP-208). A nil field of sources, or nil sources, gives the embedded one. The sources stay until a
// test restarts the operator with other ones.
func RestartManagerWithAddonSources(sources *controlplane.AddonSources) {
	stopManager()
	addonSources = sources
	startManager()
}

// StopManager stops the operator, as the end of its process does, and returns once it has stopped. A test that calls
// it calls StartManager before it ends, as an upgrade of the operator starts the new version.
func StopManager() {
	stopManager()
}

// StartManager starts the operator again after StopManager.
func StartManager() {
	startManager()
}

// Run runs the specs of a suite against an operator of its own, which it starts before the first spec and stops
// after the last one. A suite calls it from its only test function.
func Run(t *testing.T, description string) {
	gomega.RegisterFailHandler(ginkgo.Fail)

	// The operating system's pool of authorities is read once, the first time anything asks for it, so the authority
	// is made trusted before anything runs.
	var err error
	SystemAuthority, err = NewCertificateAuthority("system")
	if err != nil {
		t.Fatal(err)
	}
	bundle := filepath.Join(t.TempDir(), "system-authorities.pem")
	if err := os.WriteFile(bundle, SystemAuthority.CertificatePEM(), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SSL_CERT_FILE", bundle)

	ginkgo.BeforeSuite(setUp)
	ginkgo.AfterSuite(tearDown)
	ginkgo.RunSpecs(t, description)
}

// testdata returns the path of the directory testdata next to this file, whichever package the suite runs in.
func testdata(elem ...string) string {
	_, file, _, ok := runtime.Caller(0)
	gomega.Expect(ok).To(gomega.BeTrue())
	return filepath.Join(append([]string{filepath.Dir(file), "testdata"}, elem...)...)
}

func setUp() {
	logf.SetLogger(OperatorErrors.Wrap(zap.New(zap.WriteTo(ginkgo.GinkgoWriter), zap.UseDevMode(true))))

	suiteCtx, suiteCancel = context.WithCancel(context.Background())

	ginkgo.By("bootstrapping test environment")
	TestEnv = &envtest.Environment{
		CRDDirectoryPaths: []string{
			testdata("config", "crd", "bases"),
			testdata("kubevirt"),
		},
		ErrorIfCRDPathMissing: true,
	}
	// envtest runs no namespace controller, so every Service that a test creates stays until the suite ends. The
	// default range of cluster addresses, a /24, runs out before the suite does.
	TestEnv.ControlPlane.GetAPIServer().Configure().Set("service-cluster-ip-range", serviceNetwork)
	// envtest runs no controller that removes the finalizer kubernetes.io/pvc-protection from a PersistentVolumeClaim
	// once no Pod uses it, and runs no Pods, so a claim that the operator deletes would never go. The admission plugin
	// that adds the finalizer is turned off, next to the one that envtest turns off by default.
	TestEnv.ControlPlane.GetAPIServer().Configure().
		Set("disable-admission-plugins", "ServiceAccount", "StorageObjectInUseProtection")

	cfg, err := TestEnv.Start()
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	gomega.Expect(cfg).NotTo(gomega.BeNil())

	scheme := k8sruntime.NewScheme()
	gomega.Expect(clientgoscheme.AddToScheme(scheme)).To(gomega.Succeed())
	gomega.Expect(kubernetesimalv1alpha1.AddToScheme(scheme)).To(gomega.Succeed())
	gomega.Expect(kubevirtv1.AddToScheme(scheme)).To(gomega.Succeed())

	//+kubebuilder:scaffold:scheme

	K8sClient, err = client.New(cfg, client.Options{Scheme: scheme})
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	gomega.Expect(K8sClient).NotTo(gomega.BeNil())

	Writes = newFakeWriteFailures()
	Machines = newFakeCommandRunner()
	EtcdCluster = newFakeEtcdClient()
	APIServers = newFakeAPIServer()
	Clock = newFakeClock()
	KubeVirt = newFakeKubeVirt()
	GarbageCollector = newFakeGarbageCollector()
	WorkloadClusters = newFakeWorkloadClusters()
	ManagementAddresses = &FakeManagementAddresses{}

	startManager()
}

func tearDown() {
	ginkgo.By("stopping the controllers")
	stopManager()
	suiteCancel()

	ginkgo.By("tearing down the test environment")
	err := TestEnv.Stop()
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	WorkloadClusters.stop()
}
