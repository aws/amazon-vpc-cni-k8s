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
	"sync"
	"testing"
	"time"

	"github.com/containernetworking/cni/pkg/types"
	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"

	mock_iptables "github.com/aws/amazon-vpc-cni-k8s/pkg/iptableswrapper/mocks"
	"github.com/aws/amazon-vpc-cni-k8s/pkg/utils/logger"
)

func init() {
	sourceGuardLockPath = filepath.Join(os.TempDir(), "aws-cni-egress-source-guard-test.lock")
}

func TestEnsureSourceGuard(t *testing.T) {
	tests := []struct {
		name   string
		addr   net.IPNet
		rule   []interface{}
		exists bool
	}{
		{
			name: "ipv4 rule missing",
			addr: net.IPNet{IP: net.ParseIP("169.254.172.10"), Mask: net.CIDRMask(22, 32)},
			rule: sourceGuardV4,
		},
		{
			name: "ipv6 rule missing",
			addr: net.IPNet{IP: net.ParseIP("fd00::ac:10"), Mask: net.CIDRMask(118, 128)},
			rule: sourceGuardV6,
		},
		{
			name:   "ipv4 rule exists",
			addr:   net.IPNet{IP: net.ParseIP("169.254.175.254"), Mask: net.CIDRMask(22, 32)},
			rule:   sourceGuardV4,
			exists: true,
		},
		{
			name:   "ipv6 rule exists",
			addr:   net.IPNet{IP: net.ParseIP("fd00::ac:3ff"), Mask: net.CIDRMask(118, 128)},
			rule:   sourceGuardV6,
			exists: true,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			ipt := mock_iptables.NewMockIPTablesIface(ctrl)
			ec := egressContext{IPTablesIface: ipt}

			ipt.EXPECT().Exists("raw", "PREROUTING", test.rule...).Return(test.exists, nil)
			if !test.exists {
				ipt.EXPECT().Insert("raw", "PREROUTING", 1, test.rule...).Return(nil)
			}

			assert.NoError(t, ec.ensureSourceGuard(test.addr, HostIfName))
		})
	}
}

func TestEnsureSourceGuardConcurrentAddsInsertOnce(t *testing.T) {
	ctrl := gomock.NewController(t)
	ipt := mock_iptables.NewMockIPTablesIface(ctrl)
	addr := net.IPNet{IP: net.ParseIP("169.254.172.10"), Mask: net.CIDRMask(22, 32)}
	var mu sync.Mutex
	inserted := 0

	ipt.EXPECT().Exists("raw", "PREROUTING", sourceGuardV4...).DoAndReturn(
		func(string, string, ...string) (bool, error) {
			mu.Lock()
			exists := inserted > 0
			mu.Unlock()
			time.Sleep(10 * time.Millisecond)
			return exists, nil
		}).Times(8)
	ipt.EXPECT().Insert("raw", "PREROUTING", 1, sourceGuardV4...).DoAndReturn(
		func(string, string, int, ...string) error {
			mu.Lock()
			inserted++
			mu.Unlock()
			return nil
		}).AnyTimes()

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ec := egressContext{IPTablesIface: ipt}
			assert.NoError(t, ec.ensureSourceGuard(addr, HostIfName))
		}()
	}
	wg.Wait()
	assert.Equal(t, 1, inserted)
}

func TestEnsureSourceGuardErrors(t *testing.T) {
	addr := net.IPNet{IP: net.ParseIP("169.254.172.10"), Mask: net.CIDRMask(22, 32)}
	iptErr := errors.New("xtables lock timeout")

	t.Run("exists check fails", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		ipt := mock_iptables.NewMockIPTablesIface(ctrl)
		ec := egressContext{IPTablesIface: ipt}
		ipt.EXPECT().Exists("raw", "PREROUTING", sourceGuardV4...).Return(false, iptErr)
		assert.ErrorContains(t, ec.ensureSourceGuard(addr, HostIfName), iptErr.Error())
	})
	t.Run("insert fails", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		ipt := mock_iptables.NewMockIPTablesIface(ctrl)
		ec := egressContext{IPTablesIface: ipt}
		ipt.EXPECT().Exists("raw", "PREROUTING", sourceGuardV4...).Return(false, nil)
		ipt.EXPECT().Insert("raw", "PREROUTING", 1, sourceGuardV4...).Return(iptErr)
		assert.ErrorContains(t, ec.ensureSourceGuard(addr, HostIfName), iptErr.Error())
	})
}

func TestEnsureSourceGuardFallsBackWhenRpfilterMissing(t *testing.T) {
	missing := errors.New("iptables v1.8.4 (legacy): Couldn't load match `rpfilter':No such file or directory")
	tests := []struct {
		name  string
		addr  net.IPNet
		guard []interface{}
		src   string
	}{
		{
			name:  "ipv4",
			addr:  net.IPNet{IP: net.ParseIP("169.254.172.10"), Mask: net.CIDRMask(22, 32)},
			guard: sourceGuardV4,
			src:   "169.254.172.10/32",
		},
		{
			name:  "ipv6",
			addr:  net.IPNet{IP: net.ParseIP("fd00::ac:10"), Mask: net.CIDRMask(118, 128)},
			guard: sourceGuardV6,
			src:   "fd00::ac:10/128",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			ipt := mock_iptables.NewMockIPTablesIface(ctrl)
			ec := egressContext{
				IPTablesIface: ipt,
				ContainerID:   "container-a",
				Log:           logger.New(&logger.Configuration{LogLevel: "ERROR"}),
			}
			fallback := []interface{}{"-s", test.src, "!", "-i", HostIfName,
				"-m", "comment", "--comment", "AWS CNI egress source fallback id=container-a veth=" + HostIfName, "-j", "DROP"}

			ipt.EXPECT().Exists("raw", "PREROUTING", test.guard...).Return(false, nil)
			ipt.EXPECT().Insert("raw", "PREROUTING", 1, test.guard...).Return(missing)
			ipt.EXPECT().List("raw", "PREROUTING").Return(nil, nil)
			ipt.EXPECT().Exists("raw", "PREROUTING", fallback...).Return(false, nil)
			ipt.EXPECT().Insert("raw", "PREROUTING", 1, fallback...).Return(nil)

			assert.NoError(t, ec.ensureSourceGuard(test.addr, HostIfName))
		})
	}
}

func TestCmdDelRemovesSourceFallback(t *testing.T) {
	ctrl := gomock.NewController(t)
	ipt := mock_iptables.NewMockIPTablesIface(ctrl)
	ec := egressContext{
		IPTablesIface: ipt,
		ContainerID:   "container-a",
		SnatChain:     snatChainV4,
		SnatComment:   `name: "aws-cni" id: "container-a"`,
		NetConf:       &NetConf{NetConf: types.NetConf{Name: "aws-cni"}, IfName: egressIPv4InterfaceName},
		Log:           logger.New(&logger.Configuration{LogLevel: "ERROR"}),
	}
	own := `-A PREROUTING -s 169.254.172.10/32 ! -i vethxxxx -m comment --comment "AWS CNI egress source fallback id=container-a veth=vethxxxx" -j DROP`
	other := `-A PREROUTING -s 169.254.172.11/32 ! -i vethyyyy -m comment --comment "AWS CNI egress source fallback id=container-b veth=vethyyyy" -j DROP`

	ipt.EXPECT().List("nat", "POSTROUTING").Return(nil, nil)
	ipt.EXPECT().List("raw", "PREROUTING").Return([]string{own, other}, nil)
	ipt.EXPECT().Delete("raw", "PREROUTING", "-s", "169.254.172.10/32", "!", "-i", "vethxxxx",
		"-m", "comment", "--comment", "AWS CNI egress source fallback id=container-a veth=vethxxxx", "-j", "DROP").
		Return(nil)

	assert.NoError(t, ec.cmdDelEgress(true))
}

func TestRemoveJumpsToChainPreservesQuotedComments(t *testing.T) {
	ctrl := gomock.NewController(t)
	ipt := mock_iptables.NewMockIPTablesIface(ctrl)
	rule := `-A POSTROUTING -s 169.254.172.10/32 -j CNI-E4-old -m comment --comment "name: \"aws-cni\" id: \"container-a\""`
	other := `-A POSTROUTING -s 169.254.172.11/32 -j CNI-E4-other`

	ipt.EXPECT().List("nat", "POSTROUTING").Return([]string{rule, other}, nil)
	ipt.EXPECT().Delete("nat", "POSTROUTING",
		"-s", "169.254.172.10/32",
		"-j", "CNI-E4-old",
		"-m", "comment", "--comment", `name: "aws-cni" id: "container-a"`,
	).Return(nil)

	assert.NoError(t, removeJumpsToChain(ipt, "nat", "POSTROUTING", "CNI-E4-old"))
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
		SnatComment:   `name: "aws-cni" id: "owner"`,
	}

	ipt.EXPECT().List("nat", "POSTROUTING").Return([]string{
		`-A POSTROUTING -s 169.254.172.50/32 -j CNI-E4-owner -m comment --comment "name: \"aws-cni\" id: \"owner\""`,
		`-A POSTROUTING -s 169.254.172.53/32 -j CNI-E4-other -m comment --comment "name: \"aws-cni\" id: \"other\""`,
		`-A POSTROUTING -s fd00::ac:10/128 -j CNI-E6-owner -m comment --comment "name: \"aws-cni\" id: \"owner\""`,
	}, nil)

	ips, err := ec.findEgressIPsForOwner(true)
	assert.NoError(t, err)
	assert.Len(t, ips, 1)
	assert.Equal(t, "169.254.172.50", ips[0].String())
}
