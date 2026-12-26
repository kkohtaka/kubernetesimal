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

package cptest

import (
	"context"
	"fmt"
	"path"
	"strings"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"

	kubernetesimalv1alpha1 "github.com/kkohtaka/kubernetesimal/api/v1alpha1"
	"github.com/kkohtaka/kubernetesimal/test/envtest/harness"
)

// APIServerSuffix is the suffix of the names of the Service of CP-050 and of the Deployment of the API server.
const APIServerSuffix = "-apiserver"

// APIServerDeployment waits until the Deployment of the API server of the control plane first exists, and returns it.
func APIServerDeployment(ctx context.Context, namespace string) *appsv1.Deployment {
	var deployment appsv1.Deployment
	gomega.EventuallyWithOffset(1, func() error {
		return harness.K8sClient.Get(
			ctx, types.NamespacedName{Namespace: namespace, Name: "first" + APIServerSuffix}, &deployment)
	}, harness.Timeout, harness.Interval).Should(gomega.Succeed())
	return &deployment
}

// APIServerContainer returns the container of a Pod template that runs kube-apiserver.
func APIServerContainer(template *corev1.PodTemplateSpec) *corev1.Container {
	for i := range template.Spec.Containers {
		if template.Spec.Containers[i].Name == "kube-apiserver" {
			return &template.Spec.Containers[i]
		}
	}
	ginkgo.Fail("the Pod template has no container kube-apiserver")
	return nil
}

// FlagsOf returns the flags of the command line of a container, by name without the dashes. A flag that is given
// more than once fails the test.
func FlagsOf(container *corev1.Container) map[string]string {
	flags := map[string]string{}
	for _, arg := range append(append([]string{}, container.Command...), container.Args...) {
		if !strings.HasPrefix(arg, "--") {
			continue
		}
		name, value, _ := strings.Cut(strings.TrimPrefix(arg, "--"), "=")
		gomega.ExpectWithOffset(1, flags).NotTo(gomega.HaveKey(name), "the flag --%s is given more than once", name)
		flags[name] = value
	}
	return flags
}

// ProjectedKey is a key of a Secret that a volume makes a file of.
type ProjectedKey struct {
	Secret, Key string
}

// SecretFile returns the key of the Secret that a file of a container comes from, by the mounts of the container and
// the volumes of the Pod template. It also returns every key of that Secret that the volume makes a file of.
func SecretFile(template *corev1.PodTemplateSpec, container *corev1.Container, file string) (ProjectedKey, []string) {
	for _, mount := range container.VolumeMounts {
		if mount.SubPath != "" || path.Dir(file) != path.Clean(mount.MountPath) {
			continue
		}
		for _, volume := range template.Spec.Volumes {
			if volume.Name != mount.Name {
				continue
			}
			gomega.ExpectWithOffset(1, volume.Secret).NotTo(gomega.BeNil(), "the file %s is not from a Secret", file)
			name := path.Base(file)
			if len(volume.Secret.Items) == 0 {
				// Every key of the Secret is a file of the same name.
				return ProjectedKey{Secret: volume.Secret.SecretName, Key: name}, nil
			}
			var projected []string
			found := ProjectedKey{}
			for _, item := range volume.Secret.Items {
				projected = append(projected, item.Key)
				if path.Clean(item.Path) == name {
					found = ProjectedKey{Secret: volume.Secret.SecretName, Key: item.Key}
				}
			}
			gomega.ExpectWithOffset(1, found.Secret).NotTo(gomega.BeEmpty(), "the volume %s has no file %s", volume.Name, name)
			return found, projected
		}
		ginkgo.Fail(fmt.Sprintf("the Pod template has no volume %s", mount.Name))
	}
	ginkgo.Fail(fmt.Sprintf("no volume is mounted where the file %s is", file))
	return ProjectedKey{}, nil
}

// FileSource returns the key of the Secret that a file of a container comes from, as SecretFile does.
func FileSource(template *corev1.PodTemplateSpec, container *corev1.Container, file string) ProjectedKey {
	key, _ := SecretFile(template, container, file)
	return key
}

// EndpointOf returns a function that reads spec.controlPlaneEndpoint of the ControlPlane object "first".
func EndpointOf(ctx context.Context, namespace string) func() (*kubernetesimalv1alpha1.APIEndpoint, error) {
	const name = "first"
	return func() (*kubernetesimalv1alpha1.APIEndpoint, error) {
		var cp kubernetesimalv1alpha1.ControlPlane
		if err := harness.K8sClient.Get(ctx, types.NamespacedName{Namespace: namespace, Name: name}, &cp); err != nil {
			return nil, err
		}
		return cp.Spec.ControlPlaneEndpoint, nil
	}
}
