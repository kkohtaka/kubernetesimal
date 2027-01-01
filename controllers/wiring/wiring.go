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

// Package wiring builds every controller of the operator and registers it with a manager. main.go gives it the real
// dependencies and the envtest harness its fakes, so that the envtest suites run the controllers as the operator does.
package wiring

import (
	"time"

	"go.opentelemetry.io/otel/trace"
	"k8s.io/utils/clock"
	ctrl "sigs.k8s.io/controller-runtime"

	"github.com/kkohtaka/kubernetesimal/apiserverclient"
	"github.com/kkohtaka/kubernetesimal/controller/expectations"
	"github.com/kkohtaka/kubernetesimal/controllers/cluster"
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
	"github.com/kkohtaka/kubernetesimal/workloadclient"
)

// CommandRunner runs commands in the virtual machines of etcd members and of worker nodes, as the controllers of both
// need it.
type CommandRunner interface {
	etcdnode.CommandRunner
	workernode.CommandRunner
}

// Dependencies are what the controllers reach outside the API server of the management cluster, and the settings
// that they are given.
type Dependencies struct {
	// TracerProvider gives each controller a tracer of its own name.
	TracerProvider trace.TracerProvider

	// CommandRunner runs commands in the virtual machines of etcd members and of worker nodes.
	CommandRunner CommandRunner
	// EtcdClient talks to etcd, for the controller and the prober of EtcdNode objects, the prober of Etcd objects, and
	// the checks of the controller of ControlPlane objects.
	EtcdClient etcdclient.Interface
	// APIServerClient talks to the API servers of control planes.
	APIServerClient apiserverclient.Interface
	// ControlPlaneWorkloadClients and WorkerNodeWorkloadClients reach the workload clusters for the controllers of
	// ControlPlane and of WorkerNode objects. Each controller has its own, as each keeps clients of its own.
	ControlPlaneWorkloadClients workloadclient.Interface
	WorkerNodeWorkloadClients   workloadclient.Interface
	// ManagementAddresses are the addresses of the management cluster. No add-on is installed while a range of a
	// control plane contains one of them (CP-163).
	ManagementAddresses managementaddress.Interface
	// ControlPlaneAddonSources replace the rendering of Cilium, the list of retired add-on objects, and the
	// configuration of the add-ons that the controller of ControlPlane objects embeds or builds. Only tests set it:
	// main.go leaves it nil.
	ControlPlaneAddonSources *controlplane.AddonSources
	// Clock is the clock of the controller of ControlPlane objects.
	Clock clock.PassiveClock

	// CertificateValidity is how long the leaf certificates of the etcd layer are valid, as --etcd-certificate-validity
	// gives it (ETCD-190). Zero means the default.
	CertificateValidity time.Duration
	// KeySize is the size in bits of the RSA private keys of etcd clusters, their members, and control planes. Zero
	// means the default of 4096 bits.
	KeySize int
}

// setupper is a controller or a prober that registers itself with a manager.
type setupper interface {
	SetupWithManager(mgr ctrl.Manager) error
}

// Register builds every controller and prober of the operator from deps and registers them with mgr, in order. When
// one cannot be registered, it returns whether that is a "controller" or a "prober", its kind, and the error.
func Register(mgr ctrl.Manager, deps Dependencies) (role, kind string, err error) {
	tracer := deps.TracerProvider.Tracer
	all := []struct {
		role, kind string
		setupper   setupper
	}{
		{"controller", "Etcd", &etcd.Reconciler{
			Client:   mgr.GetClient(),
			Scheme:   mgr.GetScheme(),
			Tracer:   tracer("etcd-controller"),
			Recorder: mgr.GetEventRecorder("etcd-controller"),
			KeySize:  deps.KeySize,

			CertificateValidity: deps.CertificateValidity,
		}},
		{"prober", "Etcd", &etcd.Prober{
			Client:   mgr.GetClient(),
			Scheme:   mgr.GetScheme(),
			Tracer:   tracer("etcd-prober"),
			Recorder: mgr.GetEventRecorder("etcd-prober"),

			EtcdClient: deps.EtcdClient,

			CertificateValidity: deps.CertificateValidity,
		}},
		{"controller", "EtcdNode", &etcdnode.Reconciler{
			Client: mgr.GetClient(),
			Scheme: mgr.GetScheme(),
			Tracer: tracer("etcdnode-controller"),

			CommandRunner: deps.CommandRunner,
			EtcdClient:    deps.EtcdClient,
			KeySize:       deps.KeySize,

			CertificateValidity: deps.CertificateValidity,
		}},
		{"prober", "EtcdNode", &etcdnode.Prober{
			Client: mgr.GetClient(),
			Scheme: mgr.GetScheme(),
			Tracer: tracer("etcdnode-prober"),

			EtcdClient: deps.EtcdClient,
		}},
		{"controller", "EtcdNodeSet", &etcdnodeset.Reconciler{
			Client: mgr.GetClient(),
			Scheme: mgr.GetScheme(),
			Tracer: tracer("etcdnodeset-reconciler"),
			Expectations: expectations.NewUIDTrackingControllerExpectations(
				expectations.NewControllerExpectations(),
			),
		}},
		{"controller", "EtcdNodeDeployment", &etcdnodedeployment.Reconciler{
			Client: mgr.GetClient(),
			Scheme: mgr.GetScheme(),
			Tracer: tracer("etcdnodedeployment-reconciler"),
		}},
		{"controller", "ControlPlane", &controlplane.Reconciler{
			Client:              mgr.GetClient(),
			Scheme:              mgr.GetScheme(),
			Tracer:              tracer("controlplane-controller"),
			Recorder:            mgr.GetEventRecorder("controlplane-controller"),
			KeySize:             deps.KeySize,
			APIServerClient:     deps.APIServerClient,
			EtcdClient:          deps.EtcdClient,
			WorkloadClients:     deps.ControlPlaneWorkloadClients,
			Clock:               deps.Clock,
			ManagementAddresses: deps.ManagementAddresses,
			CertificateValidity: deps.CertificateValidity,
			AddonSources:        deps.ControlPlaneAddonSources,
		}},
		{"controller", "NodePool", &nodepool.Reconciler{
			Client:   mgr.GetClient(),
			Scheme:   mgr.GetScheme(),
			Tracer:   tracer("nodepool-controller"),
			Recorder: mgr.GetEventRecorder("nodepool-controller"),
		}},
		{"controller", "WorkerNodeDeployment", &workernodedeployment.Reconciler{
			Client: mgr.GetClient(),
			Scheme: mgr.GetScheme(),
			Tracer: tracer("workernodedeployment-reconciler"),
		}},
		{"controller", "WorkerNodeSet", &workernodeset.Reconciler{
			Client: mgr.GetClient(),
			Scheme: mgr.GetScheme(),
			Tracer: tracer("workernodeset-reconciler"),
			Expectations: expectations.NewUIDTrackingControllerExpectations(
				expectations.NewControllerExpectations(),
			),
		}},
		{"controller", "WorkerNode", &workernode.Reconciler{
			Client:          mgr.GetClient(),
			Scheme:          mgr.GetScheme(),
			Tracer:          tracer("workernode-controller"),
			CommandRunner:   deps.CommandRunner,
			WorkloadClients: deps.WorkerNodeWorkloadClients,
		}},
		{"controller", "Cluster", &cluster.Reconciler{
			Client:   mgr.GetClient(),
			Scheme:   mgr.GetScheme(),
			Tracer:   tracer("cluster-controller"),
			Recorder: mgr.GetEventRecorder("cluster-controller"),
		}},
	}
	for _, c := range all {
		if err := c.setupper.SetupWithManager(mgr); err != nil {
			return c.role, c.kind, err
		}
	}
	return "", "", nil
}
