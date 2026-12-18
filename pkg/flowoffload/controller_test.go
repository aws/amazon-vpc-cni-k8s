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
	"context"
	"errors"
	"fmt"
	"net"
	"sort"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
)

// fakeManager records kernel state in memory.
type fakeManager struct {
	mu              sync.Mutex
	setupErr        error
	existsErr       error
	cleanupFailures int // Cleanup fails this many more times
	// The nftables library can fail (a recovered panic) after the kernel
	// committed the batch: these calls take effect and still return an error.
	setupCommitsThenFails   int
	cleanupDeletesThenFails int
	setupCalls              int // every Setup call, including failed ones
	addErr                  error
	removeErr               error
	listErr                 error
	setups                  int
	pods                    map[string]fakePod // ip -> entry
	devices                 map[string]bool
	ifaces                  map[string]bool
	prunes                  [][]string
	unhealthy               bool
	exists                  bool // table present in the "kernel"
	cleanups                int
	adds                    []string // "ip veth", in call order
	removes                 []string
}

type fakePod struct{ veth, containerID string }

func newFakeManager() *fakeManager {
	return &fakeManager{pods: map[string]fakePod{}, devices: map[string]bool{}, ifaces: map[string]bool{}}
}

func (f *fakeManager) Exists() (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.existsErr != nil {
		return false, f.existsErr
	}
	return f.exists, nil
}

func (f *fakeManager) Setup(devices []string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.setupCalls++
	if f.setupErr != nil {
		return f.setupErr
	}
	f.setups++
	f.exists = true
	f.unhealthy = false
	for _, d := range devices {
		f.devices[d] = true
		f.ifaces[d] = true
	}
	if f.setupCommitsThenFails > 0 {
		f.setupCommitsThenFails--
		return errors.New("flowoffload: recovered panic: index out of range")
	}
	return nil
}

func (f *fakeManager) AddDevices(devices []string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, d := range devices {
		f.devices[d] = true
		f.ifaces[d] = true
	}
	return nil
}

func (f *fakeManager) PruneInterfaces(keep []string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	k := map[string]bool{}
	for _, n := range keep {
		k[n] = true
	}
	for n := range f.ifaces {
		if !k[n] {
			delete(f.ifaces, n)
		}
	}
	sorted := append([]string(nil), keep...)
	sort.Strings(sorted)
	f.prunes = append(f.prunes, sorted)
	return nil
}

func (f *fakeManager) AddPod(ip net.IP, veth, containerID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.addErr != nil {
		return f.addErr
	}
	if !f.exists {
		return errors.New("no such table")
	}
	f.pods[ip.String()] = fakePod{veth: veth, containerID: containerID}
	f.devices[veth] = true
	f.ifaces[veth] = true
	f.adds = append(f.adds, ip.String()+" "+veth)
	return nil
}

func (f *fakeManager) RemovePod(ip net.IP, veth string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.removeErr != nil {
		return f.removeErr
	}
	delete(f.pods, ip.String())
	if veth != "" {
		delete(f.ifaces, veth)
	}
	f.removes = append(f.removes, ip.String()+" "+veth)
	return nil
}

func (f *fakeManager) Interfaces() ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for n := range f.ifaces {
		out = append(out, n)
	}
	sort.Strings(out)
	return out, nil
}

func (f *fakeManager) Healthy() (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.exists && !f.unhealthy, nil
}

func (f *fakeManager) Devices() ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for n := range f.devices {
		out = append(out, n)
	}
	sort.Strings(out)
	return out, nil
}

func (f *fakeManager) hasIface(n string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.ifaces[n]
}

func (f *fakeManager) Cleanup() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cleanups++
	if f.cleanupFailures > 0 {
		f.cleanupFailures--
		return errors.New("netlink: device or resource busy")
	}
	f.exists = false
	f.pods = map[string]fakePod{}
	f.devices = map[string]bool{}
	f.ifaces = map[string]bool{}
	if f.cleanupDeletesThenFails > 0 {
		f.cleanupDeletesThenFails--
		return errors.New("flowoffload: recovered panic: index out of range")
	}
	return nil
}

func (f *fakeManager) tableExists() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.exists
}

func (f *fakeManager) Pods() ([]PodEntry, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.listErr != nil {
		return nil, f.listErr
	}
	if !f.exists {
		return nil, errors.New("no such table")
	}
	var pods []PodEntry
	for k, p := range f.pods {
		pods = append(pods, PodEntry{IP: net.ParseIP(k), ContainerID: p.containerID, Veth: p.veth})
	}
	sort.Slice(pods, func(i, j int) bool { return pods[i].IP.String() < pods[j].IP.String() })
	return pods, nil
}

// seedPod puts an entry into the "kernel" as a previous ipamd left it.
func (f *fakeManager) seedPod(ip, veth, containerID string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pods[ip] = fakePod{veth: veth, containerID: containerID}
}

// unregister drops a device from the flowtable, as the kernel does when the
// device is deleted.
func (f *fakeManager) unregister(dev string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.devices, dev)
}

func (e *env) eniListings() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.eniCalls
}

func (f *fakeManager) has(ip string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	_, ok := f.pods[ip]
	return ok
}

// env is a fake ipamd: pods in the cache, IP assignments and host veths.
type env struct {
	mu       sync.Mutex
	pods     map[string]*corev1.Pod // "ns/name"
	assigned map[string]string      // ip -> containerID
	veths    map[string]string      // ip -> veth
	enis     []string
	now      time.Time
	eniCalls int   // ENIDevices calls
	eniErr   error // ENIDevices fails while set
}

func newEnv() *env {
	return &env{
		pods:     map[string]*corev1.Pod{},
		assigned: map[string]string{},
		veths:    map[string]string{},
		enis:     []string{"ens5"},
		now:      time.Unix(1000, 0),
	}
}

func (e *env) addPod(ns, name string, ann map[string]string) { e.addPodUID(ns, name, "", ann) }

func (e *env) addPodUID(ns, name, uid string, ann map[string]string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.pods[ns+"/"+name] = &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name, UID: types.UID(uid), Annotations: ann}}
}

func (e *env) assign(ip, cid, veth string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.assigned[ip] = cid
	if veth != "" {
		e.veths[ip] = veth
	}
}

func (e *env) unassign(ip string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	delete(e.assigned, ip)
	delete(e.veths, ip)
}

// release removes the IP's assignment, as DelNetwork does before the plugin
// deletes the veth.
func (e *env) release(ip string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	delete(e.assigned, ip)
}

func (e *env) advance(d time.Duration) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.now = e.now.Add(d)
}

func (e *env) config(m manager) Config {
	return Config{
		Manager: m,
		GetPod: func(name, ns string) (*corev1.Pod, error) {
			e.mu.Lock()
			defer e.mu.Unlock()
			if p, ok := e.pods[ns+"/"+name]; ok {
				return p, nil
			}
			return nil, k8serrors.NewNotFound(schema.GroupResource{Resource: "pods"}, name)
		},
		HostVeth: func(ip net.IP) (string, error) {
			e.mu.Lock()
			defer e.mu.Unlock()
			if v, ok := e.veths[ip.String()]; ok {
				return v, nil
			}
			return "", ErrNotReady
		},
		Assignments: func() map[string]string {
			e.mu.Lock()
			defer e.mu.Unlock()
			out := make(map[string]string, len(e.assigned))
			for ip, cid := range e.assigned {
				out[ip] = cid
			}
			return out
		},
		Owner: func(ip net.IP) (string, bool) {
			e.mu.Lock()
			defer e.mu.Unlock()
			cid, ok := e.assigned[ip.String()]
			return cid, ok
		},
		ENIDevices: func() ([]string, error) {
			e.mu.Lock()
			defer e.mu.Unlock()
			e.eniCalls++
			if e.eniErr != nil {
				return nil, e.eniErr
			}
			return append([]string(nil), e.enis...), nil
		},
		PendingTimeout:    time.Minute,
		RetryInterval:     time.Hour, // tests drive the loop by hand
		ReconcileInterval: time.Hour,
		Now: func() time.Time {
			e.mu.Lock()
			defer e.mu.Unlock()
			return e.now
		},
	}
}

var enabled = map[string]string{AnnotationKey: "enabled"}

func ref(ns, name, cid, ip string) PodRef {
	return PodRef{Namespace: ns, Name: name, ContainerID: cid, IP: net.ParseIP(ip)}
}

func newTestController(t *testing.T) (*Controller, *fakeManager, *env) {
	t.Helper()
	m, e := newFakeManager(), newEnv()
	c := NewController(e.config(m))
	require.NoError(t, c.init()) // no background loop: tests drive it by hand
	return c, m, e
}

func programOne(t *testing.T, c *Controller, e *env, ip string) {
	t.Helper()
	e.addPod("ns", "one-"+ip, enabled)
	e.assign(ip, "cid-"+ip, "eni-"+ip)
	c.PodAdded(ref("ns", "one-"+ip, "cid-"+ip, ip))
	c.processPending()
	require.True(t, c.Offloaded(net.ParseIP(ip)))
}

func TestStartRegistersENIs(t *testing.T) {
	c, m, e := newTestController(t)
	programOne(t, c, e, "10.0.0.1")
	assert.True(t, m.devices["ens5"], "ENIs registered when the table is created")
}

// A node where no pod opted in must not build the table at
// startup, nor list ENIs or call netlink on every reconcile.
func TestIdleNodeDoesNotTouchTheKernelOrIMDS(t *testing.T) {
	c, m, e := newTestController(t)
	c.reconcile()
	c.reconcile()
	assert.False(t, m.tableExists())
	assert.Zero(t, m.setups, "no table built at startup when none exists")
	assert.Zero(t, m.cleanups, "no netlink calls on an idle node")
	assert.Zero(t, e.eniListings(), "no IMDS ENI listing on an idle node")
}

func TestTableFollowsOptedInPods(t *testing.T) {
	c, m, e := newTestController(t)
	programOne(t, c, e, "10.0.0.2")
	assert.True(t, m.tableExists(), "created for the first opted-in pod")
	programOne(t, c, e, "10.0.0.3")

	e.unassign("10.0.0.2")
	c.PodDeleted(net.ParseIP("10.0.0.2"), "cid-10.0.0.2")
	c.processPending()
	assert.True(t, m.tableExists(), "kept while another pod is offloaded")
	e.unassign("10.0.0.3")
	c.PodDeleted(net.ParseIP("10.0.0.3"), "cid-10.0.0.3")
	c.processPending()
	assert.False(t, m.tableExists(), "removed with the last opted-in pod")

	programOne(t, c, e, "10.0.0.4")
	assert.True(t, m.tableExists(), "and created again for the next one")
}

func TestStartRemovesLeftoverTableWithNothingToAdopt(t *testing.T) {
	m, e := newFakeManager(), newEnv()
	m.exists = true // e.g. left by a previous ipamd
	c := NewController(e.config(m))
	require.NoError(t, c.init())
	assert.False(t, m.tableExists())
}

// Without a table, nothing is probed at startup: a kernel that cannot create
// the table leaves opted-in pods on the normal datapath.
func TestSetupFailureLeavesPodOnNormalDatapath(t *testing.T) {
	m, e := newFakeManager(), newEnv()
	m.setupErr = errors.New("flowtable not supported")
	c := NewController(e.config(m))
	require.NoError(t, c.init())
	e.addPod("ns", "a", enabled)
	e.assign("10.0.0.90", "cid-a", "enia")
	c.PodAdded(ref("ns", "a", "cid-a", "10.0.0.90"))
	c.processPending()
	assert.False(t, c.Offloaded(net.ParseIP("10.0.0.90")))
	assert.Empty(t, m.adds)
}

// If ipamd cannot take over a table left by a previous
// ipamd, it must remove it rather than leave it offloading pods unmanaged.
func TestStartRemovesATableItCannotManage(t *testing.T) {
	m, e := newFakeManager(), newEnv()
	m.exists = true
	m.seedPod("10.0.0.80", "enia", "cid-a")
	e.assign("10.0.0.80", "cid-a", "enia")
	m.setupErr = errors.New("netlink: operation not supported")
	c := NewController(e.config(m))
	assert.Error(t, c.Start(context.Background()))
	assert.False(t, m.tableExists(), "an unmanaged table would keep offloading pods nobody tracks")
}

func TestAnnotatedPodIsOffloaded(t *testing.T) {
	c, m, e := newTestController(t)
	e.addPod("ns", "a", enabled)
	e.assign("10.0.0.5", "cid-a", "eni1")

	c.PodAdded(ref("ns", "a", "cid-a", "10.0.0.5"))
	c.processPending()

	assert.True(t, m.has("10.0.0.5"))
	assert.Equal(t, []string{"10.0.0.5 eni1"}, m.adds)
	assert.True(t, c.Offloaded(net.ParseIP("10.0.0.5")))
	assert.Equal(t, 0, c.PendingCount())
}

func TestPodWithoutAnnotationIsNotOffloaded(t *testing.T) {
	c, m, e := newTestController(t)
	e.addPod("ns", "plain", map[string]string{"other": "x"})
	e.assign("10.0.0.6", "cid-p", "eni2")

	c.PodAdded(ref("ns", "plain", "cid-p", "10.0.0.6"))
	c.processPending()

	assert.Empty(t, m.adds)
	assert.Equal(t, 0, c.PendingCount(), "decided, not left pending")
}

func TestBranchENIPodIsSkipped(t *testing.T) {
	c, m, e := newTestController(t)
	e.addPod("ns", "sgp", map[string]string{AnnotationKey: "enabled", "vpc.amazonaws.com/pod-eni": `[{"eniId":"eni-1"}]`})
	e.assign("10.0.0.7", "cid-s", "eni3")

	c.PodAdded(ref("ns", "sgp", "cid-s", "10.0.0.7"))
	c.processPending()

	assert.Empty(t, m.adds)
	assert.Equal(t, 0, c.PendingCount())
}

func TestIPv6IsIgnored(t *testing.T) {
	c, m, e := newTestController(t)
	e.addPod("ns", "v6", enabled)
	c.PodAdded(ref("ns", "v6", "cid-6", "2001:db8::5"))
	c.processPending()
	assert.Empty(t, m.adds)
	assert.Equal(t, 0, c.PendingCount())
}

func TestWaitsForPodCacheAndVeth(t *testing.T) {
	c, m, e := newTestController(t)
	e.assign("10.0.0.8", "cid-w", "") // assigned, but no veth yet and pod not in cache

	c.PodAdded(ref("ns", "w", "cid-w", "10.0.0.8"))
	c.processPending()
	assert.Empty(t, m.adds)
	assert.Equal(t, 1, c.PendingCount(), "pod not in cache yet")

	e.addPod("ns", "w", enabled)
	c.processPending()
	assert.Empty(t, m.adds)
	assert.Equal(t, 1, c.PendingCount(), "veth not created yet")

	e.assign("10.0.0.8", "cid-w", "eniw")
	c.processPending()
	assert.Equal(t, []string{"10.0.0.8 eniw"}, m.adds)
	assert.Equal(t, 0, c.PendingCount())
}

func TestPendingTimesOut(t *testing.T) {
	c, m, e := newTestController(t)
	e.addPod("ns", "slow", enabled)
	e.assign("10.0.0.9", "cid-slow", "") // veth never appears

	c.PodAdded(ref("ns", "slow", "cid-slow", "10.0.0.9"))
	c.processPending()
	assert.Equal(t, 1, c.PendingCount())

	e.advance(2 * time.Minute)
	c.processPending()
	assert.Equal(t, 0, c.PendingCount(), "given up after PendingTimeout")
	assert.Empty(t, m.adds)
}

func TestAddFailureIsRetried(t *testing.T) {
	c, m, e := newTestController(t)
	e.addPod("ns", "r", enabled)
	e.assign("10.0.0.10", "cid-r", "enir")
	m.addErr = errors.New("transient netlink error")

	c.PodAdded(ref("ns", "r", "cid-r", "10.0.0.10"))
	c.processPending()
	assert.Equal(t, 1, c.PendingCount())

	m.addErr = nil
	c.processPending()
	assert.True(t, m.has("10.0.0.10"))
	assert.Equal(t, 0, c.PendingCount())
}

func TestDeleteBeforeProgrammingCancels(t *testing.T) {
	c, m, e := newTestController(t)
	e.addPod("ns", "d", enabled)
	e.assign("10.0.0.11", "cid-d", "") // veth not ready, stays pending

	c.PodAdded(ref("ns", "d", "cid-d", "10.0.0.11"))
	c.processPending()
	c.PodDeleted(net.ParseIP("10.0.0.11"), "cid-d")
	c.processPending()
	e.assign("10.0.0.11", "cid-d", "enid") // even if a veth shows up
	c.processPending()

	assert.Empty(t, m.adds)
	assert.Equal(t, 0, c.PendingCount())
}

func TestPodNoLongerAssignedIsDropped(t *testing.T) {
	c, m, e := newTestController(t)
	e.addPod("ns", "gone", enabled)
	e.assign("10.0.0.12", "cid-new", "enig") // IP now belongs to a different sandbox

	c.PodAdded(ref("ns", "gone", "cid-old", "10.0.0.12"))
	c.processPending()

	assert.Empty(t, m.adds)
	assert.Equal(t, 0, c.PendingCount())
}

func TestDeleteRemovesProgrammedPod(t *testing.T) {
	c, m, e := newTestController(t)
	e.addPod("ns", "x", enabled)
	e.assign("10.0.0.13", "cid-x", "enix")
	c.PodAdded(ref("ns", "x", "cid-x", "10.0.0.13"))
	c.processPending()
	require.True(t, m.has("10.0.0.13"))

	c.PodDeleted(net.ParseIP("10.0.0.13"), "cid-x")
	c.processPending()
	assert.False(t, m.has("10.0.0.13"))
	assert.False(t, c.Offloaded(net.ParseIP("10.0.0.13")))

	assert.False(t, m.hasIface("enix"), "pod veth leaves the interface set")

	c.PodDeleted(net.ParseIP("10.0.0.13"), "cid-x") // repeated DEL is a no-op
	c.processPending()
	assert.Equal(t, []string{"10.0.0.13 enix"}, m.removes)
}

func TestDeleteForOtherContainerIsIgnored(t *testing.T) {
	c, m, e := newTestController(t)
	e.addPod("ns", "y", enabled)
	e.assign("10.0.0.14", "cid-y2", "eniy")
	c.PodAdded(ref("ns", "y", "cid-y2", "10.0.0.14"))
	c.processPending()

	c.PodDeleted(net.ParseIP("10.0.0.14"), "cid-y1") // stale DEL from an older sandbox
	c.processPending()
	assert.True(t, m.has("10.0.0.14"))
	assert.Empty(t, m.removes)
}

func TestFailedRemoveIsRetriedByReconcile(t *testing.T) {
	c, m, e := newTestController(t)
	e.addPod("ns", "z", enabled)
	e.assign("10.0.0.15", "cid-z", "eniz")
	c.PodAdded(ref("ns", "z", "cid-z", "10.0.0.15"))
	c.processPending()

	m.removeErr = errors.New("netlink busy")
	e.unassign("10.0.0.15")
	c.PodDeleted(net.ParseIP("10.0.0.15"), "cid-z")
	c.processPending()
	require.True(t, m.has("10.0.0.15"))

	m.removeErr = nil
	c.reconcile()
	assert.False(t, m.has("10.0.0.15"))
	assert.False(t, c.Offloaded(net.ParseIP("10.0.0.15")))
}

func TestReconcileAdoptsAssignedAndRemovesStale(t *testing.T) {
	m, e := newFakeManager(), newEnv()
	// Kernel state left by a previous ipamd: one IP still assigned, one released.
	m.exists = true
	m.seedPod("10.0.0.20", "enia", "cid-keep")
	m.seedPod("10.0.0.21", "enib", "cid-gone")
	e.assign("10.0.0.20", "cid-keep", "enia")

	c := NewController(e.config(m))
	require.NoError(t, c.init())

	assert.True(t, c.Offloaded(net.ParseIP("10.0.0.20")), "adopted")
	assert.True(t, m.has("10.0.0.20"))
	assert.False(t, m.has("10.0.0.21"), "stale entry removed")
}

func TestReconcileRestoresLostEntries(t *testing.T) {
	c, m, e := newTestController(t)
	e.addPod("ns", "lost", enabled)
	e.assign("10.0.0.22", "cid-l", "enil")
	c.PodAdded(ref("ns", "lost", "cid-l", "10.0.0.22"))
	c.processPending()

	m.mu.Lock()
	m.pods = map[string]fakePod{} // someone flushed the table
	m.mu.Unlock()
	c.reconcile()
	assert.True(t, m.has("10.0.0.22"))
}

func TestReconcileReleasesUnassignedProgrammed(t *testing.T) {
	c, m, e := newTestController(t)
	e.addPod("ns", "missed", enabled)
	e.assign("10.0.0.23", "cid-m", "enim")
	c.PodAdded(ref("ns", "missed", "cid-m", "10.0.0.23"))
	c.processPending()

	e.unassign("10.0.0.23") // DEL never reached us
	c.reconcile()
	assert.False(t, m.has("10.0.0.23"))
	assert.False(t, c.Offloaded(net.ParseIP("10.0.0.23")))
}

func TestReconcileRegistersNewENIs(t *testing.T) {
	c, m, e := newTestController(t)
	programOne(t, c, e, "10.0.0.5")
	e.mu.Lock()
	e.enis = append(e.enis, "ens6")
	e.mu.Unlock()
	c.reconcile()
	assert.True(t, m.devices["ens6"])
}

func TestReconcileRecoversMissingTable(t *testing.T) {
	c, m, e := newTestController(t)
	programOne(t, c, e, "10.0.0.6")
	before := m.setups
	m.listErr = errors.New("no such table")
	c.reconcile()
	assert.Equal(t, before+1, m.setups, "Setup re-run when the table can't be read")
}

func TestBackgroundLoopProgramsPods(t *testing.T) {
	m, e := newFakeManager(), newEnv()
	cfg := e.config(m)
	cfg.RetryInterval = 5 * time.Millisecond
	cfg.Now = time.Now
	c := NewController(cfg)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	require.NoError(t, c.Start(ctx))

	e.addPod("ns", "bg", enabled)
	e.assign("10.0.0.30", "cid-bg", "enibg")
	c.PodAdded(ref("ns", "bg", "cid-bg", "10.0.0.30"))

	assert.Eventually(t, func() bool { return m.has("10.0.0.30") }, 2*time.Second, 5*time.Millisecond)
}

func TestReconcilePrunesStaleInterfaces(t *testing.T) {
	m, e := newFakeManager(), newEnv()
	// A veth name left behind by a pod whose IP is gone (veth names repeat when
	// a pod with the same name is recreated, so stale names must not linger).
	m.exists = true
	m.seedPod("10.0.0.39", "eniold", "cid-old") // keeps the table at startup (adopted below)
	e.assign("10.0.0.39", "cid-old", "eniold")
	m.ifaces["enistale"] = true
	c := NewController(e.config(m))
	require.NoError(t, c.init())

	e.addPod("ns", "p", enabled)
	e.assign("10.0.0.40", "cid-p", "enip")
	c.PodAdded(ref("ns", "p", "cid-p", "10.0.0.40"))
	c.processPending()
	c.reconcile()

	assert.False(t, m.hasIface("enistale"))
	assert.True(t, m.hasIface("enip"), "programmed pod veth kept")
	assert.True(t, m.hasIface("ens5"), "ENI kept")
	assert.Equal(t, []string{"eniold", "enip", "ens5"}, m.prunes[len(m.prunes)-1])
}

func TestAdoptedPodKeepsItsVeth(t *testing.T) {
	m, e := newFakeManager(), newEnv()
	m.exists = true
	m.seedPod("10.0.0.41", "enia", "cid-a")
	m.ifaces["enia"] = true
	e.assign("10.0.0.41", "cid-a", "enia")
	c := NewController(e.config(m))
	require.NoError(t, c.init())

	assert.True(t, m.hasIface("enia"), "adopted pod's veth found via its route and kept")
	c.PodDeleted(net.ParseIP("10.0.0.41"), "cid-a")
	c.processPending()
	assert.False(t, m.hasIface("enia"))
}

func TestSlowPodLookupDoesNotBlockAddOrDelete(t *testing.T) {
	m, e := newFakeManager(), newEnv()
	cfg := e.config(m)
	release := make(chan struct{})
	entered := make(chan struct{}, 1)
	cfg.GetPod = func(name, ns string) (*corev1.Pod, error) {
		select {
		case entered <- struct{}{}:
		default:
		}
		<-release // e.g. an informer that has not synced
		return nil, errors.New("timeout")
	}
	c := NewController(cfg)
	require.NoError(t, c.init())
	e.assign("10.0.0.50", "cid-s", "enis")
	c.PodAdded(ref("ns", "s", "cid-s", "10.0.0.50"))

	go c.processPending()
	<-entered

	done := make(chan struct{})
	go func() {
		c.PodAdded(ref("ns", "t", "cid-t", "10.0.0.51"))
		c.PodDeleted(net.ParseIP("10.0.0.52"), "cid-u")
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("PodAdded/PodDeleted blocked behind a slow pod lookup (would hang CNI ADD/DEL)")
	}
	close(release)
}

func TestDeleteDuringLookupWins(t *testing.T) {
	m, e := newFakeManager(), newEnv()
	cfg := e.config(m)
	release := make(chan struct{})
	entered := make(chan struct{}, 1)
	cfg.GetPod = func(name, ns string) (*corev1.Pod, error) {
		entered <- struct{}{}
		<-release
		return &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns, Annotations: enabled}}, nil
	}
	c := NewController(cfg)
	require.NoError(t, c.init())
	e.assign("10.0.0.53", "cid-r", "enir")
	c.PodAdded(ref("ns", "r", "cid-r", "10.0.0.53"))

	finished := make(chan struct{})
	go func() { c.processPending(); close(finished) }()
	<-entered
	c.PodDeleted(net.ParseIP("10.0.0.53"), "cid-r") // DEL arrives while the lookup is in flight
	close(release)
	<-finished

	assert.Empty(t, m.adds, "a pod deleted mid-lookup must not be programmed")
	assert.Equal(t, 0, c.PendingCount())
}

func TestDeleteKeepsVethSharedWithNewerSandbox(t *testing.T) {
	c, m, e := newTestController(t)
	e.addPod("ns", "p", enabled)
	// Old sandbox C1 and its replacement C2 have different IPs but the same veth
	// name, because the name derives from the pod's namespace and name.
	e.assign("10.0.0.60", "cid-c1", "enip")
	c.PodAdded(ref("ns", "p", "cid-c1", "10.0.0.60"))
	c.processPending()
	e.assign("10.0.0.61", "cid-c2", "enip")
	c.PodAdded(ref("ns", "p", "cid-c2", "10.0.0.61"))
	c.processPending()

	e.unassign("10.0.0.60")
	c.PodDeleted(net.ParseIP("10.0.0.60"), "cid-c1") // late DEL of the old sandbox
	c.processPending()

	assert.True(t, m.hasIface("enip"), "the newer sandbox still uses this veth name")
	assert.True(t, m.has("10.0.0.61"))
	assert.False(t, m.has("10.0.0.60"))
}

func TestReconcileRestoresMissingInterface(t *testing.T) {
	c, m, e := newTestController(t)
	e.addPod("ns", "q", enabled)
	e.assign("10.0.0.62", "cid-q", "eniq")
	c.PodAdded(ref("ns", "q", "cid-q", "10.0.0.62"))
	c.processPending()

	m.mu.Lock()
	delete(m.ifaces, "eniq") // the IP is still in the set, but its veth fell out of the gate
	m.mu.Unlock()
	c.reconcile()
	assert.True(t, m.hasIface("eniq"), "reconcile must restore a programmed pod's veth")
}

func TestReconcileRepairsDriftedLayout(t *testing.T) {
	c, m, e := newTestController(t)
	programOne(t, c, e, "10.0.0.7")
	before := m.setups
	c.reconcile()
	assert.Equal(t, before, m.setups, "no Setup when the layout is intact")

	m.mu.Lock()
	m.unhealthy = true // e.g. the gate chain was deleted
	m.mu.Unlock()
	c.reconcile()
	assert.Equal(t, before+1, m.setups, "reconcile re-runs Setup when the layout drifted")
}

// blockingManager stands in for a netlink call stuck behind the nf_tables
// commit mutex (e.g. a large iptables-nft restore): once armed, calls to the
// named method block until unblock is called.
type blockingManager struct {
	*fakeManager
	method  string
	armed   atomic.Bool
	entered chan struct{}
	release chan struct{}
	once    sync.Once
}

func newBlockingManager(method string) *blockingManager {
	return &blockingManager{fakeManager: newFakeManager(), method: method, entered: make(chan struct{}, 1), release: make(chan struct{})}
}

func (b *blockingManager) unblock() { b.once.Do(func() { close(b.release) }) }

func (b *blockingManager) wait(method string) {
	if b.method == method && b.armed.Load() {
		select {
		case b.entered <- struct{}{}:
		default:
		}
		<-b.release
	}
}

func (b *blockingManager) Healthy() (bool, error) {
	b.wait("Healthy")
	return b.fakeManager.Healthy()
}

func (b *blockingManager) RemovePod(ip net.IP, veth string) error {
	b.wait("RemovePod")
	return b.fakeManager.RemovePod(ip, veth)
}

// CNI ADD and DEL must not wait for a netlink call that the
// background loop is making.
func TestAddAndDeleteDoNotWaitForNetlink(t *testing.T) {
	m, e := newBlockingManager("Healthy"), newEnv()
	defer m.unblock()
	c := NewController(e.config(m))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	require.NoError(t, c.Start(ctx))
	programOne(t, c, e, "10.0.0.70") // the table is active, so reconcile reads it

	m.armed.Store(true)
	go c.reconcile()
	<-m.entered // reconcile is now inside a netlink call

	done := make(chan struct{})
	go func() {
		c.PodAdded(ref("ns", "new", "cid-new", "10.0.0.71"))
		c.PodDeleted(net.ParseIP("10.0.0.72"), "cid-gone")
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("CNI ADD/DEL waited for a netlink call in the background loop")
	}
}

// DEL of an offloaded pod must not program the kernel itself;
// the background loop removes the entry.
func TestDeleteDoesNotWaitForNetlink(t *testing.T) {
	m, e := newBlockingManager("RemovePod"), newEnv()
	defer m.unblock()
	c := NewController(e.config(m))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	require.NoError(t, c.Start(ctx))
	programOne(t, c, e, "10.0.0.73")

	m.armed.Store(true)
	e.unassign("10.0.0.73")
	done := make(chan struct{})
	go func() {
		c.PodDeleted(net.ParseIP("10.0.0.73"), "cid-10.0.0.73")
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("CNI DEL waited for the kernel update")
	}
	m.unblock()
	assert.Eventually(t, func() bool { return !m.has("10.0.0.73") }, 2*time.Second, 5*time.Millisecond,
		"removed by the background loop")
}

// After an ipamd restart, a kernel entry is adopted only if
// the sandbox it was programmed for still owns the IP.
func TestAdoptionSkipsIPNowOwnedByAnotherSandbox(t *testing.T) {
	m, e := newFakeManager(), newEnv()
	// Left behind: the table, IP 10.0.0.5 programmed for opted-in sandbox cid-a.
	m.exists = true
	m.seedPod("10.0.0.5", "eni-old", "cid-a")
	m.ifaces["eni-old"] = true
	// ipamd has since assigned 10.0.0.5 to pod b, which did not opt in.
	e.addPod("ns", "b", nil)
	e.assign("10.0.0.5", "cid-b", "eni-b")

	c := NewController(e.config(m))
	require.NoError(t, c.init())

	assert.False(t, c.Offloaded(net.ParseIP("10.0.0.5")), "pod b never opted in")
	assert.False(t, m.hasIface("eni-b"), "pod b's veth must not be in the gate")
	assert.False(t, m.has("10.0.0.5"), "the stale entry is removed")
}

// An entry that records no owner (written by an earlier prototype)
// cannot be verified, so it is removed rather than adopted.
func TestAdoptionRemovesEntryWithoutOwner(t *testing.T) {
	m, e := newFakeManager(), newEnv()
	m.exists = true
	m.seedPod("10.0.0.6", "eni-x", "")
	e.assign("10.0.0.6", "cid-x", "eni-x")

	c := NewController(e.config(m))
	require.NoError(t, c.init())

	assert.False(t, c.Offloaded(net.ParseIP("10.0.0.6")))
	assert.False(t, m.has("10.0.0.6"))
}

// A replacement sandbox that did not opt in re-created the
// veth under the same name before the old sandbox's DEL arrived. Deleting the
// old veth took its route and its flowtable registration with it, so the old
// entry is stale and its veth name must leave the gate.
func TestReplacedVethLeavesTheGate(t *testing.T) {
	c, m, e := newTestController(t)
	e.addPod("ns", "db-0", enabled)
	e.assign("10.0.0.1", "cid-1", "eniV")
	c.PodAdded(ref("ns", "db-0", "cid-1", "10.0.0.1"))
	c.processPending()
	require.True(t, c.Offloaded(net.ParseIP("10.0.0.1")))

	e.addPod("ns", "db-0", nil)
	e.mu.Lock()
	delete(e.veths, "10.0.0.1") // the old veth and its route are gone
	e.mu.Unlock()
	m.unregister("eniV")
	e.assign("10.0.0.2", "cid-2", "eniV")
	c.PodAdded(ref("ns", "db-0", "cid-2", "10.0.0.2"))
	c.processPending()
	c.reconcile()

	assert.False(t, m.hasIface("eniV"), "the new sandbox did not opt in, so its veth must not pass the gate")
	assert.False(t, c.Offloaded(net.ParseIP("10.0.0.1")), "the old sandbox has no network left to offload")
}

func (e *env) failENIListing(err error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.eniErr = err
}

// An entry removed at restart because its owner is
// gone must take its veth name out of the gate even when the ENI listing
// fails (prune can't run without it).
func TestStaleEntryVethLeavesGateWhileENIListingFails(t *testing.T) {
	m, e := newFakeManager(), newEnv()
	m.exists = true
	m.seedPod("10.0.0.5", "eni-old", "cid-gone") // its pod was deleted while ipamd was down
	m.ifaces["eni-old"] = true
	m.seedPod("10.0.0.6", "eni-live", "cid-live") // keeps the table active
	m.ifaces["eni-live"] = true
	e.assign("10.0.0.6", "cid-live", "eni-live")
	e.failENIListing(errors.New("listing ENIs failed"))

	c := NewController(e.config(m))
	require.NoError(t, c.init())
	c.reconcile()

	assert.False(t, m.has("10.0.0.5"))
	assert.False(t, m.hasIface("eni-old"), "a recreated pod of the same name that did not opt in would pass the gate")
	assert.True(t, m.hasIface("eni-live"))
}

// A failed ENI listing must not stop pruning; the
// last known ENIs are kept.
func TestPruneUsesLastKnownENIsWhenListingFails(t *testing.T) {
	c, m, e := newTestController(t)
	programOne(t, c, e, "10.0.0.7")
	m.mu.Lock()
	m.ifaces["enistale"] = true
	m.mu.Unlock()
	e.failENIListing(errors.New("listing ENIs failed"))
	c.reconcile()
	assert.False(t, m.hasIface("enistale"))
	assert.True(t, m.hasIface("ens5"), "the last known ENIs stay in the gate")
	assert.True(t, m.hasIface("eni-10.0.0.7"))
}

// On a kernel that can't create the table, retries
// back off instead of listing ENIs and re-running Setup every 250ms.
func TestTableCreationFailureBacksOff(t *testing.T) {
	c, m, e := newTestController(t)
	m.setupErr = errors.New("operation not supported")
	e.addPod("ns", "a", enabled)
	e.assign("10.0.0.8", "cid-a", "enia")
	c.PodAdded(ref("ns", "a", "cid-a", "10.0.0.8"))
	for i := 0; i < 240; i++ { // one minute of 250ms retries (PendingTimeout in tests)
		c.processPending()
		e.advance(250 * time.Millisecond)
	}
	assert.LessOrEqual(t, m.setupCalls, 8, "Setup attempts")
	assert.LessOrEqual(t, e.eniListings(), 8, "ENI listings")
	assert.False(t, c.Offloaded(net.ParseIP("10.0.0.8")))
}

// The backoff must not stop a pod from being programmed once Setup works.
func TestTableCreationRecoversAfterBackoff(t *testing.T) {
	c, m, e := newTestController(t)
	m.mu.Lock()
	m.setupErr = errors.New("transient")
	m.mu.Unlock()
	e.addPod("ns", "a", enabled)
	e.assign("10.0.0.9", "cid-a", "enia")
	c.PodAdded(ref("ns", "a", "cid-a", "10.0.0.9"))
	c.processPending()
	require.False(t, c.Offloaded(net.ParseIP("10.0.0.9")))
	m.mu.Lock()
	m.setupErr = nil
	m.mu.Unlock()
	e.advance(5 * time.Second)
	c.processPending()
	assert.True(t, c.Offloaded(net.ParseIP("10.0.0.9")))
}

// If ipamd can't tell whether a table exists, it
// still tries to delete one left by a previous ipamd before giving up.
func TestStartCleansUpWhenTableCheckFails(t *testing.T) {
	m, e := newFakeManager(), newEnv()
	m.exists = true
	m.existsErr = errors.New("netlink: list tables: interrupted")
	c := NewController(e.config(m))
	assert.Error(t, c.init())
	assert.Equal(t, 1, m.cleanups)
	assert.False(t, m.tableExists())
}

// If ipamd can't take over a table left by a previous ipamd and deleting it
// fails too, it must keep trying until the table is verified gone: otherwise
// the table keeps offloading flows nobody manages.
func TestStartKeepsCleaningUpATableItCannotTakeOver(t *testing.T) {
	m, e := newFakeManager(), newEnv()
	m.exists = true
	m.setupErr = errors.New("netlink: operation not supported")
	m.cleanupFailures = 3
	cfg := e.config(m)
	cfg.RetryInterval = 5 * time.Millisecond
	c := NewController(cfg)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	require.Error(t, c.Start(ctx))
	assert.Eventually(t, func() bool { return !m.tableExists() }, 2*time.Second, 5*time.Millisecond,
		"the table is eventually removed")
}

// The same, when ipamd can't even tell whether a table exists at startup.
func TestStartKeepsCleaningUpWhenTheTableCheckFails(t *testing.T) {
	m, e := newFakeManager(), newEnv()
	m.exists = true
	m.existsErr = errors.New("netlink: interrupted")
	m.cleanupFailures = 2
	cfg := e.config(m)
	cfg.RetryInterval = 5 * time.Millisecond
	c := NewController(cfg)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	require.Error(t, c.Start(ctx))
	time.Sleep(20 * time.Millisecond)
	m.mu.Lock()
	m.existsErr = nil // netlink recovers
	m.mu.Unlock()
	assert.Eventually(t, func() bool { return !m.tableExists() }, 2*time.Second, 5*time.Millisecond)
}

// An ADD for an IP that is still programmed for another container (its DEL was
// lost or its removal failed) evicts the old entry right away instead of at the
// next reconcile, since its veth name may now belong to a pod that didn't opt in.
func TestAddEvictsTheIPsPreviousOwner(t *testing.T) {
	c, m, e := newTestController(t)
	e.addPod("ns", "db-0", enabled)
	e.assign("10.0.0.1", "cid-1", "eniV")
	c.PodAdded(ref("ns", "db-0", "cid-1", "10.0.0.1"))
	c.processPending()
	require.True(t, m.has("10.0.0.1"))

	// The IP now belongs to a new sandbox of a pod that didn't opt in.
	e.addPod("ns", "db-0", nil)
	e.assign("10.0.0.1", "cid-2", "eniV")
	c.PodAdded(ref("ns", "db-0", "cid-2", "10.0.0.1"))
	c.processPending()

	assert.False(t, m.has("10.0.0.1"))
	assert.False(t, m.hasIface("eniV"))
	assert.False(t, c.Offloaded(net.ParseIP("10.0.0.1")))
}

// Pod lookups can each take up to the API timeout. A DEL that arrives while
// several are pending must take effect after the lookup in flight, not after
// the whole batch.
func TestDeleteIsAppliedBetweenPodLookups(t *testing.T) {
	m, e := newFakeManager(), newEnv()
	cfg := e.config(m)
	entered := make(chan string, 8)
	release := make(chan struct{}, 8)
	cfg.GetPod = func(name, ns string) (*corev1.Pod, error) {
		e.mu.Lock()
		p, ok := e.pods[ns+"/"+name]
		e.mu.Unlock()
		if name != "first" { // the already-programmed pod is looked up without blocking
			entered <- name
			<-release
		}
		if !ok {
			return nil, errors.New("not found")
		}
		return p, nil
	}
	c := NewController(cfg)
	require.NoError(t, c.init())
	e.addPod("ns", "first", enabled)
	e.assign("10.0.0.1", "cid-first", "eni1")
	c.PodAdded(ref("ns", "first", "cid-first", "10.0.0.1"))
	c.processPending()
	require.True(t, m.has("10.0.0.1"))

	for i, n := range []string{"a", "b", "c"} {
		ip := fmt.Sprintf("10.0.1.%d", i+1)
		e.addPod("ns", n, enabled)
		e.assign(ip, "cid-"+n, "") // no veth yet, so they stay pending
		c.PodAdded(ref("ns", n, "cid-"+n, ip))
	}
	done := make(chan struct{})
	go func() { c.processPending(); close(done) }()
	<-entered // first slow lookup in flight
	e.unassign("10.0.0.1")
	c.PodDeleted(net.ParseIP("10.0.0.1"), "cid-first")
	release <- struct{}{}
	<-entered // second lookup started: the DEL must have been applied by now
	assert.False(t, m.has("10.0.0.1"), "DEL waited behind the remaining lookups")
	release <- struct{}{}
	<-entered
	release <- struct{}{}
	<-done
}

// A delayed ADD for an old sandbox may read a same-name replacement pod. The
// annotation counts only if the pod object is the sandbox's own (same UID).
func TestAddIgnoresAPodObjectWithAnotherUID(t *testing.T) {
	c, m, e := newTestController(t)
	e.addPodUID("ns", "db-0", "uid-new", enabled) // the replacement pod object
	e.assign("10.0.0.1", "cid-old", "eniV")
	r := ref("ns", "db-0", "cid-old", "10.0.0.1")
	r.UID = "uid-old"
	c.PodAdded(r)
	c.processPending()
	assert.Empty(t, m.adds, "the old sandbox's pod didn't necessarily opt in")
	assert.Equal(t, 1, c.PendingCount(), "retried (a pod cache that lags catches up), never offloaded")
	e.unassign("10.0.0.1")
	c.PodDeleted(net.ParseIP("10.0.0.1"), "cid-old") // the old sandbox goes away
	c.processPending()
	assert.Equal(t, 0, c.PendingCount())
	assert.Empty(t, m.adds)

	e.addPodUID("ns", "web-0", "uid-1", enabled)
	e.assign("10.0.0.2", "cid-1", "eniW")
	r = ref("ns", "web-0", "cid-1", "10.0.0.2")
	r.UID = "uid-1"
	c.PodAdded(r)
	c.processPending()
	assert.True(t, c.Offloaded(net.ParseIP("10.0.0.2")), "same UID: offloaded")
}

// One IP-to-owner index per cycle, not a datastore scan per pending pod.
func TestOneAssignmentIndexPerCycle(t *testing.T) {
	m, e := newFakeManager(), newEnv()
	cfg := e.config(m)
	calls := 0
	inner := cfg.Assignments
	cfg.Assignments = func() map[string]string { calls++; return inner() }
	c := NewController(cfg)
	require.NoError(t, c.init())
	for i := 0; i < 20; i++ {
		ip := fmt.Sprintf("10.0.2.%d", i+1)
		name := fmt.Sprintf("p%d", i)
		e.addPod("ns", name, enabled)
		e.assign(ip, "cid-"+name, "eni-"+name)
		c.PodAdded(ref("ns", name, "cid-"+name, ip))
	}
	calls = 0
	c.processPending()
	assert.Equal(t, 1, calls, "processPending")
	assert.Len(t, m.adds, 20)
	calls = 0
	c.reconcile()
	assert.Equal(t, 1, calls, "reconcile")
}

// cleanupUntilGone keeps deleting while it can't check for the table: the
// delete is idempotent and may work while the listing doesn't.
func TestStartKeepsCleaningUpWhileTheTableCheckKeepsFailing(t *testing.T) {
	m, e := newFakeManager(), newEnv()
	m.exists = true
	m.existsErr = errors.New("netlink: interrupted") // never recovers
	m.cleanupFailures = 2
	cfg := e.config(m)
	cfg.RetryInterval = 5 * time.Millisecond
	c := NewController(cfg)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	require.Error(t, c.Start(ctx))
	assert.Eventually(t, func() bool { return !m.tableExists() }, 2*time.Second, 5*time.Millisecond)
}

// The owner is checked again right before programming. DelNetwork releases the
// IP before its DEL event is queued, so a pod lookup can finish in between.
func TestProgrammingRechecksTheIPOwner(t *testing.T) {
	m, e := newFakeManager(), newEnv()
	cfg := e.config(m)
	entered, release := make(chan struct{}), make(chan struct{})
	inner := cfg.GetPod
	cfg.GetPod = func(name, ns string) (*corev1.Pod, error) {
		entered <- struct{}{}
		<-release
		return inner(name, ns)
	}
	c := NewController(cfg)
	require.NoError(t, c.init())
	e.addPod("ns", "a", enabled)
	e.assign("10.0.0.1", "cid-a", "eniA")
	c.PodAdded(ref("ns", "a", "cid-a", "10.0.0.1"))
	done := make(chan struct{})
	go func() { c.processPending(); close(done) }()
	<-entered
	e.release("10.0.0.1") // released; no DEL event yet, and the veth still exists
	close(release)
	<-done
	assert.Empty(t, m.adds, "programmed a released IP")
	assert.False(t, m.tableExists(), "created the table for a pod that isn't offloaded")
	assert.Equal(t, 0, c.PendingCount(), "the sandbox is gone")
}

// A delayed ADD for a sandbox that no longer owns the IP (its AddNetwork
// stalled past its DEL and the IP's reuse) must not evict the IP's current
// owner, or replace the owner's pending entry.
func TestLateAddDoesNotDisplaceTheCurrentOwner(t *testing.T) {
	c, m, e := newTestController(t)
	e.addPod("ns", "new", enabled)
	e.assign("10.0.0.1", "cid-new", "eniN")
	c.PodAdded(ref("ns", "new", "cid-new", "10.0.0.1"))
	c.processPending()
	require.True(t, m.has("10.0.0.1"))
	c.PodAdded(ref("ns", "old", "cid-old", "10.0.0.1"))
	c.processPending()
	assert.True(t, m.has("10.0.0.1"), "evicted the current owner")
	assert.True(t, c.Offloaded(net.ParseIP("10.0.0.1")))

	e.addPod("ns", "b", enabled)
	e.assign("10.0.0.2", "cid-b", "") // no veth yet: stays pending
	c.PodAdded(ref("ns", "b", "cid-b", "10.0.0.2"))
	c.processPending()
	c.PodAdded(ref("ns", "old2", "cid-old2", "10.0.0.2"))
	c.processPending()
	e.assign("10.0.0.2", "cid-b", "eniB")
	c.processPending()
	assert.True(t, c.Offloaded(net.ParseIP("10.0.0.2")), "the late ADD replaced the owner's pending entry")
}

// Reconcile checks the owner again before restoring a lost entry, so an IP
// released after the cycle's index was taken isn't re-added.
func TestReconcileRechecksTheOwnerBeforeRestoring(t *testing.T) {
	m, e := newFakeManager(), newEnv()
	cfg := e.config(m)
	releaseAfterIndex := ""
	inner := cfg.Assignments
	cfg.Assignments = func() map[string]string {
		out := inner()
		if releaseAfterIndex != "" {
			e.release(releaseAfterIndex)
		}
		return out
	}
	c := NewController(cfg)
	require.NoError(t, c.init())
	programOne(t, c, e, "10.0.0.1")
	m.mu.Lock()
	delete(m.pods, "10.0.0.1") // lost from the kernel's set
	m.mu.Unlock()
	releaseAfterIndex = "10.0.0.1"
	adds := len(m.adds)
	c.reconcile()
	assert.Len(t, m.adds, adds, "restored a released IP")
	assert.False(t, c.Offloaded(net.ParseIP("10.0.0.1")))
}

// The same for adoption after a restart.
func TestAdoptionRechecksTheOwner(t *testing.T) {
	m, e := newFakeManager(), newEnv()
	m.exists = true
	m.devices["ens5"], m.ifaces["ens5"] = true, true
	m.seedPod("10.0.0.1", "eniA", "cid-a")
	e.assign("10.0.0.1", "cid-a", "eniA")
	cfg := e.config(m)
	inner := cfg.Assignments
	cfg.Assignments = func() map[string]string { out := inner(); e.release("10.0.0.1"); return out }
	c := NewController(cfg)
	require.NoError(t, c.init())
	assert.False(t, c.Offloaded(net.ParseIP("10.0.0.1")), "adopted a released IP")
	assert.False(t, m.has("10.0.0.1"))
}

// Adoption doesn't depend on the order of the kernel's entries: a stale entry
// listed before an adopted one with the same veth name must not take that veth
// out of the gate.
func TestAdoptionKeepsAVethSharedWithAStaleEntry(t *testing.T) {
	m, e := newFakeManager(), newEnv()
	m.exists = true
	m.devices["ens5"], m.ifaces["ens5"] = true, true
	m.devices["eniV"], m.ifaces["eniV"] = true, true
	m.seedPod("10.0.0.1", "eniV", "cid-old") // stale; listed first
	m.seedPod("10.0.0.2", "eniV", "cid-new") // the pod's newer sandbox, still assigned
	e.assign("10.0.0.2", "cid-new", "eniV")
	c := NewController(e.config(m))
	require.NoError(t, c.init())
	assert.True(t, c.Offloaded(net.ParseIP("10.0.0.2")))
	assert.False(t, m.has("10.0.0.1"))
	assert.True(t, m.hasIface("eniV"), "the adopted pod's veth left the gate")
}

// A table creation that committed but returned an error must not leave a
// table with no offloaded pod.
func TestFailedTableCreationLeavesNoTable(t *testing.T) {
	c, m, e := newTestController(t)
	m.setupCommitsThenFails = 1
	e.addPod("ns", "a", enabled)
	e.assign("10.0.0.1", "cid-a", "eniA")
	c.PodAdded(ref("ns", "a", "cid-a", "10.0.0.1"))
	c.processPending()
	assert.False(t, c.Offloaded(net.ParseIP("10.0.0.1")))
	assert.False(t, m.tableExists(), "table left with no offloaded pod")
	e.advance(2 * time.Second) // past the backoff
	c.processPending()
	assert.True(t, c.Offloaded(net.ParseIP("10.0.0.1")))
}

// A table delete that committed but returned an error is not followed by
// re-creating the table.
func TestTableDeleteThatFailsAfterCommittingIsNotUndone(t *testing.T) {
	c, m, e := newTestController(t)
	programOne(t, c, e, "10.0.0.1")
	m.cleanupDeletesThenFails = 1
	e.unassign("10.0.0.1")
	c.PodDeleted(net.ParseIP("10.0.0.1"), "cid-10.0.0.1")
	c.processPending()
	require.False(t, m.tableExists())
	setups := m.setupCalls
	c.reconcile()
	c.reconcile()
	assert.Equal(t, setups, m.setupCalls, "re-created the table")
	assert.False(t, m.tableExists())
}

// Owner may scan the datastore, so it's called only where it matters: for an
// ADD that conflicts with another container's entry for the IP, and once per
// pod about to be programmed. Pods that didn't opt in cost no lookups.
func TestOwnerLookupsAreTargeted(t *testing.T) {
	m, e := newFakeManager(), newEnv()
	cfg := e.config(m)
	lookups := 0
	inner := cfg.Owner
	cfg.Owner = func(ip net.IP) (string, bool) { lookups++; return inner(ip) }
	c := NewController(cfg)
	require.NoError(t, c.init())
	for i := 0; i < 20; i++ {
		ip, name := fmt.Sprintf("10.0.3.%d", i+1), fmt.Sprintf("plain%d", i)
		e.addPod("ns", name, nil)
		e.assign(ip, "cid-"+name, "veth-"+name)
		c.PodAdded(ref("ns", name, "cid-"+name, ip))
	}
	c.processPending()
	assert.Equal(t, 0, lookups, "pods that didn't opt in")
	for i := 0; i < 5; i++ {
		ip, name := fmt.Sprintf("10.0.4.%d", i+1), fmt.Sprintf("opt%d", i)
		e.addPod("ns", name, enabled)
		e.assign(ip, "cid-"+name, "veth-"+name)
		c.PodAdded(ref("ns", name, "cid-"+name, ip))
	}
	lookups = 0
	c.processPending()
	assert.Len(t, m.adds, 5)
	assert.Equal(t, 5, lookups, "one per programmed pod")
}
