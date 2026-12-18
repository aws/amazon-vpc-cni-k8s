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

//go:build linux

// Kernel-level tests program a real netfilter stack. Run them in a throwaway
// network namespace:
//
//	go test -c -o /tmp/flowoffload_test ./pkg/flowoffload/
//	unshare -Urn env RUN_NFT_KERNEL_TESTS=1 /tmp/flowoffload_test -test.run TestKernel -test.v

package flowoffload

import (
	"bytes"
	"net"
	"os"
	"os/exec"
	"sort"
	"strings"
	"testing"

	"github.com/google/nftables"
	"github.com/google/nftables/expr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/vishvananda/netlink"
)

func skipUnlessKernelTest(t *testing.T) {
	if os.Getenv("RUN_NFT_KERNEL_TESTS") == "" {
		t.Skip("set RUN_NFT_KERNEL_TESTS=1 and run as root in a throwaway netns")
	}
}

func newKernelManager(t *testing.T) *Manager {
	t.Helper()
	m := NewManager(KernelConn)
	require.NoError(t, m.Cleanup())
	t.Cleanup(func() { _ = m.Cleanup() })
	return m
}

func addDummy(t *testing.T, name string) {
	t.Helper()
	l := &netlink.Dummy{LinkAttrs: netlink.LinkAttrs{Name: name}}
	require.NoError(t, netlink.LinkAdd(l))
	require.NoError(t, netlink.LinkSetUp(l))
	t.Cleanup(func() { _ = netlink.LinkDel(l) })
}

func addVeth(t *testing.T, host, peer string) netlink.Link {
	t.Helper()
	l := &netlink.Veth{LinkAttrs: netlink.LinkAttrs{Name: host}, PeerName: peer}
	require.NoError(t, netlink.LinkAdd(l))
	require.NoError(t, netlink.LinkSetUp(l))
	t.Cleanup(func() { _ = netlink.LinkDel(l) })
	return l
}

func ipStrings(ips []net.IP) []string {
	var out []string
	for _, ip := range ips {
		out = append(out, ip.String())
	}
	sort.Strings(out)
	return out
}

func chainRules(t *testing.T, chain string) []*nftables.Rule {
	t.Helper()
	conn, err := nftables.New()
	require.NoError(t, err)
	table := &nftables.Table{Family: nftables.TableFamilyINet, Name: TableName}
	rules, err := conn.GetRules(table, &nftables.Chain{Name: chain, Table: table})
	require.NoError(t, err)
	return rules
}

func offloadRules(t *testing.T) []*nftables.Rule { return chainRules(t, OffloadChainName) }

func TestKernelSetupIsIdempotent(t *testing.T) {
	skipUnlessKernelTest(t)
	addDummy(t, "eni-test0")
	m := newKernelManager(t)

	require.NoError(t, m.Setup([]string{"eni-test0"}))
	require.NoError(t, m.Setup([]string{"eni-test0"}))

	devs, err := m.Devices()
	require.NoError(t, err)
	assert.Equal(t, []string{"eni-test0"}, devs)

	gate := chainRules(t, ChainName)
	require.Len(t, gate, 1, "one gate rule in the base chain")
	v, ok := gate[0].Exprs[len(gate[0].Exprs)-1].(*expr.Verdict)
	require.True(t, ok)
	assert.Equal(t, OffloadChainName, v.Chain)

	rules := offloadRules(t)
	require.Len(t, rules, 2, "repeated Setup must not duplicate rules")
	for _, r := range rules {
		last := r.Exprs[len(r.Exprs)-1]
		fo, ok := last.(*expr.FlowOffload)
		require.True(t, ok, "rule must end in flow add, got %T", last)
		assert.Equal(t, FlowtableName, fo.Name)
	}

	ips, err := m.PodIPs()
	require.NoError(t, err)
	assert.Empty(t, ips)
}

func TestKernelAddAndRemovePod(t *testing.T) {
	skipUnlessKernelTest(t)
	addDummy(t, "eni-test0")
	addVeth(t, "enipod0", "vpod0")
	m := newKernelManager(t)
	require.NoError(t, m.Setup([]string{"eni-test0"}))

	ip := net.ParseIP("10.1.2.3")
	require.NoError(t, m.AddPod(ip, "enipod0", "cid-enipod0"))
	require.NoError(t, m.AddPod(ip, "enipod0", "cid-enipod0"), "AddPod is idempotent")

	ips, err := m.PodIPs()
	require.NoError(t, err)
	assert.Equal(t, []string{"10.1.2.3"}, ipStrings(ips))
	devs, err := m.Devices()
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"eni-test0", "enipod0"}, devs)

	ifs, err := m.Interfaces()
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"eni-test0", "enipod0"}, ifs, "ENI and pod veth are in the interface gate")

	require.NoError(t, m.RemovePod(ip, "enipod0"))
	require.NoError(t, m.RemovePod(ip, "enipod0"), "RemovePod is idempotent")
	ifs, err = m.Interfaces()
	require.NoError(t, err)
	assert.Equal(t, []string{"eni-test0"}, ifs)
	ips, err = m.PodIPs()
	require.NoError(t, err)
	assert.Empty(t, ips)
}

func TestKernelAddPodWithMissingDeviceIsAtomic(t *testing.T) {
	skipUnlessKernelTest(t)
	addDummy(t, "eni-test0")
	m := newKernelManager(t)
	require.NoError(t, m.Setup([]string{"eni-test0"}))

	err := m.AddPod(net.ParseIP("10.1.2.4"), "does-not-exist", "cid-does-not-exist")
	require.Error(t, err)

	ips, err := m.PodIPs()
	require.NoError(t, err)
	assert.Empty(t, ips, "IP must not be added when its device can't be registered")
	ifs, err := m.Interfaces()
	require.NoError(t, err)
	assert.Equal(t, []string{"eni-test0"}, ifs, "nor its interface name")
}

func TestKernelRejectsNonIPv4(t *testing.T) {
	skipUnlessKernelTest(t)
	addVeth(t, "enipod1", "vpod1")
	m := newKernelManager(t)
	require.NoError(t, m.Setup(nil))
	assert.Error(t, m.AddPod(net.ParseIP("2001:db8::1"), "enipod1", "cid-enipod1"))
}

func TestKernelDeletedVethLeavesFlowtable(t *testing.T) {
	skipUnlessKernelTest(t)
	addDummy(t, "eni-test0")
	veth := addVeth(t, "enipod2", "vpod2")
	m := newKernelManager(t)
	require.NoError(t, m.Setup([]string{"eni-test0"}))
	require.NoError(t, m.AddPod(net.ParseIP("10.1.2.5"), "enipod2", "cid-enipod2"))

	require.NoError(t, netlink.LinkDel(veth))

	devs, err := m.Devices()
	require.NoError(t, err)
	assert.Equal(t, []string{"eni-test0"}, devs, "kernel unregisters a deleted device from the flowtable")
}

func TestKernelSetupPreservesPodsAndDevices(t *testing.T) {
	skipUnlessKernelTest(t)
	addDummy(t, "eni-test0")
	addDummy(t, "eni-test1")
	addVeth(t, "enipod3", "vpod3")
	m := newKernelManager(t)
	require.NoError(t, m.Setup([]string{"eni-test0"}))
	require.NoError(t, m.AddPod(net.ParseIP("10.1.2.6"), "enipod3", "cid-enipod3"))

	// e.g. ipamd restart, with a new ENI attached meanwhile
	require.NoError(t, m.Setup([]string{"eni-test0", "eni-test1"}))

	ips, err := m.PodIPs()
	require.NoError(t, err)
	assert.Equal(t, []string{"10.1.2.6"}, ipStrings(ips))
	devs, err := m.Devices()
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"eni-test0", "eni-test1", "enipod3"}, devs)
	assert.Len(t, offloadRules(t), 2)
	assert.Len(t, chainRules(t, ChainName), 1)
}

func TestKernelAddDevicesRegistersWhatExists(t *testing.T) {
	skipUnlessKernelTest(t)
	addDummy(t, "eni-test0")
	addDummy(t, "eni-test1")
	m := newKernelManager(t)
	require.NoError(t, m.Setup([]string{"eni-test0"}))

	err := m.AddDevices([]string{"eni-test1", "missing0"})
	assert.Error(t, err, "missing device is reported")

	devs, err := m.Devices()
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"eni-test0", "eni-test1"}, devs, "existing device still registered")
}

func TestKernelCleanup(t *testing.T) {
	skipUnlessKernelTest(t)
	m := newKernelManager(t)
	require.NoError(t, m.Setup(nil))
	require.NoError(t, m.Cleanup())
	require.NoError(t, m.Cleanup(), "Cleanup is idempotent")

	_, err := m.PodIPs()
	assert.Error(t, err, "table is gone")
}

func TestKernelPruneInterfaces(t *testing.T) {
	skipUnlessKernelTest(t)
	addDummy(t, "eni-test0")
	addVeth(t, "enipod4", "vpod4")
	addVeth(t, "enipod5", "vpod5")
	m := newKernelManager(t)
	require.NoError(t, m.Setup([]string{"eni-test0"}))
	require.NoError(t, m.AddPod(net.ParseIP("10.1.2.7"), "enipod4", "cid-enipod4"))
	require.NoError(t, m.AddPod(net.ParseIP("10.1.2.8"), "enipod5", "cid-enipod5"))

	require.NoError(t, m.PruneInterfaces([]string{"eni-test0", "enipod4"}))

	ifs, err := m.Interfaces()
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"eni-test0", "enipod4"}, ifs)
	require.NoError(t, m.PruneInterfaces([]string{"eni-test0", "enipod4"}), "idempotent")
}

func TestKernelSetupConvergesOlderLayout(t *testing.T) {
	skipUnlessKernelTest(t)
	addDummy(t, "eni-test0")
	m := newKernelManager(t)
	// Earlier prototype layout: offload rules directly in the base chain.
	conn, err := nftables.New()
	require.NoError(t, err)
	table := conn.AddTable(&nftables.Table{Family: nftables.TableFamilyINet, Name: TableName})
	prio, policy := ChainPriority, nftables.ChainPolicyAccept
	fwd := conn.AddChain(&nftables.Chain{Name: ChainName, Table: table, Type: nftables.ChainTypeFilter,
		Hooknum: nftables.ChainHookForward, Priority: &prio, Policy: &policy})
	conn.AddRule(&nftables.Rule{Table: table, Chain: fwd, Exprs: []expr.Any{&expr.Counter{}}})
	conn.AddRule(&nftables.Rule{Table: table, Chain: fwd, Exprs: []expr.Any{&expr.Counter{}}})
	require.NoError(t, conn.Flush())

	require.NoError(t, m.Setup([]string{"eni-test0"}))

	assert.Len(t, chainRules(t, ChainName), 1, "old base-chain rules replaced by the single gate rule")
	assert.Len(t, offloadRules(t), 2)
}

func TestKernelRulesetRoundTripsThroughNft(t *testing.T) {
	skipUnlessKernelTest(t)
	if _, err := exec.LookPath("nft"); err != nil {
		t.Skip("nft CLI not installed")
	}
	addDummy(t, "eni-test0")
	addVeth(t, "enipod6", "vpod6")
	m := newKernelManager(t)
	require.NoError(t, m.Setup([]string{"eni-test0"}))
	require.NoError(t, m.AddPod(net.ParseIP("10.1.2.9"), "enipod6", "cid-enipod6"))

	dump, err := exec.Command("nft", "list", "table", "inet", TableName).Output()
	require.NoError(t, err)
	require.NoError(t, m.Cleanup())
	restore := exec.Command("nft", "-f", "-")
	restore.Stdin = bytes.NewReader(dump)
	out, err := restore.CombinedOutput()
	require.NoError(t, err, "operators must be able to save and restore the ruleset with nft:\n%s\n%s", out, dump)
	assert.Contains(t, string(dump), "ip saddr @pods-v4", "rules display as readable nft")
	healthy, err := m.Healthy()
	require.NoError(t, err)
	assert.True(t, healthy, "the restored table is the layout Setup writes")
}

func TestKernelHealthyDetectsDrift(t *testing.T) {
	skipUnlessKernelTest(t)
	addDummy(t, "eni-test0")
	m := newKernelManager(t)
	require.NoError(t, m.Setup([]string{"eni-test0"}))
	healthy, err := m.Healthy()
	require.NoError(t, err)
	assert.True(t, healthy)

	conn, err := nftables.New()
	require.NoError(t, err)
	table := &nftables.Table{Family: nftables.TableFamilyINet, Name: TableName}
	conn.FlushChain(&nftables.Chain{Name: ChainName, Table: table}) // e.g. someone flushed the gate rule
	require.NoError(t, conn.Flush())
	healthy, err = m.Healthy()
	require.NoError(t, err)
	assert.False(t, healthy)

	require.NoError(t, m.Setup([]string{"eni-test0"}))
	healthy, err = m.Healthy()
	require.NoError(t, err)
	assert.True(t, healthy, "Setup repairs the layout")

	require.NoError(t, m.Cleanup())
	healthy, _ = m.Healthy()
	assert.False(t, healthy, "missing table is unhealthy")
}

func TestKernelSetupRemovesLegacyOffloadChain(t *testing.T) {
	skipUnlessKernelTest(t)
	addDummy(t, "eni-test0")
	m := newKernelManager(t)
	require.NoError(t, m.Setup([]string{"eni-test0"}))
	// Earlier prototype layout: base chain jumps to a chain named "offload".
	conn, err := nftables.New()
	require.NoError(t, err)
	table := &nftables.Table{Family: nftables.TableFamilyINet, Name: TableName}
	legacy := conn.AddChain(&nftables.Chain{Name: legacyOffloadChainName, Table: table})
	conn.AddRule(&nftables.Rule{Table: table, Chain: legacy, Exprs: []expr.Any{&expr.Counter{}}})
	fwd := &nftables.Chain{Name: ChainName, Table: table}
	conn.FlushChain(fwd)
	conn.AddRule(&nftables.Rule{Table: table, Chain: fwd, Exprs: []expr.Any{&expr.Verdict{Kind: expr.VerdictJump, Chain: legacyOffloadChainName}}})
	require.NoError(t, conn.Flush())

	require.NoError(t, m.Setup([]string{"eni-test0"}))

	_, err = conn.ListChain(table, legacyOffloadChainName)
	assert.Error(t, err, "legacy chain removed")
	healthy, err := m.Healthy()
	require.NoError(t, err)
	assert.True(t, healthy)
	require.NoError(t, m.Setup([]string{"eni-test0"}), "and Setup stays idempotent once it is gone")
}

// Setup must not fail as a whole because one listed device
// is gone (e.g. an ENI detached after it was listed). The layout is set up,
// the devices that exist are registered and existing entries are kept.
func TestKernelSetupSkipsVanishedDevice(t *testing.T) {
	skipUnlessKernelTest(t)
	addDummy(t, "eni-r0")
	addVeth(t, "eniR1", "eniR1p")
	m := newKernelManager(t)
	require.NoError(t, m.Setup([]string{"eni-r0"}))
	require.NoError(t, m.AddPod(net.ParseIP("10.9.0.1"), "eniR1", "cid-eniR1"))

	require.NoError(t, m.Setup([]string{"eni-r0", "eni-gone"}))
	ips, err := m.PodIPs()
	require.NoError(t, err)
	assert.Equal(t, []string{"10.9.0.1"}, ipStrings(ips))
	devs, err := m.Devices()
	require.NoError(t, err)
	assert.Contains(t, devs, "eni-r0")
	assert.NotContains(t, devs, "eni-gone")
}

// Setup on a fresh table must also cope with a vanished device.
func TestKernelSetupFreshTableSkipsVanishedDevice(t *testing.T) {
	skipUnlessKernelTest(t)
	addDummy(t, "eni-r2")
	m := newKernelManager(t)
	require.NoError(t, m.Setup([]string{"eni-r2", "eni-gone"}))
	devs, err := m.Devices()
	require.NoError(t, err)
	assert.Equal(t, []string{"eni-r2"}, devs)
	healthy, err := m.Healthy()
	require.NoError(t, err)
	assert.True(t, healthy)
}

// Each pod entry records the container ID it was programmed
// for, and re-adding the IP for another container replaces the entry.
func TestKernelPodsRecordOwner(t *testing.T) {
	skipUnlessKernelTest(t)
	addDummy(t, "eni-o0")
	addVeth(t, "eniO1", "eniO1p")
	m := newKernelManager(t)
	require.NoError(t, m.Setup([]string{"eni-o0"}))
	ip := net.ParseIP("10.9.1.1")
	cidA := strings.Repeat("a", 64) // container IDs are 64 hex characters
	cidB := strings.Repeat("b", 64)

	require.NoError(t, m.AddPod(ip, "eniO1", cidA))
	require.NoError(t, m.AddPod(ip, "eniO1", cidA), "idempotent")
	pods, err := m.Pods()
	require.NoError(t, err)
	require.Len(t, pods, 1)
	assert.Equal(t, cidA, pods[0].ContainerID)
	assert.Equal(t, "eniO1", pods[0].Veth, "the veth is recorded with the owner")

	require.NoError(t, m.AddPod(ip, "eniO1", cidB))
	pods, err = m.Pods()
	require.NoError(t, err)
	require.Len(t, pods, 1)
	assert.Equal(t, cidB, pods[0].ContainerID, "the entry now belongs to the new container")
}

func TestKernelExists(t *testing.T) {
	skipUnlessKernelTest(t)
	addDummy(t, "eni-x0")
	m := newKernelManager(t)
	exists, err := m.Exists()
	require.NoError(t, err)
	assert.False(t, exists)
	require.NoError(t, m.Setup([]string{"eni-x0"}))
	exists, err = m.Exists()
	require.NoError(t, err)
	assert.True(t, exists)
	require.NoError(t, m.Cleanup())
	exists, err = m.Exists()
	require.NoError(t, err)
	assert.False(t, exists)
}

// On the real library: with the process holding more than 1024 fds,
// nftables calls fail instead of panicking.
func TestKernelHighFDFailsWithoutPanic(t *testing.T) {
	skipUnlessKernelTest(t)
	addDummy(t, "eni-f0")
	m := newKernelManager(t)
	var files []*os.File
	defer func() {
		for _, f := range files {
			f.Close()
		}
	}()
	for i := 0; i < 1100; i++ {
		f, err := os.Open("/dev/null")
		require.NoError(t, err)
		files = append(files, f)
	}
	assert.NotPanics(t, func() { _ = m.Setup([]string{"eni-f0"}) })
}

// A table written before the forward chain moved to the last FORWARD priority
// (it was filter + 10) converges: Setup replaces the chain, keeping pod
// entries, and Healthy reports the old priority as drift.
func TestKernelSetupMovesForwardChainToLastPriority(t *testing.T) {
	skipUnlessKernelTest(t)
	addDummy(t, "eni-p0")
	addVeth(t, "eniP1", "eniP1p")
	m := newKernelManager(t)
	require.NoError(t, m.Setup([]string{"eni-p0"}))
	require.NoError(t, m.AddPod(net.ParseIP("10.9.2.1"), "eniP1", "cid-eniP1"))
	// Rewrite the base chain at the old priority, as an earlier build left it.
	conn, err := nftables.New()
	require.NoError(t, err)
	table := &nftables.Table{Family: nftables.TableFamilyINet, Name: TableName}
	old := &nftables.Chain{Name: ChainName, Table: table}
	conn.FlushChain(old)
	conn.DelChain(old)
	prio, policy := nftables.ChainPriority(10), nftables.ChainPolicyAccept
	fwd := conn.AddChain(&nftables.Chain{Name: ChainName, Table: table, Type: nftables.ChainTypeFilter,
		Hooknum: nftables.ChainHookForward, Priority: &prio, Policy: &policy})
	conn.AddRule(&nftables.Rule{Table: table, Chain: fwd, Exprs: []expr.Any{&expr.Verdict{Kind: expr.VerdictJump, Chain: OffloadChainName}}})
	require.NoError(t, conn.Flush())
	healthy, err := m.Healthy()
	require.NoError(t, err)
	assert.False(t, healthy, "a forward chain at the old priority is drift")

	require.NoError(t, m.Setup([]string{"eni-p0"}))

	ch, err := conn.ListChain(table, ChainName)
	require.NoError(t, err)
	require.NotNil(t, ch.Priority)
	assert.Equal(t, ChainPriority, *ch.Priority)
	assert.Len(t, chainRules(t, ChainName), 1)
	ips, err := m.PodIPs()
	require.NoError(t, err)
	assert.Equal(t, []string{"10.9.2.1"}, ipStrings(ips), "pod entries are kept")
	healthy, err = m.Healthy()
	require.NoError(t, err)
	assert.True(t, healthy)
	require.NoError(t, m.Setup([]string{"eni-p0"}), "and Setup stays idempotent")
}
