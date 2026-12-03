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
	"time"

	"k8s.io/apimachinery/pkg/util/wait"

	"github.com/aws/amazon-vpc-cni-k8s/pkg/utils/logger"
)

const (
	// ipAssignmentPollInterval is how often a bounded wait re-runs the assignment.
	ipAssignmentPollInterval = 250 * time.Millisecond

	// ipAssignmentPollJitter spreads the retries of concurrent waiters so they do
	// not all take the datastore lock on the same tick.
	ipAssignmentPollJitter = 0.2
)

// AssignedIP is one pod address assigned from one network card's datastore.
type AssignedIP struct {
	IPv4Address  string
	IPv6Address  string
	DeviceNumber int
	RouteTableID int
	NetworkCard  int
}

// quietLogger forwards every level except Debug, which it drops.
//
// A failed IPv4 assignment writes a pool-stats line, a per-CIDR line and a
// per-ENI line, and the default log level is Debug. A bounded wait re-runs that
// assignment on every poll tick, so logging each retry in full multiplies those
// lines by the number of ticks the wait lasts. Warn and above still reach the
// log, so a retry that takes an address and then fails to persist it reports it.
type quietLogger struct {
	logger.Logger
}

func (quietLogger) Debugf(string, ...interface{}) {}

func (quietLogger) Debug(string) {}

// AssignPodIPAddressWithBoundedWait assigns ipsRequired addresses to a sandbox,
// taking one address from each network card's datastore in turn. When every
// datastore reports ErrNoAvailableIPInDataStore it retries until waitPeriod
// elapses or ctx ends, so a pod that arrives before the warm pool has refilled
// is served rather than failed.
//
// The period bounds the whole request, not each network card: a pod needing one
// address waits one period however many network cards the node manages.
//
// It is a sibling of AssignPodIPAddress and calls it in a loop rather than
// reimplementing it. That altitude is deliberate. AssignPodIPAddress itself
// takes no lock and the leaf assign functions take and release it per attempt,
// so the datastore lock is free for the whole of every sleep and the
// unassignments that can satisfy the wait proceed while a caller waits. A wait
// inside AssignPodIPv4Address would hold the lock under its deferred unlock for
// the whole body and deadlock against the very operations it waits for.
//
// It returns the addresses assigned and the number of attempts made.
func (dsa *DataStoreAccess) AssignPodIPAddressWithBoundedWait(ctx context.Context, ipamKey IPAMKey,
	ipamMetadata IPAMMetadata, isIPv4Enabled bool, isIPv6Enabled bool, ipsRequired int,
	waitPeriod time.Duration) ([]AssignedIP, int, error) {

	assigned, err := dsa.assignPodIPAddresses(ipamKey, ipamMetadata, isIPv4Enabled, isIPv6Enabled, ipsRequired, false)
	if err != ErrNoAvailableIPInDataStore || waitPeriod <= 0 {
		return assigned, 1, err
	}

	timeout := time.NewTimer(waitPeriod)
	defer timeout.Stop()

	for attempts := 1; ; {
		retry := time.NewTimer(wait.Jitter(ipAssignmentPollInterval, ipAssignmentPollJitter))

		select {
		case <-ctx.Done():
			retry.Stop()
			return assigned, attempts, err

		case <-timeout.C:
			retry.Stop()
			return assigned, attempts, err

		case <-retry.C:
			attempts++
			retryAssigned, retryErr := dsa.assignPodIPAddresses(ipamKey, ipamMetadata,
				isIPv4Enabled, isIPv6Enabled, ipsRequired, true)
			if retryErr == ErrNoAvailableIPInDataStore {
				continue
			}
			return retryAssigned, attempts, retryErr
		}
	}
}

// assignPodIPAddresses makes one pass over the network cards. retry suppresses
// the diagnostics an earlier identical pass has already written.
func (dsa *DataStoreAccess) assignPodIPAddresses(ipamKey IPAMKey, ipamMetadata IPAMMetadata,
	isIPv4Enabled bool, isIPv6Enabled bool, ipsRequired int, retry bool) ([]AssignedIP, error) {

	assigned := make([]AssignedIP, 0, ipsRequired)
	lastCard := len(dsa.DataStores) - 1

	for _, ds := range dsa.DataStores {
		if len(assigned) == ipsRequired {
			break
		}

		log := ds.log
		if retry {
			log = quietLogger{Logger: ds.log}
		}

		networkCard := ds.GetNetworkCard()
		ipv4Addr, ipv6Addr, deviceNumber, routeTableID, err := ds.assignPodIPAddress(ipamKey, ipamMetadata,
			isIPv4Enabled, isIPv6Enabled, log)
		if err != nil {
			if !retry {
				log.Warnf("Failed to assign IPs from network card %d: %v", networkCard, err)
			}
			// Keep looking through the other datastores while the pod needs only one
			// address. Report the exhaustion once the last datastore has also come
			// up empty.
			if err == ErrNoAvailableIPInDataStore && ipsRequired == 1 && networkCard != lastCard {
				continue
			}
			return assigned, err
		}

		assigned = append(assigned, AssignedIP{
			IPv4Address:  ipv4Addr,
			IPv6Address:  ipv6Addr,
			DeviceNumber: deviceNumber,
			RouteTableID: routeTableID,
			NetworkCard:  networkCard,
		})
	}

	return assigned, nil
}
