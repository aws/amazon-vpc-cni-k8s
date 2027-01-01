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
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/aws/amazon-vpc-cni-k8s/pkg/iptableswrapper"
)

const (
	EgressSourceGuardTable   = "raw"
	EgressSourceGuardChain   = "PREROUTING"
	EgressSourceGuardComment = "AWS CNI egress source validation"

	// EgressSubnetV4 and EgressSubnetV6 are the egress plugin IPAM ranges, in the
	// form net.IPNet.String() returns so the rule matches the one the plugin builds.
	EgressSubnetV4 = "169.254.172.0/22"
	EgressSubnetV6 = "fd00::ac:0/118"

	// EgressSourceGuardLockPath is on the host and in the aws-node container, so
	// aws-node and the egress plugin serialize the same check and insert.
	EgressSourceGuardLockPath = "/var/run/aws-node/egress-source-guard.lock"

	EgressSourceFallbackComment = "AWS CNI egress source fallback"
)

// forceFallbackPath makes the node-wide guard report a missing rpfilter match,
// so the per-pod fallback can be exercised on kernels that have the match.
var forceFallbackPath = "/var/run/aws-node/egress-source-guard-force-fallback"

// ErrRpfilterMatchMissing is returned when the host cannot load the rpfilter match.
var ErrRpfilterMatchMissing = errors.New("egress source guard: kernel lacks the iptables rpfilter match " +
	"(CONFIG_IP_NF_MATCH_RPFILTER / CONFIG_IP6_NF_MATCH_RPFILTER)")

// rpfilterMissingPatterns are iptables messages for a missing match extension.
// They exclude the command line, which always contains "rpfilter".
var rpfilterMissingPatterns = []string{
	"Couldn't load match `rpfilter'",
	"Extension rpfilter",
	"No chain/target/match by that name",
}

// EgressSourceGuardRule drops packets sourced from the egress subnet that did not
// arrive on the interface their source routes through (each pod's host veth).
func EgressSourceGuardRule(subnet string) []string {
	return []string{
		"-s", subnet,
		"-m", "rpfilter", "--invert",
		"-m", "comment", "--comment", EgressSourceGuardComment,
		"-j", "DROP",
	}
}

func isRpfilterMatchMissing(err error) bool {
	for _, pattern := range rpfilterMissingPatterns {
		if strings.Contains(err.Error(), pattern) {
			return true
		}
	}
	return false
}

func classifySourceGuardError(action, subnet string, err error) error {
	if isRpfilterMatchMissing(err) {
		return fmt.Errorf("%w: %v", ErrRpfilterMatchMissing, err)
	}
	return fmt.Errorf("failed to %s source guard for %s: %v", action, subnet, err)
}

func withSourceGuardLock(lockPath string, fn func() error) error {
	if err := os.MkdirAll(filepath.Dir(lockPath), 0o755); err != nil {
		return fmt.Errorf("failed to create source guard lock directory: %v", err)
	}
	lock, err := os.OpenFile(lockPath, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return fmt.Errorf("failed to open source guard lock: %v", err)
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return fmt.Errorf("failed to lock source guard: %v", err)
	}
	return fn()
}

// EnsureEgressSourceGuard installs the node-wide source guard for subnet if it is
// not already present. lockPath serializes callers so the rule is added once.
func EnsureEgressSourceGuard(ipt iptableswrapper.IPTablesIface, subnet, lockPath string) error {
	if _, err := os.Stat(forceFallbackPath); err == nil {
		return fmt.Errorf("%w: forced by %s", ErrRpfilterMatchMissing, forceFallbackPath)
	}
	rule := EgressSourceGuardRule(subnet)
	return withSourceGuardLock(lockPath, func() error {
		exists, err := ipt.Exists(EgressSourceGuardTable, EgressSourceGuardChain, rule...)
		if err != nil {
			return classifySourceGuardError("check", subnet, err)
		}
		if exists {
			return nil
		}
		if err := ipt.Insert(EgressSourceGuardTable, EgressSourceGuardChain, 1, rule...); err != nil {
			return classifySourceGuardError("add", subnet, err)
		}
		return nil
	})
}

func fallbackCommentPrefix(containerID string) string {
	return fmt.Sprintf("%s id=%s ", EgressSourceFallbackComment, containerID)
}

// EgressSourceFallbackRule drops packets from a pod's egress IP that did not
// arrive on its host veth. It is used per pod when rpfilter is unavailable.
func EgressSourceFallbackRule(ip net.IP, veth, containerID string) []string {
	return []string{
		"-s", hostCIDR(ip),
		"!", "-i", veth,
		"-m", "comment", "--comment", fallbackComment(veth, containerID),
		"-j", "DROP",
	}
}

func hostCIDR(ip net.IP) string {
	bits := 128
	if ip.To4() != nil {
		bits = 32
	}
	return (&net.IPNet{IP: ip, Mask: net.CIDRMask(bits, bits)}).String()
}

func fallbackComment(veth, containerID string) string {
	return fallbackCommentPrefix(containerID) + "veth=" + veth
}

type fallbackRule struct {
	args    []string
	source  string
	veth    string
	comment string
}

func listFallbackRules(ipt iptableswrapper.IPTablesIface) ([]fallbackRule, error) {
	rules, err := ipt.List(EgressSourceGuardTable, EgressSourceGuardChain)
	if err != nil {
		return nil, err
	}
	var found []fallbackRule
	for _, rule := range rules {
		fields := SplitIPTablesRule(rule)
		if len(fields) < 2 || fields[0] != "-A" || fields[1] != EgressSourceGuardChain {
			continue
		}
		r := fallbackRule{args: fields[2:]}
		for i := 2; i+1 < len(fields); i++ {
			switch fields[i] {
			case "-s":
				r.source = fields[i+1]
			case "-i":
				r.veth = fields[i+1]
			case "--comment":
				r.comment = fields[i+1]
			}
		}
		if strings.HasPrefix(r.comment, EgressSourceFallbackComment+" id=") {
			found = append(found, r)
		}
	}
	return found, nil
}

func deleteFallbackRules(ipt iptableswrapper.IPTablesIface, match func(fallbackRule) bool) error {
	rules, err := listFallbackRules(ipt)
	if err != nil {
		return err
	}
	var delErr error
	for _, r := range rules {
		if !match(r) {
			continue
		}
		if err := ipt.Delete(EgressSourceGuardTable, EgressSourceGuardChain, r.args...); err != nil && !IsIptableTargetNotExist(err) {
			delErr = errors.Join(delErr, err)
		}
	}
	return delErr
}

// EnsureEgressSourceFallback installs the per-pod rule for ip on veth. It first
// removes fallback rules left for the same ip by another pod or veth.
func EnsureEgressSourceFallback(ipt iptableswrapper.IPTablesIface, ip net.IP, veth, containerID, lockPath string) error {
	rule := EgressSourceFallbackRule(ip, veth, containerID)
	source, comment := hostCIDR(ip), fallbackComment(veth, containerID)
	return withSourceGuardLock(lockPath, func() error {
		if err := deleteFallbackRules(ipt, func(r fallbackRule) bool {
			return r.source == source && r.comment != comment
		}); err != nil {
			return fmt.Errorf("failed to remove old fallback source rule for %s: %v", ip, err)
		}
		exists, err := ipt.Exists(EgressSourceGuardTable, EgressSourceGuardChain, rule...)
		if err != nil {
			return fmt.Errorf("failed to check fallback source rule for %s: %v", ip, err)
		}
		if exists {
			return nil
		}
		if err := ipt.Insert(EgressSourceGuardTable, EgressSourceGuardChain, 1, rule...); err != nil {
			return fmt.Errorf("failed to add fallback source rule for %s: %v", ip, err)
		}
		return nil
	})
}

// RemoveEgressSourceFallback removes the per-pod rules of containerID, if any.
func RemoveEgressSourceFallback(ipt iptableswrapper.IPTablesIface, containerID, lockPath string) error {
	prefix := fallbackCommentPrefix(containerID)
	return withSourceGuardLock(lockPath, func() error {
		return deleteFallbackRules(ipt, func(r fallbackRule) bool { return strings.HasPrefix(r.comment, prefix) })
	})
}

// RemoveStaleEgressSourceFallback removes per-pod rules whose host veth is gone.
func RemoveStaleEgressSourceFallback(ipt iptableswrapper.IPTablesIface, lockPath string, linkExists func(string) bool) error {
	return withSourceGuardLock(lockPath, func() error {
		return deleteFallbackRules(ipt, func(r fallbackRule) bool { return r.veth != "" && !linkExists(r.veth) })
	})
}

// SplitIPTablesRule splits a rule from iptables -S into fields, honoring quotes.
func SplitIPTablesRule(rule string) []string {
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
