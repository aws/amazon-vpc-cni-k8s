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

package flowoffload

import (
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"testing"

	"github.com/google/nftables"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

// fakeNFT is in-memory nftables state shared by the fakeConns handed out to a
// Manager. It records every batch that is flushed.
type fakeNFT struct {
	mu         sync.Mutex
	panicOn    string                           // operation that panics, e.g. "Flush" or "GetSetElements"
	elems      map[string][]nftables.SetElement // set name -> elements
	listErr    map[string]error                 // set name -> GetSetElements error
	rules      map[string][]*nftables.Rule      // chain name -> rules
	flowtables []*nftables.Flowtable
	chainPrio  map[string]nftables.ChainPriority // base chains ListChain finds
	flushed    [][]string
}

func newFakeNFT() *fakeNFT {
	return &fakeNFT{elems: map[string][]nftables.SetElement{}, listErr: map[string]error{}, rules: map[string][]*nftables.Rule{}}
}

// fakeConn buffers operations until Flush, like *nftables.Conn.
type fakeConn struct {
	st     *fakeNFT
	queued []string
}

func elemString(set string, e nftables.SetElement) string {
	if set == IfacesSetName {
		return ifnameFromKey(e.Key)
	}
	return net.IP(e.Key).String()
}

func (c *fakeConn) op(format string, args ...any) {
	c.queued = append(c.queued, fmt.Sprintf(format, args...))
}

func (c *fakeConn) AddTable(t *nftables.Table) *nftables.Table { c.op("add table"); return t }
func (c *fakeConn) DelTable(*nftables.Table)                   { c.op("delete table") }
func (c *fakeConn) AddChain(ch *nftables.Chain) *nftables.Chain {
	c.op("add chain %s", ch.Name)
	return ch
}
func (c *fakeConn) FlushChain(ch *nftables.Chain) { c.op("flush chain %s", ch.Name) }
func (c *fakeConn) AddRule(r *nftables.Rule) *nftables.Rule {
	c.op("add rule %s", r.Chain.Name)
	return r
}
func (c *fakeConn) AddSet(s *nftables.Set, _ []nftables.SetElement) error {
	c.op("add set %s", s.Name)
	return nil
}
func (c *fakeConn) SetAddElements(s *nftables.Set, vals []nftables.SetElement) error {
	for _, v := range vals {
		c.op("add element %s %s", s.Name, elemString(s.Name, v))
	}
	return nil
}
func (c *fakeConn) SetDeleteElements(s *nftables.Set, vals []nftables.SetElement) error {
	for _, v := range vals {
		c.op("delete element %s %s", s.Name, elemString(s.Name, v))
	}
	return nil
}
func (c *fakeConn) maybePanic(op string) {
	c.st.mu.Lock()
	p := c.st.panicOn
	c.st.mu.Unlock()
	if p == op {
		panic("index out of range [17] with length 16") // as unix.FdSet.Set does for fd >= 1024
	}
}

func (c *fakeConn) GetSetElements(s *nftables.Set) ([]nftables.SetElement, error) {
	c.maybePanic("GetSetElements")
	c.st.mu.Lock()
	defer c.st.mu.Unlock()
	if err := c.st.listErr[s.Name]; err != nil {
		return nil, err
	}
	return append([]nftables.SetElement(nil), c.st.elems[s.Name]...), nil
}
func (c *fakeConn) GetRules(_ *nftables.Table, ch *nftables.Chain) ([]*nftables.Rule, error) {
	c.st.mu.Lock()
	defer c.st.mu.Unlock()
	return c.st.rules[ch.Name], nil
}
func (c *fakeConn) ListChain(t *nftables.Table, name string) (*nftables.Chain, error) {
	c.st.mu.Lock()
	defer c.st.mu.Unlock()
	if p, ok := c.st.chainPrio[name]; ok {
		return &nftables.Chain{Name: name, Table: t, Priority: &p}, nil
	}
	return nil, unix.ENOENT
}
func (c *fakeConn) DelChain(ch *nftables.Chain) { c.op("delete chain %s", ch.Name) }
func (c *fakeConn) AddFlowtable(f *nftables.Flowtable) *nftables.Flowtable {
	c.op("add flowtable %s %s", f.Name, strings.Join(f.Devices, ","))
	return f
}
func (c *fakeConn) ListFlowtables(*nftables.Table) ([]*nftables.Flowtable, error) {
	c.st.mu.Lock()
	defer c.st.mu.Unlock()
	return c.st.flowtables, nil
}
func (c *fakeConn) ListTablesOfFamily(nftables.TableFamily) ([]*nftables.Table, error) {
	return nil, nil
}
func (c *fakeConn) Flush() error {
	c.maybePanic("Flush")
	c.st.mu.Lock()
	defer c.st.mu.Unlock()
	if len(c.queued) > 0 {
		c.st.flushed = append(c.st.flushed, c.queued)
	}
	c.queued = nil
	return nil
}

func newFakeConnManager(st *fakeNFT) *Manager {
	return NewManager(func() (Conn, error) { return &fakeConn{st: st}, nil })
}

// A change abandoned on an error must not be sent with a
// later, unrelated transaction.
func TestAbandonedChangeIsNotSentWithTheNextOne(t *testing.T) {
	st := newFakeNFT()
	st.elems[SetName] = []nftables.SetElement{{Key: net.ParseIP("10.0.0.1").To4()}}
	st.listErr[IfacesSetName] = errors.New("netlink receive: interrupted")
	m := newFakeConnManager(st)

	require.Error(t, m.RemovePod(net.ParseIP("10.0.0.1"), "eniA"))
	st.mu.Lock()
	delete(st.listErr, IfacesSetName)
	st.mu.Unlock()
	require.NoError(t, m.AddDevices([]string{"ens6"}))

	for _, batch := range st.flushed {
		for _, op := range batch {
			assert.NotContains(t, op, "delete element", "a change from the failed RemovePod leaked into a later transaction: %v", batch)
		}
	}
}

// A rule the library decodes to no expressions (e.g. one made
// only of expression types it does not support) must not crash ipamd.
func TestHealthyRejectsRuleWithoutExpressions(t *testing.T) {
	st := newFakeNFT()
	st.flowtables = []*nftables.Flowtable{{Name: FlowtableName}}
	st.chainPrio = map[string]nftables.ChainPriority{ChainName: ChainPriority}
	st.rules[ChainName] = []*nftables.Rule{{}}
	m := newFakeConnManager(st)

	healthy, err := m.Healthy()
	require.NoError(t, err)
	assert.False(t, healthy)
}

// A panic in the nftables library (it uses select(2),
// which panics for fds >= 1024) must become an error, so offload fails open
// instead of crashing ipamd.
func TestLibraryPanicBecomesError(t *testing.T) {
	ip := net.ParseIP("10.0.0.1")
	calls := map[string]func(m *Manager) error{
		"Setup":     func(m *Manager) error { return m.Setup([]string{"ens5"}) },
		"AddPod":    func(m *Manager) error { return m.AddPod(ip, "eniA", "cid-a") },
		"RemovePod": func(m *Manager) error { return m.RemovePod(ip, "eniA") },
		"Pods":      func(m *Manager) error { _, err := m.Pods(); return err },
		"Cleanup":   func(m *Manager) error { return m.Cleanup() },
	}
	// The calls that reach each panicking library operation.
	for op, names := range map[string][]string{
		"Flush":          {"Setup", "AddPod", "RemovePod", "Cleanup"},
		"GetSetElements": {"AddPod", "RemovePod", "Pods"},
	} {
		for _, name := range names {
			t.Run(op+"/"+name, func(t *testing.T) {
				st := newFakeNFT()
				st.elems[SetName] = []nftables.SetElement{{Key: ip.To4()}} // so RemovePod has something to flush
				st.panicOn = op
				m := newFakeConnManager(st)
				var err error
				assert.NotPanics(t, func() { err = calls[name](m) })
				assert.Error(t, err)
			})
		}
	}
}
