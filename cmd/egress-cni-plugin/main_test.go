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

package main

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"testing"

	"github.com/containernetworking/cni/pkg/skel"
	current "github.com/containernetworking/cni/pkg/types/100"
	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/vishvananda/netlink"
	"golang.org/x/sys/unix"

	"github.com/aws/amazon-vpc-cni-k8s/pkg/hostipamwrapper"
	mock_ipamwrapper "github.com/aws/amazon-vpc-cni-k8s/pkg/hostipamwrapper/mocks"
	mock_iptables "github.com/aws/amazon-vpc-cni-k8s/pkg/iptableswrapper/mocks"
	mock_netlinkwrapper "github.com/aws/amazon-vpc-cni-k8s/pkg/netlinkwrapper/mocks"
	mock_nswrapper "github.com/aws/amazon-vpc-cni-k8s/pkg/nswrapper/mocks"
	mock_procsyswrapper "github.com/aws/amazon-vpc-cni-k8s/pkg/procsyswrapper/mocks"
	mock_veth "github.com/aws/amazon-vpc-cni-k8s/pkg/vethwrapper/mocks"
)

const (
	snatChainV4 = "CNI-E4-5740307710ebfd5fb24f5"
	snatChainV6 = "CNI-E6-e335b08ae90730d0a659a"

	containerIDV4 = "containerId-123"
	containerIDV6 = "containerId-789"
)

func TestCmdAddV4(t *testing.T) {
	ctrl := gomock.NewController(t)

	args := &skel.CmdArgs{
		ContainerID: containerIDV4,
		IfName:      "eth0",
		StdinData: []byte(`{
				"cniVersion":"1.0.0",
				"mtu":"9001",
				"name":"aws-cni",
				"enabled":"true",
				"nodeIP": "192.168.1.123",
				"ipam": {"type":"host-local","ranges":[[{"subnet": "169.254.172.0/22"}]],"routes":[{"dst":"0.0.0.0/0"}],"dataDir":"/run/cni/v6pd/egress-v4-ipam"},
				"pluginLogFile":"egress-plugin.log",
				"pluginLogLevel":"DEBUG",
				"podSGEnforcingMode":"strict",
				"prevResult":
					{
					"cniVersion":"1.0.0",
					"interfaces":
						[
							{"name":"eni36e5b0ee702"},
							{"name":"eth0","sandbox":"/var/run/netns/cni-266298c1-b141-9c7f-f26b-97ff084f3fcc"},
							{"name":"dummy36e5b0ee702","mac":"0","sandbox":"0"}],
					"ips":
						[{"version":"6","interface":1,"address":"2600:1f16:828:c404:af46:9f44:d2ea:4569/128"}],
					"dns":{}
					},
				"type":"aws-cni",
				"vethPrefix":"eni"
		}`),
	}
	args = withDataDir(t, args, t.TempDir())

	ec := egressContext{
		Procsys:       mock_procsyswrapper.NewMockProcSys(ctrl),
		Ns:            mock_nswrapper.NewMockNS(ctrl),
		NsPath:        "/var/run/netns/cni-xxxx",
		ArgsIfName:    args.IfName,
		IPTablesIface: mock_iptables.NewMockIPTablesIface(ctrl),
		Ipam:          mock_ipamwrapper.NewMockHostIpam(ctrl),
		Link:          mock_netlinkwrapper.NewMockNetLink(ctrl),
		Veth:          mock_veth.NewMockVeth(ctrl),
	}

	var actualIptablesRules, actualRouteAdd, actualRouteDel []string
	err := SetupAddExpectV4(ec, snatChainV4, &actualIptablesRules, &actualRouteAdd, &actualRouteDel)
	assert.Nil(t, err)

	err = add(args, &ec)
	assert.Nil(t, err)

	expectIptablesRules := []string{
		fmt.Sprintf("nat %s -d 224.0.0.0/4 -j ACCEPT -m comment --comment name: \"aws-cni\" id: \"%s\"", snatChainV4, containerIDV4),
		fmt.Sprintf("nat %s -j SNAT --to-source 192.168.1.123 -m comment --comment name: \"aws-cni\" id: \"%s\" --random-fully", snatChainV4, containerIDV4),
		fmt.Sprintf("nat POSTROUTING -s 169.254.172.10 -j %s -m comment --comment name: \"aws-cni\" id: \"%s\"", snatChainV4, containerIDV4)}
	assert.EqualValues(t, expectIptablesRules, actualIptablesRules)

	expectRouteDel := []string{"route del: {Ifindex: 2 Dst: 169.254.172.0/22 Src: <nil> Gw: <nil> Flags: [] Table: 0 Realm: 0}"}
	assert.EqualValues(t, expectRouteDel, actualRouteDel)

	expectRouteAdd := []string{
		"route add: {Ifindex: 2 Dst: 169.254.172.1/32 Src: 169.254.172.10 Gw: <nil> Flags: [] Table: 0 Realm: 0}",
		"route add: {Ifindex: 2 Dst: 169.254.172.0/22 Src: 169.254.172.10 Gw: 169.254.172.1 Flags: [] Table: 0 Realm: 0}",
		"route add: {Ifindex: 100 Dst: 169.254.172.10/32 Src: <nil> Gw: <nil> Flags: [] Table: 0 Realm: 0}"}
	assert.EqualValues(t, expectRouteAdd, actualRouteAdd)

	// the unit test write some output string not ends with '\n' and this cause go runner unable to interpret that a test was run.
	// Adding a newline, keeps a clean output
	fmt.Println()
}

func TestCmdAddV4FailureUndoesSnatBeforeRelease(t *testing.T) {
	base := &skel.CmdArgs{
		ContainerID: containerIDV4,
		IfName:      "eth0",
		StdinData: []byte(`{
			"cniVersion":"1.0.0", "name":"aws-cni", "type":"egress-cni", "mtu":"9001", "enabled":"true",
			"nodeIP":"192.168.1.123", "ipam":{"type":"host-local","ranges":[[{"subnet":"169.254.172.0/22"}]],"dataDir":""},
			"pluginLogFile":"egress-plugin.log", "pluginLogLevel":"DEBUG",
			"prevResult":{"cniVersion":"1.0.0", "interfaces":[{"name":"eth0"}], "ips":[], "dns":{}}
		}`),
	}
	allocated := &current.Result{
		CNIVersion: "1.0.0",
		IPs:        []*current.IPConfig{{Address: net.IPNet{IP: net.ParseIP("169.254.172.10"), Mask: net.CIDRMask(22, 32)}}},
	}
	for _, tc := range []struct{ snatErr, flushErr error }{
		{},
		{snatErr: errors.New("iptables failure")},
		{flushErr: errors.New("conntrack netlink failure")},
	} {
		t.Run(fmt.Sprintf("snatErr=%v,flushErr=%v", tc.snatErr, tc.flushErr), func(t *testing.T) {
			args := withDataDir(t, base, t.TempDir())
			ec := newMockContext(t)
			ec.Procsys = mock_procsyswrapper.NewMockProcSys(gomock.NewController(t))
			ipam := ec.Ipam.(*mock_ipamwrapper.MockHostIpam)
			ipam.EXPECT().ExecAdd("host-local", gomock.Any()).Return(allocated, nil)
			ec.Procsys.(*mock_procsyswrapper.MockProcSys).EXPECT().Get("net/ipv4/ip_forward").Return("", errors.New("read-only file system"))
			ipam.EXPECT().AllocatedIPs(gomock.Any(), containerIDV4, "eth0").Return([]net.IP{net.ParseIP("169.254.172.10")}, nil)

			// ADD fails after host-local allocated the IP; its rollback must run DEL's teardown before releasing it,
			// and a failed teardown marks the IP dirty and still releases it
			ipt := ec.IPTablesIface.(*mock_iptables.MockIPTablesIface)
			last := ipt.EXPECT().Delete("nat", "POSTROUTING", gomock.Any()).Return(tc.snatErr)
			if tc.snatErr == nil {
				ipt.EXPECT().ClearChain("nat", snatChainV4).Return(nil)
				ipt.EXPECT().DeleteChain("nat", snatChainV4).Return(nil)
				last = ec.Link.(*mock_netlinkwrapper.MockNetLink).EXPECT().ConntrackDeleteFilters(gomock.Any(), netlink.InetFamily(netlink.FAMILY_V4), gomock.Any()).Return(uint(0), tc.flushErr)
			}
			ipam.EXPECT().ExecDel("host-local", gomock.Any()).Return(nil).After(last)

			assert.ErrorContains(t, add(args, &ec), "could not enable IP forwarding")
			assertDirty(t, args, "169.254.172.10", tc.snatErr != nil || tc.flushErr != nil)
		})
	}

	t.Run("dirty IP is cleaned before the pod is set up", func(t *testing.T) {
		// A failed DEL released the IP marked dirty: ADD must delete its leftover flows, and only the deleted pod's,
		// before it starts setting up the pod (the IP forwarding check is the first setup step, failed here to stop ADD).
		args := withDataDir(t, base, t.TempDir())
		require.NoError(t, hostipamwrapper.MarkDirty(args.StdinData, []net.IP{net.ParseIP("169.254.172.10")}, "deleted-pod"))
		ec := newMockContext(t)
		ec.Procsys = mock_procsyswrapper.NewMockProcSys(gomock.NewController(t))
		ipam := ec.Ipam.(*mock_ipamwrapper.MockHostIpam)
		ipam.EXPECT().ExecAdd("host-local", gomock.Any()).Return(allocated, nil)
		var filters []netlink.CustomConntrackFilter
		cleanup := ec.Link.(*mock_netlinkwrapper.MockNetLink).EXPECT().ConntrackDeleteFilters(gomock.Any(), netlink.InetFamily(netlink.FAMILY_V4), gomock.Any()).DoAndReturn(
			func(_ netlink.ConntrackTableType, _ netlink.InetFamily, f ...netlink.CustomConntrackFilter) (uint, error) {
				filters = append(filters, f...)
				return 1, nil
			})
		ec.Procsys.(*mock_procsyswrapper.MockProcSys).EXPECT().Get("net/ipv4/ip_forward").Return("", errors.New("read-only file system")).After(cleanup)
		// the rollback of the stopped ADD then tears the IP down and releases it
		ipam.EXPECT().AllocatedIPs(gomock.Any(), containerIDV4, "eth0").Return([]net.IP{net.ParseIP("169.254.172.10")}, nil)
		ipt := ec.IPTablesIface.(*mock_iptables.MockIPTablesIface)
		ipt.EXPECT().Delete("nat", "POSTROUTING", gomock.Any()).Return(nil)
		ipt.EXPECT().ClearChain("nat", snatChainV4).Return(nil)
		ipt.EXPECT().DeleteChain("nat", snatChainV4).Return(nil)
		release := ec.Link.(*mock_netlinkwrapper.MockNetLink).EXPECT().ConntrackDeleteFilters(gomock.Any(), netlink.InetFamily(netlink.FAMILY_V4), gomock.Any()).Return(uint(0), nil).After(cleanup)
		ipam.EXPECT().ExecDel("host-local", gomock.Any()).Return(nil).After(release)

		assert.ErrorContains(t, add(args, &ec), "could not enable IP forwarding")
		assertFlushesOnlyPodFlows(t, filters, "169.254.172.10", "169.254.172.11", "10.0.0.2", "192.168.1.123")
		assertDirty(t, args, "169.254.172.10", false)
	})

	t.Run("duplicate ADD after a DEL kept the IP", func(t *testing.T) {
		// host-local rejects the ADD, so this ADD allocated nothing, but the container still holds the IP an earlier
		// DEL kept; the rollback must delete that IP's flows before releasing it
		args := withDataDir(t, base, t.TempDir())
		ec := newMockContext(t)
		ipam := ec.Ipam.(*mock_ipamwrapper.MockHostIpam)
		ipam.EXPECT().ExecAdd("host-local", gomock.Any()).Return(nil, errors.New("duplicate allocation is not allowed"))
		ipam.EXPECT().AllocatedIPs(gomock.Any(), containerIDV4, "eth0").Return([]net.IP{net.ParseIP("169.254.172.10")}, nil)
		ipt := ec.IPTablesIface.(*mock_iptables.MockIPTablesIface)
		ipt.EXPECT().Delete("nat", "POSTROUTING", gomock.Any()).Return(nil)
		ipt.EXPECT().ClearChain("nat", snatChainV4).Return(nil)
		ipt.EXPECT().DeleteChain("nat", snatChainV4).Return(nil)
		flush := ec.Link.(*mock_netlinkwrapper.MockNetLink).EXPECT().ConntrackDeleteFilters(gomock.Any(), netlink.InetFamily(netlink.FAMILY_V4), gomock.Any()).Return(uint(1), nil)
		ipam.EXPECT().ExecDel("host-local", gomock.Any()).Return(nil).After(flush)

		assert.ErrorContains(t, add(args, &ec), "duplicate allocation")
	})

	t.Run("dirty IP whose flows cannot be deleted", func(t *testing.T) {
		// ADD must fail before setting up the pod's interface (no Ns, Veth or Procsys mock: any setup panics), and
		// its rollback must release the IP still marked dirty, so the runtime's retry gets the next one
		args := withDataDir(t, base, t.TempDir())
		require.NoError(t, hostipamwrapper.MarkDirty(args.StdinData, []net.IP{net.ParseIP("169.254.172.10")}, "deleted-pod"))
		ec := newMockContext(t)
		ipam := ec.Ipam.(*mock_ipamwrapper.MockHostIpam)
		ipam.EXPECT().ExecAdd("host-local", gomock.Any()).Return(allocated, nil)
		flush := ec.Link.(*mock_netlinkwrapper.MockNetLink).EXPECT().ConntrackDeleteFilters(gomock.Any(), netlink.InetFamily(netlink.FAMILY_V4), gomock.Any()).
			Return(uint(0), errors.New("conntrack netlink failure")).Times(2) // ADD's check, then the rollback's teardown
		ipam.EXPECT().AllocatedIPs(gomock.Any(), containerIDV4, "eth0").Return([]net.IP{net.ParseIP("169.254.172.10")}, nil)
		ipt := ec.IPTablesIface.(*mock_iptables.MockIPTablesIface)
		ipt.EXPECT().Delete("nat", "POSTROUTING", gomock.Any()).Return(nil)
		ipt.EXPECT().ClearChain("nat", snatChainV4).Return(nil)
		ipt.EXPECT().DeleteChain("nat", snatChainV4).Return(nil)
		ipam.EXPECT().ExecDel("host-local", gomock.Any()).Return(nil).After(flush)

		assert.ErrorContains(t, add(args, &ec), "deleting them failed")
		assertDirty(t, args, "169.254.172.10", true)
	})

	t.Run("dirty check and marking dirty both fail", func(t *testing.T) {
		// A file where the marker directory belongs breaks both. ADD must fail closed before setting up the pod
		// (no Ns, Veth or Procsys mock), and a rollback that can neither clean nor mark must keep the IP: no ExecDel.
		dataDir := filepath.Join(t.TempDir(), "egress-v4-ipam")
		require.NoError(t, os.WriteFile(dataDir+"-dirty", nil, 0o600))
		args := withDataDir(t, base, dataDir)
		ec := newMockContext(t)
		ipam := ec.Ipam.(*mock_ipamwrapper.MockHostIpam)
		ipam.EXPECT().ExecAdd("host-local", gomock.Any()).Return(allocated, nil)
		ipam.EXPECT().AllocatedIPs(gomock.Any(), containerIDV4, "eth0").Return([]net.IP{net.ParseIP("169.254.172.10")}, nil)
		ec.IPTablesIface.(*mock_iptables.MockIPTablesIface).EXPECT().Delete("nat", "POSTROUTING", gomock.Any()).Return(errors.New("iptables failure"))

		assert.ErrorContains(t, add(args, &ec), "failed to check whether egress IP 169.254.172.10 is dirty")
	})

	t.Run("rollback cannot look up the IPs", func(t *testing.T) {
		// no ExecDel expectation: an IP the rollback cannot see it can neither clean nor mark, so it must stay reserved
		args := withDataDir(t, base, t.TempDir())
		ec := newMockContext(t)
		ec.Procsys = mock_procsyswrapper.NewMockProcSys(gomock.NewController(t))
		ipam := ec.Ipam.(*mock_ipamwrapper.MockHostIpam)
		ipam.EXPECT().ExecAdd("host-local", gomock.Any()).Return(allocated, nil)
		ec.Procsys.(*mock_procsyswrapper.MockProcSys).EXPECT().Get("net/ipv4/ip_forward").Return("", errors.New("read-only file system"))
		ipam.EXPECT().AllocatedIPs(gomock.Any(), containerIDV4, "eth0").Return(nil, errors.New("permission denied"))

		assert.ErrorContains(t, add(args, &ec), "could not enable IP forwarding")
	})
}

func TestCmdDelV4(t *testing.T) {
	base := &skel.CmdArgs{
		ContainerID: containerIDV4,
		IfName:      "eth0",
		StdinData: []byte(`{
				"cniVersion":"1.0.0",
				"mtu":"9001",
				"name":"aws-cni",
				"enabled":"true",
				"nodeIP": "192.168.1.123",
				"ipam": {"type":"host-local","ranges":[[{"subnet": "169.254.172.0/22"}]],"routes":[{"dst":"0.0.0.0/0"}],"dataDir":"/run/cni/v6pd/egress-v4-ipam"},
				"pluginLogFile":"egress-plugin.log",
				"pluginLogLevel":"DEBUG",
				"podSGEnforcingMode":"strict",
				"prevResult":
					{
					"cniVersion":"1.0.0",
					"interfaces":
						[
							{"name":"eni36e5b0ee702"},
							{"name":"eth0","sandbox":"/var/run/netns/cni-266298c1-b141-9c7f-f26b-97ff084f3fcc"},
							{"name":"dummy36e5b0ee702","mac":"0","sandbox":"0"}],
					"ips":
						[{"version":"4","interface":1,"address":"192.168.13.226/32"}],
					"dns":{}
					},
				"type":"aws-cni",
				"vethPrefix":"eni"
		}`),
	}

	for _, flushErr := range []error{nil, errors.New("conntrack netlink failure")} {
		t.Run(fmt.Sprintf("flushErr=%v", flushErr), func(t *testing.T) {
			args := withDataDir(t, base, t.TempDir())
			ec := newMockContext(t)

			var actualIptablesDel []string
			var actualFilters []netlink.CustomConntrackFilter
			// no Ns mock: DEL must not depend on the pod netns, which is often gone by the time DEL retries
			dirtyAtRelease := SetupDelExpect(ec, snatChainV4, containerIDV4, "169.254.172.10", netlink.FAMILY_V4, &actualIptablesDel, &actualFilters, flushErr)

			// a failed cleanup must not fail the DEL: the IP is marked dirty, then released
			assert.NoError(t, del(args, &ec))
			assertDirty(t, args, "169.254.172.10", flushErr != nil)
			assert.Equal(t, flushErr != nil, *dirtyAtRelease, "a dirty IP must be marked before it is released")

			expectIptablesDel := []string{
				fmt.Sprintf("nat POSTROUTING -s 169.254.172.10 -j %s -m comment --comment name: \"aws-cni\" id: \"containerId-123\"", snatChainV4),
				fmt.Sprintf("clear chain nat %s", snatChainV4),
				fmt.Sprintf("del chain nat %s", snatChainV4)}
			assert.EqualValues(t, expectIptablesDel, actualIptablesDel)

			assertFlushesOnlyPodFlows(t, actualFilters, "169.254.172.10", "169.254.172.11", "10.0.0.2", "192.168.1.123")
		})
	}

	t.Run("nothing allocated", func(t *testing.T) {
		// The runtime repeats DEL after a successful one; host-local has released the IP by then, so there is
		// nothing to tear down. The mocks have no iptables or conntrack expectations, so any such call fails.
		args := withDataDir(t, base, t.TempDir())
		ec := newMockContext(t)
		ec.Ipam.(*mock_ipamwrapper.MockHostIpam).EXPECT().AllocatedIPs(gomock.Any(), containerIDV4, "eth0").Return(nil, nil)
		ec.Ipam.(*mock_ipamwrapper.MockHostIpam).EXPECT().ExecDel("host-local", gomock.Any()).Return(nil)
		assert.NoError(t, del(args, &ec))
	})

	t.Run("SNAT cleanup fails", func(t *testing.T) {
		// DEL must not fail; the conntrack delete was never reached, so the IP is marked dirty, then released
		args := withDataDir(t, base, t.TempDir())
		ec := newMockContext(t)
		ec.Ipam.(*mock_ipamwrapper.MockHostIpam).EXPECT().AllocatedIPs(gomock.Any(), containerIDV4, "eth0").Return([]net.IP{net.ParseIP("169.254.172.10")}, nil)
		snatErr := ec.IPTablesIface.(*mock_iptables.MockIPTablesIface).EXPECT().Delete("nat", "POSTROUTING", gomock.Any()).Return(errors.New("iptables failure"))
		ec.Ipam.(*mock_ipamwrapper.MockHostIpam).EXPECT().ExecDel("host-local", gomock.Any()).Return(nil).After(snatErr)
		assert.NoError(t, del(args, &ec))
		assertDirty(t, args, "169.254.172.10", true)
	})

	t.Run("store lookup fails", func(t *testing.T) {
		// DEL must not fail, and no ExecDel expectation: an IP DEL cannot see it can neither clean nor mark, so it stays reserved
		args := withDataDir(t, base, t.TempDir())
		ec := newMockContext(t)
		ec.Ipam.(*mock_ipamwrapper.MockHostIpam).EXPECT().AllocatedIPs(gomock.Any(), containerIDV4, "eth0").Return(nil, errors.New("permission denied"))
		assert.NoError(t, del(args, &ec))
	})

	t.Run("cleanup and marking dirty both fail", func(t *testing.T) {
		// DEL must not fail, and no ExecDel expectation: an IP that may have flows but no marker must stay reserved.
		// A file where the marker directory belongs makes the marking fail.
		dataDir := filepath.Join(t.TempDir(), "egress-v4-ipam")
		require.NoError(t, os.WriteFile(dataDir+"-dirty", nil, 0o600))
		args := withDataDir(t, base, dataDir)
		ec := newMockContext(t)
		ec.Ipam.(*mock_ipamwrapper.MockHostIpam).EXPECT().AllocatedIPs(gomock.Any(), containerIDV4, "eth0").Return([]net.IP{net.ParseIP("169.254.172.10")}, nil)
		ec.IPTablesIface.(*mock_iptables.MockIPTablesIface).EXPECT().Delete("nat", "POSTROUTING", gomock.Any()).Return(errors.New("iptables failure"))
		assert.NoError(t, del(args, &ec))
	})

	t.Run("host-local release fails", func(t *testing.T) {
		// as before this change, a failure of host-local itself fails the DEL, so the runtime retries it
		args := withDataDir(t, base, t.TempDir())
		ec := newMockContext(t)
		ec.Ipam.(*mock_ipamwrapper.MockHostIpam).EXPECT().AllocatedIPs(gomock.Any(), containerIDV4, "eth0").Return(nil, nil)
		ec.Ipam.(*mock_ipamwrapper.MockHostIpam).EXPECT().ExecDel("host-local", gomock.Any()).Return(errors.New("lock timeout"))
		assert.ErrorContains(t, del(args, &ec), "running IPAM plugin failed")
	})
}

// withDataDir copies args with the IPAM dataDir of its config set to dataDir, so the dirty markers a test
// writes never touch the host
func withDataDir(t *testing.T, args *skel.CmdArgs, dataDir string) *skel.CmdArgs {
	re := regexp.MustCompile(`"dataDir":\s*"[^"]*"`)
	require.True(t, re.Match(args.StdinData), "test config has no IPAM dataDir")
	c := *args
	c.StdinData = re.ReplaceAll(args.StdinData, []byte(fmt.Sprintf(`"dataDir":%q`, dataDir)))
	return &c
}

func assertDirty(t *testing.T, args *skel.CmdArgs, ip string, want bool) {
	dirty, err := hostipamwrapper.IsDirty(args.StdinData, net.ParseIP(ip))
	require.NoError(t, err)
	assert.Equal(t, want, dirty, "dirty marker of %s", ip)
}

func newMockContext(t *testing.T) egressContext {
	ctrl := gomock.NewController(t)
	return egressContext{
		IPTablesIface: mock_iptables.NewMockIPTablesIface(ctrl),
		Ipam:          mock_ipamwrapper.NewMockHostIpam(ctrl),
		Link:          mock_netlinkwrapper.NewMockNetLink(ctrl),
	}
}

// assertFlushesOnlyPodFlows checks the filters against SNAT'd flows as the kernel records them: the original
// tuple carries the pod egress IP, the reply tuple carries the node IP. ConntrackDeleteFilters deletes a flow
// if any filter matches it.
func assertFlushesOnlyPodFlows(t *testing.T, filters []netlink.CustomConntrackFilter, podIP, otherPodIP, peerIP, nodeIP string) {
	snatFlow := func(src string) *netlink.ConntrackFlow {
		return &netlink.ConntrackFlow{
			Forward: netlink.IPTuple{Protocol: unix.IPPROTO_UDP, SrcIP: net.ParseIP(src), DstIP: net.ParseIP(peerIP), SrcPort: 5555, DstPort: 9},
			Reverse: netlink.IPTuple{Protocol: unix.IPPROTO_UDP, SrcIP: net.ParseIP(peerIP), DstIP: net.ParseIP(nodeIP), SrcPort: 9, DstPort: 5555},
		}
	}
	matchesAny := func(flow *netlink.ConntrackFlow) bool {
		for _, f := range filters {
			if f.MatchConntrackFlow(flow) {
				return true
			}
		}
		return false
	}
	assert.True(t, matchesAny(snatFlow(podIP)), "deleted pod's SNAT'd flow must be flushed")
	assert.False(t, matchesAny(snatFlow(otherPodIP)), "another pod's flow on the same node must survive")
}

func TestCmdAddV6(t *testing.T) {
	ctrl := gomock.NewController(t)

	args := &skel.CmdArgs{
		ContainerID: containerIDV6,
		IfName:      "eth0",
		StdinData: []byte(`{
				"cniVersion":"1.0.0",
				"mtu":"9001",
				"name":"aws-cni",
				"enabled":"true",
				"nodeIP": "2600::",
				"ipam": {"type":"host-local","ranges":[[{"subnet": "fd00::ac:00/118"}]],"routes":[{"dst":"::/0"}],"dataDir":"/run/cni/v4pd/egress-v6-ipam"},
				"pluginLogFile":"egress-plugin.log",
				"pluginLogLevel":"DEBUG",
				"podSGEnforcingMode":"strict",
				"prevResult":
					{
					"cniVersion":"1.0.0",
					"interfaces":
						[
							{"name":"eni36e5b0ee702"},
							{"name":"eth0","sandbox":"/var/run/netns/cni-266298c1-b141-9c7f-f26b-97ff084f3fcc"},
							{"name":"dummy36e5b0ee702","mac":"0","sandbox":"0"}],
					"ips":
						[{"version":"4","interface":1,"address":"192.168.13.226/32"}],
					"dns":{}
					},
				"type":"aws-cni",
				"vethPrefix":"eni"
		}`),
	}
	args = withDataDir(t, args, t.TempDir())

	ec := egressContext{
		Procsys:       mock_procsyswrapper.NewMockProcSys(ctrl),
		Ns:            mock_nswrapper.NewMockNS(ctrl),
		NsPath:        "/var/run/netns/cni-xxxx",
		ArgsIfName:    args.IfName,
		IPTablesIface: mock_iptables.NewMockIPTablesIface(ctrl),
		Ipam:          mock_ipamwrapper.NewMockHostIpam(ctrl),
		Link:          mock_netlinkwrapper.NewMockNetLink(ctrl),
		Veth:          mock_veth.NewMockVeth(ctrl),
	}

	var actualIptablesRules, actualRouteAdd, actualRouteReplace []string
	err := SetupAddExpectV6(ec, snatChainV6, &actualIptablesRules, &actualRouteAdd, &actualRouteReplace)
	assert.Nil(t, err)

	err = add(args, &ec)
	assert.Nil(t, err)

	expectIptablesRules := []string{
		fmt.Sprintf("nat %s -d ff00::/8 -j ACCEPT -m comment --comment name: \"aws-cni\" id: \"%s\"", snatChainV6, containerIDV6),
		fmt.Sprintf("nat %s -j SNAT --to-source 2600:: -m comment --comment name: \"aws-cni\" id: \"%s\" --random-fully", snatChainV6, containerIDV6),
		fmt.Sprintf("nat POSTROUTING -s fd00::10 -j %s -m comment --comment name: \"aws-cni\" id: \"%s\"", snatChainV6, containerIDV6)}
	assert.EqualValues(t, expectIptablesRules, actualIptablesRules)

	expectRouteAdd := []string{"{Ifindex: 100 Dst: fd00::10/128 Src: <nil> Gw: <nil> Flags: [] Table: 0 Realm: 0}"}
	assert.EqualValues(t, expectRouteAdd, actualRouteAdd)

	expectRouteReplace := []string{"{Ifindex: 2 Dst: ::/0 Src: <nil> Gw: fe80::10 Flags: [] Table: 0 Realm: 0}"}
	assert.EqualValues(t, expectRouteReplace, actualRouteReplace)

	// the unit test write some output string not ends with '\n' and this cause go runner unable to interpret that a test was run.
	// Adding a newline, keeps a clean output
	fmt.Println()
}

func TestCmdDelV6(t *testing.T) {
	base := &skel.CmdArgs{
		ContainerID: containerIDV6,
		IfName:      "eth0",
		StdinData: []byte(`{
				"cniVersion":"1.0.0",
				"mtu":"9001",
				"name":"aws-cni",
				"enabled":"true",
				"nodeIP": "2600::",
				"ipam": {"type":"host-local","ranges":[[{"subnet": "fd00::ac:00/118"}]],"routes":[{"dst":"::/0"}],"dataDir":"/run/cni/v4pd/egress-v6-ipam"},
				"pluginLogFile":"egress-plugin.log",
				"pluginLogLevel":"DEBUG",
				"podSGEnforcingMode":"strict",
				"prevResult":
					{
					"cniVersion":"1.0.0",
					"interfaces":
						[
							{"name":"eni36e5b0ee702"},
							{"name":"eth0","sandbox":"/var/run/netns/cni-266298c1-b141-9c7f-f26b-97ff084f3fcc"},
							{"name":"dummy36e5b0ee702","mac":"0","sandbox":"0"}],
					"ips":
						[{"version":"4","interface":1,"address":"192.168.13.226/32"}],
					"dns":{}
					},
				"type":"aws-cni",
				"vethPrefix":"eni"
		}`),
	}
	for _, flushErr := range []error{nil, errors.New("conntrack netlink failure")} {
		t.Run(fmt.Sprintf("flushErr=%v", flushErr), func(t *testing.T) {
			args := withDataDir(t, base, t.TempDir())
			ec := newMockContext(t)

			var actualIptablesDel []string
			var actualFilters []netlink.CustomConntrackFilter
			dirtyAtRelease := SetupDelExpect(ec, snatChainV6, containerIDV6, "fd00::10", netlink.FAMILY_V6, &actualIptablesDel, &actualFilters, flushErr)

			assert.NoError(t, del(args, &ec))
			assertDirty(t, args, "fd00::10", flushErr != nil)
			assert.Equal(t, flushErr != nil, *dirtyAtRelease, "a dirty IP must be marked before it is released")

			expectIptablesDel := []string{
				fmt.Sprintf("nat POSTROUTING -s fd00::10 -j %s -m comment --comment name: \"aws-cni\" id: \"%s\"", snatChainV6, containerIDV6),
				fmt.Sprintf("clear chain nat %s", snatChainV6),
				fmt.Sprintf("del chain nat %s", snatChainV6)}
			assert.EqualValues(t, expectIptablesDel, actualIptablesDel)

			assertFlushesOnlyPodFlows(t, actualFilters, "fd00::10", "fd00::11", "2001:db8::2", "2600::")
		})
	}
}
