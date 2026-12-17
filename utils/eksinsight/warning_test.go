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

package eksinsight

import (
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const subnetC = "subnet-0cccc2fe41543d2ec"

// testRefusalGap is the gap ipamd passes in: its retry cooldown plus one pool-manager tick.
const testRefusalGap = 125 * time.Second

// testWarningWindow is the window the registry derives from that gap.
const testWarningWindow = testRefusalGap + warningMargin

// warn notes that EC2 refused the given subnets while pods were still being served.
func warn(r *Registry, subnets ...string) {
	r.RecordCapacityLow(subnets)
}

// keepRefusing records a refusal every 10s for d.
func keepRefusing(r *Registry, clk *fakeClock, d time.Duration, subnets ...string) {
	for elapsed := time.Duration(0); elapsed <= d; elapsed += 10 * time.Second {
		warn(r, subnets...)
		clk.advance(10 * time.Second)
	}
}

// publishedAs returns the subnets a scrape would see under one insight type.
func publishedAs(t *testing.T, r *Registry, insightType string) []string {
	t.Helper()
	reg := prometheus.NewPedanticRegistry()
	require.NoError(t, reg.Register(r))
	families, err := reg.Gather()
	require.NoError(t, err)

	var subnets []string
	for _, family := range families {
		if family.GetName() != MetricName {
			continue
		}
		for _, metric := range family.GetMetric() {
			labels := map[string]string{}
			for _, label := range metric.GetLabel() {
				labels[label.GetName()] = label.GetValue()
			}
			if labels[labelType] == insightType {
				subnets = append(subnets, labels[labelSubnetID])
			}
		}
	}
	return subnets
}

func warnings(t *testing.T, r *Registry) []string {
	t.Helper()
	return publishedAs(t, r, TypePodIPAllocationAtRisk)
}

func failures(t *testing.T, r *Registry) []string {
	t.Helper()
	return publishedAs(t, r, TypePodIPAllocationFailed)
}

// ---------- the warning's own clock ----------

func TestAWarningClearsWhenTheRefusalsStop(t *testing.T) {
	r, clk := newTestRegistry()
	keepRefusing(r, clk, holdDown, subnetA)
	require.Equal(t, []string{subnetA}, warnings(t, r))

	clk.advance(testWarningWindow + time.Second)
	assert.Empty(t, warnings(t, r), "silence past the window clears the warning")
}

// Two refusals clear the hold-down; one never does, however long you wait.
func TestASingleRefusalNeverPublishesAWarning(t *testing.T) {
	r, clk := newTestRegistry()
	warn(r, subnetA)
	clk.advance(WarningHoldDown + time.Minute)
	assert.Empty(t, warnings(t, r), "the hold-down spans the refusals, not the wait")
}

func TestAWarningPublishesOnceTheRefusalsSpanTheHoldDown(t *testing.T) {
	r, clk := newTestRegistry()

	warn(r, subnetA)
	assert.Empty(t, warnings(t, r))

	keepRefusing(r, clk, WarningHoldDown, subnetA)
	assert.Equal(t, []string{subnetA}, warnings(t, r))
}

// A gap longer than the window ends the run, so the hold-down starts again from the next
// refusal.
func TestAGapRestartsTheWarningsClock(t *testing.T) {
	r, clk := newTestRegistry()
	start := clk.t

	warn(r, subnetA)
	for _, at := range []time.Duration{0, 10, 30} {
		clk.t = start.Add(testWarningWindow + (10+at)*time.Second)
		warn(r, subnetA)
	}
	assert.Empty(t, warnings(t, r), "30s of refusals since the gap, not 60")

	for _, at := range []time.Duration{40, 50, 60} {
		clk.t = start.Add(testWarningWindow + (10+at)*time.Second)
		warn(r, subnetA)
	}
	assert.Equal(t, []string{subnetA}, warnings(t, r))
}

func TestEachWarningSubnetExpiresOnItsOwn(t *testing.T) {
	r, clk := newTestRegistry()
	keepRefusing(r, clk, holdDown, subnetA, subnetB)
	require.ElementsMatch(t, []string{subnetA, subnetB}, warnings(t, r))

	// Only A keeps being refused.
	keepRefusing(r, clk, testWarningWindow+10*time.Second, subnetA)
	assert.Equal(t, []string{subnetA}, warnings(t, r), "B went quiet and aged out on its own")
}

// Each kind keeps its own hold-down, so recording one must not move the other's bar.
func TestTheTwoKindsDoNotShareAHoldDown(t *testing.T) {
	r, clk := newTestRegistry()

	keepRefusing(r, clk, WarningHoldDown, subnetA)
	r.Record([]string{subnetB}, 5*time.Minute)

	assert.Equal(t, []string{subnetA}, warnings(t, r))
	assert.Empty(t, failures(t, r), "the failure has not served its 5 minute hold-down")
}

// ipamd asks EC2 again only after its backoff, so refusals arrive two minutes apart at best. The
// second one has to clear the hold-down.
func TestRefusalsArrivingAtIpamdsBackoffCadencePublish(t *testing.T) {
	r, clk := newTestRegistry()
	start := clk.t

	warn(r, subnetA)
	assert.Empty(t, warnings(t, r))

	clk.t = start.Add(testRefusalGap)
	warn(r, subnetA)
	assert.Equal(t, []string{subnetA}, warnings(t, r), "two refusals a backoff apart span the hold-down")

	clk.t = start.Add(2 * testRefusalGap)
	warn(r, subnetA)
	assert.Equal(t, []string{subnetA}, warnings(t, r), "and stay published")
}

// Refusals arrive every 2 minutes at best, while a scrape can land several minutes after the
// last one. The warning must survive that gap or it flickers between scrapes.
func TestAWarningSurvivesAScrapeLongAfterTheLastRefusal(t *testing.T) {
	r, clk := newTestRegistry()
	start := clk.t

	warn(r, subnetA)
	clk.t = start.Add(testRefusalGap)
	warn(r, subnetA)
	require.Equal(t, []string{subnetA}, warnings(t, r))

	clk.t = start.Add(testRefusalGap + stillFailingWindow(WarningHoldDown) + time.Second)
	assert.Equal(t, []string{subnetA}, warnings(t, r),
		"a scrape past the failure's window must still see the warning")

	clk.t = start.Add(testRefusalGap + 90*time.Second)
	assert.Equal(t, []string{subnetA}, warnings(t, r), "and 90s after the last refusal")

	clk.t = start.Add(testRefusalGap + testWarningWindow + time.Second)
	assert.Empty(t, warnings(t, r), "but not past its own window")
}

// The window the registry derives must outlast the gap it was given, or the next refusal lands
// after the run has ended and the hold-down can never be served. It must also outlast the
// hold-down itself, or no run can ever reach it.
func TestTheWindowOutlastsTheGapItIsDerivedFrom(t *testing.T) {
	r, _ := newTestRegistry()
	warn(r, subnetA)

	r.mu.Lock()
	window := r.warningWindow
	r.mu.Unlock()

	assert.Greater(t, window, testRefusalGap, "a refusal at the end of the gap must extend the run")
	assert.Greater(t, window, time.Duration(WarningHoldDown), "a run must be able to reach the hold-down")
}

// The failure's window is shorter than ipamd's backoff, so a warning on it would expire between
// refusals and never accumulate a run.
func TestTheWarningDoesNotUseTheFailuresWindow(t *testing.T) {
	assert.Less(t, stillFailingWindow(holdDown), testRefusalGap)

	r, clk := newTestRegistry()
	start := clk.t

	warn(r, subnetA)
	clk.t = start.Add(stillFailingWindow(holdDown) + time.Second)
	warn(r, subnetA)
	assert.Empty(t, warnings(t, r), "31s of refusals does not span the 60s hold-down")

	clk.t = start.Add(WarningHoldDown)
	warn(r, subnetA)
	assert.Equal(t, []string{subnetA}, warnings(t, r), "the run was never broken, so it accumulates")
}

// ---------- the transitions ----------

// A subnet inside its failure hold-down is reported as a warning, not as nothing, and becomes a
// failure the moment the hold-down is served.
func TestAWarningBecomesAFailureWhenTheHoldDownIsServed(t *testing.T) {
	r, clk := newTestRegistry()
	start := clk.t

	// The subnet has been refusing long enough to warn, and pods have just started failing.
	keepRefusing(r, clk, holdDown, subnetA)
	require.Equal(t, []string{subnetA}, warnings(t, r))

	failingSince := clk.t
	for elapsed := time.Duration(0); elapsed < holdDown; elapsed += 10 * time.Second {
		clk.t = failingSince.Add(elapsed)
		record(r, subnetA)
		warn(r, subnetA)
		assert.Equal(t, []string{subnetA}, warnings(t, r), "at %s: still a warning", elapsed)
		assert.Empty(t, failures(t, r), "at %s: hold-down not served", elapsed)
	}

	clk.t = failingSince.Add(holdDown)
	record(r, subnetA)
	warn(r, subnetA)
	assert.Equal(t, []string{subnetA}, failures(t, r), "now a failure")
	assert.Empty(t, warnings(t, r), "and no longer also a warning")
	assert.Equal(t, 1, series(r), "one series, not two")
	_ = start
}

// When pods stop failing but the subnet keeps refusing ipamd, the subnet falls back to being a
// warning rather than disappearing.
func TestAFailureFallsBackToAWarningWhenPodsStopFailing(t *testing.T) {
	r, clk := newTestRegistry()

	// Pods failing and the pool manager being refused, both at once.
	for elapsed := time.Duration(0); elapsed <= holdDown; elapsed += 10 * time.Second {
		record(r, subnetA)
		warn(r, subnetA)
		clk.advance(10 * time.Second)
	}
	require.Equal(t, []string{subnetA}, failures(t, r))
	require.Empty(t, warnings(t, r))

	// Pods recover. The pool manager is still being refused, so the warning keeps arriving.
	keepRefusing(r, clk, window+10*time.Second, subnetA) // past the FAILURE's window

	assert.Empty(t, failures(t, r), "the failure aged out")
	assert.Equal(t, []string{subnetA}, warnings(t, r), "the subnet is still low")
}

func TestAFailureAndAWarningOnDifferentSubnetsBothPublish(t *testing.T) {
	r, clk := newTestRegistry()

	for elapsed := time.Duration(0); elapsed <= holdDown; elapsed += 10 * time.Second {
		record(r, subnetA)
		warn(r, subnetB)
		clk.advance(10 * time.Second)
	}

	assert.Equal(t, []string{subnetA}, failures(t, r))
	assert.Equal(t, []string{subnetB}, warnings(t, r))
	assert.Equal(t, 2, series(r))
}

// One subnet is reported under one type at a time, never both at once: a subnet whose pods are
// already failing is reported as the failure, and its warning is withheld.
func TestASubnetIsNeverBothAFailureAndAWarning(t *testing.T) {
	r, clk := newTestRegistry()

	for elapsed := time.Duration(0); elapsed <= holdDown; elapsed += 10 * time.Second {
		record(r, subnetA)
		warn(r, subnetA)
		clk.advance(10 * time.Second)
	}

	assert.Equal(t, []string{subnetA}, failures(t, r))
	assert.Empty(t, warnings(t, r))
	assert.Equal(t, 1, series(r))
}

// ---------- how a warning ends ----------

// Nothing a caller can report ends a warning early, so a subnet that goes quiet is reported until
// its window lapses and no longer.
func TestAWarningEndsOnlyWhenItsWindowLapses(t *testing.T) {
	r, clk := newTestRegistry()
	keepRefusing(r, clk, holdDown, subnetA)
	require.Equal(t, []string{subnetA}, warnings(t, r))

	warn(r, subnetA) // so the window is measured from here
	clk.advance(testWarningWindow)
	assert.Equal(t, []string{subnetA}, warnings(t, r), "still inside the window")

	clk.advance(time.Second)
	assert.Empty(t, warnings(t, r), "past it")
}

// A warning going quiet leaves another subnet's warning alone.
func TestOneWarningLapsingLeavesTheOthers(t *testing.T) {
	r, clk := newTestRegistry()
	keepRefusing(r, clk, holdDown, subnetA, subnetB)
	require.Len(t, warnings(t, r), 2)

	// Only subnetB keeps refusing, so subnetA's window runs out on its own.
	keepRefusing(r, clk, testWarningWindow+10*time.Second, subnetB)
	assert.Equal(t, []string{subnetB}, warnings(t, r))
}

// ---------- RecordCapacityLowIf ----------

func TestRecordCapacityLowIfOnlyActsOnAddressShortages(t *testing.T) {
	for _, tc := range []struct {
		name     string
		err      error
		recorded bool
	}{
		{"insufficient free addresses", apiError(insufficientFreeAddresses), true},
		{"insufficient cidr blocks", apiError(insufficientCidrBlocks), true},
		{"a throttle", apiError("RequestLimitExceeded"), false},
		{"a permission error", apiError("UnauthorizedOperation"), false},
		{"a plain error", assert.AnError, false},
		{"no error", nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, clk := newTestRegistry()
			for elapsed := time.Duration(0); elapsed <= holdDown; elapsed += 10 * time.Second {
				r.RecordCapacityLowIf(tc.err, subnetA)
				clk.advance(10 * time.Second)
			}
			if tc.recorded {
				assert.Equal(t, []string{subnetA}, warnings(t, r))
			} else {
				assert.Empty(t, warnings(t, r))
			}
		})
	}
}

func TestRecordCapacityLowIfIgnoresAnEmptySubnetID(t *testing.T) {
	r, clk := newTestRegistry()
	for elapsed := time.Duration(0); elapsed <= holdDown; elapsed += 10 * time.Second {
		r.RecordCapacityLowIf(apiError(insufficientFreeAddresses), "")
		clk.advance(10 * time.Second)
	}
	assert.Equal(t, 0, series(r))
	assert.Zero(t, dropped(t, r, dropReasonInvalidSubnet), "an empty ID is not recorded at all")
}

// ---------- the cap ----------

// Failures take the cap first: a subnet failing pods matters more than one that has only
// refused ipamd.
func TestFailuresFillTheCapBeforeWarnings(t *testing.T) {
	clk := &fakeClock{t: time.Date(2026, 11, 19, 9, 0, 0, 0, time.UTC)}
	r := NewRegistry(2, testRefusalGap, clk.now)

	errSubnets := []string{subnetA, subnetB, subnetC}
	warnSubnets := []string{"subnet-0ddd00000000000d1", "subnet-0eee00000000000e2"}
	for elapsed := time.Duration(0); elapsed <= holdDown; elapsed += 10 * time.Second {
		r.Record(errSubnets, holdDown)
		r.RecordCapacityLow(warnSubnets)
		clk.advance(10 * time.Second)
	}

	assert.Equal(t, []string{subnetA, subnetB}, failures(t, r), "the two lowest-named failures")
	assert.Empty(t, warnings(t, r), "no room left for warnings")
	assert.Equal(t, float64(3), dropped(t, r, dropReasonCap), "1 failure + 2 warnings withheld")
}

func TestWarningsTakeTheCapSlotsFailuresLeave(t *testing.T) {
	clk := &fakeClock{t: time.Date(2026, 11, 19, 9, 0, 0, 0, time.UTC)}
	r := NewRegistry(3, testRefusalGap, clk.now)

	for elapsed := time.Duration(0); elapsed <= holdDown; elapsed += 10 * time.Second {
		r.Record([]string{subnetA}, holdDown)
		r.RecordCapacityLow([]string{subnetB, subnetC})
		clk.advance(10 * time.Second)
	}

	assert.Equal(t, []string{subnetA}, failures(t, r))
	assert.Equal(t, []string{subnetB, subnetC}, warnings(t, r))
	assert.Zero(t, dropped(t, r, dropReasonCap))
}

// A subnet in both kinds loses its warning before the cap is applied, so the slot it would have
// taken goes to another subnet rather than being spent on a warning that is then dropped.
func TestADedupedWarningDoesNotConsumeACapSlot(t *testing.T) {
	clk := &fakeClock{t: time.Date(2026, 11, 19, 9, 0, 0, 0, time.UTC)}
	r := NewRegistry(2, testRefusalGap, clk.now)

	for elapsed := time.Duration(0); elapsed <= holdDown; elapsed += 10 * time.Second {
		r.Record([]string{subnetA}, holdDown)
		r.RecordCapacityLow([]string{subnetA, subnetB, subnetC})
		clk.advance(10 * time.Second)
	}

	// subnetA is failing, so its warning is suppressed. That leaves one slot for subnetB, the
	// lowest-named of the remaining warnings. Capping first would have spent the slot on
	// subnetA's warning and then discarded it, publishing no warning at all.
	assert.Equal(t, []string{subnetA}, failures(t, r))
	assert.Equal(t, []string{subnetB}, warnings(t, r))
	assert.Equal(t, float64(1), dropped(t, r, dropReasonCap), "only subnetC was withheld by the cap")
}

func TestWarningsAreSortedBeforeTheCapIsApplied(t *testing.T) {
	clk := &fakeClock{t: time.Date(2026, 11, 19, 9, 0, 0, 0, time.UTC)}
	r := NewRegistry(1, testRefusalGap, clk.now)

	for elapsed := time.Duration(0); elapsed <= holdDown; elapsed += 10 * time.Second {
		r.RecordCapacityLow([]string{subnetC, subnetA, subnetB})
		clk.advance(10 * time.Second)
	}
	assert.Equal(t, []string{subnetA}, warnings(t, r), "the lowest-named warning is kept")
}

// ---------- validation and exposition ----------

func TestMalformedWarningSubnetIDsAreRefused(t *testing.T) {
	r, clk := newTestRegistry()
	bad := []string{"", "subnet-", "subnet-NOTHEX", "vpc-0abcc2fe41543d2ea", "subnet-0abcc2fe41543d2ea extra"}
	for elapsed := time.Duration(0); elapsed <= holdDown; elapsed += 10 * time.Second {
		r.RecordCapacityLow(bad)
		clk.advance(10 * time.Second)
	}

	assert.Empty(t, warnings(t, r))
	assert.Equal(t, float64(len(bad)), dropped(t, r, dropReasonInvalidSubnet))
}

func TestTheWarningExpositionMatchesTheContract(t *testing.T) {
	r, clk := newTestRegistry()
	keepRefusing(r, clk, holdDown, subnetA)

	reg := prometheus.NewPedanticRegistry()
	require.NoError(t, reg.Register(r))

	expected := `
# HELP eks_insight Active problem reported by this component. Present while active.
# TYPE eks_insight gauge
eks_insight{reason="SubnetAddressRequestRefused",resource_subnet_id="subnet-0abcc2fe41543d2ea",type="PodIPAllocationAtRisk"} 1
`
	require.NoError(t, testutil.GatherAndCompare(reg, strings.NewReader(expected), MetricName))
}

func TestBothKindsShareOneMetricName(t *testing.T) {
	r, clk := newTestRegistry()
	for elapsed := time.Duration(0); elapsed <= holdDown; elapsed += 10 * time.Second {
		record(r, subnetA)
		warn(r, subnetB)
		clk.advance(10 * time.Second)
	}

	reg := prometheus.NewPedanticRegistry()
	require.NoError(t, reg.Register(r))
	families, err := reg.Gather()
	require.NoError(t, err)

	names := map[string]int{}
	for _, family := range families {
		names[family.GetName()] = len(family.GetMetric())
	}
	assert.Equal(t, 2, names[MetricName], "two series under one family")
}

func TestWarningLabelValuesSatisfyTheDocumentedPatterns(t *testing.T) {
	for _, v := range []string{TypePodIPAllocationAtRisk, ReasonSubnetAddressRequestRefused} {
		assert.Regexp(t, `^[A-Z][A-Za-z0-9]{2,63}$`, v)
	}
}

func TestTheWarningTypeAndReasonAreDistinctFromTheFailure(t *testing.T) {
	assert.NotEqual(t, TypePodIPAllocationFailed, TypePodIPAllocationAtRisk)
	assert.NotEqual(t, ReasonInsufficientSubnetAddressCapacity, ReasonSubnetAddressRequestRefused)
}

// ---------- the dropped gauge ----------

// One map holds the values both kinds rejected, so the decay must not depend on which kind was
// recorded last. Both orderings have to give the same answer.
func TestTheInvalidWindowDoesNotDependOnCallOrder(t *testing.T) {
	for _, tc := range []struct {
		name string
		run  func(r *Registry)
	}{
		{"failure last", func(r *Registry) {
			r.RecordCapacityLow([]string{"bad-warning"})
			r.Record([]string{"bad-failure"}, holdDown)
		}},
		{"warning last", func(r *Registry) {
			r.Record([]string{"bad-failure"}, holdDown)
			r.RecordCapacityLow([]string{"bad-warning"})
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, clk := newTestRegistry()
			tc.run(r)
			require.Equal(t, 2.0, dropped(t, r, dropReasonInvalidSubnet))

			// Past the failure's 30s window, both are still counted.
			clk.advance(stillFailingWindow(holdDown) + time.Second)
			assert.Equal(t, 2.0, dropped(t, r, dropReasonInvalidSubnet))

			// 151s is just past invalidWindow. A literal, so the assertion does not move with
			// the constant it checks.
			clk.advance(151 * time.Second)
			assert.Zero(t, dropped(t, r, dropReasonInvalidSubnet))
		})
	}
}

// The invalid gauge outlives the failure's window, so a rejected value is visible for at least
// one scrape however it arrived.
func TestTheInvalidWindowOutlastsTheFailuresWindow(t *testing.T) {
	assert.Greater(t, invalidWindow, stillFailingWindow(holdDown))
	assert.Equal(t, 150*time.Second, invalidWindow, "the tests below advance by a literal")
}

// snapshot truncates to maxSubnets, so a negative cap would panic and the recovered panic would
// serve the whole endpoint a 500.
func TestANegativeCapIsClampedRatherThanPanicking(t *testing.T) {
	clk := &fakeClock{t: time.Date(2026, 11, 19, 9, 0, 0, 0, time.UTC)}
	r := NewRegistry(-1, testRefusalGap, clk.now)

	assert.NotPanics(t, func() {
		keepFailing(r, clk, holdDown, subnetA, subnetB)
		warn(r, subnetA, subnetB)
		series(r)
	})
	assert.Empty(t, published(t, r), "a cap of zero publishes nothing")
	assert.Equal(t, 2.0, dropped(t, r, dropReasonCap), "and reports what it withheld")
}

// ---------- nil safety and races ----------

func TestANilRegistryIsANoOpForWarnings(t *testing.T) {
	var r *Registry
	assert.NotPanics(t, func() {
		r.RecordCapacityLow([]string{subnetA})
		r.RecordCapacityLowIf(apiError(insufficientFreeAddresses), subnetA)
		r.Record([]string{subnetA}, holdDown)
	})
}

func TestRecordCapacityLowIgnoresAnEmptyList(t *testing.T) {
	r, _ := newTestRegistry()
	r.RecordCapacityLow(nil)
	assert.Empty(t, warnings(t, r), "an empty call records nothing")
	assert.Equal(t, 0, series(r))
}

func TestConcurrentWarningRecordAndCollectDoNotRace(t *testing.T) {
	r, _ := newTestRegistry()
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(4)
		go func() { defer wg.Done(); warn(r, subnetA, subnetB) }()
		go func() { defer wg.Done(); record(r, subnetA) }()
		go func() {
			defer wg.Done()
			r.RecordCapacityLowIf(apiError(insufficientFreeAddresses), subnetB)
		}()
		go func() { defer wg.Done(); series(r) }()
	}
	wg.Wait()
}
