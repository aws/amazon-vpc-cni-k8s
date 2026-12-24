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
	"net"
	"sort"
	"strconv"
	"testing"
	"time"

	"github.com/aws/smithy-go"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aws/amazon-vpc-cni-k8s/pkg/ipamd/datastore"
	"github.com/aws/amazon-vpc-cni-k8s/utils/eksinsight"
)

const (
	subnetA = "subnet-0aaa000000000001"
	subnetB = "subnet-0bbb000000000002"
	subnetC = "subnet-0ccc000000000003"
)

// testClock is a hand-wound clock, so a test can serve a 60 second hold-down without
// sleeping for one.
type testClock struct{ t time.Time }

func (c *testClock) now() time.Time          { return c.t }
func (c *testClock) advance(d time.Duration) { c.t = c.t.Add(d) }

// withInsights gives ctx its own registry and refusal record on a hand-wound clock.
func withInsights(ctx *IPAMContext) *testClock {
	clk := &testClock{t: time.Date(2026, 11, 19, 9, 0, 0, 0, time.UTC)}
	ctx.eksInsights = eksinsight.NewRegistry(20, refusalGap, clk.now)
	ctx.eksRefusals = eksinsight.NewRefusals(clk.now, refusalGap)
	return clk
}

// refuse records that EC2 could not supply addresses from these subnets while creating an
// ENI, which is a fact about the node rather than one card.
func refuse(ctx *IPAMContext, subnets ...string) {
	refuseCard(ctx, 0, subnets...)
}

// refuseCard records that EC2 could not supply addresses while topping up an ENI on one
// card, which no other card may be blamed for.
func refuseCard(ctx *IPAMContext, card int, subnets ...string) {
	err := &smithy.GenericAPIError{Code: "InsufficientFreeAddressesInSubnet"}
	for _, subnet := range subnets {
		ctx.eksRefusals.RefusedCardIf(err, card, subnet)
	}
}

// keepFailing drives the hook the way kubelet does, until the hold-down has been served.
func keepFailing(s *server, clk *testClock, starvedCards ...int) {
	for i := 0; i < 7; i++ {
		s.recordPodIPAllocationFailure(starvedCards)
		clk.advance(10 * time.Second)
	}
	s.recordPodIPAllocationFailure(starvedCards)
}

// published returns the subnets a scrape would see, sorted.
func published(t *testing.T, ctx *IPAMContext) []string {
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
			assert.Equal(t, float64(1), metric.GetGauge().GetValue(), "the contract fixes the value at 1")
			for _, label := range metric.GetLabel() {
				if label.GetName() == "resource_subnet_id" {
					subnets = append(subnets, label.GetValue())
				}
			}
		}
	}
	sort.Strings(subnets)
	return subnets
}

func cidr28(t *testing.T, s string) net.IPNet {
	t.Helper()
	_, n, err := net.ParseCIDR(s)
	require.NoError(t, err)
	return *n
}

func cidr32(t *testing.T, s string) net.IPNet {
	t.Helper()
	_, n, err := net.ParseCIDR(s)
	require.NoError(t, err)
	return *n
}

// dsWith builds a datastore for one card holding one secondary ENI in subnet, with n
// addresses.
func dsWith(t *testing.T, networkCard int, subnet string, n int) *datastore.DataStore {
	t.Helper()
	return dsWithENI(t, networkCard, subnet, n, false)
}

// dsWithPrimary builds the same thing with the ENI marked as the node's primary.
func dsWithPrimary(t *testing.T, networkCard int, subnet string, n int) *datastore.DataStore {
	t.Helper()
	return dsWithENI(t, networkCard, subnet, n, true)
}

func dsWithENI(t *testing.T, networkCard int, subnet string, n int, isPrimary bool) *datastore.DataStore {
	t.Helper()
	ds := datastore.NewDataStore(log, datastore.NullCheckpoint{}, false, networkCard)
	eniID := "eni-" + strconv.Itoa(networkCard)
	require.NoError(t, ds.AddENI(eniID, networkCard+1, isPrimary, false, false, 0, subnet))
	for i := 0; i < n; i++ {
		require.NoError(t, ds.AddIPv4CidrToStore(eniID,
			cidr32(t, "10."+strconv.Itoa(networkCard)+".0."+strconv.Itoa(i+1)+"/32"), false))
	}
	return ds
}

// dsWithPrefixes builds a prefix delegation datastore for one card holding one ENI in subnet
// with n prefixes.
func dsWithPrefixes(t *testing.T, networkCard int, subnet string, n int) *datastore.DataStore {
	t.Helper()
	ds := datastore.NewDataStore(log, datastore.NullCheckpoint{}, true, networkCard)
	eniID := "eni-pd-" + strconv.Itoa(networkCard)
	require.NoError(t, ds.AddENI(eniID, networkCard+1, false, false, false, 0, subnet))
	for i := 0; i < n; i++ {
		require.NoError(t, ds.AddIPv4CidrToStore(eniID,
			cidr28(t, "10."+strconv.Itoa(networkCard)+"."+strconv.Itoa(i)+".0/28"), true))
	}
	return ds
}

// dsEmpty builds a datastore for a card with no ENIs at all.
func dsEmpty(t *testing.T, networkCard int) *datastore.DataStore {
	t.Helper()
	return datastore.NewDataStore(log, datastore.NullCheckpoint{}, false, networkCard)
}

func ctxWith(m *testMocks, stores ...*datastore.DataStore) *IPAMContext {
	return &IPAMContext{
		awsClient:    m.awsutils,
		maxIPsPerENI: 9,
		maxENI:       3,
		// IP_COOLDOWN_PERIOD's default, so the hold-down is 60s as in production.
		ipCooldown:      30 * time.Second,
		dataStoreAccess: &datastore.DataStoreAccess{DataStores: stores},
	}
}

// Nothing a pod ADD records can reach /metrics unless the registry the endpoint serves is
// the very object this context writes to. Comparing what each reports would not catch a
// mismatch, because a registry nobody writes to reports nothing either way.
func TestTheRegisteredRegistryIsTheOneWeRecordInto(t *testing.T) {
	var handed *eksinsight.Registry
	origEks, origProm, origFlag := registerEksInsight, registerPrometheus, prometheusRegistered
	t.Cleanup(func() {
		registerEksInsight, registerPrometheus, prometheusRegistered = origEks, origProm, origFlag
	})
	registerEksInsight = func(r *eksinsight.Registry) { handed = r }
	registerPrometheus = func() {}
	prometheusRegistered = false

	c := &IPAMContext{}
	c.eksInsights = eksinsight.NewRegistry(eksinsight.DefaultMaxSubnets, refusalGap, time.Now)
	prometheusRegister(c.eksInsights)

	assert.Same(t, c.eksInsights, handed)
}

func TestTheRefusedSubnetIsReported(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()

	ctx := ctxWith(m, dsWith(t, 0, subnetA, 0))
	clk := withInsights(ctx)
	refuse(ctx, subnetA)
	s := &server{ipamContext: ctx}

	keepFailing(s, clk, 0)

	assert.Equal(t, []string{subnetA}, published(t, ctx))
}

// Without a refusal there is no evidence any subnet is at fault, so nothing is reported.
// This covers max-pods over-commit, addresses in cooldown, a cordoned node, throttling and
// a missing IAM permission, none of which leave a refusal behind.
func TestNothingIsReportedWithoutARefusal(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()

	ctx := ctxWith(m, dsWith(t, 0, subnetA, 0))
	clk := withInsights(ctx)
	s := &server{ipamContext: ctx}

	keepFailing(s, clk, 0)

	assert.Empty(t, published(t, ctx))
}

// Every subnet ipamd was refused for this card is reported, whether or not an ENI already
// sits in it: a refused creation attempt is a subnet the card could not grow into, so adding
// capacity there would start pods.
func TestEverySubnetRefusedForTheCardIsReported(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()

	ctx := ctxWith(m, dsWith(t, 0, subnetA, 0))
	clk := withInsights(ctx)
	refuse(ctx, subnetA, subnetC)
	s := &server{ipamContext: ctx}

	keepFailing(s, clk, 0)

	assert.ElementsMatch(t, []string{subnetA, subnetC}, published(t, ctx))
}

// A full ENI is never asked for addresses, so its subnet has no refusal and is not named.
func TestAFullENIsSubnetIsNotReported(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()

	ds := dsWith(t, 0, subnetA, 9)
	require.NoError(t, ds.AddENI("eni-roomy", 2, false, false, false, 0, subnetB))
	ctx := ctxWith(m, ds)
	clk := withInsights(ctx)
	refuse(ctx, subnetB)
	s := &server{ipamContext: ctx}

	keepFailing(s, clk, 0)

	assert.Equal(t, []string{subnetB}, published(t, ctx))
}

// A pod needing an address from every card fails if one card is short. The cards that did
// supply an address are not named.
func TestOnlyTheStarvedCardsSubnetIsReported(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()

	ctx := ctxWith(m, dsWith(t, 0, subnetA, 5), dsWith(t, 1, subnetB, 0))
	clk := withInsights(ctx)
	refuseCard(ctx, 0, subnetA)
	refuseCard(ctx, 1, subnetB)
	s := &server{ipamContext: ctx}

	keepFailing(s, clk, 1)

	assert.Equal(t, []string{subnetB}, published(t, ctx))
}

// A card whose ENIs are all full has no alternative, so the subnet it could not grow into is
// reported even though no ENI sits in it yet.
func TestAFullCardReportsTheSubnetItCouldNotGrowInto(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()

	ctx := ctxWith(m, dsWith(t, 0, subnetA, 9))
	clk := withInsights(ctx)
	refuse(ctx, subnetB)
	s := &server{ipamContext: ctx}

	keepFailing(s, clk, 0)

	assert.Equal(t, []string{subnetB}, published(t, ctx),
		"subnet A is full rather than short, so B is the subnet to act on")
}

// In prefix delegation mode room is counted in prefixes, so the prefix limit is what decides
// whether the card could still have grown.
func TestAFullCardInPrefixDelegationModeNamesTheRefusedSubnet(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()

	ctx := ctxWith(m, dsWithPrefixes(t, 0, subnetA, 1))
	ctx.enablePrefixDelegation = true
	ctx.maxPrefixesPerENI = 1
	clk := withInsights(ctx)
	refuse(ctx, subnetB)
	s := &server{ipamContext: ctx}

	keepFailing(s, clk, 0)

	assert.Equal(t, []string{subnetB}, published(t, ctx),
		"one prefix fills the ENI, so the card could only have grown with a new ENI")
}

// While an ENI can still take more addresses, a pod failure is not evidence that the subnet
// a new ENI would have gone to is at fault.
func TestACardWithRoomNamesNothingItDoesNotUse(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()

	ctx := ctxWith(m, dsWith(t, 0, subnetA, 5))
	clk := withInsights(ctx)
	refuse(ctx, subnetB)
	s := &server{ipamContext: ctx}

	keepFailing(s, clk, 0)

	assert.Empty(t, published(t, ctx))
}

// Without custom networking the primary ENI serves pod IPs, so its remaining room counts
// and a card holding only a roomy primary has not run out of ways to grow.
func TestARoomyPrimaryENICountsAsRoom(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()

	ctx := ctxWith(m, dsWithPrimary(t, 0, subnetA, 5))
	clk := withInsights(ctx)
	refuse(ctx, subnetB)
	s := &server{ipamContext: ctx}

	keepFailing(s, clk, 0)

	assert.Empty(t, published(t, ctx))
}

// A refusal earned while topping up one card's ENI must not be pinned on another card. A
// multi-NIC pod takes an address from card 0 and then fails on card 1, so only card 1 is
// starved, and card 1 never asked subnet A for anything.
func TestOneCardsTopUpRefusalIsNotBlamedOnAnother(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()

	ctx := ctxWith(m, dsWith(t, 0, subnetA, 5), dsWith(t, 1, subnetB, 9))
	clk := withInsights(ctx)
	refuseCard(ctx, 0, subnetA)
	s := &server{ipamContext: ctx}

	keepFailing(s, clk, 1)

	assert.Empty(t, published(t, ctx),
		"card 1 is full with nothing refused of its own, so no subnet is at fault")
}

// A refusal belongs to the card ipamd was growing when it earned it, so a card with nothing
// refused of its own reports nothing even while another card is stuck.
func TestACreationRefusalBelongsToTheCardItWasEarnedOn(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()

	ctx := ctxWith(m, dsWith(t, 0, subnetA, 5), dsWith(t, 1, subnetB, 9))
	clk := withInsights(ctx)
	refuseCard(ctx, 1, subnetB)
	s := &server{ipamContext: ctx}

	keepFailing(s, clk, 1)

	assert.Equal(t, []string{subnetB}, published(t, ctx))
}

// One starved card having no evidence must not silence another that does.
func TestACardWithNoEvidenceDoesNotSilenceTheOthers(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()

	ctx := ctxWith(m, dsWith(t, 0, subnetA, 0), dsWith(t, 1, subnetB, 0))
	clk := withInsights(ctx)
	refuseCard(ctx, 1, subnetB)
	s := &server{ipamContext: ctx}

	keepFailing(s, clk, 0, 1)

	assert.Equal(t, []string{subnetB}, published(t, ctx),
		"card 0 has nothing refused, card 1 does")
}

// The hold-down comes from the cooldown ipamd cached at startup, so a longer cooldown means
// a longer run of failures before anything is published.
func TestTheCachedCooldownDrivesTheHoldDown(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()

	ctx := ctxWith(m, dsWith(t, 0, subnetA, 0))
	ctx.ipCooldown = 60 * time.Second // so the hold-down is 120s rather than the 60s floor
	clk := withInsights(ctx)
	refuse(ctx, subnetA)
	s := &server{ipamContext: ctx}

	keepFailing(s, clk, 0)
	assert.Empty(t, published(t, ctx), "80s of failures does not serve a 120s hold-down")

	keepFailing(s, clk, 0)
	assert.Equal(t, []string{subnetA}, published(t, ctx))
}

// A card with no ENIs has no subnets to narrow by, so every refused subnet is named. The
// card could not get even its first ENI, which is the most exhausted state.
func TestACardWithNoENIsNamesTheRefusedSubnets(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()

	ctx := ctxWith(m, dsWith(t, 0, subnetA, 5), dsEmpty(t, 1))
	clk := withInsights(ctx)
	refuseCard(ctx, 1, subnetB)
	s := &server{ipamContext: ctx}

	keepFailing(s, clk, 1)

	assert.Equal(t, []string{subnetB}, published(t, ctx))
}

// Under custom networking the refused ENIConfig subnet is reported; the node's own subnet is
// not an alternative because the primary ENI does not serve pod addresses there.
func TestCustomNetworkingReportsTheRefusedSubnet(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()

	ctx := ctxWith(m, dsWithPrimary(t, 0, subnetA, 0))
	ctx.useCustomNetworking = true
	clk := withInsights(ctx)
	refuse(ctx, subnetB)
	s := &server{ipamContext: ctx}

	keepFailing(s, clk, 0)

	assert.Equal(t, []string{subnetB}, published(t, ctx),
		"the configured subnet is named even though no ENI sits in it")
}

// Growing the card clears everything it was refused, so nothing is reported.
func TestGrowingTheCardStopsItBeingReported(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()

	ctx := ctxWith(m, dsWith(t, 0, subnetA, 0))
	clk := withInsights(ctx)
	refuse(ctx, subnetA)
	s := &server{ipamContext: ctx}

	keepFailing(s, clk, 0)
	require.Equal(t, []string{subnetA}, published(t, ctx))

	ctx.eksRefusals.Cleared(0)
	keepFailing(s, clk, 0)

	assert.Empty(t, published(t, ctx))
}

// addENIInSubnet attaches another ENI, in a different subnet, to the same card.
func addENIInSubnet(t *testing.T, ds *datastore.DataStore, eniID, subnet string, deviceNumber, n int) {
	t.Helper()
	require.NoError(t, ds.AddENI(eniID, deviceNumber, false, false, false, 0, subnet))
	for i := 0; i < n; i++ {
		require.NoError(t, ds.AddIPv4CidrToStore(eniID,
			cidr32(t, "10.9."+strconv.Itoa(deviceNumber)+"."+strconv.Itoa(i+1)+"/32"), false))
	}
}

// A card holding an ENI in a full subnet and another in a healthy one names nothing: every
// top-up on the stuck ENI keeps its refusal fresh, but the healthy subnet can still serve pods.
func TestAHealthyAlternativeSuppressesTheRefusedSubnet(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()

	ds := dsWith(t, 0, subnetA, 3)
	addENIInSubnet(t, ds, "eni-healthy", subnetB, 2, 3)
	ctx := ctxWith(m, ds)
	clk := withInsights(ctx)
	refuse(ctx, subnetA)
	s := &server{ipamContext: ctx}

	keepFailing(s, clk, 0)

	assert.Empty(t, published(t, ctx),
		"subnetB can still serve pods, so subnetA is not what stopped this one")
}

// Once the alternative is refused too, the card has nothing left and both are named.
func TestBothAreNamedOnceTheAlternativeIsRefusedToo(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()

	ds := dsWith(t, 0, subnetA, 3)
	addENIInSubnet(t, ds, "eni-healthy", subnetB, 2, 3)
	ctx := ctxWith(m, ds)
	clk := withInsights(ctx)
	refuse(ctx, subnetA, subnetB)
	s := &server{ipamContext: ctx}

	keepFailing(s, clk, 0)

	assert.ElementsMatch(t, []string{subnetA, subnetB}, published(t, ctx))
}

// Under custom networking the card's own un-refused subnet is not an alternative.
func TestCustomNetworkingIgnoresAnUnrefusedOwnSubnet(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()

	ctx := ctxWith(m, dsWithPrimary(t, 0, subnetA, 3))
	ctx.useCustomNetworking = true
	clk := withInsights(ctx)
	refuse(ctx, subnetB)
	s := &server{ipamContext: ctx}

	keepFailing(s, clk, 0)

	assert.Equal(t, []string{subnetB}, published(t, ctx),
		"the ENIConfig subnet is named even though the card's own subnet was never refused")
}

// A top-up refusal on the card's own subnet and a creation refusal elsewhere are both
// blocking it, so both are reported. Reporting only the subnet an ENI already sits in would
// send the customer to one of two subnets they need to fix.
func TestATopUpAndACreationRefusalAreBothReported(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()

	ctx := ctxWith(m, dsWith(t, 0, subnetA, 0))
	clk := withInsights(ctx)
	refuseCard(ctx, 0, subnetA)
	refuseCard(ctx, 0, subnetC)
	s := &server{ipamContext: ctx}

	keepFailing(s, clk, 0)

	assert.ElementsMatch(t, []string{subnetA, subnetC}, published(t, ctx))
}

// A refusal that a later success cleared is not reported, even once the card runs out of room
// again. The ENI limit, not the subnet, is what blocks it then.
func TestASubnetClearedByAGrowthIsNotReportedLater(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()

	ctx := ctxWith(m, dsWith(t, 0, subnetA, 9))
	clk := withInsights(ctx)
	refuseCard(ctx, 0, subnetB)
	ctx.eksRefusals.Cleared(0)
	s := &server{ipamContext: ctx}

	keepFailing(s, clk, 0)

	assert.Empty(t, published(t, ctx),
		"ipamd grew the card after being refused in B, so B is not what stops pods now")
}

// A starved card with no datastore is skipped rather than dereferenced. GetDataStore returns
// nil for a card it holds no store for, and the pool manager and the ADD path read the stores
// independently, so a card can be reported starved and have no store by the time this runs.
func TestAStarvedCardWithNoDatastoreIsSkipped(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()

	ctx := ctxWith(m, dsWith(t, 1, subnetB, 0))
	clk := withInsights(ctx)
	refuseCard(ctx, 0, subnetA)
	refuseCard(ctx, 1, subnetB)
	s := &server{ipamContext: ctx}

	assert.NotPanics(t, func() { keepFailing(s, clk, 0, 1) })
	assert.Equal(t, []string{subnetB}, published(t, ctx),
		"card 0 has no store to judge room with, so only card 1 is reported")
}
