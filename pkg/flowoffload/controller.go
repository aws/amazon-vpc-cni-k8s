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
	"sync"
	"time"

	"github.com/aws/amazon-vpc-cni-k8s/pkg/utils/logger"
	corev1 "k8s.io/api/core/v1"
)

var log = logger.Get()

// podENIAnnotation marks Security Groups for Pods (branch ENI) pods, which use
// a VLAN datapath that flow offload does not cover.
const podENIAnnotation = "vpc.amazonaws.com/pod-eni"

// ErrNotReady is returned by a HostVethFunc when the pod's host veth or route
// does not exist yet.
var ErrNotReady = errors.New("flowoffload: pod network not ready")

// PodRef identifies one pod IP assignment.
type PodRef struct {
	Namespace string
	Name      string
	// UID is the pod's UID from the CNI ADD. The annotation is read from the
	// pod object only if it has this UID, so a delayed ADD for an old sandbox
	// can't use a same-name replacement pod's annotation.
	UID         string
	ContainerID string
	IP          net.IP
}

// manager is the part of *Manager that Controller uses (fakeable in tests).
type manager interface {
	Exists() (bool, error)
	Setup(devices []string) error
	AddDevices(devices []string) error
	AddPod(ip net.IP, hostVeth, containerID string) error
	RemovePod(ip net.IP, hostVeth string) error
	Pods() ([]PodEntry, error)
	PruneInterfaces(keep []string) error
	Interfaces() ([]string, error)
	Devices() ([]string, error)
	Healthy() (bool, error)
	Cleanup() error
}

// Config wires a Controller to ipamd.
type Config struct {
	Manager manager
	// GetPod reads a pod from ipamd's node-scoped pod cache.
	GetPod func(name, namespace string) (*corev1.Pod, error)
	// HostVeth returns the host-side veth that routes to a pod IP, or ErrNotReady.
	HostVeth func(ip net.IP) (string, error)
	// Assignments returns the container ID each assigned pod IP belongs to
	// (keyed by IP string). The controller takes one index per cycle.
	Assignments func() map[string]string
	// Owner returns the container ID a pod IP is assigned to right now. It is
	// checked immediately before an entry is programmed, adopted or restored,
	// so a decision made from the cycle's index, or after a slow pod lookup,
	// can't act on an IP that has since been released or reassigned; and for
	// an ADD that conflicts with another container's entry. It may scan the
	// datastore, so it's never called per pod per cycle.
	Owner func(ip net.IP) (containerID string, ok bool)
	// ENIDevices returns the link names of the node's attached ENIs.
	ENIDevices func() ([]string, error)

	// RetryInterval is how often pending pods are retried (default 250ms).
	RetryInterval time.Duration
	// PendingTimeout is how long a pod may stay pending before it is left on
	// the normal datapath (default 2m).
	PendingTimeout time.Duration
	// ReconcileInterval is how often kernel state is reconciled (default 30s).
	ReconcileInterval time.Duration
	// Now is the clock (default time.Now).
	Now func() time.Time
}

type pendingPod struct {
	ref      PodRef
	deadline time.Time
}

type programmedPod struct {
	containerID string
	veth        string // "" if unknown (adopted entry whose veth is gone)
}

// event is a CNI ADD (add != nil) or DEL reported by ipamd.
type event struct {
	add *PodRef
	del net.IP
	cid string
}

// Controller decides which pods are offloaded and keeps the kernel state in
// sync with ipamd's IP assignments. The table is created for the first
// offloaded pod on the node and deleted with the last one.
//
// PodAdded and PodDeleted run on the CNI ADD/DEL path. They only queue an
// event, so pod network setup never waits on nftables, netlink, IMDS or the
// API server, and never fails because of flow offload. A background loop
// applies the events in order and does all kernel work.
type Controller struct {
	cfg Config

	qmu   sync.Mutex // guards queue only
	queue []event

	mu         sync.Mutex               // guards the fields below; held while programming the kernel
	pending    map[string]pendingPod    // pod IP -> pending assignment
	programmed map[string]programmedPod // pod IP -> owner
	// tableActive is true while the nftables table exists. It exists only
	// while at least one pod on the node is offloaded, so a node where no pod
	// opted in runs the stock datapath with no extra hooks.
	tableActive bool
	devices     []string // last known ENI link names
	// After a failed table creation (e.g. a kernel without nf_flow_table),
	// creation is retried no sooner than activateAfter, with exponential backoff.
	activateFailures int
	activateAfter    time.Time

	kick   chan struct{}
	resync chan struct{}
}

// NewController returns a Controller; call Start to run it.
func NewController(cfg Config) *Controller {
	if cfg.RetryInterval <= 0 {
		cfg.RetryInterval = 250 * time.Millisecond
	}
	if cfg.PendingTimeout <= 0 {
		cfg.PendingTimeout = 2 * time.Minute
	}
	if cfg.ReconcileInterval <= 0 {
		cfg.ReconcileInterval = 30 * time.Second
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Owner == nil && cfg.Assignments != nil {
		assignments := cfg.Assignments
		cfg.Owner = func(ip net.IP) (string, bool) {
			cid, ok := assignments()[ip.String()]
			return cid, ok
		}
	}
	return &Controller{
		cfg:        cfg,
		pending:    map[string]pendingPod{},
		programmed: map[string]programmedPod{},
		kick:       make(chan struct{}, 1),
		resync:     make(chan struct{}, 1),
	}
}

// Start takes over a table left by a previous ipamd, if there is one, and
// starts the background loop. An error means flow offload can't run on this
// node; the caller should run without it.
func (c *Controller) Start(ctx context.Context) error {
	if err := c.init(); err != nil {
		// init tried once to delete a table it couldn't take over. Keep trying
		// until the table is verified gone, or it would keep offloading flows
		// that nothing manages.
		go c.cleanupUntilGone(ctx)
		return err
	}
	go c.run(ctx)
	log.Infof("flowoffload: enabled; pods opt in with %s=enabled", AnnotationKey)
	return nil
}

// init is Start without the background loop.
//
// With no table, it does nothing: the table (and the capability check that
// creating it amounts to) waits for the first opted-in pod. With a table, it
// converges the layout and adopts the entries whose sandbox still owns the IP;
// if it can't, it deletes the table, so that no pod stays offloaded without a
// controller tracking it.
func (c *Controller) init() error {
	exists, err := c.cfg.Manager.Exists()
	if err != nil {
		// A table may be left by a previous ipamd; don't leave it unmanaged.
		if cerr := c.cfg.Manager.Cleanup(); cerr != nil {
			log.Errorf("flowoffload: cannot remove a table possibly left by a previous ipamd (nft delete table inet %s): %v", TableName, cerr)
		}
		return err
	}
	if !exists {
		return nil
	}
	devices, err := c.cfg.ENIDevices()
	if err != nil {
		log.Warnf("flowoffload: listing ENI devices: %v", err)
	}
	if err := c.cfg.Manager.Setup(devices); err != nil {
		if cerr := c.cfg.Manager.Cleanup(); cerr != nil {
			log.Errorf("flowoffload: cannot remove the table left by a previous ipamd; its pods stay offloaded until it is deleted (nft delete table inet %s): %v", TableName, cerr)
		}
		return err
	}
	c.mu.Lock()
	c.tableActive, c.devices = true, devices
	c.mu.Unlock()
	c.reconcile()
	return nil
}

// cleanupUntilGone deletes the table, retrying with backoff (RetryInterval
// doubling to activateBackoffMax) until Exists confirms it's gone. While Exists
// fails it keeps deleting (deleting a missing table is a no-op), since the
// delete may work while the listing doesn't.
func (c *Controller) cleanupUntilGone(ctx context.Context) {
	wait := c.cfg.RetryInterval
	for {
		exists, err := c.cfg.Manager.Exists()
		if err == nil && !exists {
			log.Infof("flowoffload: no table left on this node")
			return
		}
		if err != nil {
			log.Warnf("flowoffload: checking for a table to remove, deleting it anyway: %v", err)
		}
		if err := c.cfg.Manager.Cleanup(); err != nil {
			log.Warnf("flowoffload: deleting a table this ipamd can't manage, will retry: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		wait = min(2*wait, activateBackoffMax)
	}
}

func (c *Controller) run(ctx context.Context) {
	retry := time.NewTicker(c.cfg.RetryInterval)
	defer retry.Stop()
	resync := time.NewTicker(c.cfg.ReconcileInterval)
	defer resync.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-c.kick:
			c.processPending()
		case <-retry.C:
			if c.PendingCount() > 0 {
				c.processPending()
			}
		case <-c.resync:
			c.reconcile()
		case <-resync.C:
			c.reconcile()
		}
	}
}

func signal(ch chan struct{}) {
	select {
	case ch <- struct{}{}:
	default:
	}
}

// PodAdded records a new pod IP assignment. It only queues the event.
func (c *Controller) PodAdded(ref PodRef) {
	if ref.IP.To4() == nil {
		return // IPv4 only
	}
	c.enqueue(event{add: &ref})
}

// PodDeleted records that a pod IP was released. It only queues the event;
// the background loop removes the entry, and only if it is owned by
// containerID, so a stale or repeated DEL cannot affect a newer pod.
func (c *Controller) PodDeleted(ip net.IP, containerID string) {
	if ip.To4() == nil {
		return
	}
	c.enqueue(event{del: ip, cid: containerID})
}

func (c *Controller) enqueue(e event) {
	c.qmu.Lock()
	c.queue = append(c.queue, e)
	c.qmu.Unlock()
	signal(c.kick)
}

// applyEventsLocked applies the queued events in arrival order. c.mu must be held.
func (c *Controller) applyEventsLocked() {
	c.qmu.Lock()
	events := c.queue
	c.queue = nil
	c.qmu.Unlock()
	for _, e := range events {
		if e.add != nil {
			key := e.add.IP.String()
			pend, hasPending := c.pending[key]
			prog, hasProgrammed := c.programmed[key]
			conflict := (hasPending && pend.ref.ContainerID != e.add.ContainerID) ||
				(hasProgrammed && prog.containerID != e.add.ContainerID)
			if conflict && !c.owns(e.add.IP, e.add.ContainerID) {
				// A late ADD: the sandbox released the IP before its event was
				// applied, and the IP has a new owner. Leave the owner's entries
				// alone. (Without a conflict there's nothing to protect, and the
				// cycle's index drops a stale ADD before any pod lookup.)
				continue
			}
			if p, ok := c.programmed[key]; ok && p.containerID != e.add.ContainerID {
				// The IP has a new owner, so this entry's DEL was lost or its
				// removal failed. Remove it now rather than at the next
				// reconcile: its veth name may now be a pod's that didn't opt in.
				c.removeLocked(e.add.IP, p.containerID)
			}
			c.pending[key] = pendingPod{ref: *e.add, deadline: c.cfg.Now().Add(c.cfg.PendingTimeout)}
			continue
		}
		c.removeLocked(e.del, e.cid)
	}
}

// owns reports whether containerID owns ip right now (see Config.Owner).
func (c *Controller) owns(ip net.IP, containerID string) bool {
	cid, ok := c.cfg.Owner(ip)
	return ok && cid == containerID
}

// removeLocked handles a DEL. A failed removal is retried by reconcile, which
// sees that the IP is no longer assigned to containerID. c.mu must be held.
func (c *Controller) removeLocked(ip net.IP, containerID string) {
	key := ip.String()
	if p, ok := c.pending[key]; ok && p.ref.ContainerID == containerID {
		delete(c.pending, key)
	}
	p, ok := c.programmed[key]
	if !ok || p.containerID != containerID {
		return
	}
	if err := c.cfg.Manager.RemovePod(ip, c.releasableVethLocked(key, p.veth)); err != nil {
		log.Warnf("flowoffload: removing %s (container %s), will retry: %v", key, containerID, err)
		return
	}
	delete(c.programmed, key)
	log.Infof("flowoffload: removed %s (container %s)", key, containerID)
	if len(c.programmed) == 0 {
		c.deactivateLocked()
	}
}

const (
	activateBackoffMin = time.Second
	activateBackoffMax = 5 * time.Minute
)

// canActivateLocked reports whether the table exists or may be created now.
// c.mu must be held.
func (c *Controller) canActivateLocked() bool {
	return c.tableActive || !c.cfg.Now().Before(c.activateAfter)
}

// activateLocked creates the table if it does not exist. After a failure, the
// next attempt waits (1s, 2s, 4s, ... up to 5m), so a kernel that can't create
// the table costs a few attempts, not one every retry. c.mu must be held.
func (c *Controller) activateLocked() error {
	if c.tableActive {
		return nil
	}
	if !c.canActivateLocked() {
		return errors.New("flowoffload: table creation is backing off after a failure")
	}
	if err := c.cfg.Manager.Setup(c.devices); err != nil {
		// The kernel may have committed it anyway (the nftables library can fail
		// after sending the batch). Delete what it may have left; if that fails
		// too, mark the table active so that reconcile keeps deleting it.
		if cerr := c.cfg.Manager.Cleanup(); cerr != nil {
			log.Warnf("flowoffload: deleting the table after a failed setup, will retry: %v", cerr)
			c.tableActive = true
		}
		backoff := activateBackoffMax
		if c.activateFailures < 9 { // 1s << 9 > 5m
			backoff = min(activateBackoffMin<<c.activateFailures, activateBackoffMax)
		}
		c.activateFailures++
		c.activateAfter = c.cfg.Now().Add(backoff)
		return fmt.Errorf("%w (next attempt in %v)", err, backoff)
	}
	c.activateFailures = 0
	c.tableActive = true
	log.Infof("flowoffload: table created for the first offloaded pod on this node")
	return nil
}

// deactivateLocked deletes the table once no pod is offloaded. If the delete
// fails, the table stays marked active so that reconcile retries it. c.mu
// must be held.
func (c *Controller) deactivateLocked() {
	if err := c.cfg.Manager.Cleanup(); err != nil {
		// The kernel may have committed the delete anyway; if so, it's done.
		if exists, eerr := c.cfg.Manager.Exists(); eerr != nil || exists {
			log.Warnf("flowoffload: deleting table, will retry: %v", err)
			return
		}
	}
	if c.tableActive {
		log.Infof("flowoffload: table deleted, no offloaded pods left on this node")
	}
	c.tableActive = false
}

// releasableVethLocked returns veth if no other programmed entry uses it, else
// "". Veth names derive from the pod's namespace and name, so a replacement
// sandbox of the same pod reuses the name. c.mu must be held.
func (c *Controller) releasableVethLocked(key, veth string) string {
	if veth == "" {
		return ""
	}
	for k, p := range c.programmed {
		if k != key && p.veth == veth {
			return ""
		}
	}
	return veth
}

// SyncDevices asks the background loop to re-register ENI devices soon (e.g.
// after an ENI is attached).
func (c *Controller) SyncDevices() { signal(c.resync) }

type decision int

const (
	decideRetry decision = iota
	decideDrop
	decideProgram
)

// evaluate decides what to do with a pending pod, given this cycle's
// IP-to-owner index. It is called WITHOUT c.mu held because the pod lookup can
// be slow; nothing it returns is acted on until decideLocked re-checks the
// entry under the lock.
func (c *Controller) evaluate(p pendingPod, assigned map[string]string) (decision, string) {
	if cid, ok := assigned[p.ref.IP.String()]; !ok || cid != p.ref.ContainerID {
		return decideDrop, "" // sandbox already gone
	}
	pod, err := c.cfg.GetPod(p.ref.Name, p.ref.Namespace)
	if err != nil {
		return decideRetry, "" // not in the pod cache yet, or no API server
	}
	if string(pod.UID) != p.ref.UID {
		// Not this sandbox's pod object: a same-name replacement (the
		// sandbox's DEL or the pending timeout ends this), or a pod cache that
		// hasn't seen this pod yet (it catches up). Retry; never use its
		// annotation.
		return decideRetry, ""
	}
	if !Requested(pod.Annotations) {
		return decideDrop, ""
	}
	if _, branch := pod.Annotations[podENIAnnotation]; branch {
		log.Infof("flowoffload: %s/%s uses a branch ENI; not offloaded", p.ref.Namespace, p.ref.Name)
		return decideDrop, ""
	}
	veth, err := c.cfg.HostVeth(p.ref.IP)
	if err != nil {
		return decideRetry, "" // veth or route not created yet
	}
	return decideProgram, veth
}

// processPending applies queued ADD/DEL events, then tries to program every
// pending pod once. A pod is decided (programmed or dropped) as soon as
// possible; it stays pending only while its pod object, veth or route is not
// visible yet, or programming failed.
//
// Pod lookups run without c.mu, one at a time. After each, the events that
// arrived meanwhile are applied before acting on its result, so a DEL takes
// effect after at most one lookup (bounded by the API timeout) rather than
// after the whole batch, and a DEL that raced a lookup wins.
func (c *Controller) processPending() {
	c.mu.Lock()
	c.applyEventsLocked()
	now := c.cfg.Now()
	work := make([]pendingPod, 0, len(c.pending))
	for key, p := range c.pending {
		if now.After(p.deadline) {
			delete(c.pending, key)
			log.Warnf("flowoffload: gave up on %s/%s (%s); it stays on the normal datapath", p.ref.Namespace, p.ref.Name, key)
			continue
		}
		work = append(work, p)
	}
	c.mu.Unlock()
	if len(work) == 0 {
		return
	}
	// One IP-to-owner index for the cycle, for the cheap early drop. The owner
	// is checked again (Config.Owner) right before a pod is programmed.
	assigned := c.cfg.Assignments()
	for _, p := range work {
		d, veth := c.evaluate(p, assigned)
		c.mu.Lock()
		c.applyEventsLocked()
		c.decideLocked(p, d, veth)
		c.mu.Unlock()
	}
}

// decideLocked acts on one evaluation, unless the pending entry was deleted or
// replaced while it ran. c.mu must be held.
func (c *Controller) decideLocked(p pendingPod, d decision, veth string) {
	key := p.ref.IP.String()
	cur, ok := c.pending[key]
	if !ok || cur.ref.ContainerID != p.ref.ContainerID {
		return
	}
	switch d {
	case decideDrop:
		delete(c.pending, key)
	case decideProgram:
		if !c.owns(p.ref.IP, p.ref.ContainerID) {
			// Released while it was looked up: ipamd releases an IP before it
			// queues the DEL, so the event may not have arrived yet.
			delete(c.pending, key)
			return
		}
		if !c.canActivateLocked() {
			return // still pending; retried after the backoff
		}
		if !c.tableActive {
			// The table is about to be created: register the ENIs with it.
			if devices, err := c.cfg.ENIDevices(); err != nil {
				log.Warnf("flowoffload: listing ENI devices: %v", err)
			} else {
				c.devices = devices
			}
		}
		if err := c.activateLocked(); err != nil {
			log.Warnf("flowoffload: creating table for %s/%s, will retry: %v", p.ref.Namespace, p.ref.Name, err)
			return
		}
		if err := c.cfg.Manager.AddPod(p.ref.IP, veth, p.ref.ContainerID); err != nil {
			log.Warnf("flowoffload: programming %s/%s (%s via %s), will retry: %v", p.ref.Namespace, p.ref.Name, key, veth, err)
			return
		}
		delete(c.pending, key)
		c.programmed[key] = programmedPod{containerID: p.ref.ContainerID, veth: veth}
		log.Infof("flowoffload: enabled for %s/%s (%s via %s)", p.ref.Namespace, p.ref.Name, key, veth)
	}
}

// reconcile converges kernel state with ipamd's assignments: it registers ENI
// devices, adopts kernel entries whose sandbox still owns the IP (e.g. after
// an ipamd restart), removes the others and entries whose IP was released or
// whose veth is gone, repairs a drifted layout, re-adds programmed entries or
// veths that went missing, and deletes the table once nothing is offloaded.
//
// On a node with nothing offloaded it does nothing at all. The ENI listing
// (netlink) runs without c.mu.
func (c *Controller) reconcile() {
	c.mu.Lock()
	c.applyEventsLocked()
	idle := !c.tableActive && len(c.programmed) == 0
	c.mu.Unlock()
	if idle {
		return
	}
	devices, err := c.cfg.ENIDevices()
	if err != nil {
		log.Warnf("flowoffload: listing ENI devices: %v", err)
	}
	assigned := c.cfg.Assignments() // one IP-to-owner index for the cycle

	c.mu.Lock()
	defer c.mu.Unlock()
	c.applyEventsLocked()
	if devices != nil {
		c.devices = devices
	}
	if !c.tableActive {
		if len(c.programmed) == 0 {
			return
		}
		if err := c.activateLocked(); err != nil {
			log.Errorf("flowoffload: setup: %v", err)
			return
		}
	}

	live, err := c.cfg.Manager.Pods()
	var ifaces, ftDevs []string
	if err == nil {
		if ifaces, err = c.cfg.Manager.Interfaces(); err == nil {
			ftDevs, err = c.cfg.Manager.Devices()
		}
	}
	if err != nil && len(c.programmed) == 0 {
		// Nothing to keep or adopt: delete the table rather than re-create it.
		c.deactivateLocked()
		return
	}
	if err != nil {
		log.Warnf("flowoffload: reading state, re-running setup: %v", err)
		if err := c.cfg.Manager.Setup(c.devices); err != nil {
			log.Errorf("flowoffload: setup: %v", err)
			return
		}
		live, ifaces, ftDevs = nil, nil, nil
	} else if healthy, _ := c.cfg.Manager.Healthy(); !healthy {
		// A chain or rule went missing (e.g. flushed by another tool): Setup
		// repairs the layout and keeps the set elements and devices.
		log.Warnf("flowoffload: table layout drifted, re-running setup")
		if err := c.cfg.Manager.Setup(c.devices); err != nil {
			log.Errorf("flowoffload: setup: %v", err)
		}
	} else if len(devices) > 0 {
		if err := c.cfg.Manager.AddDevices(devices); err != nil {
			log.Warnf("flowoffload: registering ENI devices: %v", err)
		}
	}

	inKernel := make(map[string]bool, len(live))
	gated := make(map[string]bool, len(ifaces))
	for _, n := range ifaces {
		gated[n] = true
	}
	registered := make(map[string]bool, len(ftDevs))
	for _, n := range ftDevs {
		registered[n] = true
	}
	var stale []PodEntry
	for _, e := range live {
		key := e.IP.String()
		inKernel[key] = true
		if _, ok := c.programmed[key]; ok {
			continue
		}
		if _, ok := c.pending[key]; ok {
			continue // being programmed right now
		}
		if cid, ok := assigned[key]; ok && e.ContainerID != "" && cid == e.ContainerID && c.owns(e.IP, cid) {
			// Adopt: the sandbox it was programmed for (opted in when it was
			// created, e.g. before an ipamd restart) still owns the IP. Find its
			// veth so DEL can remove it later.
			veth, err := c.cfg.HostVeth(e.IP)
			if err != nil {
				veth = e.Veth // route gone: released below, with the recorded veth
			}
			c.programmed[key] = programmedPod{containerID: cid, veth: veth}
			continue
		}
		stale = append(stale, e)
	}
	// Released, or now owned by another sandbox, or written by a build that did
	// not record the owner: not ours to keep. Its recorded veth leaves the gate
	// with it (unless an adopted entry shares it, hence after adoption), so this
	// doesn't depend on pruning, which needs the ENI list.
	for _, e := range stale {
		key := e.IP.String()
		if err := c.cfg.Manager.RemovePod(e.IP, c.releasableVethLocked(key, e.Veth)); err != nil {
			log.Warnf("flowoffload: removing stale %s: %v", key, err)
		}
	}
	for key, p := range c.programmed {
		ip := net.ParseIP(key)
		if cur, ok := assigned[key]; !ok || cur != p.containerID {
			if err := c.cfg.Manager.RemovePod(ip, c.releasableVethLocked(key, p.veth)); err != nil {
				log.Warnf("flowoffload: removing released %s: %v", key, err)
				continue
			}
			delete(c.programmed, key)
			continue
		}
		if inKernel[key] && p.veth != "" && gated[p.veth] && registered[p.veth] {
			continue
		}
		// Lost from the pod set (e.g. table flushed), or its veth is unknown or
		// fell out of the interface gate or the flowtable.
		veth, err := c.cfg.HostVeth(ip)
		if errors.Is(err, ErrNotReady) {
			// The pod's route is gone, so its veth was deleted (perhaps re-created
			// under the same name by a replacement sandbox): this sandbox has no
			// network left to offload, and its veth name must leave the gate.
			if err := c.cfg.Manager.RemovePod(ip, c.releasableVethLocked(key, p.veth)); err != nil {
				log.Warnf("flowoffload: removing %s, whose veth is gone: %v", key, err)
				continue
			}
			delete(c.programmed, key)
			log.Infof("flowoffload: removed %s (container %s): its veth is gone", key, p.containerID)
			continue
		}
		if err != nil {
			continue
		}
		if !c.owns(ip, p.containerID) {
			// Released after the cycle's index was taken; its DEL is on the way.
			if err := c.cfg.Manager.RemovePod(ip, c.releasableVethLocked(key, p.veth)); err != nil {
				log.Warnf("flowoffload: removing released %s: %v", key, err)
				continue
			}
			delete(c.programmed, key)
			continue
		}
		if err := c.cfg.Manager.AddPod(ip, veth, p.containerID); err != nil {
			log.Warnf("flowoffload: restoring %s: %v", key, err)
			continue
		}
		c.programmed[key] = programmedPod{containerID: p.containerID, veth: veth}
	}
	if len(c.programmed) == 0 {
		c.deactivateLocked()
		return
	}
	// Keep only ENIs and the veths of programmed pods in the interface gate.
	// If this listing failed, the last known ENIs are used; with none known yet,
	// pruning would drop the ENIs, so it waits.
	keep := append([]string(nil), c.devices...)
	for _, p := range c.programmed {
		if p.veth != "" {
			keep = append(keep, p.veth)
		}
	}
	if len(c.devices) > 0 {
		if err := c.cfg.Manager.PruneInterfaces(keep); err != nil {
			log.Warnf("flowoffload: pruning interfaces: %v", err)
		}
	}
}

// Offloaded reports whether a pod IP is currently programmed.
func (c *Controller) Offloaded(ip net.IP) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	_, ok := c.programmed[ip.String()]
	return ok
}

// PendingCount returns the number of pods waiting to be programmed, including
// queued ADDs.
func (c *Controller) PendingCount() int {
	c.qmu.Lock()
	queued := 0
	for _, e := range c.queue {
		if e.add != nil {
			queued++
		}
	}
	c.qmu.Unlock()
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.pending) + queued
}
