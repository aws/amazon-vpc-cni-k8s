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

package flowoffload

import (
	"encoding/json"
	"io"
	"net"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/nftables"
	"github.com/google/nftables/expr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/vishvananda/netlink"
	"github.com/vishvananda/netns"
)

// topology is a "node" (the test's own netns) routing between a "client"
// netns behind rA (plays an ENI) and a "pod" netns behind rB (plays a pod veth):
//
//	client 10.10.1.2 [a0] <-> [rA] node [rB] <-> [b0] 10.10.2.2 pod
type topology struct {
	client, pod netns.NsHandle
}

const (
	clientIP = "10.10.1.2"
	podIP    = "10.10.2.2"
)

func newTopology(t *testing.T) *topology {
	t.Helper()
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	node, err := netns.Get()
	require.NoError(t, err)
	defer node.Close()

	mk := func() netns.NsHandle {
		ns, err := netns.New() // switches this thread into the new netns
		require.NoError(t, err)
		require.NoError(t, netns.Set(node))
		return ns
	}
	tp := &topology{client: mk(), pod: mk()}
	t.Cleanup(func() { tp.client.Close(); tp.pod.Close() })

	wire := func(hostIf, peerIf string, ns netns.NsHandle, hostCIDR, peerCIDR, gw string) {
		v := &netlink.Veth{LinkAttrs: netlink.LinkAttrs{Name: hostIf}, PeerName: peerIf}
		require.NoError(t, netlink.LinkAdd(v))
		t.Cleanup(func() { _ = netlink.LinkDel(v) })
		peer, err := netlink.LinkByName(peerIf)
		require.NoError(t, err)
		require.NoError(t, netlink.LinkSetNsFd(peer, int(ns)))
		addr, _ := netlink.ParseAddr(hostCIDR)
		require.NoError(t, netlink.AddrAdd(v, addr))
		require.NoError(t, netlink.LinkSetUp(v))

		h, err := netlink.NewHandleAt(ns)
		require.NoError(t, err)
		defer h.Close()
		lo, err := h.LinkByName("lo")
		require.NoError(t, err)
		require.NoError(t, h.LinkSetUp(lo))
		p, err := h.LinkByName(peerIf)
		require.NoError(t, err)
		paddr, _ := netlink.ParseAddr(peerCIDR)
		require.NoError(t, h.AddrAdd(p, paddr))
		require.NoError(t, h.LinkSetUp(p))
		require.NoError(t, h.RouteAdd(&netlink.Route{Gw: net.ParseIP(gw)}))
	}
	wire("rA", "a0", tp.client, "10.10.1.1/24", clientIP+"/24", "10.10.1.1")
	wire("rB", "b0", tp.pod, "10.10.2.1/24", podIP+"/24", "10.10.2.1")
	require.NoError(t, os.WriteFile("/proc/sys/net/ipv4/ip_forward", []byte("1"), 0o644))
	return tp
}

// inNetns runs fn on a thread switched into ns.
func inNetns(t *testing.T, ns netns.NsHandle, fn func()) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		orig, err := netns.Get()
		require.NoError(t, err)
		defer orig.Close()
		require.NoError(t, netns.Set(ns))
		defer func() { _ = netns.Set(orig) }()
		fn()
	}()
	<-done
}

// roundTrips opens one TCP connection client->pod through the node and does n
// 64-byte request/response exchanges on it.
func (tp *topology) roundTrips(t *testing.T, n int) {
	t.Helper()
	var ln net.Listener
	inNetns(t, tp.pod, func() {
		var err error
		ln, err = net.Listen("tcp4", podIP+":9000")
		require.NoError(t, err)
	})
	defer ln.Close()
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		_, _ = io.Copy(c, c)
	}()
	var c net.Conn
	inNetns(t, tp.client, func() {
		var err error
		c, err = net.Dial("tcp4", podIP+":9000")
		require.NoError(t, err)
	})
	defer c.Close()
	buf := make([]byte, 64)
	for i := 0; i < n; i++ {
		_, err := c.Write(buf)
		require.NoError(t, err)
		_, err = io.ReadFull(c, buf)
		require.NoError(t, err)
	}
}

// slowPathPackets sums the counters on the offload rules: every forwarded
// packet of a tracked pod flow that was NOT handled by the flowtable.
func slowPathPackets(t *testing.T) uint64 {
	t.Helper()
	var n uint64
	for _, r := range offloadRules(t) {
		for _, e := range r.Exprs {
			if c, ok := e.(*expr.Counter); ok {
				n += c.Packets
			}
		}
	}
	return n
}

func TestKernelDatapathOffloadsOptedInPod(t *testing.T) {
	skipUnlessKernelTest(t)
	tp := newTopology(t)
	m := newKernelManager(t)
	require.NoError(t, m.Setup([]string{"rA"}))
	require.NoError(t, m.AddPod(net.ParseIP(podIP), "rB", "cid-rB"))

	tp.roundTrips(t, 2000) // ~8000 forwarded packets

	slow := slowPathPackets(t)
	assert.Greater(t, slow, uint64(0), "the first established packets hit the offload rule")
	assert.LessOrEqual(t, slow, uint64(10), "after that the flow is handled by the flowtable")
}

func TestKernelDatapathInterfaceGate(t *testing.T) {
	skipUnlessKernelTest(t)
	tp := newTopology(t)
	m := newKernelManager(t)
	require.NoError(t, m.Setup([]string{"rA"}))
	// The pod IP is in the set, but its veth is NOT in the interface gate
	// (e.g. a same-node peer that did not opt in): the rule must never match.
	conn, err := nftables.New()
	require.NoError(t, err)
	table := &nftables.Table{Family: nftables.TableFamilyINet, Name: TableName}
	require.NoError(t, conn.SetAddElements(&nftables.Set{Table: table, Name: SetName, KeyType: nftables.TypeIPAddr},
		[]nftables.SetElement{{Key: net.ParseIP(podIP).To4()}}))
	require.NoError(t, conn.Flush())

	tp.roundTrips(t, 500)

	assert.Equal(t, uint64(0), slowPathPackets(t), "no flow add without both interfaces in the gate")
}

func TestKernelNftDisplaysInterfaceNames(t *testing.T) {
	skipUnlessKernelTest(t)
	if _, err := exec.LookPath("nft"); err != nil {
		t.Skip("nft CLI not installed")
	}
	addDummy(t, "eni-test0")
	m := newKernelManager(t)
	require.NoError(t, m.Setup([]string{"eni-test0"}))

	out, err := exec.Command("nft", "-j", "list", "set", "inet", TableName, IfacesSetName).Output()
	require.NoError(t, err)
	var doc struct {
		Nftables []struct {
			Set *struct {
				Elem []string `json:"elem"`
			} `json:"set"`
		} `json:"nftables"`
	}
	require.NoError(t, json.Unmarshal(out, &doc))
	var elems []string
	for _, o := range doc.Nftables {
		if o.Set != nil {
			elems = o.Set.Elem
		}
	}
	assert.Equal(t, []string{"eni-test0"}, elems, "operators must be able to read the interface gate with nft")
}

// tryRoundTrips is roundTrips that reports a failure (e.g. traffic dropped)
// instead of failing the test.
func (tp *topology) tryRoundTrips(t *testing.T, n int, timeout time.Duration) error {
	t.Helper()
	var ln net.Listener
	inNetns(t, tp.pod, func() {
		var err error
		ln, err = net.Listen("tcp4", podIP+":9000")
		require.NoError(t, err)
	})
	defer ln.Close()
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		_, _ = io.Copy(c, c)
	}()
	var c net.Conn
	var err error
	inNetns(t, tp.client, func() { c, err = net.DialTimeout("tcp4", podIP+":9000", timeout) })
	if err != nil {
		return err
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(timeout))
	buf := make([]byte, 64)
	for i := 0; i < n; i++ {
		if _, err := c.Write(buf); err != nil {
			return err
		}
		if _, err := io.ReadFull(c, buf); err != nil {
			return err
		}
	}
	return nil
}

// A FORWARD rule that runs at a higher priority than the iptables filter table
// (here the security table's 50) drops the client's packets after the
// handshake. The handshake ACK (the first packet that could trigger offload)
// is dropped by that rule, so it must not offload the flow: the client's data
// stays dropped.
//
// This is the only guarantee running the chain last gives. About 1 s later the
// server retransmits its SYN-ACK, which this rule allows; conntrack already
// counts the connection as established (it saw the dropped ACK, before
// FORWARD), so that packet offloads the flow in both directions and the
// client's packets then skip the rule. Rules that drop some packets of an
// established connection and allow others aren't enforced for opted-in pods.
func TestKernelDatapathLaterForwardDropDoesNotTriggerOffload(t *testing.T) {
	skipUnlessKernelTest(t)
	if _, err := exec.LookPath("nft"); err != nil {
		t.Skip("nft CLI not installed")
	}
	tp := newTopology(t)
	m := newKernelManager(t)
	require.NoError(t, m.Setup([]string{"rA"}))
	require.NoError(t, m.AddPod(net.ParseIP(podIP), "rB", "cid-rB"))
	rules := `table inet test-security {
	chain forward {
		type filter hook forward priority 50; policy accept;
		ip daddr ` + podIP + ` tcp dport 9000 tcp flags & syn == 0 drop
	}
}`
	cmd := exec.Command("nft", "-f", "-")
	cmd.Stdin = strings.NewReader(rules)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
	t.Cleanup(func() { _ = exec.Command("nft", "delete", "table", "inet", "test-security").Run() })

	// Well within the server's first SYN-ACK retransmission (1 s).
	err = tp.tryRoundTrips(t, 1, 500*time.Millisecond)

	assert.Error(t, err, "the dropped handshake ACK must not have offloaded the flow")
}

// icmpOutDestUnreachs reads the netns' count of ICMP destination-unreachable
// messages sent (which include "fragmentation needed").
func icmpOutDestUnreachs(t *testing.T) int64 {
	t.Helper()
	b, err := os.ReadFile("/proc/net/snmp")
	require.NoError(t, err)
	var hdr []string
	for _, line := range strings.Split(string(b), "\n") {
		f := strings.Fields(line)
		if len(f) == 0 || f[0] != "Icmp:" {
			continue
		}
		if hdr == nil {
			hdr = f
			continue
		}
		for i, h := range hdr {
			if h == "OutDestUnreachs" {
				n, err := strconv.ParseInt(f[i], 10, 64)
				require.NoError(t, err)
				return n
			}
		}
	}
	t.Fatal("no Icmp OutDestUnreachs in /proc/net/snmp")
	return 0
}

// The node's link to the pod has a smaller MTU than both ends (client and pod
// at 9000, the node's rB at 1500). Once the connection is offloaded, full-size
// segments don't fit the cached route: they must leave the fast path, the node
// must send ICMP "fragmentation needed" (only the slow path does), and the
// transfer must arrive intact.
func TestKernelDatapathPathMTUBelowEndpoints(t *testing.T) {
	skipUnlessKernelTest(t)
	tp := newTopology(t)
	setMTU := func(ns netns.NsHandle, name string, mtu int) {
		h, err := netlink.NewHandleAt(ns)
		require.NoError(t, err)
		defer h.Close()
		l, err := h.LinkByName(name)
		require.NoError(t, err)
		require.NoError(t, h.LinkSetMTU(l, mtu))
	}
	node, err := netns.Get()
	require.NoError(t, err)
	defer node.Close()
	setMTU(tp.client, "a0", 9000)
	setMTU(node, "rA", 9000)
	setMTU(tp.pod, "b0", 9000)
	setMTU(node, "rB", 1500)
	m := newKernelManager(t)
	require.NoError(t, m.Setup([]string{"rA"}))
	require.NoError(t, m.AddPod(net.ParseIP(podIP), "rB", "cid-rB"))

	var ln net.Listener
	inNetns(t, tp.pod, func() {
		ln, err = net.Listen("tcp4", podIP+":9100")
		require.NoError(t, err)
	})
	defer ln.Close()
	got := make(chan int64, 1)
	go func() {
		c, err := ln.Accept()
		if err != nil {
			got <- -1
			return
		}
		defer c.Close()
		n, _ := io.Copy(io.Discard, c)
		got <- n
	}()
	var c net.Conn
	inNetns(t, tp.client, func() {
		c, err = net.DialTimeout("tcp4", podIP+":9100", 3*time.Second)
		require.NoError(t, err)
	})
	_ = c.SetDeadline(time.Now().Add(30 * time.Second))
	small := make([]byte, 1000) // fits the 1500-byte link
	send := func(n int) {
		for i := 0; i < n; i++ {
			_, err := c.Write(small)
			require.NoError(t, err)
			time.Sleep(time.Millisecond)
		}
	}
	send(50)
	added := slowPathPackets(t)
	send(50)
	require.Greater(t, added, uint64(0), "the offload rule saw the flow's first packets")
	require.Equal(t, added, slowPathPackets(t), "later packets took the fast path: the flow is offloaded")

	icmpBefore := icmpOutDestUnreachs(t)
	const bulk = 32 << 20
	big := make([]byte, 1<<20) // full-size (8960-byte) segments, too big for rB
	for sent := 0; sent < bulk; sent += len(big) {
		_, err := c.Write(big)
		require.NoError(t, err)
	}
	require.NoError(t, c.Close())
	select {
	case n := <-got:
		assert.Equal(t, int64(100*len(small)+bulk), n, "every byte arrives")
	case <-time.After(30 * time.Second):
		t.Fatal("transfer stalled: path MTU discovery through the node failed")
	}
	assert.Greater(t, icmpOutDestUnreachs(t), icmpBefore,
		"oversized packets of the offloaded flow left the fast path (the node sent fragmentation-needed)")
}
