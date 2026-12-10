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

package ipamd

import (
	"context"
	"errors"
	"sort"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	ec2types "github.com/aws/aws-sdk-go-v2/service/ec2/types"
	"github.com/golang/mock/gomock"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aws/amazon-vpc-cni-k8s/pkg/awsutils"
	"github.com/aws/amazon-vpc-cni-k8s/pkg/ipamd/datastore"
	"github.com/aws/amazon-vpc-cni-k8s/utils/eksinsight"
)

// The capacity warning reports a subnet that refused ipamd while pods were still being served.
// Its two writers are the pool top-up, where a bulk ask is refused but a single address is
// still supplied, and the ENI creation drain, which is the only trace left of a subnet refused
// on the way to a working ENI.

// publishedByType returns the subnets a scrape would see under one insight type.
func publishedByType(t *testing.T, ctx *IPAMContext, insightType string) []string {
	t.Helper()
	reg := prometheus.NewPedanticRegistry()
	require.NoError(t, reg.Register(ctx.eksInsights))
	families, err := reg.Gather()
	require.NoError(t, err)

	var subnets []string
	for _, family := range families {
		if family.GetName() != eksinsight.MetricName {
			continue
		}
		for _, metric := range family.GetMetric() {
			labels := map[string]string{}
			for _, label := range metric.GetLabel() {
				labels[label.GetName()] = label.GetValue()
			}
			if labels["type"] == insightType {
				subnets = append(subnets, labels["resource_subnet_id"])
			}
		}
	}
	sort.Strings(subnets)
	return subnets
}

func warned(t *testing.T, ctx *IPAMContext) []string {
	t.Helper()
	return publishedByType(t, ctx, eksinsight.TypePodIPAllocationAtRisk)
}

func failing(t *testing.T, ctx *IPAMContext) []string {
	t.Helper()
	return publishedByType(t, ctx, eksinsight.TypePodIPAllocationFailed)
}

// suppliedIPs is EC2 handing over one address.
func suppliedIPs() *ec2.AssignPrivateIpAddressesOutput {
	return &ec2.AssignPrivateIpAddressesOutput{
		AssignedPrivateIpAddresses: []ec2types.AssignedPrivateIpAddress{
			{PrivateIpAddress: aws.String("10.0.0.1")},
		},
	}
}

// suppliedPrefixes is EC2 handing over one prefix.
func suppliedPrefixes() *ec2.AssignPrivateIpAddressesOutput {
	return &ec2.AssignPrivateIpAddressesOutput{
		AssignedIpv4Prefixes: []ec2types.Ipv4PrefixSpecification{
			{Ipv4Prefix: aws.String("10.0.1.0/28")},
		},
	}
}

// onlyOneAvailable makes EC2 refuse any ask for more than one and supply a single resource,
// which is the state the warning is about. The ask shrinks as the datastore fills, so the
// count is matched on its value rather than pinned.
func onlyOneAvailable(m *testMocks, eniID, code string, prefixes bool) {
	m.awsutils.EXPECT().AllocIPAddresses(gomock.Any(), eniID, gomock.Any()).
		DoAndReturn(func(_ context.Context, _ string, n int) (*ec2.AssignPrivateIpAddressesOutput, error) {
			if n > 1 {
				return nil, shortage(code)
			}
			if prefixes {
				return suppliedPrefixes(), nil
			}
			return suppliedIPs(), nil
		}).AnyTimes()
}

// throttledThenRefused makes the bulk ask fail for a reason that says nothing about the subnet
// and the retry for one be refused by the subnet itself, which leaves the retry as the only
// refusal there is.
func throttledThenRefused(m *testMocks, eniID, code string) {
	m.awsutils.EXPECT().AllocIPAddresses(gomock.Any(), eniID, gomock.Any()).
		DoAndReturn(func(_ context.Context, _ string, n int) (*ec2.AssignPrivateIpAddressesOutput, error) {
			if n > 1 {
				return nil, shortage("RequestLimitExceeded")
			}
			return nil, shortage(code)
		}).AnyTimes()
}

// alwaysFailsWith makes every ask fail, whatever the count.
func alwaysFailsWith(m *testMocks, eniID string, err error) {
	m.awsutils.EXPECT().AllocIPAddresses(gomock.Any(), eniID, gomock.Any()).
		Return(nil, err).AnyTimes()
}

// suppliesWhateverIsAsked makes every ask succeed, and records the counts asked for.
func suppliesWhateverIsAsked(m *testMocks, eniID string, prefixes bool, asked *[]int) {
	m.awsutils.EXPECT().AllocIPAddresses(gomock.Any(), eniID, gomock.Any()).
		DoAndReturn(func(_ context.Context, _ string, n int) (*ec2.AssignPrivateIpAddressesOutput, error) {
			*asked = append(*asked, n)
			if prefixes {
				return suppliedPrefixes(), nil
			}
			return suppliedIPs(), nil
		}).AnyTimes()
}

// publishableWarning builds a run of refusals that spans the hold-down, so a later assertion can
// tell a clear apart from a warning that was never publishable.
func publishableWarning(ctx *IPAMContext, clk *testClock, subnet string) {
	for elapsed := time.Duration(0); elapsed <= eksinsight.WarningHoldDown; elapsed += 10 * time.Second {
		ctx.eksInsights.RecordCapacityLow([]string{subnet}, eksinsight.WarningHoldDown)
		clk.advance(10 * time.Second)
	}
}

// ---------- the warning's timings against ipamd's own ----------

// eksinsight sizes its window against ipamd's retry cooldown but cannot import this package, so
// it keeps its own copy of the number. This is the only place both are visible.
func TestTheWarningWindowCoversIpamdsRetryBackoff(t *testing.T) {
	assert.Equal(t, insufficientCidrErrorCooldown, eksinsight.InsufficientCidrBackoff,
		"eksinsight's copy of the retry cooldown has drifted from ipamd's")

	// After a refusal ipamd waits out the cooldown, then asks again on its next tick. The window
	// has to cover that whole gap or consecutive refusals land in separate runs and the warning
	// can never serve its hold-down.
	worstGap := insufficientCidrErrorCooldown + ipPoolMonitorInterval
	assert.Greater(t, eksinsight.WarningWindow, worstGap,
		"a refusal arriving one cooldown plus one tick later must extend the run")
}

// ---------- the top-up writer ----------

// The signal the failure path cannot give: the subnet could not supply the whole ask but still
// had one address, so no pod was refused an address.
func TestABulkRefusalThatStillSuppliesOneIsAWarningNotAFailure(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()

	ctx, eniID := topUpContext(t, m, false)
	clk := withInsights(ctx)
	onlyOneAvailable(m, eniID, "InsufficientFreeAddressesInSubnet", false)

	for i := 0; i < 8; i++ {
		increased, err := ctx.tryAssignIPs(context.Background(), 0)
		require.NoError(t, err)
		assert.True(t, increased)
		clk.advance(10 * time.Second)
	}

	assert.Equal(t, []string{subnetA}, warned(t, ctx))
	assert.Empty(t, failing(t, ctx), "no pod was refused an address")
	assert.Empty(t, ctx.eksRefusals.Recent(0), "a subnet that supplied is not blocking the card")
}

func TestABulkPrefixRefusalThatStillSuppliesOneIsAWarning(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()

	ctx, eniID := topUpContext(t, m, true)
	ctx.maxPrefixesPerENI = 4
	ctx.warmPrefixTarget = 4 // so the ask is for more than one prefix
	clk := withInsights(ctx)
	onlyOneAvailable(m, eniID, "InsufficientCidrBlocks", true)

	for i := 0; i < 8; i++ {
		_, err := ctx.tryAssignPrefixes(context.Background(), 0)
		require.NoError(t, err)
		clk.advance(10 * time.Second)
	}

	assert.Equal(t, []string{subnetA}, warned(t, ctx))
	assert.Empty(t, failing(t, ctx))
}

// A subnet that cannot supply even one address is the failure path's evidence. It is noted as a
// warning too, and the registry decides which kind to publish.
func TestATotalRefusalIsAlsoNotedAsAWarning(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()

	ctx, eniID := topUpContext(t, m, false)
	withInsights(ctx)
	m.awsutils.EXPECT().AllocIPAddresses(gomock.Any(), eniID, 9).
		Return(nil, shortage("InsufficientFreeAddressesInSubnet"))
	m.awsutils.EXPECT().AllocIPAddresses(gomock.Any(), eniID, 1).
		Return(nil, shortage("InsufficientFreeAddressesInSubnet"))

	_, err := ctx.tryAssignIPs(context.Background(), 0)
	require.Error(t, err)
	assert.Equal(t, []string{subnetA}, ctx.eksRefusals.Recent(0), "evidence for the failure path")
}

// The bulk ask can fail for a reason that says nothing about the subnet, and then the retry's
// refusal is the only evidence the subnet is short. It has to reach the warning and not only
// the failure path, because a pool that is merely below its warm target keeps serving pods, so
// nothing on the failure path will ever publish.
func TestAThrottledBulkAskStillWarnsWhenTheRetryIsRefused(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()

	ctx, eniID := topUpContext(t, m, false)
	clk := withInsights(ctx)
	throttledThenRefused(m, eniID, "InsufficientFreeAddressesInSubnet")

	for i := 0; i < 8; i++ {
		_, err := ctx.tryAssignIPs(context.Background(), 0)
		require.Error(t, err)
		clk.advance(10 * time.Second)
	}

	assert.Equal(t, []string{subnetA}, warned(t, ctx))
	assert.Equal(t, []string{subnetA}, ctx.eksRefusals.Recent(0), "and the failure path still has it")
}

func TestAThrottledBulkPrefixAskStillWarnsWhenTheRetryIsRefused(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()

	ctx, eniID := topUpContext(t, m, true)
	ctx.maxPrefixesPerENI = 4
	ctx.warmPrefixTarget = 4 // so the ask is for more than one prefix
	clk := withInsights(ctx)
	throttledThenRefused(m, eniID, "InsufficientCidrBlocks")

	for i := 0; i < 8; i++ {
		_, err := ctx.tryAssignPrefixes(context.Background(), 0)
		require.Error(t, err)
		clk.advance(10 * time.Second)
	}

	assert.Equal(t, []string{subnetA}, warned(t, ctx))
	assert.Equal(t, []string{subnetA}, ctx.eksRefusals.Recent(0))
}

// Neither ask blamed the subnet, so neither may be read as the subnet running low.
func TestNeitherAskBlamingTheSubnetIsNotAWarning(t *testing.T) {
	for _, code := range []string{"RequestLimitExceeded", "UnauthorizedOperation"} {
		t.Run(code, func(t *testing.T) {
			m := setup(t)
			defer m.ctrl.Finish()

			ctx, eniID := topUpContext(t, m, false)
			clk := withInsights(ctx)
			alwaysFailsWith(m, eniID, shortage(code))

			for i := 0; i < 8; i++ {
				_, err := ctx.tryAssignIPs(context.Background(), 0)
				require.Error(t, err)
				clk.advance(10 * time.Second)
			}

			assert.Empty(t, warned(t, ctx))
			assert.Empty(t, ctx.eksRefusals.Recent(0))
		})
	}
}

// Throttling and permission errors say nothing about a subnet.
func TestANonShortageBulkFailureIsNotAWarning(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
	}{
		{"throttled", shortage("RequestLimitExceeded")},
		{"no permission", shortage("UnauthorizedOperation")},
		{"not an API error", errors.New("boom")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := setup(t)
			defer m.ctrl.Finish()

			ctx, eniID := topUpContext(t, m, false)
			clk := withInsights(ctx)
			m.awsutils.EXPECT().AllocIPAddresses(gomock.Any(), eniID, gomock.Any()).
				DoAndReturn(func(_ context.Context, _ string, n int) (*ec2.AssignPrivateIpAddressesOutput, error) {
					if n > 1 {
						return nil, tc.err
					}
					return suppliedIPs(), nil
				}).AnyTimes()

			for i := 0; i < 8; i++ {
				_, err := ctx.tryAssignIPs(context.Background(), 0)
				require.NoError(t, err)
				clk.advance(10 * time.Second)
			}
			assert.Empty(t, warned(t, ctx))
		})
	}
}

// ---------- clearing ----------

// Only an ask for more than one that was met proves the subnet has capacity.
func TestSupplyingTheWholeAskClearsTheWarning(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()

	ctx, eniID := topUpContext(t, m, false)
	clk := withInsights(ctx)
	publishableWarning(ctx, clk, subnetA)
	require.Equal(t, []string{subnetA}, warned(t, ctx), "precondition: the warning is published")

	var asked []int
	suppliesWhateverIsAsked(m, eniID, false, &asked)

	_, err := ctx.tryAssignIPs(context.Background(), 0)
	require.NoError(t, err)
	require.Equal(t, []int{9}, asked, "the ask has to be for more than one for the clear to apply")
	assert.Empty(t, warned(t, ctx), "the subnet supplied the whole ask, so it has capacity")
}

// This is the inversion to guard against: the retry for one succeeding is the warning's own
// condition, so it must not be read as the subnet having recovered.
func TestSupplyingOnlyOneDoesNotClearTheWarning(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()

	ctx, eniID := topUpContext(t, m, false)
	clk := withInsights(ctx)
	onlyOneAvailable(m, eniID, "InsufficientFreeAddressesInSubnet", false)

	for i := 0; i < 8; i++ {
		_, err := ctx.tryAssignIPs(context.Background(), 0)
		require.NoError(t, err)
		clk.advance(10 * time.Second)
	}
	assert.Equal(t, []string{subnetA}, warned(t, ctx), "one address is what a nearly dry subnet can still give")
}

// A subnet down to its last address satisfies an ask for one without having any capacity, so
// that success says nothing either.
func TestAnAskForOneBeingMetDoesNotClearTheWarning(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()

	// 8 of the 9 addresses are already on the ENI, so the ask is for exactly one.
	ds := dsWith(t, 0, subnetA, 8)
	ctx := &IPAMContext{
		awsClient:       m.awsutils,
		dataStoreAccess: &datastore.DataStoreAccess{DataStores: []*datastore.DataStore{ds}},
		maxIPsPerENI:    9,
		maxENI:          3,
	}
	clk := withInsights(ctx)
	publishableWarning(ctx, clk, subnetA)
	require.Equal(t, []string{subnetA}, warned(t, ctx), "precondition: the warning is published")

	var asked []int
	suppliesWhateverIsAsked(m, "eni-0", false, &asked)

	_, err := ctx.tryAssignIPs(context.Background(), 0)
	require.NoError(t, err)
	require.Equal(t, []int{1}, asked, "8 of 9 addresses are already on the ENI")
	assert.Equal(t, []string{subnetA}, warned(t, ctx),
		"one address is what a subnet down to its last few can still supply")
}

// The prefix mirror of the address case. With the default targets getPrefixesNeeded returns 1,
// so the ask is for a single prefix - which a subnet down to its last aligned /28 can still
// satisfy without having any capacity.
func TestAnAskForOnePrefixBeingMetDoesNotClearTheWarning(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()

	ctx, eniID := topUpContext(t, m, true)
	ctx.maxPrefixesPerENI = 4 // room to grow, but the default target asks for only one
	clk := withInsights(ctx)
	publishableWarning(ctx, clk, subnetA)
	require.Equal(t, []string{subnetA}, warned(t, ctx), "precondition: the warning is published")

	var asked []int
	suppliesWhateverIsAsked(m, eniID, true, &asked)

	_, err := ctx.tryAssignPrefixes(context.Background(), 0)
	require.NoError(t, err)
	require.Equal(t, []int{1}, asked, "the default prefix target asks for one")
	assert.Equal(t, []string{subnetA}, warned(t, ctx),
		"one prefix is what a subnet down to its last aligned /28 can still supply")
}

func TestSupplyingTheWholePrefixAskClearsTheWarning(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()

	ctx, eniID := topUpContext(t, m, true)
	ctx.maxPrefixesPerENI = 4
	ctx.warmPrefixTarget = 4 // so the ask is for more than one prefix
	clk := withInsights(ctx)
	publishableWarning(ctx, clk, subnetA)
	require.Equal(t, []string{subnetA}, warned(t, ctx), "precondition: the warning is published")

	var asked []int
	suppliesWhateverIsAsked(m, eniID, true, &asked)

	_, err := ctx.tryAssignPrefixes(context.Background(), 0)
	require.NoError(t, err)
	require.Equal(t, []int{4}, asked)
	assert.Empty(t, warned(t, ctx), "the subnet supplied every prefix asked for")
}

// ---------- what one event alone does ----------

// A single ENI growth event records the refused subnet but does not publish it: the hold-down
// needs refusals spanning 60s, and one event gives one refusal. ipamd has no reason to attempt
// another creation once the ENI exists, so this subnet is reported only if the growth pressure
// repeats. This is the documented limit of the ENI-creation writer.
func TestOneENIGrowthEventRecordsButDoesNotPublish(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()

	ctx := ctxWith(m, dsWith(t, 0, subnetA, 0))
	withInsights(ctx)
	ctx.maxENI = 3

	m.awsutils.EXPECT().AllocENI(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), 0).
		DoAndReturn(func(_ context.Context, _ []*string, _ string, _ int, _ int) (string, error) {
			ctx.eksRefusals.RefusedAddAsWarningIf(shortage("InsufficientFreeAddressesInSubnet"), subnetB)
			return "eni-new", nil
		})
	m.awsutils.EXPECT().WaitForENIAndIPsAttached("eni-new", gomock.Any()).
		Return(awsutils.ENIMetadata{}, errors.New("never showed up in metadata"))

	require.Error(t, ctx.tryAllocateENI(context.Background(), 0))

	assert.Empty(t, warned(t, ctx), "one refusal cannot span the hold-down")
	assert.Empty(t, ctx.eksRefusals.TakeWarnings(), "but the drain did take it from the buffer")
}

// The top-up writer's mirror: one refused bulk ask records without publishing.
func TestOneBulkRefusalRecordsButDoesNotPublish(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()

	ctx, eniID := topUpContext(t, m, false)
	withInsights(ctx)
	onlyOneAvailable(m, eniID, "InsufficientFreeAddressesInSubnet", false)

	_, err := ctx.tryAssignIPs(context.Background(), 0)
	require.NoError(t, err)

	assert.Empty(t, warned(t, ctx), "one refusal cannot span the hold-down")
	assert.Empty(t, failing(t, ctx))
}

// A bulk ask that fails for a reason unrelated to the subnet still leaves the retry's single
// address as the only thing supplied, so the warning stands. Throttling is the common case.
func TestANonShortageBulkFailureStillSuppressesTheClear(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
	}{
		{"throttled", shortage("RequestLimitExceeded")},
		{"no permission", shortage("UnauthorizedOperation")},
		{"not an API error", errors.New("boom")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := setup(t)
			defer m.ctrl.Finish()

			ctx, eniID := topUpContext(t, m, false)
			clk := withInsights(ctx)
			publishableWarning(ctx, clk, subnetA)
			require.Equal(t, []string{subnetA}, warned(t, ctx), "precondition: the warning is published")

			// The bulk ask fails for a non-subnet reason; the retry for one succeeds.
			m.awsutils.EXPECT().AllocIPAddresses(gomock.Any(), eniID, gomock.Any()).
				DoAndReturn(func(_ context.Context, _ string, n int) (*ec2.AssignPrivateIpAddressesOutput, error) {
					if n > 1 {
						return nil, tc.err
					}
					return suppliedIPs(), nil
				}).AnyTimes()

			_, err := ctx.tryAssignIPs(context.Background(), 0)
			require.NoError(t, err)

			assert.Equal(t, []string{subnetA}, warned(t, ctx),
				"one address is all the subnet supplied, whatever the bulk ask failed on")
		})
	}
}

// ---------- the ENI creation drain ----------

// createENI notes every subnet it was refused in, and AllocENI clears the card once an ENI
// attaches. The drain has to run whether or not the ENI was created, or a subnet refused on the
// way to a working ENI leaves no trace at all.
func TestTheDrainRunsEvenWhenTheENIIsCreated(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()

	ctx := ctxWith(m, dsWith(t, 0, subnetA, 0))
	clk := withInsights(ctx)
	ctx.maxENI = 3

	// createENI is refused in B on its way to creating the ENI in A. The drain is the only
	// thing that can turn that into a warning, so nothing here records into the registry by
	// hand: doing so would hide a drain that never ran.
	m.awsutils.EXPECT().AllocENI(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), 0).
		DoAndReturn(func(_ context.Context, _ []*string, _ string, _ int, _ int) (string, error) {
			ctx.eksRefusals.RefusedAddAsWarningIf(shortage("InsufficientFreeAddressesInSubnet"), subnetB)
			return "eni-new", nil
		}).AnyTimes()
	// Fails after AllocENI returned, so the drain has already run.
	m.awsutils.EXPECT().WaitForENIAndIPsAttached("eni-new", gomock.Any()).
		Return(awsutils.ENIMetadata{}, errors.New("never showed up in metadata")).AnyTimes()

	for elapsed := time.Duration(0); elapsed <= eksinsight.WarningHoldDown; elapsed += 10 * time.Second {
		require.Error(t, ctx.tryAllocateENI(context.Background(), 0))
		clk.advance(10 * time.Second)
	}
	assert.Equal(t, []string{subnetB}, warned(t, ctx), "the subnet the ENI could not be created in")
}

func TestTheDrainRunsWhenTheENICannotBeCreated(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()

	ctx := ctxWith(m, dsWith(t, 0, subnetA, 0))
	clk := withInsights(ctx)
	ctx.maxENI = 3

	m.awsutils.EXPECT().AllocENI(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), 0).
		DoAndReturn(func(_ context.Context, _ []*string, _ string, _ int, _ int) (string, error) {
			ctx.eksRefusals.RefusedAddAsWarningIf(shortage("InsufficientFreeAddressesInSubnet"), subnetB)
			return "", shortage("InsufficientFreeAddressesInSubnet")
		}).AnyTimes()

	for elapsed := time.Duration(0); elapsed <= eksinsight.WarningHoldDown; elapsed += 10 * time.Second {
		require.Error(t, ctx.tryAllocateENI(context.Background(), 0))
		clk.advance(10 * time.Second)
	}
	assert.Equal(t, []string{subnetB}, warned(t, ctx))
}

// Each refusal is handed over once, so a stale entry cannot keep refreshing the warning.
func TestTheDrainTakesEachRefusalOnce(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()

	ctx := ctxWith(m, dsWith(t, 0, subnetA, 0))
	withInsights(ctx)
	ctx.eksRefusals.RefusedAddAsWarningIf(shortage("InsufficientFreeAddressesInSubnet"), subnetB)

	require.Equal(t, []string{subnetB}, ctx.eksRefusals.TakeWarnings())
	assert.Empty(t, ctx.eksRefusals.TakeWarnings())
}
