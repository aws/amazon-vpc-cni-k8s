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
	"time"

	mock_ec2wrapper "github.com/aws/amazon-vpc-cni-k8s/pkg/ec2wrapper/mocks"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	ec2types "github.com/aws/aws-sdk-go-v2/service/ec2/types"
	"github.com/aws/smithy-go"
	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aws/amazon-vpc-cni-k8s/utils/eksinsight"
)

const (
	eniConfigSubnet = "subnet-0eee000000000001"
	secondSubnet    = "subnet-0fff000000000002"
)

// noAddresses is EC2 refusing because the subnet has no addresses left.
func noAddresses() error {
	return &smithy.GenericAPIError{Code: "InsufficientFreeAddressesInSubnet", Message: "test"}
}

// freshRefusals gives the test its own record, which is what New hands the cache in
// production.
func freshRefusals(t *testing.T) *eksinsight.Refusals {
	t.Helper()
	return eksinsight.NewRefusals(nil, 125*time.Second)
}

// cniTagged is a subnet the CNI is allowed to create ENIs in.
func cniTagged(id string) ec2types.Subnet {
	count := int32(100)
	return ec2types.Subnet{
		AvailableIpAddressCount: &count,
		SubnetId:                aws.String(id),
		Tags: []ec2types.Tag{{
			Key:   aws.String("kubernetes.io/role/cni"),
			Value: aws.String("1"),
		}},
	}
}

// Under custom networking the ENI goes in the ENIConfig subnet, so that is the subnet to
// note. The node's own subnet was never asked.
func TestCustomNetworkingRefusalNotesTheENIConfigSubnet(t *testing.T) {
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
	assert.Equal(t, []string{eniConfigSubnet}, refusals.Recent(0))
}

func TestCustomNetworkingCreateDoesNotClearBeforeAttach(t *testing.T) {
	ctrl, mockEC2 := setup(t)
	defer ctrl.Finish()
	refusals := freshRefusals(t)

	refusals.RefusedCardIf(noAddresses(), 0, eniConfigSubnet)
	require.Equal(t, []string{eniConfigSubnet}, refusals.Recent(0))

	created := ec2.CreateNetworkInterfaceOutput{
		NetworkInterface: &ec2types.NetworkInterface{NetworkInterfaceId: aws.String(eniID)},
	}
	mockEC2.EXPECT().CreateNetworkInterface(gomock.Any(), gomock.Any(), gomock.Any()).
		Return(&created, nil)

	cache := &EC2InstanceMetadataCache{
		ec2SVC:              mockEC2,
		instanceType:        "c5n.18xlarge",
		useCustomNetworking: true,
		subnetID:            subnetID,
		refusals:            refusals,
	}

	_, err := cache.createENI(context.Background(), nil, eniConfigSubnet, 5, 0)
	require.NoError(t, err)
	assert.Equal(t, []string{eniConfigSubnet}, refusals.Recent(0),
		"creating the ENI is not obtaining it: if the attach fails the ENI is deleted again, so "+
			"the refusal must survive until AllocENI has attached it")
}

// Subnet discovery tries every candidate subnet and returns only the last error, so each
// attempt is noted as it happens.
func TestEverySubnetTriedDuringDiscoveryIsNoted(t *testing.T) {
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
	assert.ElementsMatch(t, []string{eniConfigSubnet, secondSubnet}, refusals.Recent(0))
}

// Most awsutils tests build the cache as a struct literal and never set a recorder, so both
// the refused and the supplied path have to work with a nil one.
func TestACacheWithNoRecorderRecordsNothing(t *testing.T) {
	t.Run("refused", func(t *testing.T) {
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

		_, err := cache.createENI(context.Background(), nil, eniConfigSubnet, 5, 0)
		assert.Error(t, err)
	})

	t.Run("supplied", func(t *testing.T) {
		ctrl, mockEC2 := setup(t)
		defer ctrl.Finish()

		created := ec2.CreateNetworkInterfaceOutput{
			NetworkInterface: &ec2types.NetworkInterface{NetworkInterfaceId: aws.String(eniID)},
		}
		mockEC2.EXPECT().CreateNetworkInterface(gomock.Any(), gomock.Any(), gomock.Any()).
			Return(&created, nil)

		cache := &EC2InstanceMetadataCache{
			ec2SVC:              mockEC2,
			instanceType:        "c5n.18xlarge",
			useCustomNetworking: true,
			subnetID:            subnetID,
		}

		_, err := cache.createENI(context.Background(), nil, eniConfigSubnet, 5, 0)
		assert.NoError(t, err)
	})
}

// With subnet discovery off, createENI uses the node's own subnet, so that is the one noted.
func TestNonDiscoveryRefusalNotesTheNodesOwnSubnet(t *testing.T) {
	ctrl, mockEC2 := setup(t)
	defer ctrl.Finish()
	refusals := freshRefusals(t)

	// IsSubnetExcluded runs first on this path; an untagged subnet is not excluded.
	untagged := &ec2.DescribeSubnetsOutput{Subnets: []ec2types.Subnet{{SubnetId: aws.String(subnetID)}}}
	mockEC2.EXPECT().DescribeSubnets(gomock.Any(), gomock.Any(), gomock.Any()).Return(untagged, nil)
	mockEC2.EXPECT().CreateNetworkInterface(gomock.Any(), gomock.Any(), gomock.Any()).
		Return(nil, noAddresses())

	cache := &EC2InstanceMetadataCache{
		ec2SVC:       mockEC2,
		instanceType: "c5n.18xlarge",
		subnetID:     subnetID,
		refusals:     refusals,
	}

	_, err := cache.createENI(context.Background(), nil, "", 5, 0)
	require.Error(t, err)
	assert.Equal(t, []string{subnetID}, refusals.Recent(0))
}

// With discovery enabled but ec2:DescribeSubnets failing, ipamd falls back to the primary
// subnet, so that is the one noted.
func TestDiscoveryFallbackRefusalNotesTheNodesOwnSubnet(t *testing.T) {
	ctrl, mockEC2 := setup(t)
	defer ctrl.Finish()
	refusals := freshRefusals(t)

	// First DescribeSubnets is the discovery lookup and fails; the second is IsSubnetExcluded.
	mockEC2.EXPECT().DescribeSubnets(gomock.Any(), gomock.Any(), gomock.Any()).
		Return(nil, errors.New("AccessDenied"))
	untagged := &ec2.DescribeSubnetsOutput{Subnets: []ec2types.Subnet{{SubnetId: aws.String(subnetID)}}}
	mockEC2.EXPECT().DescribeSubnets(gomock.Any(), gomock.Any(), gomock.Any()).Return(untagged, nil)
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
	assert.Equal(t, []string{subnetID}, refusals.Recent(0))
}

// A create refused in one subnet and then satisfied by another grew the card, so the refused
// subnet is no longer blocking it and must not be reported. Without this, the subnet discovery
// tries first keeps a refusal that outlives the success: with prefix delegation a fragmented
// subnet sorts first on free addresses and is refused on every create, so its refusal would be
// refreshed indefinitely.
func TestASuccessfulCreateClearsTheSubnetsItWasRefusedIn(t *testing.T) {
	ctrl, mockEC2 := setup(t)
	defer ctrl.Finish()
	refusals := freshRefusals(t)

	subnets := &ec2.DescribeSubnetsOutput{
		Subnets: []ec2types.Subnet{cniTagged(eniConfigSubnet), cniTagged(secondSubnet)},
	}
	mockEC2.EXPECT().DescribeSubnets(gomock.Any(), gomock.Any(), gomock.Any()).Return(subnets, nil)
	created := ec2.CreateNetworkInterfaceOutput{
		NetworkInterface: &ec2types.NetworkInterface{NetworkInterfaceId: aws.String(eniID)},
	}
	gomock.InOrder(
		mockEC2.EXPECT().CreateNetworkInterface(gomock.Any(), gomock.Any(), gomock.Any()).
			Return(nil, noAddresses()),
		mockEC2.EXPECT().CreateNetworkInterface(gomock.Any(), gomock.Any(), gomock.Any()).
			Return(&created, nil),
	)

	cache := &EC2InstanceMetadataCache{
		ec2SVC:             mockEC2,
		instanceType:       "c5n.18xlarge",
		useSubnetDiscovery: true,
		subnetID:           subnetID,
		refusals:           refusals,
	}

	_, err := cache.createENI(context.Background(), nil, "", 5, 0)
	require.NoError(t, err)
	assert.Equal(t, []string{eniConfigSubnet}, refusals.Recent(0),
		"createENI succeeded but has not attached anything yet, so the refusal still stands")
}

// A refusal belongs to the card ipamd was growing, so another card is not blamed for it.
func TestACreateRefusalBelongsToTheCardBeingGrown(t *testing.T) {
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

	_, err := cache.createENI(context.Background(), nil, eniConfigSubnet, 5, 1)
	require.Error(t, err)
	assert.Equal(t, []string{eniConfigSubnet}, refusals.Recent(1))
	assert.Empty(t, refusals.Recent(0))
}

// allocMocks sets up the EC2 calls AllocENI makes after a successful create: a free device
// number from DescribeInstances, the attach, and the delete-on-termination attribute.
func allocMocks(mockEC2 *mock_ec2wrapper.MockEC2, attachErr error) {
	dev := int32(0)
	mockEC2.EXPECT().DescribeInstances(gomock.Any(), gomock.Any(), gomock.Any()).Return(
		&ec2.DescribeInstancesOutput{Reservations: []ec2types.Reservation{{Instances: []ec2types.Instance{{
			NetworkInterfaces: []ec2types.InstanceNetworkInterface{{
				Attachment: &ec2types.InstanceNetworkInterfaceAttachment{DeviceIndex: &dev},
			}},
		}}}}}, nil)
	if attachErr != nil {
		mockEC2.EXPECT().AttachNetworkInterface(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil, attachErr)
		mockEC2.EXPECT().DeleteNetworkInterface(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil, nil).AnyTimes()
		return
	}
	attachmentID := "eni-attach-0123456789abcdef0"
	mockEC2.EXPECT().AttachNetworkInterface(gomock.Any(), gomock.Any(), gomock.Any()).Return(
		&ec2.AttachNetworkInterfaceOutput{AttachmentId: &attachmentID}, nil)
	mockEC2.EXPECT().ModifyNetworkInterfaceAttribute(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil, nil)
}

// The card has the ENI only once AllocENI has created, attached and set its attribute, and
// that is when nothing it was refused on the way is still blocking it.
func TestAllocENIClearsTheCardOnceTheENIIsAttached(t *testing.T) {
	ctrl, mockEC2 := setup(t)
	defer ctrl.Finish()
	refusals := freshRefusals(t)

	refusals.RefusedCardIf(noAddresses(), 0, eniConfigSubnet)
	require.Equal(t, []string{eniConfigSubnet}, refusals.Recent(0))

	created := ec2.CreateNetworkInterfaceOutput{
		NetworkInterface: &ec2types.NetworkInterface{NetworkInterfaceId: aws.String(eniID)},
	}
	mockEC2.EXPECT().CreateNetworkInterface(gomock.Any(), gomock.Any(), gomock.Any()).Return(&created, nil)
	allocMocks(mockEC2, nil)

	cache := &EC2InstanceMetadataCache{
		ec2SVC:              mockEC2,
		imds:                TypedIMDS{testMetadata(nil)},
		instanceType:        "c5n.18xlarge",
		useCustomNetworking: true,
		subnetID:            subnetID,
		refusals:            refusals,
	}

	_, err := cache.AllocENI(context.Background(), nil, eniConfigSubnet, 5, 0)
	require.NoError(t, err)
	assert.Empty(t, refusals.Recent(0))
}

// An ENI that is created and then fails to attach is deleted again, so the card gained
// nothing and its refusals must stand. Clearing on create instead would let a card whose
// attaches keep failing wipe its record every cycle and never report the subnet.
func TestAFailedAttachLeavesTheCardsRefusals(t *testing.T) {
	ctrl, mockEC2 := setup(t)
	defer ctrl.Finish()
	refusals := freshRefusals(t)

	refusals.RefusedCardIf(noAddresses(), 0, eniConfigSubnet)
	require.Equal(t, []string{eniConfigSubnet}, refusals.Recent(0))

	created := ec2.CreateNetworkInterfaceOutput{
		NetworkInterface: &ec2types.NetworkInterface{NetworkInterfaceId: aws.String(eniID)},
	}
	mockEC2.EXPECT().CreateNetworkInterface(gomock.Any(), gomock.Any(), gomock.Any()).Return(&created, nil)
	allocMocks(mockEC2, errors.New("AttachmentLimitExceeded"))

	cache := &EC2InstanceMetadataCache{
		ec2SVC:              mockEC2,
		imds:                TypedIMDS{testMetadata(nil)},
		instanceType:        "c5n.18xlarge",
		useCustomNetworking: true,
		subnetID:            subnetID,
		refusals:            refusals,
	}

	_, err := cache.AllocENI(context.Background(), nil, eniConfigSubnet, 5, 0)
	require.Error(t, err)
	assert.Equal(t, []string{eniConfigSubnet}, refusals.Recent(0),
		"the ENI was deleted again, so the subnet is still what blocks this card")
}
