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

package awsutils

import (
	"context"
	"errors"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	ec2types "github.com/aws/aws-sdk-go-v2/service/ec2/types"
	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The warning is noted at the refusal itself: createENI returns as soon as one subnet works and
// AllocENI then clears the card, so a subnet refused on the way to a working ENI has no other
// trace.

// ---------- the case the warning exists for ----------

// Discovery is refused in the first subnet and succeeds in the second. The attach clears the
// card's refusal; the warning survives.
func TestASubnetRefusedOnTheWayToAWorkingENIIsStillNoted(t *testing.T) {
	ctrl, mockEC2 := setup(t)
	defer ctrl.Finish()
	refusals := freshRefusals(t)

	subnets := &ec2.DescribeSubnetsOutput{
		Subnets: []ec2types.Subnet{cniTagged(eniConfigSubnet), cniTagged(secondSubnet)},
	}
	mockEC2.EXPECT().DescribeSubnets(gomock.Any(), gomock.Any(), gomock.Any()).Return(subnets, nil)
	// The first subnet is refused, the second supplies the ENI.
	mockEC2.EXPECT().CreateNetworkInterface(gomock.Any(), gomock.Any(), gomock.Any()).
		Return(nil, noAddresses())
	mockEC2.EXPECT().CreateNetworkInterface(gomock.Any(), gomock.Any(), gomock.Any()).
		Return(&ec2.CreateNetworkInterfaceOutput{
			NetworkInterface: &ec2types.NetworkInterface{NetworkInterfaceId: aws.String("eni-ok")},
		}, nil)

	cache := &EC2InstanceMetadataCache{
		ec2SVC:             mockEC2,
		instanceType:       "c5n.18xlarge",
		useSubnetDiscovery: true,
		subnetID:           subnetID,
		refusals:           refusals,
	}

	eniID, err := cache.createENI(context.Background(), nil, "", 5, 0)
	require.NoError(t, err)
	assert.Equal(t, "eni-ok", eniID)
	assert.Equal(t, []string{eniConfigSubnet}, refusals.TakeWarnings(),
		"the subnet that could not take the ENI is still worth reporting")
}

// The whole of AllocENI: a subnet refuses, the next one supplies the ENI, the ENI attaches and
// Cleared then empties the card. Only the warning is left to say the first subnet was short.
func TestAWarningSurvivesAllocENIClearingTheCard(t *testing.T) {
	ctrl, mockEC2 := setup(t)
	defer ctrl.Finish()
	refusals := freshRefusals(t)

	subnets := &ec2.DescribeSubnetsOutput{
		Subnets: []ec2types.Subnet{cniTagged(eniConfigSubnet), cniTagged(secondSubnet)},
	}
	mockEC2.EXPECT().DescribeSubnets(gomock.Any(), gomock.Any(), gomock.Any()).Return(subnets, nil)
	mockEC2.EXPECT().CreateNetworkInterface(gomock.Any(), gomock.Any(), gomock.Any()).
		Return(nil, noAddresses())
	mockEC2.EXPECT().CreateNetworkInterface(gomock.Any(), gomock.Any(), gomock.Any()).
		Return(&ec2.CreateNetworkInterfaceOutput{
			NetworkInterface: &ec2types.NetworkInterface{NetworkInterfaceId: aws.String("eni-ok")},
		}, nil)

	// attachENI picks a free device number off the instance, then attaches.
	inUse := int32(0)
	mockEC2.EXPECT().DescribeInstances(gomock.Any(), gomock.Any(), gomock.Any()).Return(
		&ec2.DescribeInstancesOutput{Reservations: []ec2types.Reservation{{Instances: []ec2types.Instance{{
			NetworkInterfaces: []ec2types.InstanceNetworkInterface{{
				Attachment: &ec2types.InstanceNetworkInterfaceAttachment{DeviceIndex: &inUse},
			}},
		}}}}}, nil)
	mockEC2.EXPECT().AttachNetworkInterface(gomock.Any(), gomock.Any(), gomock.Any()).
		Return(&ec2.AttachNetworkInterfaceOutput{AttachmentId: aws.String("eni-attach-1")}, nil)
	mockEC2.EXPECT().ModifyNetworkInterfaceAttribute(gomock.Any(), gomock.Any(), gomock.Any()).
		Return(nil, nil)

	cache := &EC2InstanceMetadataCache{
		ec2SVC:             mockEC2,
		imds:               TypedIMDS{testMetadata(nil)},
		instanceType:       "c5n.18xlarge",
		useSubnetDiscovery: true,
		subnetID:           subnetID,
		refusals:           refusals,
	}

	eniID, err := cache.AllocENI(context.Background(), nil, "", 5, 0)
	require.NoError(t, err)
	require.Equal(t, "eni-ok", eniID)

	assert.Empty(t, refusals.Recent(0), "the card got its ENI, so nothing is blocking it")
	assert.Equal(t, []string{eniConfigSubnet}, refusals.TakeWarnings(),
		"the subnet that could not take the ENI is still worth reporting")
}

func TestClearingTheCardLeavesTheWarning(t *testing.T) {
	refusals := freshRefusals(t)
	refusals.RefusedCardIf(noAddresses(), 0, eniConfigSubnet)
	refusals.RefusedAddAsWarningIf(noAddresses(), eniConfigSubnet)

	refusals.Cleared(0)

	assert.Empty(t, refusals.Recent(0), "the card grew, so nothing is blocking it")
	assert.Equal(t, []string{eniConfigSubnet}, refusals.TakeWarnings(), "the subnet is still low")
}

// ---------- every note site ----------

func TestEverySubnetTriedDuringDiscoveryIsNotedAsAWarning(t *testing.T) {
	ctrl, mockEC2 := setup(t)
	defer ctrl.Finish()
	refusals := freshRefusals(t)

	subnets := &ec2.DescribeSubnetsOutput{
		Subnets: []ec2types.Subnet{cniTagged(eniConfigSubnet), cniTagged(secondSubnet)},
	}
	mockEC2.EXPECT().DescribeSubnets(gomock.Any(), gomock.Any(), gomock.Any()).Return(subnets, nil)
	mockEC2.EXPECT().CreateNetworkInterface(gomock.Any(), gomock.Any(), gomock.Any()).
		Return(nil, noAddresses()).Times(2)

	cache := &EC2InstanceMetadataCache{
		ec2SVC:             mockEC2,
		instanceType:       "c5n.18xlarge",
		useSubnetDiscovery: true,
		subnetID:           subnetID,
		refusals:           refusals,
	}

	_, err := cache.createENI(context.Background(), nil, "", 5, 0)
	require.Error(t, err)
	assert.ElementsMatch(t, []string{eniConfigSubnet, secondSubnet}, refusals.TakeWarnings())
}

func TestCustomNetworkingRefusalNotesTheENIConfigSubnetAsAWarning(t *testing.T) {
	ctrl, mockEC2 := setup(t)
	defer ctrl.Finish()
	refusals := freshRefusals(t)

	mockEC2.EXPECT().CreateNetworkInterface(gomock.Any(), gomock.Any(), gomock.Any()).
		Return(nil, noAddresses())

	cache := &EC2InstanceMetadataCache{
		ec2SVC:              mockEC2,
		instanceType:        "c5n.18xlarge",
		useCustomNetworking: true,
		subnetID:            subnetID,
		refusals:            refusals,
	}

	_, err := cache.createENI(context.Background(), nil, eniConfigSubnet, 5, 0)
	require.Error(t, err)
	assert.Equal(t, []string{eniConfigSubnet}, refusals.TakeWarnings(),
		"pods draw from the ENIConfig subnet, so that is the one that is low")
}

func TestNonDiscoveryRefusalNotesTheNodesOwnSubnetAsAWarning(t *testing.T) {
	ctrl, mockEC2 := setup(t)
	defer ctrl.Finish()
	refusals := freshRefusals(t)

	mockEC2.EXPECT().DescribeSubnets(gomock.Any(), gomock.Any(), gomock.Any()).
		Return(&ec2.DescribeSubnetsOutput{Subnets: []ec2types.Subnet{cniTagged(subnetID)}}, nil)
	mockEC2.EXPECT().CreateNetworkInterface(gomock.Any(), gomock.Any(), gomock.Any()).
		Return(nil, noAddresses())

	cache := &EC2InstanceMetadataCache{
		ec2SVC:             mockEC2,
		instanceType:       "c5n.18xlarge",
		useSubnetDiscovery: false,
		subnetID:           subnetID,
		refusals:           refusals,
	}

	_, err := cache.createENI(context.Background(), nil, "", 5, 0)
	require.Error(t, err)
	assert.Equal(t, []string{subnetID}, refusals.TakeWarnings())
}

func TestDiscoveryFallbackRefusalNotesTheNodesOwnSubnetAsAWarning(t *testing.T) {
	ctrl, mockEC2 := setup(t)
	defer ctrl.Finish()
	refusals := freshRefusals(t)

	// The first DescribeSubnets fails, so ipamd falls back to the node's own subnet. The
	// exclusion check describes it again.
	mockEC2.EXPECT().DescribeSubnets(gomock.Any(), gomock.Any(), gomock.Any()).
		Return(nil, errors.New("no permission"))
	mockEC2.EXPECT().DescribeSubnets(gomock.Any(), gomock.Any(), gomock.Any()).
		Return(&ec2.DescribeSubnetsOutput{Subnets: []ec2types.Subnet{cniTagged(subnetID)}}, nil)
	mockEC2.EXPECT().CreateNetworkInterface(gomock.Any(), gomock.Any(), gomock.Any()).
		Return(nil, noAddresses())

	cache := &EC2InstanceMetadataCache{
		ec2SVC:             mockEC2,
		instanceType:       "c5n.18xlarge",
		useSubnetDiscovery: true,
		subnetID:           subnetID,
		refusals:           refusals,
	}

	_, err := cache.createENI(context.Background(), nil, "", 5, 0)
	require.Error(t, err)
	assert.Equal(t, []string{subnetID}, refusals.TakeWarnings())
}

// ---------- what is not a warning ----------

func TestANonShortageCreateFailureIsNotAWarning(t *testing.T) {
	ctrl, mockEC2 := setup(t)
	defer ctrl.Finish()
	refusals := freshRefusals(t)

	mockEC2.EXPECT().CreateNetworkInterface(gomock.Any(), gomock.Any(), gomock.Any()).
		Return(nil, errors.New("throttled"))

	cache := &EC2InstanceMetadataCache{
		ec2SVC:              mockEC2,
		instanceType:        "c5n.18xlarge",
		useCustomNetworking: true,
		subnetID:            subnetID,
		refusals:            refusals,
	}

	_, err := cache.createENI(context.Background(), nil, eniConfigSubnet, 5, 0)
	require.Error(t, err)
	assert.Empty(t, refusals.TakeWarnings(), "a throttle says nothing about the subnet")
}

func TestACacheWithNoRecorderNotesNoWarnings(t *testing.T) {
	ctrl, mockEC2 := setup(t)
	defer ctrl.Finish()

	mockEC2.EXPECT().CreateNetworkInterface(gomock.Any(), gomock.Any(), gomock.Any()).
		Return(nil, noAddresses())

	cache := &EC2InstanceMetadataCache{
		ec2SVC:              mockEC2,
		instanceType:        "c5n.18xlarge",
		useCustomNetworking: true,
		subnetID:            subnetID,
	}

	assert.NotPanics(t, func() {
		_, err := cache.createENI(context.Background(), nil, eniConfigSubnet, 5, 0)
		require.Error(t, err)
	})
}
