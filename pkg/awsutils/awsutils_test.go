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

package awsutils

import (
	"context"
	"errors"
	"fmt"
	"os"
	"reflect"
	"strconv"
	"testing"
	"time"

	"github.com/aws/amazon-vpc-cni-k8s/utils"

	ec2types "github.com/aws/aws-sdk-go-v2/service/ec2/types"

	"github.com/aws/smithy-go"

	"github.com/aws/aws-sdk-go-v2/service/ec2"
	"github.com/aws/aws-sdk-go-v2/service/sagemaker"
	"github.com/golang/mock/gomock"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/assert"

	mock_ec2wrapper "github.com/aws/amazon-vpc-cni-k8s/pkg/ec2wrapper/mocks"
	"github.com/aws/amazon-vpc-cni-k8s/pkg/ipamd/datastore"
	mock_sagemakerwrapper "github.com/aws/amazon-vpc-cni-k8s/pkg/sagemakerwrapper/mocks"
	"github.com/aws/amazon-vpc-cni-k8s/pkg/utils/eventrecorder"
	"github.com/aws/amazon-vpc-cni-k8s/pkg/utils/logger"
	"github.com/aws/amazon-vpc-cni-k8s/pkg/vpc"

	"github.com/aws/amazon-vpc-cni-k8s/utils/prometheusmetrics"
	"github.com/aws/aws-sdk-go-v2/aws"
	v1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

const (
	metadataMACPath      = "network/interfaces/macs/"
	metadataMAC          = "mac"
	metadataAZ           = "placement/availability-zone"
	metadataLocalIP      = "local-ipv4"
	metadataInstanceID   = "instance-id"
	metadataInstanceType = "instance-type"
	metadataSGs          = "/security-group-ids"
	metadataSubnetID     = "/subnet-id"
	metadataVpcID        = "/vpc-id"
	metadataVPCcidrs     = "/vpc-ipv4-cidr-blocks"
	metadataVPCv6cidrs   = "/vpc-ipv6-cidr-blocks"
	metadataDeviceNum    = "/device-number"
	metadataInterface    = "/interface-id"
	metadataSubnetCIDR   = "/subnet-ipv4-cidr-block"
	metadataIPv4s        = "/local-ipv4s"
	metadataIPv4Prefixes = "/ipv4-prefix"
	metadataIPv6s        = "/ipv6s"
	metadataIPv6Prefixes = "/ipv6-prefix"
	metadataSubnetV6CIDR = "/subnet-ipv6-cidr-blocks"

	az                   = "us-east-1a"
	localIP              = "10.0.0.10"
	instanceID           = "i-0e1f3b9eb950e4980"
	instanceType         = "c1.medium"
	primaryMAC           = "12:ef:2a:98:e5:5a"
	eni2MAC              = "12:ef:2a:98:e5:5b"
	sg1                  = "sg-2e080f50"
	sg2                  = "sg-2e080f51"
	sgs                  = sg1 + " " + sg2
	subnetID             = "subnet-6b245523"
	subnetCIDR           = "10.0.1.0/24"
	subnetv6CIDR         = "2001:db8::/64"
	vpcID                = "vpc-3c133421"
	primaryeniID         = "eni-00000000"
	eniID                = primaryeniID
	eniAttachID          = "eni-attach-beb21856"
	eni1Device           = "0"
	eni1PrivateIP        = "10.0.0.1"
	eni1Prefix           = "10.0.1.0/28"
	eni1v6Prefix         = "2001:db8::ab/80"
	eni2Device           = "1"
	eni1v6IP             = "2001:db8:8:1::2"
	eni2PrivateIP        = "10.0.0.2"
	eni2Prefix           = "10.0.2.0/28"
	eni2v6IP             = "2001:db8:8:4::2"
	eni2v6Prefix         = "2001:db8::/80"
	eni2ID               = "eni-12341234"
	metadataVPCIPv4CIDRs = "192.168.0.0/16	100.66.0.0/1"
	metadataVPCIPv6CIDRs = "2001:db8::/56"
	myNodeName           = "testNodeName"
	imdsMACFields        = "security-group-ids subnet-id vpc-id vpc-ipv4-cidr-blocks device-number interface-id subnet-ipv4-cidr-block local-ipv4s ipv4-prefix ipv6-prefix"
	imdsMACFieldsEfaOnly = "security-group-ids subnet-id vpc-id vpc-ipv4-cidr-blocks device-number interface-id subnet-ipv4-cidr-block ipv4-prefix ipv6-prefix"
	imdsMACFieldsV6Only  = "security-group-ids subnet-id vpc-id vpc-ipv4-cidr-blocks vpc-ipv6-cidr-blocks device-number interface-id subnet-ipv6-cidr-blocks ipv6s ipv6-prefix"
	imdsMACFieldsV4AndV6 = "security-group-ids subnet-id vpc-id vpc-ipv4-cidr-blocks device-number interface-id subnet-ipv4-cidr-block subnet-ipv6-cidr-blocks ipv6s local-ipv4s ipv6-prefix"

	// Cross-VPC ENI test constants
	crossVPCMAC        = "12:ef:2a:98:e5:5c"
	crossVPCENIID      = "eni-crossvpc123"
	crossVPCDevice     = "2"
	crossVPCPrivateIP  = "172.16.0.10"
	crossVPCSubnetID   = "subnet-crossvpc456"
	crossVPCSubnetCIDR = "172.16.0.0/24"
	crossVPCVpcID      = "vpc-crossvpc789"
	noManageTagKey     = "node.k8s.amazonaws.com/no_manage"
	noManageTagValue   = "true"
)

func testMetadata(overrides map[string]interface{}) FakeIMDS {
	data := map[string]interface{}{
		metadataAZ:                   az,
		metadataLocalIP:              localIP,
		metadataInstanceID:           instanceID,
		metadataInstanceType:         instanceType,
		metadataMAC:                  primaryMAC,
		metadataMACPath:              primaryMAC,
		metadataMACPath + primaryMAC: imdsMACFields,
		metadataMACPath + primaryMAC + metadataDeviceNum:    eni1Device,
		metadataMACPath + primaryMAC + metadataInterface:    primaryeniID,
		metadataMACPath + primaryMAC + metadataSGs:          sgs,
		metadataMACPath + primaryMAC + metadataIPv4s:        eni1PrivateIP,
		metadataMACPath + primaryMAC + metadataSubnetID:     subnetID,
		metadataMACPath + primaryMAC + metadataVpcID:        vpcID,
		metadataMACPath + primaryMAC + metadataSubnetCIDR:   subnetCIDR,
		metadataMACPath + primaryMAC + metadataSubnetV6CIDR: subnetv6CIDR,
		metadataMACPath + primaryMAC + metadataVPCcidrs:     metadataVPCIPv4CIDRs,
	}

	for k, v := range overrides {
		data[k] = v
	}

	return FakeIMDS(data)
}

func testMetadataWithPrefixes(overrides map[string]interface{}) FakeIMDS {
	data := map[string]interface{}{
		metadataAZ:                   az,
		metadataLocalIP:              localIP,
		metadataInstanceID:           instanceID,
		metadataInstanceType:         instanceType,
		metadataMAC:                  primaryMAC,
		metadataMACPath:              primaryMAC,
		metadataMACPath + primaryMAC: imdsMACFields,
		metadataMACPath + primaryMAC + metadataDeviceNum:    eni1Device,
		metadataMACPath + primaryMAC + metadataInterface:    primaryeniID,
		metadataMACPath + primaryMAC + metadataSGs:          sgs,
		metadataMACPath + primaryMAC + metadataIPv4s:        eni1PrivateIP,
		metadataMACPath + primaryMAC + metadataIPv4Prefixes: eni1Prefix,
		metadataMACPath + primaryMAC + metadataSubnetID:     subnetID,
		metadataMACPath + primaryMAC + metadataVpcID:        vpcID,
		metadataMACPath + primaryMAC + metadataSubnetCIDR:   subnetCIDR,
		metadataMACPath + primaryMAC + metadataVPCcidrs:     metadataVPCIPv4CIDRs,
	}

	for k, v := range overrides {
		data[k] = v
	}

	return FakeIMDS(data)
}

func testMetadataForIPv6(overrides map[string]interface{}) FakeIMDS {
	data := map[string]interface{}{
		metadataAZ:                   az,
		metadataLocalIP:              localIP,
		metadataInstanceID:           instanceID,
		metadataInstanceType:         instanceType,
		metadataMAC:                  primaryMAC,
		metadataMACPath:              primaryMAC,
		metadataMACPath + primaryMAC: imdsMACFieldsV4AndV6,
		metadataMACPath + primaryMAC + metadataDeviceNum:    eni1Device,
		metadataMACPath + primaryMAC + metadataInterface:    primaryeniID,
		metadataMACPath + primaryMAC + metadataSGs:          sgs,
		metadataMACPath + primaryMAC + metadataIPv4s:        eni1PrivateIP,
		metadataMACPath + primaryMAC + "ipv6s":              eni1v6IP,
		metadataMACPath + primaryMAC + metadataIPv6Prefixes: eni1v6Prefix,
		metadataMACPath + primaryMAC + metadataSubnetID:     subnetID,
		metadataMACPath + primaryMAC + metadataSubnetV6CIDR: subnetv6CIDR,
		metadataMACPath + primaryMAC + metadataSubnetCIDR:   subnetCIDR,
		metadataMACPath + primaryMAC + metadataVPCcidrs:     metadataVPCIPv4CIDRs,
		metadataMACPath + primaryMAC + metadataVPCv6cidrs:   metadataVPCIPv6CIDRs,
	}

	for k, v := range overrides {
		data[k] = v
	}

	return FakeIMDS(data)
}

func setup(t *testing.T) (*gomock.Controller, *mock_ec2wrapper.MockEC2) {
	ctrl := gomock.NewController(t)
	setupEventRecorder(t)
	return ctrl,
		mock_ec2wrapper.NewMockEC2(ctrl)
}

func setupEventRecorder(t *testing.T) {
	eventrecorder.InitMockEventRecorder()
	mockEventRecorder := eventrecorder.Get()

	fakeNode := v1.Node{
		TypeMeta:   metav1.TypeMeta{Kind: "Node"},
		ObjectMeta: metav1.ObjectMeta{Name: myNodeName},
		Spec:       v1.NodeSpec{},
		Status:     v1.NodeStatus{},
	}
	ctx := context.Background()
	mockEventRecorder.K8sClient.Create(ctx, &fakeNode)
}

func TestInitWithEC2metadata(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Millisecond)
	defer cancel()

	ctrl, mockEC2 := setup(t)
	defer ctrl.Finish()
	mockMetadata := testMetadata(nil)

	cache := &EC2InstanceMetadataCache{imds: TypedIMDS{mockMetadata}, ec2SVC: mockEC2}
	err := cache.initWithEC2Metadata(ctx)
	if assert.NoError(t, err) {
		assert.Equal(t, az, cache.availabilityZone)
		assert.Equal(t, localIP, cache.localIPv4.String())
		assert.Equal(t, cache.instanceID, instanceID)
		assert.Equal(t, cache.primaryENImac, primaryMAC)
		assert.Equal(t, cache.primaryENI, primaryeniID)
		assert.Equal(t, cache.vpcID, vpcID)
	}
}

func TestInitWithEC2metadataIPv6(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Millisecond)
	defer cancel()

	ctrl, mockEC2 := setup(t)
	defer ctrl.Finish()
	mockMetadata := testMetadata(map[string]interface{}{
		"ipv6": eni1v6IP,
	})

	cache := &EC2InstanceMetadataCache{imds: TypedIMDS{mockMetadata}, ec2SVC: mockEC2, v6Enabled: true}
	err := cache.initWithEC2Metadata(ctx)
	if assert.NoError(t, err) {
		assert.Equal(t, eni1v6IP, cache.localIPv6.String())
		assert.Equal(t, eni1v6IP, cache.GetLocalIPv6().String())
	}
}

func TestInitWithEC2metadataErr(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 1*time.Millisecond)
	defer cancel()

	ctrl, mockEC2 := setup(t)
	defer ctrl.Finish()

	var keys []string
	for k := range testMetadata(nil) {
		keys = append(keys, k)
	}

	for _, key := range keys {
		mockMetadata := testMetadata(map[string]interface{}{
			key: fmt.Errorf("An error with %s", key),
		})

		cache := &EC2InstanceMetadataCache{imds: TypedIMDS{mockMetadata}, ec2SVC: mockEC2}

		// This test is a bit silly.  We expect broken metadata to result in an err return here.  But if the code is resilient and _succeeds_, then of course that's ok too.  Mostly we just want it not to panic.
		assert.NotPanics(t, func() {
			_ = cache.initWithEC2Metadata(ctx)
		}, "Broken metadata %s resulted in panic", key)
	}
}

func TestGetAttachedENIs(t *testing.T) {
	mockMetadata := testMetadata(map[string]interface{}{
		metadataMACPath:                                primaryMAC + " " + eni2MAC,
		metadataMACPath + eni2MAC:                      imdsMACFields,
		metadataMACPath + eni2MAC + metadataDeviceNum:  eni2Device,
		metadataMACPath + eni2MAC + metadataInterface:  eni2ID,
		metadataMACPath + eni2MAC + metadataSubnetCIDR: subnetCIDR,
		metadataMACPath + eni2MAC + metadataSubnetID:   subnetID,
		metadataMACPath + eni2MAC + metadataIPv4s:      eni2PrivateIP,
	})

	cache := &EC2InstanceMetadataCache{imds: TypedIMDS{mockMetadata}}
	ens, err := cache.GetAttachedENIs()
	if assert.NoError(t, err) {
		assert.Equal(t, len(ens), 2)
		// Verify SubnetID is populated
		assert.Equal(t, subnetID, ens[1].SubnetID)
	}
}

// TestGetAttachedENIsHyperPodPrimaryDevice verifies that on HyperPod, where the service-owned ENI at device 0 is not
// visible in IMDS and the primary ENI is at device 1, the primary ENI is still treated as device 0.
func TestGetAttachedENIsHyperPodPrimaryDevice(t *testing.T) {
	mockMetadata := testMetadata(map[string]interface{}{
		metadataMACPath + primaryMAC + metadataDeviceNum: "1",
	})

	cache := &EC2InstanceMetadataCache{imds: TypedIMDS{mockMetadata}, sagemakerMeta: sagemakerMetadata{isHyperPod: true}}
	ens, err := cache.GetAttachedENIs()
	if assert.NoError(t, err) {
		assert.Equal(t, 1, len(ens))
		assert.Equal(t, 0, ens[0].DeviceNumber)
	}
}

func TestGetAttachedENIsWithEfaOnly(t *testing.T) {
	mockMetadata := testMetadata(map[string]interface{}{
		metadataMACPath:                                primaryMAC + " " + eni2MAC,
		metadataMACPath + eni2MAC:                      imdsMACFieldsEfaOnly,
		metadataMACPath + eni2MAC + metadataDeviceNum:  eni2Device,
		metadataMACPath + eni2MAC + metadataInterface:  eni2ID,
		metadataMACPath + eni2MAC + metadataSubnetCIDR: subnetCIDR,
		metadataMACPath + eni2MAC + metadataSubnetID:   subnetID,
	})

	cache := &EC2InstanceMetadataCache{imds: TypedIMDS{mockMetadata}}
	ens, err := cache.GetAttachedENIs()
	if assert.NoError(t, err) {
		assert.Equal(t, len(ens), 2)
	}
}

func TestGetAttachedENIsWithIPv6Only(t *testing.T) {
	mockMetadata := testMetadata(map[string]interface{}{
		metadataMACPath:                                  primaryMAC + " " + eni2MAC,
		metadataMACPath + eni2MAC:                        imdsMACFieldsV6Only,
		metadataMACPath + eni2MAC + metadataDeviceNum:    eni2Device,
		metadataMACPath + eni2MAC + metadataInterface:    eni2ID,
		metadataMACPath + eni2MAC + metadataSubnetID:     subnetID,
		metadataMACPath + eni2MAC + metadataIPv6s:        eni2v6IP,
		metadataMACPath + eni2MAC + metadataSubnetV6CIDR: subnetv6CIDR,
		metadataMACPath + eni2MAC + metadataIPv6Prefixes: eni2v6Prefix,
	})

	cache := &EC2InstanceMetadataCache{imds: TypedIMDS{mockMetadata}}
	ens, err := cache.GetAttachedENIs()
	if assert.NoError(t, err) {
		assert.Equal(t, len(ens), 2)
	}
}

func TestGetAttachedENIsIPv4AndIPv6AttachedToPrimaryENI(t *testing.T) {
	mockMetadata := testMetadata(map[string]interface{}{
		metadataMACPath:                              primaryMAC,
		metadataMACPath + primaryMAC:                 imdsMACFieldsV4AndV6,
		metadataMACPath + primaryMAC + metadataIPv6s: eni1v6IP,
	})

	cache := &EC2InstanceMetadataCache{imds: TypedIMDS{mockMetadata}, v4Enabled: true, v6Enabled: true}
	ens, err := cache.GetAttachedENIs()
	if assert.NoError(t, err) {
		assert.Equal(t, len(ens), 1)
	}

	primaryENI := ens[0]

	if assert.Len(t, primaryENI.IPv4Addresses, 1, "Primary ENI has IPv4 address") {
		assert.Equal(t, eni1PrivateIP, aws.ToString(primaryENI.IPv4Addresses[0].PrivateIpAddress))
	}

	if assert.Len(t, primaryENI.IPv6Addresses, 1, "Primary ENI has IPv6 address in this test.") {
		assert.Equal(t, eni1v6IP, aws.ToString(primaryENI.IPv6Addresses[0].Ipv6Address))
	}
}

func TestGetAttachedENIsWithPrefixes(t *testing.T) {
	mockMetadata := testMetadata(map[string]interface{}{
		metadataMACPath:                                  primaryMAC + " " + eni2MAC,
		metadataMACPath + eni2MAC:                        imdsMACFields,
		metadataMACPath + eni2MAC + metadataDeviceNum:    eni2Device,
		metadataMACPath + eni2MAC + metadataInterface:    eni2ID,
		metadataMACPath + eni2MAC + metadataSubnetCIDR:   subnetCIDR,
		metadataMACPath + eni2MAC + metadataSubnetID:     subnetID,
		metadataMACPath + eni2MAC + metadataIPv4s:        eni2PrivateIP,
		metadataMACPath + eni2MAC + metadataIPv4Prefixes: eni2Prefix,
	})

	cache := &EC2InstanceMetadataCache{imds: TypedIMDS{mockMetadata}}
	ens, err := cache.GetAttachedENIs()
	if assert.NoError(t, err) {
		assert.Equal(t, len(ens), 2)
	}
}

func TestAWSGetFreeDeviceNumberOnErr(t *testing.T) {
	ctrl, mockEC2 := setup(t)
	defer ctrl.Finish()

	// test error handling
	mockEC2.EXPECT().DescribeInstances(gomock.Any(), gomock.Any()).Return(nil, errors.New("error on DescribeInstances"))

	cache := &EC2InstanceMetadataCache{ec2SVC: mockEC2}
	_, err := cache.awsGetFreeDeviceNumber(context.Background(), 0, nil)
	assert.Error(t, err)
}

func TestAWSGetFreeDeviceNumberNoDevice(t *testing.T) {
	ctrl, mockEC2 := setup(t)
	defer ctrl.Finish()

	// test no free index
	ec2ENIs := make([]ec2types.InstanceNetworkInterface, 0)

	for i := 0; i < maxENIs; i++ {
		deviceNum := int32(i)
		ec2ENI := ec2types.InstanceNetworkInterface{Attachment: &ec2types.InstanceNetworkInterfaceAttachment{DeviceIndex: &deviceNum, NetworkCardIndex: aws.Int32(0)}}
		ec2ENIs = append(ec2ENIs, ec2ENI)
	}

	result := &ec2.DescribeInstancesOutput{Reservations: []ec2types.Reservation{{
		Instances: []ec2types.Instance{{
			NetworkInterfaces: ec2ENIs,
		}},
	}}}

	mockEC2.EXPECT().DescribeInstances(gomock.Any(), gomock.Any(), gomock.Any()).Return(result, nil)

	cache := &EC2InstanceMetadataCache{ec2SVC: mockEC2}
	_, err := cache.awsGetFreeDeviceNumber(context.Background(), 0, nil)
	assert.Error(t, err)
}

func TestGetENIAttachmentID(t *testing.T) {
	ctrl, mockEC2 := setup(t)
	defer ctrl.Finish()

	attachmentID := aws.String("foo-attach")
	testCases := []struct {
		name   string
		output *ec2.DescribeNetworkInterfacesOutput
		err    error
		expID  *string
		expErr error
	}{
		{
			"success with attachment",
			&ec2.DescribeNetworkInterfacesOutput{
				NetworkInterfaces: []ec2types.NetworkInterface{{
					Attachment: &ec2types.NetworkInterfaceAttachment{
						AttachmentId: attachmentID,
					},
				}},
			},
			nil,
			attachmentID,
			nil,
		},
		{
			"success no Attachment",
			&ec2.DescribeNetworkInterfacesOutput{
				NetworkInterfaces: []ec2types.NetworkInterface{{}},
			},
			nil,
			nil,
			nil,
		},
		{
			"error empty net ifaces",
			&ec2.DescribeNetworkInterfacesOutput{
				NetworkInterfaces: []ec2types.NetworkInterface{},
			},
			nil,
			nil,
			ErrNoNetworkInterfaces,
		},
		{
			"not found error",
			nil,
			&smithy.GenericAPIError{Code: "InvalidNetworkInterfaceID.NotFound", Message: "not found", Fault: 0},
			nil,
			ErrENINotFound,
		},
		{
			"not found error",
			nil,
			&smithy.GenericAPIError{Code: "InvalidNetworkInterfaceID.NotFound", Message: "", Fault: 0},
			nil,
			ErrENINotFound,
		},
	}

	for _, tc := range testCases {
		mockEC2.EXPECT().DescribeNetworkInterfaces(gomock.Any(), gomock.Any(), gomock.Any()).Return(tc.output, tc.err)

		cache := &EC2InstanceMetadataCache{ec2SVC: mockEC2}
		id, err := cache.getENIAttachmentID(context.Background(), "test-eni")
		assert.Equal(t, tc.expErr, err)
		assert.Equal(t, tc.expID, id)
	}
}

func TestDescribeAllENIs(t *testing.T) {
	ctrl, mockEC2 := setup(t)
	defer ctrl.Finish()

	result := &ec2.DescribeNetworkInterfacesOutput{
		NetworkInterfaces: []ec2types.NetworkInterface{{
			TagSet: []ec2types.Tag{
				{Key: aws.String("foo"), Value: aws.String("foo-value")},
			},
			Attachment: &ec2types.NetworkInterfaceAttachment{
				NetworkCardIndex: aws.Int32(0),
			},
			NetworkInterfaceId: aws.String(primaryeniID),
		}},
	}

	expectedError := &smithy.GenericAPIError{
		Code:    "InvalidNetworkInterfaceID.NotFound",
		Message: "no 'eni-xxx'",
	}

	noMessageError := &smithy.GenericAPIError{
		Code:    "InvalidNetworkInterfaceID.NotFound",
		Message: "no message",
	}

	err := errors.New("other Error")

	testCases := []struct {
		name       string
		exptags    map[string]TagMap
		expEC2call bool
		n          int
		err        error
		expErr     error
	}{
		{"Success DescribeENI", map[string]TagMap{"eni-00000000": {"foo": "foo-value"}}, true, 1, nil, nil},
		{"Success DescribeENI, skip EC2 calls", map[string]TagMap{}, false, 1, nil, nil},
		{"Not found error", nil, true, maxENIEC2APIRetries, &smithy.GenericAPIError{Code: "InvalidNetworkInterfaceID.NotFound", Message: "no 'eni-xxx'"}, expectedError},
		{"Not found, no message", nil, true, maxENIEC2APIRetries, &smithy.GenericAPIError{Code: "InvalidNetworkInterfaceID.NotFound", Message: "no message"}, noMessageError},
		{"Other error", nil, true, maxENIEC2APIRetries, err, err},
	}

	mockMetadata := testMetadata(nil)

	for _, tc := range testCases {
		var cache *EC2InstanceMetadataCache
		if tc.expEC2call {
			mockEC2.EXPECT().DescribeNetworkInterfaces(gomock.Any(), gomock.Any(), gomock.Any()).Times(tc.n).Return(result, tc.err)
			cache = &EC2InstanceMetadataCache{imds: TypedIMDS{mockMetadata}, ec2SVC: mockEC2, instanceType: "test"}
		} else {
			cache = &EC2InstanceMetadataCache{imds: TypedIMDS{mockMetadata}, ec2SVC: mockEC2, instanceType: "test"}
			_ = os.Setenv(utils.EnvEnableImdsOnlyMode, "true")
		}
		vpc.SetInstance("test", 4, 10, 0, []vpc.NetworkCard{{MaximumNetworkInterfaces: 4, NetworkCardIndex: 0}}, "nitro", false)
		metaData, err := cache.DescribeAllENIs(context.Background())
		if !tc.expEC2call {
			_ = os.Unsetenv(utils.EnvEnableImdsOnlyMode)
		}
		assert.Equal(t, tc.expErr, err, tc.name)
		assert.Equal(t, tc.exptags, metaData.TagMap, tc.name)
	}
}

// After an IPAMD restart, IMDS can still report an IPv4 address that EC2 DescribeNetworkInterfaces no longer lists (because it was recently unassigned).
// DescribeAllENIs must treat EC2 as the source of truth and must NOT return the stale, EC2-absent address.
func TestDescribeAllENIsStaleIMDSAddressDropped(t *testing.T) {
	ctrl, mockEC2 := setup(t)
	defer ctrl.Finish()

	const staleIP = "10.0.0.99"

	// IMDS reports the primary IP plus a stale secondary IP.
	mockMetadata := testMetadata(map[string]interface{}{
		metadataMACPath + primaryMAC + metadataIPv4s: eni1PrivateIP + " " + staleIP,
	})

	// EC2 DescribeNetworkInterfaces is the source of truth and only reports the primary IP.
	// The stale secondary IP is absent, modeling an address that was recently unassigned.
	result := &ec2.DescribeNetworkInterfacesOutput{
		NetworkInterfaces: []ec2types.NetworkInterface{{
			Attachment: &ec2types.NetworkInterfaceAttachment{
				NetworkCardIndex: aws.Int32(0),
				DeviceIndex:      aws.Int32(0),
			},
			NetworkInterfaceId: aws.String(primaryeniID),
			PrivateIpAddresses: []ec2types.NetworkInterfacePrivateIpAddress{
				{Primary: aws.Bool(true), PrivateIpAddress: aws.String(eni1PrivateIP)},
			},
		}},
	}

	mockEC2.EXPECT().DescribeNetworkInterfaces(gomock.Any(), gomock.Any(), gomock.Any()).Times(1).Return(result, nil)
	cache := &EC2InstanceMetadataCache{imds: TypedIMDS{mockMetadata}, ec2SVC: mockEC2, instanceType: "test"}
	vpc.SetInstance("test", 4, 10, 0, []vpc.NetworkCard{{MaximumNetworkInterfaces: 4, NetworkCardIndex: 0}}, "nitro", false)

	metaData, err := cache.DescribeAllENIs(context.Background())
	assert.NoError(t, err)

	// Find the primary ENI in the returned metadata.
	var primaryENI *ENIMetadata
	for i := range metaData.ENIMetadata {
		if metaData.ENIMetadata[i].ENIID == primaryeniID {
			primaryENI = &metaData.ENIMetadata[i]
			break
		}
	}
	assert.NotNil(t, primaryENI, "primary ENI should be present in result")

	// Collect the IPv4 addresses that DescribeAllENIs returned for the ENI.
	var returnedIPs []string
	for _, addr := range primaryENI.IPv4Addresses {
		returnedIPs = append(returnedIPs, aws.ToString(addr.PrivateIpAddress))
	}

	// The stale, EC2-absent address must not be returned, and the primary must remain.
	assert.NotContains(t, returnedIPs, staleIP,
		"stale IMDS address absent from EC2 DescribeNetworkInterfaces must not be returned")
	assert.Contains(t, returnedIPs, eni1PrivateIP,
		"EC2-confirmed primary address must still be returned")
}

// Reconciliation helper 5-scenario edge case testing.
func TestReconcileIPv4AddressesWithEC2(t *testing.T) {
	ipAddr := func(ip string, primary bool) ec2types.NetworkInterfacePrivateIpAddress {
		return ec2types.NetworkInterfacePrivateIpAddress{Primary: aws.Bool(primary), PrivateIpAddress: aws.String(ip)}
	}
	ips := func(addrs []ec2types.NetworkInterfacePrivateIpAddress) []string {
		out := make([]string, 0, len(addrs))
		for _, a := range addrs {
			out = append(out, aws.ToString(a.PrivateIpAddress))
		}
		return out
	}

	primary := ipAddr(eni1PrivateIP, true)
	secondaryA := ipAddr("10.0.0.10", false)
	secondaryB := ipAddr("10.0.0.11", false)
	stale := ipAddr("10.0.0.99", false)

	testCases := []struct {
		name     string
		imds     []ec2types.NetworkInterfacePrivateIpAddress
		ec2      []ec2types.NetworkInterfacePrivateIpAddress
		expected []string
	}{
		{
			name:     "empty EC2 response is a no-op (never wipe addresses)",
			imds:     []ec2types.NetworkInterfacePrivateIpAddress{primary, secondaryA},
			ec2:      nil,
			expected: []string{eni1PrivateIP, "10.0.0.10"},
		},
		{
			name:     "IMDS and EC2 fully agree, nothing dropped",
			imds:     []ec2types.NetworkInterfacePrivateIpAddress{primary, secondaryA, secondaryB},
			ec2:      []ec2types.NetworkInterfacePrivateIpAddress{primary, secondaryA, secondaryB},
			expected: []string{eni1PrivateIP, "10.0.0.10", "10.0.0.11"},
		},
		{
			name:     "all secondaries EC2-confirmed, none dropped",
			imds:     []ec2types.NetworkInterfacePrivateIpAddress{primary, secondaryA, secondaryB},
			ec2:      []ec2types.NetworkInterfacePrivateIpAddress{secondaryB, primary, secondaryA},
			expected: []string{eni1PrivateIP, "10.0.0.10", "10.0.0.11"},
		},
		{
			name:     "stale IMDS-only secondary dropped, confirmed secondary and primary kept",
			imds:     []ec2types.NetworkInterfacePrivateIpAddress{primary, secondaryA, stale},
			ec2:      []ec2types.NetworkInterfacePrivateIpAddress{primary, secondaryA},
			expected: []string{eni1PrivateIP, "10.0.0.10"},
		},
		{
			name:     "primary never dropped even if EC2 omits it",
			imds:     []ec2types.NetworkInterfacePrivateIpAddress{primary, stale},
			ec2:      []ec2types.NetworkInterfacePrivateIpAddress{secondaryA},
			expected: []string{eni1PrivateIP},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			got := reconcileIPv4AddressesWithEC2(primaryeniID, tc.imds, tc.ec2)
			assert.ElementsMatch(t, tc.expected, ips(got), tc.name)
		})
	}
}

// Prefix-delegation analogue: EC2 is source of truth for /28 prefixes, an IMDS-only prefix EC2 does not
// confirm is dropped, and an empty EC2 prefix list is a no-op.
func TestReconcileIPv4PrefixesWithEC2(t *testing.T) {
	prefix := func(cidr string) ec2types.Ipv4PrefixSpecification {
		return ec2types.Ipv4PrefixSpecification{Ipv4Prefix: aws.String(cidr)}
	}
	cidrs := func(ps []ec2types.Ipv4PrefixSpecification) []string {
		out := make([]string, 0, len(ps))
		for _, p := range ps {
			out = append(out, aws.ToString(p.Ipv4Prefix))
		}
		return out
	}

	prefixA := prefix("10.0.0.0/28")
	prefixB := prefix("10.0.0.16/28")
	stale := prefix("10.0.0.240/28")

	testCases := []struct {
		name     string
		imds     []ec2types.Ipv4PrefixSpecification
		ec2      []ec2types.Ipv4PrefixSpecification
		expected []string
	}{
		{
			name:     "empty EC2 prefix list is authoritative: all IMDS prefixes dropped",
			imds:     []ec2types.Ipv4PrefixSpecification{prefixA, prefixB},
			ec2:      nil,
			expected: []string{},
		},
		{
			name:     "IMDS and EC2 fully agree, nothing dropped",
			imds:     []ec2types.Ipv4PrefixSpecification{prefixA, prefixB},
			ec2:      []ec2types.Ipv4PrefixSpecification{prefixB, prefixA},
			expected: []string{"10.0.0.0/28", "10.0.0.16/28"},
		},
		{
			name:     "stale IMDS-only prefix dropped, confirmed prefix kept",
			imds:     []ec2types.Ipv4PrefixSpecification{prefixA, stale},
			ec2:      []ec2types.Ipv4PrefixSpecification{prefixA},
			expected: []string{"10.0.0.0/28"},
		},
		{
			name:     "all IMDS prefixes stale, EC2 confirms none",
			imds:     []ec2types.Ipv4PrefixSpecification{stale},
			ec2:      []ec2types.Ipv4PrefixSpecification{prefixA},
			expected: []string{},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			got := reconcileIPv4PrefixesWithEC2(primaryeniID, tc.imds, tc.ec2)
			assert.ElementsMatch(t, tc.expected, cidrs(got), tc.name)
		})
	}
}

// Verifies that when two ENIs are attached and only one of them has a stale IMDS-only address, DescribeAllENIs trims only the stale address on the affected ENI and leaves the other ENI's addresses untouched.
func TestDescribeAllENIsStaleIMDSAddressDroppedMultiENI(t *testing.T) {
	ctrl, mockEC2 := setup(t)
	defer ctrl.Finish()

	const staleIP = "10.0.0.99"

	// IMDS reports two ENIs. The primary ENI additionally reports a stale secondary IP that EC2
	// no longer lists; the second ENI's single IP is fully confirmed by EC2.
	mockMetadata := testMetadata(map[string]interface{}{
		metadataMACPath: primaryMAC + " " + eni2MAC,
		metadataMACPath + primaryMAC + metadataIPv4s:   eni1PrivateIP + " " + staleIP,
		metadataMACPath + eni2MAC:                      imdsMACFields,
		metadataMACPath + eni2MAC + metadataDeviceNum:  eni2Device,
		metadataMACPath + eni2MAC + metadataInterface:  eni2ID,
		metadataMACPath + eni2MAC + metadataSubnetCIDR: subnetCIDR,
		metadataMACPath + eni2MAC + metadataSubnetID:   subnetID,
		metadataMACPath + eni2MAC + metadataIPv4s:      eni2PrivateIP,
	})

	// EC2 is the source of truth: primary ENI only has its primary IP (stale secondary absent),
	// second ENI has its confirmed IP.
	result := &ec2.DescribeNetworkInterfacesOutput{
		NetworkInterfaces: []ec2types.NetworkInterface{
			{
				Attachment: &ec2types.NetworkInterfaceAttachment{
					NetworkCardIndex: aws.Int32(0),
					DeviceIndex:      aws.Int32(0),
				},
				NetworkInterfaceId: aws.String(primaryeniID),
				PrivateIpAddresses: []ec2types.NetworkInterfacePrivateIpAddress{
					{Primary: aws.Bool(true), PrivateIpAddress: aws.String(eni1PrivateIP)},
				},
			},
			{
				Attachment: &ec2types.NetworkInterfaceAttachment{
					NetworkCardIndex: aws.Int32(0),
					DeviceIndex:      aws.Int32(1),
				},
				NetworkInterfaceId: aws.String(eni2ID),
				PrivateIpAddresses: []ec2types.NetworkInterfacePrivateIpAddress{
					{Primary: aws.Bool(true), PrivateIpAddress: aws.String(eni2PrivateIP)},
				},
			},
		},
	}

	mockEC2.EXPECT().DescribeNetworkInterfaces(gomock.Any(), gomock.Any(), gomock.Any()).Times(1).Return(result, nil)
	cache := &EC2InstanceMetadataCache{imds: TypedIMDS{mockMetadata}, ec2SVC: mockEC2, instanceType: "test"}
	vpc.SetInstance("test", 4, 10, 0, []vpc.NetworkCard{{MaximumNetworkInterfaces: 4, NetworkCardIndex: 0}}, "nitro", false)

	metaData, err := cache.DescribeAllENIs(context.Background())
	assert.NoError(t, err)

	ipsForENI := func(eniID string) []string {
		for i := range metaData.ENIMetadata {
			if metaData.ENIMetadata[i].ENIID == eniID {
				var out []string
				for _, addr := range metaData.ENIMetadata[i].IPv4Addresses {
					out = append(out, aws.ToString(addr.PrivateIpAddress))
				}
				return out
			}
		}
		return nil
	}

	primaryIPs := ipsForENI(primaryeniID)
	assert.NotContains(t, primaryIPs, staleIP, "stale IMDS-only address must be dropped from the affected ENI")
	assert.Contains(t, primaryIPs, eni1PrivateIP, "confirmed primary address must remain")

	// The unaffected ENI must keep its EC2-confirmed address and be unchanged.
	secondIPs := ipsForENI(eni2ID)
	assert.Contains(t, secondIPs, eni2PrivateIP, "unaffected ENI's confirmed address must remain")
	assert.NotContains(t, secondIPs, staleIP, "stale address must not leak onto the unaffected ENI")
}

// An ENI that IMDS still lists but whose EC2 attachment is detaching or detached (e.g. right
// after a reboot that interrupted ipamd's detach) is left out: ipamd must not hand out its IPs.
// An attaching ENI is kept: DescribeNetworkInterfaces can lag IMDS for a new ENI.
func TestDescribeAllENIsLeavesOutDetachingENIs(t *testing.T) {
	for status, wantIDs := range map[ec2types.AttachmentStatus][]string{
		ec2types.AttachmentStatusAttaching: {primaryeniID, eni2ID},
		ec2types.AttachmentStatusDetaching: {primaryeniID},
		ec2types.AttachmentStatusDetached:  {primaryeniID},
	} {
		ctrl, mockEC2 := setup(t)

		mockMetadata := testMetadata(map[string]interface{}{
			metadataMACPath:                                primaryMAC + " " + eni2MAC,
			metadataMACPath + eni2MAC:                      imdsMACFields,
			metadataMACPath + eni2MAC + metadataDeviceNum:  eni2Device,
			metadataMACPath + eni2MAC + metadataInterface:  eni2ID,
			metadataMACPath + eni2MAC + metadataSubnetCIDR: subnetCIDR,
			metadataMACPath + eni2MAC + metadataSubnetID:   subnetID,
			metadataMACPath + eni2MAC + metadataIPv4s:      eni2PrivateIP,
		})
		result := &ec2.DescribeNetworkInterfacesOutput{
			NetworkInterfaces: []ec2types.NetworkInterface{
				{
					NetworkInterfaceId: aws.String(primaryeniID),
					Attachment:         &ec2types.NetworkInterfaceAttachment{NetworkCardIndex: aws.Int32(0), DeviceIndex: aws.Int32(0), Status: ec2types.AttachmentStatusAttached},
					TagSet:             []ec2types.Tag{{Key: aws.String("foo"), Value: aws.String("primary")}},
				},
				{
					NetworkInterfaceId: aws.String(eni2ID),
					Attachment:         &ec2types.NetworkInterfaceAttachment{NetworkCardIndex: aws.Int32(0), DeviceIndex: aws.Int32(1), Status: status},
					TagSet:             []ec2types.Tag{{Key: aws.String("foo"), Value: aws.String("secondary")}},
				},
			},
		}
		mockEC2.EXPECT().DescribeNetworkInterfaces(gomock.Any(), gomock.Any(), gomock.Any()).Return(result, nil)
		cache := &EC2InstanceMetadataCache{imds: TypedIMDS{mockMetadata}, ec2SVC: mockEC2, instanceType: "test"}
		vpc.SetInstance("test", 4, 10, 0, []vpc.NetworkCard{{MaximumNetworkInterfaces: 4, NetworkCardIndex: 0}}, "nitro", false)

		metaData, err := cache.DescribeAllENIs(context.Background())
		assert.NoError(t, err, status)
		var ids []string
		for _, eni := range metaData.ENIMetadata {
			ids = append(ids, eni.ENIID)
		}
		assert.ElementsMatch(t, wantIDs, ids, status)
		assert.ElementsMatch(t, wantIDs, metaData.ENIsByNetworkCard[0], status)
		assert.Len(t, metaData.TagMap, len(wantIDs), status)
		ctrl.Finish()
	}
}

func TestAllocENI(t *testing.T) {
	ctrl, mockEC2 := setup(t)
	defer ctrl.Finish()

	mockMetadata := testMetadata(nil)

	ipAddressCount := int32(100)
	subnetResult := &ec2.DescribeSubnetsOutput{
		Subnets: []ec2types.Subnet{{
			AvailableIpAddressCount: &ipAddressCount,
			SubnetId:                aws.String(subnetID),
			Tags: []ec2types.Tag{
				{
					Key:   aws.String("kubernetes.io/role/cni"),
					Value: aws.String("1"),
				},
			},
		}},
	}
	mockEC2.EXPECT().DescribeSubnets(gomock.Any(), gomock.Any(), gomock.Any()).Return(subnetResult, nil)

	cureniID := eniID
	eni := ec2.CreateNetworkInterfaceOutput{NetworkInterface: &ec2types.NetworkInterface{NetworkInterfaceId: &cureniID}}
	mockEC2.EXPECT().CreateNetworkInterface(gomock.Any(), gomock.Any(), gomock.Any()).Return(&eni, nil)

	// 2 ENIs, uses device number 0 3, expect to find free at 1
	ec2ENIs := make([]ec2types.InstanceNetworkInterface, 0)
	deviceNum1 := int32(0)
	ec2ENI := ec2types.InstanceNetworkInterface{Attachment: &ec2types.InstanceNetworkInterfaceAttachment{DeviceIndex: &deviceNum1}}
	ec2ENIs = append(ec2ENIs, ec2ENI)

	deviceNum2 := int32(3)
	ec2ENI = ec2types.InstanceNetworkInterface{Attachment: &ec2types.InstanceNetworkInterfaceAttachment{DeviceIndex: &deviceNum2}}
	ec2ENIs = append(ec2ENIs, ec2ENI)

	result := &ec2.DescribeInstancesOutput{
		Reservations: []ec2types.Reservation{{Instances: []ec2types.Instance{{NetworkInterfaces: ec2ENIs}}}},
	}

	mockEC2.EXPECT().DescribeInstances(gomock.Any(), gomock.Any(), gomock.Any()).Return(result, nil)
	attachmentID := "eni-attach-58ddda9d"
	attachResult := &ec2.AttachNetworkInterfaceOutput{
		AttachmentId: &attachmentID,
	}
	mockEC2.EXPECT().AttachNetworkInterface(gomock.Any(), gomock.Any(), gomock.Any()).Return(attachResult, nil)
	mockEC2.EXPECT().ModifyNetworkInterfaceAttribute(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil, nil)

	cache := &EC2InstanceMetadataCache{
		ec2SVC:             mockEC2,
		imds:               TypedIMDS{mockMetadata},
		instanceType:       "c5n.18xlarge",
		useSubnetDiscovery: true,
	}

	_, err := cache.AllocENI(context.Background(), nil, "", 5, 0, nil)
	assert.NoError(t, err)
}

func TestParseHyperPodProviderID(t *testing.T) {
	cases := []struct {
		name        string
		providerID  string
		wantCluster string
		wantOK      bool
	}{
		{
			name:        "hyperpod node",
			providerID:  "aws:///us-east-1a/sagemaker/cluster/hyperpod-abc123def456-i-0123456789abcdef0",
			wantCluster: "abc123def456",
			wantOK:      true,
		},
		{
			name:       "normal eks node",
			providerID: "aws:///us-east-1a/i-0123456789abcdef0",
			wantOK:     false,
		},
		{
			name:       "empty",
			providerID: "",
			wantOK:     false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cluster, ok := parseHyperPodProviderID(tc.providerID)
			assert.Equal(t, tc.wantOK, ok)
			assert.Equal(t, tc.wantCluster, cluster)
		})
	}
}

// TestInitHyperPodFromProviderID asserts detection is deterministic from the providerID and does not depend on STS.
func TestInitHyperPodFromProviderID(t *testing.T) {
	// Non-HyperPod providerID returns before any STS call and leaves isHyperPod false (EC2 attach path).
	t.Run("non-hyperpod node leaves EC2 attach path", func(t *testing.T) {
		cache := &EC2InstanceMetadataCache{region: "us-east-1"}
		err := cache.InitHyperPodFromProviderID(context.Background(), "aws:///us-east-1a/i-0123456789abcdef0")
		assert.NoError(t, err)
		assert.False(t, cache.sagemakerMeta.isHyperPod)
		assert.Empty(t, cache.sagemakerMeta.hyperPodClusterID)
		assert.Empty(t, cache.sagemakerMeta.hyperPodClusterName)
	})
}

// TestAllocENIHyperPod verifies that on a HyperPod node the ENI is still created
// via ec2:CreateNetworkInterface (customer account), but the attach is delegated to
// sagemaker:AttachClusterNodeNetworkInterface instead of ec2:AttachNetworkInterface.
// AttachNetworkInterface / DescribeInstances must NOT be called on this path.
func TestAllocENIHyperPod(t *testing.T) {
	ctrl, mockEC2 := setup(t)
	defer ctrl.Finish()
	mockSM := mock_sagemakerwrapper.NewMockSageMaker(ctrl)

	mockMetadata := testMetadata(nil)

	ipAddressCount := int32(100)
	subnetResult := &ec2.DescribeSubnetsOutput{
		Subnets: []ec2types.Subnet{{
			AvailableIpAddressCount: &ipAddressCount,
			SubnetId:                aws.String(subnetID),
			Tags: []ec2types.Tag{
				{Key: aws.String("kubernetes.io/role/cni"), Value: aws.String("1")},
			},
		}},
	}
	mockEC2.EXPECT().DescribeSubnets(gomock.Any(), gomock.Any(), gomock.Any()).Return(subnetResult, nil)

	cureniID := eniID
	eni := ec2.CreateNetworkInterfaceOutput{NetworkInterface: &ec2types.NetworkInterface{NetworkInterfaceId: &cureniID}}
	mockEC2.EXPECT().CreateNetworkInterface(gomock.Any(), gomock.Any(), gomock.Any()).Return(&eni, nil)

	// The attach goes through SageMaker, not EC2. Not setting AttachNetworkInterface /
	// DescribeInstances expectations asserts they are not invoked on this path.
	attachmentID := "eni-attach-hyperpod"
	smOut := &sagemaker.AttachClusterNodeNetworkInterfaceOutput{AttachmentId: &attachmentID}
	mockSM.EXPECT().AttachClusterNodeNetworkInterface(gomock.Any(), gomock.Any()).Return(smOut, nil)
	mockEC2.EXPECT().ModifyNetworkInterfaceAttribute(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil, nil)

	cache := &EC2InstanceMetadataCache{
		ec2SVC:             mockEC2,
		imds:               TypedIMDS{mockMetadata},
		instanceType:       "c5n.18xlarge",
		useSubnetDiscovery: true,
		instanceID:         "i-1234567890",
		sagemakerMeta: sagemakerMetadata{
			isHyperPod:          true,
			hyperPodClusterName: "arn:aws:sagemaker:us-west-2:123456789012:cluster/cluster1",
			sagemakerSVC:        mockSM,
		},
	}

	_, err := cache.AllocENI(context.Background(), nil, "", 5, 0, nil)
	assert.NoError(t, err)
}

// TestAttachENIHyperPodNonDefaultNetworkCard verifies that an attach to a network card other than 0 is
// rejected without calling SageMaker, since AttachClusterNodeNetworkInterface always attaches to network card 0.
func TestAttachENIHyperPodNonDefaultNetworkCard(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	mockSM := mock_sagemakerwrapper.NewMockSageMaker(ctrl)

	cache := &EC2InstanceMetadataCache{
		instanceID:    "i-1234567890",
		sagemakerMeta: sagemakerMetadata{isHyperPod: true, sagemakerSVC: mockSM},
	}

	_, err := cache.attachENI(context.Background(), eniID, 1, 0)
	assert.Error(t, err)
}

func TestAllocENINoFreeDevice(t *testing.T) {
	ctrl, mockEC2 := setup(t)
	defer ctrl.Finish()

	mockMetadata := testMetadata(nil)

	// test no free index. The device index is picked before the ENI is created, so no
	// DescribeSubnets/CreateNetworkInterface/DeleteNetworkInterface calls are expected.
	ec2ENIs := make([]ec2types.InstanceNetworkInterface, 0)

	for i := 0; i < maxENIs; i++ {
		deviceNum := int32(i)
		ec2ENI := ec2types.InstanceNetworkInterface{Attachment: &ec2types.InstanceNetworkInterfaceAttachment{DeviceIndex: &deviceNum, NetworkCardIndex: aws.Int32(0)}}
		ec2ENIs = append(ec2ENIs, ec2ENI)
	}
	result := &ec2.DescribeInstancesOutput{
		Reservations: []ec2types.Reservation{{Instances: []ec2types.Instance{{NetworkInterfaces: ec2ENIs}}}},
	}

	mockEC2.EXPECT().DescribeInstances(gomock.Any(), gomock.Any(), gomock.Any()).Return(result, nil)

	cache := &EC2InstanceMetadataCache{
		ec2SVC:             mockEC2,
		imds:               TypedIMDS{mockMetadata},
		instanceType:       "c5n.18xlarge",
		useSubnetDiscovery: true,
	}

	_, err := cache.AllocENI(context.Background(), nil, "", 5, 0, nil)
	assert.Error(t, err)
}

func TestAllocENIMaxReached(t *testing.T) {
	ctrl, mockEC2 := setup(t)
	defer ctrl.Finish()

	mockMetadata := testMetadata(nil)

	ipAddressCount := int32(100)
	subnetResult := &ec2.DescribeSubnetsOutput{
		Subnets: []ec2types.Subnet{{
			AvailableIpAddressCount: &ipAddressCount,
			SubnetId:                aws.String(subnetID),
			Tags: []ec2types.Tag{
				{
					Key:   aws.String("kubernetes.io/role/cni"),
					Value: aws.String("1"),
				},
			},
		}},
	}
	mockEC2.EXPECT().DescribeSubnets(gomock.Any(), gomock.Any(), gomock.Any()).Return(subnetResult, nil)

	cureniID := eniID
	eni := ec2.CreateNetworkInterfaceOutput{NetworkInterface: &ec2types.NetworkInterface{NetworkInterfaceId: &cureniID}}
	mockEC2.EXPECT().CreateNetworkInterface(gomock.Any(), gomock.Any(), gomock.Any()).Return(&eni, nil)

	// 2 ENIs, uses device number 0 3, expect to find free at 1
	ec2ENIs := make([]ec2types.InstanceNetworkInterface, 0)
	deviceNum1 := int32(0)
	ec2ENI := ec2types.InstanceNetworkInterface{Attachment: &ec2types.InstanceNetworkInterfaceAttachment{DeviceIndex: &deviceNum1}}
	ec2ENIs = append(ec2ENIs, ec2ENI)

	deviceNum2 := int32(3)
	ec2ENI = ec2types.InstanceNetworkInterface{Attachment: &ec2types.InstanceNetworkInterfaceAttachment{DeviceIndex: &deviceNum2}}
	ec2ENIs = append(ec2ENIs, ec2ENI)

	result := &ec2.DescribeInstancesOutput{
		Reservations: []ec2types.Reservation{{Instances: []ec2types.Instance{{NetworkInterfaces: ec2ENIs}}}},
	}

	mockEC2.EXPECT().DescribeInstances(gomock.Any(), gomock.Any(), gomock.Any()).Return(result, nil)
	mockEC2.EXPECT().AttachNetworkInterface(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil, errors.New("AttachmentLimitExceeded"))
	mockEC2.EXPECT().DeleteNetworkInterface(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil, nil)

	cache := &EC2InstanceMetadataCache{
		ec2SVC:             mockEC2,
		imds:               TypedIMDS{mockMetadata},
		instanceType:       "c5n.18xlarge",
		useSubnetDiscovery: true,
	}

	_, err := cache.AllocENI(context.Background(), nil, "", 5, 0, nil)
	assert.Error(t, err)
}

// pendingENIID is a secondary ENI the tests treat as pending.
const pendingENIID = "eni-pending01"

// ownENIDescription is the description ipamd gives ENIs it creates for the test instance.
const ownENIDescription = eniDescriptionPrefix + instanceID

// testENI describes one ENI attachment in a DescribeInstances result.
type testENI struct {
	id          string
	description string
	card        int32
	device      int32
	status      ec2types.AttachmentStatus
}

// instanceWithENIs builds a DescribeInstances result containing the given ENI attachments.
func instanceWithENIs(enis ...testENI) *ec2.DescribeInstancesOutput {
	out := make([]ec2types.InstanceNetworkInterface, 0, len(enis))
	for _, e := range enis {
		out = append(out, ec2types.InstanceNetworkInterface{
			NetworkInterfaceId: aws.String(e.id),
			Description:        aws.String(e.description),
			Attachment: &ec2types.InstanceNetworkInterfaceAttachment{
				NetworkCardIndex: aws.Int32(e.card),
				DeviceIndex:      aws.Int32(e.device),
				Status:           e.status,
			},
		})
	}
	return &ec2.DescribeInstancesOutput{
		Reservations: []ec2types.Reservation{{Instances: []ec2types.Instance{{NetworkInterfaces: out}}}},
	}
}

// primaryAttached is the node's primary ENI, attached at device index 0 on network card 0.
var primaryAttached = testENI{id: primaryeniID, card: 0, device: 0, status: ec2types.AttachmentStatusAttached}

// expectFreeDeviceIndex mocks the DescribeInstances call AllocENI makes before creating the ENI,
// with only the primary ENI attached so a device index is free.
func expectFreeDeviceIndex(mockEC2 *mock_ec2wrapper.MockEC2) {
	mockEC2.EXPECT().DescribeInstances(gomock.Any(), gomock.Any(), gomock.Any()).Return(instanceWithENIs(primaryAttached), nil)
}

func newPendingENITestCache(mockEC2 *mock_ec2wrapper.MockEC2) *EC2InstanceMetadataCache {
	return &EC2InstanceMetadataCache{ec2SVC: mockEC2, instanceType: "m5.xlarge", instanceID: instanceID}
}

// TestAllocENIPendingAttachment covers issue #3985: when an ENI this node created is still attaching
// (e.g. the shared EBS/ENI attachment limit is full), AllocENI must not create another ENI.
// No CreateNetworkInterface/AttachNetworkInterface expectations are set, so any such call fails the test.
func TestAllocENIPendingAttachment(t *testing.T) {
	ctrl, mockEC2 := setup(t)
	defer ctrl.Finish()

	mockEC2.EXPECT().DescribeInstances(gomock.Any(), gomock.Any(), gomock.Any()).Return(instanceWithENIs(
		primaryAttached,
		testENI{id: pendingENIID, description: ownENIDescription, card: 0, device: 1, status: ec2types.AttachmentStatusAttaching},
	), nil)

	_, err := newPendingENITestCache(mockEC2).AllocENI(context.Background(), nil, "", 5, 0, []string{primaryeniID})
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "still attaching")
}

// TestAllocENIUnadoptedAttachedENI covers issue #3985: once the pending ENI is attached but ipamd has not
// added it to the datastore yet, AllocENI must still not create another ENI.
func TestAllocENIUnadoptedAttachedENI(t *testing.T) {
	ctrl, mockEC2 := setup(t)
	defer ctrl.Finish()

	mockEC2.EXPECT().DescribeInstances(gomock.Any(), gomock.Any(), gomock.Any()).Return(instanceWithENIs(
		primaryAttached,
		testENI{id: pendingENIID, description: ownENIDescription, card: 0, device: 1, status: ec2types.AttachmentStatusAttached},
	), nil)

	_, err := newPendingENITestCache(mockEC2).AllocENI(context.Background(), nil, "", 5, 0, []string{primaryeniID})
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "not yet added to the datastore")
}

// TestAWSGetFreeDeviceNumberAdoptedENIDoesNotBlock checks that an ENI this node created that is already
// in the datastore does not block allocation.
func TestAWSGetFreeDeviceNumberAdoptedENIDoesNotBlock(t *testing.T) {
	ctrl, mockEC2 := setup(t)
	defer ctrl.Finish()

	mockEC2.EXPECT().DescribeInstances(gomock.Any(), gomock.Any(), gomock.Any()).Return(instanceWithENIs(
		primaryAttached,
		testENI{id: pendingENIID, description: ownENIDescription, card: 0, device: 1, status: ec2types.AttachmentStatusAttached},
	), nil)

	device, err := newPendingENITestCache(mockEC2).awsGetFreeDeviceNumber(context.Background(), 0, []string{primaryeniID, pendingENIID})
	assert.NoError(t, err)
	assert.Equal(t, 2, device)
}

// TestAWSGetFreeDeviceNumberIgnoresOtherENIs checks that ENIs not created by ipamd for this node (for
// example a trunk ENI, or an ENI created for another instance) never block allocation, whatever their state.
func TestAWSGetFreeDeviceNumberIgnoresOtherENIs(t *testing.T) {
	ctrl, mockEC2 := setup(t)
	defer ctrl.Finish()

	mockEC2.EXPECT().DescribeInstances(gomock.Any(), gomock.Any(), gomock.Any()).Return(instanceWithENIs(
		primaryAttached,
		testENI{id: "eni-trunk", description: "trunk eni", card: 0, device: 1, status: ec2types.AttachmentStatusAttaching},
		testENI{id: "eni-other", description: eniDescriptionPrefix + "i-someotherinstance", card: 0, device: 2, status: ec2types.AttachmentStatusAttached},
	), nil)

	device, err := newPendingENITestCache(mockEC2).awsGetFreeDeviceNumber(context.Background(), 0, []string{primaryeniID})
	assert.NoError(t, err)
	assert.Equal(t, 3, device)
}

// TestAWSGetFreeDeviceNumberIgnoresUnmanagedENI checks that an unmanaged ENI, which ipamd never adds to
// the datastore, does not block allocation.
func TestAWSGetFreeDeviceNumberIgnoresUnmanagedENI(t *testing.T) {
	ctrl, mockEC2 := setup(t)
	defer ctrl.Finish()

	mockEC2.EXPECT().DescribeInstances(gomock.Any(), gomock.Any(), gomock.Any()).Return(instanceWithENIs(
		primaryAttached,
		testENI{id: pendingENIID, description: ownENIDescription, card: 0, device: 1, status: ec2types.AttachmentStatusAttached},
	), nil)

	cache := newPendingENITestCache(mockEC2)
	cache.SetUnmanagedENIs([]string{pendingENIID})
	device, err := cache.awsGetFreeDeviceNumber(context.Background(), 0, []string{primaryeniID})
	assert.NoError(t, err)
	assert.Equal(t, 2, device)
}

// TestAWSGetFreeDeviceNumberUnadoptedTimeout checks that AllocENI stops waiting for an attached ENI that
// has not been added to the datastore within unadoptedENITimeout, so it cannot block allocation for good.
func TestAWSGetFreeDeviceNumberUnadoptedTimeout(t *testing.T) {
	ctrl, mockEC2 := setup(t)
	defer ctrl.Finish()

	mockEC2.EXPECT().DescribeInstances(gomock.Any(), gomock.Any(), gomock.Any()).Return(instanceWithENIs(
		primaryAttached,
		testENI{id: pendingENIID, description: ownENIDescription, card: 0, device: 1, status: ec2types.AttachmentStatusAttached},
	), nil)

	cache := newPendingENITestCache(mockEC2)
	cache.unadoptedENIs = map[int]map[string]time.Time{0: {pendingENIID: time.Now().Add(-unadoptedENITimeout - time.Second)}}
	device, err := cache.awsGetFreeDeviceNumber(context.Background(), 0, []string{primaryeniID})
	assert.NoError(t, err)
	assert.Equal(t, 2, device)
}

// TestAWSGetFreeDeviceNumberForgetsAdoptedENI checks that once the pending ENI is in the datastore, its
// timer is dropped, so a later unadopted state for the same ENI starts a fresh timeout.
func TestAWSGetFreeDeviceNumberForgetsAdoptedENI(t *testing.T) {
	ctrl, mockEC2 := setup(t)
	defer ctrl.Finish()

	result := instanceWithENIs(
		primaryAttached,
		testENI{id: pendingENIID, description: ownENIDescription, card: 0, device: 1, status: ec2types.AttachmentStatusAttached},
	)
	mockEC2.EXPECT().DescribeInstances(gomock.Any(), gomock.Any(), gomock.Any()).Return(result, nil).Times(2)

	cache := newPendingENITestCache(mockEC2)
	_, err := cache.awsGetFreeDeviceNumber(context.Background(), 0, []string{primaryeniID})
	assert.Error(t, err)
	assert.Contains(t, cache.unadoptedENIs[0], pendingENIID)

	_, err = cache.awsGetFreeDeviceNumber(context.Background(), 0, []string{primaryeniID, pendingENIID})
	assert.NoError(t, err)
	assert.NotContains(t, cache.unadoptedENIs[0], pendingENIID)
}

// TestAllocENIDeviceIndicesFull covers issue #3985: when every device index allowed for the network
// card is in use, AllocENI must fail without creating (and then deleting) an ENI.
func TestAllocENIDeviceIndicesFull(t *testing.T) {
	ctrl, mockEC2 := setup(t)
	defer ctrl.Finish()

	// m5.xlarge allows 4 ENIs on network card 0.
	mockEC2.EXPECT().DescribeInstances(gomock.Any(), gomock.Any(), gomock.Any()).Return(instanceWithENIs(
		primaryAttached,
		testENI{id: "eni-1", card: 0, device: 1, status: ec2types.AttachmentStatusAttached},
		testENI{id: "eni-2", card: 0, device: 2, status: ec2types.AttachmentStatusAttached},
		testENI{id: "eni-3", card: 0, device: 3, status: ec2types.AttachmentStatusAttached},
	), nil)

	_, err := newPendingENITestCache(mockEC2).AllocENI(context.Background(), nil, "", 5, 0, nil)
	assert.Error(t, err)
}

// TestAWSGetFreeDeviceNumberCappedAtCardLimit checks the device index search stops at the
// network card's ENI limit instead of maxENIs.
func TestAWSGetFreeDeviceNumberCappedAtCardLimit(t *testing.T) {
	ctrl, mockEC2 := setup(t)
	defer ctrl.Finish()

	mockEC2.EXPECT().DescribeInstances(gomock.Any(), gomock.Any(), gomock.Any()).Return(instanceWithENIs(
		primaryAttached,
		testENI{id: "eni-1", card: 0, device: 1, status: ec2types.AttachmentStatusAttached},
		testENI{id: "eni-2", card: 0, device: 2, status: ec2types.AttachmentStatusAttached},
		testENI{id: "eni-3", card: 0, device: 3, status: ec2types.AttachmentStatusAttached},
	), nil)

	_, err := newPendingENITestCache(mockEC2).awsGetFreeDeviceNumber(context.Background(), 0, nil)
	assert.Error(t, err)
}

// TestAWSGetFreeDeviceNumberIgnoresAttachingOnOtherCard checks that a pending ENI on a different
// network card does not block allocation on this card.
func TestAWSGetFreeDeviceNumberIgnoresAttachingOnOtherCard(t *testing.T) {
	ctrl, mockEC2 := setup(t)
	defer ctrl.Finish()

	mockEC2.EXPECT().DescribeInstances(gomock.Any(), gomock.Any(), gomock.Any()).Return(instanceWithENIs(
		primaryAttached,
		testENI{id: pendingENIID, description: ownENIDescription, card: 1, device: 0, status: ec2types.AttachmentStatusAttaching},
	), nil)

	device, err := newPendingENITestCache(mockEC2).awsGetFreeDeviceNumber(context.Background(), 0, []string{primaryeniID})
	assert.NoError(t, err)
	assert.Equal(t, 1, device)
}

func TestAllocENIWithIPAddresses(t *testing.T) {
	ctrl, mockEC2 := setup(t)
	defer ctrl.Finish()

	ipAddressCount := int32(100)
	subnetResult := &ec2.DescribeSubnetsOutput{
		Subnets: []ec2types.Subnet{{
			AvailableIpAddressCount: &ipAddressCount,
			SubnetId:                aws.String(subnetID),
			Tags: []ec2types.Tag{
				{
					Key:   aws.String("kubernetes.io/role/cni"),
					Value: aws.String("1"),
				},
			},
		}},
	}
	mockEC2.EXPECT().DescribeSubnets(gomock.Any(), gomock.Any(), gomock.Any()).Return(subnetResult, nil)

	// when required IP numbers(5) is below ENI's limit(30)
	currentEniID := eniID
	eni := ec2.CreateNetworkInterfaceOutput{NetworkInterface: &ec2types.NetworkInterface{NetworkInterfaceId: &currentEniID}}
	mockEC2.EXPECT().CreateNetworkInterface(gomock.Any(), gomock.Any(), gomock.Any()).Return(&eni, nil)

	ec2ENIs := make([]ec2types.InstanceNetworkInterface, 0)
	deviceNum1 := int32(0)
	ec2ENI := ec2types.InstanceNetworkInterface{Attachment: &ec2types.InstanceNetworkInterfaceAttachment{DeviceIndex: &deviceNum1}}
	ec2ENIs = append(ec2ENIs, ec2ENI)

	deviceNum2 := int32(3)
	ec2ENI = ec2types.InstanceNetworkInterface{Attachment: &ec2types.InstanceNetworkInterfaceAttachment{DeviceIndex: &deviceNum2}}
	ec2ENIs = append(ec2ENIs, ec2ENI)

	result := &ec2.DescribeInstancesOutput{
		Reservations: []ec2types.Reservation{{Instances: []ec2types.Instance{{NetworkInterfaces: ec2ENIs}}}},
	}
	mockEC2.EXPECT().DescribeInstances(gomock.Any(), gomock.Any(), gomock.Any()).Return(result, nil)
	attachmentID := "eni-attach-58ddda9d"
	attachResult := &ec2.AttachNetworkInterfaceOutput{
		AttachmentId: &attachmentID,
	}
	mockEC2.EXPECT().AttachNetworkInterface(gomock.Any(), gomock.Any(), gomock.Any()).Return(attachResult, nil)
	mockEC2.EXPECT().ModifyNetworkInterfaceAttribute(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil, nil)

	cache := &EC2InstanceMetadataCache{ec2SVC: mockEC2, instanceType: "c5n.18xlarge", useSubnetDiscovery: true}
	_, err := cache.AllocENI(context.Background(), nil, subnetID, 5, 0, nil)
	assert.NoError(t, err)

	// when required IP numbers(50) is higher than ENI's limit(49)
	mockEC2.EXPECT().DescribeSubnets(gomock.Any(), gomock.Any(), gomock.Any()).Return(subnetResult, nil)
	mockEC2.EXPECT().CreateNetworkInterface(gomock.Any(), gomock.Any(), gomock.Any()).Return(&eni, nil)
	mockEC2.EXPECT().DescribeInstances(gomock.Any(), gomock.Any(), gomock.Any()).Return(result, nil)
	mockEC2.EXPECT().AttachNetworkInterface(gomock.Any(), gomock.Any(), gomock.Any()).Return(attachResult, nil)
	mockEC2.EXPECT().ModifyNetworkInterfaceAttribute(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil, nil)
	cache = &EC2InstanceMetadataCache{ec2SVC: mockEC2, instanceType: "c5n.18xlarge", useSubnetDiscovery: true}
	_, err = cache.AllocENI(context.Background(), nil, subnetID, 49, 0, nil)
	assert.NoError(t, err)
}

func TestAllocENIWithIPAddressesAlreadyFull(t *testing.T) {
	ctrl, mockEC2 := setup(t)
	defer ctrl.Finish()

	mockMetadata := testMetadata(nil)

	ipAddressCount := int32(100)
	subnetResult := &ec2.DescribeSubnetsOutput{
		Subnets: []ec2types.Subnet{{
			AvailableIpAddressCount: &ipAddressCount,
			SubnetId:                aws.String(subnetID),
			Tags: []ec2types.Tag{
				{
					Key:   aws.String("kubernetes.io/role/cni"),
					Value: aws.String("1"),
				},
			},
		}},
	}
	mockEC2.EXPECT().DescribeSubnets(gomock.Any(), gomock.Any(), gomock.Any()).Return(subnetResult, nil)

	retErr := &smithy.GenericAPIError{Code: "PrivateIpAddressLimitExceeded", Message: "Too many IPs already allocated"}
	mockEC2.EXPECT().CreateNetworkInterface(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil, retErr)
	expectFreeDeviceIndex(mockEC2)

	cache := &EC2InstanceMetadataCache{
		ec2SVC:             mockEC2,
		imds:               TypedIMDS{mockMetadata},
		instanceType:       "t3.xlarge",
		useSubnetDiscovery: true,
	}
	_, err := cache.AllocENI(context.Background(), nil, "", 14, 0, nil)
	assert.Error(t, err)
}

func TestAllocENIWithPrefixAddresses(t *testing.T) {
	ctrl, mockEC2 := setup(t)
	defer ctrl.Finish()

	mockMetadata := testMetadata(nil)

	ipAddressCount := int32(100)
	subnetResult := &ec2.DescribeSubnetsOutput{
		Subnets: []ec2types.Subnet{{
			AvailableIpAddressCount: &ipAddressCount,
			SubnetId:                aws.String(subnetID),
			Tags: []ec2types.Tag{
				{
					Key:   aws.String("kubernetes.io/role/cni"),
					Value: aws.String("1"),
				},
			},
		}},
	}
	mockEC2.EXPECT().DescribeSubnets(gomock.Any(), gomock.Any(), gomock.Any()).Return(subnetResult, nil)

	currentEniID := eniID
	eni := ec2.CreateNetworkInterfaceOutput{NetworkInterface: &ec2types.NetworkInterface{NetworkInterfaceId: &currentEniID}}
	mockEC2.EXPECT().CreateNetworkInterface(gomock.Any(), gomock.Any(), gomock.Any()).Return(&eni, nil)

	ec2ENIs := make([]ec2types.InstanceNetworkInterface, 0)
	deviceNum1 := int32(0)
	ec2ENI := ec2types.InstanceNetworkInterface{Attachment: &ec2types.InstanceNetworkInterfaceAttachment{DeviceIndex: &deviceNum1}}
	ec2ENIs = append(ec2ENIs, ec2ENI)

	deviceNum2 := int32(3)
	ec2ENI = ec2types.InstanceNetworkInterface{Attachment: &ec2types.InstanceNetworkInterfaceAttachment{DeviceIndex: &deviceNum2}}
	ec2ENIs = append(ec2ENIs, ec2ENI)

	result := &ec2.DescribeInstancesOutput{
		Reservations: []ec2types.Reservation{{Instances: []ec2types.Instance{{NetworkInterfaces: ec2ENIs}}}},
	}
	mockEC2.EXPECT().DescribeInstances(gomock.Any(), gomock.Any(), gomock.Any()).Return(result, nil)
	attachmentID := "eni-attach-58ddda9d"
	attachResult := &ec2.AttachNetworkInterfaceOutput{
		AttachmentId: &attachmentID,
	}
	mockEC2.EXPECT().AttachNetworkInterface(gomock.Any(), gomock.Any(), gomock.Any()).Return(attachResult, nil)
	mockEC2.EXPECT().ModifyNetworkInterfaceAttribute(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil, nil)

	cache := &EC2InstanceMetadataCache{
		ec2SVC:                 mockEC2,
		imds:                   TypedIMDS{mockMetadata},
		instanceType:           "c5n.18xlarge",
		enablePrefixDelegation: true,
		useSubnetDiscovery:     true,
	}
	_, err := cache.AllocENI(context.Background(), nil, subnetID, 1, 0, nil)
	assert.NoError(t, err)
}

func TestAllocENIWithPrefixesAlreadyFull(t *testing.T) {
	ctrl, mockEC2 := setup(t)
	defer ctrl.Finish()

	mockMetadata := testMetadata(nil)

	ipAddressCount := int32(100)
	subnetResult := &ec2.DescribeSubnetsOutput{
		Subnets: []ec2types.Subnet{{
			AvailableIpAddressCount: &ipAddressCount,
			SubnetId:                aws.String(subnetID),
			Tags: []ec2types.Tag{
				{
					Key:   aws.String("kubernetes.io/role/cni"),
					Value: aws.String("1"),
				},
			},
		}},
	}
	mockEC2.EXPECT().DescribeSubnets(gomock.Any(), gomock.Any(), gomock.Any()).Return(subnetResult, nil)

	retErr := &smithy.GenericAPIError{Code: "PrivateIpAddressLimitExceeded", Message: "Too many IPs already allocated"}
	mockEC2.EXPECT().CreateNetworkInterface(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil, retErr)
	expectFreeDeviceIndex(mockEC2)

	cache := &EC2InstanceMetadataCache{
		ec2SVC:                 mockEC2,
		imds:                   TypedIMDS{mockMetadata},
		instanceType:           "c5n.18xlarge",
		enablePrefixDelegation: true,
		useSubnetDiscovery:     true,
	}
	_, err := cache.AllocENI(context.Background(), nil, "", 1, 0, nil)
	assert.Error(t, err)
}

func TestFreeENI(t *testing.T) {
	ctrl, mockEC2 := setup(t)
	defer ctrl.Finish()

	attachmentID := eniAttachID
	attachment := &ec2types.NetworkInterfaceAttachment{AttachmentId: &attachmentID}
	result := &ec2.DescribeNetworkInterfacesOutput{
		NetworkInterfaces: []ec2types.NetworkInterface{{Attachment: attachment}},
	}
	mockEC2.EXPECT().DescribeNetworkInterfaces(gomock.Any(), gomock.Any(), gomock.Any()).Return(result, nil)
	mockEC2.EXPECT().DetachNetworkInterface(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil, nil)
	mockEC2.EXPECT().DeleteNetworkInterface(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil, nil)

	cache := &EC2InstanceMetadataCache{
		ec2SVC: mockEC2,
	}

	err := cache.freeENI(context.Background(), "test-eni", time.Millisecond, time.Millisecond)
	assert.NoError(t, err)
}

func TestFreeENIRetry(t *testing.T) {
	ctrl, mockEC2 := setup(t)
	defer ctrl.Finish()

	attachmentID := eniAttachID
	attachment := &ec2types.NetworkInterfaceAttachment{AttachmentId: &attachmentID}
	result := &ec2.DescribeNetworkInterfacesOutput{
		NetworkInterfaces: []ec2types.NetworkInterface{{Attachment: attachment}},
	}
	mockEC2.EXPECT().DescribeNetworkInterfaces(gomock.Any(), gomock.Any(), gomock.Any()).Return(result, nil)

	// retry 2 times
	mockEC2.EXPECT().DetachNetworkInterface(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil, nil)
	mockEC2.EXPECT().DeleteNetworkInterface(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil, errors.New("testing retrying delete"))
	mockEC2.EXPECT().DeleteNetworkInterface(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil, nil)

	cache := &EC2InstanceMetadataCache{
		ec2SVC: mockEC2,
	}

	err := cache.freeENI(context.Background(), "test-eni", time.Millisecond, time.Millisecond)
	assert.NoError(t, err)
}

func TestAwsAPIErrInc(t *testing.T) {
	// Reset metrics before test
	prometheusmetrics.AwsAPIErr.Reset()

	// Test case 1: AWS error
	awsErr := &smithy.GenericAPIError{
		Code:    "InvalidParameterException",
		Message: "The parameter is invalid",
		Fault:   smithy.FaultUnknown,
	}
	awsAPIErrInc("CreateNetworkInterface", awsErr)

	// Verify metric was incremented with correct labels
	count := testutil.ToFloat64(prometheusmetrics.AwsAPIErr.With(prometheus.Labels{
		"api":   "CreateNetworkInterface",
		"error": "InvalidParameterException",
	}))
	assert.Equal(t, float64(1), count)

	// Test case 2: Non-AWS error
	regularErr := errors.New("some other error")
	awsAPIErrInc("CreateNetworkInterface", regularErr)

	// Verify metric was not incremented for non-AWS error
	count = testutil.ToFloat64(prometheusmetrics.AwsAPIErr.With(prometheus.Labels{
		"api":   "CreateNetworkInterface",
		"error": "InvalidParameterException",
	}))
	assert.Equal(t, float64(1), count)
}

func TestFreeENIRetryMax(t *testing.T) {
	ctrl, mockEC2 := setup(t)
	defer ctrl.Finish()

	attachmentID := eniAttachID
	attachment := &ec2types.NetworkInterfaceAttachment{AttachmentId: &attachmentID}
	result := &ec2.DescribeNetworkInterfacesOutput{
		NetworkInterfaces: []ec2types.NetworkInterface{{Attachment: attachment}},
	}
	mockEC2.EXPECT().DescribeNetworkInterfaces(gomock.Any(), gomock.Any(), gomock.Any()).Return(result, nil)
	mockEC2.EXPECT().DetachNetworkInterface(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil, nil)

	for i := 0; i < maxENIEC2APIRetries; i++ {
		mockEC2.EXPECT().DeleteNetworkInterface(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil, errors.New("testing retrying delete"))
	}

	cache := &EC2InstanceMetadataCache{
		ec2SVC: mockEC2,
	}

	err := cache.freeENI(context.Background(), "test-eni", time.Millisecond, time.Millisecond)
	assert.Error(t, err)
}

func TestFreeENIDescribeErr(t *testing.T) {
	ctrl, mockEC2 := setup(t)
	defer ctrl.Finish()

	mockEC2.EXPECT().DescribeNetworkInterfaces(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil, errors.New("Error on DescribeNetworkInterfacesWithContext"))

	cache := &EC2InstanceMetadataCache{
		ec2SVC: mockEC2,
	}

	err := cache.FreeENI(context.Background(), "test-eni")
	assert.Error(t, err)
}

func TestDescribeInstanceTypes(t *testing.T) {
	ctrl, mockEC2 := setup(t)
	defer ctrl.Finish()
	mockEC2.EXPECT().DescribeInstanceTypes(gomock.Any(), gomock.Any(), gomock.Any()).Return(&ec2.DescribeInstanceTypesOutput{
		InstanceTypes: []ec2types.InstanceTypeInfo{
			{
				InstanceType: "not-there", NetworkInfo: &ec2types.NetworkInfo{
					MaximumNetworkInterfaces:  aws.Int32(9),
					Ipv4AddressesPerInterface: aws.Int32(99),
				},
			},
		},
		NextToken: nil,
	}, nil)

	cache := &EC2InstanceMetadataCache{ec2SVC: mockEC2}
	cache.instanceType = "not-there"
	err := cache.FetchInstanceTypeLimits(context.Background())
	assert.NoError(t, err)
	value := cache.GetENILimit()
	assert.Equal(t, 9, value)
	pv4Limit := cache.GetENIIPv4Limit()
	assert.Equal(t, 98, pv4Limit)
}

func TestAllocIPAddress(t *testing.T) {
	ctrl, mockEC2 := setup(t)
	defer ctrl.Finish()

	mockEC2.EXPECT().AssignPrivateIpAddresses(gomock.Any(), gomock.Any(), gomock.Any()).Return(&ec2.AssignPrivateIpAddressesOutput{}, nil)

	cache := &EC2InstanceMetadataCache{ec2SVC: mockEC2}
	err := cache.AllocIPAddress(context.Background(), "eni-id")
	assert.NoError(t, err)
}

func TestAllocIPAddressOnErr(t *testing.T) {
	ctrl, mockEC2 := setup(t)
	defer ctrl.Finish()

	mockEC2.EXPECT().AssignPrivateIpAddresses(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil, errors.New("Error on AssignPrivateIpAddressesWithContext"))

	cache := &EC2InstanceMetadataCache{ec2SVC: mockEC2}
	err := cache.AllocIPAddress(context.Background(), "eni-id")
	assert.Error(t, err)
}

func TestAllocIPAddresses(t *testing.T) {
	ctrl, mockEC2 := setup(t)
	defer ctrl.Finish()

	// when required IP numbers(5) is below ENI's limit(30)
	input := &ec2.AssignPrivateIpAddressesInput{
		NetworkInterfaceId:             aws.String(eniID),
		SecondaryPrivateIpAddressCount: aws.Int32(5),
	}
	mockEC2.EXPECT().AssignPrivateIpAddresses(gomock.Any(), input, gomock.Any()).Return(nil, nil)

	cache := &EC2InstanceMetadataCache{ec2SVC: mockEC2, instanceType: "c5n.18xlarge"}
	_, err := cache.AllocIPAddresses(context.Background(), eniID, 5)
	assert.NoError(t, err)

	// when required IP numbers(50) is higher than ENI's limit(49)
	input = &ec2.AssignPrivateIpAddressesInput{
		NetworkInterfaceId:             aws.String(eniID),
		SecondaryPrivateIpAddressCount: aws.Int32(49),
	}
	addresses := make([]ec2types.AssignedPrivateIpAddress, 49)
	output := ec2.AssignPrivateIpAddressesOutput{
		AssignedPrivateIpAddresses: addresses,
		NetworkInterfaceId:         aws.String(eniID),
	}
	mockEC2.EXPECT().AssignPrivateIpAddresses(gomock.Any(), input, gomock.Any()).Return(&output, nil)

	cache = &EC2InstanceMetadataCache{ec2SVC: mockEC2, instanceType: "c5n.18xlarge"}
	_, err = cache.AllocIPAddresses(context.Background(), eniID, 50)
	assert.NoError(t, err)

	// Adding 0 should do nothing
	_, err = cache.AllocIPAddresses(context.Background(), eniID, 0)
	assert.NoError(t, err)
}

func TestAllocIPAddressesAlreadyFull(t *testing.T) {
	ctrl, mockEC2 := setup(t)
	defer ctrl.Finish()
	// The required IP numbers(14) is the ENI's limit(14)
	input := &ec2.AssignPrivateIpAddressesInput{
		NetworkInterfaceId:             aws.String(eniID),
		SecondaryPrivateIpAddressCount: aws.Int32(14),
	}
	cache := &EC2InstanceMetadataCache{ec2SVC: mockEC2, instanceType: "t3.xlarge"}

	retErr := &smithy.GenericAPIError{Code: "PrivateIpAddressLimitExceeded", Message: "Too many IPs already allocated"}
	mockEC2.EXPECT().AssignPrivateIpAddresses(gomock.Any(), input, gomock.Any()).Return(nil, retErr)
	// If EC2 says that all IPs are already attached, then DS is out of sync so alloc will fail
	_, err := cache.AllocIPAddresses(context.Background(), eniID, 14)
	assert.Error(t, err)
}

func TestAllocPrefixAddresses(t *testing.T) {
	ctrl, mockEC2 := setup(t)
	defer ctrl.Finish()

	// Allocate 1 prefix for the ENI
	input := &ec2.AssignPrivateIpAddressesInput{
		NetworkInterfaceId: aws.String(eniID),
		Ipv4PrefixCount:    aws.Int32(1),
	}
	mockEC2.EXPECT().AssignPrivateIpAddresses(gomock.Any(), input, gomock.Any()).Return(nil, nil)

	cache := &EC2InstanceMetadataCache{ec2SVC: mockEC2, instanceType: "c5n.18xlarge", enablePrefixDelegation: true}
	_, err := cache.AllocIPAddresses(context.Background(), eniID, 1)
	assert.NoError(t, err)

	// Adding 0 should do nothing
	_, err = cache.AllocIPAddresses(context.Background(), eniID, 0)
	assert.NoError(t, err)
}

func TestAllocPrefixesAlreadyFull(t *testing.T) {
	ctrl, mockEC2 := setup(t)
	defer ctrl.Finish()
	// The required Prefixes (1) is the ENI's limit(1)
	input := &ec2.AssignPrivateIpAddressesInput{
		NetworkInterfaceId: aws.String(eniID),
		Ipv4PrefixCount:    aws.Int32(1),
	}
	cache := &EC2InstanceMetadataCache{ec2SVC: mockEC2, instanceType: "t3.xlarge", enablePrefixDelegation: true}

	retErr := &smithy.GenericAPIError{Code: "PrivateIpAddressLimitExceeded", Message: "Too many IPs already allocated"}
	mockEC2.EXPECT().AssignPrivateIpAddresses(gomock.Any(), input, gomock.Any()).Return(nil, retErr)
	// If EC2 says that all IPs are already attached, then DS is out of sync so alloc will fail
	_, err := cache.AllocIPAddresses(context.Background(), eniID, 1)
	assert.Error(t, err)
}

func Test_badENIID(t *testing.T) {
	tests := []struct {
		name   string
		errMsg string
		want   string
	}{
		{"Just a regular string", "Just a string", ""},
		{"Actual error message", "The networkInterface ID 'eni-00000088' does not exist", "eni-00000088"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := badENIID(tt.errMsg); got != tt.want {
				t.Errorf("badENIID() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestEC2InstanceMetadataCache_waitForENIAndIPsAttached(t *testing.T) {
	type args struct {
		eni                        string
		foundSecondaryIPs          int
		wantedSecondaryIPs         int
		maxBackoffDelay            time.Duration
		times                      int
		enableIpv4PrefixDelegation bool
	}
	eni1Metadata := ENIMetadata{
		ENIID:         eniID,
		IPv4Addresses: nil,
		IPv4Prefixes:  nil,
		SubnetID:      subnetID,
	}
	isPrimary := true
	notPrimary := false
	primaryIP := eni2PrivateIP
	secondaryIP1 := primaryIP + "0"
	secondaryIP2 := primaryIP + "1"
	eni2Metadata := ENIMetadata{
		ENIID:          eni2ID,
		MAC:            eni2MAC,
		DeviceNumber:   1,
		SubnetIPv4CIDR: subnetCIDR,
		IPv4Addresses: []ec2types.NetworkInterfacePrivateIpAddress{
			{
				Primary:          &isPrimary,
				PrivateIpAddress: &primaryIP,
			}, {
				Primary:          &notPrimary,
				PrivateIpAddress: &secondaryIP1,
			}, {
				Primary:          &notPrimary,
				PrivateIpAddress: &secondaryIP2,
			},
		},
		IPv4Prefixes: nil,
		SubnetID:     subnetID,
	}
	eniList := []ENIMetadata{eni1Metadata, eni2Metadata}
	tests := []struct {
		name            string
		args            args
		wantEniMetadata ENIMetadata
		wantErr         bool
	}{
		{"Test wait success", args{eni: eni2ID, foundSecondaryIPs: 2, wantedSecondaryIPs: 2, maxBackoffDelay: 5 * time.Millisecond, times: 1}, eniList[1], false},
		{"Test partial success", args{eni: eni2ID, foundSecondaryIPs: 2, wantedSecondaryIPs: 12, maxBackoffDelay: 5 * time.Millisecond, times: maxENIEC2APIRetries}, eniList[1], false},
		{"Test wait fail", args{eni: eni2ID, foundSecondaryIPs: 0, wantedSecondaryIPs: 12, maxBackoffDelay: 5 * time.Millisecond, times: maxENIEC2APIRetries}, ENIMetadata{}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctrl, mockEC2 := setup(t)
			defer ctrl.Finish()
			eniIPs := eni2PrivateIP
			for i := 0; i < tt.args.foundSecondaryIPs; i++ {
				eniIPs += " " + eni2PrivateIP + strconv.Itoa(i)
			}
			fmt.Println("eniips", eniIPs)
			mockMetadata := testMetadata(map[string]interface{}{
				metadataMACPath:                                primaryMAC + " " + eni2MAC,
				metadataMACPath + eni2MAC:                      imdsMACFields,
				metadataMACPath + eni2MAC + metadataDeviceNum:  eni2Device,
				metadataMACPath + eni2MAC + metadataInterface:  eni2ID,
				metadataMACPath + eni2MAC + metadataSubnetCIDR: subnetCIDR,
				metadataMACPath + eni2MAC + metadataSubnetID:   subnetID,
				metadataMACPath + eni2MAC + metadataIPv4s:      eniIPs,
			})
			cache := &EC2InstanceMetadataCache{imds: TypedIMDS{mockMetadata}, ec2SVC: mockEC2}
			gotEniMetadata, err := cache.waitForENIAndIPsAttached(tt.args.eni, tt.args.wantedSecondaryIPs, tt.args.maxBackoffDelay)
			if (err != nil) != tt.wantErr {
				t.Errorf("waitForENIAndIPsAttached() error = %v, wantErr %v", err, tt.wantErr)
				return
			}
			if !reflect.DeepEqual(gotEniMetadata, tt.wantEniMetadata) {
				t.Errorf("waitForENIAndIPsAttached() gotEniMetadata = %v, want %v", gotEniMetadata, tt.wantEniMetadata)
			}
		})
	}
}

func TestEC2InstanceMetadataCache_waitForENIAndPrefixesAttached(t *testing.T) {
	type args struct {
		eni                string
		foundPrefixes      int
		wantedSecondaryIPs int
		maxBackoffDelay    time.Duration
		v4Enabled          bool
		v6Enabled          bool
		times              int
	}

	isPrimary := true
	primaryIP := eni2PrivateIP
	prefixIP := eni2Prefix
	// primaryIPv6 := eni1v6IP

	eni1Metadata := ENIMetadata{
		ENIID:          eni2ID,
		MAC:            eni2MAC,
		DeviceNumber:   1,
		SubnetIPv4CIDR: subnetCIDR,
		IPv4Addresses: []ec2types.NetworkInterfacePrivateIpAddress{
			{
				Primary:          &isPrimary,
				PrivateIpAddress: &primaryIP,
			},
		},
		IPv4Prefixes: []ec2types.Ipv4PrefixSpecification{
			{
				Ipv4Prefix: &prefixIP,
			},
		},
		SubnetID: subnetID,
	}
	// v6PrefixIP := eni2v6Prefix
	// eni2Metadata := ENIMetadata{
	// 	ENIID:          eni2ID,
	// 	MAC:            eni2MAC,
	// 	DeviceNumber:   1,
	// 	SubnetIPv4CIDR: subnetCIDR,
	// 	SubnetIPv6CIDR: subnetv6CIDR,
	// 	IPv4Addresses: []ec2types.NetworkInterfacePrivateIpAddress{
	// 		{
	// 			Primary:          &isPrimary,
	// 			PrivateIpAddress: &primaryIP,
	// 		},
	// 	},
	// 	IPv6Prefixes: []ec2types.Ipv6PrefixSpecification{},
	// 	IPv6Addresses: []ec2types.NetworkInterfaceIpv6Address{
	// 		{Ipv6Address: &primaryIPv6},
	// 	},
	// }
	tests := []struct {
		name            string
		args            args
		wantEniMetadata ENIMetadata
		wantErr         bool
	}{
		{"Test wait v4 success", args{eni: eni2ID, foundPrefixes: 1, wantedSecondaryIPs: 1, maxBackoffDelay: 5 * time.Millisecond, times: 1, v4Enabled: true, v6Enabled: false}, eni1Metadata, false},
		{"Test partial v4 success", args{eni: eni2ID, foundPrefixes: 1, wantedSecondaryIPs: 1, maxBackoffDelay: 5 * time.Millisecond, times: maxENIEC2APIRetries, v4Enabled: true, v6Enabled: false}, eni1Metadata, false},
		// {"Test wait v6 success", args{eni: eni2ID, foundPrefixes: 0, wantedSecondaryIPs: 1, maxBackoffDelay: 5 * time.Millisecond, times: maxENIEC2APIRetries, v4Enabled: false, v6Enabled: true}, eni2Metadata, false},
		{"Test wait fail", args{eni: eni2ID, foundPrefixes: 0, wantedSecondaryIPs: 1, maxBackoffDelay: 5 * time.Millisecond, times: maxENIEC2APIRetries}, ENIMetadata{}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctrl, mockEC2 := setup(t)
			defer ctrl.Finish()
			var mockMetadata FakeIMDS
			eniIPs := eni2PrivateIP
			eniPrefixes := eni2Prefix
			metaDataPrefixPath := metadataIPv4Prefixes
			metaDataSubnetCIDRPath := metadataSubnetCIDR
			subnetCIDRValue := subnetCIDR
			macFields := imdsMACFields

			// We create ENI with single v6 IP and then attach the IPv6 Prefixes later
			if tt.args.v6Enabled {
				eniPrefixes = eni2v6Prefix
				if tt.args.foundPrefixes == 0 {
					eniPrefixes = ""
				}
				// device-number interface-id ipv6-prefix ipv6s local-hostname local-ipv4s mac network-card owner-id security-group-ids security-groups subnet-id subnet-ipv4-cidr-block subnet-ipv6-cidr-blocks vpc-id vpc-ipv4-cidr-block vpc-ipv4-cidr-blocks vpc-ipv6-cidr-blocks
				macFields = imdsMACFieldsV4AndV6
				// subnet-ipv6-cidr-blocks
				mockMetadata = testMetadataForIPv6(map[string]interface{}{
					metadataMACPath:                                  primaryMAC + " " + eni2MAC,
					metadataMACPath + eni2MAC:                        macFields,
					metadataMACPath + eni2MAC + metadataIPv4s:        eniIPs,
					metadataMACPath + eni2MAC + metadataDeviceNum:    eni2Device,
					metadataMACPath + eni2MAC + metadataInterface:    eni2ID,
					metadataMACPath + eni2MAC + metadataSubnetID:     subnetID,
					metadataMACPath + eni2MAC + metadataIPv6s:        eni1v6IP,
					metadataMACPath + eni2MAC + metadataIPv6Prefixes: eni2v6Prefix,
					metadataMACPath + eni2MAC + metadataSubnetCIDR:   subnetCIDRValue,
					metadataMACPath + eni2MAC + metadataSubnetV6CIDR: subnetv6CIDR,
					metadataMACPath + eni2MAC + metadataVPCcidrs:     metadataVPCIPv4CIDRs,
					metadataMACPath + eni2MAC + metadataVPCv6cidrs:   metadataVPCIPv6CIDRs,
				})
			} else {

				if tt.args.foundPrefixes == 0 {
					eniPrefixes = ""
				}

				mockMetadata = testMetadata(map[string]interface{}{
					metadataMACPath:                                    primaryMAC + " " + eni2MAC,
					metadataMACPath + eni2MAC:                          macFields,
					metadataMACPath + eni2MAC + metadataDeviceNum:      eni2Device,
					metadataMACPath + eni2MAC + metadataInterface:      eni2ID,
					metadataMACPath + eni2MAC + metadataSubnetID:       subnetID,
					metadataMACPath + eni2MAC + metaDataSubnetCIDRPath: subnetCIDRValue,
					metadataMACPath + eni2MAC + metadataIPv4s:          eniIPs,
					metadataMACPath + eni2MAC + metaDataPrefixPath:     eniPrefixes,
				})
			}
			cache := &EC2InstanceMetadataCache{
				imds: TypedIMDS{mockMetadata}, ec2SVC: mockEC2,
				enablePrefixDelegation: true, v4Enabled: tt.args.v4Enabled, v6Enabled: tt.args.v6Enabled,
			}
			gotEniMetadata, err := cache.waitForENIAndIPsAttached(tt.args.eni, tt.args.wantedSecondaryIPs, tt.args.maxBackoffDelay)
			if (err != nil) != tt.wantErr {
				t.Errorf("waitForENIAndIPsAttached() error = %+v, wantErr %+v", err, tt.wantErr)
				return
			}
			if !reflect.DeepEqual(gotEniMetadata, tt.wantEniMetadata) {
				t.Errorf("waitForENIAndIPsAttached() gotEniMetadata = %v, want %v", gotEniMetadata, tt.wantEniMetadata)
			}
		})
	}
}

func TestEC2InstanceMetadataCache_SetUnmanagedENIs(t *testing.T) {
	mockMetadata := testMetadata(nil)
	cache := &EC2InstanceMetadataCache{imds: TypedIMDS{mockMetadata}}
	cache.SetUnmanagedENIs(nil)
	assert.False(t, cache.IsUnmanagedENI("eni-1"))
	cache.SetUnmanagedENIs([]string{"eni-1", "eni-2"})
	assert.True(t, cache.IsUnmanagedENI("eni-1"))
	assert.False(t, cache.IsUnmanagedENI("eni-99"))
	cache.SetUnmanagedENIs(nil)
	assert.False(t, cache.IsUnmanagedENI("eni-1"))
}

func TestEC2InstanceMetadataCache_cleanUpLeakedENIsInternal(t *testing.T) {
	ctrl, mockEC2 := setup(t)
	defer ctrl.Finish()

	description := eniDescriptionPrefix + "test"
	interfaces := []ec2types.NetworkInterface{{
		Description: &description,
		TagSet: []ec2types.Tag{
			{Key: aws.String(eniNodeTagKey), Value: aws.String("test-value")},
		},
	}}

	setupDescribeNetworkInterfacesPagesWithContextMock(t, mockEC2, interfaces, nil, 1)
	mockEC2.EXPECT().CreateTags(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil, nil)

	cache := &EC2InstanceMetadataCache{ec2SVC: mockEC2}
	// Test checks that both mocks gets called.
	cache.cleanUpLeakedENIsInternal(context.Background(), time.Millisecond)
}

func setupDescribeNetworkInterfacesPagesWithContextMock(
	t *testing.T, mockEC2 *mock_ec2wrapper.MockEC2, interfaces []ec2types.NetworkInterface, err error, times int,
) {
	mockEC2.EXPECT().
		DescribeNetworkInterfaces(gomock.Any(), gomock.Any(), gomock.Any()).
		Times(times).
		DoAndReturn(func(_ context.Context, _ *ec2.DescribeNetworkInterfacesInput, opts ...func(*ec2.Options)) (*ec2.DescribeNetworkInterfacesOutput, error) {
			return &ec2.DescribeNetworkInterfacesOutput{
				NetworkInterfaces: interfaces,
			}, err
		})
}

func TestEC2InstanceMetadataCache_buildENITags(t *testing.T) {
	type fields struct {
		instanceID        string
		clusterName       string
		additionalENITags map[string]string
	}
	tests := []struct {
		name   string
		fields fields
		want   map[string]string
	}{
		{
			name: "without clusterName or additionalENITags",
			fields: fields{
				instanceID: "i-xxxxx",
			},
			want: map[string]string{
				eniNodeTagKey: "i-xxxxx",
			},
		},
		{
			name: "with clusterName",
			fields: fields{
				instanceID:  "i-xxxxx",
				clusterName: "awesome-cluster",
			},
			want: map[string]string{
				eniNodeTagKey:    "i-xxxxx",
				eniClusterTagKey: "awesome-cluster",
				eniOwnerTagKey:   eniOwnerTagValue,
			},
		},
		{
			name: "with additional ENI tags",
			fields: fields{
				instanceID: "i-xxxxx",
				additionalENITags: map[string]string{
					"tagKey-1": "tagVal-1",
					"tagKey-2": "tagVal-2",
				},
			},
			want: map[string]string{
				eniNodeTagKey: "i-xxxxx",
				"tagKey-1":    "tagVal-1",
				"tagKey-2":    "tagVal-2",
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cache := &EC2InstanceMetadataCache{
				instanceID:        tt.fields.instanceID,
				clusterName:       tt.fields.clusterName,
				additionalENITags: tt.fields.additionalENITags,
			}
			got := cache.buildENITags()
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestEC2InstanceMetadataCache_getLeakedENIs(t *testing.T) {
	tenMinuteAgo := time.Now().Local().Add(time.Minute * time.Duration(-10))
	now := time.Now().Local()
	type describeNetworkInterfacePagesCall struct {
		input       *ec2.DescribeNetworkInterfacesInput
		outputPages []*ec2.DescribeNetworkInterfacesOutput
		err         error
	}
	type fields struct {
		clusterName                        string
		describeNetworkInterfacePagesCalls []describeNetworkInterfacePagesCall
	}
	tests := []struct {
		name    string
		fields  fields
		want    []ec2types.NetworkInterface
		wantErr error
	}{
		{
			name: "without clusterName - no leaked ENIs",
			fields: fields{
				clusterName: "",
				describeNetworkInterfacePagesCalls: []describeNetworkInterfacePagesCall{
					{
						input: &ec2.DescribeNetworkInterfacesInput{
							Filters: []ec2types.Filter{
								{
									Name:   aws.String("tag-key"),
									Values: []string{eniNodeTagKey},
								},
								{
									Name:   aws.String("status"),
									Values: []string{"available"},
								},
								{
									Name:   aws.String("vpc-id"),
									Values: []string{vpcID},
								},
							},
							MaxResults: aws.Int32(1000),
						},
						outputPages: []*ec2.DescribeNetworkInterfacesOutput{
							{
								NetworkInterfaces: nil,
							},
						},
					},
				},
			},
			want: nil,
		},
		{
			name: "without clusterName - one ENI leaked",
			fields: fields{
				clusterName: "",
				describeNetworkInterfacePagesCalls: []describeNetworkInterfacePagesCall{
					{
						input: &ec2.DescribeNetworkInterfacesInput{
							Filters: []ec2types.Filter{
								{
									Name:   aws.String("tag-key"),
									Values: []string{eniNodeTagKey},
								},
								{
									Name:   aws.String("status"),
									Values: []string{"available"},
								},
								{
									Name:   aws.String("vpc-id"),
									Values: []string{vpcID},
								},
							},
							MaxResults: aws.Int32(1000),
						},
						outputPages: []*ec2.DescribeNetworkInterfacesOutput{
							{
								NetworkInterfaces: []ec2types.NetworkInterface{
									{
										NetworkInterfaceId: aws.String("eni-1"),
										Description:        aws.String("aws-K8S-i-xxxxx"),
										Status:             "available",
										TagSet: []ec2types.Tag{
											{
												Key:   aws.String(eniNodeTagKey),
												Value: aws.String("i-xxxxx"),
											},
											{
												Key:   aws.String(eniCreatedAtTagKey),
												Value: aws.String(tenMinuteAgo.Format(time.RFC3339)),
											},
										},
									},
								},
							},
						},
					},
				},
			},
			want: []ec2types.NetworkInterface{
				{
					NetworkInterfaceId: aws.String("eni-1"),
					Description:        aws.String("aws-K8S-i-xxxxx"),
					Status:             "available",
					TagSet: []ec2types.Tag{
						{
							Key:   aws.String(eniNodeTagKey),
							Value: aws.String("i-xxxxx"),
						},
						{
							Key:   aws.String(eniCreatedAtTagKey),
							Value: aws.String(tenMinuteAgo.Format(time.RFC3339)),
						},
					},
				},
			},
		},
		{
			name: "without clusterName - one ENI - description didn't match",
			fields: fields{
				clusterName: "",
				describeNetworkInterfacePagesCalls: []describeNetworkInterfacePagesCall{
					{
						input: &ec2.DescribeNetworkInterfacesInput{
							Filters: []ec2types.Filter{
								{
									Name:   aws.String("tag-key"),
									Values: []string{eniNodeTagKey},
								},
								{
									Name:   aws.String("status"),
									Values: []string{"available"},
								},
								{
									Name:   aws.String("vpc-id"),
									Values: []string{vpcID},
								},
							},
							MaxResults: aws.Int32(1000),
						},
						outputPages: []*ec2.DescribeNetworkInterfacesOutput{
							{
								NetworkInterfaces: []ec2types.NetworkInterface{
									{
										NetworkInterfaceId: aws.String("eni-1"),
										Description:        aws.String("non-k8s-i-xxxxx"),
										Status:             "available",
										TagSet: []ec2types.Tag{
											{
												Key:   aws.String(eniNodeTagKey),
												Value: aws.String("i-xxxxx"),
											},
											{
												Key:   aws.String(eniCreatedAtTagKey),
												Value: aws.String(tenMinuteAgo.Format(time.RFC3339)),
											},
										},
									},
								},
							},
						},
					},
				},
			},
			want: nil,
		},
		{
			name: "without clusterName - one ENI - creationTime within deletion coolDown",
			fields: fields{
				clusterName: "",
				describeNetworkInterfacePagesCalls: []describeNetworkInterfacePagesCall{
					{
						input: &ec2.DescribeNetworkInterfacesInput{
							Filters: []ec2types.Filter{
								{
									Name:   aws.String("tag-key"),
									Values: []string{eniNodeTagKey},
								},
								{
									Name:   aws.String("status"),
									Values: []string{"available"},
								},
								{
									Name:   aws.String("vpc-id"),
									Values: []string{vpcID},
								},
							},
							MaxResults: aws.Int32(1000),
						},
						outputPages: []*ec2.DescribeNetworkInterfacesOutput{
							{
								NetworkInterfaces: []ec2types.NetworkInterface{
									{
										NetworkInterfaceId: aws.String("eni-1"),
										Description:        aws.String("aws-K8S-i-xxxxx"),
										Status:             "available",
										TagSet: []ec2types.Tag{
											{
												Key:   aws.String(eniNodeTagKey),
												Value: aws.String("i-xxxxx"),
											},
											{
												Key:   aws.String(eniCreatedAtTagKey),
												Value: aws.String(now.Format(time.RFC3339)),
											},
										},
									},
								},
							},
						},
					},
				},
			},
			want: nil,
		},
		{
			name: "without clusterName - no leaked ENIs",
			fields: fields{
				clusterName: "",
				describeNetworkInterfacePagesCalls: []describeNetworkInterfacePagesCall{
					{
						input: &ec2.DescribeNetworkInterfacesInput{
							Filters: []ec2types.Filter{
								{
									Name:   aws.String("tag-key"),
									Values: []string{eniNodeTagKey},
								},
								{
									Name:   aws.String("status"),
									Values: []string{"available"},
								},
								{
									Name:   aws.String("vpc-id"),
									Values: []string{vpcID},
								},
							},
							MaxResults: aws.Int32(1000),
						},
						outputPages: []*ec2.DescribeNetworkInterfacesOutput{
							{
								NetworkInterfaces: nil,
							},
						},
					},
				},
			},
			want: nil,
		},
		{
			name: "with clusterName - one ENI leaked",
			fields: fields{
				clusterName: "awesome-cluster",
				describeNetworkInterfacePagesCalls: []describeNetworkInterfacePagesCall{
					{
						input: &ec2.DescribeNetworkInterfacesInput{
							Filters: []ec2types.Filter{
								{
									Name:   aws.String("tag-key"),
									Values: []string{eniNodeTagKey},
								},
								{
									Name:   aws.String("status"),
									Values: []string{"available"},
								},
								{
									Name:   aws.String("vpc-id"),
									Values: []string{vpcID},
								},
								{
									Name:   aws.String("tag:cluster.k8s.amazonaws.com/name"),
									Values: []string{"awesome-cluster"},
								},
							},
							MaxResults: aws.Int32(1000),
						},
						outputPages: []*ec2.DescribeNetworkInterfacesOutput{
							{
								NetworkInterfaces: []ec2types.NetworkInterface{
									{
										NetworkInterfaceId: aws.String("eni-1"),
										Description:        aws.String("aws-K8S-i-xxxxx"),
										Status:             "available",
										TagSet: []ec2types.Tag{
											{
												Key:   aws.String(eniNodeTagKey),
												Value: aws.String("i-xxxxx"),
											},
											{
												Key:   aws.String(eniCreatedAtTagKey),
												Value: aws.String(tenMinuteAgo.Format(time.RFC3339)),
											},
											{
												Key:   aws.String(eniClusterTagKey),
												Value: aws.String("awesome-cluster"),
											},
										},
									},
								},
							},
						},
					},
				},
			},
			want: []ec2types.NetworkInterface{
				{
					NetworkInterfaceId: aws.String("eni-1"),
					Description:        aws.String("aws-K8S-i-xxxxx"),
					Status:             "available",
					TagSet: []ec2types.Tag{
						{
							Key:   aws.String(eniNodeTagKey),
							Value: aws.String("i-xxxxx"),
						},
						{
							Key:   aws.String(eniCreatedAtTagKey),
							Value: aws.String(tenMinuteAgo.Format(time.RFC3339)),
						},
						{
							Key:   aws.String(eniClusterTagKey),
							Value: aws.String("awesome-cluster"),
						},
					},
				},
			},
		},
		{
			name: "with clusterName - one ENI - description didn't match",
			fields: fields{
				clusterName: "awesome-cluster",
				describeNetworkInterfacePagesCalls: []describeNetworkInterfacePagesCall{
					{
						input: &ec2.DescribeNetworkInterfacesInput{
							Filters: []ec2types.Filter{
								{
									Name:   aws.String("tag-key"),
									Values: []string{eniNodeTagKey},
								},
								{
									Name:   aws.String("status"),
									Values: []string{"available"},
								},
								{
									Name:   aws.String("vpc-id"),
									Values: []string{vpcID},
								},
								{
									Name:   aws.String("tag:cluster.k8s.amazonaws.com/name"),
									Values: []string{"awesome-cluster"},
								},
							},
							MaxResults: aws.Int32(1000),
						},
						outputPages: []*ec2.DescribeNetworkInterfacesOutput{
							{
								NetworkInterfaces: []ec2types.NetworkInterface{
									{
										NetworkInterfaceId: aws.String("eni-1"),
										Description:        aws.String("non-k8s-i-xxxxx"),
										Status:             "available",
										TagSet: []ec2types.Tag{
											{
												Key:   aws.String(eniNodeTagKey),
												Value: aws.String("i-xxxxx"),
											},
											{
												Key:   aws.String(eniCreatedAtTagKey),
												Value: aws.String(tenMinuteAgo.Format(time.RFC3339)),
											},
											{
												Key:   aws.String(eniClusterTagKey),
												Value: aws.String("awesome-cluster"),
											},
										},
									},
								},
							},
						},
					},
				},
			},
			want: nil,
		},
		{
			name: "with clusterName - one ENI - creationTime within deletion coolDown",
			fields: fields{
				clusterName: "awesome-cluster",
				describeNetworkInterfacePagesCalls: []describeNetworkInterfacePagesCall{
					{
						input: &ec2.DescribeNetworkInterfacesInput{
							Filters: []ec2types.Filter{
								{
									Name:   aws.String("tag-key"),
									Values: []string{eniNodeTagKey},
								},
								{
									Name:   aws.String("status"),
									Values: []string{"available"},
								},
								{
									Name:   aws.String("vpc-id"),
									Values: []string{vpcID},
								},
								{
									Name:   aws.String("tag:cluster.k8s.amazonaws.com/name"),
									Values: []string{"awesome-cluster"},
								},
							},
							MaxResults: aws.Int32(1000),
						},
						outputPages: []*ec2.DescribeNetworkInterfacesOutput{
							{
								NetworkInterfaces: []ec2types.NetworkInterface{
									{
										NetworkInterfaceId: aws.String("eni-1"),
										Description:        aws.String("aws-K8S-i-xxxxx"),
										Status:             "available",
										TagSet: []ec2types.Tag{
											{
												Key:   aws.String(eniNodeTagKey),
												Value: aws.String("i-xxxxx"),
											},
											{
												Key:   aws.String(eniCreatedAtTagKey),
												Value: aws.String(now.Format(time.RFC3339)),
											},
											{
												Key:   aws.String(eniClusterTagKey),
												Value: aws.String("awesome-cluster"),
											},
										},
									},
								},
							},
						},
					},
				},
			},
			want: nil,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctrl, mockEC2 := setup(t)
			defer ctrl.Finish()

			for _, call := range tt.fields.describeNetworkInterfacePagesCalls {
				mockEC2.EXPECT().
					DescribeNetworkInterfaces(gomock.Any(), call.input, gomock.Any()).
					DoAndReturn(func(_ context.Context, _ *ec2.DescribeNetworkInterfacesInput, opts ...func(*ec2.Options)) (*ec2.DescribeNetworkInterfacesOutput, error) {
						if call.err != nil {
							return nil, call.err
						}
						output := &ec2.DescribeNetworkInterfacesOutput{
							NetworkInterfaces: []ec2types.NetworkInterface{},
						}
						for _, page := range call.outputPages {
							output.NetworkInterfaces = append(output.NetworkInterfaces, page.NetworkInterfaces...)
						}
						return output, nil
					})
			}
			cache := &EC2InstanceMetadataCache{ec2SVC: mockEC2, clusterName: tt.fields.clusterName, vpcID: vpcID}
			got, err := cache.getLeakedENIs(context.Background())
			if tt.wantErr != nil {
				assert.EqualError(t, err, tt.wantErr.Error())
			} else {
				assert.NoError(t, err)
				assert.Equal(t, tt.want, got)
			}
		})
	}
}

func TestEC2InstanceMetadataCache_TagENI(t *testing.T) {
	type createTagsCall struct {
		input *ec2.CreateTagsInput
		err   error
	}
	type fields struct {
		instanceID        string
		clusterName       string
		additionalENITags map[string]string

		createTagsCalls []createTagsCall
	}
	type args struct {
		eniID       string
		currentTags map[string]string
	}
	tests := []struct {
		name    string
		fields  fields
		args    args
		wantErr error
	}{
		{
			name: "eni currently have no tags",
			fields: fields{
				instanceID:  "i-xxxx",
				clusterName: "awesome-cluster",
				createTagsCalls: []createTagsCall{
					{
						input: &ec2.CreateTagsInput{
							Resources: []string{"eni-xxxx"},
							Tags: []ec2types.Tag{
								{
									Key:   aws.String(eniClusterTagKey),
									Value: aws.String("awesome-cluster"),
								},
								{
									Key:   aws.String(eniOwnerTagKey),
									Value: aws.String(eniOwnerTagValue),
								},
								{
									Key:   aws.String(eniNodeTagKey),
									Value: aws.String("i-xxxx"),
								},
							},
						},
					},
				},
			},
			args: args{
				eniID:       "eni-xxxx",
				currentTags: nil,
			},
			wantErr: nil,
		},
		{
			name: "eni currently have all desired tags",
			fields: fields{
				instanceID:      "i-xxxx",
				clusterName:     "awesome-cluster",
				createTagsCalls: nil,
			},
			args: args{
				eniID: "eni-xxxx",
				currentTags: map[string]string{
					eniNodeTagKey:    "i-xxxx",
					eniClusterTagKey: "awesome-cluster",
					eniOwnerTagKey:   eniOwnerTagValue,
				},
			},
			wantErr: nil,
		},
		{
			name: "eni currently have partial tags",
			fields: fields{
				instanceID:  "i-xxxx",
				clusterName: "awesome-cluster",
				createTagsCalls: []createTagsCall{
					{
						input: &ec2.CreateTagsInput{
							Resources: []string{"eni-xxxx"},
							Tags: []ec2types.Tag{
								{
									Key:   aws.String(eniClusterTagKey),
									Value: aws.String("awesome-cluster"),
								},
								{
									Key:   aws.String(eniOwnerTagKey),
									Value: aws.String(eniOwnerTagValue),
								},
							},
						},
					},
				},
			},
			args: args{
				eniID: "eni-xxxx",
				currentTags: map[string]string{
					eniNodeTagKey: "i-xxxx",
					"anotherKey":  "anotherDay",
				},
			},
			wantErr: nil,
		},
		{
			name: "create tags fails",
			fields: fields{
				instanceID:  "i-xxxx",
				clusterName: "awesome-cluster",
				createTagsCalls: []createTagsCall{
					{
						input: &ec2.CreateTagsInput{
							Resources: []string{"eni-xxxx"},
							Tags: []ec2types.Tag{
								{
									Key:   aws.String(eniClusterTagKey),
									Value: aws.String("awesome-cluster"),
								},
								{
									Key:   aws.String(eniOwnerTagKey),
									Value: aws.String(eniOwnerTagValue),
								},
								{
									Key:   aws.String(eniNodeTagKey),
									Value: aws.String("i-xxxx"),
								},
							},
						},
						err: errors.New("permission denied"),
					},
				},
			},
			args: args{
				eniID:       "eni-xxxx",
				currentTags: nil,
			},
			wantErr: errors.New("permission denied"),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctrl, mockEC2 := setup(t)
			defer ctrl.Finish()

			for _, call := range tt.fields.createTagsCalls {
				mockEC2.EXPECT().CreateTags(gomock.Any(), call.input).Return(&ec2.CreateTagsOutput{}, call.err).AnyTimes()
			}

			cache := &EC2InstanceMetadataCache{
				ec2SVC:            mockEC2,
				instanceID:        tt.fields.instanceID,
				clusterName:       tt.fields.clusterName,
				additionalENITags: tt.fields.additionalENITags,
			}
			err := cache.TagENI(context.Background(), tt.args.eniID, tt.args.currentTags)
			if tt.wantErr != nil {
				assert.EqualError(t, err, tt.wantErr.Error())
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

func Test_convertTagsToSDKTags(t *testing.T) {
	type args struct {
		tags map[string]string
	}
	tests := []struct {
		name string
		args args
		want []ec2types.Tag
	}{
		{
			name: "non-empty tags",
			args: args{
				tags: map[string]string{
					"keyA": "valueA",
					"keyB": "valueB",
				},
			},
			want: []ec2types.Tag{
				{
					Key:   aws.String("keyA"),
					Value: aws.String("valueA"),
				},
				{
					Key:   aws.String("keyB"),
					Value: aws.String("valueB"),
				},
			},
		},
		{
			name: "nil tags",
			args: args{tags: nil},
			want: nil,
		},
		{
			name: "empty tags",
			args: args{tags: map[string]string{}},
			want: nil,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := convertTagsToSDKTags(tt.args.tags)
			assert.Equal(t, tt.want, got)
		})
	}
}

func Test_convertSDKTagsToTags(t *testing.T) {
	type args struct {
		sdkTags []ec2types.Tag
	}
	tests := []struct {
		name string
		args args
		want map[string]string
	}{
		{
			name: "non-empty sdk tags",
			args: args{
				sdkTags: []ec2types.Tag{
					{
						Key:   aws.String("keyA"),
						Value: aws.String("valueA"),
					},
					{
						Key:   aws.String("keyB"),
						Value: aws.String("valueB"),
					},
				},
			},
			want: map[string]string{
				"keyA": "valueA",
				"keyB": "valueB",
			},
		},
		{
			name: "nil sdk tags",
			args: args{
				sdkTags: nil,
			},
			want: nil,
		},
		{
			name: "empty sdk tags",
			args: args{
				sdkTags: []ec2types.Tag{},
			},
			want: nil,
		},
		{
			name: "nil sdk tag value",
			args: args{
				sdkTags: []ec2types.Tag{
					{
						Key:   aws.String("keyA"),
						Value: nil,
					},
				},
			},
			want: map[string]string{
				"keyA": "",
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := convertSDKTagsToTags(tt.args.sdkTags)
			assert.Equal(t, tt.want, got)
		})
	}
}

func Test_loadAdditionalENITags(t *testing.T) {
	tests := []struct {
		name    string
		envVars map[string]string
		want    map[string]string
	}{
		{
			name: "no ADDITIONAL_ENI_TAGS env",
			envVars: map[string]string{
				"ADDITIONAL_ENI_TAGS": "",
			},
			want: nil,
		},
		{
			name: "ADDITIONAL_ENI_TAGS is valid format",
			envVars: map[string]string{
				"ADDITIONAL_ENI_TAGS": "{\"tagKey1\": \"tagVal1\"}",
			},
			want: map[string]string{
				"tagKey1": "tagVal1",
			},
		},
		{
			name: "ADDITIONAL_ENI_TAGS is invalid format",
			envVars: map[string]string{
				"ADDITIONAL_ENI_TAGS": "xxxx",
			},
			want: nil,
		},
		{
			name: "ADDITIONAL_ENI_TAGS is valid format but contains tags with restricted prefix",
			envVars: map[string]string{
				"ADDITIONAL_ENI_TAGS": "{\"bla.k8s.amazonaws.com\": \"bla\"}",
			},
			want: map[string]string{},
		},
		{
			name: "ADDITIONAL_ENI_TAGS is valid format but contains valid tags and tags with restricted prefix",
			envVars: map[string]string{
				"ADDITIONAL_ENI_TAGS": "{\"bla.k8s.amazonaws.com\": \"bla\", \"tagKey1\": \"tagVal1\"}",
			},
			want: map[string]string{
				"tagKey1": "tagVal1",
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for key, value := range tt.envVars {
				if value != "" {
					os.Setenv(key, value)
				} else {
					os.Unsetenv(key)
				}
			}
			got := loadAdditionalENITags()
			assert.Equal(t, tt.want, got)
		})
	}
}

func Test_IsTrunkingCompatible(t *testing.T) {
	tests := []struct {
		name         string
		instanceType string
		want         bool
	}{
		{
			name:         "Supported instance type",
			instanceType: "m8g.12xlarge",
			want:         true,
		},
		{
			name:         "Unsupported instance type",
			instanceType: "i3.2xlarge",
			want:         false,
		},
		{
			name:         "Any type else",
			instanceType: "anyFamily.anyType",
			want:         true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cache := &EC2InstanceMetadataCache{instanceType: tt.instanceType}
			got := cache.IsTrunkingCompatible()
			assert.Equal(t, tt.want, got)
		})
	}
}

// TestCrossVPCENIWithFix demonstrates that getCIDR now handles 404 errors gracefully,
// fixing GetSubnetIPv6CIDRBlocks and other CIDR functions for cross-VPC IPv4-only ENIs
func TestCrossVPCENIWithFix(t *testing.T) {
	// Set up the same cross-VPC scenario as the bug reproduction test
	mockMetadata := testMetadata(map[string]interface{}{
		// Primary VPC ENI with IPv6 support
		metadataMACPath: primaryMAC + " " + crossVPCMAC,

		// Cross-VPC ENI basic metadata (this succeeds)
		metadataMACPath + crossVPCMAC:                      imdsMACFields,
		metadataMACPath + crossVPCMAC + metadataDeviceNum:  crossVPCDevice,
		metadataMACPath + crossVPCMAC + metadataInterface:  crossVPCENIID,
		metadataMACPath + crossVPCMAC + metadataSubnetID:   crossVPCSubnetID,
		metadataMACPath + crossVPCMAC + metadataVpcID:      crossVPCVpcID,
		metadataMACPath + crossVPCMAC + metadataSubnetCIDR: crossVPCSubnetCIDR,
		metadataMACPath + crossVPCMAC + metadataIPv4s:      crossVPCPrivateIP,
		metadataMACPath + crossVPCMAC + metadataSGs:        sgs,

		// IPv6 subnet CIDR request fails with 404 for cross-VPC IPv4-only subnet
		// With the fix, this 404 should be handled gracefully
		metadataMACPath + crossVPCMAC + metadataSubnetV6CIDR: newIMDSRequestError("test", &CustomRequestFailure{
			code:       "NotFound",
			message:    "IPv6 CIDR not found for cross-VPC IPv4-only subnet",
			fault:      smithy.FaultUnknown,
			statusCode: 404,
			requestID:  "test-req-id",
		}),
	})

	// Create cache with IPv6 enabled (same as bug test)
	cache := &EC2InstanceMetadataCache{
		imds:      TypedIMDS{mockMetadata},
		v6Enabled: true, // IPv6 enabled cluster
		v4Enabled: true,
	}

	// With the fix, GetAttachedENIs should now succeed
	enis, err := cache.GetAttachedENIs()

	// Verify the fix: initialization should now succeed
	assert.NoError(t, err, "Should succeed with fix - getCIDR now handles 404 gracefully for all CIDR functions")
	assert.NotNil(t, enis, "Should return ENI list")
	assert.Equal(t, 2, len(enis), "Should return both primary and cross-VPC ENIs")

	// Verify that both ENIs are present
	var primaryFound, crossVPCFound bool
	for _, eni := range enis {
		if eni.ENIID == primaryeniID {
			primaryFound = true
		}
		if eni.ENIID == crossVPCENIID {
			crossVPCFound = true
			// Cross-VPC ENI should have IPv4 data but no IPv6 (due to 404 handled gracefully)
			assert.NotEmpty(t, eni.IPv4Addresses, "Cross-VPC ENI should have IPv4 addresses")
			assert.Empty(t, eni.SubnetIPv6CIDR, "Cross-VPC ENI should have empty IPv6 CIDR (404 handled gracefully)")
		}
	}

	assert.True(t, primaryFound, "Primary ENI should be found")
	assert.True(t, crossVPCFound, "Cross-VPC ENI should be found")

	t.Logf("Result: IPv6-enabled cluster successfully initializes with cross-VPC IPv4-only ENIs")
	t.Logf("Found %d ENIs: Primary (%s) and Cross-VPC (%s)", len(enis), primaryeniID, crossVPCENIID)
}

func TestValidTagWithClusterSpecificTags(t *testing.T) {
	// Save original environment and restore it after the test
	originalClusterName := os.Getenv(clusterNameEnvVar)
	defer os.Setenv(clusterNameEnvVar, originalClusterName)

	// Set a test cluster name
	const testClusterName = "my-example-cluster"
	os.Setenv(clusterNameEnvVar, testClusterName)

	tests := []struct {
		name            string
		subnet          ec2types.Subnet
		isPrimarySubnet bool
		want            bool
		description     string
	}{
		{
			name: "subnet-123: subnet with CNI tag but no cluster tag",
			subnet: ec2types.Subnet{
				SubnetId: aws.String("subnet-123"),
				Tags: []ec2types.Tag{
					{
						Key:   aws.String("kubernetes.io/role/cni"),
						Value: aws.String("1"),
					},
				},
			},
			isPrimarySubnet: false,
			want:            true,
			description:     "Should be available to all clusters when no cluster tags present",
		},
		{
			name: "subnet-456: subnet with CNI tag and different cluster's tag",
			subnet: ec2types.Subnet{
				SubnetId: aws.String("subnet-456"),
				Tags: []ec2types.Tag{
					{
						Key:   aws.String("kubernetes.io/role/cni"),
						Value: aws.String("1"),
					},
					{
						Key:   aws.String("cni.networking.k8s.aws/cluster/some-other-cluster"),
						Value: aws.String("shared"),
					},
				},
			},
			isPrimarySubnet: false,
			want:            false,
			description:     "Should not be available to our cluster when tagged for a different cluster",
		},
		{
			name: "subnet-789: subnet with CNI tag and multiple cluster tags",
			subnet: ec2types.Subnet{
				SubnetId: aws.String("subnet-789"),
				Tags: []ec2types.Tag{
					{
						Key:   aws.String("kubernetes.io/role/cni"),
						Value: aws.String("1"),
					},
					{
						Key:   aws.String("cni.networking.k8s.aws/cluster/" + testClusterName),
						Value: aws.String("shared"),
					},
					{
						Key:   aws.String("cni.networking.k8s.aws/cluster/some-other-cluster"),
						Value: aws.String("shared"),
					},
				},
			},
			isPrimarySubnet: false,
			want:            true,
			description:     "Should be available to our cluster when tagged for multiple clusters including ours",
		},
		{
			name: "subnet-abc: subnet with cluster tag but no CNI tag",
			subnet: ec2types.Subnet{
				SubnetId: aws.String("subnet-abc"),
				Tags: []ec2types.Tag{
					{
						Key:   aws.String("cni.networking.k8s.aws/cluster/" + testClusterName),
						Value: aws.String("shared"),
					},
				},
			},
			isPrimarySubnet: false,
			want:            false,
			description:     "Should NOT be available to any cluster when CNI tag is missing",
		},
		{
			name: "primary subnet with cluster tag (value ignored)",
			subnet: ec2types.Subnet{
				SubnetId: aws.String("subnet-def"),
				Tags: []ec2types.Tag{
					{
						Key:   aws.String("kubernetes.io/role/cni"),
						Value: aws.String("1"),
					},
					{
						Key:   aws.String("cni.networking.k8s.aws/cluster/" + testClusterName),
						Value: aws.String("not-shared"), // Value doesn't matter, only key
					},
				},
			},
			isPrimarySubnet: true,
			want:            true,
			description:     "Should be available when cluster tag key matches (value ignored)",
		},
		{
			name: "primary subnet with no CNI tag and different cluster tag",
			subnet: ec2types.Subnet{
				SubnetId: aws.String("subnet-primary-other-cluster"),
				Tags: []ec2types.Tag{
					{
						Key:   aws.String("cni.networking.k8s.aws/cluster/some-other-cluster"),
						Value: aws.String("shared"),
					},
				},
			},
			isPrimarySubnet: true,
			want:            true,
			description:     "Primary subnet without CNI tag should be included regardless of other cluster tags (backwards compatibility)",
		},
		{
			name: "primary subnet with no CNI tag and matching cluster tag",
			subnet: ec2types.Subnet{
				SubnetId: aws.String("subnet-primary-our-cluster"),
				Tags: []ec2types.Tag{
					{
						Key:   aws.String("cni.networking.k8s.aws/cluster/" + testClusterName),
						Value: aws.String("shared"),
					},
				},
			},
			isPrimarySubnet: true,
			want:            true,
			description:     "Primary subnet without CNI tag should be included even with matching cluster tag",
		},
		{
			name: "primary subnet with no tags at all",
			subnet: ec2types.Subnet{
				SubnetId: aws.String("subnet-primary-no-tags"),
				Tags:     []ec2types.Tag{},
			},
			isPrimarySubnet: true,
			want:            true,
			description:     "Primary subnet with no tags should be included (backwards compatibility)",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := isSubnetValidForENICreation(tt.subnet, tt.isPrimarySubnet)
			assert.Equal(t, tt.want, got, tt.description)
		})
	}
}

func TestValidTag(t *testing.T) {
	tests := []struct {
		name            string
		subnet          ec2types.Subnet
		isPrimarySubnet bool
		want            bool
	}{
		{
			name: "primary subnet with tag value 0 - should exclude",
			subnet: ec2types.Subnet{
				SubnetId: aws.String("subnet-123"),
				Tags: []ec2types.Tag{
					{
						Key:   aws.String("kubernetes.io/role/cni"),
						Value: aws.String("0"),
					},
				},
			},
			isPrimarySubnet: true,
			want:            false,
		},
		{
			name: "primary subnet with tag value 1 - should include",
			subnet: ec2types.Subnet{
				SubnetId: aws.String("subnet-123"),
				Tags: []ec2types.Tag{
					{
						Key:   aws.String("kubernetes.io/role/cni"),
						Value: aws.String("1"),
					},
				},
			},
			isPrimarySubnet: true,
			want:            true,
		},
		{
			name: "primary subnet with empty tag value - should include",
			subnet: ec2types.Subnet{
				SubnetId: aws.String("subnet-123"),
				Tags: []ec2types.Tag{
					{
						Key:   aws.String("kubernetes.io/role/cni"),
						Value: aws.String(""),
					},
				},
			},
			isPrimarySubnet: true,
			want:            true,
		},
		{
			name: "primary subnet with nil tag value - should include",
			subnet: ec2types.Subnet{
				SubnetId: aws.String("subnet-123"),
				Tags: []ec2types.Tag{
					{
						Key:   aws.String("kubernetes.io/role/cni"),
						Value: nil,
					},
				},
			},
			isPrimarySubnet: true,
			want:            true,
		},
		{
			name: "primary subnet without the tag - should include (backwards compatible)",
			subnet: ec2types.Subnet{
				SubnetId: aws.String("subnet-123"),
				Tags: []ec2types.Tag{
					{
						Key:   aws.String("some-other-tag"),
						Value: aws.String("value"),
					},
				},
			},
			isPrimarySubnet: true,
			want:            true,
		},
		{
			name: "secondary subnet without the tag - should exclude",
			subnet: ec2types.Subnet{
				SubnetId: aws.String("subnet-123"),
				Tags: []ec2types.Tag{
					{
						Key:   aws.String("some-other-tag"),
						Value: aws.String("value"),
					},
				},
			},
			isPrimarySubnet: false,
			want:            false,
		},
		{
			name: "secondary subnet with tag value 0 - should exclude",
			subnet: ec2types.Subnet{
				SubnetId: aws.String("subnet-123"),
				Tags: []ec2types.Tag{
					{
						Key:   aws.String("kubernetes.io/role/cni"),
						Value: aws.String("0"),
					},
				},
			},
			isPrimarySubnet: false,
			want:            false,
		},
		{
			name: "secondary subnet with tag value 1 - should include",
			subnet: ec2types.Subnet{
				SubnetId: aws.String("subnet-123"),
				Tags: []ec2types.Tag{
					{
						Key:   aws.String("kubernetes.io/role/cni"),
						Value: aws.String("1"),
					},
				},
			},
			isPrimarySubnet: false,
			want:            true,
		},
		{
			name: "secondary subnet with tag value non-zero - should include",
			subnet: ec2types.Subnet{
				SubnetId: aws.String("subnet-123"),
				Tags: []ec2types.Tag{
					{
						Key:   aws.String("kubernetes.io/role/cni"),
						Value: aws.String("true"),
					},
				},
			},
			isPrimarySubnet: false,
			want:            true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := isSubnetValidForENICreation(tt.subnet, tt.isPrimarySubnet)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestValidSubnetTagsMatchingClusterName(t *testing.T) {
	// Save original environment and restore it after the test
	originalClusterName := os.Getenv(clusterNameEnvVar)
	defer os.Setenv(clusterNameEnvVar, originalClusterName)

	tests := []struct {
		name        string
		clusterName string
		subnet      ec2types.Subnet
		want        bool
	}{
		{
			name:        "empty CLUSTER_NAME returns true",
			clusterName: "",
			subnet: ec2types.Subnet{
				SubnetId: aws.String("subnet-1"),
				Tags: []ec2types.Tag{
					{
						Key:   aws.String("cni.networking.k8s.aws/cluster/some-cluster"),
						Value: aws.String("shared"),
					},
				},
			},
			want: true,
		},
		{
			name:        "no cluster tags returns true",
			clusterName: "my-cluster",
			subnet: ec2types.Subnet{
				SubnetId: aws.String("subnet-2"),
				Tags: []ec2types.Tag{
					{
						Key:   aws.String("kubernetes.io/role/cni"),
						Value: aws.String("1"),
					},
				},
			},
			want: true,
		},
		{
			name:        "matching cluster tag returns true",
			clusterName: "my-cluster",
			subnet: ec2types.Subnet{
				SubnetId: aws.String("subnet-3"),
				Tags: []ec2types.Tag{
					{
						Key:   aws.String("cni.networking.k8s.aws/cluster/my-cluster"),
						Value: aws.String("shared"),
					},
				},
			},
			want: true,
		},
		{
			name:        "different cluster tag returns false",
			clusterName: "my-cluster",
			subnet: ec2types.Subnet{
				SubnetId: aws.String("subnet-4"),
				Tags: []ec2types.Tag{
					{
						Key:   aws.String("cni.networking.k8s.aws/cluster/other-cluster"),
						Value: aws.String("shared"),
					},
				},
			},
			want: false,
		},
		{
			name:        "both matching and different cluster tags returns true",
			clusterName: "my-cluster",
			subnet: ec2types.Subnet{
				SubnetId: aws.String("subnet-5"),
				Tags: []ec2types.Tag{
					{
						Key:   aws.String("cni.networking.k8s.aws/cluster/my-cluster"),
						Value: aws.String("shared"),
					},
					{
						Key:   aws.String("cni.networking.k8s.aws/cluster/other-cluster"),
						Value: aws.String("shared"),
					},
				},
			},
			want: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			os.Setenv(clusterNameEnvVar, tt.clusterName)
			got := ValidSubnetTagsMatchingClusterName(tt.subnet)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestIsSubnetExcluded(t *testing.T) {
	ctrl, mockEC2 := setup(t)
	defer ctrl.Finish()

	// Save and restore cluster name env var
	originalClusterName := os.Getenv(clusterNameEnvVar)
	defer os.Setenv(clusterNameEnvVar, originalClusterName)
	os.Setenv(clusterNameEnvVar, "test-cluster")

	tests := []struct {
		name          string
		subnetTags    []ec2types.Tag
		describeError error
		want          bool
		wantErr       bool
	}{
		{
			name: "subnet with tag value 0 - excluded",
			subnetTags: []ec2types.Tag{
				{
					Key:   aws.String("kubernetes.io/role/cni"),
					Value: aws.String("0"),
				},
			},
			want:    true,
			wantErr: false,
		},
		{
			name: "subnet with tag value 1 - not excluded",
			subnetTags: []ec2types.Tag{
				{
					Key:   aws.String("kubernetes.io/role/cni"),
					Value: aws.String("1"),
				},
			},
			want:    false,
			wantErr: false,
		},
		{
			name: "subnet without tag - not excluded",
			subnetTags: []ec2types.Tag{
				{
					Key:   aws.String("other-tag"),
					Value: aws.String("value"),
				},
			},
			want:    false,
			wantErr: false,
		},
		{
			name: "subnet with different cluster tag - excluded by cluster validation",
			subnetTags: []ec2types.Tag{
				{
					Key:   aws.String("kubernetes.io/role/cni"),
					Value: aws.String("1"),
				},
				{
					Key:   aws.String("cni.networking.k8s.aws/cluster/other-cluster"),
					Value: aws.String("shared"),
				},
			},
			want:    true,
			wantErr: false,
		},
		{
			name: "subnet with matching cluster tag - not excluded",
			subnetTags: []ec2types.Tag{
				{
					Key:   aws.String("kubernetes.io/role/cni"),
					Value: aws.String("1"),
				},
				{
					Key:   aws.String("cni.networking.k8s.aws/cluster/test-cluster"),
					Value: aws.String("shared"),
				},
			},
			want:    false,
			wantErr: false,
		},
		{
			name:          "GetVpcSubnets API error",
			describeError: errors.New("API error"),
			want:          false,
			wantErr:       true,
		},
		{
			name: "subnet without cni tag but with different cluster tag - not excluded",
			subnetTags: []ec2types.Tag{
				{
					Key:   aws.String("cni.networking.k8s.aws/cluster/other-cluster"),
					Value: aws.String("shared"),
				},
			},
			want:    false,
			wantErr: false,
		},
		{
			name: "subnet with cni=0 and matching cluster tag - still excluded",
			subnetTags: []ec2types.Tag{
				{
					Key:   aws.String("kubernetes.io/role/cni"),
					Value: aws.String("0"),
				},
				{
					Key:   aws.String("cni.networking.k8s.aws/cluster/test-cluster"),
					Value: aws.String("shared"),
				},
			},
			want:    true,
			wantErr: false,
		},
		{
			name:       "no subnets returned",
			subnetTags: []ec2types.Tag{},
			want:       false,
			wantErr:    false,
		},
		{
			name:       "subnet not found in VPC - not excluded (HyperPod cross-account topology)",
			subnetTags: []ec2types.Tag{},
			want:       false,
			wantErr:    false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cache := &EC2InstanceMetadataCache{
				ec2SVC:           mockEC2,
				vpcID:            "vpc-12345",
				availabilityZone: "us-west-2a",
			}

			if tt.describeError != nil {
				// Mock DescribeSubnets to return error
				mockEC2.EXPECT().DescribeSubnets(gomock.Any(), gomock.Any()).Return(nil, tt.describeError)
			} else if tt.name == "subnet not found in VPC - not excluded (HyperPod cross-account topology)" {
				// Mock DescribeSubnets to return empty subnet list (subnet not found)
				subnetResult := &ec2.DescribeSubnetsOutput{
					Subnets: []ec2types.Subnet{},
				}
				mockEC2.EXPECT().DescribeSubnets(gomock.Any(), gomock.Any()).Return(subnetResult, nil)
			} else {
				// Mock DescribeSubnets for GetVpcSubnets
				subnetResult := &ec2.DescribeSubnetsOutput{
					Subnets: []ec2types.Subnet{
						{
							SubnetId: aws.String(subnetID),
							Tags:     tt.subnetTags,
							VpcId:    aws.String("vpc-12345"),
						},
					},
				}
				mockEC2.EXPECT().DescribeSubnets(gomock.Any(), gomock.Any()).Return(subnetResult, nil)
			}

			got, err := cache.IsSubnetExcluded(context.Background(), subnetID)
			if tt.wantErr {
				assert.Error(t, err)
			} else {
				assert.NoError(t, err)
				assert.Equal(t, tt.want, got)
			}
		})
	}
}

func TestAllocENIWithSubnetExclusion(t *testing.T) {
	ctrl, mockEC2 := setup(t)
	defer ctrl.Finish()

	mockMetadata := testMetadata(nil)

	tests := []struct {
		name               string
		subnets            []ec2types.Subnet
		useSubnetDiscovery bool
		expectError        bool
		errorContains      string
	}{
		{
			name: "multiple subnets with primary excluded",
			subnets: []ec2types.Subnet{
				{
					SubnetId:                aws.String(subnetID),
					AvailableIpAddressCount: aws.Int32(100),
					Tags: []ec2types.Tag{
						{
							Key:   aws.String("kubernetes.io/role/cni"),
							Value: aws.String("0"),
						},
					},
				},
				{
					SubnetId:                aws.String("subnet-secondary"),
					AvailableIpAddressCount: aws.Int32(100),
					Tags: []ec2types.Tag{
						{
							Key:   aws.String("kubernetes.io/role/cni"),
							Value: aws.String("1"),
						},
					},
				},
			},
			useSubnetDiscovery: true,
			expectError:        false,
		},
		{
			name: "all subnets excluded",
			subnets: []ec2types.Subnet{
				{
					SubnetId:                aws.String(subnetID),
					AvailableIpAddressCount: aws.Int32(100),
					Tags: []ec2types.Tag{
						{
							Key:   aws.String("kubernetes.io/role/cni"),
							Value: aws.String("0"),
						},
					},
				},
				{
					SubnetId:                aws.String("subnet-secondary"),
					AvailableIpAddressCount: aws.Int32(100),
					Tags: []ec2types.Tag{
						{
							Key:   aws.String("kubernetes.io/role/cni"),
							Value: aws.String("0"),
						},
					},
				},
			},
			useSubnetDiscovery: true,
			expectError:        true,
			errorContains:      "no valid subnets available for ENI creation",
		},
		{
			name: "subnet discovery disabled with primary excluded",
			subnets: []ec2types.Subnet{
				{
					SubnetId: aws.String(subnetID),
					Tags: []ec2types.Tag{
						{
							Key:   aws.String("kubernetes.io/role/cni"),
							Value: aws.String("0"),
						},
					},
				},
			},
			useSubnetDiscovery: false,
			expectError:        true,
			errorContains:      "primary subnet is tagged with kubernetes.io/role/cni=0",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.useSubnetDiscovery {
				subnetResult := &ec2.DescribeSubnetsOutput{Subnets: tt.subnets}
				mockEC2.EXPECT().DescribeSubnets(gomock.Any(), gomock.Any(), gomock.Any()).Return(subnetResult, nil)
			} else {
				// When subnet discovery is disabled, it will check if primary subnet is excluded
				primarySubnetResult := &ec2.DescribeSubnetsOutput{Subnets: tt.subnets}
				mockEC2.EXPECT().DescribeSubnets(gomock.Any(), gomock.Any()).Return(primarySubnetResult, nil)
			}

			if tt.expectError {
				expectFreeDeviceIndex(mockEC2)
			}

			if !tt.expectError {
				// Setup successful ENI creation
				cureniID := eniID
				eni := ec2.CreateNetworkInterfaceOutput{NetworkInterface: &ec2types.NetworkInterface{NetworkInterfaceId: &cureniID}}
				mockEC2.EXPECT().CreateNetworkInterface(gomock.Any(), gomock.Any(), gomock.Any()).Return(&eni, nil)

				// Mock DescribeInstances for free device number
				ec2ENIs := make([]ec2types.InstanceNetworkInterface, 0)
				deviceNum1 := int32(0)
				ec2ENI := ec2types.InstanceNetworkInterface{Attachment: &ec2types.InstanceNetworkInterfaceAttachment{DeviceIndex: &deviceNum1}}
				ec2ENIs = append(ec2ENIs, ec2ENI)
				result := &ec2.DescribeInstancesOutput{
					Reservations: []ec2types.Reservation{{Instances: []ec2types.Instance{{NetworkInterfaces: ec2ENIs}}}},
				}
				mockEC2.EXPECT().DescribeInstances(gomock.Any(), gomock.Any(), gomock.Any()).Return(result, nil)

				// Mock AttachNetworkInterface
				attachmentID := "eni-attach-123"
				attachResult := &ec2.AttachNetworkInterfaceOutput{AttachmentId: &attachmentID}
				mockEC2.EXPECT().AttachNetworkInterface(gomock.Any(), gomock.Any(), gomock.Any()).Return(attachResult, nil)
				mockEC2.EXPECT().ModifyNetworkInterfaceAttribute(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil, nil)
			}

			cache := &EC2InstanceMetadataCache{
				ec2SVC:             mockEC2,
				imds:               TypedIMDS{mockMetadata},
				instanceType:       "c5n.18xlarge",
				useSubnetDiscovery: tt.useSubnetDiscovery,
				subnetID:           subnetID,
			}

			_, err := cache.AllocENI(context.Background(), nil, "", 5, 0, nil)
			if tt.expectError {
				assert.Error(t, err)
				assert.Contains(t, err.Error(), tt.errorContains)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

func TestAllocENIWithSubnetDiscoveryIPv6(t *testing.T) {
	ctrl, mockEC2 := setup(t)
	defer ctrl.Finish()

	mockMetadata := testMetadata(nil)

	// Define test variables
	primaryENI := "eni-primary"
	clusterName := "test-cluster"

	tests := []struct {
		name               string
		subnets            []ec2types.Subnet
		useSubnetDiscovery bool
		v6Enabled          bool
		expectError        bool
		errorContains      string
	}{
		{
			name: "IPv6 enabled with subnet discovery and primary excluded",
			subnets: []ec2types.Subnet{
				{
					SubnetId:                aws.String(subnetID),
					AvailableIpAddressCount: aws.Int32(100),
					Ipv6CidrBlockAssociationSet: []ec2types.SubnetIpv6CidrBlockAssociation{
						{
							Ipv6CidrBlock: aws.String("2001:db8::/64"),
						},
					},
					Tags: []ec2types.Tag{
						{
							Key:   aws.String("kubernetes.io/role/cni"),
							Value: aws.String("0"),
						},
					},
				},
				{
					SubnetId:                aws.String("subnet-secondary-v6"),
					AvailableIpAddressCount: aws.Int32(100),
					Ipv6CidrBlockAssociationSet: []ec2types.SubnetIpv6CidrBlockAssociation{
						{
							Ipv6CidrBlock: aws.String("2001:db8:1::/64"),
						},
					},
					Tags: []ec2types.Tag{
						{
							Key:   aws.String("kubernetes.io/role/cni"),
							Value: aws.String("1"),
						},
					},
				},
			},
			useSubnetDiscovery: true,
			v6Enabled:          true,
			expectError:        false,
		},
		{
			name: "IPv6 enabled with subnet discovery and mixed IPv4/IPv6 subnets",
			subnets: []ec2types.Subnet{
				{
					SubnetId:                aws.String(subnetID),
					AvailableIpAddressCount: aws.Int32(100),
					Tags: []ec2types.Tag{
						{
							Key:   aws.String("kubernetes.io/role/cni"),
							Value: aws.String("1"),
						},
					},
				},
				{
					SubnetId:                aws.String("subnet-v6-only"),
					AvailableIpAddressCount: aws.Int32(100),
					Ipv6CidrBlockAssociationSet: []ec2types.SubnetIpv6CidrBlockAssociation{
						{
							Ipv6CidrBlock: aws.String("2001:db8:2::/64"),
						},
					},
					Tags: []ec2types.Tag{
						{
							Key:   aws.String("kubernetes.io/role/cni"),
							Value: aws.String("1"),
						},
					},
				},
			},
			useSubnetDiscovery: true,
			v6Enabled:          true,
			expectError:        false,
		},
		{
			name: "IPv6 enabled with all subnets excluded",
			subnets: []ec2types.Subnet{
				{
					SubnetId: aws.String(subnetID),
					Ipv6CidrBlockAssociationSet: []ec2types.SubnetIpv6CidrBlockAssociation{
						{
							Ipv6CidrBlock: aws.String("2001:db8::/64"),
						},
					},
					Tags: []ec2types.Tag{
						{
							Key:   aws.String("kubernetes.io/role/cni"),
							Value: aws.String("0"),
						},
					},
				},
			},
			useSubnetDiscovery: true,
			v6Enabled:          true,
			expectError:        true,
			errorContains:      "no valid subnets available for ENI creation",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ins := &EC2InstanceMetadataCache{
				ec2SVC:                 mockEC2,
				imds:                   TypedIMDS{mockMetadata},
				primaryENImac:          primaryMAC,
				useSubnetDiscovery:     tt.useSubnetDiscovery,
				v6Enabled:              tt.v6Enabled,
				instanceID:             instanceID,
				vpcID:                  vpcID,
				primaryENI:             primaryENI,
				clusterName:            clusterName,
				enablePrefixDelegation: false,
				instanceType:           "c5n.18xlarge",
				subnetID:               subnetID,
			}

			if tt.useSubnetDiscovery {
				subnetResult := &ec2.DescribeSubnetsOutput{Subnets: tt.subnets}
				mockEC2.EXPECT().DescribeSubnets(gomock.Any(), gomock.Any(), gomock.Any()).Return(subnetResult, nil)
			}

			if tt.expectError {
				expectFreeDeviceIndex(mockEC2)
			}

			if !tt.expectError {
				// Setup successful ENI creation
				mockEC2.EXPECT().CreateNetworkInterface(gomock.Any(), gomock.Any(), gomock.Any()).Return(
					&ec2.CreateNetworkInterfaceOutput{
						NetworkInterface: &ec2types.NetworkInterface{
							NetworkInterfaceId: aws.String("eni-test-v6"),
							TagSet: []ec2types.Tag{
								{
									Key:   aws.String(eniNodeTagKey),
									Value: aws.String(ins.instanceID),
								},
							},
						},
					}, nil)

				// Mock DescribeInstances to get available device indices
				mockEC2.EXPECT().DescribeInstances(gomock.Any(), gomock.Any(), gomock.Any()).Return(
					&ec2.DescribeInstancesOutput{
						Reservations: []ec2types.Reservation{
							{
								Instances: []ec2types.Instance{
									{
										NetworkInterfaces: []ec2types.InstanceNetworkInterface{
											{
												Attachment: &ec2types.InstanceNetworkInterfaceAttachment{
													DeviceIndex: aws.Int32(0),
												},
											},
										},
									},
								},
							},
						},
					}, nil)

				// Mock AttachNetworkInterface
				attachmentID := "eni-attach-123"
				mockEC2.EXPECT().AttachNetworkInterface(gomock.Any(), gomock.Any(), gomock.Any()).Return(
					&ec2.AttachNetworkInterfaceOutput{AttachmentId: &attachmentID}, nil)

				// Mock ModifyNetworkInterfaceAttribute
				mockEC2.EXPECT().ModifyNetworkInterfaceAttribute(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil, nil)
			}

			eniID, err := ins.AllocENI(context.Background(), nil, "", 5, 0, nil)

			if tt.expectError {
				assert.Error(t, err)
				assert.Contains(t, err.Error(), tt.errorContains)
			} else {
				assert.NoError(t, err)
				assert.Equal(t, "eni-test-v6", eniID)
			}
		})
	}
}

func TestAllocENIWithSubnetDiscoveryFailure(t *testing.T) {
	ctrl, mockEC2 := setup(t)
	defer ctrl.Finish()

	mockMetadata := testMetadata(nil)

	// Test when DescribeSubnets fails and fallback to primary subnet which is excluded
	primarySubnetTags := []ec2types.Tag{
		{
			Key:   aws.String("kubernetes.io/role/cni"),
			Value: aws.String("0"),
		},
	}

	// First call to DescribeSubnets fails
	mockEC2.EXPECT().DescribeSubnets(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil, errors.New("API error"))

	// Then it checks if primary subnet is excluded
	primarySubnetResult := &ec2.DescribeSubnetsOutput{
		Subnets: []ec2types.Subnet{
			{
				SubnetId: aws.String(subnetID),
				Tags:     primarySubnetTags,
			},
		},
	}
	mockEC2.EXPECT().DescribeSubnets(gomock.Any(), gomock.Any()).Return(primarySubnetResult, nil)
	expectFreeDeviceIndex(mockEC2)

	cache := &EC2InstanceMetadataCache{
		ec2SVC:             mockEC2,
		imds:               TypedIMDS{mockMetadata},
		instanceType:       "c5n.18xlarge",
		useSubnetDiscovery: true,
		subnetID:           subnetID,
	}

	_, err := cache.AllocENI(context.Background(), nil, "", 5, 0, nil)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "primary subnet is tagged with kubernetes.io/role/cni=0")
}

// TestGetENISubnetID tests the GetENISubnetID helper method
func TestGetENISubnetID(t *testing.T) {
	ctrl, mockEC2 := setup(t)
	defer ctrl.Finish()

	mockMetadata := testMetadata(nil)

	tests := []struct {
		name             string
		eniID            string
		describeOutput   *ec2.DescribeNetworkInterfacesOutput
		describeError    error
		expectedSubnetID string
		expectError      bool
		errorContains    string
	}{
		{
			name:  "successful subnet lookup",
			eniID: "eni-12345678",
			describeOutput: &ec2.DescribeNetworkInterfacesOutput{
				NetworkInterfaces: []ec2types.NetworkInterface{
					{
						NetworkInterfaceId: aws.String("eni-12345678"),
						SubnetId:           aws.String("subnet-secondary"),
					},
				},
			},
			describeError:    nil,
			expectedSubnetID: "subnet-secondary",
			expectError:      false,
		},
		{
			name:  "no matching ENI found",
			eniID: "eni-nonexistent",
			describeOutput: &ec2.DescribeNetworkInterfacesOutput{
				NetworkInterfaces: []ec2types.NetworkInterface{},
			},
			describeError: nil,
			expectError:   true,
			errorContains: "no interfaces found",
		},
		{
			name:           "describe API error",
			eniID:          "eni-12345678",
			describeOutput: nil,
			describeError:  errors.New("API error"),
			expectError:    true,
			errorContains:  "unable to describe network interface",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cache := &EC2InstanceMetadataCache{
				ec2SVC: mockEC2,
				imds:   TypedIMDS{mockMetadata},
			}

			mockEC2.EXPECT().DescribeNetworkInterfaces(
				gomock.Any(),
				gomock.Any(),
				gomock.Any(),
			).Return(tt.describeOutput, tt.describeError)

			subnetID, err := cache.GetENISubnetID(context.Background(), tt.eniID)

			if tt.expectError {
				assert.Error(t, err)
				assert.Contains(t, err.Error(), tt.errorContains)
			} else {
				assert.NoError(t, err)
				assert.Equal(t, tt.expectedSubnetID, subnetID)
			}
		})
	}
}

func TestDeallocPrefixAddresses(t *testing.T) {
	ctrl, mockEC2 := setup(t)
	defer ctrl.Finish()

	// Test deallocating IPv4 prefixes only
	ipv4Prefixes := []string{"10.0.0.0/28", "10.0.1.0/28"}
	inputIPv4 := &ec2.UnassignPrivateIpAddressesInput{
		NetworkInterfaceId: aws.String(eniID),
		Ipv4Prefixes:       ipv4Prefixes,
	}
	mockEC2.EXPECT().UnassignPrivateIpAddresses(gomock.Any(), inputIPv4, gomock.Any()).Return(nil, nil)

	cache := &EC2InstanceMetadataCache{ec2SVC: mockEC2, instanceType: "c5n.18xlarge", enablePrefixDelegation: true}
	err := cache.DeallocPrefixAddresses(context.Background(), eniID, ipv4Prefixes)
	assert.NoError(t, err)
}

func TestDeallocPrefixAddressesIPv6(t *testing.T) {
	ctrl, mockEC2 := setup(t)
	defer ctrl.Finish()

	// Test deallocating IPv6 prefixes only
	ipv6Prefixes := []string{"2001:db8:1234:5678::/80", "2001:db8:1234:5679::/80"}
	inputIPv6 := &ec2.UnassignIpv6AddressesInput{
		NetworkInterfaceId: aws.String(eniID),
		Ipv6Prefixes:       ipv6Prefixes,
	}
	mockEC2.EXPECT().UnassignIpv6Addresses(gomock.Any(), inputIPv6, gomock.Any()).Return(nil, nil)

	cache := &EC2InstanceMetadataCache{ec2SVC: mockEC2, instanceType: "c5n.18xlarge", enablePrefixDelegation: true}
	err := cache.DeallocPrefixAddresses(context.Background(), eniID, ipv6Prefixes)
	assert.NoError(t, err)
}

func TestDeallocPrefixAddressesMixed(t *testing.T) {
	ctrl, mockEC2 := setup(t)
	defer ctrl.Finish()

	// Test deallocating both IPv4 and IPv6 prefixes
	mixedPrefixes := []string{"10.0.0.0/28", "2001:db8:1234:5678::/80", "10.0.1.0/28", "2001:db8:1234:5679::/80"}

	// Expect IPv4 call
	inputIPv4 := &ec2.UnassignPrivateIpAddressesInput{
		NetworkInterfaceId: aws.String(eniID),
		Ipv4Prefixes:       []string{"10.0.0.0/28", "10.0.1.0/28"},
	}
	mockEC2.EXPECT().UnassignPrivateIpAddresses(gomock.Any(), inputIPv4, gomock.Any()).Return(nil, nil)

	// Expect IPv6 call
	inputIPv6 := &ec2.UnassignIpv6AddressesInput{
		NetworkInterfaceId: aws.String(eniID),
		Ipv6Prefixes:       []string{"2001:db8:1234:5678::/80", "2001:db8:1234:5679::/80"},
	}
	mockEC2.EXPECT().UnassignIpv6Addresses(gomock.Any(), inputIPv6, gomock.Any()).Return(nil, nil)

	cache := &EC2InstanceMetadataCache{ec2SVC: mockEC2, instanceType: "c5n.18xlarge", enablePrefixDelegation: true}
	err := cache.DeallocPrefixAddresses(context.Background(), eniID, mixedPrefixes)
	assert.NoError(t, err)
}

func TestDeallocPrefixAddressesEmpty(t *testing.T) {
	ctrl, mockEC2 := setup(t)
	defer ctrl.Finish()

	// Test with empty prefix list - should do nothing and not call AWS
	cache := &EC2InstanceMetadataCache{ec2SVC: mockEC2, instanceType: "c5n.18xlarge", enablePrefixDelegation: true}
	err := cache.DeallocPrefixAddresses(context.Background(), eniID, []string{})
	assert.NoError(t, err)
}

func TestDeallocPrefixAddressesIPv4Error(t *testing.T) {
	ctrl, mockEC2 := setup(t)
	defer ctrl.Finish()

	// Test IPv4 deallocation error
	ipv4Prefixes := []string{"10.0.0.0/28"}
	inputIPv4 := &ec2.UnassignPrivateIpAddressesInput{
		NetworkInterfaceId: aws.String(eniID),
		Ipv4Prefixes:       ipv4Prefixes,
	}

	retErr := &smithy.GenericAPIError{Code: "InvalidNetworkInterfaceID.NotFound", Message: "Network interface not found"}
	mockEC2.EXPECT().UnassignPrivateIpAddresses(gomock.Any(), inputIPv4, gomock.Any()).Return(nil, retErr)

	cache := &EC2InstanceMetadataCache{ec2SVC: mockEC2, instanceType: "c5n.18xlarge", enablePrefixDelegation: true}
	err := cache.DeallocPrefixAddresses(context.Background(), eniID, ipv4Prefixes)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "deallocate IPv4 prefix")
}

func TestDeallocPrefixAddressesIPv6Error(t *testing.T) {
	ctrl, mockEC2 := setup(t)
	defer ctrl.Finish()

	// Test IPv6 deallocation error
	ipv6Prefixes := []string{"2001:db8:1234:5678::/80"}
	inputIPv6 := &ec2.UnassignIpv6AddressesInput{
		NetworkInterfaceId: aws.String(eniID),
		Ipv6Prefixes:       ipv6Prefixes,
	}

	retErr := &smithy.GenericAPIError{Code: "InvalidNetworkInterfaceID.NotFound", Message: "Network interface not found"}
	mockEC2.EXPECT().UnassignIpv6Addresses(gomock.Any(), inputIPv6, gomock.Any()).Return(nil, retErr)

	cache := &EC2InstanceMetadataCache{ec2SVC: mockEC2, instanceType: "c5n.18xlarge", enablePrefixDelegation: true}
	err := cache.DeallocPrefixAddresses(context.Background(), eniID, ipv6Prefixes)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "deallocate IPv6 prefix")
}

func TestDeallocPrefixAddressesInvalidCIDR(t *testing.T) {
	ctrl, mockEC2 := setup(t)
	defer ctrl.Finish()

	// Test with invalid CIDR - should skip the invalid one and process valid ones
	mixedPrefixes := []string{"10.0.0.0/28", "invalid-cidr", "2001:db8:1234:5678::/80"}

	// Only expect valid prefixes to be processed
	inputIPv4 := &ec2.UnassignPrivateIpAddressesInput{
		NetworkInterfaceId: aws.String(eniID),
		Ipv4Prefixes:       []string{"10.0.0.0/28"},
	}
	mockEC2.EXPECT().UnassignPrivateIpAddresses(gomock.Any(), inputIPv4, gomock.Any()).Return(nil, nil)

	inputIPv6 := &ec2.UnassignIpv6AddressesInput{
		NetworkInterfaceId: aws.String(eniID),
		Ipv6Prefixes:       []string{"2001:db8:1234:5678::/80"},
	}
	mockEC2.EXPECT().UnassignIpv6Addresses(gomock.Any(), inputIPv6, gomock.Any()).Return(nil, nil)

	cache := &EC2InstanceMetadataCache{ec2SVC: mockEC2, instanceType: "c5n.18xlarge", enablePrefixDelegation: true}
	err := cache.DeallocPrefixAddresses(context.Background(), eniID, mixedPrefixes)
	assert.NoError(t, err)
}

// TestENIMetadataSubnetID tests that ENIMetadata correctly stores SubnetID
func TestENIMetadataSubnetID(t *testing.T) {
	tests := []struct {
		name     string
		subnetID string
	}{
		{"with subnet ID", "subnet-12345678"},
		{"with empty subnet ID", ""},
		{"with different subnet ID", "subnet-abcdefgh"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			eniMetadata := ENIMetadata{
				ENIID:        "eni-test",
				MAC:          "00:11:22:33:44:55",
				DeviceNumber: 1,
				SubnetID:     tt.subnetID,
			}

			assert.Equal(t, tt.subnetID, eniMetadata.SubnetID)
		})
	}
}

// TestDataStoreENISubnetID tests that datastore ENI correctly stores SubnetID
func TestDataStoreENISubnetID(t *testing.T) {
	ctrl, _ := setup(t)
	defer ctrl.Finish()

	tests := []struct {
		name     string
		subnetID string
	}{
		{"with subnet ID", "subnet-12345678"},
		{"with empty subnet ID", ""},
		{"with different subnet ID", "subnet-abcdefgh"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Create a mock logger
			mockLog := logger.DefaultLogger()
			ds := datastore.NewDataStore(mockLog, datastore.NullCheckpoint{}, false, 0)

			// Add ENI with SubnetID
			err := ds.AddENI("eni-test", 1, false, false, false, 100, tt.subnetID)
			assert.NoError(t, err)

			// Verify SubnetID is stored correctly
			eniInfos := ds.GetENIInfos()
			assert.NotNil(t, eniInfos)
			assert.Contains(t, eniInfos.ENIs, "eni-test")
			assert.Equal(t, tt.subnetID, eniInfos.ENIs["eni-test"].SubnetID)
		})
	}
}

func TestIsPrimaryENI(t *testing.T) {
	cache := &EC2InstanceMetadataCache{primaryENI: "eni-primary"}

	assert.True(t, cache.IsPrimaryENI("eni-primary"))
	assert.False(t, cache.IsPrimaryENI("eni-secondary"))
	assert.False(t, cache.IsPrimaryENI(""))
}

func TestIsEfaOnlyENI(t *testing.T) {
	cache := &EC2InstanceMetadataCache{
		efaOnlyENIsByNetworkCard: []string{"", "eni-efa"},
	}

	assert.True(t, cache.IsEfaOnlyENI(1, "eni-efa"))
	assert.False(t, cache.IsEfaOnlyENI(0, "eni-efa"))
	assert.False(t, cache.IsEfaOnlyENI(1, "eni-other"))
}

func TestIsUnmanagedENI(t *testing.T) {
	cache := &EC2InstanceMetadataCache{unmanagedENIs: StringSet{}}
	cache.unmanagedENIs.Set([]string{"eni-unmanaged"})

	assert.True(t, cache.IsUnmanagedENI("eni-unmanaged"))
	assert.False(t, cache.IsUnmanagedENI("eni-managed"))
	assert.False(t, cache.IsUnmanagedENI(""))
}

func TestSetConnectionTrackingSettings(t *testing.T) {
	tests := []struct {
		name           string
		config         *ec2types.ConnectionTrackingConfiguration
		expectSettings bool
		expectedTCP    int32
		expectedUDPS   int32
		expectedUDP    int32
	}{
		{
			name:           "nil config leaves settings nil",
			config:         nil,
			expectSettings: false,
		},
		{
			name:           "all fields nil in config leaves settings nil",
			config:         &ec2types.ConnectionTrackingConfiguration{},
			expectSettings: false,
		},
		{
			name: "all fields set uses actual values",
			config: &ec2types.ConnectionTrackingConfiguration{
				TcpEstablishedTimeout: aws.Int32(350),
				UdpStreamTimeout:      aws.Int32(120),
				UdpTimeout:            aws.Int32(45),
			},
			expectSettings: true,
			expectedTCP:    350,
			expectedUDPS:   120,
			expectedUDP:    45,
		},
		{
			name: "partial config leaves missing fields nil",
			config: &ec2types.ConnectionTrackingConfiguration{
				TcpEstablishedTimeout: aws.Int32(350),
			},
			expectSettings: true,
			expectedTCP:    350,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cache := &EC2InstanceMetadataCache{}
			cache.setConnectionTrackingSettings(tt.config)
			if !tt.expectSettings {
				assert.Nil(t, cache.connectionTrackingSpec)
				return
			}
			assert.NotNil(t, cache.connectionTrackingSpec)
			if tt.config.TcpEstablishedTimeout != nil {
				assert.Equal(t, tt.expectedTCP, *cache.connectionTrackingSpec.TcpEstablishedTimeout)
			} else {
				assert.Nil(t, cache.connectionTrackingSpec.TcpEstablishedTimeout)
			}
			if tt.config.UdpStreamTimeout != nil {
				assert.Equal(t, tt.expectedUDPS, *cache.connectionTrackingSpec.UdpStreamTimeout)
			} else {
				assert.Nil(t, cache.connectionTrackingSpec.UdpStreamTimeout)
			}
			if tt.config.UdpTimeout != nil {
				assert.Equal(t, tt.expectedUDP, *cache.connectionTrackingSpec.UdpTimeout)
			} else {
				assert.Nil(t, cache.connectionTrackingSpec.UdpTimeout)
			}
		})
	}
}

func TestCreateENIInputConnectionTrackingSpecification(t *testing.T) {
	tests := []struct {
		name      string
		settings  *ec2types.ConnectionTrackingSpecificationRequest
		expectNil bool
	}{
		{
			name:      "nil settings omits connection tracking from ENI input",
			settings:  nil,
			expectNil: true,
		},
		{
			name: "non-nil settings includes connection tracking in ENI input",
			settings: &ec2types.ConnectionTrackingSpecificationRequest{
				TcpEstablishedTimeout: aws.Int32(350),
				UdpStreamTimeout:      aws.Int32(120),
				UdpTimeout:            aws.Int32(45),
			},
			expectNil: false,
		},
		{
			name: "partial settings only includes non-nil fields in ENI input",
			settings: &ec2types.ConnectionTrackingSpecificationRequest{
				TcpEstablishedTimeout: aws.Int32(350),
			},
			expectNil: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cache := &EC2InstanceMetadataCache{
				securityGroups:         StringSet{},
				subnetID:               subnetID,
				connectionTrackingSpec: tt.settings,
			}
			input := cache.createENIInput("test", nil, 1)
			if tt.expectNil {
				assert.Nil(t, input.ConnectionTrackingSpecification)
			} else {
				assert.NotNil(t, input.ConnectionTrackingSpecification)
				assert.Equal(t, tt.settings.TcpEstablishedTimeout, input.ConnectionTrackingSpecification.TcpEstablishedTimeout)
				assert.Equal(t, tt.settings.UdpStreamTimeout, input.ConnectionTrackingSpecification.UdpStreamTimeout)
				assert.Equal(t, tt.settings.UdpTimeout, input.ConnectionTrackingSpecification.UdpTimeout)
			}
		})
	}

	// IPv6 mode also applies connection tracking settings
	t.Run("IPv6 mode applies connection tracking settings", func(t *testing.T) {
		settings := &ec2types.ConnectionTrackingSpecificationRequest{
			TcpEstablishedTimeout: aws.Int32(350),
			UdpStreamTimeout:      aws.Int32(120),
			UdpTimeout:            aws.Int32(45),
		}
		cache := &EC2InstanceMetadataCache{
			securityGroups:         StringSet{},
			subnetID:               subnetID,
			v6Enabled:              true,
			connectionTrackingSpec: settings,
		}
		input := cache.createENIInput("test", nil, 1)
		assert.NotNil(t, input.Ipv6AddressCount)
		assert.NotNil(t, input.ConnectionTrackingSpecification)
		assert.Equal(t, settings.TcpEstablishedTimeout, input.ConnectionTrackingSpecification.TcpEstablishedTimeout)
		assert.Equal(t, settings.UdpStreamTimeout, input.ConnectionTrackingSpecification.UdpStreamTimeout)
		assert.Equal(t, settings.UdpTimeout, input.ConnectionTrackingSpecification.UdpTimeout)
	})

	t.Run("IPv6 mode without connection tracking settings", func(t *testing.T) {
		cache := &EC2InstanceMetadataCache{
			securityGroups: StringSet{},
			subnetID:       subnetID,
			v6Enabled:      true,
		}
		input := cache.createENIInput("test", nil, 1)
		assert.NotNil(t, input.Ipv6AddressCount)
		assert.Nil(t, input.ConnectionTrackingSpecification)
	})
}

func TestDescribeAllENIsConnectionTracking(t *testing.T) {
	ctrl, mockEC2 := setup(t)
	defer ctrl.Finish()

	mockMetadata := testMetadata(nil)

	result := &ec2.DescribeNetworkInterfacesOutput{
		NetworkInterfaces: []ec2types.NetworkInterface{{
			NetworkInterfaceId: aws.String(primaryeniID),
			Attachment: &ec2types.NetworkInterfaceAttachment{
				DeviceIndex:      aws.Int32(0),
				NetworkCardIndex: aws.Int32(0),
			},
			ConnectionTrackingConfiguration: &ec2types.ConnectionTrackingConfiguration{
				TcpEstablishedTimeout: aws.Int32(350),
				UdpStreamTimeout:      aws.Int32(120),
				UdpTimeout:            aws.Int32(45),
			},
		}},
	}

	mockEC2.EXPECT().DescribeNetworkInterfaces(gomock.Any(), gomock.Any(), gomock.Any()).Return(result, nil)
	cache := &EC2InstanceMetadataCache{imds: TypedIMDS{mockMetadata}, ec2SVC: mockEC2, instanceType: "test"}
	vpc.SetInstance("test", 4, 10, 0, []vpc.NetworkCard{{MaximumNetworkInterfaces: 4, NetworkCardIndex: 0}}, "nitro", false)

	_, err := cache.DescribeAllENIs(context.Background())
	assert.NoError(t, err)
	assert.NotNil(t, cache.connectionTrackingSpec)
	assert.Equal(t, int32(350), *cache.connectionTrackingSpec.TcpEstablishedTimeout)
	assert.Equal(t, int32(120), *cache.connectionTrackingSpec.UdpStreamTimeout)
	assert.Equal(t, int32(45), *cache.connectionTrackingSpec.UdpTimeout)
}

func TestDescribeAllENIsNoConnectionTracking(t *testing.T) {
	ctrl, mockEC2 := setup(t)
	defer ctrl.Finish()

	mockMetadata := testMetadata(nil)

	result := &ec2.DescribeNetworkInterfacesOutput{
		NetworkInterfaces: []ec2types.NetworkInterface{{
			NetworkInterfaceId: aws.String(primaryeniID),
			Attachment: &ec2types.NetworkInterfaceAttachment{
				DeviceIndex:      aws.Int32(0),
				NetworkCardIndex: aws.Int32(0),
			},
		}},
	}

	mockEC2.EXPECT().DescribeNetworkInterfaces(gomock.Any(), gomock.Any(), gomock.Any()).Return(result, nil)
	cache := &EC2InstanceMetadataCache{imds: TypedIMDS{mockMetadata}, ec2SVC: mockEC2, instanceType: "test"}
	vpc.SetInstance("test", 4, 10, 0, []vpc.NetworkCard{{MaximumNetworkInterfaces: 4, NetworkCardIndex: 0}}, "nitro", false)

	_, err := cache.DescribeAllENIs(context.Background())
	assert.NoError(t, err)
	assert.Nil(t, cache.connectionTrackingSpec)
}

// TestGetAttachedENIsIPv6OnlyENIInIPv4Cluster tests that an unmanaged-ENI with only IPv6
// addresses does not cause a crash when the cluster is running in IPv4 mode
func TestGetAttachedENIsIPv6OnlyENIInIPv4Cluster(t *testing.T) {
	mockMetadata := testMetadata(map[string]interface{}{
		metadataMACPath:                                  primaryMAC + " " + eni2MAC,
		metadataMACPath + eni2MAC:                        imdsMACFieldsV6Only,
		metadataMACPath + eni2MAC + metadataDeviceNum:    eni2Device,
		metadataMACPath + eni2MAC + metadataInterface:    eni2ID,
		metadataMACPath + eni2MAC + metadataSubnetID:     subnetID,
		metadataMACPath + eni2MAC + metadataIPv6s:        eni2v6IP,
		metadataMACPath + eni2MAC + metadataSubnetV6CIDR: subnetv6CIDR,
	})

	// IPv4 mode cluster: v4Enabled=true, v6Enabled=false
	cache := &EC2InstanceMetadataCache{imds: TypedIMDS{mockMetadata}, v4Enabled: true, v6Enabled: false}
	ens, err := cache.GetAttachedENIs()
	if assert.NoError(t, err) {
		assert.Equal(t, 2, len(ens))
		// The IPv6-only ENI should have its IPv6 addresses populated
		assert.Len(t, ens[1].IPv6Addresses, 1)
		assert.Equal(t, eni2v6IP, aws.ToString(ens[1].IPv6Addresses[0].Ipv6Address))
		// No IPv4 addresses on this ENI
		assert.Empty(t, ens[1].IPv4Addresses)
	}
}

func TestAllocIPv6PrefixesRetryOnThrottle(t *testing.T) {
	ctrl, mockEC2 := setup(t)
	defer ctrl.Finish()

	throttleErr := &smithy.GenericAPIError{Code: "Throttling", Message: "Rate exceeded"}
	successOut := &ec2.AssignIpv6AddressesOutput{AssignedIpv6Prefixes: []string{"2001:db8::/80"}}

	gomock.InOrder(
		mockEC2.EXPECT().AssignIpv6Addresses(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil, throttleErr),
		mockEC2.EXPECT().AssignIpv6Addresses(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil, throttleErr),
		mockEC2.EXPECT().AssignIpv6Addresses(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil, throttleErr),
		mockEC2.EXPECT().AssignIpv6Addresses(gomock.Any(), gomock.Any(), gomock.Any()).Return(successOut, nil),
	)

	cache := &EC2InstanceMetadataCache{ec2SVC: mockEC2}
	prefixes, err := cache.allocIPv6Prefixes(context.Background(), eniID, time.Millisecond)
	assert.NoError(t, err)
	if assert.Len(t, prefixes, 1) {
		assert.Equal(t, "2001:db8::/80", aws.ToString(prefixes[0]))
	}
}

func TestAllocIPv6PrefixesRetryExhausted(t *testing.T) {
	ctrl, mockEC2 := setup(t)
	defer ctrl.Finish()

	throttleErr := &smithy.GenericAPIError{Code: "Throttling", Message: "Rate exceeded"}
	for i := 0; i < maxENIEC2APIRetries; i++ {
		mockEC2.EXPECT().AssignIpv6Addresses(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil, throttleErr)
	}

	cache := &EC2InstanceMetadataCache{ec2SVC: mockEC2}
	_, err := cache.allocIPv6Prefixes(context.Background(), eniID, time.Millisecond)
	assert.Error(t, err)
}

func TestAllocIPv6PrefixesNonRetryable(t *testing.T) {
	ctrl, mockEC2 := setup(t)
	defer ctrl.Finish()

	authErr := &smithy.GenericAPIError{Code: "UnauthorizedOperation", Message: "not authorized"}
	// Exactly one call expected — non-retryable errors must short-circuit.
	mockEC2.EXPECT().AssignIpv6Addresses(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil, authErr).Times(1)

	cache := &EC2InstanceMetadataCache{ec2SVC: mockEC2}
	_, err := cache.allocIPv6Prefixes(context.Background(), eniID, time.Millisecond)
	assert.Error(t, err)
}
