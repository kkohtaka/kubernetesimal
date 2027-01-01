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

import discoveryv1 "k8s.io/api/discovery/v1"

// Replica is a Pod that an endpoint of an EndpointSlice refers to.
type Replica struct {
	// Pod is the name of the Pod.
	Pod string
	// Address is the first address of the endpoint.
	Address string
	// Terminating says that an endpoint of the Pod has the condition terminating.
	Terminating bool
}

// Replicas returns the Pods that the endpoints of the slices refer to, once each, in the order of their names. An
// endpoint that refers to no Pod, or has no address, is left out. A Pod that two slices list is terminating when one
// of them says so, and has the address of the first.
func Replicas(slices []discoveryv1.EndpointSlice) []Replica { return nil }

// AllListed reports whether the replicas that are not terminating are as many as the replicas of a Deployment,
// status.replicas, which counts the Pods that are not terminating, also those that have no address yet and so are in
// no slice (decision 133 of the plan of control planes).
func AllListed(replicas []Replica, statusReplicas int32) bool { return false }
