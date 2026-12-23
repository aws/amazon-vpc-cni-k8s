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
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"

	"github.com/aws/amazon-vpc-cni-k8s/pkg/iptableswrapper"
	"github.com/aws/amazon-vpc-cni-k8s/pkg/utils/cniutils"
)

const (
	sourceGuardTable   = "raw"
	sourceGuardChain   = "PREROUTING"
	sourceGuardComment = "AWS CNI egress source validation"
)

var sourceGuardLockPath = "/run/aws-cni-egress-source-guard.lock"

// sourceGuardRule drops packets sourced from the egress subnet that did not
// arrive on the interface their source routes through (each pod's host veth).
func sourceGuardRule(subnet *net.IPNet) []string {
	return []string{
		"-s", subnet.String(),
		"-m", "rpfilter", "--invert",
		"-m", "comment", "--comment", sourceGuardComment,
		"-j", "DROP",
	}
}

// ensureSourceGuard installs the node-wide source guard for the egress subnet
// if it is not already present.
func (ec *egressContext) ensureSourceGuard(addr net.IPNet) error {
	subnet := &net.IPNet{IP: addr.IP.Mask(addr.Mask), Mask: addr.Mask}
	rule := sourceGuardRule(subnet)

	// Serialize the check and insert so concurrent ADDs do not add duplicate rules.
	lock, err := os.OpenFile(sourceGuardLockPath, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return fmt.Errorf("failed to open source guard lock: %v", err)
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return fmt.Errorf("failed to lock source guard: %v", err)
	}

	exists, err := ec.IPTablesIface.Exists(sourceGuardTable, sourceGuardChain, rule...)
	if err != nil {
		return fmt.Errorf("failed to check source guard for %s: %v", subnet, err)
	}
	if exists {
		return nil
	}
	if err := ec.IPTablesIface.Insert(sourceGuardTable, sourceGuardChain, 1, rule...); err != nil {
		return fmt.Errorf("failed to add source guard for %s: %v", subnet, err)
	}
	return nil
}

func isEgressChain(chain string) bool {
	return strings.HasPrefix(chain, "CNI-E4-") || strings.HasPrefix(chain, "CNI-E6-")
}

func splitIPTablesFields(rule string) []string {
	var fields []string
	var field strings.Builder
	var quote byte
	escaped := false
	flush := func() {
		if field.Len() > 0 {
			fields = append(fields, field.String())
			field.Reset()
		}
	}
	for i := 0; i < len(rule); i++ {
		char := rule[i]
		if escaped {
			field.WriteByte(char)
			escaped = false
			continue
		}
		if char == '\\' {
			escaped = true
			continue
		}
		if quote != 0 {
			if char == quote {
				quote = 0
			} else {
				field.WriteByte(char)
			}
			continue
		}
		if char == '"' || char == '\'' {
			quote = char
			continue
		}
		if char == ' ' || char == '\t' {
			flush()
			continue
		}
		field.WriteByte(char)
	}
	flush()
	return fields
}

func parseRule(fields []string) (source, target, comment string, negated bool) {
	if len(fields) < 4 || fields[0] != "-A" {
		return "", "", "", false
	}
	for i := 2; i < len(fields); i++ {
		if fields[i] == "!" {
			negated = true
			continue
		}
		if i+1 >= len(fields) {
			break
		}
		switch fields[i] {
		case "-s":
			source = fields[i+1]
		case "-j":
			target = fields[i+1]
		case "--comment":
			comment = fields[i+1]
		}
	}
	return source, target, comment, negated
}

func removeJumpsToChain(ipt iptableswrapper.IPTablesIface, table, chainName, targetChain string) error {
	rules, err := ipt.List(table, chainName)
	if err != nil {
		return err
	}
	for _, rule := range rules {
		fields := splitIPTablesFields(rule)
		if len(fields) < 4 || fields[0] != "-A" || fields[1] != chainName {
			continue
		}
		_, target, _, negated := parseRule(fields)
		if negated || target != targetChain {
			continue
		}
		if err := ipt.Delete(table, chainName, fields[2:]...); err != nil && !cniutils.IsIptableTargetNotExist(err) {
			return err
		}
	}
	return nil
}

func parseRuleSourceIP(source string) net.IP {
	if ip := net.ParseIP(source); ip != nil {
		return ip
	}
	ip, _, err := net.ParseCIDR(source)
	if err != nil {
		return nil
	}
	return ip
}

// findEgressIPsForOwner returns addresses that still have SNAT state owned by
// this container. It lets DEL clean up after the netns is gone.
func (ec *egressContext) findEgressIPsForOwner(ipv4 bool) ([]net.IP, error) {
	found := make(map[string]net.IP)
	matchesFamily := func(ip net.IP) bool {
		if ipv4 {
			return ip.To4() != nil
		}
		return ip.To4() == nil
	}
	add := func(ip net.IP) {
		if ip != nil && matchesFamily(ip) {
			found[ip.String()] = ip
		}
	}

	natRules, err := ec.IPTablesIface.List("nat", "POSTROUTING")
	if err != nil {
		return nil, err
	}
	for _, rule := range natRules {
		source, target, comment, negated := parseRule(splitIPTablesFields(rule))
		if negated || comment != ec.SnatComment || !isEgressChain(target) {
			continue
		}
		add(parseRuleSourceIP(source))
	}

	ips := make([]net.IP, 0, len(found))
	for _, ip := range found {
		ips = append(ips, ip)
	}
	sort.Slice(ips, func(i, j int) bool { return ips[i].String() < ips[j].String() })
	return ips, nil
}

func (ec *egressContext) ipamNetworkDir() string {
	dataDir := ec.NetConf.IPAMDataDir
	if dataDir == "" {
		dataDir = "/var/lib/cni/networks"
	}
	return filepath.Join(dataDir, ec.NetConf.Name)
}

func (ec *egressContext) allocatedIPs() (map[string]struct{}, error) {
	if ec.NetConf.IPAM.Type != "host-local" {
		return nil, nil
	}
	entries, err := os.ReadDir(ec.ipamNetworkDir())
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	allocated := make(map[string]struct{}, len(entries))
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		if ip := net.ParseIP(entry.Name()); ip != nil {
			allocated[ip.String()] = struct{}{}
		}
	}
	return allocated, nil
}

// gcStaleSNAT removes SNAT state for addresses that host-local IPAM no longer
// has allocated. It preserves state for any address still allocated, including
// pre-fix pods until they are recreated.
func (ec *egressContext) gcStaleSNAT(ipv4 bool) error {
	if ec.NetConf.IPAM.Type != "host-local" {
		return nil
	}
	if _, err := os.Stat(ec.ipamNetworkDir()); err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	// List rules before reading allocations: an IP is allocated before its rule
	// is added, so any rule seen here has its allocation visible below.
	rules, err := ec.IPTablesIface.List("nat", "POSTROUTING")
	if err != nil {
		return err
	}
	allocated, err := ec.allocatedIPs()
	if err != nil || allocated == nil {
		return err
	}
	commentPrefix := fmt.Sprintf("name: %q id: ", ec.NetConf.Name)
	activeChains := make(map[string]bool)
	staleChains := make(map[string]bool)
	var gcErr error
	for _, rule := range rules {
		fields := splitIPTablesFields(rule)
		source, target, comment, negated := parseRule(fields)
		ip := parseRuleSourceIP(source)
		if negated || ip == nil || !isEgressChain(target) || !strings.HasPrefix(comment, commentPrefix) {
			continue
		}
		if ipv4 && (ip.To4() == nil || !strings.HasPrefix(target, "CNI-E4-")) {
			continue
		}
		if !ipv4 && (ip.To4() != nil || !strings.HasPrefix(target, "CNI-E6-")) {
			continue
		}
		if _, ok := allocated[ip.String()]; ok {
			activeChains[target] = true
			continue
		}
		if err := ec.IPTablesIface.Delete("nat", "POSTROUTING", fields[2:]...); err != nil &&
			!cniutils.IsIptableTargetNotExist(err) {
			gcErr = errors.Join(gcErr, err)
			continue
		}
		staleChains[target] = true
	}
	for chain := range staleChains {
		if activeChains[chain] {
			continue
		}
		if err := removeJumpsToChain(ec.IPTablesIface, "nat", "POSTROUTING", chain); err != nil {
			gcErr = errors.Join(gcErr, err)
			continue
		}
		if err := ec.IPTablesIface.ClearChain("nat", chain); err != nil && !cniutils.IsIptableTargetNotExist(err) {
			gcErr = errors.Join(gcErr, err)
			continue
		}
		if err := ec.IPTablesIface.DeleteChain("nat", chain); err != nil && !cniutils.IsIptableTargetNotExist(err) {
			gcErr = errors.Join(gcErr, err)
		}
	}
	return gcErr
}
