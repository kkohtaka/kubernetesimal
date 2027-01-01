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

package endpointslice

import (
	"reflect"
	"testing"

	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	"k8s.io/utils/ptr"
)

func endpoint(pod string, terminating *bool, addresses ...string) discoveryv1.Endpoint {
	e := discoveryv1.Endpoint{
		Addresses:  addresses,
		Conditions: discoveryv1.EndpointConditions{Terminating: terminating},
	}
	if pod != "" {
		e.TargetRef = &corev1.ObjectReference{Kind: "Pod", Name: pod, Namespace: "default"}
	}
	return e
}

func TestReplicasAreThePodsOfTheEndpoints(t *testing.T) {
	slices := []discoveryv1.EndpointSlice{
		{Endpoints: []discoveryv1.Endpoint{
			endpoint("cp-apiserver-7d9f-b", nil, "10.244.0.12"),
			endpoint("cp-apiserver-6c4a-a", ptr.To(true), "10.244.0.11"),
			endpoint("", nil, "10.244.0.99"),
		}},
		{Endpoints: []discoveryv1.Endpoint{
			endpoint("cp-apiserver-7d9f-c", ptr.To(false), "10.244.0.13", "10.244.0.14"),
			// The same Pod in a second slice, as while the controller moves endpoints between slices.
			endpoint("cp-apiserver-7d9f-b", ptr.To(true), "10.244.0.12"),
			{Addresses: []string{"10.244.0.98"}, TargetRef: &corev1.ObjectReference{Kind: "Node", Name: "n"}},
			endpoint("cp-apiserver-7d9f-d", nil),
		}},
	}
	want := []Replica{
		{Pod: "cp-apiserver-6c4a-a", Address: "10.244.0.11", Terminating: true},
		{Pod: "cp-apiserver-7d9f-b", Address: "10.244.0.12", Terminating: true},
		{Pod: "cp-apiserver-7d9f-c", Address: "10.244.0.13"},
	}
	if got := Replicas(slices); !reflect.DeepEqual(got, want) {
		t.Errorf("the replicas are\n%+v\nwant\n%+v", got, want)
	}
	if got := Replicas(nil); len(got) != 0 {
		t.Errorf("no slice gives the replicas %+v", got)
	}
}

func TestAllListedComparesThePodsThatAreNotTerminatingWithTheReplicasOfTheDeployment(t *testing.T) {
	running := Replica{Pod: "a", Address: "10.0.0.1"}
	other := Replica{Pod: "b", Address: "10.0.0.2"}
	stopping := Replica{Pod: "c", Address: "10.0.0.3", Terminating: true}
	for _, tc := range []struct {
		name     string
		replicas []Replica
		status   int32
		want     bool
	}{
		{name: "every replica listed", replicas: []Replica{running, other}, status: 2, want: true},
		{name: "every replica listed, and one stopping", replicas: []Replica{running, stopping, other}, status: 2,
			want: true},
		{name: "a replica without an address yet, hidden by one stopping", replicas: []Replica{running, stopping},
			status: 2},
		{name: "a replica without an address yet", replicas: []Replica{running}, status: 2},
		{name: "more replicas listed than the Deployment has", replicas: []Replica{running, other}, status: 1},
		{name: "no replica", status: 0, want: true},
		{name: "only one stopping", replicas: []Replica{stopping}, status: 0, want: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := AllListed(tc.replicas, tc.status); got != tc.want {
				t.Errorf("AllListed = %t, want %t", got, tc.want)
			}
		})
	}
}
