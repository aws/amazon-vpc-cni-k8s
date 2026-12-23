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
)

// ErrRpfilterMatchMissing is returned when the host cannot load the rpfilter match.
var ErrRpfilterMatchMissing = errors.New("egress source guard: kernel lacks the iptables rpfilter match " +
	"(CONFIG_IP_NF_MATCH_RPFILTER / CONFIG_IP6_NF_MATCH_RPFILTER); egress pods cannot start on this node")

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

// EnsureEgressSourceGuard installs the node-wide source guard for subnet if it is
// not already present. lockPath serializes callers so the rule is added once.
func EnsureEgressSourceGuard(ipt iptableswrapper.IPTablesIface, subnet, lockPath string) error {
	rule := EgressSourceGuardRule(subnet)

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
}
