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

// Package flowoffload programs per-pod software flow offload (nf_flow_table).
//
// Pods opt in with the AnnotationKey annotation. For an opted-in pod, ipamd adds
// the pod's host-side veth to an nftables flowtable and the pod's IPv4 address to
// a set. Once conntrack sees a TCP flow to or from that IP as established, later
// packets of the flow are looked up at the netdev ingress hook and sent straight
// to the cached output device. That skips host routing, the
// PREROUTING/FORWARD/POSTROUTING hooks and the per-packet conntrack lookup.
//
// The resulting ruleset is:
//
//	table inet aws-cni-flowoffload {
//	    set pods-v4 { type ipv4_addr; }
//	    set ifaces { type ifname; }           # ENIs + opted-in pod veths
//	    flowtable ft { hook ingress priority filter; devices = { <ENIs>, <opted-in pod veths> }; }
//	    chain forward {
//	        type filter hook forward priority 2147483647; policy accept;   # last
//	        meta nfproto ipv4 iifname @ifaces oifname @ifaces jump offload-pods
//	    }
//	    chain offload-pods {
//	        ip saddr @pods-v4 meta l4proto tcp ct state established counter flow add @ft
//	        ip daddr @pods-v4 meta l4proto tcp ct state established counter flow add @ft
//	    }
//	}
//
// The base chain sees every forwarded packet on the node, so it holds a single
// cheap gate: packets of pods that did not opt in leave after at most three
// checks. Only gated traffic enters the offload chain, and only its slow-path
// packets (the first few of each flow) reach the flow add.
//
// A flow is offloaded only if one endpoint is an opted-in pod IP AND the
// packet's input and output interfaces are both in the ifaces set. The kernel
// itself does not check device membership when it adds a flow (it only decides
// which ingress devices do fast-path lookups), so the interface gate is what
// keeps a same-node peer that did not opt in off the fast path. (Traffic
// forwarded between ENIs passes the gate; the pod IP match keeps it off.)
// Offload is purely a performance optimization: any failure leaves pods on the
// normal datapath.
package flowoffload

import (
	"bytes"
	"errors"
	"fmt"
	"math"
	"net"
	"strings"
	"sync"

	"github.com/google/nftables"
	"github.com/google/nftables/binaryutil"
	"github.com/google/nftables/expr"
	"golang.org/x/sys/unix"
)

const (
	// AnnotationKey opts a pod into flow offload when set to "enabled" (or "true").
	// It is read once, when the pod's network is set up.
	AnnotationKey = "vpc.amazonaws.com/flow-offload"

	TableName     = "aws-cni-flowoffload"
	FlowtableName = "ft"
	ChainName     = "forward"
	// OffloadChainName is the regular chain the gate rule jumps to.
	// It must not be an nft keyword ("offload" is), or `nft list ruleset`
	// output could not be fed back to `nft -f`.
	OffloadChainName = "offload-pods"
	// legacyOffloadChainName is the offload chain's name in an earlier
	// prototype layout; Setup removes it.
	legacyOffloadChainName = "offload"
	SetName                = "pods-v4"
	IfacesSetName          = "ifaces"

	// ChainPriority makes the forward chain the last FORWARD hook
	// (NF_IP_PRI_LAST), after the iptables / iptables-nft filter (0) and
	// security (50) tables and any other nftables FORWARD chain. flow add
	// offloads a flow immediately, so a hook that ran later and dropped the
	// packet would be bypassed by the rest of the flow; running last, a flow
	// is offloaded only after every other forward rule accepted the packet.
	// (A drop in POSTROUTING still can't be ordered before flow add, which the
	// kernel allows only in FORWARD.)
	ChainPriority nftables.ChainPriority = math.MaxInt32

	// IPv4 header offsets of the source and destination addresses.
	ipv4SrcOffset uint32 = 12
	ipv4DstOffset uint32 = 16
)

// Requested reports whether a pod's annotations opt it into flow offload.
func Requested(annotations map[string]string) bool {
	switch strings.ToLower(strings.TrimSpace(annotations[AnnotationKey])) {
	case "enabled", "true":
		return true
	}
	return false
}

// Conn is the subset of *nftables.Conn that Manager uses.
type Conn interface {
	AddTable(t *nftables.Table) *nftables.Table
	DelTable(t *nftables.Table)
	AddChain(c *nftables.Chain) *nftables.Chain
	FlushChain(c *nftables.Chain)
	AddRule(r *nftables.Rule) *nftables.Rule
	AddSet(s *nftables.Set, vals []nftables.SetElement) error
	SetAddElements(s *nftables.Set, vals []nftables.SetElement) error
	SetDeleteElements(s *nftables.Set, vals []nftables.SetElement) error
	GetSetElements(s *nftables.Set) ([]nftables.SetElement, error)
	GetRules(t *nftables.Table, c *nftables.Chain) ([]*nftables.Rule, error)
	ListChain(t *nftables.Table, name string) (*nftables.Chain, error)
	DelChain(c *nftables.Chain)
	AddFlowtable(f *nftables.Flowtable) *nftables.Flowtable
	ListFlowtables(t *nftables.Table) ([]*nftables.Flowtable, error)
	ListTablesOfFamily(family nftables.TableFamily) ([]*nftables.Table, error)
	Flush() error
}

// KernelConn returns a connection to the kernel's nftables in the current
// network namespace.
func KernelConn() (Conn, error) {
	conn, err := nftables.New()
	if err != nil {
		return nil, err
	}
	return conn, nil
}

// Manager owns the flow offload nftables table. Its methods are safe for
// concurrent use; every change is applied as a single netlink transaction.
type Manager struct {
	mu      sync.Mutex
	newConn func() (Conn, error)
}

// NewManager returns a Manager that programs nftables through connections
// from newConn (e.g. KernelConn). Every method uses a connection of its own: a
// connection buffers changes until Flush, so a change abandoned on an error is
// dropped with its connection instead of being sent with a later transaction.
func NewManager(newConn func() (Conn, error)) *Manager {
	return &Manager{newConn: newConn}
}

func (m *Manager) conn() (Conn, error) {
	conn, err := m.newConn()
	if err != nil {
		return nil, fmt.Errorf("flowoffload: nftables connection: %w", err)
	}
	return conn, nil
}

// PodEntry is an offloaded pod IP, the container ID of the sandbox it was
// programmed for and that sandbox's host veth. The owner and veth are stored as
// the set element's comment, "<container ID> <veth>".
type PodEntry struct {
	IP          net.IP
	ContainerID string
	Veth        string // "" for entries written before the veth was recorded
}

func ownerComment(containerID, veth string) string { return containerID + " " + veth }

// parseOwner splits an element comment into container ID and veth. A comment
// without a space (written by an earlier prototype) holds only the container ID.
func parseOwner(comment string) (containerID, veth string) {
	containerID, veth, _ = strings.Cut(comment, " ")
	return containerID, veth
}

// recoverPanic turns a panic in the nftables library into an error, so that
// flow offload fails open instead of crashing ipamd. (google/nftables waits on
// its netlink socket with select(2), which panics for fd numbers >= 1024.) It
// must be deferred directly by each exported Manager method.
func recoverPanic(err *error) {
	if r := recover(); r != nil {
		*err = fmt.Errorf("flowoffload: nftables library panic: %v", r)
	}
}

func (m *Manager) table() *nftables.Table {
	return &nftables.Table{Family: nftables.TableFamilyINet, Name: TableName}
}

func (m *Manager) set(t *nftables.Table) *nftables.Set {
	return &nftables.Set{Table: t, Name: SetName, KeyType: nftables.TypeIPAddr, KeyByteOrder: binaryutil.BigEndian}
}

// ifacesSet is host byte order, as nft declares ifname sets, so that
// `nft list` shows the interface names (the kernel compares raw bytes either way).
func (m *Manager) ifacesSet(t *nftables.Table) *nftables.Set {
	return &nftables.Set{Table: t, Name: IfacesSetName, KeyType: nftables.TypeIFName, KeyByteOrder: binaryutil.NativeEndian}
}

// ifnameKey encodes an interface name as an nftables ifname set key: the name,
// NUL-padded to IFNAMSIZ bytes.
func ifnameKey(name string) []byte {
	b := make([]byte, unix.IFNAMSIZ)
	copy(b, name)
	return b
}

func ifnameFromKey(k []byte) string {
	if i := bytes.IndexByte(k, 0); i >= 0 {
		k = k[:i]
	}
	return string(k)
}

func ifnameElems(names []string) []nftables.SetElement {
	elems := make([]nftables.SetElement, 0, len(names))
	for _, n := range names {
		elems = append(elems, nftables.SetElement{Key: ifnameKey(n)})
	}
	return elems
}

func (m *Manager) flowtable(t *nftables.Table, devices []string) *nftables.Flowtable {
	return &nftables.Flowtable{
		Table:    t,
		Name:     FlowtableName,
		Hooknum:  nftables.FlowtableHookIngress,
		Priority: nftables.FlowtablePriorityFilter,
		Devices:  devices,
	}
}

// Exists reports whether the table exists.
func (m *Manager) Exists() (exists bool, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	defer recoverPanic(&err)
	conn, err := m.conn()
	if err != nil {
		return false, err
	}
	tables, err := conn.ListTablesOfFamily(nftables.TableFamilyINet)
	if err != nil {
		return false, fmt.Errorf("flowoffload: list tables: %w", err)
	}
	for _, t := range tables {
		if t.Name == TableName {
			return true, nil
		}
	}
	return false, nil
}

// Setup creates the table, set, flowtable (registering devices), chain and
// rules, or converges an existing table to that state, in one transaction. It
// is idempotent and keeps existing set elements and flowtable devices: the
// kernel adds only devices it does not already have.
//
// The layout is required; the devices are not. If a listed device is gone
// (e.g. an ENI detached after it was listed), which fails the whole
// transaction, Setup sets up the layout without devices and then registers
// the devices one by one. Devices that fail are retried by the controller.
func (m *Manager) Setup(devices []string) (err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	defer recoverPanic(&err)
	err = m.setupLocked(devices)
	if err == nil || len(devices) == 0 {
		return err
	}
	if err := m.setupLocked(nil); err != nil {
		return err
	}
	if err := m.addDevicesLocked(devices); err != nil {
		log.Warnf("flowoffload: setup: %v", err)
	}
	return nil
}

func (m *Manager) setupLocked(devices []string) error {
	conn, err := m.conn()
	if err != nil {
		return err
	}
	t := conn.AddTable(m.table())
	set := m.set(t)
	if err := conn.AddSet(set, nil); err != nil {
		return fmt.Errorf("flowoffload: add set: %w", err)
	}
	ifaces := m.ifacesSet(t)
	if err := conn.AddSet(ifaces, ifnameElems(devices)); err != nil {
		return fmt.Errorf("flowoffload: add interface set: %w", err)
	}
	conn.AddFlowtable(m.flowtable(t, devices))
	// The regular chain must exist before the base chain's jump to it.
	offload := conn.AddChain(&nftables.Chain{Name: OffloadChainName, Table: t})
	// A base chain's priority can't be changed in place, so replace one left at
	// another priority (it was filter + 10 in earlier builds).
	if cur, err := conn.ListChain(t, ChainName); err == nil && cur != nil && (cur.Priority == nil || *cur.Priority != ChainPriority) {
		conn.FlushChain(cur)
		conn.DelChain(cur)
	}
	policy := nftables.ChainPolicyAccept
	prio := ChainPriority
	forward := conn.AddChain(&nftables.Chain{
		Name:     ChainName,
		Table:    t,
		Type:     nftables.ChainTypeFilter,
		Hooknum:  nftables.ChainHookForward,
		Priority: &prio,
		Policy:   &policy,
	})
	// Replace the rules atomically so a restart or upgrade converges them.
	conn.FlushChain(forward)
	conn.FlushChain(offload)
	conn.AddRule(&nftables.Rule{Table: t, Chain: forward, Exprs: gateRuleExprs(ifaces)})
	// Remove the earlier prototype's offload chain; the flush above dropped the jump to it.
	if legacy, err := conn.ListChain(t, legacyOffloadChainName); err == nil && legacy != nil {
		conn.FlushChain(legacy)
		conn.DelChain(legacy)
	}
	for _, off := range []uint32{ipv4SrcOffset, ipv4DstOffset} {
		conn.AddRule(&nftables.Rule{Table: t, Chain: offload, Exprs: offloadRuleExprs(set, off)})
	}
	if err := conn.Flush(); err != nil {
		return fmt.Errorf("flowoffload: setup: %w", err)
	}
	return nil
}

// AddDevices registers devices (e.g. newly attached ENIs) with the flowtable.
// Each device is its own transaction, so a device that is missing does not
// keep the others from being registered; errors are joined.
func (m *Manager) AddDevices(devices []string) (err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	defer recoverPanic(&err)
	return m.addDevicesLocked(devices)
}

func (m *Manager) addDevicesLocked(devices []string) error {
	var errs []error
	for _, d := range devices {
		if err := m.addDeviceLocked(d); err != nil {
			errs = append(errs, fmt.Errorf("flowoffload: register device %q: %w", d, err))
		}
	}
	return errors.Join(errs...)
}

func (m *Manager) addDeviceLocked(d string) error {
	conn, err := m.conn()
	if err != nil {
		return err
	}
	t := m.table()
	conn.AddFlowtable(m.flowtable(t, []string{d}))
	if err := conn.SetAddElements(m.ifacesSet(t), ifnameElems([]string{d})); err != nil {
		return err
	}
	return conn.Flush()
}

// AddPod registers the pod's host veth with the flowtable and the interface
// set and adds its IPv4 address to the pod set, recording containerID (the
// sandbox the pod was opted in for) and hostVeth as the element's comment, in one
// transaction: if the device can't be registered, nothing is added. It is
// idempotent; an entry left for another container is replaced.
func (m *Manager) AddPod(ip net.IP, hostVeth, containerID string) (err error) {
	ip4 := ip.To4()
	if ip4 == nil {
		return fmt.Errorf("flowoffload: %s is not an IPv4 address", ip)
	}
	if hostVeth == "" {
		return errors.New("flowoffload: empty host veth name")
	}
	if containerID == "" {
		return errors.New("flowoffload: empty container ID")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	defer recoverPanic(&err)
	conn, err := m.conn()
	if err != nil {
		return err
	}
	t := m.table()
	pods := m.set(t)
	// Read before queueing any change, so a failed read leaves nothing queued.
	existing, err := conn.GetSetElements(pods)
	if err != nil {
		return fmt.Errorf("flowoffload: list pod set: %w", err)
	}
	comment := ownerComment(containerID, hostVeth)
	replace := false
	for _, e := range existing {
		if net.IP(e.Key).Equal(ip4) && e.Comment != comment {
			replace = true // the kernel keeps an existing element's comment on re-add
		}
	}
	conn.AddFlowtable(m.flowtable(t, []string{hostVeth}))
	if err := conn.SetAddElements(m.ifacesSet(t), ifnameElems([]string{hostVeth})); err != nil {
		return fmt.Errorf("flowoffload: add interface %s: %w", hostVeth, err)
	}
	if replace {
		if err := conn.SetDeleteElements(pods, []nftables.SetElement{{Key: ip4}}); err != nil {
			return fmt.Errorf("flowoffload: replace %s: %w", ip4, err)
		}
	}
	if err := conn.SetAddElements(pods, []nftables.SetElement{{Key: ip4, Comment: comment}}); err != nil {
		return fmt.Errorf("flowoffload: add %s: %w", ip4, err)
	}
	if err := conn.Flush(); err != nil {
		return fmt.Errorf("flowoffload: add pod %s (%s): %w", ip4, hostVeth, err)
	}
	return nil
}

// RemovePod removes the pod IP from the pod set and its host veth (if given)
// from the interface set, in one transaction. It is idempotent. The veth
// leaves the flowtable on its own when the kernel deletes the device.
func (m *Manager) RemovePod(ip net.IP, hostVeth string) (err error) {
	ip4 := ip.To4()
	if ip4 == nil {
		return fmt.Errorf("flowoffload: %s is not an IPv4 address", ip)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	defer recoverPanic(&err)
	conn, err := m.conn()
	if err != nil {
		return err
	}
	t := m.table()
	pods, ifaces := m.set(t), m.ifacesSet(t)

	// Read both sets before queueing any change, so a failed read leaves
	// nothing queued.
	podElems, err := conn.GetSetElements(pods)
	if err != nil {
		return fmt.Errorf("flowoffload: list pod set: %w", err)
	}
	var ifElems []nftables.SetElement
	if hostVeth != "" {
		if ifElems, err = conn.GetSetElements(ifaces); err != nil {
			return fmt.Errorf("flowoffload: list interface set: %w", err)
		}
	}
	changed := false
	for _, e := range podElems {
		if net.IP(e.Key).Equal(ip4) {
			if err := conn.SetDeleteElements(pods, []nftables.SetElement{{Key: ip4}}); err != nil {
				return fmt.Errorf("flowoffload: remove %s: %w", ip4, err)
			}
			changed = true
			break
		}
	}
	for _, e := range ifElems {
		if ifnameFromKey(e.Key) == hostVeth {
			if err := conn.SetDeleteElements(ifaces, ifnameElems([]string{hostVeth})); err != nil {
				return fmt.Errorf("flowoffload: remove interface %s: %w", hostVeth, err)
			}
			changed = true
			break
		}
	}
	if !changed {
		return nil
	}
	if err := conn.Flush(); err != nil {
		return fmt.Errorf("flowoffload: remove pod %s: %w", ip4, err)
	}
	return nil
}

// Pods returns the entries currently in the pod set.
func (m *Manager) Pods() (pods []PodEntry, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	defer recoverPanic(&err)
	conn, err := m.conn()
	if err != nil {
		return nil, err
	}
	elems, err := conn.GetSetElements(m.set(m.table()))
	if err != nil {
		return nil, fmt.Errorf("flowoffload: list set: %w", err)
	}
	pods = make([]PodEntry, 0, len(elems))
	for _, e := range elems {
		if len(e.Key) == net.IPv4len {
			cid, veth := parseOwner(e.Comment)
			pods = append(pods, PodEntry{IP: net.IP(append([]byte(nil), e.Key...)), ContainerID: cid, Veth: veth})
		}
	}
	return pods, nil
}

// PodIPs returns the pod IPs currently in the set.
func (m *Manager) PodIPs() ([]net.IP, error) {
	pods, err := m.Pods()
	if err != nil {
		return nil, err
	}
	ips := make([]net.IP, 0, len(pods))
	for _, p := range pods {
		ips = append(ips, p.IP)
	}
	return ips, nil
}

// Interfaces returns the interface names in the interface gate set.
func (m *Manager) Interfaces() (names []string, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	defer recoverPanic(&err)
	conn, err := m.conn()
	if err != nil {
		return nil, err
	}
	return m.interfacesLocked(conn)
}

func (m *Manager) interfacesLocked(conn Conn) ([]string, error) {
	elems, err := conn.GetSetElements(m.ifacesSet(m.table()))
	if err != nil {
		return nil, fmt.Errorf("flowoffload: list interface set: %w", err)
	}
	names := make([]string, 0, len(elems))
	for _, e := range elems {
		names = append(names, ifnameFromKey(e.Key))
	}
	return names, nil
}

// PruneInterfaces removes interface names that are not in keep (e.g. veth
// names left behind by pods that are gone; names repeat when a pod with the
// same name is recreated). It is idempotent.
func (m *Manager) PruneInterfaces(keep []string) (err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	defer recoverPanic(&err)
	conn, err := m.conn()
	if err != nil {
		return err
	}
	names, err := m.interfacesLocked(conn)
	if err != nil {
		return err
	}
	keepSet := make(map[string]bool, len(keep))
	for _, n := range keep {
		keepSet[n] = true
	}
	var stale []string
	for _, n := range names {
		if !keepSet[n] {
			stale = append(stale, n)
		}
	}
	if len(stale) == 0 {
		return nil
	}
	if err := conn.SetDeleteElements(m.ifacesSet(m.table()), ifnameElems(stale)); err != nil {
		return fmt.Errorf("flowoffload: prune interfaces: %w", err)
	}
	if err := conn.Flush(); err != nil {
		return fmt.Errorf("flowoffload: prune interfaces: %w", err)
	}
	return nil
}

// Devices returns the devices currently registered with the flowtable.
func (m *Manager) Devices() (devices []string, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	defer recoverPanic(&err)
	conn, err := m.conn()
	if err != nil {
		return nil, err
	}
	fts, err := conn.ListFlowtables(m.table())
	if err != nil {
		return nil, fmt.Errorf("flowoffload: list flowtables: %w", err)
	}
	for _, ft := range fts {
		if ft.Name == FlowtableName {
			return ft.Devices, nil
		}
	}
	return nil, fmt.Errorf("flowoffload: flowtable %q not found", FlowtableName)
}

// Healthy reports whether the table has the layout Setup writes: both sets,
// the flowtable, the forward chain at ChainPriority with its single gate rule
// jumping to the offload chain, and the two flow add rules. A missing table is unhealthy, not an error.
func (m *Manager) Healthy() (healthy bool, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	defer recoverPanic(&err)
	conn, err := m.conn()
	if err != nil {
		return false, err
	}
	t := m.table()
	if _, err := conn.GetSetElements(m.set(t)); err != nil {
		return false, nil
	}
	if _, err := conn.GetSetElements(m.ifacesSet(t)); err != nil {
		return false, nil
	}
	fts, err := conn.ListFlowtables(t)
	if err != nil {
		return false, nil
	}
	found := false
	for _, ft := range fts {
		found = found || ft.Name == FlowtableName
	}
	if !found {
		return false, nil
	}
	if fwd, err := conn.ListChain(t, ChainName); err != nil || fwd.Priority == nil || *fwd.Priority != ChainPriority {
		return false, nil
	}
	// A rule can decode to no expressions (the library skips expression types
	// it does not know), so check lengths before looking at the last one.
	gate, err := conn.GetRules(t, &nftables.Chain{Name: ChainName, Table: t})
	if err != nil || len(gate) != 1 {
		return false, nil
	}
	if v, ok := lastExpr(gate[0]).(*expr.Verdict); !ok || v.Kind != expr.VerdictJump || v.Chain != OffloadChainName {
		return false, nil
	}
	rules, err := conn.GetRules(t, &nftables.Chain{Name: OffloadChainName, Table: t})
	if err != nil || len(rules) != 2 {
		return false, nil
	}
	for _, r := range rules {
		if _, ok := lastExpr(r).(*expr.FlowOffload); !ok {
			return false, nil
		}
	}
	return true, nil
}

// lastExpr returns a rule's last expression, or nil if it has none.
func lastExpr(r *nftables.Rule) expr.Any {
	if len(r.Exprs) == 0 {
		return nil
	}
	return r.Exprs[len(r.Exprs)-1]
}

// Cleanup deletes the table. It is idempotent.
func (m *Manager) Cleanup() (err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	defer recoverPanic(&err)
	conn, err := m.conn()
	if err != nil {
		return err
	}
	conn.DelTable(m.table())
	if err := conn.Flush(); err != nil && !errors.Is(err, unix.ENOENT) {
		return fmt.Errorf("flowoffload: delete table: %w", err)
	}
	return nil
}

// gateRuleExprs builds: meta nfproto ipv4 iifname @ifaces oifname @ifaces jump offload
func gateRuleExprs(ifaces *nftables.Set) []expr.Any {
	return []expr.Any{
		&expr.Meta{Key: expr.MetaKeyNFPROTO, Register: 1},
		&expr.Cmp{Op: expr.CmpOpEq, Register: 1, Data: []byte{unix.NFPROTO_IPV4}},
		&expr.Meta{Key: expr.MetaKeyIIFNAME, Register: 1},
		&expr.Lookup{SourceRegister: 1, SetName: ifaces.Name, SetID: ifaces.ID},
		&expr.Meta{Key: expr.MetaKeyOIFNAME, Register: 1},
		&expr.Lookup{SourceRegister: 1, SetName: ifaces.Name, SetID: ifaces.ID},
		&expr.Verdict{Kind: expr.VerdictJump, Chain: OffloadChainName},
	}
}

// offloadRuleExprs builds:
//
//	ip {s,d}addr @pods-v4 meta l4proto tcp ct state established counter flow add @ft
//
// It repeats the nfproto check (the gate already did it) only so nft can show
// the payload match as "ip saddr"; it runs for gated slow-path packets only.
func offloadRuleExprs(set *nftables.Set, addrOffset uint32) []expr.Any {
	return []expr.Any{
		&expr.Meta{Key: expr.MetaKeyNFPROTO, Register: 1},
		&expr.Cmp{Op: expr.CmpOpEq, Register: 1, Data: []byte{unix.NFPROTO_IPV4}},
		&expr.Payload{DestRegister: 1, Base: expr.PayloadBaseNetworkHeader, Offset: addrOffset, Len: 4},
		&expr.Lookup{SourceRegister: 1, SetName: set.Name, SetID: set.ID},
		&expr.Meta{Key: expr.MetaKeyL4PROTO, Register: 1},
		&expr.Cmp{Op: expr.CmpOpEq, Register: 1, Data: []byte{unix.IPPROTO_TCP}},
		&expr.Ct{Key: expr.CtKeySTATE, Register: 1},
		&expr.Bitwise{
			SourceRegister: 1, DestRegister: 1, Len: 4,
			Mask: binaryutil.NativeEndian.PutUint32(expr.CtStateBitESTABLISHED),
			Xor:  binaryutil.NativeEndian.PutUint32(0),
		},
		&expr.Cmp{Op: expr.CmpOpNeq, Register: 1, Data: []byte{0, 0, 0, 0}},
		&expr.Counter{},
		&expr.FlowOffload{Name: FlowtableName},
	}
}
