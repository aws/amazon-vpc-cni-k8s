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

package ipamd

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	ec2types "github.com/aws/aws-sdk-go-v2/service/ec2/types"
	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"

	"github.com/aws/amazon-vpc-cni-k8s/pkg/awsutils"
	"github.com/aws/amazon-vpc-cni-k8s/pkg/ipamd/datastore"
	"github.com/aws/amazon-vpc-cni-k8s/pkg/networkutils"
)

const trunkENIPrimaryIP = "10.10.20.5"

func newTrunkSetupContext(m *testMocks, useSubnetDiscovery bool) *IPAMContext {
	c := &IPAMContext{
		awsClient:          m.awsutils,
		networkClient:      m.network,
		primaryIP:          make(map[string]string),
		maxENI:             4,
		numNetworkCards:    1,
		enableIPv4:         true,
		useSubnetDiscovery: useSubnetDiscovery,
	}
	c.dataStoreAccess = testDatastore()
	return c
}

func trunkENIMetadata() awsutils.ENIMetadata {
	primary := true
	addr := trunkENIPrimaryIP
	return awsutils.ENIMetadata{
		ENIID:          secENIid,
		MAC:            secMAC,
		DeviceNumber:   secDevice,
		SubnetIPv4CIDR: secSubnet,
		SubnetID:       "subnet-trunk",
		NetworkCard:    defaultNetworkCard,
		IPv4Addresses:  []ec2types.NetworkInterfacePrivateIpAddress{{PrivateIpAddress: &addr, Primary: &primary}},
	}
}

func expectTrunkRouteTable(m *testMocks, c *IPAMContext) int {
	rt := networkutils.CalculateRouteTableId(secDevice, 0)
	m.awsutils.EXPECT().GetPrimaryENI().Return(primaryENIid).AnyTimes()
	m.network.EXPECT().GetRouteTableNumberForENI(defaultNetworkCard, trunkENIPrimaryIP, secDevice, c.maxENI, false).Return(rt, false, nil)
	return rt
}

// AddNetwork admits a pod ENI request as soon as GetTrunkENI() is non-empty, so the trunk must not
// be visible there until SetupENINetwork has raised its MTU and brought it up. Otherwise a branch
// VLAN can be created on a 1500 MTU trunk and is stranded there (#3925).
func TestSetupENI_TrunkNotPublishedUntilNetworkConfigured(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()
	c := newTrunkSetupContext(m, false)
	eni := trunkENIMetadata()
	rt := expectTrunkRouteTable(m, c)

	ds := c.dataStoreAccess.GetDataStore(defaultNetworkCard)
	m.network.EXPECT().SetupENINetwork(trunkENIPrimaryIP, secMAC, defaultNetworkCard, secSubnet, c.maxENI, true, rt, false).
		DoAndReturn(func(string, string, int, string, int, bool, int, bool) error {
			assert.Empty(t, ds.GetTrunkENI(), "trunk ENI must not be visible to AddNetwork while its link is being configured")
			_, inDatastore := ds.GetENIInfos().ENIs[secENIid]
			assert.False(t, inDatastore, "trunk ENI must not be in the datastore while its link is being configured")
			return nil
		})

	err := c.setupENI(context.Background(), eni.ENIID, eni, true, false)
	assert.NoError(t, err)
	assert.Equal(t, secENIid, ds.GetTrunkENI())
	assert.Equal(t, trunkENIPrimaryIP, c.primaryIP[secENIid])
}

func TestSetupENI_TrunkNotPublishedWhenNetworkSetupFails(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()
	c := newTrunkSetupContext(m, false)
	eni := trunkENIMetadata()
	rt := expectTrunkRouteTable(m, c)

	m.network.EXPECT().SetupENINetwork(trunkENIPrimaryIP, secMAC, defaultNetworkCard, secSubnet, c.maxENI, true, rt, false).
		Return(errors.New("simulated setup failure"))

	err := c.setupENI(context.Background(), eni.ENIID, eni, true, false)
	assert.Error(t, err)
	ds := c.dataStoreAccess.GetDataStore(defaultNetworkCard)
	assert.Empty(t, ds.GetTrunkENI())
	_, inDatastore := ds.GetENIInfos().ENIs[secENIid]
	assert.False(t, inDatastore)
	_, hasPrimaryIP := c.primaryIP[secENIid]
	assert.False(t, hasPrimaryIP)
}

// A trunk holds no pod IPs, so it is not checked against subnet exclusion. The mock fails the
// test on any IsSubnetExcluded call.
func TestSetupENI_TrunkSkipsSubnetExclusionCheck(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()
	c := newTrunkSetupContext(m, true)
	eni := trunkENIMetadata()
	rt := expectTrunkRouteTable(m, c)

	m.network.EXPECT().SetupENINetwork(trunkENIPrimaryIP, secMAC, defaultNetworkCard, secSubnet, c.maxENI, true, rt, false).Return(nil)

	err := c.setupENI(context.Background(), eni.ENIID, eni, true, false)
	assert.NoError(t, err)
	assert.Equal(t, secENIid, c.dataStoreAccess.GetDataStore(defaultNetworkCard).GetTrunkENI())
}

// While the node has no trunk ENI, reconcile also runs within the interval. It must find a new trunk ENI then, but not
// touch an IP or prefix of a known ENI that was freed, assigned again and given to a pod within ipReconcileCooldown.
// The mock fails the test on any GetIPv4sFromEC2 or GetIPv4PrefixesFromEC2 call within the interval.
func TestNodeIPPoolReconcile_WithinIntervalOnlyAddsNewENIs(t *testing.T) {
	for _, isPrefix := range []bool{false, true} {
		name := "secondary IP"
		if isPrefix {
			name = "prefix"
		}
		t.Run(name, func(t *testing.T) {
			m := setup(t)
			defer m.ctrl.Finish()
			ctx := context.Background()
			c := newTrunkSetupContext(m, false)
			c.enablePodENI = true
			c.unmanagedENI = make([]int, 1)
			c.primaryIP[primaryENIid] = ipaddr01
			c.reconcileCooldownCache.cache = make(map[string]time.Time)

			empty := awsutils.ENIMetadata{ENIID: primaryENIid, MAC: primaryMAC, DeviceNumber: primaryDevice, SubnetIPv4CIDR: primarySubnet,
				IPv4Addresses: []ec2types.NetworkInterfacePrivateIpAddress{{PrivateIpAddress: aws.String(ipaddr01), Primary: aws.Bool(true)}}}
			inUse := empty
			cidr := net.IPNet{IP: net.ParseIP(ipaddr02), Mask: net.IPv4Mask(255, 255, 255, 255)}
			if isPrefix {
				c.dataStoreAccess = testDatastorewithPrefix()
				_, prefix, err := net.ParseCIDR(prefix01)
				assert.NoError(t, err)
				cidr = *prefix
				inUse.IPv4Prefixes = []ec2types.Ipv4PrefixSpecification{{Ipv4Prefix: aws.String(prefix01)}}
			} else {
				inUse.IPv4Addresses = append(inUse.IPv4Addresses[:1:1], ec2types.NetworkInterfacePrivateIpAddress{PrivateIpAddress: aws.String(ipaddr02), Primary: aws.Bool(false)})
			}
			trunk := trunkENIMetadata()
			m.awsutils.EXPECT().IsUnmanagedENI(gomock.Any()).Return(false).AnyTimes()
			m.awsutils.EXPECT().IsUnmanagedNIC(defaultNetworkCard).Return(false).AnyTimes()
			m.awsutils.EXPECT().SetUnmanagedNetworkCards(gomock.Any()).AnyTimes()
			m.awsutils.EXPECT().IsEfaOnlyENI(defaultNetworkCard, gomock.Any()).Return(false).AnyTimes()

			// The CIDR is freed, assigned again and given to a pod
			ds := c.dataStoreAccess.GetDataStore(defaultNetworkCard)
			assert.NoError(t, ds.AddENI(primaryENIid, primaryDevice, true, false, false, 0, ""))
			m.awsutils.EXPECT().DeallocPrefixAddresses(gomock.Any(), primaryENIid, gomock.Any()).Return(nil)
			m.awsutils.EXPECT().DeallocIPAddresses(gomock.Any(), primaryENIid, gomock.Any()).Return(nil)
			c.DeallocCidrs(ctx, primaryENIid, []datastore.CidrInfo{{Cidr: cidr, IsPrefix: isPrefix}})
			c.addENIsecondaryIPsToDataStore(inUse.IPv4Addresses, primaryENIid, defaultNetworkCard)
			c.addENIv4prefixesToDataStore(inUse.IPv4Prefixes, primaryENIid, defaultNetworkCard)
			_, _, _, err := ds.AssignPodIPv4Address(datastore.IPAMKey{NetworkName: "net0", ContainerID: "sandbox-1", IfName: "eth0"},
				datastore.IPAMMetadata{K8SPodNamespace: "default", K8SPodName: "sample-pod"})
			assert.NoError(t, err)
			lastAction := time.Now()
			c.lastNodeIPPoolAction = lastAction

			// IMDS lists the CIDR, then a stale IMDS does not
			for _, eni := range []awsutils.ENIMetadata{inUse, empty} {
				m.awsutils.EXPECT().GetAttachedENIs().Return([]awsutils.ENIMetadata{eni}, nil)
				c.nodeIPPoolReconcile(ctx, nodeIPPoolReconcileInterval)
				assert.Equal(t, 1, ds.GetIPStats(ipV4AddrFamily).AssignedIPs)
			}

			// The trunk ENI is attached
			both := []awsutils.ENIMetadata{inUse, trunk}
			m.awsutils.EXPECT().GetAttachedENIs().Return(both, nil)
			m.awsutils.EXPECT().DescribeAllENIs(gomock.Any()).Return(awsutils.DescribeAllENIsResult{ENIMetadata: both, TrunkENI: trunk.ENIID,
				EFAOnlyENIByNetworkCard: []string{""}, ENIsByNetworkCard: [][]string{{primaryENIid, trunk.ENIID}}}, nil)
			rt := expectTrunkRouteTable(m, c)
			m.network.EXPECT().SetupENINetwork(trunkENIPrimaryIP, secMAC, defaultNetworkCard, secSubnet, c.maxENI, true, rt, false).Return(nil)
			c.nodeIPPoolReconcile(ctx, nodeIPPoolReconcileInterval)
			assert.Equal(t, trunk.ENIID, ds.GetTrunkENI())
			assert.Equal(t, 1, ds.GetIPStats(ipV4AddrFamily).AssignedIPs)
			assert.Equal(t, lastAction, c.lastNodeIPPoolAction, "the full reconcile must not be delayed")

			// After the interval, a CIDR that EC2 does not have on the ENI is removed
			c.lastNodeIPPoolAction = lastAction.Add(-2 * nodeIPPoolReconcileInterval)
			m.awsutils.EXPECT().GetAttachedENIs().Return([]awsutils.ENIMetadata{empty, trunk}, nil)
			m.awsutils.EXPECT().GetIPv4sFromEC2(gomock.Any(), primaryENIid).Return(empty.IPv4Addresses, nil).AnyTimes()
			m.awsutils.EXPECT().GetIPv4PrefixesFromEC2(gomock.Any(), primaryENIid).Return(nil, nil).AnyTimes()
			c.nodeIPPoolReconcile(ctx, nodeIPPoolReconcileInterval)
			assert.Equal(t, 0, ds.GetIPStats(ipV4AddrFamily).TotalIPs)
			assert.True(t, c.lastNodeIPPoolAction.After(lastAction))
		})
	}
}
