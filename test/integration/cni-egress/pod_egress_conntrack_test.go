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

package cni_egress

import (
	"context"
	"fmt"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	coreV1 "k8s.io/api/core/v1"

	"github.com/aws/amazon-vpc-cni-k8s/test/framework/resources/k8s/manifest"
	k8sUtils "github.com/aws/amazon-vpc-cni-k8s/test/framework/resources/k8s/utils"
)

const egressFlowPort = 47999

// A deleted pod's egress IP goes back to host-local for the next pod, so a NAT flow still keyed on it would
// carry the deleted pod's live sessions over to whichever pod gets the IP next.
var _ = Describe("egress NAT flows of a deleted pod", func() {
	var peerPod, egressPod *coreV1.Pod

	BeforeEach(func() {
		// ExecOnHost needs a host shell: AL2 and AL2023 only.
		if !strings.Contains(primaryNode.Status.NodeInfo.OSImage, "Amazon Linux") {
			Skip(fmt.Sprintf("host-exec needs a host shell, unavailable on %q", primaryNode.Status.NodeInfo.OSImage))
		}
		Expect(k8sUtils.EnsureHostExecDaemonSet(f)).To(Succeed())
	})

	AfterEach(func() {
		for _, pod := range []*coreV1.Pod{egressPod, peerPod} {
			if pod != nil {
				Expect(f.K8sResourceManagers.PodManager().DeleteAndWaitTillPodDeleted(pod)).To(Succeed())
			}
		}
	})

	It("are removed when the pod is deleted", func() {
		nodes, err := f.K8sResourceManagers.NodeManager().GetNodes(f.Options.NgNameLabelKey, f.Options.NgNameLabelVal)
		Expect(err).ToNot(HaveOccurred())
		var peerNode *coreV1.Node
		for i := range nodes.Items {
			if nodes.Items[i].Name != primaryNode.Name {
				peerNode = &nodes.Items[i]
				break
			}
		}
		if peerNode == nil {
			Skip("needs a second node to host an off-node peer, so the flow is source-NATed")
		}

		By("starting an off-node peer that keeps sending, so a leftover flow can never time out")
		peerInstance, err := f.CloudServices.EC2().DescribeInstance(context.TODO(), k8sUtils.GetInstanceIDFromNode(*peerNode))
		Expect(err).ToNot(HaveOccurred())
		// The egress interface carries the family the cluster lacks: IPv4 on IPv6 clusters, IPv6 on IPv4 clusters
		peerIP, family := peerInstance.PrivateIpAddress, "ipv4"
		if isIPv4Cluster {
			peerIP, family = peerInstance.Ipv6Address, "ipv6"
		}
		Expect(peerIP).ToNot(BeNil())
		peerPod, err = f.K8sResourceManagers.PodManager().CreateAndWaitTillRunning(netcatPod("egress-flow-peer", peerNode.Name, true,
			fmt.Sprintf("while true; do echo pong; sleep 1; done | nc -u -l %s %d", *peerIP, egressFlowPort)))
		Expect(err).ToNot(HaveOccurred())

		By("opening a flow from a pod through its egress interface")
		egressPod, err = f.K8sResourceManagers.PodManager().CreateAndWaitTillRunning(netcatPod("egress-flow-source", primaryNode.Name, false,
			fmt.Sprintf("while true; do echo ping; sleep 1; done | nc -u %s %d", *peerIP, egressFlowPort)))
		Expect(err).ToNot(HaveOccurred())
		egressIP := getPodIp(*egressPod, isIPv4Cluster)

		// conntrack prints one flow per stdout line and its summary on stderr; Eventually never accepts a failed dump
		flowsFromEgressIP := func() (int, error) {
			out, err := k8sUtils.ExecOnHost(f, primaryNode.Name, fmt.Sprintf("conntrack -L -f %s -s %s", family, egressIP))
			return strings.Count(out, "\n"), err
		}
		Eventually(flowsFromEgressIP, 30*time.Second, 2*time.Second).ShouldNot(BeZero(),
			"no flow from %s is tracked, so the check below would pass vacuously", egressIP)

		By("deleting the pod")
		Expect(f.K8sResourceManagers.PodManager().DeleteAndWaitTillPodDeleted(egressPod)).To(Succeed())
		egressPod = nil
		Eventually(flowsFromEgressIP, 30*time.Second, 2*time.Second).Should(BeZero(),
			"NAT flows of %s outlived the pod, the next pod given this IP would inherit them", egressIP)
	})
})

func netcatPod(name, nodeName string, hostNetwork bool, script string) *coreV1.Pod {
	container := manifest.NewNetCatAlpineContainer(f.Options.TestImageRegistry).
		Command([]string{"/bin/sh", "-c", script}).
		Build()
	return manifest.NewDefaultPodBuilder().
		Name(name).
		Container(container).
		NodeName(nodeName).
		HostNetwork(hostNetwork).
		TerminationGracePeriod(0).
		Build()
}
