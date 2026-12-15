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
// only host-local IPAM is faked (its dirty markers are real). The order of flush and release is covered by the unit tests.
// Run: go test -c -o /tmp/egress_test ./cmd/egress-cni-plugin/
//      sudo unshare -n -m env RUN_EGRESS_KERNEL_TESTS=1 /tmp/egress_test -test.run TestEgressKernel -test.v

package main

import (
	"errors"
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
	"github.com/aws/amazon-vpc-cni-k8s/pkg/netlinkwrapper"
)

// fakeHostLocal hands out a fixed IP and counts its releases; ConfigureIface stays real.
type fakeHostLocal struct {
	hostipamwrapper.HostIpam
	ip       net.IPNet
	gateway  net.IP
	routes   []*types.Route
	released int
}

func (f *fakeHostLocal) ExecAdd(string, []byte) (types.Result, error) {
	return &current.Result{
		CNIVersion: "1.0.0",
		IPs:        []*current.IPConfig{{Address: f.ip, Gateway: f.gateway}},
		Routes:     f.routes,
	}, nil
}

func (f *fakeHostLocal) ExecDel(string, []byte) error { f.released++; return nil }

// failingConntrack fails the conntrack delete, as a netlink error would; everything else stays real.
type failingConntrack struct{ netlinkwrapper.NetLink }

func (failingConntrack) ConntrackDeleteFilters(netlink.ConntrackTableType, netlink.InetFamily, ...netlink.CustomConntrackFilter) (uint, error) {
	return 0, errors.New("injected conntrack failure")
}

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

var egressKernelCases = []egressKernelCase{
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
}

func requireKernelTestNetns(t *testing.T) {
	if os.Getenv("RUN_EGRESS_KERNEL_TESTS") == "" {
		t.Skip("set RUN_EGRESS_KERNEL_TESTS=1 and run as root in a fresh netns")
	}
	// the test adds links, SNAT chains and sysctls to its netns; never let that land in the host's
	if links, err := netlink.LinkList(); err != nil || len(links) != 1 {
		t.Fatalf("run in a fresh netns (sudo unshare -n -m): found %d links, err %v", len(links), err)
	}
}

// A DEL deletes its pod's flows and only those; one that cannot still succeeds and releases the IP marked dirty,
// and the next ADD given the IP deletes the flows before the pod uses it, or fails so the runtime retries with
// the next IP.
func TestEgressKernel_DirtyIPCleanedBeforeReuse(t *testing.T) {
	requireKernelTestNetns(t)
	for _, tc := range egressKernelCases {
		t.Run(tc.name, func(t *testing.T) {
			setupNodeUplink(t, tc)
			nodeIP, dataDir := uplinkIP(t, tc), t.TempDir()
			deleted, neighbor := startPod(t, tc, "pod-0", 0, nodeIP, dataDir), startPod(t, tc, "pod-1", 1, nodeIP, dataDir)
			for _, p := range []*kernelPod{deleted, neighbor} {
				waitForFlows(t, tc, p.netns, p.ipam.ip.IP)
			}
			dirtyIP := deleted.ipam.ip.IP

			// the pod-delete DEL cannot delete the flows: it must succeed, release the IP and mark it dirty
			args := egressArgs(deleted.id, deleted.netns, nodeIP, dataDir)
			ec := NewEgressDelContext(args.Netns)
			ec.Ipam = deleted.ipam
			ec.Link = failingConntrack{ec.Link}
			require.NoError(t, del(args, &ec))
			assert.Equal(t, 1, deleted.ipam.released, "a failed cleanup must not keep the IP")
			assertDirty(t, args, dirtyIP.String(), true)
			// the runtime removes the netns after DEL, taking the pod's veth and host route with it
			require.NoError(t, deleted.netns.Close())
			require.NoError(t, testutils.UnmountNS(deleted.netns))
			require.NotZero(t, countFlowsFrom(t, tc.family, dirtyIP), "injected failure did not keep the flows")

			// another pod's DEL meanwhile cleans up only its own flows, releases its IP, and leaves the dirty IP alone
			nec := NewEgressDelContext(neighbor.netns.Path())
			nec.Ipam = neighbor.ipam
			neighborArgs := egressArgs(neighbor.id, neighbor.netns, nodeIP, dataDir)
			require.NoError(t, del(neighborArgs, &nec))
			assert.Zero(t, countFlowsFrom(t, tc.family, neighbor.ipam.ip.IP), "the other pod's DEL left its flows behind")
			assert.Equal(t, 1, neighbor.ipam.released)
			assertDirty(t, neighborArgs, neighbor.ipam.ip.IP.String(), false)
			assert.NotZero(t, countFlowsFrom(t, tc.family, dirtyIP), "the other pod's DEL touched the dirty IP's flows")

			// an ADD given the dirty IP that cannot delete its flows fails before setting the pod up, and its
			// rollback releases the IP still marked, so host-local hands the runtime's retry the next one
			failed := newPod(t, tc, "pod-2", 0)
			fec := NewEgressAddContext(failed.netns.Path(), "eth0")
			fec.Ipam = failed.ipam
			fec.Link = failingConntrack{fec.Link}
			assert.ErrorContains(t, add(egressArgs(failed.id, failed.netns, nodeIP, dataDir), &fec), "deleting them failed")
			assert.Equal(t, 1, failed.ipam.released, "the failed ADD must release the dirty IP")
			assertDirty(t, args, dirtyIP.String(), true)
			assert.NotZero(t, countFlowsFrom(t, tc.family, dirtyIP))
			assert.False(t, hasEgressLink(t, failed, tc), "the failed ADD set up the pod's egress interface")

			// an ADD given the dirty IP that can delete its flows does so, clears the marker, and the pod works
			reused := startPod(t, tc, "pod-3", 0, nodeIP, dataDir)
			assert.Zero(t, countFlowsFrom(t, tc.family, dirtyIP), "the new pod got the IP with the deleted pod's flows")
			assertDirty(t, args, dirtyIP.String(), false)
			waitForFlows(t, tc, reused.netns, dirtyIP)
		})
	}
}

type kernelPod struct {
	id    string
	netns ns.NetNS
	ipam  *fakeHostLocal
}

// newPod makes a pod netns whose fake host-local hands out tc.podIPs[i]
func newPod(t *testing.T, tc egressKernelCase, id string, i int) *kernelPod {
	ip, ipNet, err := net.ParseCIDR(tc.podIPs[i])
	require.NoError(t, err)
	p := &kernelPod{id: id, netns: newPodNetNS(t, tc.family), ipam: &fakeHostLocal{
		HostIpam: hostipamwrapper.NewIpam(),
		ip:       net.IPNet{IP: ip, Mask: ipNet.Mask},
		gateway:  net.ParseIP(tc.gateway),
	}}
	if tc.defaultGW != "" {
		_, dst, _ := net.ParseCIDR(tc.defaultGW)
		p.ipam.routes = []*types.Route{{Dst: *dst}}
	}
	return p
}

// startPod runs ADD for a new pod and DELs it when the test ends
func startPod(t *testing.T, tc egressKernelCase, id string, i int, nodeIP net.IP, dataDir string) *kernelPod {
	p := newPod(t, tc, id, i)
	ec := NewEgressAddContext(p.netns.Path(), "eth0")
	ec.Ipam = p.ipam
	require.NoError(t, add(egressArgs(p.id, p.netns, nodeIP, dataDir), &ec))
	t.Cleanup(func() {
		ec := NewEgressDelContext(p.netns.Path())
		ec.Ipam = p.ipam
		_ = del(egressArgs(p.id, p.netns, nodeIP, dataDir), &ec)
	})
	return p
}

func uplinkIP(t *testing.T, tc egressKernelCase) net.IP {
	ip, _, err := net.ParseCIDR(tc.nodeIP)
	require.NoError(t, err)
	return ip
}

func hasEgressLink(t *testing.T, p *kernelPod, tc egressKernelCase) bool {
	name := egressIPv4InterfaceName
	if tc.family == netlink.FAMILY_V6 {
		name = egressIPv6InterfaceName
	}
	found := false
	require.NoError(t, p.netns.Do(func(ns.NetNS) error {
		_, err := netlink.LinkByName(name)
		found = err == nil
		return nil
	}))
	return found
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

func egressArgs(containerID string, podNS ns.NetNS, nodeIP net.IP, dataDir string) *skel.CmdArgs {
	subnet := "169.254.172.0/22"
	if nodeIP.To4() == nil {
		subnet = "fd00::ac:00/118"
	}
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
			"ipam": {"type": "host-local", "ranges": [[{"subnet": %q}]], "dataDir": %q},
			"pluginLogFile": "stdout",
			"pluginLogLevel": "DEBUG",
			"prevResult": {"cniVersion": "1.0.0", "interfaces": [{"name": "eni0"}, {"name": "eth0", "sandbox": "%s"}], "ips": [], "dns": {}}
		}`, nodeIP, subnet, dataDir, podNS.Path())),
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
