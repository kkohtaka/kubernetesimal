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

package controllers

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	. "github.com/onsi/ginkgo"
	. "github.com/onsi/gomega"
	"go.opentelemetry.io/otel/trace"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	kubevirtv1 "kubevirt.io/api/core/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
	logf "sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/controller/expectations"
	"github.com/kkohtaka/kubernetesimal/controllers/etcd"
	"github.com/kkohtaka/kubernetesimal/controllers/etcdnode"
	"github.com/kkohtaka/kubernetesimal/controllers/etcdnodedeployment"
	"github.com/kkohtaka/kubernetesimal/controllers/etcdnodeset"
	//+kubebuilder:scaffold:imports
)

// This suite runs every controller of the operator against the API server of envtest, wired as main.go wires them.
//
// envtest has no KubeVirt, no virtual machines, and no etcd. Three fakes stand in for them:
//
//   - kubeVirt plays the part of KubeVirt: it reports the VirtualMachineInstance objects that the operator creates
//     as running.
//   - machines is the command runner that the operator is given instead of SSH. It records the commands.
//   - etcdCluster is the etcd client that the operator is given. Tests decide what it answers.
//
// A fourth fake, writes, sits between the operator and the API server and lets a test make the operator's writes
// fail.
//
// What the fakes cannot show, such as a virtual machine that boots and an etcd that forms a cluster, is left to the
// end-to-end tests.

var (
	k8sClient client.Client
	testEnv   *envtest.Environment

	suiteCtx    context.Context
	suiteCancel context.CancelFunc

	kubeVirt    *fakeKubeVirt
	machines    *fakeCommandRunner
	etcdCluster *fakeEtcdClient
	writes      *fakeWriteFailures

	// stopManager stops the manager that runs the operator, and returns once it has stopped.
	stopManager func()

	// systemAuthority is a certificate authority that the operating system of the operator trusts in this suite.
	systemAuthority *certificateAuthority
)

func TestAPIs(t *testing.T) {
	RegisterFailHandler(Fail)

	// The operating system's pool of authorities is read once, the first time anything asks for it, so the authority
	// is made trusted before anything runs.
	var err error
	systemAuthority, err = newCertificateAuthority("system")
	if err != nil {
		t.Fatal(err)
	}
	bundle := filepath.Join(t.TempDir(), "system-authorities.pem")
	if err := os.WriteFile(bundle, systemAuthority.certificatePEM(), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SSL_CERT_FILE", bundle)

	RunSpecs(t, "Controller Suite")
}

var _ = BeforeSuite(func() {
	logf.SetLogger(zap.New(zap.WriteTo(GinkgoWriter), zap.UseDevMode(true)))

	suiteCtx, suiteCancel = context.WithCancel(context.Background())

	By("bootstrapping test environment")
	testEnv = &envtest.Environment{
		CRDDirectoryPaths: []string{
			filepath.Join("testdata", "config", "crd", "bases"),
			filepath.Join("testdata", "kubevirt"),
		},
		ErrorIfCRDPathMissing: true,
	}
	// envtest runs no namespace controller, so every Service that a test creates stays until the suite ends. The
	// default range of cluster addresses, a /24, runs out before the suite does.
	testEnv.ControlPlane.GetAPIServer().Configure().Set("service-cluster-ip-range", serviceNetwork)

	cfg, err := testEnv.Start()
	Expect(err).NotTo(HaveOccurred())
	Expect(cfg).NotTo(BeNil())

	scheme := runtime.NewScheme()
	Expect(clientgoscheme.AddToScheme(scheme)).To(Succeed())
	Expect(kubernetesimalv1alpha1.AddToScheme(scheme)).To(Succeed())
	Expect(kubevirtv1.AddToScheme(scheme)).To(Succeed())

	//+kubebuilder:scaffold:scheme

	k8sClient, err = client.New(cfg, client.Options{Scheme: scheme})
	Expect(err).NotTo(HaveOccurred())
	Expect(k8sClient).NotTo(BeNil())

	writes = newFakeWriteFailures()
	machines = newFakeCommandRunner()
	etcdCluster = newFakeEtcdClient()
	kubeVirt = newFakeKubeVirt()

	startManager()
}, 60)

// startManager starts a manager with every controller of the operator, wired as main.go wires them, and the fake
// KubeVirt. The fakes are kept from one manager to the next, so that a test can restart the operator without losing
// what the fakes recorded.
func startManager() {
	// The suite does not turn on the recovery of panics that main.go turns on, so that a panic in a reconciler
	// ends the suite, and every test shows that the operator does not panic.
	mgr, err := ctrl.NewManager(testEnv.Config, ctrl.Options{
		Scheme:         k8sClient.Scheme(),
		LeaderElection: false,
		Metrics:        metricsserver.Options{BindAddress: "0"},
		NewClient: func(config *rest.Config, options client.Options) (client.Client, error) {
			c, err := client.NewWithWatch(config, options)
			if err != nil {
				return nil, err
			}
			return interceptor.NewClient(c, writes.Funcs()), nil
		},
	})
	ExpectWithOffset(1, err).NotTo(HaveOccurred())

	kubeVirt.SetClient(mgr.GetClient())
	ExpectWithOffset(1, kubeVirt.SetupWithManager(mgr)).To(Succeed())

	tracer := trace.NewNoopTracerProvider().Tracer("test")

	// The operator creates RSA keys of 4096 bits for every Etcd object, which takes seconds each. The suite creates
	// so many Etcd objects that it uses keys of 2048 bits, which no test depends on.
	ExpectWithOffset(1, (&etcd.Reconciler{
		Client:  mgr.GetClient(),
		Scheme:  mgr.GetScheme(),
		Tracer:  tracer,
		KeySize: 2048,
	}).SetupWithManager(mgr)).To(Succeed())
	ExpectWithOffset(1, (&etcd.Prober{
		Client:     mgr.GetClient(),
		Scheme:     mgr.GetScheme(),
		Tracer:     tracer,
		EtcdClient: etcdCluster,
	}).SetupWithManager(mgr)).To(Succeed())
	ExpectWithOffset(1, (&etcdnode.Reconciler{
		Client:        mgr.GetClient(),
		Scheme:        mgr.GetScheme(),
		Tracer:        tracer,
		CommandRunner: machines,
		EtcdClient:    etcdCluster,
	}).SetupWithManager(mgr)).To(Succeed())
	ExpectWithOffset(1, (&etcdnode.Prober{
		Client:     mgr.GetClient(),
		Scheme:     mgr.GetScheme(),
		Tracer:     tracer,
		EtcdClient: etcdCluster,
	}).SetupWithManager(mgr)).To(Succeed())
	ExpectWithOffset(1, (&etcdnodeset.Reconciler{
		Client: mgr.GetClient(),
		Scheme: mgr.GetScheme(),
		Tracer: tracer,
		Expectations: expectations.NewUIDTrackingControllerExpectations(
			expectations.NewControllerExpectations(),
		),
	}).SetupWithManager(mgr)).To(Succeed())
	ExpectWithOffset(1, (&etcdnodedeployment.Reconciler{
		Client: mgr.GetClient(),
		Scheme: mgr.GetScheme(),
		Tracer: tracer,
	}).SetupWithManager(mgr)).To(Succeed())

	ctx, cancel := context.WithCancel(suiteCtx)
	done := make(chan struct{})
	stopManager = func() {
		cancel()
		<-done
	}
	go func() {
		defer GinkgoRecover()
		defer close(done)
		Expect(mgr.Start(ctx)).To(Succeed())
	}()
}

// restartManager stops the operator and starts it again, as a restart of its process does: nothing that it holds in
// memory is kept.
func restartManager() {
	stopManager()
	startManager()
}

var _ = AfterSuite(func() {
	By("stopping the controllers")
	stopManager()
	suiteCancel()

	By("tearing down the test environment")
	err := testEnv.Stop()
	Expect(err).NotTo(HaveOccurred())
})
