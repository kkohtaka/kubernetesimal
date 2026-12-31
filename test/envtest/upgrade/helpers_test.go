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

package upgrade

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"sync"

	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	kubevirtv1 "kubevirt.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
)

// The scenarios of the package generate, by the names of their namespaces.
const (
	clusterNone = "cluster-none"
	clusterAll  = "cluster-all"
	layersNone  = "layers-none"
	layersAll   = "layers-all"
)

// scenarios are all of them: with a Cluster object and with the layers alone, each with every optional field of the
// previous release set and with none of them set.
var scenarios = []string{clusterNone, clusterAll, layersNone, layersAll}

// apiServerVersion is the version that the fake API servers answer with, the version of the stored control planes.
const apiServerVersion = "v1.37.0"

// answering holds the URLs of the API servers that answer.
var answering = struct {
	sync.Mutex
	servers map[string]bool
}{servers: map[string]bool{}}

// answerAPIServer makes the API server of a control plane present the serving certificate of its Secret and answer
// that it is ready.
func answerAPIServer(ctx context.Context, cp *kubernetesimalv1alpha1.ControlPlane) {
	server := fmt.Sprintf("https://%s-apiserver.%s.svc:6443", cp.Name, cp.Namespace)
	secret := harness.WaitForSecret(ctx, cp.Namespace, cp.Name+"-apiserver-tls")
	certificate, err := tls.X509KeyPair(secret.Data[corev1.TLSCertKey], secret.Data[corev1.TLSPrivateKeyKey])
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
	harness.APIServers.Present(server, certificate)
	answering.Lock()
	answering.servers[server] = true
	answering.Unlock()
	harness.APIServers.AnswerReady(func(server string) bool {
		answering.Lock()
		defer answering.Unlock()
		return answering.servers[server]
	})
	harness.APIServers.AnswerVersion(func(server string) (string, error) {
		answering.Lock()
		defer answering.Unlock()
		if answering.servers[server] {
			return apiServerVersion, nil
		}
		return harness.NoVersion(server)
	})
}

// set is what UPG-012 keeps of an EtcdNodeSet or a WorkerNodeSet.
type set struct {
	UID      types.UID
	Replicas int32
}

// machines are the sets, the members and nodes, and the virtual machines of a namespace, by kind and name.
type machines struct {
	Sets  map[string]set
	Nodes map[string]types.UID
	VMs   map[string]types.UID
}

// machinesOf returns a function that reads the machines of a namespace.
func machinesOf(ctx context.Context, namespace string) func() (machines, error) {
	return func() (machines, error) {
		m := machines{Sets: map[string]set{}, Nodes: map[string]types.UID{}, VMs: map[string]types.UID{}}
		var etcdSets kubernetesimalv1alpha1.EtcdNodeSetList
		if err := harness.K8sClient.List(ctx, &etcdSets, client.InNamespace(namespace)); err != nil {
			return m, err
		}
		for _, s := range etcdSets.Items {
			m.Sets["EtcdNodeSet/"+s.Name] = set{UID: s.UID, Replicas: ptrValue(s.Spec.Replicas)}
		}
		var workerSets kubernetesimalv1alpha1.WorkerNodeSetList
		if err := harness.K8sClient.List(ctx, &workerSets, client.InNamespace(namespace)); err != nil {
			return m, err
		}
		for _, s := range workerSets.Items {
			m.Sets["WorkerNodeSet/"+s.Name] = set{UID: s.UID, Replicas: ptrValue(s.Spec.Replicas)}
		}
		var etcdNodes kubernetesimalv1alpha1.EtcdNodeList
		if err := harness.K8sClient.List(ctx, &etcdNodes, client.InNamespace(namespace)); err != nil {
			return m, err
		}
		for _, n := range etcdNodes.Items {
			m.Nodes["EtcdNode/"+n.Name] = n.UID
		}
		var workerNodes kubernetesimalv1alpha1.WorkerNodeList
		if err := harness.K8sClient.List(ctx, &workerNodes, client.InNamespace(namespace)); err != nil {
			return m, err
		}
		for _, n := range workerNodes.Items {
			m.Nodes["WorkerNode/"+n.Name] = n.UID
		}
		var vmis kubevirtv1.VirtualMachineInstanceList
		if err := harness.K8sClient.List(ctx, &vmis, client.InNamespace(namespace)); err != nil {
			return m, err
		}
		for _, v := range vmis.Items {
			m.VMs[v.Name] = v.UID
		}
		return m, nil
	}
}

func ptrValue(p *int32) int32 {
	if p == nil {
		return -1
	}
	return *p
}

// publicKinds are the four kinds of the scope of the specification of upgrades.
var publicKinds = []string{"Cluster", "Etcd", "ControlPlane", "NodePool"}

// internalKinds are the internal kinds of the operator.
var internalKinds = []string{
	"EtcdNodeDeployment", "EtcdNodeSet", "EtcdNode", "WorkerNodeDeployment", "WorkerNodeSet", "WorkerNode",
}

// specState is what UPG-003 keeps of an object: its spec, as JSON, and its generation.
type specState struct {
	Spec       string
	Generation int64
}

// listOf lists the objects of a kind of the operator in a namespace.
func listOf(ctx context.Context, namespace, kind string) ([]unstructured.Unstructured, error) {
	var list unstructured.UnstructuredList
	list.SetGroupVersionKind(kubernetesimalv1alpha1.GroupVersion.WithKind(kind + "List"))
	err := harness.K8sClient.List(ctx, &list, client.InNamespace(namespace))
	return list.Items, err
}

// specsOf returns a function that reads the spec and the generation of every object of the four kinds of the scope in
// a namespace, by kind and name.
func specsOf(ctx context.Context, namespace string) func() (map[string]specState, error) {
	return func() (map[string]specState, error) {
		specs := map[string]specState{}
		for _, kind := range publicKinds {
			items, err := listOf(ctx, namespace, kind)
			if err != nil {
				return nil, err
			}
			for _, item := range items {
				spec, err := json.Marshal(item.Object["spec"])
				if err != nil {
					return nil, err
				}
				specs[kind+"/"+item.GetName()] = specState{Spec: string(spec), Generation: item.GetGeneration()}
			}
		}
		return specs, nil
	}
}

// conditionsObserved returns a function that returns an error unless every condition of every object of the four
// kinds of the scope in a namespace is for the generation of its object, and the conditions that say that an object
// is ready or available are True, but Ready of a Cluster object without a node pool, which has no node for the Pods
// of the add-ons.
func conditionsObserved(ctx context.Context, namespace string) func() error {
	return func() error {
		for _, kind := range publicKinds {
			items, err := listOf(ctx, namespace, kind)
			if err != nil {
				return err
			}
			for _, item := range items {
				var status struct {
					Conditions []metav1.Condition `json:"conditions"`
				}
				data, err := json.Marshal(item.Object["status"])
				if err != nil {
					return err
				}
				if err := json.Unmarshal(data, &status); err != nil {
					return err
				}
				if len(status.Conditions) == 0 {
					return fmt.Errorf("%s %s has no conditions", kind, item.GetName())
				}
				for _, c := range status.Conditions {
					if c.ObservedGeneration != item.GetGeneration() {
						return fmt.Errorf("the condition %s of %s %s is for the generation %d, not %d", c.Type, kind,
							item.GetName(), c.ObservedGeneration, item.GetGeneration())
					}
				}
				for _, conditionType := range []string{"Ready", "Available"} {
					c := meta.FindStatusCondition(status.Conditions, conditionType)
					if c == nil || c.Status == metav1.ConditionTrue {
						continue
					}
					pools, _, _ := unstructured.NestedSlice(item.Object, "spec", "nodePools")
					if kind == "Cluster" && conditionType == "Ready" && len(pools) == 0 {
						continue
					}
					return fmt.Errorf("the condition %s of %s %s is %s: %s", conditionType, kind, item.GetName(),
						c.Status, c.Message)
				}
			}
		}
		return nil
	}
}

// commandsSince returns the commands that the operator ran on any machine after the first count.
func commandsSince(count int) []string {
	calls := harness.Machines.Calls()
	var commands []string
	for _, call := range calls[count:] {
		commands = append(commands, call.Address+": "+call.Command)
	}
	return commands
}
