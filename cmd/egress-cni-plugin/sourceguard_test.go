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

func TestSetupHostSourceGuardFlushesConntrack(t *testing.T) {
	originalDelete := conntrackDeleteFilters
	defer func() { conntrackDeleteFilters = originalDelete }()

	tests := []struct {
		name     string
		flushErr error
	}{
		{name: "flush succeeds"},
		{name: "flush fails keeps temporary drop", flushErr: errors.New("netlink busy")},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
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

			flushed := 0
			conntrackDeleteFilters = func(_ netlink.ConntrackTableType, family netlink.InetFamily, filters ...netlink.CustomConntrackFilter) (uint, error) {
				flushed++
				assert.Equal(t, netlink.InetFamily(netlink.FAMILY_V4), family)
				assert.Len(t, filters, 4)
				return 0, test.flushErr
			}

			ipt.EXPECT().Exists("raw", "PREROUTING", toInterfaces(tempRule)...).Return(false, nil)
			ipt.EXPECT().Insert("raw", "PREROUTING", 1, toInterfaces(tempRule)...).Return(nil)
			ipt.EXPECT().Exists("raw", "OUTPUT", toInterfaces(outputRule)...).Return(false, nil)
			ipt.EXPECT().Insert("raw", "OUTPUT", 1, toInterfaces(outputRule)...).Return(nil)
			ipt.EXPECT().List("raw", "PREROUTING").Return(nil, nil)
			ipt.EXPECT().List("raw", "OUTPUT").Return(nil, nil)
			ipt.EXPECT().List("nat", "POSTROUTING").Return(nil, nil).Times(2)
			if test.flushErr == nil {
				ipt.EXPECT().NewChain("raw", chain).Return(nil)
				ipt.EXPECT().ClearChain("raw", chain).Return(nil)
				ipt.EXPECT().AppendUnique("raw", chain, "-i", "veth0", "-j", "RETURN").Return(nil)
				ipt.EXPECT().AppendUnique("raw", chain, "-j", "DROP").Return(nil)
				ipt.EXPECT().Exists("raw", "PREROUTING", "-s", src.String(), "-j", chain).Return(false, nil)
				ipt.EXPECT().Insert("raw", "PREROUTING", 1, "-s", src.String(), "-j", chain).Return(nil)
				ipt.EXPECT().Delete("raw", "PREROUTING", toInterfaces(tempRule)...).Return(nil)
			}

			err := ec.setupHostSourceGuard("veth0", src)
			assert.Equal(t, 1, flushed)
			if test.flushErr != nil {
				assert.ErrorContains(t, err, "failed to clear conntrack state")
			} else {
				assert.NoError(t, err)
			}
		})
	}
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

func gcTestContext(t *testing.T, ipt *mock_iptables.MockIPTablesIface) (egressContext, string) {
	dataDir := t.TempDir()
	assert.NoError(t, os.MkdirAll(filepath.Join(dataDir, "aws-cni"), 0o755))
	return egressContext{
		IPTablesIface: ipt,
		NetConf: &NetConf{
			NetConf: types.NetConf{
				Name: "aws-cni",
				IPAM: types.IPAM{Type: "host-local"},
			},
			IPAMDataDir: dataDir,
		},
	}, filepath.Join(dataDir, "aws-cni")
}

func TestGCStaleSNATKeepsIPAllocatedDuringList(t *testing.T) {
	ctrl := gomock.NewController(t)
	ipt := mock_iptables.NewMockIPTablesIface(ctrl)
	ec, networkDir := gcTestContext(t, ipt)
	newRule := `-A POSTROUTING -s 169.254.172.20/32 -j CNI-E4-new -m comment --comment "name: \"aws-cni\" id: \"new\""`

	// A concurrent ADD allocates the IP and adds its rule while GC is running.
	ipt.EXPECT().List("nat", "POSTROUTING").DoAndReturn(func(string, string) ([]string, error) {
		assert.NoError(t, os.WriteFile(filepath.Join(networkDir, "169.254.172.20"), []byte("new\neth0"), 0o600))
		return []string{newRule}, nil
	})

	assert.NoError(t, ec.gcStaleSNAT(true))
}

func TestGCStaleSNATSkipsMissingIPAMDir(t *testing.T) {
	ctrl := gomock.NewController(t)
	ipt := mock_iptables.NewMockIPTablesIface(ctrl)
	ec, _ := gcTestContext(t, ipt)
	ec.NetConf.IPAMDataDir = filepath.Join(t.TempDir(), "missing")

	assert.NoError(t, ec.gcStaleSNAT(true))
}

func TestGCStaleSNATIPv6OnlyTouchesIPv6Rules(t *testing.T) {
	ctrl := gomock.NewController(t)
	ipt := mock_iptables.NewMockIPTablesIface(ctrl)
	ec, networkDir := gcTestContext(t, ipt)
	assert.NoError(t, os.WriteFile(filepath.Join(networkDir, "fd00::ac:10"), []byte("live\neth0"), 0o600))
	v4Rule := `-A POSTROUTING -s 169.254.172.30/32 -j CNI-E4-v4 -m comment --comment "name: \"aws-cni\" id: \"v4\""`
	liveRule := `-A POSTROUTING -s fd00::ac:10/128 -j CNI-E6-live -m comment --comment "name: \"aws-cni\" id: \"live\""`
	staleRule := `-A POSTROUTING -s fd00::ac:11/128 -j CNI-E6-stale -m comment --comment "name: \"aws-cni\" id: \"stale\""`

	ipt.EXPECT().List("nat", "POSTROUTING").Return([]string{v4Rule, liveRule, staleRule}, nil)
	ipt.EXPECT().Delete("nat", "POSTROUTING",
		"-s", "fd00::ac:11/128", "-j", "CNI-E6-stale",
		"-m", "comment", "--comment", `name: "aws-cni" id: "stale"`,
	).Return(nil)
	ipt.EXPECT().List("nat", "POSTROUTING").Return(nil, nil)
	ipt.EXPECT().ClearChain("nat", "CNI-E6-stale").Return(nil)
	ipt.EXPECT().DeleteChain("nat", "CNI-E6-stale").Return(nil)

	assert.NoError(t, ec.gcStaleSNAT(false))
}

func TestGCStaleSNATContinuesAfterDeleteError(t *testing.T) {
	ctrl := gomock.NewController(t)
	ipt := mock_iptables.NewMockIPTablesIface(ctrl)
	ec, _ := gcTestContext(t, ipt)
	firstRule := `-A POSTROUTING -s 169.254.172.40/32 -j CNI-E4-first -m comment --comment "name: \"aws-cni\" id: \"first\""`
	secondRule := `-A POSTROUTING -s 169.254.172.41/32 -j CNI-E4-second -m comment --comment "name: \"aws-cni\" id: \"second\""`
	deleteErr := errors.New("iptables busy")

	ipt.EXPECT().List("nat", "POSTROUTING").Return([]string{firstRule, secondRule}, nil)
	ipt.EXPECT().Delete("nat", "POSTROUTING",
		"-s", "169.254.172.40/32", "-j", "CNI-E4-first",
		"-m", "comment", "--comment", `name: "aws-cni" id: "first"`,
	).Return(deleteErr)
	ipt.EXPECT().Delete("nat", "POSTROUTING",
		"-s", "169.254.172.41/32", "-j", "CNI-E4-second",
		"-m", "comment", "--comment", `name: "aws-cni" id: "second"`,
	).Return(nil)
	ipt.EXPECT().List("nat", "POSTROUTING").Return(nil, nil)
	ipt.EXPECT().ClearChain("nat", "CNI-E4-second").Return(nil)
	ipt.EXPECT().DeleteChain("nat", "CNI-E4-second").Return(nil)

	assert.ErrorIs(t, ec.gcStaleSNAT(true), deleteErr)
}

func TestFindEgressIPsForOwner(t *testing.T) {
	ctrl := gomock.NewController(t)
	ipt := mock_iptables.NewMockIPTablesIface(ctrl)
	ec := egressContext{
		IPTablesIface: ipt,
		NetConf:       &NetConf{NetConf: types.NetConf{Name: "aws-cni"}},
		ContainerID:   "owner",
		SnatComment:   `name: "aws-cni" id: "owner"`,
	}
	other := egressContext{NetConf: ec.NetConf, ContainerID: "other"}
	snatIP := net.ParseIP("169.254.172.50")
	tempIP := net.ParseIP("169.254.172.51")
	outputIP := net.ParseIP("169.254.172.52")
	otherIP := net.ParseIP("169.254.172.53")

	ipt.EXPECT().List("nat", "POSTROUTING").Return([]string{
		`-A POSTROUTING -s 169.254.172.50/32 -j CNI-E4-owner -m comment --comment "name: \"aws-cni\" id: \"owner\""`,
		`-A POSTROUTING -s 169.254.172.53/32 -j CNI-E4-other -m comment --comment "name: \"aws-cni\" id: \"other\""`,
	}, nil)
	ipt.EXPECT().List("raw", "PREROUTING").Return([]string{
		"-A PREROUTING -s 169.254.172.51/32 -m comment --comment " + sourceGuardTempPrefix + ec.sourceGuardChain(tempIP) + " -j DROP",
		"-A PREROUTING -s 169.254.172.53/32 -j " + other.sourceGuardChain(otherIP),
	}, nil)
	ipt.EXPECT().List("raw", "OUTPUT").Return([]string{
		"-A OUTPUT -s 169.254.172.52/32 -m comment --comment " + sourceGuardOutputPrefix + ec.sourceGuardChain(outputIP) + " -j DROP",
		"-A OUTPUT -s 169.254.172.53/32 -m comment --comment " + sourceGuardOutputPrefix + other.sourceGuardChain(otherIP) + " -j DROP",
	}, nil)

	ips, err := ec.findEgressIPsForOwner(true)
	assert.NoError(t, err)
	var got []string
	for _, ip := range ips {
		got = append(got, ip.String())
	}
	assert.Equal(t, []string{snatIP.String(), tempIP.String(), outputIP.String()}, got)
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
