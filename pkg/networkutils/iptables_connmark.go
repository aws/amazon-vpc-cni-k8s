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
	"slices"
	"sync/atomic"

	"github.com/aws/amazon-vpc-cni-k8s/pkg/iptableswrapper"
	"github.com/aws/amazon-vpc-cni-k8s/pkg/nft"
	"github.com/coreos/go-iptables/iptables"
	"github.com/google/nftables"
)

// iptablesConnmark implements Connmark using iptables-legacy backend.
// It manages rules in the nat table's PREROUTING chain and a dedicated
// AWS-CONNMARK-CHAIN-0 chain.
type iptablesConnmark struct {
	vethPrefix      string
	mark            uint32
	newIptables     func(iptables.Protocol) (iptableswrapper.IPTablesIface, error)
	cleanupOnce     atomic.Bool
	cleanupNftables func() error
}

const connmarkChainName string = "AWS-CONNMARK-CHAIN-0"
const defaultRouteCIDR = "0.0.0.0/0"

var _ Connmark = (*iptablesConnmark)(nil)

func newIptablesConnmark(vethPrefix string, mark uint32) (Connmark, error) {
	return &iptablesConnmark{
		vethPrefix:      vethPrefix,
		mark:            mark,
		newIptables:     iptableswrapper.NewIPTables,
		cleanupNftables: cleanupNFTStaleRules,
	}, nil
}

// Setup creates iptables connmark rules for SNAT. With vethPrefix="eni", mark=0x80,
// and exemptCIDRs=["10.0.0.0/8", "172.16.0.0/12"], the resulting rules look like:
//
//	nat/PREROUTING:
//	  -i eni+ -m comment --comment "AWS, outbound connections" -j AWS-CONNMARK-CHAIN-0
//	  -m comment --comment "AWS, CONNMARK" -j CONNMARK --restore-mark --mask 0x80
//
//	nat/AWS-CONNMARK-CHAIN-0:
//	  -d 10.0.0.0/8    -m comment --comment "AWS CONNMARK CHAIN" -j RETURN
//	  -d 172.16.0.0/12 -m comment --comment "AWS CONNMARK CHAIN" -j RETURN
//	  -m comment --comment "AWS, CONNMARK" -j CONNMARK --set-xmark 0x80/0x80
//
// On first successful setup, it also cleans up stale nftables connmark rules
// (table ip aws-cni) that may remain from a previous nftables-based backend.
func (c *iptablesConnmark) Setup(exemptCIDRs []string) error {
	if len(exemptCIDRs) == 0 {
		return fmt.Errorf("exemptCIDRs cannot be empty")
	}
	ipt, err := c.newIptables(iptables.ProtocolIPv4)
	if err != nil {
		return err
	}

	rules, err := c.buildRules(exemptCIDRs, ipt)
	if err != nil {
		return err
	}

	if err = c.applyRules(rules, ipt); err != nil {
		return err
	}
	if !c.cleanupOnce.Load() && c.cleanupNftables != nil {
		if err := c.cleanupNftables(); err != nil {
			return fmt.Errorf("failed to cleanup nft stale connmark rules: %w", err)
		}
		c.cleanupOnce.Store(true)
	}
	return nil
}

// cleanupNFTStaleRules removes the "aws-cni" nftables table that an earlier
// nftables-backed install may have left behind.
func cleanupNFTStaleRules() error {
	client, err := nft.New()
	if err != nil {
		log.Warnf("skipping nft stale-rule cleanup: nf_tables subsystem unavailable: %v", err)
		return nil
	}
	client.DelTable(&nftables.Table{
		Family: nftables.TableFamilyIPv4,
		Name:   nftTableName,
	})

	if err := client.Flush(); err != nil && !isNFTNotExistsError(err) {
		return err
	}
	return nil
}

// Cleanup removes all iptables connmark rules: the PREROUTING jump and restore-mark
// rules, and flushes/deletes the AWS-CONNMARK-CHAIN-0 chain.
func (c *iptablesConnmark) Cleanup() error {
	ipt, err := c.newIptables(iptables.ProtocolIPv4)
	if err != nil {
		return err
	}

	jumpRule := []string{"-i", c.vethPrefix + "+", "-m", "comment", "--comment", "AWS, outbound connections", "-j", connmarkChainName}
	err = ipt.Delete("nat", "PREROUTING", jumpRule...)
	if err != nil && !isNotExistError(err) {
		return err
	}

	restoreRule := []string{"-m", "comment", "--comment", "AWS, CONNMARK", "-j", "CONNMARK", "--restore-mark", "--mask", fmt.Sprintf("%#x", c.mark)}
	err = ipt.Delete("nat", "PREROUTING", restoreRule...)
	if err != nil && !isNotExistError(err) {
		return err
	}

	err = ipt.ClearChain("nat", connmarkChainName)
	if err != nil && !isNotExistError(err) {
		return err
	}

	err = ipt.DeleteChain("nat", connmarkChainName)
	if err != nil && !isNotExistError(err) {
		return err
	}

	if !c.cleanupOnce.Load() && c.cleanupNftables != nil {
		if err := c.cleanupNftables(); err != nil {
			return fmt.Errorf("failed to cleanup nft stale connmark rules: %w", err)
		}
		c.cleanupOnce.Store(true)
	}
	return nil
}

func (c *iptablesConnmark) buildRules(exemptCIDRs []string, ipt iptableswrapper.IPTablesIface) ([]iptablesRule, error) {
	if err := iptableswrapper.CreateChainIfNotExist(ipt, "nat", connmarkChainName); err != nil {
		return nil, err
	}

	var rules []iptablesRule
	// Force delete legacy rule with state match
	rules = append(rules, iptablesRule{
		name: "legacy connmark", shouldExist: false, table: "nat", chain: "PREROUTING",
		rule: []string{"-i", c.vethPrefix + "+", "-m", "comment", "--comment", "AWS, outbound connections",
			"-m", "state", "--state", "NEW", "-j", connmarkChainName},
	})

	// Jump rule
	rules = append(rules, iptablesRule{
		name: "connmark jump", shouldExist: true, table: "nat", chain: "PREROUTING",
		rule: []string{"-i", c.vethPrefix + "+", "-m", "comment", "--comment", "AWS, outbound connections", "-j", connmarkChainName},
	})

	// CIDR return rules
	for _, cidr := range exemptCIDRs {
		rule := []string{"-d", cidr, "-m", "comment", "--comment", "AWS CONNMARK CHAIN", "-j", "RETURN"}
		// Kernel will strip -d, if dst is 0.0.0.0/0
		if cidr == defaultRouteCIDR {
			rule = []string{"-m", "comment", "--comment", "AWS CONNMARK CHAIN", "-j", "RETURN"}
		}
		rules = append(rules, iptablesRule{
			name: connmarkChainName, shouldExist: true, table: "nat", chain: connmarkChainName,
			rule: rule,
		})
	}
	// Force delete restore-mark so the subsequent Append places it after the jump rule in PREROUTING
	rules = append(rules, iptablesRule{
		name:        "connmark to fwmark copy",
		shouldExist: false,
		table:       "nat",
		chain:       "PREROUTING",
		rule: []string{
			"-m", "comment", "--comment", "AWS, CONNMARK", "-j", "CONNMARK",
			"--restore-mark", "--mask", fmt.Sprintf("%#x", c.mark),
		},
	})

	// Restore mark rule
	rules = append(rules, iptablesRule{
		name: "restore mark", shouldExist: true, table: "nat", chain: "PREROUTING",
		rule: []string{"-m", "comment", "--comment", "AWS, CONNMARK", "-j", "CONNMARK", "--restore-mark", "--mask", fmt.Sprintf("%#x", c.mark)},
	})

	// Set mark rule
	setMarkRule := iptablesRule{
		name: "set connmark", shouldExist: true, table: "nat", chain: connmarkChainName,
		rule: []string{"-m", "comment", "--comment", "AWS, CONNMARK", "-j", "CONNMARK", "--set-xmark", fmt.Sprintf("%#x/%#x", c.mark, c.mark)},
	}

	// Compute stale rules (handles removed CIDRs). The set mark rule must count as wanted here. If it is treated as
	// stale, it is deleted and added back on every call, and connections opened in between are never marked.
	staleRules, err := computeStaleIptablesRules(ipt, "nat", connmarkChainName, append(slices.Clone(rules), setMarkRule), []string{connmarkChainName})
	if err != nil {
		return nil, err
	}
	rules = append(rules, staleRules...)
	rules = append(rules, setMarkRule)

	log.Debugf("iptableRules: %+v", rules)

	return rules, nil
}

func (c *iptablesConnmark) applyRules(rules []iptablesRule, ipt iptableswrapper.IPTablesIface) error {
	for _, rule := range rules {
		exists, err := ipt.Exists(rule.table, rule.chain, rule.rule...)
		if err != nil {
			return err
		}

		if !exists && rule.shouldExist {
			if rule.name == connmarkChainName { // CIDR rules
				err = ipt.Insert(rule.table, rule.chain, 1, rule.rule...)
			} else {
				err = ipt.Append(rule.table, rule.chain, rule.rule...)
			}
			if err != nil {
				return err
			}
		} else if exists && !rule.shouldExist {
			err = ipt.Delete(rule.table, rule.chain, rule.rule...)
			if err != nil {
				log.Errorf("Failed to delete rule %v: %v", rule.rule, err)
				return err
			}
		}
	}
	return nil
}
