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
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	// Import all Kubernetes client auth plugins (e.g. Azure, GCP, OIDC, etc.)
	// to ensure that exec-entrypoint and run can make use of them.
	_ "k8s.io/client-go/plugin/pkg/client/auth"

	"go.opentelemetry.io/otel/trace"
	"k8s.io/apimachinery/pkg/runtime"
	utilruntime "k8s.io/apimachinery/pkg/util/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	"k8s.io/utils/clock"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/config"
	"sigs.k8s.io/controller-runtime/pkg/healthz"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"

	kubevirtv1 "kubevirt.io/api/core/v1"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/apiserverclient"
	"github.com/kkohtaka/kubernetesimal/controller/expectations"
	"github.com/kkohtaka/kubernetesimal/controllers/controlplane"
	"github.com/kkohtaka/kubernetesimal/controllers/etcd"
	"github.com/kkohtaka/kubernetesimal/controllers/etcdnode"
	"github.com/kkohtaka/kubernetesimal/controllers/etcdnodedeployment"
	"github.com/kkohtaka/kubernetesimal/controllers/etcdnodeset"
	"github.com/kkohtaka/kubernetesimal/controllers/nodepool"
	"github.com/kkohtaka/kubernetesimal/controllers/workernode"
	"github.com/kkohtaka/kubernetesimal/controllers/workernodedeployment"
	"github.com/kkohtaka/kubernetesimal/controllers/workernodeset"
	"github.com/kkohtaka/kubernetesimal/etcdclient"
	"github.com/kkohtaka/kubernetesimal/managementaddress"
	"github.com/kkohtaka/kubernetesimal/observability/tracing"
	"github.com/kkohtaka/kubernetesimal/pki"
	"github.com/kkohtaka/kubernetesimal/ssh"
	"github.com/kkohtaka/kubernetesimal/workloadclient"
	//+kubebuilder:scaffold:imports
)

var (
	scheme = runtime.NewScheme()

	setupLog = ctrl.Log.WithName("setup")
)

func init() {
	utilruntime.Must(clientgoscheme.AddToScheme(scheme))

	utilruntime.Must(kubernetesimalv1alpha1.AddToScheme(scheme))

	utilruntime.Must(kubevirtv1.AddToScheme(scheme))
	//+kubebuilder:scaffold:scheme
}

func main() {
	os.Exit(run(ctrl.SetupSignalHandler(), os.Args[1:], os.Stderr))
}

// settings are what the flags of the operator say.
type settings struct {
	metricsAddr            string
	probeAddr              string
	enableLeaderElection   bool
	otlpAddr, otlpGRPCAddr string
	zap                    zap.Options
	// etcdCertificateValidity is how long the leaf certificates of the etcd layer are valid (ETCD-190).
	etcdCertificateValidity time.Duration
}

// minEtcdCertificateValidity is the shortest validity that the operator accepts (ETCD-191).
const minEtcdCertificateValidity = 10 * time.Minute

// newFlagSet returns the flags of the operator, and the settings that parsing them fills in. The flag set writes its
// usage and its errors to output.
func newFlagSet(output io.Writer) (*flag.FlagSet, *settings) {
	s := &settings{
		zap: zap.Options{
			Development: true,
		},
	}
	fs := flag.NewFlagSet(os.Args[0], flag.ContinueOnError)
	fs.SetOutput(output)
	fs.StringVar(&s.metricsAddr, "metrics-bind-address", ":8080", "The address the metric endpoint binds to.")
	fs.StringVar(&s.probeAddr, "health-probe-bind-address", ":8081", "The address the probe endpoint binds to.")
	fs.BoolVar(&s.enableLeaderElection, "leader-elect", false,
		"Enable leader election for controller manager. "+
			"Enabling this will ensure there is only one active controller manager.")
	fs.StringVar(&s.otlpAddr, "otel-collector-address", "", "The address to send traces to over HTTP.")
	fs.StringVar(&s.otlpGRPCAddr, "otel-collector-grpc-address", "", "The address to send traces to over gRPC.")
	fs.DurationVar(&s.etcdCertificateValidity, "etcd-certificate-validity", pki.DefaultEtcdCertificateValidity,
		"How long the client certificates of etcd clusters, the serving and peer certificates of their members, and "+
			"the etcd client certificates of API servers are valid. They are replaced once less than a third of it "+
			"is left. At least "+
			minEtcdCertificateValidity.String()+".")
	s.zap.BindFlags(fs)
	// controller-runtime registers --kubeconfig on the command line of the process and reads it from there.
	if kubeconfig := flag.CommandLine.Lookup("kubeconfig"); kubeconfig != nil {
		fs.Var(kubeconfig.Value, kubeconfig.Name, kubeconfig.Usage)
		fs.Lookup(kubeconfig.Name).DefValue = kubeconfig.DefValue
	}
	return fs, s
}

// check checks what parsing cannot: that the validity is not shorter than minEtcdCertificateValidity (ETCD-191).
func (s *settings) check() error {
	if s.etcdCertificateValidity < minEtcdCertificateValidity {
		return fmt.Errorf("invalid value %q for flag -etcd-certificate-validity: it must be at least %v",
			s.etcdCertificateValidity, minEtcdCertificateValidity)
	}
	return nil
}

// The client-side rate limit of the requests to the API server: the limit of the Kubernetes controller manager, which
// controller-runtime applied by default before v0.18.
const (
	clientQPS   = 20
	clientBurst = 30
)

// limitRequests sets the client-side rate limit of cfg. controller-runtime now turns the client-side limit off by
// default and leaves the limiting to the API server, so the operator sets it explicitly to keep the earlier limit.
func limitRequests(cfg *rest.Config) {
	cfg.QPS = clientQPS
	cfg.Burst = clientBurst
}

// run parses args, the arguments of the operator without the name of the program, and runs the operator until ctx is
// done. It returns the status that the process exits with. The usage, errors of parsing, and logs go to stderr.
func run(ctx context.Context, args []string, stderr io.Writer) int {
	fs, s := newFlagSet(stderr)
	if err := fs.Parse(args); errors.Is(err, flag.ErrHelp) {
		return 0
	} else if err != nil {
		// The flag set has printed the error and the usage.
		return 2
	}
	if err := s.check(); err != nil {
		_, _ = fmt.Fprintln(stderr, err)
		return 2
	}

	s.zap.DestWriter = stderr
	ctrl.SetLogger(zap.New(zap.UseFlagOptions(&s.zap)))

	ctrlOpts := ctrl.Options{
		Scheme:                 scheme,
		Metrics:                metricsserver.Options{BindAddress: s.metricsAddr},
		HealthProbeBindAddress: s.probeAddr,
		LeaderElection:         s.enableLeaderElection,
		LeaderElectionID:       "b197ccb6.kkohtaka.org",
		// A writer of a status computes it from the object in the cache. The cache shows a writer's own last write
		// before the writer reads the object again, so that a server-side apply never sends a field of its own as
		// it was before that write, and a field that is set once, such as initialization.becameReady, stays set.
		Client: client.Options{Cache: &client.CacheOptions{EnableReadYourWritesConsistency: ptr.To(true)}},
		// A panic in a reconciler is logged and the object is tried again, instead of ending the operator for
		// every object.
		//
		// controller-runtime refuses a controller whose name a controller of any earlier manager of the process used.
		// The tests call run more than once in one process, and the names of the controllers are fixed, so the check
		// is skipped.
		Controller: config.Controller{RecoverPanic: ptr.To(true), SkipNameValidation: ptr.To(true)},
	}

	provider, err := tracing.NewTracerProvider(ctx, s.otlpAddr, s.otlpGRPCAddr)
	if err != nil {
		setupLog.Error(err, "unable to start trace provider")
		return 1
	}

	restConfig, err := ctrl.GetConfig()
	if err != nil {
		setupLog.Error(err, "unable to get the configuration for the API server")
		return 1
	}
	limitRequests(restConfig)

	mgr, err := ctrl.NewManager(restConfig, ctrlOpts)
	if err != nil {
		setupLog.Error(err, "unable to start manager")
		return 1
	}

	if err = (&etcd.Reconciler{
		Client:   mgr.GetClient(),
		Scheme:   mgr.GetScheme(),
		Tracer:   provider.Tracer("etcd-controller"),
		Recorder: mgr.GetEventRecorder("etcd-controller"),

		CertificateValidity: s.etcdCertificateValidity,
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "unable to create controller", "controller", "Etcd")
		return 1
	}
	if err = (&etcd.Prober{
		Client: mgr.GetClient(),
		Scheme: mgr.GetScheme(),
		Tracer: provider.Tracer("etcd-prober"),

		EtcdClient: etcdclient.New(),
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "unable to create prober", "prober", "Etcd")
		return 1
	}
	if err = (&etcdnode.Reconciler{
		Client: mgr.GetClient(),
		Scheme: mgr.GetScheme(),
		Tracer: provider.Tracer("etcdnode-controller"),

		CommandRunner: ssh.NewRunner(),
		EtcdClient:    etcdclient.New(),

		CertificateValidity: s.etcdCertificateValidity,
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "unable to create controller", "controller", "EtcdNode")
		return 1
	}
	if err = (&etcdnode.Prober{
		Client: mgr.GetClient(),
		Scheme: mgr.GetScheme(),
		Tracer: provider.Tracer("etcdnode-prober"),

		EtcdClient: etcdclient.New(),
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "unable to create prober", "prober", "EtcdNode")
		return 1
	}
	if err = (&etcdnodeset.Reconciler{
		Client: mgr.GetClient(),
		Scheme: mgr.GetScheme(),
		Tracer: provider.Tracer("etcdnodeset-reconciler"),
		Expectations: expectations.NewUIDTrackingControllerExpectations(
			expectations.NewControllerExpectations(),
		),
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "unable to create controller", "controller", "EtcdNodeSet")
		return 1
	}
	if err = (&etcdnodedeployment.Reconciler{
		Client: mgr.GetClient(),
		Scheme: mgr.GetScheme(),
		Tracer: provider.Tracer("etcdnodedeployment-reconciler"),
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "unable to create controller", "controller", "EtcdNodeDeployment")
		return 1
	}
	if err = (&controlplane.Reconciler{
		Client:          mgr.GetClient(),
		Scheme:          mgr.GetScheme(),
		Tracer:          provider.Tracer("controlplane-controller"),
		Recorder:        mgr.GetEventRecorder("controlplane-controller"),
		APIServerClient: apiserverclient.New(),
		WorkloadClients: workloadclient.New(),
		Clock:           clock.RealClock{},
		// No add-on is installed while a range of a control plane contains one of these (CP-163).
		ManagementAddresses: managementaddress.New(),
		CertificateValidity: s.etcdCertificateValidity,
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "unable to create controller", "controller", "ControlPlane")
		return 1
	}
	if name, err := setupNodePoolControllers(mgr, provider); err != nil {
		setupLog.Error(err, "unable to create controller", "controller", name)
		return 1
	}
	//+kubebuilder:scaffold:builder

	if err := mgr.AddHealthzCheck("healthz", healthz.Ping); err != nil {
		setupLog.Error(err, "unable to set up health check")
		return 1
	}
	if err := mgr.AddReadyzCheck("readyz", healthz.Ping); err != nil {
		setupLog.Error(err, "unable to set up ready check")
		return 1
	}

	setupLog.Info("starting manager")
	if err := mgr.Start(ctx); err != nil {
		setupLog.Error(err, "problem running manager")
		return 1
	}
	return 0
}

// setupNodePoolControllers starts the controllers of node pools: NodePool and its internal kinds. It returns the kind
// of the controller that could not be created, and the error.
func setupNodePoolControllers(mgr ctrl.Manager, provider trace.TracerProvider) (string, error) {
	if err := (&nodepool.Reconciler{
		Client:   mgr.GetClient(),
		Scheme:   mgr.GetScheme(),
		Tracer:   provider.Tracer("nodepool-controller"),
		Recorder: mgr.GetEventRecorder("nodepool-controller"),
	}).SetupWithManager(mgr); err != nil {
		return "NodePool", err
	}
	if err := (&workernodedeployment.Reconciler{
		Client: mgr.GetClient(),
		Scheme: mgr.GetScheme(),
		Tracer: provider.Tracer("workernodedeployment-reconciler"),
	}).SetupWithManager(mgr); err != nil {
		return "WorkerNodeDeployment", err
	}
	if err := (&workernodeset.Reconciler{
		Client: mgr.GetClient(),
		Scheme: mgr.GetScheme(),
		Tracer: provider.Tracer("workernodeset-reconciler"),
		Expectations: expectations.NewUIDTrackingControllerExpectations(
			expectations.NewControllerExpectations(),
		),
	}).SetupWithManager(mgr); err != nil {
		return "WorkerNodeSet", err
	}
	if err := (&workernode.Reconciler{
		Client:          mgr.GetClient(),
		Scheme:          mgr.GetScheme(),
		Tracer:          provider.Tracer("workernode-controller"),
		CommandRunner:   ssh.NewRunner(),
		WorkloadClients: workloadclient.New(),
	}).SetupWithManager(mgr); err != nil {
		return "WorkerNode", err
	}
	return "", nil
}
