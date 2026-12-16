// Copyright Amazon.com Inc. or its affiliates. All Rights Reserved.
//
// Licensed under the Apache License, Version 2.0 (the "License"). You may
// not use this file except in compliance with the License. A copy of the
// License is located at
//
//     http://aws.amazon.com/apache2.0/
//
// or in the "license" file accompanying this file. This file is distributed
// on an "AS IS" BASIS, WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either
// express or implied. See the License for the specific language governing
// permissions and limitations under the License.

package ipv6

import (
	"os"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	v1 "k8s.io/api/core/v1"

	"github.com/aws/amazon-vpc-cni-k8s/test/framework/resources/k8s/manifest"
)

var _ = Describe("test IPv4 egress opt-out with the pod annotation", func() {
	var pods []*v1.Pod

	// createPod runs a pod on the primary node and returns the names of its network interfaces
	createPod := func(name string, annotations map[string]string) []string {
		pod := manifest.NewDefaultPodBuilder().
			Container(manifest.NewBusyBoxContainerBuilder(f.Options.TestImageRegistry).Build()).
			Name(name).
			NodeName(primaryNode.Name).
			Build()
		pod.Annotations = annotations

		created, err := f.K8sResourceManagers.PodManager().CreateAndWaitTillRunning(pod)
		if created != nil { // nil if the pod was not created, e.g. because another one has the name
			pods = append(pods, pod)
		}
		Expect(err).ToNot(HaveOccurred())
		stdout, _, err := f.K8sResourceManagers.PodManager().PodExec(pod.Namespace, pod.Name, []string{"ls", "/sys/class/net"})
		Expect(err).ToNot(HaveOccurred())
		return strings.Fields(stdout)
	}

	BeforeEach(func() {
		// TODO: remove once a released add-on version supports the annotation
		if os.Getenv("SKIP_ADDON_INSTALLATION") != "true" {
			Skip("no released add-on supports the annotation, set SKIP_ADDON_INSTALLATION=true to test the installed VPC CNI")
		}
		pods = nil
	})

	AfterEach(func() {
		for _, pod := range pods {
			Expect(f.K8sResourceManagers.PodManager().DeleteAndWaitTillPodDeleted(pod)).To(Succeed())
		}
	})

	It("creates only the annotated pod without the IPv4 egress interface", func() {
		By("checking that a pod without the annotation has the interface")
		Expect(createPod("v4-egress-default", nil)).To(ContainElements("eth0", "v4if0"),
			"IPv4 egress is disabled on the node, so the check below would pass vacuously")

		By("checking that a pod that opts out does not have it")
		Expect(createPod("v4-egress-opt-out", map[string]string{"k8s.amazonaws.com/enableV4Egress": "false"})).
			To(And(ContainElement("eth0"), Not(ContainElement("v4if0"))))
	})
})
