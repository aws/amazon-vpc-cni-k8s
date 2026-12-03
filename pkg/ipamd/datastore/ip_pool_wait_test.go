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

package datastore

import (
	"context"
	"fmt"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aws/amazon-vpc-cni-k8s/pkg/networkutils"
	"github.com/aws/amazon-vpc-cni-k8s/pkg/utils/logger"
)

func newWaitTestAccess(t *testing.T, networkCards int) *DataStoreAccess {
	t.Helper()
	var stores []*DataStore
	for card := 0; card < networkCards; card++ {
		ds := NewDataStore(Testlog, NullCheckpoint{}, false, card)
		require.NoError(t, ds.AddENI(fmt.Sprintf("eni-%d", card), card, card == 0, false, false,
			networkutils.CalculateRouteTableId(card, card), ""))
		stores = append(stores, ds)
	}
	return &DataStoreAccess{DataStores: stores}
}

func addWaitTestIP(ds *DataStore, card, index int) error {
	return ds.AddIPv4CidrToStore(fmt.Sprintf("eni-%d", card), net.IPNet{
		IP:   net.ParseIP(fmt.Sprintf("10.%d.0.%d", card, index+2)),
		Mask: net.IPv4Mask(255, 255, 255, 255),
	}, false)
}

func waitTestKey(containerID string) IPAMKey {
	return IPAMKey{NetworkName: "net0", ContainerID: containerID, IfName: "eni"}
}

func TestBoundedWaitServedWithoutWaitingReportsOneAttempt(t *testing.T) {
	dsa := newWaitTestAccess(t, 1)
	require.NoError(t, addWaitTestIP(dsa.DataStores[0], 0, 0))

	assigned, attempts, err := dsa.AssignPodIPAddressWithBoundedWait(context.Background(),
		waitTestKey("cid"), IPAMMetadata{}, true, false, 1, 10*time.Second)

	require.NoError(t, err)
	require.Len(t, assigned, 1)
	assert.Equal(t, "10.0.0.2", assigned[0].IPv4Address)
	assert.Equal(t, 0, assigned[0].NetworkCard)
	assert.Equal(t, 1, attempts, "an address available on the first pass must not cost a retry")
}

func TestBoundedWaitCountsEveryAttemptItMakes(t *testing.T) {
	const period = 900 * time.Millisecond
	dsa := newWaitTestAccess(t, 1)

	start := time.Now()
	assigned, attempts, err := dsa.AssignPodIPAddressWithBoundedWait(context.Background(),
		waitTestKey("cid"), IPAMMetadata{}, true, false, 1, period)
	elapsed := time.Since(start)

	assert.Equal(t, ErrNoAvailableIPInDataStore, err)
	assert.Empty(t, assigned)
	assert.GreaterOrEqual(t, elapsed, period)
	assert.Greater(t, attempts, 1, "a wait that ran to the bound reported a single attempt")
	assert.Less(t, attempts, 2*int(period/ipAssignmentPollInterval)+2,
		"the attempt count must track the poll interval, got %d", attempts)
}

func TestBoundedWaitServedMidWaitReportsTheRetryThatServedIt(t *testing.T) {
	const arrival = 200 * time.Millisecond
	dsa := newWaitTestAccess(t, 1)

	go func() {
		time.Sleep(arrival)
		_ = addWaitTestIP(dsa.DataStores[0], 0, 0)
	}()

	assigned, attempts, err := dsa.AssignPodIPAddressWithBoundedWait(context.Background(),
		waitTestKey("cid"), IPAMMetadata{}, true, false, 1, 5*time.Second)

	require.NoError(t, err)
	require.Len(t, assigned, 1)
	assert.Greater(t, attempts, 1, "the address arrived mid-wait, so a retry must have served it")
}

func TestBoundedWaitStopsOnContextCancellation(t *testing.T) {
	const giveUpAfter = 200 * time.Millisecond
	const period = 10 * time.Second
	dsa := newWaitTestAccess(t, 1)

	ctx, cancel := context.WithTimeout(context.Background(), giveUpAfter)
	defer cancel()

	start := time.Now()
	_, _, err := dsa.AssignPodIPAddressWithBoundedWait(ctx, waitTestKey("cid"), IPAMMetadata{},
		true, false, 1, period)
	elapsed := time.Since(start)

	assert.Equal(t, ErrNoAvailableIPInDataStore, err)
	assert.GreaterOrEqual(t, elapsed, giveUpAfter)
	assert.Less(t, elapsed, period, "a cancelled wait ran to the bound, took %s", elapsed)
}

func TestBoundedWaitZeroPeriodRunsOnePass(t *testing.T) {
	dsa := newWaitTestAccess(t, 1)

	start := time.Now()
	_, attempts, err := dsa.AssignPodIPAddressWithBoundedWait(context.Background(),
		waitTestKey("cid"), IPAMMetadata{}, true, false, 1, 0)

	assert.Equal(t, ErrNoAvailableIPInDataStore, err)
	assert.Equal(t, 1, attempts)
	assert.Less(t, time.Since(start), ipAssignmentPollInterval,
		"a zero bound must return without sleeping")
}

func TestBoundedWaitDoesNotRetryANonExhaustionError(t *testing.T) {
	dsa := newWaitTestAccess(t, 1)

	start := time.Now()
	_, attempts, err := dsa.AssignPodIPAddressWithBoundedWait(context.Background(),
		waitTestKey("cid"), IPAMMetadata{}, false, true, 1, 5*time.Second)

	// Prefix delegation is off on this datastore, so the IPv6 path refuses with an
	// error that retrying cannot clear.
	require.Error(t, err)
	assert.NotEqual(t, ErrNoAvailableIPInDataStore, err)
	assert.Equal(t, 1, attempts)
	assert.Less(t, time.Since(start), ipAssignmentPollInterval)
}

func TestBoundedWaitBoundsTheRequestNotEachNetworkCard(t *testing.T) {
	const period = 700 * time.Millisecond
	dsa := newWaitTestAccess(t, 4)

	start := time.Now()
	_, _, err := dsa.AssignPodIPAddressWithBoundedWait(context.Background(),
		waitTestKey("cid"), IPAMMetadata{}, true, false, 1, period)
	elapsed := time.Since(start)

	assert.Equal(t, ErrNoAvailableIPInDataStore, err)
	assert.GreaterOrEqual(t, elapsed, period)
	assert.Less(t, elapsed, 2*period,
		"four empty network cards must cost one period, not four, took %s", elapsed)
}

func TestBoundedWaitRetryDoesNotDoubleAssignAServedCard(t *testing.T) {
	const arrival = 200 * time.Millisecond
	dsa := newWaitTestAccess(t, 2)
	require.NoError(t, addWaitTestIP(dsa.DataStores[0], 0, 0))
	// A spare on the first card, so a double assign has an address to consume and
	// would be caught rather than masked by an empty pool.
	require.NoError(t, addWaitTestIP(dsa.DataStores[0], 0, 1))

	go func() {
		time.Sleep(arrival)
		_ = addWaitTestIP(dsa.DataStores[1], 1, 0)
	}()

	assigned, attempts, err := dsa.AssignPodIPAddressWithBoundedWait(context.Background(),
		waitTestKey("cid"), IPAMMetadata{}, true, false, 2, 5*time.Second)

	require.NoError(t, err)
	require.Greater(t, attempts, 1, "the second card was already populated, so no retry ran")
	require.Len(t, assigned, 2)
	assert.Equal(t, 1, dsa.DataStores[0].GetIPStats("4").AssignedIPs,
		"the retried pass took a second address on the card it had already served")
}

// countingLogger counts the Debugf calls the assignment path makes.
type countingLogger struct {
	logger.Logger
	debugs int
}

func (c *countingLogger) Debugf(string, ...interface{}) { c.debugs++ }

func TestBoundedWaitRetriesDoNotRepeatTheDebugDiagnostic(t *testing.T) {
	const period = 900 * time.Millisecond
	counter := &countingLogger{Logger: Testlog}
	ds := NewDataStore(counter, NullCheckpoint{}, false, 0)
	require.NoError(t, ds.AddENI("eni-0", 0, true, false, false,
		networkutils.CalculateRouteTableId(0, 0), ""))
	dsa := &DataStoreAccess{DataStores: []*DataStore{ds}}
	before := counter.debugs

	_, attempts, err := dsa.AssignPodIPAddressWithBoundedWait(context.Background(),
		waitTestKey("cid"), IPAMMetadata{}, true, false, 1, period)

	assert.Equal(t, ErrNoAvailableIPInDataStore, err)
	require.Greater(t, attempts, 2, "the wait must have retried for this to mean anything")
	assert.LessOrEqual(t, counter.debugs-before, 2,
		"the retries repeated the diagnostic: %d debug lines over %d attempts",
		counter.debugs-before, attempts)
}
