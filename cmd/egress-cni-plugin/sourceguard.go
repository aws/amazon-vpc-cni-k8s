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

	cnipluginsutils "github.com/containernetworking/plugins/pkg/utils"
	"github.com/vishvananda/netlink"

	"github.com/aws/amazon-vpc-cni-k8s/pkg/iptableswrapper"
	"github.com/aws/amazon-vpc-cni-k8s/pkg/utils/cniutils"
)

const (
	sourceGuardTable        = "raw"
	sourceGuardTempPrefix   = "aws-cni-source-guard-temp-"
	sourceGuardOutputPrefix = "aws-cni-source-guard-output-"
)

var conntrackDeleteFilters = netlink.ConntrackDeleteFilters

func sourceGuardTempRule(src net.IP, chain string) []string {
	return []string{
		"-s", src.String(),
		"-m", "comment", "--comment", sourceGuardTempPrefix + chain,
		"-j", "DROP",
	}
}

func sourceGuardOutputRule(src net.IP, chain string) []string {
	return []string{
		"-s", src.String(),
		"-m", "comment", "--comment", sourceGuardOutputPrefix + chain,
		"-j", "DROP",
	}
}

func sourceGuardChainFor(network string, src net.IP, owner string) string {
	prefix := "G4-"
	if src.To4() == nil {
		prefix = "G6-"
	}
	return cnipluginsutils.MustFormatChainNameWithPrefix(network, src.String()+"|"+owner, prefix)
}

func (ec *egressContext) sourceGuardChain(src net.IP) string {
	return sourceGuardChainFor(ec.NetConf.Name, src, ec.ContainerID)
}

func isEgressChain(chain string) bool {
	return strings.HasPrefix(chain, "CNI-E4-") || strings.HasPrefix(chain, "CNI-E6-") ||
		strings.HasPrefix(chain, "CNI-G4-") || strings.HasPrefix(chain, "CNI-G6-")
}

func ruleSourceMatches(ruleSource string, src net.IP) bool {
	if ruleSource == src.String() {
		return true
	}
	ip, network, err := net.ParseCIDR(ruleSource)
	if err != nil || !ip.Equal(src) {
		return false
	}
	ones, bits := network.Mask.Size()
	if src.To4() != nil {
		return bits == 32 && ones == 32
	}
	return bits == 128 && ones == 128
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

func removeStaleChainJumps(ipt iptableswrapper.IPTablesIface, table, chainName string, src net.IP, keepChain string) error {
	rules, err := ipt.List(table, chainName)
	if err != nil {
		return err
	}
	for _, rule := range rules {
		fields := splitIPTablesFields(rule)
		if len(fields) < 4 || fields[0] != "-A" || fields[1] != chainName {
			continue
		}
		source, target, comment, negated := parseRule(fields)
		if negated || !ruleSourceMatches(source, src) {
			continue
		}
		if comment == sourceGuardTempPrefix+keepChain || comment == sourceGuardOutputPrefix+keepChain {
			continue
		}
		if strings.HasPrefix(comment, sourceGuardTempPrefix) || strings.HasPrefix(comment, sourceGuardOutputPrefix) {
			if err := ipt.Delete(table, chainName, fields[2:]...); err != nil && !cniutils.IsIptableTargetNotExist(err) {
				return err
			}
			continue
		}
		if !isEgressChain(target) || target == keepChain {
			continue
		}
		// Only remove the jump for this source IP. A chain may also be
		// referenced by another live IP, so leave chain reclamation to
		// gcStaleSNAT, which checks IPAM allocations.
		if err := ipt.Delete(table, chainName, fields[2:]...); err != nil && !cniutils.IsIptableTargetNotExist(err) {
			return err
		}
	}
	return nil
}

func flushConntrackForIP(src net.IP) error {
	var family netlink.InetFamily = netlink.FAMILY_V4
	if src.To4() == nil {
		family = netlink.FAMILY_V6
	}
	filterTypes := []netlink.ConntrackFilterType{
		netlink.ConntrackOrigSrcIP,
		netlink.ConntrackOrigDstIP,
		netlink.ConntrackReplySrcIP,
		netlink.ConntrackReplyDstIP,
	}
	filters := make([]netlink.CustomConntrackFilter, 0, len(filterTypes))
	for _, filterType := range filterTypes {
		filter := &netlink.ConntrackFilter{}
		if err := filter.AddIP(filterType, src); err != nil {
			return err
		}
		filters = append(filters, filter)
	}
	_, err := conntrackDeleteFilters(netlink.ConntrackTable, family, filters...)
	return err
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

func removeJumpsToChainForSource(ipt iptableswrapper.IPTablesIface, table, chainName string, src net.IP, targetChain string) error {
	rules, err := ipt.List(table, chainName)
	if err != nil {
		return err
	}
	for _, rule := range rules {
		fields := splitIPTablesFields(rule)
		if len(fields) < 4 || fields[0] != "-A" || fields[1] != chainName {
			continue
		}
		source, target, _, negated := parseRule(fields)
		if negated || target != targetChain || !ruleSourceMatches(source, src) {
			continue
		}
		if err := ipt.Delete(table, chainName, fields[2:]...); err != nil && !cniutils.IsIptableTargetNotExist(err) {
			return err
		}
	}
	return nil
}

func (ec *egressContext) setupHostSourceGuard(vethName string, src net.IP) error {
	chain := ec.sourceGuardChain(src)
	tempRule := sourceGuardTempRule(src, chain)
	outputRule := sourceGuardOutputRule(src, chain)

	exists, err := ec.IPTablesIface.Exists(sourceGuardTable, "PREROUTING", tempRule...)
	if err != nil {
		return fmt.Errorf("failed to check temporary source guard for %s: %v", src, err)
	}
	if !exists {
		if err := ec.IPTablesIface.Insert(sourceGuardTable, "PREROUTING", 1, tempRule...); err != nil {
			return fmt.Errorf("failed to add temporary source guard for %s: %v", src, err)
		}
	}
	exists, err = ec.IPTablesIface.Exists(sourceGuardTable, "OUTPUT", outputRule...)
	if err != nil {
		return fmt.Errorf("failed to check output source guard for %s: %v", src, err)
	}
	if !exists {
		if err := ec.IPTablesIface.Insert(sourceGuardTable, "OUTPUT", 1, outputRule...); err != nil {
			return fmt.Errorf("failed to add output source guard for %s: %v", src, err)
		}
	}

	if err := removeStaleChainJumps(ec.IPTablesIface, sourceGuardTable, "PREROUTING", src, chain); err != nil {
		return fmt.Errorf("failed to remove stale source guard for %s: %v", src, err)
	}
	if err := removeStaleChainJumps(ec.IPTablesIface, sourceGuardTable, "OUTPUT", src, chain); err != nil {
		return fmt.Errorf("failed to remove stale output guard for %s: %v", src, err)
	}
	if err := removeStaleChainJumps(ec.IPTablesIface, "nat", "POSTROUTING", src, ec.SnatChain); err != nil {
		return fmt.Errorf("failed to remove stale SNAT rules for %s: %v", src, err)
	}
	if err := removeJumpsToChainForSource(ec.IPTablesIface, "nat", "POSTROUTING", src, ec.SnatChain); err != nil {
		return fmt.Errorf("failed to remove stale SNAT jumps for %s: %v", src, err)
	}
	if err := flushConntrackForIP(src); err != nil {
		return fmt.Errorf("failed to clear conntrack state for %s: %v", src, err)
	}

	if err := iptableswrapper.CreateChainIfNotExist(ec.IPTablesIface, sourceGuardTable, chain); err != nil {
		return fmt.Errorf("failed to create source guard chain %s: %v", chain, err)
	}
	if err := ec.IPTablesIface.ClearChain(sourceGuardTable, chain); err != nil {
		return fmt.Errorf("failed to reset source guard chain %s: %v", chain, err)
	}
	if err := ec.IPTablesIface.AppendUnique(sourceGuardTable, chain,
		"-i", vethName, "-j", "RETURN"); err != nil {
		return fmt.Errorf("failed to add source guard return rule for %s: %v", vethName, err)
	}
	if err := ec.IPTablesIface.AppendUnique(sourceGuardTable, chain,
		"-j", "DROP"); err != nil {
		return fmt.Errorf("failed to add source guard drop rule for %s: %v", vethName, err)
	}

	jumpRule := []string{"-s", src.String(), "-j", chain}
	exists, err = ec.IPTablesIface.Exists(sourceGuardTable, "PREROUTING", jumpRule...)
	if err != nil {
		return fmt.Errorf("failed to check source guard jump rule for %s: %v", src, err)
	}
	if !exists {
		if err := ec.IPTablesIface.Insert(sourceGuardTable, "PREROUTING", 1, jumpRule...); err != nil {
			return fmt.Errorf("failed to add source guard jump rule for %s: %v", src, err)
		}
	}

	if err := ec.IPTablesIface.Delete(sourceGuardTable, "PREROUTING", tempRule...); err != nil &&
		!cniutils.IsIptableTargetNotExist(err) {
		return fmt.Errorf("failed to remove temporary source guard for %s: %v", src, err)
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

// findEgressIPsForOwner returns addresses that still have SNAT or source-guard
// state owned by this container. It lets DEL clean up after the netns is gone.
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

	preRoutingRules, err := ec.IPTablesIface.List(sourceGuardTable, "PREROUTING")
	if err != nil {
		return nil, err
	}
	for _, rule := range preRoutingRules {
		source, target, comment, negated := parseRule(splitIPTablesFields(rule))
		if negated {
			continue
		}
		ip := parseRuleSourceIP(source)
		if ip == nil || !matchesFamily(ip) {
			continue
		}
		chain := ec.sourceGuardChain(ip)
		if target == chain || comment == sourceGuardTempPrefix+chain {
			add(ip)
		}
	}

	outputRules, err := ec.IPTablesIface.List(sourceGuardTable, "OUTPUT")
	if err != nil {
		return nil, err
	}
	for _, rule := range outputRules {
		source, _, comment, negated := parseRule(splitIPTablesFields(rule))
		if negated {
			continue
		}
		ip := parseRuleSourceIP(source)
		if ip == nil || !matchesFamily(ip) {
			continue
		}
		if comment == sourceGuardOutputPrefix+ec.sourceGuardChain(ip) {
			add(ip)
		}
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

func (ec *egressContext) ensureTemporarySourceGuardDrop(src net.IP) error {
	chain := ec.sourceGuardChain(src)
	rule := sourceGuardTempRule(src, chain)
	exists, err := ec.IPTablesIface.Exists(sourceGuardTable, "PREROUTING", rule...)
	if err != nil {
		return err
	}
	if !exists {
		return ec.IPTablesIface.Insert(sourceGuardTable, "PREROUTING", 1, rule...)
	}
	return nil
}

func (ec *egressContext) deleteHostSourceGuard(src net.IP) error {
	chain := ec.sourceGuardChain(src)
	if err := ec.IPTablesIface.Delete(sourceGuardTable, "PREROUTING",
		"-s", src.String(), "-j", chain); err != nil && !cniutils.IsIptableTargetNotExist(err) {
		return err
	}
	if err := ec.IPTablesIface.Delete(sourceGuardTable, "PREROUTING",
		sourceGuardTempRule(src, chain)...); err != nil && !cniutils.IsIptableTargetNotExist(err) {
		return err
	}
	if err := ec.IPTablesIface.Delete(sourceGuardTable, "OUTPUT",
		sourceGuardOutputRule(src, chain)...); err != nil && !cniutils.IsIptableTargetNotExist(err) {
		return err
	}
	if err := ec.IPTablesIface.ClearChain(sourceGuardTable, chain); err != nil && !cniutils.IsIptableTargetNotExist(err) {
		return err
	}
	if err := ec.IPTablesIface.DeleteChain(sourceGuardTable, chain); err != nil && !cniutils.IsIptableTargetNotExist(err) {
		return err
	}
	return nil
}
