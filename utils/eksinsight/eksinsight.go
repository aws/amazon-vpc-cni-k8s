// Copyright Amazon.com Inc. or its affiliates. All Rights Reserved.
//
// Licensed under the Apache License, Version 2.0 (the "License"). You may
// not use this file except in compliance with the License. A copy of the
// License is located at
//
//      http://aws.amazon.com/apache2.0/
//
// or in the "license" file accompanying this file. This file is distributed
// on an "AS IS" BASIS, WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either
// express or implied. See the License for the specific language governing
// permissions and limitations under the License.

// Package eksinsight publishes the problems ipamd detects as the eks_insight gauge on ipamd's
// metrics endpoint. A subnet that cannot supply a pod address is reported as a failure, and one
// EC2 refused while pods were still being served as a warning:
//
//	eks_insight{type="PodIPAllocationFailed",reason="InsufficientSubnetAddressCapacity",resource_subnet_id="subnet-0abc..."} 1
//	eks_insight{type="PodIPAllocationAtRisk",reason="SubnetAddressRequestRefused",resource_subnet_id="subnet-0abc..."} 1
//
// A series is present while the problem is active and absent once it clears. One subnet is
// reported under one type at a time: while its pods are failing it is the failure, and its
// warning is held back.
package eksinsight

import (
	"regexp"
	"sort"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

// MetricName is the exported metric name and is part of this package's public contract.
const MetricName = "eks_insight"

const (
	labelType     = "type"
	labelReason   = "reason"
	labelSubnetID = "resource_subnet_id"
)

// The type and reason label values. All are part of the public contract, so renaming any of
// them is a breaking change.
const (
	TypePodIPAllocationFailed = "PodIPAllocationFailed"
	// ReasonInsufficientSubnetAddressCapacity covers both EC2 refusals: no free addresses in
	// non-PD mode, and no allocatable prefix in PD mode. A subnet can have free addresses and
	// still have no free prefix, so the reason does not claim the subnet is empty.
	ReasonInsufficientSubnetAddressCapacity = "InsufficientSubnetAddressCapacity"

	// TypePodIPAllocationAtRisk means EC2 refused a subnet this node draws pod addresses from
	// while pods were still being served, so nothing has broken yet.
	//
	// Under subnet discovery that includes a subnet the node holds no ENI in: ipamd tried it,
	// was refused, and grew somewhere else instead. It is still a subnet the node draws from,
	// and the cluster is still a subnet short of headroom.
	TypePodIPAllocationAtRisk = "PodIPAllocationAtRisk"
	// ReasonSubnetAddressRequestRefused names what EC2 did, not how full the subnet is. The
	// node learns only that a request was refused: under prefix delegation a subnet with
	// hundreds of free addresses refuses one when no aligned /28 is left.
	ReasonSubnetAddressRequestRefused = "SubnetAddressRequestRefused"
)

const (
	// holdDownMultiple is applied to IP_COOLDOWN_PERIOD to get the hold-down.
	holdDownMultiple = 2

	// minHoldDown and maxHoldDown clamp the hold-down. IP_COOLDOWN_PERIOD=0 is legal, so a
	// floor is needed, and the ceiling keeps a real problem from going unreported for long.
	minHoldDown = 60 * time.Second
	maxHoldDown = 5 * time.Minute

	// DefaultMaxSubnets caps how many subnets one node reports, to bound the number of
	// series this metric can add to the endpoint.
	DefaultMaxSubnets = 20
)

const (
	// WarningHoldDown is how long refusals must span before a subnet is reported. Two refusals
	// clear it, so a single refusal never publishes.
	WarningHoldDown = 60 * time.Second

	// warningMargin is how much longer than the caller's longest gap between asks a subnet stays
	// reported, so a refusal arriving at the end of that gap extends the run rather than
	// starting a new one.
	warningMargin = 25 * time.Second

	// invalidWindow is how long a rejected label value stays counted in the dropped gauge. One
	// map holds the values both kinds rejected, so this window belongs to neither kind.
	invalidWindow = 150 * time.Second
)

const (
	dropReasonCap           = "cap"
	dropReasonInvalidSubnet = "invalid_subnet"

	// droppedMetricName reports what this registry is not publishing, by reason.
	droppedMetricName = "awscni_eks_insight_dropped"
)

var (
	// subnetIDPattern guards the one label value that is not a constant.
	subnetIDPattern = regexp.MustCompile(`^subnet-[0-9a-f]{8,17}$`)

	insightDesc = prometheus.NewDesc(
		MetricName,
		"Active problem reported by this component. Present while active.",
		[]string{labelType, labelReason, labelSubnetID},
		nil,
	)

	droppedDesc = prometheus.NewDesc(
		droppedMetricName,
		"The number of eks_insight observations currently dropped, by reason",
		[]string{labelReason},
		nil,
	)
)

// subnetState is when a subnet's problem was first and most recently seen.
type subnetState struct {
	firstSeen time.Time
	lastSeen  time.Time
}

// Registry holds the subnets to report and renders them as the gauge: those that cannot supply
// a pod address, and those EC2 refused while pods were still being served. It is safe for
// concurrent use: CNI ADD handlers and the metrics endpoint touch it from different goroutines.
//
// The two kinds live in separate maps. A subnet can be in both at once, so one map keyed by
// subnet alone would let each kind overwrite the other's timestamps.
type Registry struct {
	mu         sync.Mutex
	maxSubnets int
	now        func() time.Time

	// How long pods must keep failing on a subnet before it is reported, and how long it stays
	// reported after the last failure.
	errorHoldDown time.Duration
	errorWindow   time.Duration
	// One entry per subnet that cannot supply a pod address.
	errorSubnets map[string]subnetState

	// How long a subnet stays reported after the last refusal, from the caller's longest gap
	// between asks.
	warningWindow time.Duration
	// One entry per subnet EC2 refused while pods were still being served.
	warningSubnets map[string]subnetState

	// Label values that failed validation, counted in the dropped gauge.
	invalid map[string]time.Time
}

// NewRegistry returns a Registry capped at maxSubnets, reading the clock through now. A nil
// now means time.Now.
// refusalGap is the longest the caller leaves between asks on a refused subnet; a warning lasts
// that plus a margin, so consecutive refusals share one run.
func NewRegistry(maxSubnets int, refusalGap time.Duration, now func() time.Time) *Registry {
	if now == nil {
		now = time.Now
	}
	// snapshot truncates slices to this, so a negative value would panic there and the
	// recovered panic takes the whole metrics endpoint down with it.
	if maxSubnets < 0 {
		maxSubnets = 0
	}
	return &Registry{
		maxSubnets:     maxSubnets,
		warningWindow:  refusalGap + warningMargin,
		now:            now,
		errorSubnets:   map[string]subnetState{},
		warningSubnets: map[string]subnetState{},
		invalid:        map[string]time.Time{},
	}
}

// HoldDownFor converts an IP cooldown period into the hold-down this package applies.
func HoldDownFor(ipCooldownPeriod time.Duration) time.Duration {
	holdDown := holdDownMultiple * ipCooldownPeriod
	if holdDown < minHoldDown {
		return minHoldDown
	}
	if holdDown > maxHoldDown {
		return maxHoldDown
	}
	return holdDown
}

// stillFailingWindow is how long a subnet stays current after it was last reported. Half the
// hold-down, so always at least 30s, which spans more than two kubelet sandbox retries.
func stillFailingWindow(holdDown time.Duration) time.Duration {
	return holdDown / 2
}

// Record notes that the given subnets cannot supply a pod address. A subnet already recorded
// has its last-seen time refreshed, and one absent from this call is left to expire on its
// own. holdDown comes from IP_COOLDOWN_PERIOD via HoldDownFor.
func (r *Registry) Record(subnets []string, holdDown time.Duration) {
	if r == nil {
		return
	}
	kept, invalid := validate(subnets)

	r.mu.Lock()
	defer r.mu.Unlock()

	r.errorHoldDown = holdDown
	r.errorWindow = stillFailingWindow(holdDown)
	r.note(r.errorSubnets, kept, invalid, r.errorWindow)
}

// RecordCapacityLow notes that EC2 refused these subnets while pods were still being served.
// A subnet already recorded has its last-seen time refreshed.
//
// A subnet stops being reported when it stops refusing and that span lapses. There is no way to
// end it sooner: a met ask only shows the subnet had as much as was asked for, never that it has
// room to spare, so one cannot be taken as proof the shortage is over.
func (r *Registry) RecordCapacityLow(subnets []string) {
	if r == nil || len(subnets) == 0 {
		return
	}
	kept, invalid := validate(subnets)

	r.mu.Lock()
	defer r.mu.Unlock()

	r.note(r.warningSubnets, kept, invalid, r.warningWindow)
}

// RecordCapacityLowIf is RecordCapacityLow for one subnet. Does nothing unless err is EC2
// reporting a shortage, so callers need not classify the error.
func (r *Registry) RecordCapacityLowIf(err error, subnetID string) {
	if r == nil || subnetID == "" || !isAddressShortage(err) {
		return
	}
	r.RecordCapacityLow([]string{subnetID})
}

// note records kept into states and invalid into r.invalid, refreshing last-seen times.
// Callers hold the lock.
func (r *Registry) note(states map[string]subnetState, kept, invalid []string, window time.Duration) {
	now := r.now()

	for _, subnet := range kept {
		state, known := states[subnet]
		// A gap longer than the window means the earlier run ended, so the clock restarts.
		if !known || now.Sub(state.lastSeen) > window {
			state.firstSeen = now
		}
		state.lastSeen = now
		states[subnet] = state
	}

	for _, subnet := range invalid {
		r.invalid[subnet] = now
	}
}

// Reset drops all recorded state. For tests.
func (r *Registry) Reset() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.errorSubnets = map[string]subnetState{}
	r.warningSubnets = map[string]subnetState{}
	r.invalid = map[string]time.Time{}
}

// Describe implements prometheus.Collector.
func (r *Registry) Describe(ch chan<- *prometheus.Desc) {
	ch <- insightDesc
	ch <- droppedDesc
}

// Collect implements prometheus.Collector.
func (r *Registry) Collect(ch chan<- prometheus.Metric) {
	for _, metric := range r.snapshot() {
		ch <- metric
	}
}

// snapshot forgets expired subnets and returns the metrics a scrape should see. Built under the
// lock so Collect never holds the lock while sending on a channel it does not own.
//
// A subnet publishable as a failure is not also published as a warning: pods already being
// refused addresses is the stronger statement about that subnet, so only it is reported. The
// warning is withheld only once the failure is publishable, which leaves a subnet still inside
// its failure hold-down reported as a warning rather than not at all.
func (r *Registry) snapshot() []prometheus.Metric {
	r.mu.Lock()
	defer r.mu.Unlock()

	now := r.now()
	publishable := r.publishableLocked(r.errorSubnets, r.errorHoldDown, r.errorWindow, now)
	warnings := r.publishableLocked(r.warningSubnets, WarningHoldDown, r.warningWindow, now)

	failing := make(map[string]struct{}, len(publishable))
	for _, subnet := range publishable {
		failing[subnet] = struct{}{}
	}
	kept := warnings[:0]
	for _, subnet := range warnings {
		if _, isFailing := failing[subnet]; !isFailing {
			kept = append(kept, subnet)
		}
	}
	warnings = kept

	for value, at := range r.invalid {
		if now.Sub(at) > invalidWindow {
			delete(r.invalid, value)
		}
	}

	// Failures take the cap first: a subnet failing pods matters more than one that has only
	// refused ipamd.
	withheld := 0
	if len(publishable) > r.maxSubnets {
		withheld = len(publishable) - r.maxSubnets
		publishable = publishable[:r.maxSubnets]
	}
	room := r.maxSubnets - len(publishable)
	if len(warnings) > room {
		withheld += len(warnings) - room
		warnings = warnings[:room]
	}

	drops := []prometheus.Metric{
		prometheus.MustNewConstMetric(droppedDesc, prometheus.GaugeValue,
			float64(len(r.invalid)), dropReasonInvalidSubnet),
		prometheus.MustNewConstMetric(droppedDesc, prometheus.GaugeValue,
			float64(withheld), dropReasonCap),
	}

	metrics := make([]prometheus.Metric, 0, len(publishable)+len(warnings)+len(drops))
	for _, subnet := range publishable {
		metrics = append(metrics, prometheus.MustNewConstMetric(
			insightDesc, prometheus.GaugeValue, 1,
			TypePodIPAllocationFailed, ReasonInsufficientSubnetAddressCapacity, subnet,
		))
	}
	for _, subnet := range warnings {
		metrics = append(metrics, prometheus.MustNewConstMetric(
			insightDesc, prometheus.GaugeValue, 1,
			TypePodIPAllocationAtRisk, ReasonSubnetAddressRequestRefused, subnet,
		))
	}
	return append(metrics, drops...)
}

// publishableLocked drops states quiet for longer than window and returns those whose problem
// has spanned holdDown. Sorted, so successive scrapes agree and the cap keeps the same subset.
// Callers hold the lock.
func (r *Registry) publishableLocked(states map[string]subnetState, holdDown, window time.Duration, now time.Time) []string {
	publishable := make([]string, 0, len(states))
	for subnet, state := range states {
		if now.Sub(state.lastSeen) > window {
			delete(states, subnet)
			continue
		}
		// Span is lastSeen - firstSeen, so a single observation never clears the hold-down.
		if state.lastSeen.Sub(state.firstSeen) >= holdDown {
			publishable = append(publishable, subnet)
		}
	}
	sort.Strings(publishable)
	return publishable
}

// validate splits subnets into those that may become a label and those that may not.
// MustNewConstMetric panics on a label value that is not valid UTF-8, and that panic is
// recovered into a gather error that serves the whole endpoint a 500.
// Duplicates need no handling: both callers key a map by the value.
func validate(subnets []string) (kept, invalid []string) {
	for _, subnet := range subnets {
		if subnetIDPattern.MatchString(subnet) {
			kept = append(kept, subnet)
		} else {
			invalid = append(invalid, subnet)
		}
	}
	return kept, invalid
}
