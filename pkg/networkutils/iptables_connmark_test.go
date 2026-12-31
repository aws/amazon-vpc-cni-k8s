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

package networkutils

import (
	"fmt"
	"testing"

	"github.com/aws/amazon-vpc-cni-k8s/pkg/iptableswrapper"
	mock_iptables "github.com/aws/amazon-vpc-cni-k8s/pkg/iptableswrapper/mocks"
	"github.com/coreos/go-iptables/iptables"
	"github.com/pkg/errors"
	"github.com/stretchr/testify/assert"

	"github.com/golang/mock/gomock"
)

func TestIptablesConnmarkSetup(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockIpt := mock_iptables.NewMockIptables()
	connmark := &iptablesConnmark{
		vethPrefix: "eni",
		mark:       0x80,
		newIptables: func(protocol iptables.Protocol) (iptableswrapper.IPTablesIface, error) {
			return mockIpt, nil
		},
	}
	exemptCIDRs := []string{"10.0.1.1/20", "10.0.2.2/20"}
	err := connmark.Setup(exemptCIDRs)
	assert.NoError(t, err)
	// Verify chain was created
	exists, _ := mockIpt.ChainExists("nat", connmarkChainName)
	assert.True(t, exists)

	//Verify Jump Rule Exists
	exists, _ = mockIpt.Exists("nat", "PREROUTING", "-i", "eni+", "-m", "comment", "--comment", "AWS, outbound connections", "-j", connmarkChainName)
	assert.True(t, exists)

	// Verify Cidr rules
	for _, cidr := range exemptCIDRs {
		exists, _ := mockIpt.Exists("nat", connmarkChainName, "-d", cidr, "-m", "comment", "--comment", "AWS CONNMARK CHAIN", "-j", "RETURN")
		assert.True(t, exists)
	}

	// Verify Restore Mark Exists
	exists, _ = mockIpt.Exists("nat", "PREROUTING", "-m", "comment", "--comment", "AWS, CONNMARK", "-j", "CONNMARK", "--restore-mark", "--mask", fmt.Sprintf("%#x", uint32(0x80)))
	assert.True(t, exists)

	// Verify set mark rule exists
	exists, _ = mockIpt.Exists("nat", connmarkChainName, "-m", "comment", "--comment", "AWS, CONNMARK", "-j", "CONNMARK", "--set-xmark", fmt.Sprintf("%#x/%#x", uint32(0x80), uint32(0x80)))
	assert.True(t, exists)

	// Test idempotent behavior
	err = connmark.Setup(exemptCIDRs)
	assert.NoError(t, err)
	// Verify chain was created
	exists, _ = mockIpt.ChainExists("nat", connmarkChainName)
	assert.True(t, exists)

	//Verify Jump Rule Exists
	exists, _ = mockIpt.Exists("nat", "PREROUTING", "-i", "eni+", "-m", "comment", "--comment", "AWS, outbound connections", "-j", connmarkChainName)
	assert.True(t, exists)

	// Verify Cidr rules
	for _, cidr := range exemptCIDRs {
		exists, _ := mockIpt.Exists("nat", connmarkChainName, "-d", cidr, "-m", "comment", "--comment", "AWS CONNMARK CHAIN", "-j", "RETURN")
		assert.True(t, exists)
	}

	// Verify Restore Mark Exists
	exists, _ = mockIpt.Exists("nat", "PREROUTING", "-m", "comment", "--comment", "AWS, CONNMARK", "-j", "CONNMARK", "--restore-mark", "--mask", fmt.Sprintf("%#x", uint32(0x80)))
	assert.True(t, exists)

	// Verify set mark rule exists
	exists, _ = mockIpt.Exists("nat", connmarkChainName, "-m", "comment", "--comment", "AWS, CONNMARK", "-j", "CONNMARK", "--set-xmark", fmt.Sprintf("%#x/%#x", uint32(0x80), uint32(0x80)))
	assert.True(t, exists)

}

func TestIptablesConnmarkSetup_NewIptablesError(t *testing.T) {
	connmark := &iptablesConnmark{
		vethPrefix: "eni",
		mark:       0x80,
		newIptables: func(protocol iptables.Protocol) (iptableswrapper.IPTablesIface, error) {
			return nil, errors.New("iptables init failed")
		},
	}

	err := connmark.Setup([]string{"10.0.0.0/8"})
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "iptables init failed")
}

func TestIptablesConnmarkSetup_EmptyCIDRs(t *testing.T) {
	connmark := &iptablesConnmark{
		vethPrefix: "eni",
		mark:       0x80,
		newIptables: func(protocol iptables.Protocol) (iptableswrapper.IPTablesIface, error) {
			return mock_iptables.NewMockIptables(), nil
		},
	}

	err := connmark.Setup([]string{})
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "exemptCIDRs cannot be empty")
}
func TestIptablesConnmarkSetup_StaleRulesRemoved(t *testing.T) {
	mockIpt := mock_iptables.NewMockIptables()
	connmark := &iptablesConnmark{
		vethPrefix: "eni",
		mark:       0x80,
		newIptables: func(protocol iptables.Protocol) (iptableswrapper.IPTablesIface, error) {
			return mockIpt, nil
		},
	}

	// Setup with initial CIDRs
	err := connmark.Setup([]string{"10.0.0.0/8", "172.16.0.0/12"})
	assert.NoError(t, err)

	// Verify both CIDRs exist
	exists, _ := mockIpt.Exists("nat", connmarkChainName, "-d", "10.0.0.0/8", "-m", "comment", "--comment", "AWS CONNMARK CHAIN", "-j", "RETURN")
	assert.True(t, exists)
	exists, _ = mockIpt.Exists("nat", connmarkChainName, "-d", "172.16.0.0/12", "-m", "comment", "--comment", "AWS CONNMARK CHAIN", "-j", "RETURN")
	assert.True(t, exists)

	// Setup again with only one CIDR
	err = connmark.Setup([]string{"10.0.0.0/8"})
	assert.NoError(t, err)

	// Verify stale CIDR is removed
	exists, _ = mockIpt.Exists("nat", connmarkChainName, "-d", "172.16.0.0/12", "-m", "comment", "--comment", "AWS CONNMARK CHAIN", "-j", "RETURN")
	assert.False(t, exists)

	// Verify remaining CIDR still exists
	exists, _ = mockIpt.Exists("nat", connmarkChainName, "-d", "10.0.0.0/8", "-m", "comment", "--comment", "AWS CONNMARK CHAIN", "-j", "RETURN")
	assert.True(t, exists)
}

// TestIptablesConnmarkSetup_KeepsSetMarkRule verifies that a repeated Setup leaves the set mark rule in place, as
// connections opened while it is missing are never marked.
func TestIptablesConnmarkSetup_KeepsSetMarkRule(t *testing.T) {
	mockIpt := &deleteRecorder{MockIptables: mock_iptables.NewMockIptables()}
	connmark := &iptablesConnmark{
		vethPrefix: "eni",
		mark:       0x80,
		newIptables: func(protocol iptables.Protocol) (iptableswrapper.IPTablesIface, error) {
			return mockIpt, nil
		},
	}
	assert.NoError(t, connmark.Setup([]string{"10.0.0.0/8", "172.16.0.0/12"}))
	assert.NoError(t, connmark.Setup([]string{"10.0.0.0/8", "192.168.0.0/16"}))

	setMarkRule := []string{"-m", "comment", "--comment", "AWS, CONNMARK", "-j", "CONNMARK", "--set-xmark", "0x80/0x80"}
	assert.NotContains(t, mockIpt.deleted, setMarkRule)
	// The CIDR rules must stay ahead of the set mark rule
	assert.Equal(t, [][]string{
		{"-N", connmarkChainName},
		{"-d", "192.168.0.0/16", "-m", "comment", "--comment", "AWS CONNMARK CHAIN", "-j", "RETURN"},
		{"-d", "10.0.0.0/8", "-m", "comment", "--comment", "AWS CONNMARK CHAIN", "-j", "RETURN"},
		setMarkRule,
	}, mockIpt.DataplaneState["nat"][connmarkChainName])
}

func TestIptablesConnmarkSetup_LegacyRuleDeleted(t *testing.T) {
	mockIpt := mock_iptables.NewMockIptables()

	// Pre-add legacy rule with state match
	_ = mockIpt.NewChain("nat", connmarkChainName)
	legacyRule := []string{"-i", "eni+", "-m", "comment", "--comment", "AWS, outbound connections", "-m", "state", "--state", "NEW", "-j", connmarkChainName}
	_ = mockIpt.Append("nat", "PREROUTING", legacyRule...)

	// Verify legacy rule exists
	exists, _ := mockIpt.Exists("nat", "PREROUTING", legacyRule...)
	assert.True(t, exists)

	connmark := &iptablesConnmark{
		vethPrefix: "eni",
		mark:       0x80,
		newIptables: func(protocol iptables.Protocol) (iptableswrapper.IPTablesIface, error) {
			return mockIpt, nil
		},
	}

	err := connmark.Setup([]string{"10.0.0.0/8"})
	assert.NoError(t, err)

	// Verify legacy rule is deleted
	exists, _ = mockIpt.Exists("nat", "PREROUTING", legacyRule...)
	assert.False(t, exists)

	// Verify new jump rule exists (without state match)
	exists, _ = mockIpt.Exists("nat", "PREROUTING", "-i", "eni+", "-m", "comment", "--comment", "AWS, outbound connections", "-j", connmarkChainName)
	assert.True(t, exists)
}

func TestIptablesConnmarkSetup_ZeroCIDRNormalization(t *testing.T) {
	mockIpt := mock_iptables.NewMockIptables()
	connmark := &iptablesConnmark{
		vethPrefix: "eni",
		mark:       0x80,
		newIptables: func(protocol iptables.Protocol) (iptableswrapper.IPTablesIface, error) {
			return mockIpt, nil
		},
	}

	err := connmark.Setup([]string{"0.0.0.0/0"})
	assert.NoError(t, err)

	exists, _ := mockIpt.Exists("nat", connmarkChainName, "-d", "0.0.0.0/0", "-m", "comment", "--comment", "AWS CONNMARK CHAIN", "-j", "RETURN")
	assert.True(t, exists, "exclusion rule should exist after first Setup")

	err = connmark.Setup([]string{"0.0.0.0/0"})
	assert.NoError(t, err)

	exists, _ = mockIpt.Exists("nat", connmarkChainName, "-d", "0.0.0.0/0", "-m", "comment", "--comment", "AWS CONNMARK CHAIN", "-j", "RETURN")
	assert.True(t, exists, "exclusion rule should survive second Setup")
}

func TestIptablesConnmarkCleanup(t *testing.T) {
	mockIpt := mock_iptables.NewMockIptables()
	nftCleanupCalled := 0
	connmark := &iptablesConnmark{
		vethPrefix: "eni",
		mark:       0x80,
		newIptables: func(protocol iptables.Protocol) (iptableswrapper.IPTablesIface, error) {
			return mockIpt, nil
		},
		cleanupNftables: func() error {
			nftCleanupCalled++
			return nil
		},
	}

	// Setup first
	err := connmark.Setup([]string{"10.0.0.0/8", "172.16.0.0/12"})
	assert.NoError(t, err)
	assert.Equal(t, 1, nftCleanupCalled, "Setup should run cross-backend cleanup once")

	// Verify rules exist before cleanup
	exists, _ := mockIpt.ChainExists("nat", connmarkChainName)
	assert.True(t, exists)
	exists, _ = mockIpt.Exists("nat", "PREROUTING", "-i", "eni+", "-m", "comment", "--comment", "AWS, outbound connections", "-j", connmarkChainName)
	assert.True(t, exists)
	exists, _ = mockIpt.Exists("nat", "PREROUTING", "-m", "comment", "--comment", "AWS, CONNMARK", "-j", "CONNMARK", "--restore-mark", "--mask", fmt.Sprintf("%#x", uint32(0x80)))
	assert.True(t, exists)

	// Cleanup
	err = connmark.Cleanup()
	assert.NoError(t, err)

	// Verify jump rule removed
	exists, _ = mockIpt.Exists("nat", "PREROUTING", "-i", "eni+", "-m", "comment", "--comment", "AWS, outbound connections", "-j", connmarkChainName)
	assert.False(t, exists, "jump rule should be deleted")

	// Verify restore-mark rule removed
	exists, _ = mockIpt.Exists("nat", "PREROUTING", "-m", "comment", "--comment", "AWS, CONNMARK", "-j", "CONNMARK", "--restore-mark", "--mask", fmt.Sprintf("%#x", uint32(0x80)))
	assert.False(t, exists, "restore-mark rule should be deleted")

	// Verify chain deleted
	exists, _ = mockIpt.ChainExists("nat", connmarkChainName)
	assert.False(t, exists, "chain should be deleted")
}

func TestIptablesConnmarkCleanup_AlreadyClean(t *testing.T) {
	mockIpt := mock_iptables.NewMockIptables()
	nftCleanupCalled := 0
	connmark := &iptablesConnmark{
		vethPrefix: "eni",
		mark:       0x80,
		newIptables: func(protocol iptables.Protocol) (iptableswrapper.IPTablesIface, error) {
			return mockIpt, nil
		},
		cleanupNftables: func() error {
			nftCleanupCalled++
			return nil
		},
	}

	// Cleanup without prior Setup — should not error and should still run
	// the cross-backend cleanup once for the externalSNAT=true upgrade path.
	err := connmark.Cleanup()
	assert.NoError(t, err)
	assert.Equal(t, 1, nftCleanupCalled, "Cleanup should run cross-backend cleanup once when no prior Setup")
	assert.True(t, connmark.cleanupOnce.Load())

	// Subsequent Cleanup calls should not re-run the cross-backend cleanup.
	err = connmark.Cleanup()
	assert.NoError(t, err)
	assert.Equal(t, 1, nftCleanupCalled, "cross-backend cleanup should run at most once")
}
