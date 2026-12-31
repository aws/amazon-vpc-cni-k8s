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

package ipamd

import (
	"context"
	"errors"
	"net"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/aws/amazon-vpc-cni-k8s/pkg/awsutils"
	"github.com/aws/amazon-vpc-cni-k8s/pkg/flowoffload"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// flowOffloader is the per-pod flow offload controller. It is nil when flow
// offload is unavailable on the node; pods then use the normal datapath.
type flowOffloader interface {
	PodAdded(ref flowoffload.PodRef)
	PodDeleted(ip net.IP, containerID string)
	SyncDevices()
}

// startFlowOffload starts the flow offload controller. If it can't start (no
// IPv4, or a table left by a previous ipamd can't be taken over), ipamd runs
// without flow offload. A kernel that can't create the table is found when the
// first pod opts in; that pod stays on the normal datapath.
func (c *IPAMContext) startFlowOffload(ctx context.Context) {
	if !c.enableIPv4 {
		log.Info("flowoffload: disabled, IPv4 is not enabled (flow offload supports IPv4 only)")
		return
	}
	nl := flowoffload.HostNetlink()
	ctrl := flowoffload.NewController(flowoffload.Config{
		Manager:     flowoffload.NewManager(flowoffload.KernelConn),
		GetPod:      c.flowOffloadGetPod,
		HostVeth:    flowoffload.HostVethFunc(nl),
		Assignments: c.flowOffloadAssignments,
		Owner:       c.flowOffloadOwner,
		ENIDevices:  flowoffload.ENIDevicesFunc(nl, c.attachedENIMACs),
	})
	if err := ctrl.Start(ctx); err != nil {
		log.Warnf("flowoffload: disabled on this node: %v", err)
		return
	}
	c.flowOffload = ctrl
}

// attachedENIMACs returns the MAC addresses of the ENIs ipamd has set up.
func (c *IPAMContext) attachedENIMACs() ([]string, error) {
	macs := c.flowOffloadENIs.list()
	if len(macs) == 0 {
		return nil, errors.New("flowoffload: no ENIs set up yet")
	}
	return macs, nil
}

// eniMACs is the set of MACs of the ENIs ipamd has set up. setupENI adds to it
// and the IP pool reconcile drops ENIs that are no longer attached; both
// already have the ENI metadata, so flow offload makes no IMDS calls. The zero
// value is ready to use.
type eniMACs struct {
	mu   sync.Mutex
	macs map[string]bool
}

func (e *eniMACs) add(mac string) {
	if mac == "" {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.macs == nil {
		e.macs = map[string]bool{}
	}
	e.macs[strings.ToLower(mac)] = true
}

// retain keeps only the MACs of the given attached ENIs.
func (e *eniMACs) retain(attached []awsutils.ENIMetadata) {
	keep := make(map[string]bool, len(attached))
	for _, eni := range attached {
		keep[strings.ToLower(eni.MAC)] = true
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	for mac := range e.macs {
		if !keep[mac] {
			delete(e.macs, mac)
		}
	}
}

func (e *eniMACs) list() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]string, 0, len(e.macs))
	for mac := range e.macs {
		out = append(out, mac)
	}
	sort.Strings(out)
	return out
}

// flowOffloadGetPod reads a pod for the flow offload controller.
// It is bounded: without API server connectivity it fails immediately, and a
// lookup never waits more than flowOffloadGetPodTimeout (a pod that can't be
// read stays pending and, eventually, on the normal datapath).
func (c *IPAMContext) flowOffloadGetPod(name, namespace string) (*corev1.Pod, error) {
	api := c.flowOffloadAPI.Load()
	if api == nil {
		return nil, errors.New("flowoffload: no API server connectivity or kubernetes client")
	}
	ctx, cancel := context.WithTimeout(context.Background(), flowOffloadGetPodTimeout)
	defer cancel()
	var pod corev1.Pod
	if err := api.Get(ctx, types.NamespacedName{Namespace: namespace, Name: name}, &pod); err != nil {
		return nil, err
	}
	return &pod, nil
}

const flowOffloadGetPodTimeout = 2 * time.Second

// flowOffloadClient wraps the client published to the flow offload controller.
type flowOffloadClient struct{ client.Client }

// setFlowOffloadAPI publishes the client flow offload may read pods with:
// k8sClient while ipamd has API server connectivity, else none. Call it on the
// goroutine that changes k8sClient or withApiServer.
func (c *IPAMContext) setFlowOffloadAPI() {
	if c.withApiServer && c.k8sClient != nil {
		c.flowOffloadAPI.Store(&flowOffloadClient{c.k8sClient})
		return
	}
	c.flowOffloadAPI.Store(nil)
}

// flowOffloadAssignments returns the container ID each assigned pod IP belongs
// to, from one pass over the datastores.
func (c *IPAMContext) flowOffloadAssignments() map[string]string {
	out := map[string]string{}
	for _, ds := range c.dataStoreAccess.DataStores {
		for _, info := range ds.AllocatedIPs() {
			if ip := net.ParseIP(info.IP); ip != nil {
				out[ip.String()] = info.IPAMKey.ContainerID
			}
		}
	}
	return out
}

// notifyFlowOffloadAdded tells the controller about IPv4 addresses assigned to a sandbox.
func (c *IPAMContext) notifyFlowOffloadAdded(namespace, name, containerID, uid string, ips []string) {
	if c.flowOffload == nil {
		return
	}
	for _, s := range ips {
		if ip := net.ParseIP(strings.TrimSpace(s)); ip != nil && ip.To4() != nil {
			c.flowOffload.PodAdded(flowoffload.PodRef{Namespace: namespace, Name: name, UID: uid, ContainerID: containerID, IP: ip})
		}
	}
}

// notifyFlowOffloadDeleted tells the controller about IPv4 addresses released by a sandbox.
func (c *IPAMContext) notifyFlowOffloadDeleted(containerID string, ips []string) {
	if c.flowOffload == nil {
		return
	}
	for _, s := range ips {
		if ip := net.ParseIP(strings.TrimSpace(s)); ip != nil && ip.To4() != nil {
			c.flowOffload.PodDeleted(ip, containerID)
		}
	}
}

// flowOffloadOwner returns the container ID a pod IP is assigned to. The flow
// offload controller calls it only right before it changes kernel state for an
// IP, not per pod per cycle.
func (c *IPAMContext) flowOffloadOwner(ip net.IP) (string, bool) {
	for _, ds := range c.dataStoreAccess.DataStores {
		for _, info := range ds.AllocatedIPs() {
			if net.ParseIP(info.IP).Equal(ip) {
				return info.IPAMKey.ContainerID, true
			}
		}
	}
	return "", false
}
