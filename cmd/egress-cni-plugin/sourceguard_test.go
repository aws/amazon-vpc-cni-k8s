// Copyright Amazon.com Inc. or its affiliates. All Rights Reserved.
//
// Licensed under the Apache License, Version 2.0 (the "License"). You may
// not use this file except in compliance with the License. A copy of the
// License is located at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// or in the "license" file accompanying this file. This file is distributed
// on an "AS IS" BASIS, WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either
// express or implied. See the License for the specific language governing
// permissions and limitations under the License.

package main

import (
	"errors"
	"net"
	"os"
	"path/filepath"
	"testing"

	"github.com/containernetworking/cni/pkg/types"
	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/vishvananda/netlink"

	mock_iptables "github.com/aws/amazon-vpc-cni-k8s/pkg/iptableswrapper/mocks"
	mock_netlinkwrapper "github.com/aws/amazon-vpc-cni-k8s/pkg/netlinkwrapper/mocks"
	mock_procsyswrapper "github.com/aws/amazon-vpc-cni-k8s/pkg/procsyswrapper/mocks"
)

func init() {
	conntrackDeleteFilters = func(netlink.ConntrackTableType, netlink.InetFamily, ...netlink.CustomConntrackFilter) (uint, error) {
		return 0, nil
	}
}

func TestSetupHostSourceGuard(t *testing.T) {
	ctrl := gomock.NewController(t)
	ipt := mock_iptables.NewMockIPTablesIface(ctrl)
	ec := egressContext{
		IPTablesIface: ipt,
		SnatChain:     "CNI-E4-test",
		NetConf:       &NetConf{NetConf: types.NetConf{Name: "aws-cni"}},
		ContainerID:   "container-a",
	}
	src := net.ParseIP("169.254.172.10")
	chain := ec.sourceGuardChain(src)
	tempRule := sourceGuardTempRule(src, chain)
	outputRule := sourceGuardOutputRule(src, chain)

	ipt.EXPECT().Exists("raw", "PREROUTING", toInterfaces(tempRule)...).Return(false, nil)
	ipt.EXPECT().Insert("raw", "PREROUTING", 1, toInterfaces(tempRule)...).Return(nil)
	ipt.EXPECT().Exists("raw", "OUTPUT", toInterfaces(outputRule)...).Return(false, nil)
	ipt.EXPECT().Insert("raw", "OUTPUT", 1, toInterfaces(outputRule)...).Return(nil)
	ipt.EXPECT().List("raw", "PREROUTING").Return(nil, nil)
	ipt.EXPECT().List("raw", "OUTPUT").Return(nil, nil)
	ipt.EXPECT().List("nat", "POSTROUTING").Return(nil, nil).Times(2)
	ipt.EXPECT().NewChain("raw", chain).Return(nil)
	ipt.EXPECT().ClearChain("raw", chain).Return(nil)
	ipt.EXPECT().AppendUnique("raw", chain, "-i", "veth0", "-j", "RETURN").Return(nil)
	ipt.EXPECT().AppendUnique("raw", chain, "-j", "DROP").Return(nil)
	ipt.EXPECT().Exists("raw", "PREROUTING", "-s", src.String(), "-j", chain).Return(false, nil)
	ipt.EXPECT().Insert("raw", "PREROUTING", 1, "-s", src.String(), "-j", chain).Return(nil)
	ipt.EXPECT().Delete("raw", "PREROUTING", toInterfaces(tempRule)...).Return(nil)

	assert.NoError(t, ec.setupHostSourceGuard("veth0", src))
}

func TestSetupHostSourceGuardRemovesStaleChains(t *testing.T) {
	ctrl := gomock.NewController(t)
	ipt := mock_iptables.NewMockIPTablesIface(ctrl)
	ec := egressContext{
		IPTablesIface: ipt,
		SnatChain:     "CNI-E4-new",
		NetConf:       &NetConf{NetConf: types.NetConf{Name: "aws-cni"}},
		ContainerID:   "container-a",
	}
	src := net.ParseIP("169.254.172.10")
	chain := ec.sourceGuardChain(src)
	tempRule := sourceGuardTempRule(src, chain)
	outputRule := sourceGuardOutputRule(src, chain)
	staleRule := "-A PREROUTING -s 169.254.172.10/32 -j CNI-E4-old"

	ipt.EXPECT().Exists("raw", "PREROUTING", toInterfaces(tempRule)...).Return(false, nil)
	ipt.EXPECT().Insert("raw", "PREROUTING", 1, toInterfaces(tempRule)...).Return(nil)
	ipt.EXPECT().Exists("raw", "OUTPUT", toInterfaces(outputRule)...).Return(false, nil)
	ipt.EXPECT().Insert("raw", "OUTPUT", 1, toInterfaces(outputRule)...).Return(nil)
	ipt.EXPECT().List("raw", "PREROUTING").Return([]string{staleRule}, nil)
	ipt.EXPECT().Delete("raw", "PREROUTING", "-s", "169.254.172.10/32", "-j", "CNI-E4-old").Return(nil)
	ipt.EXPECT().List("raw", "OUTPUT").Return(nil, nil)
	ipt.EXPECT().List("nat", "POSTROUTING").Return(nil, nil).Times(2)
	ipt.EXPECT().NewChain("raw", chain).Return(nil)
	ipt.EXPECT().ClearChain("raw", chain).Return(nil)
	ipt.EXPECT().AppendUnique("raw", chain, "-i", "veth0", "-j", "RETURN").Return(nil)
	ipt.EXPECT().AppendUnique("raw", chain, "-j", "DROP").Return(nil)
	ipt.EXPECT().Exists("raw", "PREROUTING", "-s", src.String(), "-j", chain).Return(false, nil)
	ipt.EXPECT().Insert("raw", "PREROUTING", 1, "-s", src.String(), "-j", chain).Return(nil)
	ipt.EXPECT().Delete("raw", "PREROUTING", toInterfaces(tempRule)...).Return(nil)

	assert.NoError(t, ec.setupHostSourceGuard("veth0", src))
}

func TestRemoveStaleChainJumpsPreservesQuotedComments(t *testing.T) {
	ctrl := gomock.NewController(t)
	ipt := mock_iptables.NewMockIPTablesIface(ctrl)
	src := net.ParseIP("169.254.172.10")
	rule := `-A POSTROUTING -s 169.254.172.10/32 -j CNI-E4-old -m comment --comment "name: \"aws-cni\" id: \"container-a\""`

	ipt.EXPECT().List("nat", "POSTROUTING").Return([]string{rule}, nil)
	ipt.EXPECT().Delete("nat", "POSTROUTING",
		"-s", "169.254.172.10/32",
		"-j", "CNI-E4-old",
		"-m", "comment", "--comment", `name: "aws-cni" id: "container-a"`,
	).Return(nil)

	assert.NoError(t, removeStaleChainJumps(ipt, "nat", "POSTROUTING", src, "CNI-E4-new"))
}

func TestDeleteHostSourceGuard(t *testing.T) {
	ctrl := gomock.NewController(t)
	ipt := mock_iptables.NewMockIPTablesIface(ctrl)
	ec := egressContext{
		IPTablesIface: ipt,
		SnatChain:     "CNI-E4-test",
		NetConf:       &NetConf{NetConf: types.NetConf{Name: "aws-cni"}},
		ContainerID:   "container-a",
	}
	src := net.ParseIP("169.254.172.10")
	chain := ec.sourceGuardChain(src)
	tempRule := sourceGuardTempRule(src, chain)
	outputRule := sourceGuardOutputRule(src, chain)

	ipt.EXPECT().Delete("raw", "PREROUTING", "-s", src.String(), "-j", chain).Return(nil)
	ipt.EXPECT().Delete("raw", "PREROUTING", toInterfaces(tempRule)...).Return(nil)
	ipt.EXPECT().Delete("raw", "OUTPUT", toInterfaces(outputRule)...).Return(nil)
	ipt.EXPECT().ClearChain("raw", chain).Return(nil)
	ipt.EXPECT().DeleteChain("raw", chain).Return(nil)

	assert.NoError(t, ec.deleteHostSourceGuard(src))
}

func TestDeleteHostSourceGuardDoesNotDeleteNewOwner(t *testing.T) {
	ctrl := gomock.NewController(t)
	ipt := mock_iptables.NewMockIPTablesIface(ctrl)
	src := net.ParseIP("169.254.172.10")
	oldEC := egressContext{
		IPTablesIface: ipt,
		NetConf:       &NetConf{NetConf: types.NetConf{Name: "aws-cni"}},
		ContainerID:   "old-owner",
	}
	newEC := egressContext{
		NetConf:     &NetConf{NetConf: types.NetConf{Name: "aws-cni"}},
		ContainerID: "new-owner",
	}
	oldChain := oldEC.sourceGuardChain(src)
	newChain := newEC.sourceGuardChain(src)
	assert.NotEqual(t, oldChain, newChain)

	ipt.EXPECT().Delete("raw", "PREROUTING", "-s", src.String(), "-j", oldChain).Return(nil)
	ipt.EXPECT().Delete("raw", "PREROUTING", toInterfaces(sourceGuardTempRule(src, oldChain))...).Return(nil)
	ipt.EXPECT().Delete("raw", "OUTPUT", toInterfaces(sourceGuardOutputRule(src, oldChain))...).Return(nil)
	ipt.EXPECT().ClearChain("raw", oldChain).Return(nil)
	ipt.EXPECT().DeleteChain("raw", oldChain).Return(nil)

	assert.NoError(t, oldEC.deleteHostSourceGuard(src))
}

func TestRemoveStaleChainJumpsLeavesOtherIPJumps(t *testing.T) {
	ctrl := gomock.NewController(t)
	ipt := mock_iptables.NewMockIPTablesIface(ctrl)
	src := net.ParseIP("169.254.172.10")
	staleRule := "-A POSTROUTING -s 169.254.172.10/32 -j CNI-E4-shared"
	otherRule := "-A POSTROUTING -s 169.254.172.11/32 -j CNI-E4-shared"

	ipt.EXPECT().List("nat", "POSTROUTING").Return([]string{staleRule, otherRule}, nil)
	ipt.EXPECT().Delete("nat", "POSTROUTING",
		"-s", "169.254.172.10/32", "-j", "CNI-E4-shared").Return(nil)

	assert.NoError(t, removeStaleChainJumps(ipt, "nat", "POSTROUTING", src, "CNI-E4-current"))
}

func TestFlushConntrackForIP(t *testing.T) {
	originalDelete := conntrackDeleteFilters
	defer func() { conntrackDeleteFilters = originalDelete }()

	tests := []struct {
		name   string
		src    net.IP
		family netlink.InetFamily
	}{
		{name: "IPv4", src: net.ParseIP("169.254.172.10"), family: netlink.FAMILY_V4},
		{name: "IPv6", src: net.ParseIP("fd00::10"), family: netlink.FAMILY_V6},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var gotFamily netlink.InetFamily
			var gotFilters []netlink.CustomConntrackFilter
			conntrackDeleteFilters = func(_ netlink.ConntrackTableType, family netlink.InetFamily, filters ...netlink.CustomConntrackFilter) (uint, error) {
				gotFamily = family
				gotFilters = filters
				return 0, nil
			}

			assert.NoError(t, flushConntrackForIP(test.src))
			assert.Equal(t, test.family, gotFamily)
			assert.Len(t, gotFilters, 4)

			other := net.ParseIP("192.0.2.1")
			flows := []*netlink.ConntrackFlow{
				{Forward: netlink.IPTuple{SrcIP: test.src, DstIP: other}, Reverse: netlink.IPTuple{SrcIP: other, DstIP: other}},
				{Forward: netlink.IPTuple{SrcIP: other, DstIP: test.src}, Reverse: netlink.IPTuple{SrcIP: other, DstIP: other}},
				{Forward: netlink.IPTuple{SrcIP: other, DstIP: other}, Reverse: netlink.IPTuple{SrcIP: test.src, DstIP: other}},
				{Forward: netlink.IPTuple{SrcIP: other, DstIP: other}, Reverse: netlink.IPTuple{SrcIP: other, DstIP: test.src}},
			}
			for i, filter := range gotFilters {
				for j, flow := range flows {
					assert.Equal(t, i == j, filter.MatchConntrackFlow(flow), "filter %d matched flow %d", i, j)
				}
			}
		})
	}

	conntrackErr := errors.New("conntrack unavailable")
	conntrackDeleteFilters = func(netlink.ConntrackTableType, netlink.InetFamily, ...netlink.CustomConntrackFilter) (uint, error) {
		return 0, conntrackErr
	}
	assert.ErrorIs(t, flushConntrackForIP(net.ParseIP("169.254.172.10")), conntrackErr)
}

func TestGCStaleSNATRemovesUnallocatedIPs(t *testing.T) {
	ctrl := gomock.NewController(t)
	ipt := mock_iptables.NewMockIPTablesIface(ctrl)
	dataDir := t.TempDir()
	assert.NoError(t, os.MkdirAll(filepath.Join(dataDir, "aws-cni"), 0o755))
	assert.NoError(t, os.WriteFile(filepath.Join(dataDir, "aws-cni", "169.254.172.10"),
		[]byte("current-container\neth0"), 0o600))

	ec := egressContext{
		IPTablesIface: ipt,
		NetConf: &NetConf{
			NetConf: types.NetConf{
				Name: "aws-cni",
				IPAM: types.IPAM{Type: "host-local"},
			},
			IPAMDataDir: dataDir,
		},
	}
	currentRule := `-A POSTROUTING -s 169.254.172.10/32 -j CNI-E4-current -m comment --comment "name: \"aws-cni\" id: \"current\""`
	staleRule := `-A POSTROUTING -s 169.254.172.11/32 -j CNI-E4-stale -m comment --comment "name: \"aws-cni\" id: \"old\""`

	ipt.EXPECT().List("nat", "POSTROUTING").Return([]string{currentRule, staleRule}, nil)
	ipt.EXPECT().Delete("nat", "POSTROUTING",
		"-s", "169.254.172.11/32", "-j", "CNI-E4-stale",
		"-m", "comment", "--comment", `name: "aws-cni" id: "old"`,
	).Return(nil)
	ipt.EXPECT().List("nat", "POSTROUTING").Return(nil, nil)
	ipt.EXPECT().ClearChain("nat", "CNI-E4-stale").Return(nil)
	ipt.EXPECT().DeleteChain("nat", "CNI-E4-stale").Return(nil)

	assert.NoError(t, ec.gcStaleSNAT(true))
}

func TestRemoveJumpsToChainForSourceLeavesOtherIPs(t *testing.T) {
	ctrl := gomock.NewController(t)
	ipt := mock_iptables.NewMockIPTablesIface(ctrl)
	src := net.ParseIP("169.254.172.10")
	srcRule := "-A POSTROUTING -s 169.254.172.10/32 -j CNI-E4-shared"
	otherRule := "-A POSTROUTING -s 169.254.172.11/32 -j CNI-E4-shared"

	ipt.EXPECT().List("nat", "POSTROUTING").Return([]string{srcRule, otherRule}, nil)
	ipt.EXPECT().Delete("nat", "POSTROUTING",
		"-s", "169.254.172.10/32", "-j", "CNI-E4-shared").Return(nil)

	assert.NoError(t, removeJumpsToChainForSource(ipt, "nat", "POSTROUTING", src, "CNI-E4-shared"))
}

func TestGCStaleSNATPreservesChainWithAllocatedIP(t *testing.T) {
	ctrl := gomock.NewController(t)
	ipt := mock_iptables.NewMockIPTablesIface(ctrl)
	dataDir := t.TempDir()
	assert.NoError(t, os.MkdirAll(filepath.Join(dataDir, "aws-cni"), 0o755))
	assert.NoError(t, os.WriteFile(filepath.Join(dataDir, "aws-cni", "169.254.172.10"),
		[]byte("current-container\neth0"), 0o600))

	ec := egressContext{
		IPTablesIface: ipt,
		NetConf: &NetConf{
			NetConf: types.NetConf{
				Name: "aws-cni",
				IPAM: types.IPAM{Type: "host-local"},
			},
			IPAMDataDir: dataDir,
		},
	}
	currentRule := `-A POSTROUTING -s 169.254.172.10/32 -j CNI-E4-shared -m comment --comment "name: \"aws-cni\" id: \"current\""`
	staleRule := `-A POSTROUTING -s 169.254.172.11/32 -j CNI-E4-shared -m comment --comment "name: \"aws-cni\" id: \"old\""`

	ipt.EXPECT().List("nat", "POSTROUTING").Return([]string{currentRule, staleRule}, nil)
	ipt.EXPECT().Delete("nat", "POSTROUTING",
		"-s", "169.254.172.11/32", "-j", "CNI-E4-shared",
		"-m", "comment", "--comment", `name: "aws-cni" id: "old"`,
	).Return(nil)

	assert.NoError(t, ec.gcStaleSNAT(true))
}

func TestRuleSourceMatches(t *testing.T) {
	src := net.ParseIP("169.254.172.10")
	assert.True(t, ruleSourceMatches("169.254.172.10", src))
	assert.True(t, ruleSourceMatches("169.254.172.10/32", src))
	assert.False(t, ruleSourceMatches("169.254.172.10/31", src))
	assert.False(t, ruleSourceMatches("169.254.172.11/32", src))
}

func TestSetupHostVethV4FailsWhenRpFilterCannotBeSet(t *testing.T) {
	ctrl := gomock.NewController(t)
	ec := egressContext{
		Link:    mock_netlinkwrapper.NewMockNetLink(ctrl),
		Procsys: mock_procsyswrapper.NewMockProcSys(ctrl),
	}

	ec.Link.(*mock_netlinkwrapper.MockNetLink).EXPECT().LinkByName("veth0").Return(
		&netlink.Veth{LinkAttrs: netlink.LinkAttrs{Name: "veth0", Index: 2}}, nil)
	ec.Procsys.(*mock_procsyswrapper.MockProcSys).EXPECT().
		Set("net/ipv4/conf/veth0/rp_filter", "1").Return(errors.New("read-only proc"))

	assert.Error(t, ec.setupHostVethV4("veth0"))
}

func toInterfaces(values []string) []interface{} {
	result := make([]interface{}, len(values))
	for i, value := range values {
		result[i] = value
	}
	return result
}
