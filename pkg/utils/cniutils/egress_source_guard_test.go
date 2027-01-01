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

package cniutils

import (
	"errors"
	"net"
	"os"
	"path/filepath"
	"testing"

	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"

	mock_iptables "github.com/aws/amazon-vpc-cni-k8s/pkg/iptableswrapper/mocks"
)

func TestEgressSourceGuardRule(t *testing.T) {
	tests := []struct {
		subnet string
		cidr   string
	}{
		{subnet: EgressSubnetV4, cidr: "169.254.172.10/22"},
		{subnet: EgressSubnetV6, cidr: "fd00::ac:10/118"},
	}
	for _, test := range tests {
		t.Run(test.subnet, func(t *testing.T) {
			// The egress plugin builds its subnet from the IPAM address mask.
			_, ipNet, err := net.ParseCIDR(test.cidr)
			assert.NoError(t, err)
			assert.Equal(t, test.subnet, ipNet.String())
			assert.Equal(t, []string{
				"-s", test.subnet,
				"-m", "rpfilter", "--invert",
				"-m", "comment", "--comment", "AWS CNI egress source validation",
				"-j", "DROP",
			}, EgressSourceGuardRule(test.subnet))
		})
	}
}

func TestEnsureEgressSourceGuardIdempotent(t *testing.T) {
	lockPath := filepath.Join(t.TempDir(), "run", "guard.lock")
	ipt := mock_iptables.NewMockIptables()

	assert.NoError(t, EnsureEgressSourceGuard(ipt, EgressSubnetV4, lockPath))
	assert.NoError(t, EnsureEgressSourceGuard(ipt, EgressSubnetV4, lockPath))

	assert.Equal(t, [][]string{EgressSourceGuardRule(EgressSubnetV4)}, ipt.DataplaneState["raw"]["PREROUTING"])
}

func TestEnsureEgressSourceGuardErrors(t *testing.T) {
	const cmd = "running [/usr/sbin/iptables -t raw -I PREROUTING 1 -s 169.254.172.0/22 -m rpfilter --invert " +
		"-m comment --comment AWS CNI egress source validation -j DROP --wait]: exit status 2: "
	tests := []struct {
		name       string
		failCheck  bool
		msg        string
		rpfilter   bool
		wantSubstr string
	}{
		{
			name:     "legacy match not loadable",
			msg:      "iptables v1.8.4 (legacy): Couldn't load match `rpfilter':No such file or directory",
			rpfilter: true,
		},
		{
			name:     "nft extension not supported",
			msg:      "Warning: Extension rpfilter revision 0 not supported, missing kernel module?\niptables: No chain/target/match by that name.",
			rpfilter: true,
		},
		{
			name:      "check fails on missing match",
			failCheck: true,
			msg:       "iptables v1.8.8 (nf_tables): Couldn't load match `rpfilter':No such file or directory",
			rpfilter:  true,
		},
		{
			name:       "xtables lock timeout",
			msg:        "Another app is currently holding the xtables lock. Stopped waiting after 30s.",
			wantSubstr: "failed to add source guard for 169.254.172.0/22",
		},
		{
			name:       "check fails on lock timeout",
			failCheck:  true,
			msg:        "Another app is currently holding the xtables lock. Stopped waiting after 30s.",
			wantSubstr: "failed to check source guard for 169.254.172.0/22",
		},
	}
	rule := make([]interface{}, 0, len(EgressSourceGuardRule(EgressSubnetV4)))
	for _, arg := range EgressSourceGuardRule(EgressSubnetV4) {
		rule = append(rule, arg)
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			ipt := mock_iptables.NewMockIPTablesIface(ctrl)
			iptErr := errors.New(cmd + test.msg)
			if test.failCheck {
				ipt.EXPECT().Exists("raw", "PREROUTING", rule...).Return(false, iptErr)
			} else {
				ipt.EXPECT().Exists("raw", "PREROUTING", rule...).Return(false, nil)
				ipt.EXPECT().Insert("raw", "PREROUTING", 1, rule...).Return(iptErr)
			}

			err := EnsureEgressSourceGuard(ipt, EgressSubnetV4, filepath.Join(t.TempDir(), "guard.lock"))
			assert.Error(t, err)
			assert.Equal(t, test.rpfilter, errors.Is(err, ErrRpfilterMatchMissing))
			assert.ErrorContains(t, err, test.msg)
			if test.rpfilter {
				assert.ErrorContains(t, err, "kernel lacks the iptables rpfilter match")
			} else {
				assert.ErrorContains(t, err, test.wantSubstr)
			}
		})
	}
}

func TestEnsureEgressSourceGuardForced(t *testing.T) {
	forced := filepath.Join(t.TempDir(), "force")
	assert.NoError(t, os.WriteFile(forced, nil, 0o600))
	old := forceFallbackPath
	forceFallbackPath = forced
	defer func() { forceFallbackPath = old }()

	ipt := mock_iptables.NewMockIptables()
	err := EnsureEgressSourceGuard(ipt, EgressSubnetV4, filepath.Join(t.TempDir(), "guard.lock"))
	assert.ErrorIs(t, err, ErrRpfilterMatchMissing)
	assert.Empty(t, ipt.DataplaneState["raw"]["PREROUTING"])
}

func TestEgressSourceFallbackLifecycle(t *testing.T) {
	tests := []struct {
		name    string
		ip      net.IP
		otherIP net.IP
		src     string
	}{
		{name: "ipv4", ip: net.ParseIP("169.254.172.10"), otherIP: net.ParseIP("169.254.172.11"), src: "169.254.172.10/32"},
		{name: "ipv6", ip: net.ParseIP("fd00::ac:10"), otherIP: net.ParseIP("fd00::ac:11"), src: "fd00::ac:10/128"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			lockPath := filepath.Join(t.TempDir(), "guard.lock")
			ipt := mock_iptables.NewMockIptables()
			chain := func() [][]string { return ipt.DataplaneState["raw"]["PREROUTING"] }

			assert.NoError(t, EnsureEgressSourceFallback(ipt, test.ip, "veth-a", "pod-a", lockPath))
			assert.NoError(t, EnsureEgressSourceFallback(ipt, test.ip, "veth-a", "pod-a", lockPath))
			assert.Equal(t, [][]string{{
				"-s", test.src, "!", "-i", "veth-a",
				"-m", "comment", "--comment", "AWS CNI egress source fallback id=pod-a veth=veth-a",
				"-j", "DROP",
			}}, chain())

			assert.NoError(t, EnsureEgressSourceFallback(ipt, test.otherIP, "veth-c", "pod-c", lockPath))
			assert.NoError(t, EnsureEgressSourceFallback(ipt, test.ip, "veth-b", "pod-b", lockPath))
			assert.ElementsMatch(t, [][]string{
				EgressSourceFallbackRule(test.ip, "veth-b", "pod-b"),
				EgressSourceFallbackRule(test.otherIP, "veth-c", "pod-c"),
			}, chain())

			assert.NoError(t, RemoveEgressSourceFallback(ipt, "pod-b", lockPath))
			assert.NoError(t, RemoveEgressSourceFallback(ipt, "pod-b", lockPath))
			assert.Equal(t, [][]string{EgressSourceFallbackRule(test.otherIP, "veth-c", "pod-c")}, chain())
		})
	}
}

func TestRemoveStaleEgressSourceFallback(t *testing.T) {
	lockPath := filepath.Join(t.TempDir(), "guard.lock")
	ipt := mock_iptables.NewMockIptables()
	assert.NoError(t, ipt.Insert("raw", "PREROUTING", 1, EgressSourceGuardRule(EgressSubnetV4)...))
	assert.NoError(t, EnsureEgressSourceFallback(ipt, net.ParseIP("169.254.172.10"), "veth-live", "pod-live", lockPath))
	assert.NoError(t, EnsureEgressSourceFallback(ipt, net.ParseIP("169.254.172.11"), "veth-gone", "pod-gone", lockPath))

	assert.NoError(t, RemoveStaleEgressSourceFallback(ipt, lockPath, func(name string) bool { return name == "veth-live" }))
	assert.ElementsMatch(t, [][]string{
		EgressSourceFallbackRule(net.ParseIP("169.254.172.10"), "veth-live", "pod-live"),
		EgressSourceGuardRule(EgressSubnetV4),
	}, ipt.DataplaneState["raw"]["PREROUTING"])
}
