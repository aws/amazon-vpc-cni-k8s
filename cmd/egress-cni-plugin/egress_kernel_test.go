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

//go:build linux

// Kernel-level egress-cni tests run ADD and DEL against real netlink, iptables and conntrack;
// only host-local IPAM is faked. The order of flush and release is covered by the unit tests.
// Run: go test -c -o /tmp/egress_test ./cmd/egress-cni-plugin/
//      sudo unshare -n env RUN_EGRESS_KERNEL_TESTS=1 /tmp/egress_test -test.run TestEgressKernel -test.v

package main

import (
	"fmt"
	"net"
	"os"
	"testing"
	"time"

	"github.com/containernetworking/cni/pkg/skel"
	"github.com/containernetworking/cni/pkg/types"
	current "github.com/containernetworking/cni/pkg/types/100"
	"github.com/containernetworking/plugins/pkg/ns"
	"github.com/containernetworking/plugins/pkg/testutils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/vishvananda/netlink"
	"golang.org/x/sys/unix"

	"github.com/aws/amazon-vpc-cni-k8s/pkg/hostipamwrapper"
)

// fakeHostLocal hands out a fixed IP; ConfigureIface stays real.
type fakeHostLocal struct {
	hostipamwrapper.HostIpam
	ip      net.IPNet
	gateway net.IP
	routes  []*types.Route
}

func (f *fakeHostLocal) ExecAdd(string, []byte) (types.Result, error) {
	return &current.Result{
		CNIVersion: "1.0.0",
		IPs:        []*current.IPConfig{{Address: f.ip, Gateway: f.gateway}},
		Routes:     f.routes,
	}, nil
}

func (f *fakeHostLocal) ExecDel(string, []byte) error { return nil }

func (f *fakeHostLocal) AllocatedIPs([]byte, string, string) ([]net.IP, error) {
	return []net.IP{f.ip.IP}, nil
}

type egressKernelCase struct {
	name      string
	family    int
	nodeIP    string   // SNAT target, on the node-side stand-in for the primary ENI
	peerNet   string   // node address on the off-node peer subnet
	peer      string   // off-node peer the pods talk to
	podIPs    []string // egress IPs of the pod that gets deleted and of its neighbor
	gateway   string
	defaultGW string
}

func TestEgressKernel_DelFlushesConntrack(t *testing.T) {
	if os.Getenv("RUN_EGRESS_KERNEL_TESTS") == "" {
		t.Skip("set RUN_EGRESS_KERNEL_TESTS=1 and run as root in a fresh netns")
	}
	for _, tc := range []egressKernelCase{
		{
			name: "IPv4 egress on IPv6 cluster", family: netlink.FAMILY_V4,
			nodeIP: "192.168.1.123/24", peerNet: "10.0.0.1/24", peer: "10.0.0.2",
			podIPs: []string{"169.254.172.10/22", "169.254.172.11/22"}, gateway: "169.254.172.1", defaultGW: "0.0.0.0/0",
		},
		{
			name: "IPv6 egress on IPv4 cluster", family: netlink.FAMILY_V6,
			nodeIP: "2600::1/64", peerNet: "2001:db8::1/64", peer: "2001:db8::2",
			podIPs: []string{"fd00::ac:a/118", "fd00::ac:b/118"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) { runEgressKernelCase(t, tc, false) })
		// the runtime retries DEL with no netns once the sandbox is gone, so cleanup must not need it
		t.Run(tc.name+", netns already gone", func(t *testing.T) { runEgressKernelCase(t, tc, true) })
	}
}

func runEgressKernelCase(t *testing.T, tc egressKernelCase, netnsGone bool) {
	setupNodeUplink(t, tc)
	nodeIP, _, err := net.ParseCIDR(tc.nodeIP)
	require.NoError(t, err)

	type pod struct {
		id    string
		netns ns.NetNS
		ipam  *fakeHostLocal
	}
	var pods []*pod
	for i, cidr := range tc.podIPs {
		ip, ipNet, err := net.ParseCIDR(cidr)
		require.NoError(t, err)
		p := &pod{id: fmt.Sprintf("pod-%d", i), ipam: &fakeHostLocal{
			HostIpam: hostipamwrapper.NewIpam(),
			ip:       net.IPNet{IP: ip, Mask: ipNet.Mask},
			gateway:  net.ParseIP(tc.gateway),
		}}
		if tc.defaultGW != "" {
			_, dst, _ := net.ParseCIDR(tc.defaultGW)
			p.ipam.routes = []*types.Route{{Dst: *dst}}
		}
		p.netns = newPodNetNS(t, tc.family)
		ec := NewEgressAddContext(p.netns.Path(), "eth0")
		ec.Ipam = p.ipam
		require.NoError(t, add(egressArgs(p.id, p.netns, nodeIP), &ec))
		pods = append(pods, p)
	}
	deleted, neighbor := pods[0], pods[1]
	t.Cleanup(func() {
		ec := NewEgressDelContext(neighbor.netns.Path())
		ec.Ipam = neighbor.ipam
		_ = del(egressArgs(neighbor.id, neighbor.netns, nodeIP), &ec)
	})

	for _, p := range pods {
		waitForFlows(t, tc, p.netns, p.ipam.ip.IP)
	}

	args := egressArgs(deleted.id, deleted.netns, nodeIP)
	if netnsGone {
		require.NoError(t, deleted.netns.Close())
		require.NoError(t, testutils.UnmountNS(deleted.netns))
		args.Netns = ""
	}
	ec := NewEgressDelContext(args.Netns)
	ec.Ipam = deleted.ipam
	require.NoError(t, del(args, &ec))

	assert.Zero(t, countFlowsFrom(t, tc.family, deleted.ipam.ip.IP), "DEL left NAT flows of the deleted pod behind")
	assert.NotZero(t, countFlowsFrom(t, tc.family, neighbor.ipam.ip.IP), "DEL must not flush flows of other pods on the node")
}

// setupNodeUplink adds a dummy link standing in for the node primary ENI: it carries the SNAT
// target and routes the off-node peer subnet, so pod egress traffic is NAT'd and tracked.
func setupNodeUplink(t *testing.T, tc egressKernelCase) {
	link := &netlink.Dummy{LinkAttrs: netlink.LinkAttrs{Name: "egress-uplink"}}
	require.NoError(t, netlink.LinkAdd(link))
	t.Cleanup(func() { _ = netlink.LinkDel(link) })
	for _, cidr := range []string{tc.nodeIP, tc.peerNet} {
		addr, err := netlink.ParseAddr(cidr)
		require.NoError(t, err)
		addr.Flags = unix.IFA_F_NODAD
		require.NoError(t, netlink.AddrAdd(link, addr))
	}
	require.NoError(t, netlink.LinkSetUp(link))
	if tc.family == netlink.FAMILY_V6 {
		// on nodes ipamd enables IPv6 forwarding; the egress plugin only enables it for IPv4
		require.NoError(t, os.WriteFile("/proc/sys/net/ipv6/conf/all/forwarding", []byte("1"), 0o644))
	}
}

func newPodNetNS(t *testing.T, family int) ns.NetNS {
	podNS, err := testutils.NewNS()
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = podNS.Close()
		_ = testutils.UnmountNS(podNS)
	})
	require.NoError(t, podNS.Do(func(ns.NetNS) error {
		lo, err := netlink.LinkByName("lo")
		if err != nil {
			return err
		}
		if err = netlink.LinkSetUp(lo); err != nil {
			return err
		}
		if family == netlink.FAMILY_V6 {
			// IPv6 egress ADD disables IPv6 on the pod primary interface
			return netlink.LinkAdd(&netlink.Dummy{LinkAttrs: netlink.LinkAttrs{Name: "eth0"}})
		}
		return nil
	}))
	return podNS
}

func egressArgs(containerID string, podNS ns.NetNS, nodeIP net.IP) *skel.CmdArgs {
	return &skel.CmdArgs{
		ContainerID: containerID,
		Netns:       podNS.Path(),
		IfName:      "eth0",
		StdinData: []byte(fmt.Sprintf(`{
			"cniVersion": "1.0.0",
			"name": "aws-cni",
			"type": "egress-cni",
			"mtu": "9001",
			"enabled": "true",
			"nodeIP": "%s",
			"ipam": {"type": "host-local"},
			"pluginLogFile": "stdout",
			"pluginLogLevel": "DEBUG",
			"prevResult": {"cniVersion": "1.0.0", "interfaces": [{"name": "eni0"}, {"name": "eth0", "sandbox": "%s"}], "ips": [], "dns": {}}
		}`, nodeIP, podNS.Path())),
	}
}

// waitForFlows sends UDP from the pod to the off-node peer until the node tracks a NAT flow for it;
// IPv6 neighbor discovery can hold the first packets for a while.
func waitForFlows(t *testing.T, tc egressKernelCase, podNS ns.NetNS, podIP net.IP) {
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		require.NoError(t, podNS.Do(func(ns.NetNS) error {
			conn, err := net.Dial("udp", net.JoinHostPort(tc.peer, "9"))
			if err != nil {
				return err
			}
			defer conn.Close()
			_, err = conn.Write([]byte("ping"))
			return err
		}))
		if countFlowsFrom(t, tc.family, podIP) > 0 {
			return
		}
		time.Sleep(200 * time.Millisecond)
	}
	t.Fatalf("no conntrack flow from %s appeared; the test would pass vacuously", podIP)
}

func countFlowsFrom(t *testing.T, family int, ip net.IP) int {
	flows, err := netlink.ConntrackTableList(netlink.ConntrackTable, netlink.InetFamily(family))
	require.NoError(t, err)
	n := 0
	for _, f := range flows {
		if f.Forward.SrcIP.Equal(ip) {
			n++
		}
	}
	return n
}
