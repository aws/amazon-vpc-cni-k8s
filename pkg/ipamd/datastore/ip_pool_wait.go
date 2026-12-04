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
type quietLogger struct {
	logger.Logger
}

func (quietLogger) Debugf(string, ...interface{}) {}

func (quietLogger) Debug(string) {}

// AssignPodIPAddressWithBoundedWait assigns ipsRequired addresses to a sandbox, waiting up to
// waitPeriod for the datastores to refill, and returns the addresses and the attempt count.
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
