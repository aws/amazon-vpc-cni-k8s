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
	"fmt"
	"net"
	"os"
	"reflect"
	"sort"
	"testing"
	"time"

	"github.com/aws/amazon-vpc-cni-k8s/utils"

	"github.com/aws/smithy-go"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	ec2types "github.com/aws/aws-sdk-go-v2/service/ec2/types"
	"github.com/golang/mock/gomock"
	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/vishvananda/netlink"
	corev1 "k8s.io/api/core/v1"
	v1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	testclient "sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/aws/amazon-vpc-cni-k8s/pkg/apis/crd/v1alpha1"
	eniconfigscheme "github.com/aws/amazon-vpc-cni-k8s/pkg/apis/crd/v1alpha1"
	"github.com/aws/amazon-vpc-cni-k8s/pkg/awsutils"
	mock_awsutils "github.com/aws/amazon-vpc-cni-k8s/pkg/awsutils/mocks"
	mock_eniconfig "github.com/aws/amazon-vpc-cni-k8s/pkg/eniconfig/mocks"
	"github.com/aws/amazon-vpc-cni-k8s/pkg/ipamd/datastore"
	"github.com/aws/amazon-vpc-cni-k8s/pkg/networkutils"
	mock_networkutils "github.com/aws/amazon-vpc-cni-k8s/pkg/networkutils/mocks"
	"github.com/aws/amazon-vpc-cni-k8s/pkg/vpc"
	"github.com/aws/amazon-vpc-cni-k8s/utils/prometheusmetrics"
	rcscheme "github.com/aws/amazon-vpc-resource-controller-k8s/apis/vpcresources/v1alpha1"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
)

const (
	primaryENIid           = "eni-00000000"
	secENIid               = "eni-00000001"
	terENIid               = "eni-00000002"
	primaryMAC             = "12:ef:2a:98:e5:5a"
	secMAC                 = "12:ef:2a:98:e5:5b"
	terMAC                 = "12:ef:2a:98:e5:5c"
	primaryDevice          = 0
	secDevice              = 2
	terDevice              = 3
	primarySubnet          = "10.10.10.0/24"
	secSubnet              = "10.10.20.0/24"
	terSubnet              = "10.10.30.0/24"
	ipaddr01               = "10.10.10.11"
	ipaddr02               = "10.10.10.12"
	ipaddr03               = "10.10.10.13"
	ipaddr11               = "10.10.20.11"
	ipaddr12               = "10.10.20.12"
	ipaddr21               = "10.10.30.11"
	ipaddr22               = "10.10.30.12"
	vpcCIDR                = "10.10.0.0/16"
	vpcIPv6CIDR            = "2001:db8::/56"
	myNodeName             = "testNodeName"
	prefix01               = "10.10.30.0/28"
	prefix02               = "10.10.40.0/28"
	ipaddrPD01             = "10.10.30.0"
	ipaddrPD02             = "10.10.40.0"
	v6ipaddr01             = "2001:db8::1/128"
	v6prefix01             = "2001:db8::/64"
	instanceID             = "i-0e1f3b9eb950e4980"
	externalEniConfigLabel = "vpc.amazonaws.com/externalEniConfig"
	defaultNetworkCard     = 0
	maxENIPerNIC           = 4
	primaryENI             = primaryENIid
	secENI                 = secENIid
	primaryIP              = ipaddr01
)

type testMocks struct {
	ctrl      *gomock.Controller
	awsutils  *mock_awsutils.MockAPIs
	k8sClient client.Client
	network   *mock_networkutils.MockNetworkAPIs
	eniconfig *mock_eniconfig.MockENIConfig
	// isHyperPod is returned by the IsHyperPod mock
	isHyperPod bool
}

func setup(t *testing.T) *testMocks {
	ctrl := gomock.NewController(t)
	k8sSchema := runtime.NewScheme()
	clientgoscheme.AddToScheme(k8sSchema)
	eniconfigscheme.AddToScheme(k8sSchema)
	rcscheme.AddToScheme(k8sSchema)

	m := &testMocks{
		ctrl:      ctrl,
		awsutils:  mock_awsutils.NewMockAPIs(ctrl),
		k8sClient: testclient.NewClientBuilder().WithScheme(k8sSchema).Build(),
		network:   mock_networkutils.NewMockNetworkAPIs(ctrl),
		eniconfig: mock_eniconfig.NewMockENIConfig(ctrl),
	}
	m.awsutils.EXPECT().IsHyperPod().DoAndReturn(func() bool { return m.isHyperPod }).AnyTimes()
	return m
}

// testNodeProviderID is a normal (non-HyperPod) EKS providerID used by nodeInit tests to
// assert the node's providerID is passed through to InitHyperPodFromProviderID.
const testNodeProviderID = "aws:///us-west-2a/i-0abc123def4567890"

func TestNodeInit(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()
	ctx := context.Background()

	fakeCheckpoint := datastore.CheckpointData{
		Version: datastore.CheckpointFormatVersion,
		Allocations: []datastore.CheckpointEntry{
			{IPAMKey: datastore.IPAMKey{NetworkName: "net0", ContainerID: "sandbox-id", IfName: "eth0"}, IPv4: ipaddr02},
		},
	}

	mockContext := &IPAMContext{
		awsClient:       m.awsutils,
		k8sClient:       m.k8sClient,
		maxIPsPerENI:    14,
		maxENI:          4,
		warmENITarget:   1,
		warmIPTarget:    3,
		numNetworkCards: 1,
		primaryIP:       make(map[string]string),
		terminating:     int32(0),
		networkClient:   m.network,
		dataStoreAccess: &datastore.DataStoreAccess{
			DataStores: []*datastore.DataStore{datastore.NewDataStore(log, datastore.NewTestCheckpoint(fakeCheckpoint), false, defaultNetworkCard)},
		},
		myNodeName:            myNodeName,
		enableIPv4:            true,
		enableIPv6:            false,
		enableMultiNICSupport: false,
		withApiServer:         true,
	}
	mockContext.unmanagedENI = make([]int, mockContext.numNetworkCards)

	eni1, eni2, _ := getDummyENIMetadata()

	var cidrs []string
	m.awsutils.EXPECT().GetENILimit().Return(4)
	m.awsutils.EXPECT().GetENIIPv4Limit().Return(14)
	m.awsutils.EXPECT().GetNetworkCards().Return([]vpc.NetworkCard{{NetworkCardIndex: 0, MaximumNetworkInterfaces: 4}}).AnyTimes()
	m.awsutils.EXPECT().SetUnmanagedNetworkCards(gomock.Any()).AnyTimes()
	m.awsutils.EXPECT().IsUnmanagedNIC(gomock.Any()).Return(false).AnyTimes()
	m.awsutils.EXPECT().IsEfaOnlyENI(gomock.Any(), gomock.Any()).Return(false).AnyTimes()
	m.awsutils.EXPECT().GetIPv4sFromEC2(gomock.Any(), eni1.ENIID).AnyTimes().Return(eni1.IPv4Addresses, nil)
	m.awsutils.EXPECT().GetIPv4sFromEC2(gomock.Any(), eni2.ENIID).AnyTimes().Return(eni2.IPv4Addresses, nil)
	m.awsutils.EXPECT().IsUnmanagedENI(eni1.ENIID).Return(false).AnyTimes()
	m.awsutils.EXPECT().IsUnmanagedENI(eni2.ENIID).Return(false).AnyTimes()
	m.awsutils.EXPECT().IsUnmanagedNIC(eni2.NetworkCard).Return(false).AnyTimes()
	m.awsutils.EXPECT().IsEfaOnlyENI(gomock.Any(), gomock.Any()).Return(false).AnyTimes()
	m.awsutils.EXPECT().TagENI(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	m.network.EXPECT().GetRouteTableNumberForENI(eni1.NetworkCard, gomock.Any(), eni1.DeviceNumber, gomock.Any(), false).Times(1)
	m.network.EXPECT().GetRouteTableNumberForENI(eni2.NetworkCard, gomock.Any(), eni2.DeviceNumber, gomock.Any(), false).Times(1)

	primaryIP := net.ParseIP(ipaddr01)
	m.awsutils.EXPECT().GetVPCIPv4CIDRs().AnyTimes().Return(cidrs, nil)
	m.awsutils.EXPECT().GetPrimaryENImac().Return("")
	m.network.EXPECT().SetupHostNetwork(cidrs, "", &primaryIP, false, false).Return(nil)
	m.network.EXPECT().CleanUpStaleAWSChains(true, false).Return(nil)
	m.awsutils.EXPECT().GetPrimaryENI().AnyTimes().Return(primaryENIid)
	m.awsutils.EXPECT().RefreshSGIDs(gomock.Any(), gomock.Any(), gomock.Any()).AnyTimes().Return(nil)
	m.awsutils.EXPECT().SetUnmanagedNetworkCards(gomock.Any()).AnyTimes()
	eniMetadataSlice := []awsutils.ENIMetadata{eni1, eni2}
	resp := awsutils.DescribeAllENIsResult{
		ENIMetadata:             eniMetadataSlice,
		TagMap:                  map[string]awsutils.TagMap{},
		TrunkENI:                "",
		EFAENIs:                 make(map[string]bool),
		EFAOnlyENIByNetworkCard: []string{""},
		ENIsByNetworkCard:       [][]string{defaultNetworkCard: {eni1.ENIID, eni2.ENIID}},
	}

	m.awsutils.EXPECT().DescribeAllENIs(gomock.Any()).Return(resp, nil)
	m.awsutils.EXPECT().SetEFAOnlyENIs(resp.EFAOnlyENIByNetworkCard).Times(1)
	m.network.EXPECT().SetupENINetwork(gomock.Any(), secMAC, defaultNetworkCard, secSubnet, maxENIPerNIC, false, gomock.Any(), gomock.Any()).AnyTimes()

	m.awsutils.EXPECT().GetLocalIPv4().Return(primaryIP).AnyTimes().AnyTimes()

	var rules []netlink.Rule
	m.network.EXPECT().GetRuleList(false).Return(rules, nil).AnyTimes()
	m.network.EXPECT().UpdateRuleListBySrc(gomock.Any(), gomock.Any()).AnyTimes()
	m.network.EXPECT().GetExternalServiceCIDRs().Return(nil).AnyTimes()
	m.network.EXPECT().UpdateExternalServiceIpRules(gomock.Any(), gomock.Any()).AnyTimes()

	maxPods, _ := resource.ParseQuantity("500")
	fakeNode := v1.Node{
		TypeMeta:   metav1.TypeMeta{Kind: "Node"},
		ObjectMeta: metav1.ObjectMeta{Name: myNodeName},
		Spec:       v1.NodeSpec{ProviderID: testNodeProviderID},
		Status: v1.NodeStatus{
			Capacity: v1.ResourceList{
				v1.ResourcePods: maxPods,
			},
		},
	}
	m.k8sClient.Create(ctx, &fakeNode)
	m.awsutils.EXPECT().InitHyperPodFromProviderID(context.Background(), testNodeProviderID).Return(nil).Times(1)

	// Add IPs
	m.awsutils.EXPECT().AllocIPAddresses(gomock.Any(), gomock.Any(), gomock.Any())
	os.Setenv("MY_NODE_NAME", myNodeName)
	err := mockContext.nodeInit(context.Background())
	assert.NoError(t, err)
	// nodeInit caches IP_COOLDOWN_PERIOD so the eks_insight hold-down does not take the
	// datastore lock on every failed pod ADD.
	assert.Equal(t, 30*time.Second, mockContext.ipCooldown)
}

func TestNodeInitwithPDenabledIPv4Mode(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()
	ctx := context.Background()

	fakeCheckpoint := datastore.CheckpointData{
		Version: datastore.CheckpointFormatVersion,
		Allocations: []datastore.CheckpointEntry{
			{IPAMKey: datastore.IPAMKey{NetworkName: "net0", ContainerID: "sandbox-id", IfName: "eth0"}, IPv4: ipaddrPD01},
		},
	}

	mockContext := &IPAMContext{
		awsClient:         m.awsutils,
		k8sClient:         m.k8sClient,
		maxIPsPerENI:      224,
		maxPrefixesPerENI: 14,
		maxENI:            4,
		warmENITarget:     1,
		numNetworkCards:   1,
		warmIPTarget:      3,
		primaryIP:         make(map[string]string),
		terminating:       int32(0),
		networkClient:     m.network,
		dataStoreAccess: &datastore.DataStoreAccess{
			DataStores: []*datastore.DataStore{datastore.NewDataStore(log, datastore.NewTestCheckpoint(fakeCheckpoint), true, defaultNetworkCard)},
		},
		myNodeName:             myNodeName,
		enablePrefixDelegation: true,
		enableIPv4:             true,
		enableIPv6:             false,
		withApiServer:          true,
	}

	eni1, eni2 := getDummyENIMetadataWithPrefix()
	var cidrs []string
	m.awsutils.EXPECT().GetENILimit().Return(4)
	m.awsutils.EXPECT().GetENIIPv4Limit().Return(14)
	m.awsutils.EXPECT().GetNetworkCards().Return([]vpc.NetworkCard{{NetworkCardIndex: 0, MaximumNetworkInterfaces: 4}}).AnyTimes()
	m.awsutils.EXPECT().SetUnmanagedNetworkCards(gomock.Any()).AnyTimes()
	m.awsutils.EXPECT().IsUnmanagedNIC(gomock.Any()).Return(false).AnyTimes()
	m.awsutils.EXPECT().IsEfaOnlyENI(gomock.Any(), gomock.Any()).Return(false).AnyTimes()
	m.awsutils.EXPECT().GetIPv4PrefixesFromEC2(gomock.Any(), eni1.ENIID).AnyTimes().Return(eni1.IPv4Prefixes, nil)
	m.awsutils.EXPECT().GetIPv4PrefixesFromEC2(gomock.Any(), eni2.ENIID).AnyTimes().Return(eni2.IPv4Prefixes, nil)
	m.awsutils.EXPECT().IsUnmanagedENI(eni1.ENIID).Return(false).AnyTimes()
	m.awsutils.EXPECT().IsUnmanagedENI(eni2.ENIID).Return(false).AnyTimes()
	m.awsutils.EXPECT().IsUnmanagedNIC(eni2.NetworkCard).Return(false).AnyTimes()
	m.awsutils.EXPECT().TagENI(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	m.awsutils.EXPECT().IsEfaOnlyENI(gomock.Any(), gomock.Any()).Return(false).AnyTimes()
	m.network.EXPECT().GetRouteTableNumberForENI(eni1.NetworkCard, gomock.Any(), eni1.DeviceNumber, gomock.Any(), false).Times(1)
	m.network.EXPECT().GetRouteTableNumberForENI(eni2.NetworkCard, gomock.Any(), eni2.DeviceNumber, gomock.Any(), false).Times(1)

	primaryIP := net.ParseIP(ipaddr01)
	m.awsutils.EXPECT().GetVPCIPv4CIDRs().AnyTimes().Return(cidrs, nil)
	m.awsutils.EXPECT().GetPrimaryENImac().Return("")
	m.network.EXPECT().SetupHostNetwork(cidrs, "", &primaryIP, false, false).Return(nil)
	m.network.EXPECT().CleanUpStaleAWSChains(true, false).Return(nil)
	m.awsutils.EXPECT().GetPrimaryENI().AnyTimes().Return(primaryENIid)
	m.awsutils.EXPECT().RefreshSGIDs(gomock.Any(), gomock.Any(), gomock.Any()).AnyTimes().Return(nil)
	m.awsutils.EXPECT().SetUnmanagedNetworkCards(gomock.Any()).AnyTimes()

	eniMetadataSlice := []awsutils.ENIMetadata{eni1, eni2}
	resp := awsutils.DescribeAllENIsResult{
		ENIMetadata:             eniMetadataSlice,
		TagMap:                  map[string]awsutils.TagMap{},
		TrunkENI:                "",
		EFAENIs:                 make(map[string]bool),
		EFAOnlyENIByNetworkCard: []string{""},
		ENIsByNetworkCard:       [][]string{defaultNetworkCard: {eni1.ENIID, eni2.ENIID}},
	}
	m.awsutils.EXPECT().DescribeAllENIs(gomock.Any()).Return(resp, nil)
	m.awsutils.EXPECT().SetEFAOnlyENIs(resp.EFAOnlyENIByNetworkCard).Times(1)
	m.awsutils.EXPECT().SetUnmanagedENIs(gomock.Any()).AnyTimes()
	m.network.EXPECT().SetupENINetwork(gomock.Any(), secMAC, defaultNetworkCard, secSubnet, maxENIPerNIC, false, gomock.Any(), gomock.Any()).AnyTimes()

	m.awsutils.EXPECT().GetLocalIPv4().Return(primaryIP).AnyTimes().AnyTimes()

	var rules []netlink.Rule
	m.network.EXPECT().GetRuleList(false).Return(rules, nil).AnyTimes()
	m.network.EXPECT().UpdateRuleListBySrc(gomock.Any(), gomock.Any()).AnyTimes()
	m.network.EXPECT().GetExternalServiceCIDRs().Return(nil).AnyTimes()
	m.network.EXPECT().UpdateExternalServiceIpRules(gomock.Any(), gomock.Any()).AnyTimes()

	maxPods, _ := resource.ParseQuantity("500")
	fakeNode := v1.Node{
		TypeMeta:   metav1.TypeMeta{Kind: "Node"},
		ObjectMeta: metav1.ObjectMeta{Name: myNodeName},
		Spec:       v1.NodeSpec{ProviderID: testNodeProviderID},
		Status: v1.NodeStatus{
			Capacity: v1.ResourceList{
				v1.ResourcePods: maxPods,
			},
		},
	}
	m.k8sClient.Create(ctx, &fakeNode)
	m.awsutils.EXPECT().InitHyperPodFromProviderID(context.Background(), testNodeProviderID).Return(nil).Times(1)

	os.Setenv("MY_NODE_NAME", myNodeName)
	err := mockContext.nodeInit(context.Background())
	assert.NoError(t, err)
}

func TestNodeInitwithPDenabledIPv6Mode(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()
	ctx := context.Background()

	fakeCheckpoint := datastore.CheckpointData{
		Version: datastore.CheckpointFormatVersion,
		Allocations: []datastore.CheckpointEntry{
			{IPAMKey: datastore.IPAMKey{NetworkName: "net0", ContainerID: "sandbox-id", IfName: "eth0"}, IPv6: ipaddrPD01},
		},
	}

	mockContext := &IPAMContext{
		awsClient:         m.awsutils,
		k8sClient:         m.k8sClient,
		maxIPsPerENI:      224,
		maxPrefixesPerENI: 1,
		maxENI:            1,
		warmENITarget:     1,
		warmIPTarget:      1,
		primaryIP:         make(map[string]string),
		terminating:       int32(0),
		networkClient:     m.network,
		numNetworkCards:   1,
		dataStoreAccess: &datastore.DataStoreAccess{
			DataStores: []*datastore.DataStore{datastore.NewDataStore(log, datastore.NewTestCheckpoint(fakeCheckpoint), true, defaultNetworkCard)},
		},
		myNodeName:             myNodeName,
		enablePrefixDelegation: true,
		enableIPv4:             false,
		enableIPv6:             true,
		withApiServer:          true,
	}

	eni1 := getDummyENIMetadataWithV6Prefix()

	cidrs := []string{vpcIPv6CIDR}
	m.awsutils.EXPECT().IsUnmanagedENI(eni1.ENIID).Return(false).AnyTimes()
	m.awsutils.EXPECT().IsUnmanagedNIC(eni1.NetworkCard).Return(false).AnyTimes()

	m.awsutils.EXPECT().IsEfaOnlyENI(gomock.Any(), gomock.Any()).Return(false).AnyTimes()
	m.awsutils.EXPECT().TagENI(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).AnyTimes()

	// primaryIP := net.ParseIP(ipaddr01)
	primaryIPv6 := net.ParseIP(v6ipaddr01)
	m.awsutils.EXPECT().GetVPCIPv6CIDRs().Return(cidrs, nil).AnyTimes()
	m.network.EXPECT().SetupHostNetwork(cidrs, eni1.MAC, &primaryIPv6, false, true).Return(nil)
	m.network.EXPECT().CleanUpStaleAWSChains(false, true).Return(nil)
	m.awsutils.EXPECT().GetIPv6PrefixesFromEC2(gomock.Any(), eni1.ENIID).AnyTimes().Return(eni1.IPv6Prefixes, nil)
	m.awsutils.EXPECT().GetPrimaryENI().AnyTimes().Return(primaryENIid)
	m.awsutils.EXPECT().GetPrimaryENImac().Return(eni1.MAC)
	m.awsutils.EXPECT().IsPrimaryENI(primaryENIid).Return(true).AnyTimes()
	m.awsutils.EXPECT().SetUnmanagedNetworkCards(gomock.Any()).AnyTimes()
	var rules []netlink.Rule
	m.network.EXPECT().GetRuleList(mockContext.enableIPv6).Return(rules, nil)
	m.network.EXPECT().GetRouteTableNumberForENI(eni1.NetworkCard, gomock.Any(), eni1.DeviceNumber, gomock.Any(), true).Times(1)

	m.network.EXPECT().GetExternalServiceCIDRs().Return(nil)
	m.network.EXPECT().UpdateExternalServiceIpRules(gomock.Any(), gomock.Any())
	m.awsutils.EXPECT().RefreshSGIDs(gomock.Any(), gomock.Any(), gomock.Any()).AnyTimes().Return(nil)

	eniMetadataSlice := []awsutils.ENIMetadata{eni1}
	resp := awsutils.DescribeAllENIsResult{
		ENIMetadata:             eniMetadataSlice,
		TagMap:                  map[string]awsutils.TagMap{},
		TrunkENI:                "",
		EFAENIs:                 make(map[string]bool),
		EFAOnlyENIByNetworkCard: []string{""},
		ENIsByNetworkCard:       [][]string{defaultNetworkCard: {eni1.ENIID}},
	}

	m.awsutils.EXPECT().GetENILimit().Return(1)
	m.awsutils.EXPECT().DescribeAllENIs(gomock.Any()).Return(resp, nil)
	m.awsutils.EXPECT().SetEFAOnlyENIs(resp.EFAOnlyENIByNetworkCard).Times(1)
	m.awsutils.EXPECT().GetLocalIPv6().Return(primaryIPv6).AnyTimes()

	fakeNode := v1.Node{
		TypeMeta:   metav1.TypeMeta{Kind: "Node"},
		ObjectMeta: metav1.ObjectMeta{Name: myNodeName},
		Spec:       v1.NodeSpec{ProviderID: testNodeProviderID},
		Status:     v1.NodeStatus{},
	}
	m.k8sClient.Create(ctx, &fakeNode)
	m.awsutils.EXPECT().InitHyperPodFromProviderID(context.Background(), testNodeProviderID).Return(nil).Times(1)
	os.Setenv("MY_NODE_NAME", myNodeName)

	err := mockContext.nodeInit(context.Background())
	assert.NoError(t, err)
}

func getDummyENIMetadata() (awsutils.ENIMetadata, awsutils.ENIMetadata, awsutils.ENIMetadata) {
	primary := true
	notPrimary := false
	testAddr1 := ipaddr01
	testAddr2 := ipaddr02
	testAddr11 := ipaddr11
	testAddr12 := ipaddr12
	testAddr21 := ipaddr21
	testAddr22 := ipaddr22
	eni1 := awsutils.ENIMetadata{
		ENIID:          primaryENIid,
		NetworkCard:    defaultNetworkCard,
		MAC:            primaryMAC,
		DeviceNumber:   primaryDevice,
		SubnetIPv4CIDR: primarySubnet,
		SubnetID:       "subnet-1",
		IPv4Addresses: []ec2types.NetworkInterfacePrivateIpAddress{
			{
				PrivateIpAddress: &testAddr1, Primary: &primary,
			},
			{
				PrivateIpAddress: &testAddr2, Primary: &notPrimary,
			},
		},
	}

	eni2 := awsutils.ENIMetadata{
		ENIID:          secENIid,
		MAC:            secMAC,
		NetworkCard:    defaultNetworkCard,
		DeviceNumber:   secDevice,
		SubnetIPv4CIDR: secSubnet,
		SubnetID:       "subnet-2",
		IPv4Addresses: []ec2types.NetworkInterfacePrivateIpAddress{
			{
				PrivateIpAddress: &testAddr11, Primary: &notPrimary,
			},
			{
				PrivateIpAddress: &testAddr12, Primary: &notPrimary,
			},
		},
	}

	eni3 := awsutils.ENIMetadata{
		ENIID:          terENIid,
		MAC:            terMAC,
		NetworkCard:    defaultNetworkCard,
		DeviceNumber:   terDevice,
		SubnetIPv4CIDR: terSubnet,
		SubnetID:       "subnet-3",
		IPv4Addresses: []ec2types.NetworkInterfacePrivateIpAddress{
			{
				PrivateIpAddress: &testAddr21, Primary: &notPrimary,
			},
			{
				PrivateIpAddress: &testAddr22, Primary: &notPrimary,
			},
		},
	}
	return eni1, eni2, eni3
}

func getDummyENIMetadataWithPrefix() (awsutils.ENIMetadata, awsutils.ENIMetadata) {
	primary := true
	testAddr1 := ipaddr01
	testPrefix1 := prefix01
	testAddr2 := ipaddr11
	eni1 := awsutils.ENIMetadata{
		ENIID:          primaryENIid,
		MAC:            primaryMAC,
		NetworkCard:    defaultNetworkCard,
		DeviceNumber:   primaryDevice,
		SubnetIPv4CIDR: primarySubnet,
		SubnetID:       "subnet-1",
		IPv4Addresses: []ec2types.NetworkInterfacePrivateIpAddress{
			{
				PrivateIpAddress: &testAddr1, Primary: &primary,
			},
		},
		IPv4Prefixes: []ec2types.Ipv4PrefixSpecification{
			{
				Ipv4Prefix: &testPrefix1,
			},
		},
	}

	eni2 := awsutils.ENIMetadata{
		ENIID:          secENIid,
		MAC:            secMAC,
		DeviceNumber:   secDevice,
		NetworkCard:    defaultNetworkCard,
		SubnetIPv4CIDR: secSubnet,
		SubnetID:       "subnet-2",
		IPv4Addresses: []ec2types.NetworkInterfacePrivateIpAddress{
			{
				PrivateIpAddress: &testAddr2, Primary: &primary,
			},
		},
	}
	return eni1, eni2
}

func getDummyENIMetadataWithV6Prefix() awsutils.ENIMetadata {
	primary := true
	testAddr1 := v6ipaddr01
	testv6Prefix := v6prefix01
	eni1 := awsutils.ENIMetadata{
		ENIID:          primaryENIid,
		MAC:            primaryMAC,
		NetworkCard:    defaultNetworkCard,
		DeviceNumber:   primaryDevice,
		SubnetIPv4CIDR: primarySubnet,
		SubnetID:       "subnet-excluded",
		IPv4Addresses: []ec2types.NetworkInterfacePrivateIpAddress{
			{
				PrivateIpAddress: &testAddr1, Primary: &primary,
			},
		},
		IPv6Prefixes: []ec2types.Ipv6PrefixSpecification{
			{
				Ipv6Prefix: &testv6Prefix,
			},
		},
	}

	return eni1
}

func TestIncreaseIPPoolDefault(t *testing.T) {
	_ = os.Unsetenv(envCustomNetworkCfg)
	testIncreaseIPPool(t, false, false, false, false)
	testIncreaseIPPool(t, false, false, false, true)
}

func TestIncreaseIPPoolSubnetDiscoveryUnfilledENI(t *testing.T) {
	_ = os.Unsetenv(envCustomNetworkCfg)
	testIncreaseIPPool(t, false, false, true, false)
	testIncreaseIPPool(t, false, false, true, true)
}

func TestIncreaseIPPoolCustomENI(t *testing.T) {
	_ = os.Setenv(envCustomNetworkCfg, "true")
	_ = os.Setenv("MY_NODE_NAME", myNodeName)
	testIncreaseIPPool(t, true, false, false, false)
	testIncreaseIPPool(t, true, false, false, true)
}

// Testing that the ENI will be allocated on non schedulable node when the AWS_MANAGE_ENIS_NON_SCHEDULABLE is set to `true`
func TestIncreaseIPPoolCustomENIOnNonSchedulableNode(t *testing.T) {
	_ = os.Setenv(envCustomNetworkCfg, "true")
	_ = os.Setenv(envManageENIsNonSchedulable, "true")
	_ = os.Setenv("MY_NODE_NAME", myNodeName)
	testIncreaseIPPool(t, true, true, false, false)
	testIncreaseIPPool(t, true, true, false, true)
}

// Testing that the ENI will NOT be allocated on non schedulable node when the AWS_MANAGE_ENIS_NON_SCHEDULABLE is not set
func TestIncreaseIPPoolCustomENIOnNonSchedulableNodeDefault(t *testing.T) {
	_ = os.Unsetenv(envManageENIsNonSchedulable)
	_ = os.Setenv(envCustomNetworkCfg, "true")
	_ = os.Setenv("MY_NODE_NAME", myNodeName)
	testIncreaseIPPool(t, true, true, false, false)
	testIncreaseIPPool(t, true, true, false, true)
}

func testIncreaseIPPool(t *testing.T, useENIConfig bool, unschedulableNode bool, subnetDiscovery bool, eniTrunking bool) {
	m := setup(t)
	defer m.ctrl.Finish()
	ctx := context.Background()

	mockContext := &IPAMContext{
		awsClient:                 m.awsutils,
		k8sClient:                 m.k8sClient,
		maxIPsPerENI:              14,
		maxENI:                    4,
		warmENITarget:             1,
		dataStoreAccess:           testDatastore(),
		networkClient:             m.network,
		useCustomNetworking:       UseCustomNetworkCfg(),
		useSubnetDiscovery:        UseSubnetDiscovery(),
		manageENIsNonScheduleable: ManageENIsOnNonSchedulableNode(),
		primaryIP:                 make(map[string]string),
		terminating:               int32(0),
		enableMultiNICSupport:     false,
		unmanagedENI:              []int{0},
	}

	if subnetDiscovery {
		mockContext.dataStoreAccess.GetDataStore(defaultNetworkCard).AddENI(primaryENIid, primaryDevice, true, false, false, networkutils.CalculateRouteTableId(primaryDevice, 0), "")
	}

	// Add mock expectations for unified ENI exclusion approach (needed when UseSubnetDiscovery() is true)
	if UseSubnetDiscovery() {
		m.awsutils.EXPECT().IsSubnetExcluded(gomock.Any(), "subnet-primary").AnyTimes().Return(false, nil)
		m.awsutils.EXPECT().IsSubnetExcluded(gomock.Any(), "subnet-secondary").AnyTimes().Return(false, nil)
	}

	primary := true
	notPrimary := false
	testAddr1 := ipaddr01
	testAddr2 := ipaddr02
	testAddr11 := ipaddr11
	testAddr12 := ipaddr12
	eni2 := secENIid

	podENIConfig := &v1alpha1.ENIConfigSpec{
		SecurityGroups: []string{"sg1-id", "sg2-id"},
		Subnet:         "subnet1",
	}
	var sg []*string

	for _, sgID := range podENIConfig.SecurityGroups {
		sg = append(sg, aws.String(sgID))
	}

	eniMetadata := []awsutils.ENIMetadata{
		{
			ENIID:          primaryENIid,
			MAC:            primaryMAC,
			DeviceNumber:   primaryDevice,
			SubnetIPv4CIDR: primarySubnet,
			SubnetID:       "subnet-primary",
			IPv4Addresses: []ec2types.NetworkInterfacePrivateIpAddress{
				{
					PrivateIpAddress: &testAddr1, Primary: &primary,
				},
				{
					PrivateIpAddress: &testAddr2, Primary: &primary,
				},
			},
		},
		{
			ENIID:          secENIid,
			MAC:            secMAC,
			DeviceNumber:   secDevice,
			SubnetIPv4CIDR: secSubnet,
			SubnetID:       "subnet-secondary",
			IPv4Addresses: []ec2types.NetworkInterfacePrivateIpAddress{
				{
					PrivateIpAddress: &testAddr11, Primary: &notPrimary,
				},
				{
					PrivateIpAddress: &testAddr12, Primary: &notPrimary,
				},
			},
		},
	}

	if unschedulableNode {
		val, exist := os.LookupEnv(envManageENIsNonSchedulable)
		if exist && val == "true" {
			assertAllocationExternalCalls(true, useENIConfig, m, sg, podENIConfig, eni2, eniMetadata, false, eniTrunking)
		} else {
			assertAllocationExternalCalls(false, useENIConfig, m, sg, podENIConfig, eni2, eniMetadata, false, eniTrunking)
		}
	} else if subnetDiscovery {
		assertAllocationExternalCalls(true, useENIConfig, m, sg, podENIConfig, eni2, eniMetadata, true, eniTrunking)
	} else {
		assertAllocationExternalCalls(true, useENIConfig, m, sg, podENIConfig, eni2, eniMetadata, false, eniTrunking)
	}

	if mockContext.useCustomNetworking {
		mockContext.myNodeName = myNodeName

		labels := map[string]string{
			"k8s.amazonaws.com/eniConfig": "az1",
		}
		// Create a Fake Node
		fakeNode := v1.Node{
			TypeMeta:   metav1.TypeMeta{Kind: "Node"},
			ObjectMeta: metav1.ObjectMeta{Name: myNodeName, Labels: labels},
			Spec:       v1.NodeSpec{},
			Status:     v1.NodeStatus{},
		}
		if unschedulableNode {
			fakeNode.Spec.Taints = append(fakeNode.Spec.Taints, corev1.Taint{
				Key:    "node.kubernetes.io/unschedulable",
				Effect: corev1.TaintEffectNoSchedule,
			})
		}
		m.k8sClient.Create(ctx, &fakeNode)

		// Create a dummy ENIConfig
		fakeENIConfig := v1alpha1.ENIConfig{
			TypeMeta:   metav1.TypeMeta{},
			ObjectMeta: metav1.ObjectMeta{Name: "az1"},
			Spec: eniconfigscheme.ENIConfigSpec{
				Subnet:         "subnet1",
				SecurityGroups: []string{"sg1-id", "sg2-id"},
			},
			Status: eniconfigscheme.ENIConfigStatus{},
		}
		m.k8sClient.Create(ctx, &fakeENIConfig)
	}
	mockContext.increaseDatastorePool(ctx, defaultNetworkCard)
}

func assertAllocationExternalCalls(shouldCall bool, useENIConfig bool, m *testMocks, sg []*string, podENIConfig *eniconfigscheme.ENIConfigSpec, eni2 string, eniMetadata []awsutils.ENIMetadata, subnetDiscovery bool, eniTrunking bool) {
	callCount := 0
	if shouldCall {
		callCount = 1
	}

	originalErr := errors.New("err")

	m.awsutils.EXPECT().IsTrunkingCompatible().Times(callCount).Return(eniTrunking)

	if useENIConfig {
		m.awsutils.EXPECT().AllocENI(gomock.Any(), sg, podENIConfig.Subnet, 14, 0).Times(callCount).Return(eni2, nil)
	} else if subnetDiscovery {
		m.awsutils.EXPECT().AllocIPAddresses(gomock.Any(), primaryENIid, 14).Times(callCount).Return(nil, &smithy.GenericAPIError{
			Code:    "InsufficientFreeAddressesInSubnet",
			Message: originalErr.Error(),
			Fault:   smithy.FaultUnknown,
		})
		m.awsutils.EXPECT().AllocIPAddresses(gomock.Any(), primaryENIid, 1).Times(callCount).Return(nil, &smithy.GenericAPIError{
			Code:    "InsufficientFreeAddressesInSubnet",
			Message: originalErr.Error(),
			Fault:   smithy.FaultUnknown,
		})
		m.awsutils.EXPECT().AllocENI(gomock.Any(), nil, "", 14, 0).Times(callCount).Return(eni2, nil)
	} else {
		m.awsutils.EXPECT().AllocENI(gomock.Any(), nil, "", 14, 0).Times(callCount).Return(eni2, nil)
	}
	m.awsutils.EXPECT().GetPrimaryENI().AnyTimes().Return(primaryENIid)
	m.awsutils.EXPECT().WaitForENIAndIPsAttached(secENIid, 14).Times(callCount).Return(eniMetadata[1], nil)
	m.network.EXPECT().SetupENINetwork(gomock.Any(), secMAC, defaultNetworkCard, secSubnet, maxENIPerNIC, false, gomock.Any(), gomock.Any()).AnyTimes().Times(callCount)

	// Add missing GetRouteTableNumberForENI expectation
	m.network.EXPECT().GetRouteTableNumberForENI(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Times(callCount).Return(0, false, nil)

	// Add expectations for unified ENI exclusion approach
	if subnetDiscovery {
		// Mock IsSubnetExcluded calls
		m.awsutils.EXPECT().IsSubnetExcluded(gomock.Any(), "subnet-primary").AnyTimes().Return(false, nil)
		m.awsutils.EXPECT().IsSubnetExcluded(gomock.Any(), "subnet-secondary").AnyTimes().Return(false, nil)
	}
}

func TestIncreasePrefixPoolDefault(t *testing.T) {
	_ = os.Unsetenv(envCustomNetworkCfg)
	_ = os.Setenv("MY_NODE_NAME", myNodeName)
	testIncreasePrefixPool(t, false, false, true)
	testIncreasePrefixPool(t, false, false, false)
}

func TestIncreasePrefixPoolSubnetDiscoveryUnfilledENI(t *testing.T) {
	_ = os.Unsetenv(envCustomNetworkCfg)
	_ = os.Setenv("MY_NODE_NAME", myNodeName)
	testIncreasePrefixPool(t, false, true, true)
	testIncreasePrefixPool(t, false, true, false)
}

func TestIncreasePrefixPoolCustomENI(t *testing.T) {
	_ = os.Setenv(envCustomNetworkCfg, "true")
	_ = os.Setenv("MY_NODE_NAME", myNodeName)
	testIncreasePrefixPool(t, true, false, true)
	testIncreasePrefixPool(t, true, false, false)
}

func testIncreasePrefixPool(t *testing.T, useENIConfig, subnetDiscovery bool, eniTrunking bool) {
	m := setup(t)
	defer m.ctrl.Finish()
	ctx := context.Background()

	mockContext := &IPAMContext{
		awsClient:                 m.awsutils,
		k8sClient:                 m.k8sClient,
		maxIPsPerENI:              256,
		maxPrefixesPerENI:         16,
		maxENI:                    4,
		warmENITarget:             1,
		warmPrefixTarget:          1,
		networkClient:             m.network,
		useCustomNetworking:       UseCustomNetworkCfg(),
		useSubnetDiscovery:        UseSubnetDiscovery(),
		manageENIsNonScheduleable: ManageENIsOnNonSchedulableNode(),
		primaryIP:                 make(map[string]string),
		terminating:               int32(0),
		enablePrefixDelegation:    true,
		unmanagedENI:              []int{0},
	}

	mockContext.dataStoreAccess = testDatastorewithPrefix()
	if subnetDiscovery {
		mockContext.dataStoreAccess.GetDataStore(defaultNetworkCard).AddENI(primaryENIid, primaryDevice, true, false, false, networkutils.CalculateRouteTableId(primaryDevice, 0), "")
	}

	// Add mock expectations for unified ENI exclusion approach (needed when UseSubnetDiscovery() is true)
	if UseSubnetDiscovery() {
		m.awsutils.EXPECT().IsSubnetExcluded(gomock.Any(), "subnet-primary").AnyTimes().Return(false, nil)
		m.awsutils.EXPECT().IsSubnetExcluded(gomock.Any(), "subnet-secondary").AnyTimes().Return(false, nil)
	}

	primary := true
	testAddr1 := ipaddr01
	testAddr11 := ipaddr11
	testPrefix1 := prefix01
	testPrefix2 := prefix02
	eni2 := secENIid

	podENIConfig := &v1alpha1.ENIConfigSpec{
		SecurityGroups: []string{"sg1-id", "sg2-id"},
		Subnet:         "subnet1",
	}
	var sg []*string

	for _, sgID := range podENIConfig.SecurityGroups {
		sg = append(sg, aws.String(sgID))
	}

	originalErr := errors.New("err")

	m.awsutils.EXPECT().IsTrunkingCompatible().Return(eniTrunking)

	if useENIConfig {
		m.awsutils.EXPECT().AllocENI(gomock.Any(), sg, podENIConfig.Subnet, 1, defaultNetworkCard).Return(eni2, nil)
	} else if subnetDiscovery {
		m.awsutils.EXPECT().AllocIPAddresses(gomock.Any(), primaryENIid, 1).Return(nil, &smithy.GenericAPIError{
			Code:    "InsufficientFreeAddressesInSubnet",
			Message: originalErr.Error(),
			Fault:   smithy.FaultUnknown,
		})
		m.awsutils.EXPECT().AllocIPAddresses(gomock.Any(), primaryENIid, 1).Return(nil, &smithy.GenericAPIError{
			Code:    "InsufficientFreeAddressesInSubnet",
			Message: originalErr.Error(),
			Fault:   smithy.FaultUnknown,
		})
		m.awsutils.EXPECT().AllocENI(gomock.Any(), nil, "", 1, defaultNetworkCard).Return(eni2, nil)
	} else {
		m.awsutils.EXPECT().AllocENI(gomock.Any(), nil, "", 1, defaultNetworkCard).Return(eni2, nil)
	}

	eniMetadata := []awsutils.ENIMetadata{
		{
			ENIID:          primaryENIid,
			MAC:            primaryMAC,
			DeviceNumber:   primaryDevice,
			SubnetIPv4CIDR: primarySubnet,
			SubnetID:       "subnet-primary",
			IPv4Addresses: []ec2types.NetworkInterfacePrivateIpAddress{
				{
					PrivateIpAddress: &testAddr1, Primary: &primary,
				},
			},
			IPv4Prefixes: []ec2types.Ipv4PrefixSpecification{
				{
					Ipv4Prefix: &testPrefix1,
				},
			},
		},
		{
			ENIID:          secENIid,
			MAC:            secMAC,
			DeviceNumber:   secDevice,
			SubnetIPv4CIDR: secSubnet,
			SubnetID:       "subnet-secondary",
			IPv4Addresses: []ec2types.NetworkInterfacePrivateIpAddress{
				{
					PrivateIpAddress: &testAddr11, Primary: &primary,
				},
			},
			IPv4Prefixes: []ec2types.Ipv4PrefixSpecification{
				{
					Ipv4Prefix: &testPrefix2,
				},
			},
		},
	}

	m.awsutils.EXPECT().GetPrimaryENI().AnyTimes().Return(primaryENIid)
	m.awsutils.EXPECT().WaitForENIAndIPsAttached(secENIid, 1).Return(eniMetadata[1], nil)
	m.network.EXPECT().SetupENINetwork(gomock.Any(), secMAC, defaultNetworkCard, secSubnet, maxENIPerNIC, false, gomock.Any(), gomock.Any()).AnyTimes()

	// Add missing GetRouteTableNumberForENI expectation
	m.network.EXPECT().GetRouteTableNumberForENI(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(0, false, nil)

	if mockContext.useCustomNetworking {
		mockContext.myNodeName = myNodeName

		labels := map[string]string{
			"k8s.amazonaws.com/eniConfig": "az1",
		}
		// Create a Fake Node
		fakeNode := v1.Node{
			TypeMeta:   metav1.TypeMeta{Kind: "Node"},
			ObjectMeta: metav1.ObjectMeta{Name: myNodeName, Labels: labels},
			Spec:       v1.NodeSpec{},
			Status:     v1.NodeStatus{},
		}
		m.k8sClient.Create(ctx, &fakeNode)

		// Create a dummy ENIConfig
		fakeENIConfig := v1alpha1.ENIConfig{
			TypeMeta:   metav1.TypeMeta{},
			ObjectMeta: metav1.ObjectMeta{Name: "az1"},
			Spec: eniconfigscheme.ENIConfigSpec{
				Subnet:         "subnet1",
				SecurityGroups: []string{"sg1-id", "sg2-id"},
			},
			Status: eniconfigscheme.ENIConfigStatus{},
		}
		m.k8sClient.Create(ctx, &fakeENIConfig)
	}

	mockContext.increaseDatastorePool(ctx, defaultNetworkCard)
}

// TestDecreaseIPPool checks that the deallocation honors the warm IP targets when deallocations happens across multiple enis
// Here we setup two enis and allocate two ip addresses each. We set the warm IP target to 1. We expect that the deallocation
// to happen only once in the loop when multiple enis have one freeable ip address each.
func TestDecreaseIPPool(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()

	mockContext := &IPAMContext{
		awsClient:          m.awsutils,
		warmIPTarget:       1,
		lastDecreaseIPPool: time.Now().Add(-60 * time.Second),
	}
	mockContext.reconcileCooldownCache.cache = make(map[string]time.Time)

	testAddr1 := net.IPNet{IP: net.ParseIP(ipaddr01), Mask: net.IPv4Mask(255, 255, 255, 255)}
	testAddr2 := net.IPNet{IP: net.ParseIP(ipaddr02), Mask: net.IPv4Mask(255, 255, 255, 255)}
	testAddr11 := net.IPNet{IP: net.ParseIP(ipaddr11), Mask: net.IPv4Mask(255, 255, 255, 255)}
	testAddr12 := net.IPNet{IP: net.ParseIP(ipaddr12), Mask: net.IPv4Mask(255, 255, 255, 255)}
	// TODO Fix getting datastore
	mockContext.dataStoreAccess = testDatastore()

	mockContext.dataStoreAccess.GetDataStore(defaultNetworkCard).AddENI(primaryENIid, primaryDevice, true, false, false, networkutils.CalculateRouteTableId(primaryDevice, 0), "")
	mockContext.dataStoreAccess.GetDataStore(defaultNetworkCard).AddIPv4CidrToStore(primaryENIid, testAddr1, false)
	mockContext.dataStoreAccess.GetDataStore(defaultNetworkCard).AddIPv4CidrToStore(primaryENIid, testAddr2, false)
	mockContext.dataStoreAccess.GetDataStore(defaultNetworkCard).AssignPodIPv4Address(datastore.IPAMKey{ContainerID: "container1"}, datastore.IPAMMetadata{K8SPodName: "pod1"})

	mockContext.dataStoreAccess.GetDataStore(defaultNetworkCard).AddENI(secENIid, secDevice, true, false, false, networkutils.CalculateRouteTableId(secDevice, 0), "")
	mockContext.dataStoreAccess.GetDataStore(defaultNetworkCard).AddIPv4CidrToStore(secENIid, testAddr11, false)
	mockContext.dataStoreAccess.GetDataStore(defaultNetworkCard).AddIPv4CidrToStore(secENIid, testAddr12, false)
	mockContext.dataStoreAccess.GetDataStore(defaultNetworkCard).AssignPodIPv4Address(datastore.IPAMKey{ContainerID: "container2"}, datastore.IPAMMetadata{K8SPodName: "pod2"})

	m.awsutils.EXPECT().DeallocPrefixAddresses(gomock.Any(), gomock.Any(), gomock.Any()).Times(1)
	m.awsutils.EXPECT().DeallocIPAddresses(gomock.Any(), gomock.Any(), gomock.Any()).Times(1)

	short, over, enabled := mockContext.datastoreTargetState(nil, defaultNetworkCard)
	assert.Equal(t, 0, short)      // there would not be any shortage
	assert.Equal(t, 1, over)       // out of 4 IPs we have 2 IPs assigned, warm IP target is 1, so over is 1
	assert.Equal(t, true, enabled) // there is warm ip target enabled with the value of 1

	mockContext.decreaseDatastorePool(context.Background(), defaultNetworkCard)

	short, over, enabled = mockContext.datastoreTargetState(nil, defaultNetworkCard)
	assert.Equal(t, 0, short)      // there would not be any shortage
	assert.Equal(t, 0, over)       // after the above deallocation this should be zero
	assert.Equal(t, true, enabled) // there is warm ip target enabled with the value of 1

	// make another call just to ensure that more deallocations do not happen
	mockContext.decreaseDatastorePool(context.Background(), defaultNetworkCard)

	short, over, enabled = mockContext.datastoreTargetState(nil, defaultNetworkCard)
	assert.Equal(t, 0, short)      // there would not be any shortage
	assert.Equal(t, 0, over)       // after the above deallocation this should be zero
	assert.Equal(t, true, enabled) // there is warm ip target enabled with the value of 1
}

func TestTryFreeENI_DeletesPrimaryIPEntry(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()

	mockContext := &IPAMContext{
		awsClient:     m.awsutils,
		networkClient: m.network,
		k8sClient:     m.k8sClient,
		primaryIP:     make(map[string]string),
		terminating:   int32(0),
	}
	mockContext.dataStoreAccess = testDatastore()

	// Add primary ENI
	mockContext.dataStoreAccess.GetDataStore(defaultNetworkCard).AddENI(primaryENIid, primaryDevice, true, false, false, networkutils.CalculateRouteTableId(primaryDevice, 0), "")
	testAddr1 := net.IPNet{IP: net.ParseIP(ipaddr01), Mask: net.IPv4Mask(255, 255, 255, 255)}
	mockContext.dataStoreAccess.GetDataStore(defaultNetworkCard).AddIPv4CidrToStore(primaryENIid, testAddr1, false)

	// Add secondary ENI with one IP
	mockContext.dataStoreAccess.GetDataStore(defaultNetworkCard).AddENI(secENIid, secDevice, false, false, false, networkutils.CalculateRouteTableId(secDevice, 0), "")
	testAddr11 := net.IPNet{IP: net.ParseIP(ipaddr11), Mask: net.IPv4Mask(255, 255, 255, 255)}
	mockContext.dataStoreAccess.GetDataStore(defaultNetworkCard).AddIPv4CidrToStore(secENIid, testAddr11, false)
	mockContext.primaryIP[secENIid] = ipaddr11

	// Wait for ENI to pass minENILifeTime (1m) so it becomes deletable
	time.Sleep(61 * time.Second)

	// Expect FreeENI and DeleteRulesBySrc to succeed
	m.awsutils.EXPECT().FreeENI(gomock.Any(), secENIid).Return(nil)
	m.network.EXPECT().DeleteRulesBySrc(ipaddr11, false).Return(nil)

	mockContext.tryFreeENI(context.Background(), defaultNetworkCard)

	// Verify ENI is removed from datastore
	eniInfos := mockContext.dataStoreAccess.GetDataStore(defaultNetworkCard).GetENIInfos()
	_, eniInDatastore := eniInfos.ENIs[secENIid]
	assert.False(t, eniInDatastore, "freed ENI should be removed from datastore")

	// Verify primaryIP entry was deleted
	_, exists := mockContext.primaryIP[secENIid]
	assert.False(t, exists, "primaryIP entry for freed ENI should be deleted")
}

func TestTryFreeENI_DeletesPrimaryIPEntryOnRuleFailure(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()

	mockContext := &IPAMContext{
		awsClient:     m.awsutils,
		networkClient: m.network,
		k8sClient:     m.k8sClient,
		primaryIP:     make(map[string]string),
		terminating:   int32(0),
	}
	mockContext.dataStoreAccess = testDatastore()

	// Add primary ENI
	mockContext.dataStoreAccess.GetDataStore(defaultNetworkCard).AddENI(primaryENIid, primaryDevice, true, false, false, networkutils.CalculateRouteTableId(primaryDevice, 0), "")
	testAddr1 := net.IPNet{IP: net.ParseIP(ipaddr01), Mask: net.IPv4Mask(255, 255, 255, 255)}
	mockContext.dataStoreAccess.GetDataStore(defaultNetworkCard).AddIPv4CidrToStore(primaryENIid, testAddr1, false)

	// Add secondary ENI with one IP
	mockContext.dataStoreAccess.GetDataStore(defaultNetworkCard).AddENI(secENIid, secDevice, false, false, false, networkutils.CalculateRouteTableId(secDevice, 0), "")
	testAddr11 := net.IPNet{IP: net.ParseIP(ipaddr11), Mask: net.IPv4Mask(255, 255, 255, 255)}
	mockContext.dataStoreAccess.GetDataStore(defaultNetworkCard).AddIPv4CidrToStore(secENIid, testAddr11, false)
	mockContext.primaryIP[secENIid] = ipaddr11

	// Wait for ENI to pass minENILifeTime (1m) so it becomes deletable
	time.Sleep(61 * time.Second)

	// FreeENI succeeds but DeleteRulesBySrc fails
	m.awsutils.EXPECT().FreeENI(gomock.Any(), secENIid).Return(nil)
	m.network.EXPECT().DeleteRulesBySrc(ipaddr11, false).Return(errors.New("transient netlink failure"))

	mockContext.tryFreeENI(context.Background(), defaultNetworkCard)

	// Verify ENI is removed from datastore
	eniInfos := mockContext.dataStoreAccess.GetDataStore(defaultNetworkCard).GetENIInfos()
	_, eniInDatastore := eniInfos.ENIs[secENIid]
	assert.False(t, eniInDatastore, "freed ENI should be removed from datastore")

	// Verify primaryIP entry was still deleted despite rule deletion failure
	_, exists := mockContext.primaryIP[secENIid]
	assert.False(t, exists, "primaryIP entry for freed ENI should be deleted even when DeleteRulesBySrc fails")
}

func TestTryAddIPToENI(t *testing.T) {
	_ = os.Unsetenv(envCustomNetworkCfg)
	m := setup(t)
	defer m.ctrl.Finish()
	ctx := context.Background()

	primary := true
	notPrimary := false
	testAddr1 := ipaddr01
	testAddr2 := ipaddr02
	testAddr11 := ipaddr11
	testAddr12 := ipaddr12

	warmIPTarget := 3
	mockContext := &IPAMContext{
		k8sClient:     m.k8sClient,
		awsClient:     m.awsutils,
		maxIPsPerENI:  14,
		maxENI:        4,
		warmENITarget: 1,
		warmIPTarget:  warmIPTarget,
		networkClient: m.network,
		primaryIP:     make(map[string]string),
		terminating:   int32(0),
		unmanagedENI:  []int{0},
	}

	mockContext.dataStoreAccess = testDatastore()

	m.awsutils.EXPECT().IsTrunkingCompatible().Return(true)
	m.awsutils.EXPECT().AllocENI(context.Background(), nil, "", warmIPTarget, defaultNetworkCard).Return(secENIid, nil)
	eniMetadata := []awsutils.ENIMetadata{
		{
			ENIID:          primaryENIid,
			MAC:            primaryMAC,
			DeviceNumber:   primaryDevice,
			SubnetIPv4CIDR: primarySubnet,
			IPv4Addresses: []ec2types.NetworkInterfacePrivateIpAddress{
				{
					PrivateIpAddress: &testAddr1, Primary: &primary,
				},
				{
					PrivateIpAddress: &testAddr2, Primary: &notPrimary,
				},
			},
		},
		{
			ENIID:          secENIid,
			MAC:            secMAC,
			DeviceNumber:   secDevice,
			SubnetIPv4CIDR: secSubnet,
			IPv4Addresses: []ec2types.NetworkInterfacePrivateIpAddress{
				{
					PrivateIpAddress: &testAddr11, Primary: &notPrimary,
				},
				{
					PrivateIpAddress: &testAddr12, Primary: &notPrimary,
				},
			},
		},
	}
	m.awsutils.EXPECT().WaitForENIAndIPsAttached(secENIid, 3).Return(eniMetadata[1], nil)
	m.awsutils.EXPECT().GetPrimaryENI().Return(primaryENIid)
	m.network.EXPECT().SetupENINetwork(gomock.Any(), secMAC, defaultNetworkCard, secSubnet, maxENIPerNIC, false, gomock.Any(), gomock.Any()).AnyTimes()

	// Add missing GetRouteTableNumberForENI expectation
	m.network.EXPECT().GetRouteTableNumberForENI(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(0, false, nil)

	mockContext.myNodeName = myNodeName

	// Create a Fake Node
	fakeNode := v1.Node{
		TypeMeta:   metav1.TypeMeta{Kind: "Node"},
		ObjectMeta: metav1.ObjectMeta{Name: myNodeName},
		Spec:       v1.NodeSpec{},
		Status:     v1.NodeStatus{},
	}
	m.k8sClient.Create(ctx, &fakeNode)
	mockContext.increaseDatastorePool(ctx, defaultNetworkCard)
}

func TestNodeIPPoolReconcile(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()
	ctx := context.Background()

	mockContext := &IPAMContext{
		awsClient:       m.awsutils,
		networkClient:   m.network,
		primaryIP:       make(map[string]string),
		terminating:     int32(0),
		maxENI:          4,
		numNetworkCards: 1,
	}

	mockContext.dataStoreAccess = testDatastore()

	primary := true
	primaryENIMetadata := getPrimaryENIMetadata()
	testAddr1 := *primaryENIMetadata.IPv4Addresses[0].PrivateIpAddress
	// Always the primary ENI
	m.awsutils.EXPECT().GetPrimaryENI().AnyTimes().Return(primaryENIid)
	m.awsutils.EXPECT().IsUnmanagedENI(primaryENIid).AnyTimes().Return(false)
	m.awsutils.EXPECT().IsUnmanagedNIC(primaryENIMetadata.NetworkCard).AnyTimes().Return(false)
	m.awsutils.EXPECT().TagENI(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	eniMetadataList := []awsutils.ENIMetadata{primaryENIMetadata}
	m.awsutils.EXPECT().GetAttachedENIs().Return(eniMetadataList, nil)
	resp := awsutils.DescribeAllENIsResult{
		ENIMetadata:             eniMetadataList,
		TagMap:                  map[string]awsutils.TagMap{},
		TrunkENI:                "",
		EFAENIs:                 make(map[string]bool),
		EFAOnlyENIByNetworkCard: []string{""},
		ENIsByNetworkCard:       [][]string{defaultNetworkCard: {primaryENIMetadata.ENIID}},
	}
	m.awsutils.EXPECT().DescribeAllENIs(gomock.Any()).Return(resp, nil)
	m.awsutils.EXPECT().SetUnmanagedNetworkCards(gomock.Any()).AnyTimes()
	m.awsutils.EXPECT().IsEfaOnlyENI(defaultNetworkCard, primaryENIid).AnyTimes().Return(false)
	m.network.EXPECT().GetRouteTableNumberForENI(defaultNetworkCard, gomock.Any(), primaryDevice, mockContext.maxENI, false).AnyTimes()
	mockContext.nodeIPPoolReconcile(ctx, 0)

	curENIs := mockContext.dataStoreAccess.GetDataStore(defaultNetworkCard).GetENIInfos()
	assert.Equal(t, 1, len(curENIs.ENIs))
	assert.Equal(t, 2, curENIs.TotalIPs)

	// 1 secondary IP lost in IMDS
	oneIPUnassigned := []awsutils.ENIMetadata{
		{
			ENIID:          primaryENIid,
			MAC:            primaryMAC,
			DeviceNumber:   primaryDevice,
			SubnetIPv4CIDR: primarySubnet,
			IPv4Addresses: []ec2types.NetworkInterfacePrivateIpAddress{
				{
					PrivateIpAddress: &testAddr1, Primary: &primary,
				},
			},
		},
	}

	m.awsutils.EXPECT().GetAttachedENIs().Return(oneIPUnassigned, nil)
	m.awsutils.EXPECT().GetIPv4sFromEC2(gomock.Any(), primaryENIid).Return(oneIPUnassigned[0].IPv4Addresses, nil)

	mockContext.nodeIPPoolReconcile(ctx, 0)
	curENIs = mockContext.dataStoreAccess.GetDataStore(defaultNetworkCard).GetENIInfos()
	assert.Equal(t, 1, len(curENIs.ENIs))
	assert.Equal(t, 0, curENIs.TotalIPs)

	// New ENI attached
	newENIMetadata := getSecondaryENIMetadata()

	twoENIs := append(oneIPUnassigned, newENIMetadata)

	// Two ENIs found
	m.awsutils.EXPECT().GetAttachedENIs().Return(twoENIs, nil)
	m.awsutils.EXPECT().IsUnmanagedENI(secENIid).Times(2).Return(false)
	m.awsutils.EXPECT().IsEfaOnlyENI(0, secENIid).AnyTimes().Return(false)
	m.awsutils.EXPECT().IsUnmanagedNIC(defaultNetworkCard).AnyTimes().Return(false)
	resp2 := awsutils.DescribeAllENIsResult{
		ENIMetadata:             twoENIs,
		TagMap:                  map[string]awsutils.TagMap{},
		TrunkENI:                "",
		EFAENIs:                 make(map[string]bool),
		EFAOnlyENIByNetworkCard: []string{""},
		ENIsByNetworkCard:       [][]string{defaultNetworkCard: {primaryENIid, newENIMetadata.ENIID}},
	}

	m.awsutils.EXPECT().DescribeAllENIs(gomock.Any()).Return(resp2, nil)
	m.network.EXPECT().SetupENINetwork(gomock.Any(), secMAC, defaultNetworkCard, secSubnet, maxENIPerNIC, false, gomock.Any(), gomock.Any())
	m.network.EXPECT().GetRouteTableNumberForENI(defaultNetworkCard, gomock.Any(), secDevice, mockContext.maxENI, false).Times(1)
	mockContext.nodeIPPoolReconcile(ctx, 0)

	// Verify that we now have 2 ENIs, primary ENI with 0 secondary IPs, and secondary ENI with 1 secondary IP
	curENIs = mockContext.dataStoreAccess.GetDataStore(defaultNetworkCard).GetENIInfos()
	assert.Equal(t, 2, len(curENIs.ENIs))
	assert.Equal(t, 1, curENIs.TotalIPs)

	// Remove the secondary ENI in the IMDS metadata
	m.awsutils.EXPECT().GetAttachedENIs().Return(oneIPUnassigned, nil)

	mockContext.nodeIPPoolReconcile(ctx, 0)
	curENIs = mockContext.dataStoreAccess.GetDataStore(defaultNetworkCard).GetENIInfos()
	assert.Equal(t, 1, len(curENIs.ENIs))
	assert.Equal(t, 0, curENIs.TotalIPs)
}

func TestNodePrefixPoolReconcile(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()
	ctx := context.Background()

	mockContext := &IPAMContext{
		awsClient:              m.awsutils,
		networkClient:          m.network,
		primaryIP:              make(map[string]string),
		terminating:            int32(0),
		enablePrefixDelegation: true,
		maxENI:                 4,
		numNetworkCards:        1,
	}

	mockContext.dataStoreAccess = testDatastorewithPrefix()

	primary := true
	primaryENIMetadata := getPrimaryENIMetadataPDenabled()

	testAddr1 := *primaryENIMetadata.IPv4Addresses[0].PrivateIpAddress
	// Always the primary ENI
	m.awsutils.EXPECT().GetPrimaryENI().AnyTimes().Return(primaryENIid)
	m.awsutils.EXPECT().IsUnmanagedENI(primaryENIid).AnyTimes().Return(false)
	m.awsutils.EXPECT().IsUnmanagedNIC(primaryENIMetadata.NetworkCard).AnyTimes().Return(false)
	m.awsutils.EXPECT().IsEfaOnlyENI(defaultNetworkCard, primaryENIid).AnyTimes().Return(false)
	m.awsutils.EXPECT().TagENI(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	eniMetadataList := []awsutils.ENIMetadata{primaryENIMetadata}
	m.awsutils.EXPECT().GetAttachedENIs().Return(eniMetadataList, nil)
	resp := awsutils.DescribeAllENIsResult{
		ENIMetadata:             eniMetadataList,
		TagMap:                  map[string]awsutils.TagMap{},
		TrunkENI:                "",
		EFAENIs:                 make(map[string]bool),
		EFAOnlyENIByNetworkCard: []string{""},
		ENIsByNetworkCard:       [][]string{defaultNetworkCard: {primaryENIMetadata.ENIID}},
	}
	m.awsutils.EXPECT().DescribeAllENIs(gomock.Any()).Return(resp, nil)
	m.awsutils.EXPECT().SetUnmanagedNetworkCards(gomock.Any()).AnyTimes()
	m.network.EXPECT().GetRouteTableNumberForENI(defaultNetworkCard, gomock.Any(), primaryDevice, mockContext.maxENI, false).AnyTimes()
	mockContext.nodeIPPoolReconcile(ctx, 0)

	curENIs := mockContext.dataStoreAccess.GetDataStore(defaultNetworkCard).GetENIInfos()
	assert.Equal(t, 1, len(curENIs.ENIs))
	assert.Equal(t, 16, curENIs.TotalIPs)

	// 1 prefix lost in IMDS
	oneIPUnassigned := []awsutils.ENIMetadata{
		{
			ENIID:          primaryENIid,
			MAC:            primaryMAC,
			DeviceNumber:   primaryDevice,
			SubnetIPv4CIDR: primarySubnet,
			IPv4Addresses: []ec2types.NetworkInterfacePrivateIpAddress{
				{
					PrivateIpAddress: &testAddr1, Primary: &primary,
				},
			},
			// IPv4Prefixes: make([]*ec2.Ipv4PrefixSpecification, 0),
			IPv4Prefixes: nil,
		},
	}
	m.awsutils.EXPECT().GetAttachedENIs().Return(oneIPUnassigned, nil)
	m.awsutils.EXPECT().GetIPv4PrefixesFromEC2(gomock.Any(), primaryENIid).Return(oneIPUnassigned[0].IPv4Prefixes, nil)
	// m.awsutils.EXPECT().GetIPv4sFromEC2(gomock.Any(),primaryENIid).Return(oneIPUnassigned[0].IPv4Addresses, nil)

	mockContext.nodeIPPoolReconcile(ctx, 0)
	curENIs = mockContext.dataStoreAccess.GetDataStore(defaultNetworkCard).GetENIInfos()
	assert.Equal(t, 1, len(curENIs.ENIs))
	assert.Equal(t, 0, curENIs.TotalIPs)

	// New ENI attached
	newENIMetadata := getSecondaryENIMetadataPDenabled()

	twoENIs := append(oneIPUnassigned, newENIMetadata)

	// Two ENIs found
	m.awsutils.EXPECT().GetAttachedENIs().Return(twoENIs, nil)
	m.awsutils.EXPECT().IsUnmanagedENI(secENIid).Times(2).Return(false)
	m.awsutils.EXPECT().IsEfaOnlyENI(defaultNetworkCard, secENIid).AnyTimes().Return(false)
	m.awsutils.EXPECT().IsUnmanagedNIC(defaultNetworkCard).AnyTimes().Return(false)
	resp2 := awsutils.DescribeAllENIsResult{
		ENIMetadata:             twoENIs,
		TagMap:                  map[string]awsutils.TagMap{},
		TrunkENI:                "",
		EFAENIs:                 make(map[string]bool),
		EFAOnlyENIByNetworkCard: []string{""},
		ENIsByNetworkCard:       [][]string{defaultNetworkCard: {primaryENIid, newENIMetadata.ENIID}},
	}

	m.awsutils.EXPECT().DescribeAllENIs(gomock.Any()).Return(resp2, nil)
	m.network.EXPECT().SetupENINetwork(gomock.Any(), secMAC, defaultNetworkCard, secSubnet, maxENIPerNIC, false, gomock.Any(), gomock.Any())
	m.network.EXPECT().GetRouteTableNumberForENI(defaultNetworkCard, gomock.Any(), gomock.Any(), mockContext.maxENI, false).AnyTimes()
	mockContext.nodeIPPoolReconcile(ctx, 0)

	// Verify that we now have 2 ENIs, primary ENI with 0 prefixes, and secondary ENI with 1 prefix
	curENIs = mockContext.dataStoreAccess.GetDataStore(defaultNetworkCard).GetENIInfos()
	assert.Equal(t, 2, len(curENIs.ENIs))
	assert.Equal(t, 16, curENIs.TotalIPs)

	// Remove the secondary ENI in the IMDS metadata
	m.awsutils.EXPECT().GetAttachedENIs().Return(oneIPUnassigned, nil)

	mockContext.nodeIPPoolReconcile(ctx, 0)
	curENIs = mockContext.dataStoreAccess.GetDataStore(defaultNetworkCard).GetENIInfos()
	assert.Equal(t, 1, len(curENIs.ENIs))
	assert.Equal(t, 0, curENIs.TotalIPs)
}

func TestGetWarmENITarget(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()

	_ = os.Setenv("WARM_IP_TARGET", "5")
	warmIPTarget := getWarmIPTarget()
	assert.Equal(t, warmIPTarget, 5)

	_ = os.Unsetenv("WARM_IP_TARGET")
	warmIPTarget = getWarmIPTarget()
	assert.Equal(t, warmIPTarget, noWarmIPTarget)

	_ = os.Setenv("WARM_IP_TARGET", "non-integer-string")
	warmIPTarget = getWarmIPTarget()
	assert.Equal(t, warmIPTarget, noWarmIPTarget)
}

func TestGetWarmPrefixTarget(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()

	_ = os.Setenv("WARM_PREFIX_TARGET", "5")
	warmPrefixTarget := getWarmPrefixTarget()
	assert.Equal(t, warmPrefixTarget, 5)

	_ = os.Unsetenv("WARM_PREFIX_TARGET")
	warmPrefixTarget = getWarmPrefixTarget()
	assert.Equal(t, warmPrefixTarget, defaultWarmPrefixTarget)

	_ = os.Setenv("WARM_PREFIX_TARGET", "non-integer-string")
	warmPrefixTarget = getWarmPrefixTarget()
	assert.Equal(t, warmPrefixTarget, defaultWarmPrefixTarget)
}

func TestGetWarmIPTargetState(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()

	mockContext := &IPAMContext{
		awsClient:       m.awsutils,
		networkClient:   m.network,
		primaryIP:       make(map[string]string),
		terminating:     int32(0),
		numNetworkCards: 1,
	}
	mockContext.dataStoreAccess = testDatastore()

	_, _, warmIPTargetDefined := mockContext.datastoreTargetState(nil, defaultNetworkCard)
	assert.False(t, warmIPTargetDefined)

	mockContext.warmIPTarget = 5
	short, over, warmIPTargetDefined := mockContext.datastoreTargetState(nil, defaultNetworkCard)
	assert.True(t, warmIPTargetDefined)
	assert.Equal(t, 5, short)
	assert.Equal(t, 0, over)

	// add 2 addresses to datastore
	_ = mockContext.dataStoreAccess.GetDataStore(defaultNetworkCard).AddENI("eni-1", 1, true, false, false, networkutils.CalculateRouteTableId(1, 0), "")
	ipv4Addr := net.IPNet{IP: net.ParseIP("1.1.1.1"), Mask: net.IPv4Mask(255, 255, 255, 255)}
	_ = mockContext.dataStoreAccess.GetDataStore(defaultNetworkCard).AddIPv4CidrToStore("eni-1", ipv4Addr, false)
	ipv4Addr = net.IPNet{IP: net.ParseIP("1.1.1.2"), Mask: net.IPv4Mask(255, 255, 255, 255)}
	_ = mockContext.dataStoreAccess.GetDataStore(defaultNetworkCard).AddIPv4CidrToStore("eni-1", ipv4Addr, false)

	short, over, warmIPTargetDefined = mockContext.datastoreTargetState(nil, defaultNetworkCard)
	assert.True(t, warmIPTargetDefined)
	assert.Equal(t, 3, short)
	assert.Equal(t, 0, over)

	// add 3 more addresses to datastore
	ipv4Addr = net.IPNet{IP: net.ParseIP("1.1.1.3"), Mask: net.IPv4Mask(255, 255, 255, 255)}
	_ = mockContext.dataStoreAccess.GetDataStore(defaultNetworkCard).AddIPv4CidrToStore("eni-1", ipv4Addr, false)
	ipv4Addr = net.IPNet{IP: net.ParseIP("1.1.1.4"), Mask: net.IPv4Mask(255, 255, 255, 255)}
	_ = mockContext.dataStoreAccess.GetDataStore(defaultNetworkCard).AddIPv4CidrToStore("eni-1", ipv4Addr, false)
	ipv4Addr = net.IPNet{IP: net.ParseIP("1.1.1.5"), Mask: net.IPv4Mask(255, 255, 255, 255)}
	_ = mockContext.dataStoreAccess.GetDataStore(defaultNetworkCard).AddIPv4CidrToStore("eni-1", ipv4Addr, false)

	short, over, warmIPTargetDefined = mockContext.datastoreTargetState(nil, defaultNetworkCard)
	assert.True(t, warmIPTargetDefined)
	assert.Equal(t, 0, short)
	assert.Equal(t, 0, over)
}

func TestGetWarmIPTargetStateWithPDenabled(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()

	mockContext := &IPAMContext{
		awsClient:              m.awsutils,
		networkClient:          m.network,
		primaryIP:              make(map[string]string),
		terminating:            int32(0),
		enablePrefixDelegation: true,
		numNetworkCards:        1,
	}

	mockContext.dataStoreAccess = testDatastorewithPrefix()

	_, _, warmIPTargetDefined := mockContext.datastoreTargetState(nil, defaultNetworkCard)
	assert.False(t, warmIPTargetDefined)

	mockContext.warmIPTarget = 5
	short, over, warmIPTargetDefined := mockContext.datastoreTargetState(nil, defaultNetworkCard)
	assert.True(t, warmIPTargetDefined)
	assert.Equal(t, 1, short)
	assert.Equal(t, 0, over)

	// add 2 addresses to datastore
	_ = mockContext.dataStoreAccess.GetDataStore(defaultNetworkCard).AddENI("eni-1", 1, true, false, false, networkutils.CalculateRouteTableId(1, 0), "")
	_, ipnet, _ := net.ParseCIDR("10.1.1.0/28")
	_ = mockContext.dataStoreAccess.GetDataStore(defaultNetworkCard).AddIPv4CidrToStore("eni-1", *ipnet, true)
	_ = mockContext.dataStoreAccess.GetDataStore(defaultNetworkCard).AddENI("eni-2", 2, true, false, false, networkutils.CalculateRouteTableId(2, 0), "")
	_, ipnet, _ = net.ParseCIDR("20.1.1.0/28")
	_ = mockContext.dataStoreAccess.GetDataStore(defaultNetworkCard).AddIPv4CidrToStore("eni-1", *ipnet, true)

	short, over, warmIPTargetDefined = mockContext.datastoreTargetState(nil, defaultNetworkCard)
	assert.True(t, warmIPTargetDefined)
	assert.Equal(t, 0, short)
	assert.Equal(t, 1, over)

	// Del 1 address
	_, ipnet, _ = net.ParseCIDR("20.1.1.0/28")
	_ = mockContext.dataStoreAccess.GetDataStore(defaultNetworkCard).DelIPv4CidrFromStore("eni-1", *ipnet, true)

	short, over, warmIPTargetDefined = mockContext.datastoreTargetState(nil, defaultNetworkCard)
	assert.True(t, warmIPTargetDefined)
	assert.Equal(t, 0, short)
	assert.Equal(t, 0, over)
}

func TestIPAMContext_nodeIPPoolTooLow(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()

	type fields struct {
		maxIPsPerENI    int
		maxEni          int
		warmENITarget   int
		warmIPTarget    int
		datastoreAccess *datastore.DataStoreAccess
		maxPods         int
	}

	tests := []struct {
		name   string
		fields fields
		want   bool
	}{
		{"Test new ds, all defaults", fields{14, 4, 1, 0, testDatastore(), 500}, true},
		{"Test new ds, 0 ENIs", fields{14, 4, 0, 0, testDatastore(), 500}, true},
		{"Test new ds, 3 warm IPs", fields{14, 4, 0, 3, testDatastore(), 500}, true},
		{"Test 3 unused IPs, 1 warm", fields{3, 4, 1, 1, datastoreWith3FreeIPs(), 500}, false},
		{"Test 1 used, 1 warm ENI", fields{3, 4, 1, 0, datastoreWith1Pod1(), 500}, true},
		{"Test 1 used, 0 warm ENI", fields{3, 4, 0, 0, datastoreWith1Pod1(), 500}, false},
		{"Test 3 used, 1 warm ENI", fields{3, 4, 1, 0, datastoreWith3Pods(), 500}, true},
		{"Test 3 used, 0 warm ENI", fields{3, 4, 0, 0, datastoreWith3Pods(), 500}, true},
		{"Test max pods exceeded", fields{3, 4, 0, 5, datastoreWith3Pods(), 3}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := &IPAMContext{
				awsClient:              m.awsutils,
				dataStoreAccess:        tt.fields.datastoreAccess,
				useCustomNetworking:    false,
				networkClient:          m.network,
				maxIPsPerENI:           tt.fields.maxIPsPerENI,
				maxENI:                 tt.fields.maxEni,
				warmENITarget:          tt.fields.warmENITarget,
				warmIPTarget:           tt.fields.warmIPTarget,
				enablePrefixDelegation: false,
				maxPods:                tt.fields.maxPods,
				numNetworkCards:        1,
			}
			if decisions := c.isDatastorePoolTooLow(); decisions != nil {
				if decisions[defaultNetworkCard].IsLow != tt.want {
					t.Errorf("nodeIPPoolTooLow() = %v, want %v", decisions[defaultNetworkCard].IsLow, tt.want)
				}
			}
		})
	}
}

func TestIPAMContext_nodePrefixPoolTooLow(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()

	type fields struct {
		maxIPsPerENI      int
		maxEni            int
		maxPrefixesPerENI int
		warmPrefixTarget  int
		datastoreAccess   *datastore.DataStoreAccess
		maxPods           int
	}

	tests := []struct {
		name   string
		fields fields
		want   bool
	}{
		{"Test new ds, all defaults", fields{256, 4, 16, 1, testDatastore(), 500}, true},
		{"Test new ds, 0 ENIs", fields{256, 4, 16, 0, testDatastore(), 500}, true},
		{"Test 3 unused IPs, 1 warm", fields{256, 4, 16, 1, datastoreWithFreeIPsFromPrefix(), 500}, false},
		{"Test 1 used, 1 warm Prefix", fields{256, 4, 16, 1, datastoreWith1Pod1FromPrefix(), 500}, true},
		{"Test 1 used, 0 warm Prefix", fields{256, 4, 16, 0, datastoreWith1Pod1FromPrefix(), 500}, false},
		{"Test 3 used, 1 warm Prefix", fields{256, 4, 16, 1, datastoreWith3PodsFromPrefix(), 500}, true},
		{"Test 3 used, 0 warm Prefix", fields{256, 4, 16, 0, datastoreWith3PodsFromPrefix(), 500}, false},
		{"Test max pods exceeded", fields{256, 4, 16, 1, datastoreWith3PodsFromPrefix(), 4}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := &IPAMContext{
				awsClient:              m.awsutils,
				dataStoreAccess:        tt.fields.datastoreAccess,
				useCustomNetworking:    false,
				networkClient:          m.network,
				maxPrefixesPerENI:      tt.fields.maxPrefixesPerENI,
				maxIPsPerENI:           tt.fields.maxIPsPerENI,
				maxENI:                 tt.fields.maxEni,
				warmPrefixTarget:       tt.fields.warmPrefixTarget,
				enablePrefixDelegation: true,
				maxPods:                tt.fields.maxPods,
				numNetworkCards:        1,
			}
			if decisions := c.isDatastorePoolTooLow(); decisions != nil {
				if decisions[defaultNetworkCard].IsLow != tt.want {
					t.Errorf("nodeIPPoolTooLow() = %v, want %v", decisions[defaultNetworkCard].IsLow, tt.want)
				}
			}
		})
	}
}

func testDatastore() *datastore.DataStoreAccess {
	return &datastore.DataStoreAccess{
		DataStores: []*datastore.DataStore{datastore.NewDataStore(log, datastore.NewTestCheckpoint(datastore.CheckpointData{Version: datastore.CheckpointFormatVersion}), false, defaultNetworkCard)},
	}
}

func testDatastorewithPrefix() *datastore.DataStoreAccess {
	return &datastore.DataStoreAccess{
		DataStores: []*datastore.DataStore{datastore.NewDataStore(log, datastore.NewTestCheckpoint(datastore.CheckpointData{Version: datastore.CheckpointFormatVersion}), true, defaultNetworkCard)},
	}
}

func datastoreWith3FreeIPs() *datastore.DataStoreAccess {
	datastoreWith3FreeIPs := testDatastore()
	_ = datastoreWith3FreeIPs.GetDataStore(defaultNetworkCard).AddENI(primaryENIid, 0, true, false, false, networkutils.CalculateRouteTableId(0, 0), "")
	ipv4Addr := net.IPNet{IP: net.ParseIP(ipaddr01), Mask: net.IPv4Mask(255, 255, 255, 255)}
	_ = datastoreWith3FreeIPs.GetDataStore(defaultNetworkCard).AddIPv4CidrToStore(primaryENIid, ipv4Addr, false)
	ipv4Addr = net.IPNet{IP: net.ParseIP(ipaddr02), Mask: net.IPv4Mask(255, 255, 255, 255)}
	_ = datastoreWith3FreeIPs.GetDataStore(defaultNetworkCard).AddIPv4CidrToStore(primaryENIid, ipv4Addr, false)
	ipv4Addr = net.IPNet{IP: net.ParseIP(ipaddr03), Mask: net.IPv4Mask(255, 255, 255, 255)}
	_ = datastoreWith3FreeIPs.GetDataStore(defaultNetworkCard).AddIPv4CidrToStore(primaryENIid, ipv4Addr, false)
	return datastoreWith3FreeIPs
}

func datastoreWith1Pod1() *datastore.DataStoreAccess {
	datastoreWith1Pod1 := datastoreWith3FreeIPs()

	_, _, _, _ = datastoreWith1Pod1.GetDataStore(defaultNetworkCard).AssignPodIPv4Address(datastore.IPAMKey{
		NetworkName: "net0",
		ContainerID: "sandbox-1",
		IfName:      "eth0",
	}, datastore.IPAMMetadata{
		K8SPodNamespace: "default",
		K8SPodName:      "sample-pod",
	})
	return datastoreWith1Pod1
}

func datastoreWith3Pods() *datastore.DataStoreAccess {
	datastoreWith3Pods := datastoreWith3FreeIPs()

	for i := 0; i < 3; i++ {
		key := datastore.IPAMKey{
			NetworkName: "net0",
			ContainerID: fmt.Sprintf("sandbox-%d", i),
			IfName:      "eth0",
		}
		_, _, _, _ = datastoreWith3Pods.GetDataStore(defaultNetworkCard).AssignPodIPv4Address(key, datastore.IPAMMetadata{
			K8SPodNamespace: "default",
			K8SPodName:      fmt.Sprintf("sample-pod-%d", i),
		})
	}
	return datastoreWith3Pods
}

func datastoreWithFreeIPsFromPrefix() *datastore.DataStoreAccess {
	datastoreWithFreeIPs := testDatastorewithPrefix()
	_ = datastoreWithFreeIPs.GetDataStore(defaultNetworkCard).AddENI(primaryENIid, 0, true, false, false, networkutils.CalculateRouteTableId(0, 0), "")
	_, ipnet, _ := net.ParseCIDR(prefix01)
	_ = datastoreWithFreeIPs.GetDataStore(defaultNetworkCard).AddIPv4CidrToStore(primaryENIid, *ipnet, true)
	return datastoreWithFreeIPs
}

func datastoreWith1Pod1FromPrefix() *datastore.DataStoreAccess {
	datastoreWith1Pod1 := datastoreWithFreeIPsFromPrefix()

	_, _, _, _ = datastoreWith1Pod1.GetDataStore(defaultNetworkCard).AssignPodIPv4Address(datastore.IPAMKey{
		NetworkName: "net0",
		ContainerID: "sandbox-1",
		IfName:      "eth0",
	}, datastore.IPAMMetadata{
		K8SPodNamespace: "default",
		K8SPodName:      "sample-pod",
	})
	return datastoreWith1Pod1
}

func datastoreWith3PodsFromPrefix() *datastore.DataStoreAccess {
	datastoreWith3Pods := datastoreWithFreeIPsFromPrefix()

	for i := 0; i < 3; i++ {
		key := datastore.IPAMKey{
			NetworkName: "net0",
			ContainerID: fmt.Sprintf("sandbox-%d", i),
			IfName:      "eth0",
		}
		_, _, _, _ = datastoreWith3Pods.GetDataStore(defaultNetworkCard).AssignPodIPv4Address(key,
			datastore.IPAMMetadata{
				K8SPodNamespace: "default",
				K8SPodName:      fmt.Sprintf("sample-pod-%d", i),
			})
	}
	return datastoreWith3Pods
}

func TestIPAMContext_filterUnmanagedENIs(t *testing.T) {
	eni1, eni2, eni3 := getDummyENIMetadata()
	allENIs := []awsutils.ENIMetadata{eni1, eni2, eni3}
	primaryENIonly := []awsutils.ENIMetadata{eni1}
	filteredENIonly := []awsutils.ENIMetadata{eni1, eni3}
	Test1TagMap := map[string]awsutils.TagMap{eni1.ENIID: {"hi": "tag", eniNoManageTagKey: "true"}}
	Test2TagMap := map[string]awsutils.TagMap{
		eni2.ENIID: {"hi": "tag", eniNoManageTagKey: "true"},
		eni3.ENIID: {"hi": "tag", eniNoManageTagKey: "true"},
	}
	Test3TagMap := map[string]awsutils.TagMap{
		eni2.ENIID: {"hi": "tag", eniNoManageTagKey: "true"},
		eni3.ENIID: {"hi": "tag", eniNoManageTagKey: "false"},
	}
	Test4TagMap := map[string]awsutils.TagMap{
		eni2.ENIID: {"hi": "tag", eniNoManageTagKey: "true"},
		eni3.ENIID: {"hi": "tag", eniNodeTagKey: instanceID},
	}
	Test5TagMap := map[string]awsutils.TagMap{
		eni2.ENIID: {"hi": "tag", eniNodeTagKey: "i-abcdabcdabcd"},
		eni3.ENIID: {"hi": "tag", eniNodeTagKey: instanceID},
	}

	tests := []struct {
		name                       string
		tagMap                     map[string]awsutils.TagMap
		enis                       []awsutils.ENIMetadata
		want                       []awsutils.ENIMetadata
		unmanagedenis              []string
		expectedGetPrimaryENICalls int
		expectedGetInstanceIDCalls int
	}{
		{"No tags at all", nil, allENIs, allENIs, nil, 0, 0},
		{"Primary ENI unmanaged", Test1TagMap, allENIs, allENIs, nil, 1, 0},
		{"Secondary/Tertiary ENI unmanaged", Test2TagMap, allENIs, primaryENIonly, []string{eni2.ENIID, eni3.ENIID}, 2, 0},
		{"Secondary ENI unmanaged", Test3TagMap, allENIs, filteredENIonly, []string{eni2.ENIID}, 1, 0},
		{"Secondary ENI unmanaged and Tertiary ENI CNI created", Test4TagMap, allENIs, filteredENIonly, []string{eni2.ENIID}, 1, 1},
		{"Secondary ENI not CNI created and Tertiary ENI CNI created", Test5TagMap, allENIs, filteredENIonly, nil, 0, 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			defer ctrl.Finish()

			mockAWSUtils := mock_awsutils.NewMockAPIs(ctrl)
			mockAWSUtils.EXPECT().IsHyperPod().Return(false).AnyTimes()

			c := &IPAMContext{
				awsClient:                mockAWSUtils,
				enableManageUntaggedMode: true,
				unmanagedENI:             make([]int, 1),
				numNetworkCards:          1,
			}

			mockAWSUtils.EXPECT().SetUnmanagedENIs(gomock.Any()).
				Do(func(args []string) {
					sort.Strings(tt.unmanagedenis)
					sort.Strings(args)
					assert.Equal(t, tt.unmanagedenis, args)
				}).AnyTimes()

			mockAWSUtils.EXPECT().GetPrimaryENI().Times(tt.expectedGetPrimaryENICalls).Return(eni1.ENIID)
			mockAWSUtils.EXPECT().GetInstanceID().Times(tt.expectedGetInstanceIDCalls).Return(instanceID)

			c.setUnmanagedENIs(tt.tagMap)

			mockAWSUtils.EXPECT().IsUnmanagedENI(gomock.Any()).DoAndReturn(
				func(eni string) (unmanaged bool) {
					if eni != eni1.ENIID {
						tags := tt.tagMap[eni]
						if _, ok := tags[eniNoManageTagKey]; ok {
							if tags[eniNoManageTagKey] == "true" {
								return true
							}
						} else if _, ok := tags[eniNodeTagKey]; ok && tags[eniNodeTagKey] != instanceID {
							return true
						}
					}
					return false
				}).AnyTimes()

			mockAWSUtils.EXPECT().IsUnmanagedNIC(gomock.Any()).DoAndReturn(
				func(networkCard int) (unmanaged bool) {
					return false
				}).AnyTimes()

			mockAWSUtils.EXPECT().IsEfaOnlyENI(gomock.Any(), gomock.Any()).DoAndReturn(
				func(networkCard int, eni string) (efaOnly bool) {
					return false
				}).AnyTimes()

			if got := c.filterUnmanagedENIs(tt.enis); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("filterUnmanagedENIs() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestIPAMContext_filterUnmanagedENIs_disableManageUntaggedMode(t *testing.T) {
	eni1, eni2, eni3 := getDummyENIMetadata()
	allENIs := []awsutils.ENIMetadata{eni1, eni2, eni3}
	primaryENIonly := []awsutils.ENIMetadata{eni1}
	filteredENIonly := []awsutils.ENIMetadata{eni1, eni3}
	Test1TagMap := map[string]awsutils.TagMap{eni1.ENIID: {"hi": "tag", eniNoManageTagKey: "true"}}
	Test2TagMap := map[string]awsutils.TagMap{
		eni2.ENIID: {"hi": "tag", eniNoManageTagKey: "true"},
		eni3.ENIID: {"hi": "tag", eniNoManageTagKey: "true"},
	}
	Test3TagMap := map[string]awsutils.TagMap{
		eni2.ENIID: {"hi": "tag", eniNoManageTagKey: "true"},
		eni3.ENIID: {"hi": "tag", eniNoManageTagKey: "false"},
	}
	Test4TagMap := map[string]awsutils.TagMap{
		eni2.ENIID: {"hi": "tag", eniNoManageTagKey: "true"},
		eni3.ENIID: {"hi": "tag", eniNodeTagKey: instanceID},
	}
	Test5TagMap := map[string]awsutils.TagMap{
		eni2.ENIID: {"hi": "tag", eniNodeTagKey: "i-abcdabcdabcd"},
		eni3.ENIID: {"hi": "tag", eniNodeTagKey: instanceID},
	}

	tests := []struct {
		name                       string
		tagMap                     map[string]awsutils.TagMap
		enis                       []awsutils.ENIMetadata
		want                       []awsutils.ENIMetadata
		unmanagedenis              []string
		expectedGetPrimaryENICalls int
		expectedGetInstanceIDCalls int
	}{
		{"No tags at all", nil, allENIs, allENIs, []string{eni2.ENIID, eni3.ENIID}, 0, 0},
		{"Primary ENI unmanaged", Test1TagMap, allENIs, allENIs, nil, 1, 0},
		{"Secondary/Tertiary ENI unmanaged", Test2TagMap, allENIs, primaryENIonly, []string{eni2.ENIID, eni3.ENIID}, 2, 0},
		{"Secondary ENI unmanaged", Test3TagMap, allENIs, filteredENIonly, []string{eni2.ENIID}, 1, 0},
		{"Secondary ENI unmanaged and Tertiary ENI CNI created", Test4TagMap, allENIs, filteredENIonly, []string{eni2.ENIID}, 1, 1},
		{"Secondary ENI not CNI created and Tertiary ENI CNI created", Test5TagMap, allENIs, filteredENIonly, []string{eni2.ENIID}, 1, 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)

			defer ctrl.Finish()

			mockAWSUtils := mock_awsutils.NewMockAPIs(ctrl)
			mockAWSUtils.EXPECT().IsHyperPod().Return(false).AnyTimes()

			c := &IPAMContext{
				awsClient:                mockAWSUtils,
				enableManageUntaggedMode: false,
				unmanagedENI:             make([]int, 1),
				numNetworkCards:          1,
			}

			mockAWSUtils.EXPECT().GetPrimaryENI().Times(tt.expectedGetPrimaryENICalls).Return(eni1.ENIID)
			mockAWSUtils.EXPECT().GetInstanceID().Times(tt.expectedGetInstanceIDCalls).Return(instanceID)

			mockAWSUtils.
				EXPECT().
				SetUnmanagedENIs(gomock.Any()).
				Do(func(args []string) {
					sort.Strings(tt.unmanagedenis)
					sort.Strings(args)
					assert.Equal(t, tt.unmanagedenis, args)
				}).AnyTimes()

			c.setUnmanagedENIs(tt.tagMap)

			mockAWSUtils.EXPECT().IsUnmanagedENI(gomock.Any()).DoAndReturn(
				func(eni string) (unmanaged bool) {
					if eni != eni1.ENIID {
						tags := tt.tagMap[eni]
						if _, ok := tags[eniNoManageTagKey]; ok {
							if tags[eniNoManageTagKey] == "true" {
								return true
							}
						} else if _, ok := tags[eniNodeTagKey]; ok && tags[eniNodeTagKey] != instanceID {
							return true
						}
					}
					return false
				}).AnyTimes()

			mockAWSUtils.EXPECT().IsUnmanagedNIC(gomock.Any()).DoAndReturn(
				func(networkCard int) (unmanaged bool) {
					return false
				}).AnyTimes()

			mockAWSUtils.EXPECT().IsEfaOnlyENI(gomock.Any(), gomock.Any()).DoAndReturn(
				func(networkCard int, eni string) (efaOnly bool) {
					return false
				}).AnyTimes()

			if got := c.filterUnmanagedENIs(tt.enis); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("filterUnmanagedENIs() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestFilterUnmanagedENIs_NoAccumulationAcrossCalls(t *testing.T) {
	eni1, eni2, eni3 := getDummyENIMetadata()
	allENIs := []awsutils.ENIMetadata{eni1, eni2, eni3}

	// eni2 and eni3 are unmanaged
	tagMap := map[string]awsutils.TagMap{
		eni2.ENIID: {eniNoManageTagKey: "true"},
		eni3.ENIID: {eniNoManageTagKey: "true"},
	}

	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockAWSUtils := mock_awsutils.NewMockAPIs(ctrl)
	mockAWSUtils.EXPECT().IsHyperPod().Return(false).AnyTimes()

	c := &IPAMContext{
		awsClient:                mockAWSUtils,
		enableManageUntaggedMode: true,
		unmanagedENI:             make([]int, 1),
		numNetworkCards:          1,
	}

	mockAWSUtils.EXPECT().SetUnmanagedENIs(gomock.Any()).AnyTimes()
	mockAWSUtils.EXPECT().GetPrimaryENI().AnyTimes().Return(eni1.ENIID)
	mockAWSUtils.EXPECT().GetInstanceID().AnyTimes().Return(instanceID)

	c.setUnmanagedENIs(tagMap)

	mockAWSUtils.EXPECT().IsUnmanagedENI(gomock.Any()).DoAndReturn(
		func(eni string) bool {
			tags := tagMap[eni]
			return tags[eniNoManageTagKey] == "true"
		}).AnyTimes()
	mockAWSUtils.EXPECT().IsUnmanagedNIC(gomock.Any()).Return(false).AnyTimes()
	mockAWSUtils.EXPECT().IsEfaOnlyENI(gomock.Any(), gomock.Any()).Return(false).AnyTimes()

	// Call filterUnmanagedENIs twice with the same input
	got1 := c.filterUnmanagedENIs(allENIs)
	countAfterFirst := c.unmanagedENI[0]

	got2 := c.filterUnmanagedENIs(allENIs)
	countAfterSecond := c.unmanagedENI[0]

	// Both calls should return only the primary ENI
	assert.Equal(t, []awsutils.ENIMetadata{eni1}, got1)
	assert.Equal(t, []awsutils.ENIMetadata{eni1}, got2)

	// The unmanaged count must NOT accumulate — it should be the same after both calls
	assert.Equal(t, 2, countAfterFirst, "expected 2 unmanaged ENIs after first call")
	assert.Equal(t, countAfterFirst, countAfterSecond, "unmanagedENI count should not accumulate across calls")
}

func TestDisablingENIProvisioning(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()

	_ = os.Setenv(envDisableENIProvisioning, "true")
	disabled := disableENIProvisioning()
	assert.True(t, disabled)

	_ = os.Unsetenv(envDisableENIProvisioning)
	disabled = disableENIProvisioning()
	assert.False(t, disabled)
}

func TestEnableImdsOnlyMode(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()

	_ = os.Setenv(utils.EnvEnableImdsOnlyMode, "true")
	disabled := enableImdsOnlyMode()
	assert.True(t, disabled)

	_ = os.Unsetenv(utils.EnvEnableImdsOnlyMode)
	disabled = enableImdsOnlyMode()
	assert.False(t, disabled)
}

func TestPodENIConfigFlag(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()

	_ = os.Setenv(envEnablePodENI, "true")
	disabled := EnablePodENI()
	assert.True(t, disabled)

	_ = os.Unsetenv(envEnablePodENI)
	disabled = EnablePodENI()
	assert.False(t, disabled)
}

func TestNodeIPPoolReconcileBadIMDSData(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()
	ctx := context.Background()

	mockContext := &IPAMContext{
		awsClient:       m.awsutils,
		networkClient:   m.network,
		primaryIP:       make(map[string]string),
		terminating:     int32(0),
		numNetworkCards: 1,
	}

	mockContext.dataStoreAccess = testDatastore()

	primaryENIMetadata := getPrimaryENIMetadata()
	testAddr1 := *primaryENIMetadata.IPv4Addresses[0].PrivateIpAddress
	// Add ENI and IPs to datastore
	eniID := primaryENIMetadata.ENIID
	_ = mockContext.dataStoreAccess.GetDataStore(defaultNetworkCard).AddENI(eniID, primaryENIMetadata.DeviceNumber, true, false, false, networkutils.CalculateRouteTableId(primaryENIMetadata.DeviceNumber, 0), "")
	mockContext.primaryIP[eniID] = testAddr1
	mockContext.addENIsecondaryIPsToDataStore(primaryENIMetadata.IPv4Addresses, eniID, defaultNetworkCard)
	curENIs := mockContext.dataStoreAccess.GetDataStore(defaultNetworkCard).GetENIInfos()
	assert.Equal(t, 1, len(curENIs.ENIs))
	assert.Equal(t, 2, curENIs.TotalIPs)
	eniMetadataList := []awsutils.ENIMetadata{primaryENIMetadata}
	m.awsutils.EXPECT().GetAttachedENIs().Return(eniMetadataList, nil)
	m.awsutils.EXPECT().IsUnmanagedENI(eniID).Return(false).AnyTimes()
	m.awsutils.EXPECT().IsUnmanagedNIC(primaryENIMetadata.NetworkCard).Return(false).AnyTimes()
	m.awsutils.EXPECT().IsEfaOnlyENI(primaryENIMetadata.NetworkCard, eniID).Return(false).AnyTimes()

	// First reconcile, IMDS returns correct IPs so no change needed
	mockContext.nodeIPPoolReconcile(ctx, 0)

	// IMDS returns no secondary IPs, the EC2 call fails
	primary := true
	m.awsutils.EXPECT().GetAttachedENIs().Return([]awsutils.ENIMetadata{
		{
			ENIID:          primaryENIid,
			MAC:            primaryMAC,
			DeviceNumber:   primaryDevice,
			SubnetIPv4CIDR: primarySubnet,
			IPv4Addresses: []ec2types.NetworkInterfacePrivateIpAddress{
				{
					PrivateIpAddress: &testAddr1, Primary: &primary,
				},
			},
		},
	}, nil)

	// eniIPPoolReconcile() calls EC2 to get the actual count, but that call fails
	m.awsutils.EXPECT().GetIPv4sFromEC2(gomock.Any(), primaryENIid).Return(nil, errors.New("ec2 API call failed"))
	mockContext.nodeIPPoolReconcile(ctx, 0)
	curENIs = mockContext.dataStoreAccess.GetDataStore(defaultNetworkCard).GetENIInfos()
	assert.Equal(t, 1, len(curENIs.ENIs))
	assert.Equal(t, 2, curENIs.TotalIPs)

	// IMDS returns no secondary IPs
	m.awsutils.EXPECT().GetAttachedENIs().Return([]awsutils.ENIMetadata{
		{
			ENIID:          primaryENIid,
			MAC:            primaryMAC,
			DeviceNumber:   primaryDevice,
			SubnetIPv4CIDR: primarySubnet,
			IPv4Addresses: []ec2types.NetworkInterfacePrivateIpAddress{
				{
					PrivateIpAddress: &testAddr1, Primary: &primary,
				},
			},
		},
	}, nil)

	// eniIPPoolReconcile() calls EC2 to get the actual count that should still be 2
	m.awsutils.EXPECT().GetIPv4sFromEC2(gomock.Any(), primaryENIid).Return(primaryENIMetadata.IPv4Addresses, nil)
	mockContext.nodeIPPoolReconcile(ctx, 0)
	curENIs = mockContext.dataStoreAccess.GetDataStore(defaultNetworkCard).GetENIInfos()
	assert.Equal(t, 1, len(curENIs.ENIs))
	assert.Equal(t, 2, curENIs.TotalIPs)

	// If no ENI is found, we abort the reconcile
	m.awsutils.EXPECT().GetAttachedENIs().Return(nil, nil)
	mockContext.nodeIPPoolReconcile(ctx, 0)
	curENIs = mockContext.dataStoreAccess.GetDataStore(defaultNetworkCard).GetENIInfos()
	assert.Equal(t, 1, len(curENIs.ENIs))
	assert.Equal(t, 2, curENIs.TotalIPs)
}

func TestNodePrefixPoolReconcileBadIMDSData(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()
	ctx := context.Background()

	mockContext := &IPAMContext{
		awsClient:              m.awsutils,
		networkClient:          m.network,
		primaryIP:              make(map[string]string),
		terminating:            int32(0),
		enablePrefixDelegation: true,
		numNetworkCards:        1,
	}

	mockContext.dataStoreAccess = testDatastorewithPrefix()

	primaryENIMetadata := getPrimaryENIMetadataPDenabled()
	testAddr1 := *primaryENIMetadata.IPv4Addresses[0].PrivateIpAddress
	// Add ENI and IPs to datastore
	eniID := primaryENIMetadata.ENIID
	_ = mockContext.dataStoreAccess.GetDataStore(defaultNetworkCard).AddENI(eniID, primaryENIMetadata.DeviceNumber, true, false, false, networkutils.CalculateRouteTableId(primaryENIMetadata.DeviceNumber, 0), "")
	mockContext.primaryIP[eniID] = testAddr1
	mockContext.addENIv4prefixesToDataStore(primaryENIMetadata.IPv4Prefixes, eniID, defaultNetworkCard)
	curENIs := mockContext.dataStoreAccess.GetDataStore(defaultNetworkCard).GetENIInfos()
	assert.Equal(t, 1, len(curENIs.ENIs))
	assert.Equal(t, 16, curENIs.TotalIPs)
	eniMetadataList := []awsutils.ENIMetadata{primaryENIMetadata}
	m.awsutils.EXPECT().GetAttachedENIs().Return(eniMetadataList, nil)
	m.awsutils.EXPECT().IsUnmanagedENI(eniID).Return(false).AnyTimes()
	m.awsutils.EXPECT().IsUnmanagedNIC(primaryENIMetadata.NetworkCard).Return(false).AnyTimes()
	m.awsutils.EXPECT().IsEfaOnlyENI(primaryENIMetadata.NetworkCard, eniID).Return(false).AnyTimes()

	// First reconcile, IMDS returns correct IPs so no change needed
	mockContext.nodeIPPoolReconcile(ctx, 0)

	// IMDS returns no prefixes, the EC2 call fails
	primary := true
	m.awsutils.EXPECT().GetAttachedENIs().Return([]awsutils.ENIMetadata{
		{
			ENIID:          primaryENIid,
			MAC:            primaryMAC,
			DeviceNumber:   primaryDevice,
			SubnetIPv4CIDR: primarySubnet,
			IPv4Addresses: []ec2types.NetworkInterfacePrivateIpAddress{
				{
					PrivateIpAddress: &testAddr1, Primary: &primary,
				},
			},
		},
	}, nil)

	// eniIPPoolReconcile() calls EC2 to get the actual count, but that call fails
	m.awsutils.EXPECT().GetIPv4PrefixesFromEC2(gomock.Any(), primaryENIid).Return(nil, errors.New("ec2 API call failed"))
	mockContext.nodeIPPoolReconcile(ctx, 0)
	curENIs = mockContext.dataStoreAccess.GetDataStore(defaultNetworkCard).GetENIInfos()
	assert.Equal(t, 1, len(curENIs.ENIs))
	assert.Equal(t, 16, curENIs.TotalIPs)

	// IMDS returns no prefixes
	m.awsutils.EXPECT().GetAttachedENIs().Return([]awsutils.ENIMetadata{
		{
			ENIID:          primaryENIid,
			MAC:            primaryMAC,
			DeviceNumber:   primaryDevice,
			SubnetIPv4CIDR: primarySubnet,
			IPv4Addresses: []ec2types.NetworkInterfacePrivateIpAddress{
				{
					PrivateIpAddress: &testAddr1, Primary: &primary,
				},
			},
		},
	}, nil)

	// eniIPPoolReconcile() calls EC2 to get the actual count that should still be 16
	m.awsutils.EXPECT().GetIPv4PrefixesFromEC2(gomock.Any(), primaryENIid).Return(primaryENIMetadata.IPv4Prefixes, nil)
	mockContext.nodeIPPoolReconcile(ctx, 0)
	curENIs = mockContext.dataStoreAccess.GetDataStore(defaultNetworkCard).GetENIInfos()
	assert.Equal(t, 1, len(curENIs.ENIs))
	assert.Equal(t, 16, curENIs.TotalIPs)

	// If no ENI is found, we abort the reconcile
	m.awsutils.EXPECT().GetAttachedENIs().Return(nil, nil)
	mockContext.nodeIPPoolReconcile(ctx, 0)
	curENIs = mockContext.dataStoreAccess.GetDataStore(defaultNetworkCard).GetENIInfos()
	assert.Equal(t, 1, len(curENIs.ENIs))
	assert.Equal(t, 16, curENIs.TotalIPs)
}

func getPrimaryENIMetadata() awsutils.ENIMetadata {
	primary := true
	notPrimary := false
	testAddr1 := ipaddr01
	testAddr2 := ipaddr02
	testAddr3 := ipaddr03

	eniMetadata := awsutils.ENIMetadata{
		ENIID:          primaryENIid,
		MAC:            primaryMAC,
		NetworkCard:    defaultNetworkCard,
		DeviceNumber:   primaryDevice,
		SubnetIPv4CIDR: primarySubnet,
		IPv4Addresses: []ec2types.NetworkInterfacePrivateIpAddress{
			{
				PrivateIpAddress: &testAddr1, Primary: &primary,
			},
			{
				PrivateIpAddress: &testAddr2, Primary: &notPrimary,
			},
			{
				PrivateIpAddress: &testAddr3, Primary: &notPrimary,
			},
		},
	}
	return eniMetadata
}

func getSecondaryENIMetadata() awsutils.ENIMetadata {
	primary := true
	notPrimary := false
	testAddr3 := ipaddr11
	testAddr4 := ipaddr12
	newENIMetadata := awsutils.ENIMetadata{
		ENIID:          secENIid,
		MAC:            secMAC,
		NetworkCard:    defaultNetworkCard,
		DeviceNumber:   secDevice,
		SubnetIPv4CIDR: secSubnet,
		IPv4Addresses: []ec2types.NetworkInterfacePrivateIpAddress{
			{
				PrivateIpAddress: &testAddr3, Primary: &primary,
			},
			{
				PrivateIpAddress: &testAddr4, Primary: &notPrimary,
			},
		},
	}
	return newENIMetadata
}

func getPrimaryENIMetadataPDenabled() awsutils.ENIMetadata {
	primary := true
	testAddr1 := ipaddr01
	testPrefix1 := prefix01

	eniMetadata := awsutils.ENIMetadata{
		ENIID:          primaryENIid,
		MAC:            primaryMAC,
		DeviceNumber:   primaryDevice,
		SubnetIPv4CIDR: primarySubnet,
		IPv4Addresses: []ec2types.NetworkInterfacePrivateIpAddress{
			{
				PrivateIpAddress: &testAddr1, Primary: &primary,
			},
		},
		IPv4Prefixes: []ec2types.Ipv4PrefixSpecification{
			{
				Ipv4Prefix: &testPrefix1,
			},
		},
	}
	return eniMetadata
}

func getSecondaryENIMetadataPDenabled() awsutils.ENIMetadata {
	primary := true
	testAddr3 := ipaddr11
	testPrefix2 := prefix02

	newENIMetadata := awsutils.ENIMetadata{
		ENIID:          secENIid,
		MAC:            secMAC,
		DeviceNumber:   secDevice,
		SubnetIPv4CIDR: secSubnet,
		IPv4Addresses: []ec2types.NetworkInterfacePrivateIpAddress{
			{
				PrivateIpAddress: &testAddr3, Primary: &primary,
			},
		},
		IPv4Prefixes: []ec2types.Ipv4PrefixSpecification{
			{
				Ipv4Prefix: &testPrefix2,
			},
		},
	}
	return newENIMetadata
}

func TestIPAMContext_setupENI(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()

	mockContext := &IPAMContext{
		awsClient:       m.awsutils,
		networkClient:   m.network,
		primaryIP:       make(map[string]string),
		terminating:     int32(0),
		maxENI:          4,
		numNetworkCards: 1,
	}
	// mockContext.primaryIP[]

	mockContext.dataStoreAccess = testDatastore()
	primary := true
	notPrimary := false
	testAddr1 := ipaddr01
	testAddr2 := ipaddr02
	primaryENIMetadata := awsutils.ENIMetadata{
		ENIID:          primaryENIid,
		MAC:            primaryMAC,
		DeviceNumber:   primaryDevice,
		SubnetIPv4CIDR: primarySubnet,
		IPv4Addresses: []ec2types.NetworkInterfacePrivateIpAddress{
			{
				PrivateIpAddress: &testAddr1, Primary: &primary,
			},
			{
				PrivateIpAddress: &testAddr2, Primary: &notPrimary,
			},
		},
	}
	m.awsutils.EXPECT().GetPrimaryENI().Return(primaryENIid)
	m.network.EXPECT().GetRouteTableNumberForENI(defaultNetworkCard, gomock.Any(), primaryDevice, mockContext.maxENI, false).Times(1)
	err := mockContext.setupENI(context.Background(), primaryENIMetadata.ENIID, primaryENIMetadata, false, false)
	assert.NoError(t, err)
	// Primary ENI added
	assert.Equal(t, 1, len(mockContext.primaryIP))

	newENIMetadata := getSecondaryENIMetadata()
	m.awsutils.EXPECT().GetPrimaryENI().Return(primaryENIid)
	m.network.EXPECT().GetRouteTableNumberForENI(defaultNetworkCard, gomock.Any(), secDevice, mockContext.maxENI, false).Times(1)
	m.network.EXPECT().SetupENINetwork(gomock.Any(), secMAC, defaultNetworkCard, secSubnet, maxENIPerNIC, false, gomock.Any(), gomock.Any()).Return(errors.New("not able to set route 0.0.0.0/0 via 10.10.10.1 table 2"))

	err = mockContext.setupENI(context.Background(), newENIMetadata.ENIID, newENIMetadata, false, false)
	assert.Error(t, err)
	assert.Equal(t, 1, len(mockContext.primaryIP))
}

func TestIPAMContext_setupENIwithPDenabled(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()

	mockContext := &IPAMContext{
		awsClient:       m.awsutils,
		networkClient:   m.network,
		primaryIP:       make(map[string]string),
		terminating:     int32(0),
		maxENI:          4,
		numNetworkCards: 1,
	}
	// mockContext.primaryIP[]

	mockContext.dataStoreAccess = testDatastorewithPrefix()
	primary := true
	notPrimary := false
	testAddr1 := ipaddr01
	testAddr2 := ipaddr02
	primaryENIMetadata := awsutils.ENIMetadata{
		ENIID:          primaryENIid,
		MAC:            primaryMAC,
		DeviceNumber:   primaryDevice,
		SubnetIPv4CIDR: primarySubnet,
		IPv4Addresses: []ec2types.NetworkInterfacePrivateIpAddress{
			{
				PrivateIpAddress: &testAddr1, Primary: &primary,
			},
			{
				PrivateIpAddress: &testAddr2, Primary: &notPrimary,
			},
		},
	}
	m.awsutils.EXPECT().GetPrimaryENI().Return(primaryENIid)
	m.network.EXPECT().GetRouteTableNumberForENI(defaultNetworkCard, gomock.Any(), primaryDevice, mockContext.maxENI, false).Times(1)
	err := mockContext.setupENI(context.Background(), primaryENIMetadata.ENIID, primaryENIMetadata, false, false)
	assert.NoError(t, err)
	// Primary ENI added
	assert.Equal(t, 1, len(mockContext.primaryIP))

	newENIMetadata := getSecondaryENIMetadata()
	m.awsutils.EXPECT().GetPrimaryENI().Return(primaryENIid)
	m.network.EXPECT().GetRouteTableNumberForENI(defaultNetworkCard, gomock.Any(), secDevice, mockContext.maxENI, false).Times(1)
	m.network.EXPECT().SetupENINetwork(gomock.Any(), secMAC, defaultNetworkCard, secSubnet, maxENIPerNIC, false, gomock.Any(), gomock.Any()).Return(errors.New("not able to set route 0.0.0.0/0 via 10.10.10.1 table 2"))

	err = mockContext.setupENI(context.Background(), newENIMetadata.ENIID, newENIMetadata, false, false)
	assert.Error(t, err)
	assert.Equal(t, 1, len(mockContext.primaryIP))
}

// TestIPAMContext_setupENISubnetExclusionThrottled verifies that when the subnet-exclusion
// check errors, setupENI still wires up the ENI via SetupENINetwork instead of returning
// early and leaving a half-configured ENI in the datastore.
func TestIPAMContext_setupENISubnetExclusionThrottled(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()

	mockContext := &IPAMContext{
		awsClient:          m.awsutils,
		networkClient:      m.network,
		primaryIP:          make(map[string]string),
		terminating:        int32(0),
		maxENI:             4,
		numNetworkCards:    1,
		useSubnetDiscovery: true,
	}

	mockContext.dataStoreAccess = testDatastore()

	newENIMetadata := getSecondaryENIMetadata()
	newENIMetadata.SubnetID = "subnet-throttled"

	m.awsutils.EXPECT().GetPrimaryENI().Return(primaryENIid).AnyTimes()
	m.network.EXPECT().GetRouteTableNumberForENI(defaultNetworkCard, gomock.Any(), secDevice, mockContext.maxENI, false).Return(0, false, nil).Times(1)
	m.awsutils.EXPECT().IsSubnetExcluded(gomock.Any(), "subnet-throttled").Return(false, errors.New("RequestLimitExceeded: Request limit exceeded")).Times(1)
	// SetupENINetwork must still be called even though the exclusion check errored.
	m.network.EXPECT().SetupENINetwork(gomock.Any(), secMAC, defaultNetworkCard, secSubnet, maxENIPerNIC, false, gomock.Any(), gomock.Any()).Return(nil).Times(1)

	err := mockContext.setupENI(context.Background(), newENIMetadata.ENIID, newENIMetadata, false, false)
	assert.NoError(t, err)
	assert.Equal(t, 1, len(mockContext.primaryIP))
	assert.False(t, mockContext.dataStoreAccess.GetDataStore(defaultNetworkCard).IsENIExcludedForPodIPs(newENIMetadata.ENIID))
}

func TestIPAMContext_enableSecurityGroupsForPods(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()
	ctx := context.Background()

	mockContext := &IPAMContext{
		k8sClient:  m.k8sClient,
		enableIPv4: true,
		enableIPv6: false,
		dataStoreAccess: &datastore.DataStoreAccess{
			DataStores: []*datastore.DataStore{datastore.NewDataStore(log, datastore.NewTestCheckpoint(datastore.CheckpointData{Version: datastore.CheckpointFormatVersion}), false, defaultNetworkCard)},
		},
		awsClient:       m.awsutils,
		networkClient:   m.network,
		primaryIP:       make(map[string]string),
		terminating:     int32(0),
		maxENI:          1,
		myNodeName:      myNodeName,
		unmanagedENI:    []int{0},
		numNetworkCards: 1,
	}

	fakeNode := v1.Node{
		TypeMeta:   metav1.TypeMeta{Kind: "Node"},
		ObjectMeta: metav1.ObjectMeta{Name: myNodeName},
		Spec:       v1.NodeSpec{},
		Status:     v1.NodeStatus{},
	}
	m.k8sClient.Create(ctx, &fakeNode)

	fakeCNINode := rcscheme.CNINode{
		ObjectMeta: metav1.ObjectMeta{Name: fakeNode.Name},
	}

	err := m.k8sClient.Create(ctx, &fakeCNINode)
	assert.NoError(t, err)

	_ = mockContext.dataStoreAccess.GetDataStore(defaultNetworkCard).AddENI("eni-1", 1, true, false, false, networkutils.CalculateRouteTableId(1, 0), "")
	// If ENABLE_POD_ENI is not set, nothing happens
	mockContext.tryEnableSecurityGroupsForPods(ctx)

	mockContext.enablePodENI = true
	mockContext.tryEnableSecurityGroupsForPods(ctx)
	var notUpdatedNode corev1.Node
	NodeKey := types.NamespacedName{
		Namespace: "",
		Name:      myNodeName,
	}
	err = m.k8sClient.Get(ctx, NodeKey, &notUpdatedNode)
	assert.NoError(t, err)
	var cniNode rcscheme.CNINode

	err = mockContext.k8sClient.Get(ctx, types.NamespacedName{
		Name: fakeNode.Name,
	}, &cniNode)
	assert.NoError(t, err)

	contained := lo.ContainsBy(cniNode.Spec.Features, func(addedFeature rcscheme.Feature) bool {
		return rcscheme.SecurityGroupsForPods == addedFeature.Name && addedFeature.Value == ""
	})
	assert.False(t, contained, "CNINode should not be updated when there is no room for a trunk ENI")
	assert.Equal(t, 0, len(cniNode.Spec.Features))

	// Make room for trunk ENI
	mockContext.maxENI = 4
	mockContext.tryEnableSecurityGroupsForPods(ctx)

	err = mockContext.k8sClient.Get(ctx, types.NamespacedName{
		Name: fakeNode.Name,
	}, &cniNode)
	assert.NoError(t, err)

	contained = lo.ContainsBy(cniNode.Spec.Features, func(addedFeature rcscheme.Feature) bool {
		return rcscheme.SecurityGroupsForPods == addedFeature.Name && addedFeature.Value == ""
	})
	assert.True(t, contained, "CNINode should be updated when there is room for a trunk ENI")
	assert.Equal(t, 1, len(cniNode.Spec.Features))
}

func TestIsConfigValid(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()

	type fields struct {
		ipV4Enabled             bool
		ipV6Enabled             bool
		prefixDelegationEnabled bool
		customNetworkingEnabled bool
		podENIEnabled           bool
		isNitroInstance         bool
	}

	tests := []struct {
		name   string
		fields fields
		want   bool
	}{
		{
			name: "v4 enabled in non-PD mode and v6 disabled",
			fields: fields{
				ipV4Enabled:             true,
				ipV6Enabled:             false,
				prefixDelegationEnabled: false,
				isNitroInstance:         true,
			},
			want: true,
		},
		{
			name: "v4 enabled in PD mode and v6 disabled",
			fields: fields{
				ipV4Enabled:             true,
				ipV6Enabled:             false,
				prefixDelegationEnabled: true,
				isNitroInstance:         true,
			},
			want: true,
		},
		{
			name: "v4 disabled and v6 enabled in PD mode",
			fields: fields{
				ipV4Enabled:             false,
				ipV6Enabled:             true,
				prefixDelegationEnabled: true,
				isNitroInstance:         true,
			},
			want: true,
		},
		{
			name: "v4 disabled and v6 enabled in non-PD mode",
			fields: fields{
				ipV4Enabled:             false,
				ipV6Enabled:             true,
				prefixDelegationEnabled: false,
				isNitroInstance:         true,
			},
			want: false,
		},
		{
			name: "both v4 and v6 enabled",
			fields: fields{
				ipV4Enabled:     true,
				ipV6Enabled:     true,
				isNitroInstance: true,
			},
			want: false,
		},
		{
			name: "v4 disabled and v6 enabled in PD mode on Non-Nitro instance",
			fields: fields{
				ipV4Enabled:             false,
				ipV6Enabled:             true,
				prefixDelegationEnabled: true,
				isNitroInstance:         false,
			},
			want: false,
		},
		{
			name: "ppsg enabled in v6 mode",
			fields: fields{
				ipV4Enabled:             false,
				ipV6Enabled:             true,
				prefixDelegationEnabled: true,
				podENIEnabled:           true,
				isNitroInstance:         true,
			},
			want: true,
		},
		{
			name: "ppsg enabled in v4 mode",
			fields: fields{
				ipV4Enabled:             true,
				ipV6Enabled:             false,
				prefixDelegationEnabled: true,
				podENIEnabled:           true,
				isNitroInstance:         true,
			},
			want: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := setup(t)
			defer m.ctrl.Finish()

			if tt.fields.prefixDelegationEnabled {
				if tt.fields.isNitroInstance {
					m.awsutils.EXPECT().IsPrefixDelegationSupported().Return(true)
				} else {
					m.awsutils.EXPECT().GetInstanceType().Return("dummy-instance")
					m.awsutils.EXPECT().IsPrefixDelegationSupported().Return(false)
				}
			}

			mockContext := &IPAMContext{
				awsClient:              m.awsutils,
				networkClient:          m.network,
				enableIPv4:             tt.fields.ipV4Enabled,
				enableIPv6:             tt.fields.ipV6Enabled,
				enablePrefixDelegation: tt.fields.prefixDelegationEnabled,
				enablePodENI:           tt.fields.podENIEnabled,
				useCustomNetworking:    tt.fields.customNetworkingEnabled,
				dataStoreAccess: &datastore.DataStoreAccess{
					DataStores: []*datastore.DataStore{datastore.NewDataStore(log, datastore.NullCheckpoint{}, tt.fields.prefixDelegationEnabled, defaultNetworkCard)},
				},
				numNetworkCards: 1,
			}

			resp := mockContext.isConfigValid()
			assert.Equal(t, tt.want, resp)
		})
	}
}

func TestAnnotatePod(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()
	ctx := context.Background()

	// Define the Pod objects to test
	pod := corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "test-pod",
			Namespace: "test-namespace",
		},
	}

	mockContext := &IPAMContext{
		awsClient:       m.awsutils,
		k8sClient:       m.k8sClient,
		primaryIP:       make(map[string]string),
		terminating:     int32(0),
		networkClient:   m.network,
		dataStoreAccess: testDatastore(),
		enableIPv4:      true,
		enableIPv6:      false,
		numNetworkCards: 1,
	}

	mockContext.k8sClient.Create(ctx, &pod)
	ipOne := "10.0.0.1"
	ipTwo := "10.0.0.2"

	// Test basic add operation for new pod
	err := mockContext.AnnotatePod(pod.Name, pod.Namespace, "ip-address", ipOne, "")
	assert.NoError(t, err)

	updatedPod, err := mockContext.GetPod(pod.Name, pod.Namespace)
	assert.NoError(t, err)
	assert.Equal(t, ipOne, updatedPod.Annotations["ip-address"])

	// Test that add operation is idempotent
	err = mockContext.AnnotatePod(pod.Name, pod.Namespace, "ip-address", ipOne, "")
	assert.NoError(t, err)

	updatedPod, err = mockContext.GetPod(pod.Name, pod.Namespace)
	assert.NoError(t, err)
	assert.Equal(t, ipOne, updatedPod.Annotations["ip-address"])

	// Test that add operation always overwrites value for existing pod
	err = mockContext.AnnotatePod(pod.Name, pod.Namespace, "ip-address", ipTwo, "")
	assert.NoError(t, err)

	updatedPod, err = mockContext.GetPod(pod.Name, pod.Namespace)
	assert.NoError(t, err)
	assert.Equal(t, ipTwo, updatedPod.Annotations["ip-address"])

	// Test that delete operation will not overwrite if IP being released does not match existing value
	err = mockContext.AnnotatePod(pod.Name, pod.Namespace, "ip-address", "", ipOne)
	assert.Error(t, err)
	assert.Equal(t, fmt.Errorf("released IP %s does not match existing annotation. Not patching pod", ipOne), err)

	updatedPod, err = mockContext.GetPod(pod.Name, pod.Namespace)
	assert.NoError(t, err)
	assert.Equal(t, ipTwo, updatedPod.Annotations["ip-address"])

	// Test that delete operation succeeds when IP being released matches existing value
	err = mockContext.AnnotatePod(pod.Name, pod.Namespace, "ip-address", "", ipTwo)
	assert.NoError(t, err)

	updatedPod, err = mockContext.GetPod(pod.Name, pod.Namespace)
	assert.NoError(t, err)
	assert.Equal(t, "", updatedPod.Annotations["ip-address"])

	// Test that delete on a non-existant pod fails without crashing
	err = mockContext.AnnotatePod("no-exist-name", "no-exist-namespace", "ip-address", "", ipTwo)
	assert.NoError(t, err)
}

func TestAddFeatureToCNINode(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()
	ctx := context.Background()

	nodeName := "fake-node-name"
	key := types.NamespacedName{
		Name: nodeName,
	}

	tests := []struct {
		testFeatures      []rcscheme.Feature
		testFeatureLength int
		sgp               bool
		customNet         bool
		msg               string
	}{
		{
			testFeatures: []rcscheme.Feature{
				{
					Name:  rcscheme.SecurityGroupsForPods,
					Value: "",
				},
			},
			testFeatureLength: 1,
			sgp:               true,
			customNet:         false,
			msg:               "test adding one new feature to CNINode",
		},
		{
			testFeatures: []rcscheme.Feature{
				{
					Name:  rcscheme.SecurityGroupsForPods,
					Value: "",
				},
				{
					Name:  rcscheme.CustomNetworking,
					Value: "default",
				},
			},
			testFeatureLength: 2,
			sgp:               true,
			customNet:         true,
			msg:               "test adding two new feature to CNINode",
		},
		{
			testFeatures: []rcscheme.Feature{
				{
					Name:  rcscheme.SecurityGroupsForPods,
					Value: "",
				},
				{
					Name:  rcscheme.CustomNetworking,
					Value: "default",
				},
			},
			testFeatureLength: 2,
			sgp:               true,
			customNet:         true,
			msg:               "test adding duplicated features to CNINode",
		},
		{
			testFeatures: []rcscheme.Feature{
				{
					Name:  rcscheme.SecurityGroupsForPods,
					Value: "",
				},
				{
					Name:  rcscheme.CustomNetworking,
					Value: "update",
				},
			},
			testFeatureLength: 2,
			sgp:               true,
			customNet:         true,
			msg:               "test updating existing feature to CNINode",
		},
	}

	for _, tt := range tests {
		t.Run(tt.msg, func(t *testing.T) {
			mockContext := &IPAMContext{
				awsClient:       m.awsutils,
				k8sClient:       m.k8sClient,
				numNetworkCards: 1,
			}

			nodeName := "fake-node-name"
			mockContext.myNodeName = nodeName
			fakeCNINode := &rcscheme.CNINode{
				ObjectMeta: metav1.ObjectMeta{Name: nodeName, Namespace: ""},
			}
			// don't check error and let it fail open since we need to create CNINode in test Runner
			mockContext.k8sClient.Create(ctx, fakeCNINode)

			var sgpValue, cnValue string
			var err error
			for _, feature := range tt.testFeatures {
				err = mockContext.AddFeatureToCNINode(ctx, feature.Name, feature.Value)
				assert.NoError(t, err)
				if feature.Name == rcscheme.SecurityGroupsForPods {
					sgpValue = feature.Value
				} else if feature.Name == rcscheme.CustomNetworking {
					cnValue = feature.Value
				}
			}
			var wantedCNINode rcscheme.CNINode
			err = mockContext.k8sClient.Get(ctx, key, &wantedCNINode)
			assert.NoError(t, err)
			assert.True(t, len(wantedCNINode.Spec.Features) == tt.testFeatureLength)
			containedSGP := lo.ContainsBy(wantedCNINode.Spec.Features, func(addedFeature rcscheme.Feature) bool {
				return rcscheme.SecurityGroupsForPods == addedFeature.Name && addedFeature.Value == sgpValue
			})
			containedCN := lo.ContainsBy(wantedCNINode.Spec.Features, func(addedFeature rcscheme.Feature) bool {
				return rcscheme.CustomNetworking == addedFeature.Name && addedFeature.Value == cnValue
			})
			assert.True(t, containedSGP == tt.sgp)
			assert.True(t, containedCN == tt.customNet)
		})
	}
}

func TestPodENIErrInc(t *testing.T) {
	// Reset metrics before test
	prometheusmetrics.PodENIErr.Reset()

	m := setup(t)
	defer m.ctrl.Finish()
	ctx := context.Background()

	mockContext := &IPAMContext{
		awsClient:       m.awsutils,
		k8sClient:       m.k8sClient,
		networkClient:   m.network,
		primaryIP:       make(map[string]string),
		terminating:     int32(0),
		dataStoreAccess: testDatastore(),
		enableIPv4:      true,
		enableIPv6:      false,
		enablePodENI:    true,
	}

	// Create a test pod
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "test-pod",
			Namespace: "test-namespace",
		},
	}
	err := mockContext.k8sClient.Create(ctx, pod)
	assert.NoError(t, err)

	// Mock AWS API error
	m.awsutils.EXPECT().AllocENI(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
		Return("", errors.New("API error")).Times(2) // Expect 2 calls

	// Test case 1: First error
	err = mockContext.tryAssignPodENI(ctx, pod, "test-function")
	assert.Error(t, err)

	// Verify metric was incremented
	count := testutil.ToFloat64(prometheusmetrics.PodENIErr.With(prometheus.Labels{
		"fn": "test-function",
	}))
	assert.Equal(t, float64(1), count, "Expected error count to be 1 for test-function")

	// Test case 2: Second error with different function
	err = mockContext.tryAssignPodENI(ctx, pod, "another-function")
	assert.Error(t, err)

	// Verify counts for both functions
	count = testutil.ToFloat64(prometheusmetrics.PodENIErr.With(prometheus.Labels{
		"fn": "another-function",
	}))
	assert.Equal(t, float64(1), count, "Expected error count to be 1 for another-function")

	count = testutil.ToFloat64(prometheusmetrics.PodENIErr.With(prometheus.Labels{
		"fn": "test-function",
	}))
	assert.Equal(t, float64(1), count, "Expected error count to remain 1 for test-function")
}

func (c *IPAMContext) tryAssignPodENI(ctx context.Context, pod *corev1.Pod, fnName string) error {
	// Mock implementation for the test
	_, err := c.awsClient.AllocENI(context.Background(), nil, "", 0, defaultNetworkCard)
	if err != nil {
		prometheusmetrics.PodENIErr.With(prometheus.Labels{"fn": fnName}).Inc()
		return err
	}
	return nil
}

func TestFilterUnmanagedENIs_WithEFAOnlyENIs(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockAWSUtils := mock_awsutils.NewMockAPIs(ctrl)
	mockAWSUtils.EXPECT().IsHyperPod().Return(false).AnyTimes()

	eni1, eni2, eni3 := getDummyENIMetadata()
	allENIs := []awsutils.ENIMetadata{eni1, eni2, eni3}

	tests := []struct {
		name                   string
		enis                   []awsutils.ENIMetadata
		efaOnlyENIExpectations func()
		want                   []awsutils.ENIMetadata
	}{
		{
			name: "Filter out EFA-only ENI",
			enis: allENIs,
			efaOnlyENIExpectations: func() {
				mockAWSUtils.EXPECT().IsUnmanagedENI(eni1.ENIID).Return(false)
				mockAWSUtils.EXPECT().IsUnmanagedNIC(eni1.NetworkCard).Return(false)
				mockAWSUtils.EXPECT().IsEfaOnlyENI(eni1.NetworkCard, eni1.ENIID).Return(false)

				mockAWSUtils.EXPECT().IsUnmanagedENI(eni2.ENIID).Return(false)
				mockAWSUtils.EXPECT().IsUnmanagedNIC(eni2.NetworkCard).Return(false)
				mockAWSUtils.EXPECT().IsEfaOnlyENI(eni2.NetworkCard, eni2.ENIID).Return(true)

				mockAWSUtils.EXPECT().IsUnmanagedENI(eni3.ENIID).Return(false)
				mockAWSUtils.EXPECT().IsUnmanagedNIC(eni3.NetworkCard).Return(false)
				mockAWSUtils.EXPECT().IsEfaOnlyENI(eni3.NetworkCard, eni3.ENIID).Return(false)
			},
			want: []awsutils.ENIMetadata{eni1, eni3},
		},
		{
			name: "No EFA-only ENIs to filter",
			enis: allENIs,
			efaOnlyENIExpectations: func() {
				mockAWSUtils.EXPECT().IsUnmanagedENI(eni1.ENIID).Return(false)
				mockAWSUtils.EXPECT().IsUnmanagedNIC(eni1.NetworkCard).Return(false)
				mockAWSUtils.EXPECT().IsEfaOnlyENI(eni1.NetworkCard, eni1.ENIID).Return(false)

				mockAWSUtils.EXPECT().IsUnmanagedENI(eni2.ENIID).Return(false)
				mockAWSUtils.EXPECT().IsUnmanagedNIC(eni2.NetworkCard).Return(false)
				mockAWSUtils.EXPECT().IsEfaOnlyENI(eni2.NetworkCard, eni2.ENIID).Return(false)

				mockAWSUtils.EXPECT().IsUnmanagedENI(eni3.ENIID).Return(false)
				mockAWSUtils.EXPECT().IsUnmanagedNIC(eni3.NetworkCard).Return(false)
				mockAWSUtils.EXPECT().IsEfaOnlyENI(eni3.NetworkCard, eni3.ENIID).Return(false)
			},
			want: allENIs,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := &IPAMContext{
				awsClient:                mockAWSUtils,
				enableManageUntaggedMode: true,
				unmanagedENI:             make([]int, 1),
				numNetworkCards:          1,
			}

			tt.efaOnlyENIExpectations()
			got := c.filterUnmanagedENIs(tt.enis)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestIPAMContext_PrimarySubnetExclusion(t *testing.T) {
	// Test that primary ENI is marked as excluded when primary subnet is excluded
	dataStore := datastore.NewDataStore(log, datastore.NullCheckpoint{}, false, 0)

	// Add primary ENI
	err := dataStore.AddENI(primaryENIid, primaryDevice, true, false, false, 0, "")
	assert.NoError(t, err)

	// Mark it as excluded
	err = dataStore.SetENIExcludedForPodIPs(primaryENIid, true)
	assert.NoError(t, err)

	// Verify it's excluded
	isExcluded := dataStore.IsENIExcludedForPodIPs(primaryENIid)
	assert.True(t, isExcluded, "Primary ENI should be marked as excluded")

	// Test IP allocation skips excluded ENI
	_, _, _, err = dataStore.AssignPodIPv4Address(
		datastore.IPAMKey{
			NetworkName: "net0",
			ContainerID: "test-container",
			IfName:      "eth0",
		},
		datastore.IPAMMetadata{
			K8SPodNamespace: "default",
			K8SPodName:      "test-pod",
		},
	)
	assert.Error(t, err, "Should not be able to assign IP from excluded ENI")
	assert.Contains(t, err.Error(), "no available IP/Prefix addresses")
}

func TestIPAMContext_WarmTargetWithExcludedPrimary(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()

	// Set env vars
	_ = os.Setenv("ENABLE_IPv4", "true")
	_ = os.Setenv("ENABLE_IPv6", "false")
	_ = os.Setenv(envWarmENITarget, "2")
	defer func() {
		_ = os.Unsetenv("ENABLE_IPv4")
		_ = os.Unsetenv("ENABLE_IPv6")
		_ = os.Unsetenv(envWarmENITarget)
	}()

	// Create context with excluded primary subnet
	ctx := &IPAMContext{
		awsClient:       m.awsutils,
		dataStoreAccess: testDatastore(),
		enableIPv4:      true,
		maxIPsPerENI:    10,
		maxENI:          4,
		warmENITarget:   2,
		maxPods:         100, // Set a realistic max pods limit
	}

	// Add primary ENI (excluded) - no IPs should be allocated to it
	err := ctx.dataStoreAccess.GetDataStore(defaultNetworkCard).AddENI(primaryENIid, primaryDevice, true, false, false, 0, "")
	assert.NoError(t, err)
	err = ctx.dataStoreAccess.GetDataStore(defaultNetworkCard).SetENIExcludedForPodIPs(primaryENIid, true)
	assert.NoError(t, err)
	// Note: We don't add IPs to the excluded primary ENI as the real implementation wouldn't allocate them

	// Test that pool is too low when we have only primary ENI
	decisions := ctx.isDatastorePoolTooLow()
	t.Logf("With only primary ENI - decisions: %v", decisions)
	assert.True(t, decisions[defaultNetworkCard].IsLow, "Pool should be too low with only excluded primary ENI")

	// Add secondary ENI with IPs
	err = ctx.dataStoreAccess.GetDataStore(defaultNetworkCard).AddENI(secENIid, secDevice, false, false, false, 0, "")
	assert.NoError(t, err)

	// Add IPs to secondary ENI
	for i := 1; i <= 10; i++ {
		ipv4Addr := net.IPNet{IP: net.ParseIP(fmt.Sprintf("10.0.1.%d", i)), Mask: net.IPv4Mask(255, 255, 255, 255)}
		err = ctx.dataStoreAccess.GetDataStore(defaultNetworkCard).AddIPv4CidrToStore(secENIid, ipv4Addr, false)
		assert.NoError(t, err)
	}

	// Still too low with 1 secondary ENI when warm target is 2
	decisions = ctx.isDatastorePoolTooLow()
	t.Logf("With 1 secondary ENI - decisions: %v", decisions)
	assert.True(t, decisions[defaultNetworkCard].IsLow, "Pool should still be too low with 1 secondary ENI when warm target is 2")

	// Add another secondary ENI with IPs
	err = ctx.dataStoreAccess.GetDataStore(defaultNetworkCard).AddENI("eni-3", 2, false, false, false, 0, "")
	assert.NoError(t, err)

	// Add IPs to third ENI
	for i := 1; i <= 10; i++ {
		ipv4Addr := net.IPNet{IP: net.ParseIP(fmt.Sprintf("10.0.2.%d", i)), Mask: net.IPv4Mask(255, 255, 255, 255)}
		err = ctx.dataStoreAccess.GetDataStore(defaultNetworkCard).AddIPv4CidrToStore("eni-3", ipv4Addr, false)
		assert.NoError(t, err)
	}

	// Now we have 2 secondary ENIs, should meet warm target
	decisions = ctx.isDatastorePoolTooLow()
	t.Logf("With 2 secondary ENIs - decisions: %v", decisions)
	assert.False(t, decisions[defaultNetworkCard].IsLow, "Pool should not be too low with 2 secondary ENIs")
}

func TestNodeInitPrimarySubnetExclusionWithExistingPodIPs(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()
	ctx := context.Background()

	// Create a fake checkpoint with an existing pod IP allocation on primary ENI
	fakeCheckpoint := datastore.CheckpointData{
		Version: datastore.CheckpointFormatVersion,
		Allocations: []datastore.CheckpointEntry{
			{IPAMKey: datastore.IPAMKey{NetworkName: "net0", ContainerID: "existing-pod", IfName: "eth0"}, IPv4: ipaddr02},
		},
	}

	mockContext := &IPAMContext{
		awsClient:          m.awsutils,
		k8sClient:          m.k8sClient,
		maxIPsPerENI:       14,
		maxENI:             4,
		warmENITarget:      1,
		warmIPTarget:       3,
		primaryIP:          make(map[string]string),
		terminating:        int32(0),
		networkClient:      m.network,
		dataStoreAccess:    &datastore.DataStoreAccess{DataStores: []*datastore.DataStore{datastore.NewDataStore(log, datastore.NewTestCheckpoint(fakeCheckpoint), false, defaultNetworkCard)}},
		myNodeName:         myNodeName,
		enableIPv4:         true,
		enableIPv6:         false,
		withApiServer:      true,
		useSubnetDiscovery: true, // Enable subnet discovery
		numNetworkCards:    1,
	}
	mockContext.unmanagedENI = make([]int, mockContext.numNetworkCards)

	eni1, eni2, _ := getDummyENIMetadata()

	var cidrs []string
	m.awsutils.EXPECT().GetENILimit().Return(4)
	m.awsutils.EXPECT().GetENIIPv4Limit().Return(14)
	m.awsutils.EXPECT().GetNetworkCards().Return([]vpc.NetworkCard{{NetworkCardIndex: 0, MaximumNetworkInterfaces: 4}}).AnyTimes()
	m.awsutils.EXPECT().SetUnmanagedNetworkCards(gomock.Any()).AnyTimes()
	m.awsutils.EXPECT().IsUnmanagedNIC(gomock.Any()).Return(false).AnyTimes()
	m.awsutils.EXPECT().IsEfaOnlyENI(gomock.Any(), gomock.Any()).Return(false).AnyTimes()
	m.awsutils.EXPECT().GetIPv4sFromEC2(gomock.Any(), eni1.ENIID).AnyTimes().Return(eni1.IPv4Addresses, nil)
	m.awsutils.EXPECT().GetIPv4sFromEC2(gomock.Any(), eni2.ENIID).AnyTimes().Return(eni2.IPv4Addresses, nil)
	m.awsutils.EXPECT().IsUnmanagedENI(eni1.ENIID).Return(false).AnyTimes()
	m.awsutils.EXPECT().IsUnmanagedENI(eni2.ENIID).Return(false).AnyTimes()
	m.awsutils.EXPECT().TagENI(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).AnyTimes()

	primaryIP := net.ParseIP(ipaddr01)
	m.awsutils.EXPECT().GetVPCIPv4CIDRs().AnyTimes().Return(cidrs, nil)
	m.awsutils.EXPECT().GetPrimaryENImac().Return("")
	m.network.EXPECT().SetupHostNetwork(cidrs, "", &primaryIP, false, false).Return(nil)
	m.network.EXPECT().CleanUpStaleAWSChains(true, false).Return(nil)
	m.awsutils.EXPECT().GetPrimaryENI().AnyTimes().Return(primaryENIid)
	m.awsutils.EXPECT().RefreshSGIDs(gomock.Any(), gomock.Any(), gomock.Any()).AnyTimes().Return(nil)

	// Mock expectations for unified ENI exclusion approach in setupENI
	m.awsutils.EXPECT().IsSubnetExcluded(gomock.Any(), "subnet-1").AnyTimes().Return(true, nil)  // Primary subnet excluded (isPrimary=true)
	m.awsutils.EXPECT().IsSubnetExcluded(gomock.Any(), "subnet-2").AnyTimes().Return(false, nil) // Secondary subnet not excluded (isPrimary=false)

	eniMetadataSlice := []awsutils.ENIMetadata{eni1, eni2}
	resp := awsutils.DescribeAllENIsResult{
		ENIMetadata:             eniMetadataSlice,
		TagMap:                  map[string]awsutils.TagMap{},
		TrunkENI:                "",
		EFAENIs:                 make(map[string]bool),
		EFAOnlyENIByNetworkCard: []string{""},
		ENIsByNetworkCard:       [][]string{defaultNetworkCard: {eni1.ENIID, eni2.ENIID}},
	}
	m.awsutils.EXPECT().DescribeAllENIs(gomock.Any()).Return(resp, nil)
	m.awsutils.EXPECT().SetEFAOnlyENIs(resp.EFAOnlyENIByNetworkCard).Times(1)
	m.network.EXPECT().SetupENINetwork(gomock.Any(), secMAC, defaultNetworkCard, secSubnet, maxENIPerNIC, false, gomock.Any(), gomock.Any()).AnyTimes()
	m.network.EXPECT().GetRouteTableNumberForENI(eni1.NetworkCard, gomock.Any(), eni1.DeviceNumber, gomock.Any(), false).Return(0, false, nil).Times(1)
	m.network.EXPECT().GetRouteTableNumberForENI(eni2.NetworkCard, gomock.Any(), eni2.DeviceNumber, gomock.Any(), false).Return(0, false, nil).Times(1)

	m.awsutils.EXPECT().GetLocalIPv4().Return(primaryIP).AnyTimes()

	var rules []netlink.Rule
	m.network.EXPECT().GetRuleList(false).Return(rules, nil).AnyTimes()
	m.network.EXPECT().UpdateRuleListBySrc(gomock.Any(), gomock.Any()).AnyTimes()
	m.network.EXPECT().GetExternalServiceCIDRs().Return(nil).AnyTimes()
	m.network.EXPECT().UpdateExternalServiceIpRules(gomock.Any(), gomock.Any()).AnyTimes()

	maxPods, _ := resource.ParseQuantity("500")
	fakeNode := v1.Node{
		TypeMeta:   metav1.TypeMeta{Kind: "Node"},
		ObjectMeta: metav1.ObjectMeta{Name: myNodeName},
		Spec:       v1.NodeSpec{ProviderID: testNodeProviderID},
		Status: v1.NodeStatus{
			Capacity: v1.ResourceList{
				v1.ResourcePods: maxPods,
			},
		},
	}
	m.k8sClient.Create(ctx, &fakeNode)
	m.awsutils.EXPECT().InitHyperPodFromProviderID(context.Background(), testNodeProviderID).Return(nil).Times(1)

	// Expect cleanup calls for excluded primary ENI (with existing pod IPs)
	// The cleanup function will try to unassign any unassigned IPs/prefixes
	m.awsutils.EXPECT().DeallocIPAddresses(gomock.Any(), primaryENIid, gomock.Any()).Return(nil).AnyTimes()
	m.awsutils.EXPECT().DeallocPrefixAddresses(gomock.Any(), primaryENIid, gomock.Any()).Return(nil).AnyTimes()

	// Add IPs
	m.awsutils.EXPECT().AllocIPAddresses(gomock.Any(), gomock.Any(), gomock.Any()).Return(&ec2.AssignPrivateIpAddressesOutput{}, nil)
	os.Setenv("MY_NODE_NAME", myNodeName)
	err := mockContext.nodeInit(context.Background())
	assert.NoError(t, err)

	// Verify that primary ENI exclusion is now always respected
	isExcluded := mockContext.dataStoreAccess.GetDataStore(defaultNetworkCard).IsENIExcludedForPodIPs(primaryENIid)
	assert.True(t, isExcluded, "Primary ENI should remain excluded from pod IP allocation despite existing pod IPs")
}

func TestNodeInitPrimarySubnetExclusionWithoutExistingPodIPs(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()
	ctx := context.Background()

	// Create a fake checkpoint with NO existing pod IP allocations
	fakeCheckpoint := datastore.CheckpointData{
		Version:     datastore.CheckpointFormatVersion,
		Allocations: []datastore.CheckpointEntry{}, // Empty allocations
	}

	mockContext := &IPAMContext{
		awsClient:          m.awsutils,
		k8sClient:          m.k8sClient,
		maxIPsPerENI:       14,
		maxENI:             4,
		warmENITarget:      1,
		warmIPTarget:       3,
		primaryIP:          make(map[string]string),
		terminating:        int32(0),
		networkClient:      m.network,
		dataStoreAccess:    &datastore.DataStoreAccess{DataStores: []*datastore.DataStore{datastore.NewDataStore(log, datastore.NewTestCheckpoint(fakeCheckpoint), false, defaultNetworkCard)}},
		myNodeName:         myNodeName,
		enableIPv4:         true,
		enableIPv6:         false,
		withApiServer:      true,
		useSubnetDiscovery: true, // Enable subnet discovery
		numNetworkCards:    1,
	}

	// Create ENI metadata with NO secondary IPs for primary ENI (simulating fresh node)
	primary := true
	notPrimary := false
	testAddr1 := ipaddr01
	testAddr11 := ipaddr11
	testAddr12 := ipaddr12
	eni1 := awsutils.ENIMetadata{
		ENIID:          primaryENIid,
		MAC:            primaryMAC,
		DeviceNumber:   primaryDevice,
		SubnetIPv4CIDR: primarySubnet,
		SubnetID:       "subnet-1",
		IPv4Addresses: []ec2types.NetworkInterfacePrivateIpAddress{
			{
				PrivateIpAddress: &testAddr1, Primary: &primary, // ← Only primary IP, no secondary IPs
			},
		},
	}
	eni2 := awsutils.ENIMetadata{
		ENIID:          secENIid,
		MAC:            secMAC,
		DeviceNumber:   secDevice,
		SubnetIPv4CIDR: secSubnet,
		SubnetID:       "subnet-2",
		IPv4Addresses: []ec2types.NetworkInterfacePrivateIpAddress{
			{
				PrivateIpAddress: &testAddr11, Primary: &notPrimary,
			},
			{
				PrivateIpAddress: &testAddr12, Primary: &notPrimary,
			},
		},
	}

	var cidrs []string
	m.awsutils.EXPECT().GetENILimit().Return(4)
	m.awsutils.EXPECT().GetENIIPv4Limit().Return(14)
	m.awsutils.EXPECT().GetNetworkCards().Return([]vpc.NetworkCard{{NetworkCardIndex: 0, MaximumNetworkInterfaces: 4}}).AnyTimes()
	m.awsutils.EXPECT().SetUnmanagedNetworkCards(gomock.Any()).AnyTimes()
	m.awsutils.EXPECT().IsUnmanagedNIC(gomock.Any()).Return(false).AnyTimes()
	m.awsutils.EXPECT().IsEfaOnlyENI(gomock.Any(), gomock.Any()).Return(false).AnyTimes()
	m.awsutils.EXPECT().GetIPv4sFromEC2(gomock.Any(), eni1.ENIID).AnyTimes().Return(eni1.IPv4Addresses, nil)
	m.awsutils.EXPECT().GetIPv4sFromEC2(gomock.Any(), eni2.ENIID).AnyTimes().Return(eni2.IPv4Addresses, nil)
	m.awsutils.EXPECT().IsUnmanagedENI(eni1.ENIID).Return(false).AnyTimes()
	m.awsutils.EXPECT().IsUnmanagedENI(eni2.ENIID).Return(false).AnyTimes()
	m.awsutils.EXPECT().TagENI(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).AnyTimes()

	primaryIP := net.ParseIP(ipaddr01)
	m.awsutils.EXPECT().GetVPCIPv4CIDRs().AnyTimes().Return(cidrs, nil)
	m.awsutils.EXPECT().GetPrimaryENImac().Return("")
	m.network.EXPECT().SetupHostNetwork(cidrs, "", &primaryIP, false, false).Return(nil)
	m.network.EXPECT().CleanUpStaleAWSChains(true, false).Return(nil)
	m.awsutils.EXPECT().GetPrimaryENI().AnyTimes().Return(primaryENIid)
	m.awsutils.EXPECT().RefreshSGIDs(gomock.Any(), gomock.Any(), gomock.Any()).AnyTimes().Return(nil)

	// Mock expectations for unified ENI exclusion approach in setupENI
	m.awsutils.EXPECT().IsSubnetExcluded(gomock.Any(), "subnet-1").AnyTimes().Return(true, nil)  // Primary subnet excluded (isPrimary=true)
	m.awsutils.EXPECT().IsSubnetExcluded(gomock.Any(), "subnet-2").AnyTimes().Return(false, nil) // Secondary subnet not excluded (isPrimary=false)

	eniMetadataSlice := []awsutils.ENIMetadata{eni1, eni2}
	resp := awsutils.DescribeAllENIsResult{
		ENIMetadata:             eniMetadataSlice,
		TagMap:                  map[string]awsutils.TagMap{},
		TrunkENI:                "",
		EFAENIs:                 make(map[string]bool),
		EFAOnlyENIByNetworkCard: []string{""},
		ENIsByNetworkCard:       [][]string{defaultNetworkCard: {eni1.ENIID, eni2.ENIID}},
	}
	m.awsutils.EXPECT().DescribeAllENIs(gomock.Any()).Return(resp, nil)
	m.awsutils.EXPECT().SetEFAOnlyENIs(resp.EFAOnlyENIByNetworkCard).Times(1)
	m.network.EXPECT().SetupENINetwork(gomock.Any(), secMAC, gomock.Any(), secSubnet, maxENIPerNIC, false, gomock.Any(), gomock.Any()).AnyTimes()

	// Add missing GetRouteTableNumberForENI expectation
	m.network.EXPECT().GetRouteTableNumberForENI(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(0, false, nil).AnyTimes()

	m.awsutils.EXPECT().GetLocalIPv4().Return(primaryIP).AnyTimes()

	var rules []netlink.Rule
	m.network.EXPECT().GetRuleList(false).Return(rules, nil).AnyTimes()
	m.network.EXPECT().UpdateRuleListBySrc(gomock.Any(), gomock.Any()).AnyTimes()
	m.network.EXPECT().GetExternalServiceCIDRs().Return(nil).AnyTimes()
	m.network.EXPECT().UpdateExternalServiceIpRules(gomock.Any(), gomock.Any()).AnyTimes()

	maxPods, _ := resource.ParseQuantity("500")
	fakeNode := v1.Node{
		TypeMeta:   metav1.TypeMeta{Kind: "Node"},
		ObjectMeta: metav1.ObjectMeta{Name: myNodeName},
		Spec:       v1.NodeSpec{ProviderID: testNodeProviderID},
		Status: v1.NodeStatus{
			Capacity: v1.ResourceList{
				v1.ResourcePods: maxPods,
			},
		},
	}
	m.k8sClient.Create(ctx, &fakeNode)
	m.awsutils.EXPECT().InitHyperPodFromProviderID(context.Background(), testNodeProviderID).Return(nil).Times(1)

	// Expect cleanup calls for excluded primary ENI
	// The cleanup function will try to unassign any unassigned IPs/prefixes
	m.awsutils.EXPECT().DeallocIPAddresses(gomock.Any(), primaryENIid, gomock.Any()).Return(nil).AnyTimes()
	m.awsutils.EXPECT().DeallocPrefixAddresses(gomock.Any(), primaryENIid, gomock.Any()).Return(nil).AnyTimes()

	// Add IPs
	m.awsutils.EXPECT().AllocIPAddresses(gomock.Any(), gomock.Any(), gomock.Any()).Return(&ec2.AssignPrivateIpAddressesOutput{}, nil)
	os.Setenv("MY_NODE_NAME", myNodeName)
	err := mockContext.nodeInit(context.Background())
	assert.NoError(t, err)

	// Verify that primary ENI remains excluded due to no existing pod IPs
	isExcluded := mockContext.dataStoreAccess.GetDataStore(defaultNetworkCard).IsENIExcludedForPodIPs(primaryENIid)
	assert.True(t, isExcluded, "Primary ENI should remain excluded from pod IP allocation with no existing pod IPs")
}

func TestPrimaryENIWasPreviouslyUsed(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()

	mockContext := &IPAMContext{
		awsClient:       m.awsutils,
		dataStoreAccess: testDatastore(),
	}

	// Test when primary ENI has no allocated CIDRs
	// primaryENIWasPreviouslyUsed function was removed in unified approach

	// Add primary ENI to datastore
	err := mockContext.dataStoreAccess.GetDataStore(defaultNetworkCard).AddENI(primaryENIid, primaryDevice, true, false, false, 0, "")
	assert.NoError(t, err)

	// Test when primary ENI exists but has no allocated CIDRs
	// primaryENIWasPreviouslyUsed function was removed in unified approach

	// Add IP CIDR to primary ENI (but don't assign to pod yet)
	// This simulates launch template IPs or IPs that were freed from pods
	ipv4Addr := net.IPNet{IP: net.ParseIP(ipaddr02), Mask: net.IPv4Mask(255, 255, 255, 255)}
	err = mockContext.dataStoreAccess.GetDataStore(defaultNetworkCard).AddIPv4CidrToStore(primaryENIid, ipv4Addr, false)
	assert.NoError(t, err)

	// Test when primary ENI has unassigned CIDRs (should NOT be considered previously used)
	// This handles launch template IPs that were never assigned to pods
	// primaryENIWasPreviouslyUsed function was removed in unified approach

	// Assign IP to a pod to verify it works when pods are actually present
	_, _, _, err = mockContext.dataStoreAccess.GetDataStore(defaultNetworkCard).AssignPodIPv4Address(
		datastore.IPAMKey{NetworkName: "net0", ContainerID: "test-pod", IfName: "eth0"},
		datastore.IPAMMetadata{K8SPodNamespace: "default", K8SPodName: "test-pod"},
	)
	assert.NoError(t, err)

	// Test when primary ENI has IPs assigned to pods
	// primaryENIWasPreviouslyUsed function was removed in unified approach
}

func TestPrimaryENIWasPreviouslyUsedIPv6(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()

	mockContext := &IPAMContext{
		awsClient:       m.awsutils,
		dataStoreAccess: testDatastorewithPrefix(),
		enableIPv6:      true,
	}

	// Test when primary ENI has no allocated CIDRs
	// primaryENIWasPreviouslyUsed function was removed in unified approach

	// Add primary ENI to datastore
	err := mockContext.dataStoreAccess.GetDataStore(defaultNetworkCard).AddENI(primaryENIid, primaryDevice, true, false, false, 0, "")
	assert.NoError(t, err)

	// Test when primary ENI exists but has no allocated CIDRs
	// primaryENIWasPreviouslyUsed function was removed in unified approach

	// Add IPv6 CIDR to primary ENI (but don't assign to pod yet)
	ipv6Addr := net.IPNet{IP: net.ParseIP("2001:db8::1"), Mask: net.CIDRMask(128, 128)}
	err = mockContext.dataStoreAccess.GetDataStore(defaultNetworkCard).AddIPv6CidrToStore(primaryENIid, ipv6Addr, true)
	assert.NoError(t, err)

	// Test when primary ENI has unassigned CIDRs (should NOT be considered previously used)
	// m.awsutils.EXPECT().GetPrimaryENI().Return(primaryENIid) // removed - not called anymore
	// wasUsed = mockContext.primaryENIWasPreviouslyUsed() // removed
	// assert.False(t, wasUsed, // removed - "Primary ENI should NOT be considered previously used when it has only unassigned IPv6 CIDRs")

	// Assign IPv6 to a pod to verify it works when pods are actually present
	_, _, _, err = mockContext.dataStoreAccess.GetDataStore(defaultNetworkCard).AssignPodIPv6Address(
		datastore.IPAMKey{NetworkName: "net0", ContainerID: "test-pod-v6", IfName: "eth0"},
		datastore.IPAMMetadata{K8SPodNamespace: "default", K8SPodName: "test-pod-v6"},
	)
	assert.NoError(t, err)

	// Test when primary ENI has IPv6 addresses assigned to pods
	// m.awsutils.EXPECT().GetPrimaryENI().Return(primaryENIid) // removed - not called anymore
	// wasUsed = mockContext.primaryENIWasPreviouslyUsed() // removed
	// assert.True(t, wasUsed, // removed - "Primary ENI should be considered previously used when it has IPv6 addresses assigned to pods")
}

func TestPrimaryENICleanupIPv4SecondaryIP(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()

	mockContext := &IPAMContext{
		awsClient:       m.awsutils,
		dataStoreAccess: testDatastore(),
		enableIPv4:      true,
		enableIPv6:      false,
	}

	// Add primary ENI to datastore
	err := mockContext.dataStoreAccess.GetDataStore(defaultNetworkCard).AddENI(primaryENIid, primaryDevice, true, false, false, 0, "")
	assert.NoError(t, err)

	// Add unassigned IPv4 secondary IP to primary ENI
	ipv4Addr := net.IPNet{IP: net.ParseIP(ipaddr02), Mask: net.IPv4Mask(255, 255, 255, 255)}
	err = mockContext.dataStoreAccess.GetDataStore(defaultNetworkCard).AddIPv4CidrToStore(primaryENIid, ipv4Addr, false)
	assert.NoError(t, err)

	// Verify the IP exists in datastore before cleanup
	ips, prefixes, err := mockContext.dataStoreAccess.GetDataStore(defaultNetworkCard).GetENICIDRs(primaryENIid)
	assert.NoError(t, err)
	assert.Equal(t, 1, len(ips), "Should have 1 unassigned IP before cleanup")
	assert.Equal(t, 0, len(prefixes), "Should have 0 prefixes before cleanup")

	// Test that primary ENI is not considered previously used (has only unassigned IPs)
	// m.awsutils.EXPECT().GetPrimaryENI().Return(primaryENIid) // removed - not called anymore
	// wasUsed := mockContext.primaryENIWasPreviouslyUsed() // removed
	// assert.False(t, wasUsed, // removed - "Primary ENI should NOT be previously used with only unassigned IPs")

	// Mock the DeallocIPAddresses call that cleanup will make
	expectedIPs := []string{ipaddr02}
	m.awsutils.EXPECT().DeallocIPAddresses(gomock.Any(), primaryENIid, expectedIPs).Return(nil)

	// Call cleanup function
	ctx := context.Background()
	mockContext.cleanupExcludedENI(ctx, primaryENIid)

	// Verify the IP was removed from datastore after cleanup
	ipsAfter, prefixesAfter, err := mockContext.dataStoreAccess.GetDataStore(defaultNetworkCard).GetENICIDRs(primaryENIid)
	assert.NoError(t, err)
	assert.Equal(t, 0, len(ipsAfter), "Should have 0 IPs after cleanup")
	assert.Equal(t, 0, len(prefixesAfter), "Should have 0 prefixes after cleanup")
}

func TestPrimaryENICleanupIPv4Prefixes(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()

	mockContext := &IPAMContext{
		awsClient:              m.awsutils,
		dataStoreAccess:        testDatastorewithPrefix(),
		enableIPv4:             true,
		enableIPv6:             false,
		enablePrefixDelegation: true,
	}

	// Add primary ENI to datastore
	err := mockContext.dataStoreAccess.GetDataStore(defaultNetworkCard).AddENI(primaryENIid, primaryDevice, true, false, false, 0, "")
	assert.NoError(t, err)

	// Add unassigned IPv4 prefix to primary ENI
	ipv4Prefix := net.IPNet{IP: net.ParseIP("10.0.0.0"), Mask: net.CIDRMask(28, 32)}
	err = mockContext.dataStoreAccess.GetDataStore(defaultNetworkCard).AddIPv4CidrToStore(primaryENIid, ipv4Prefix, true)
	assert.NoError(t, err)

	// Verify the prefix exists in datastore before cleanup
	freeablePrefixes := mockContext.dataStoreAccess.GetDataStore(defaultNetworkCard).FreeablePrefixes(primaryENIid)
	assert.Equal(t, 1, len(freeablePrefixes), "Should have 1 freeable IPv4 prefix before cleanup")

	// Test that primary ENI is not considered previously used (has only unassigned prefixes)
	// m.awsutils.EXPECT().GetPrimaryENI().Return(primaryENIid) // removed - not called anymore
	// wasUsed := mockContext.primaryENIWasPreviouslyUsed() // removed
	// assert.False(t, wasUsed, // removed - "Primary ENI should NOT be previously used with only unassigned prefixes")

	// Mock the DeallocPrefixAddresses call that cleanup will make
	expectedPrefixes := []string{"10.0.0.0/28"}
	m.awsutils.EXPECT().DeallocPrefixAddresses(gomock.Any(), primaryENIid, expectedPrefixes).Return(nil)

	// Call cleanup function
	ctx := context.Background()
	mockContext.cleanupExcludedENI(ctx, primaryENIid)

	// Verify the prefix was removed from datastore after cleanup
	freeablePrefixesAfter := mockContext.dataStoreAccess.GetDataStore(defaultNetworkCard).FreeablePrefixes(primaryENIid)
	assert.Equal(t, 0, len(freeablePrefixesAfter), "Should have 0 freeable IPv4 prefixes after cleanup")
}

func TestPrimaryENICleanupIPv6Prefixes(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()

	mockContext := &IPAMContext{
		awsClient:       m.awsutils,
		dataStoreAccess: testDatastorewithPrefix(),
		enableIPv4:      false,
		enableIPv6:      true,
	}

	// Add primary ENI to datastore
	err := mockContext.dataStoreAccess.GetDataStore(defaultNetworkCard).AddENI(primaryENIid, primaryDevice, true, false, false, 0, "")
	assert.NoError(t, err)

	// Add unassigned IPv6 prefix to primary ENI
	ipv6Prefix := net.IPNet{IP: net.ParseIP("2001:db8:1234:5678::"), Mask: net.CIDRMask(80, 128)}
	err = mockContext.dataStoreAccess.GetDataStore(defaultNetworkCard).AddIPv6CidrToStore(primaryENIid, ipv6Prefix, true)
	assert.NoError(t, err)

	// Verify the prefix exists in datastore before cleanup
	freeablePrefixes := mockContext.dataStoreAccess.GetDataStore(defaultNetworkCard).FreeablePrefixes(primaryENIid)
	assert.Equal(t, 1, len(freeablePrefixes), "Should have 1 freeable IPv6 prefix before cleanup")

	// Test that primary ENI is not considered previously used (has only unassigned IPv6 prefixes)
	// m.awsutils.EXPECT().GetPrimaryENI().Return(primaryENIid) // removed - not called anymore
	// wasUsed := mockContext.primaryENIWasPreviouslyUsed() // removed
	// assert.False(t, wasUsed, // removed - "Primary ENI should NOT be previously used with only unassigned IPv6 prefixes")

	// Mock the DeallocPrefixAddresses call that cleanup will make (IPv6 prefixes use the same function)
	expectedPrefixes := []string{"2001:db8:1234:5678::/80"}
	m.awsutils.EXPECT().DeallocPrefixAddresses(gomock.Any(), primaryENIid, expectedPrefixes).Return(nil)

	// Call cleanup function
	ctx := context.Background()
	mockContext.cleanupExcludedENI(ctx, primaryENIid)

	// Verify the prefix was removed from datastore after cleanup
	freeablePrefixesAfter := mockContext.dataStoreAccess.GetDataStore(defaultNetworkCard).FreeablePrefixes(primaryENIid)
	assert.Equal(t, 0, len(freeablePrefixesAfter), "Should have 0 freeable IPv6 prefixes after cleanup")
}

func TestPrimaryENICleanupMixedMode(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()

	mockContext := &IPAMContext{
		awsClient:              m.awsutils,
		dataStoreAccess:        testDatastorewithPrefix(),
		enableIPv4:             true,
		enableIPv6:             true,
		enablePrefixDelegation: true,
	}

	// Add primary ENI to datastore
	err := mockContext.dataStoreAccess.GetDataStore(defaultNetworkCard).AddENI(primaryENIid, primaryDevice, true, false, false, 0, "")
	assert.NoError(t, err)

	// Add unassigned IPv4 prefix to primary ENI
	ipv4Prefix := net.IPNet{IP: net.ParseIP("10.0.0.0"), Mask: net.CIDRMask(28, 32)}
	err = mockContext.dataStoreAccess.GetDataStore(defaultNetworkCard).AddIPv4CidrToStore(primaryENIid, ipv4Prefix, true)
	assert.NoError(t, err)

	// Add unassigned IPv6 prefix to primary ENI
	ipv6Prefix := net.IPNet{IP: net.ParseIP("2001:db8:1234:5678::"), Mask: net.CIDRMask(80, 128)}
	err = mockContext.dataStoreAccess.GetDataStore(defaultNetworkCard).AddIPv6CidrToStore(primaryENIid, ipv6Prefix, true)
	assert.NoError(t, err)

	// Verify both prefixes exist in datastore before cleanup
	freeablePrefixes := mockContext.dataStoreAccess.GetDataStore(defaultNetworkCard).FreeablePrefixes(primaryENIid)
	assert.Equal(t, 2, len(freeablePrefixes), "Should have 2 freeable prefixes (1 IPv4 + 1 IPv6) before cleanup")

	// Test that primary ENI is not considered previously used
	// m.awsutils.EXPECT().GetPrimaryENI().Return(primaryENIid) // removed - not called anymore
	// wasUsed := mockContext.primaryENIWasPreviouslyUsed() // removed
	// assert.False(t, wasUsed, // removed - "Primary ENI should NOT be previously used with only unassigned prefixes")

	// Mock the DeallocPrefixAddresses call that cleanup will make
	// tryUnassignPrefixFromENI will be called twice (IPv4 and IPv6), but the first call
	// will process both prefixes and delete them, so the second call will see no freeable prefixes
	expectedPrefixes := []string{"10.0.0.0/28", "2001:db8:1234:5678::/80"}
	m.awsutils.EXPECT().DeallocPrefixAddresses(gomock.Any(), primaryENIid, expectedPrefixes).Return(nil)

	// Call cleanup function
	ctx := context.Background()
	mockContext.cleanupExcludedENI(ctx, primaryENIid)

	// Verify both prefixes were removed from datastore after cleanup
	freeablePrefixesAfter := mockContext.dataStoreAccess.GetDataStore(defaultNetworkCard).FreeablePrefixes(primaryENIid)
	assert.Equal(t, 0, len(freeablePrefixesAfter), "Should have 0 freeable prefixes after cleanup")
}

func TestExcludedENIBasedOnSubnetTags_IPv4(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()
	ctx := context.Background()

	mockContext := &IPAMContext{
		awsClient:          m.awsutils,
		dataStoreAccess:    testDatastore(),
		enableIPv4:         true,
		enableIPv6:         false,
		useSubnetDiscovery: true,
	}

	// Add ENI to datastore
	err := mockContext.dataStoreAccess.GetDataStore(defaultNetworkCard).AddENI(primaryENIid, primaryDevice, true, false, false, 0, "")
	assert.NoError(t, err)

	primary := true
	testAddr1 := ipaddr01
	eniMetadata := awsutils.ENIMetadata{
		ENIID:          primaryENIid,
		MAC:            primaryMAC,
		DeviceNumber:   primaryDevice,
		SubnetIPv4CIDR: primarySubnet,
		SubnetID:       "subnet-excluded",
		NetworkCard:    defaultNetworkCard,
		IPv4Addresses: []ec2types.NetworkInterfacePrivateIpAddress{
			{PrivateIpAddress: &testAddr1, Primary: &primary},
		},
	}

	// Test case 1: Subnet is excluded
	m.awsutils.EXPECT().GetPrimaryENI().Return(primaryENIid)
	m.awsutils.EXPECT().IsSubnetExcluded(ctx, "subnet-excluded").Return(true, nil)

	excluded, err := mockContext.excludedENIBasedOnSubnetTags(ctx, primaryENIid, eniMetadata)
	assert.NoError(t, err)
	assert.True(t, excluded, "ENI should be excluded when subnet is excluded")
	assert.True(t, mockContext.dataStoreAccess.GetDataStore(defaultNetworkCard).IsENIExcludedForPodIPs(primaryENIid))

	// Test case 2: Subnet is not excluded
	err = mockContext.dataStoreAccess.GetDataStore(defaultNetworkCard).AddENI(secENIid, secDevice, false, false, false, 0, "")
	assert.NoError(t, err)

	secEniMetadata := awsutils.ENIMetadata{
		ENIID:          secENIid,
		MAC:            secMAC,
		DeviceNumber:   secDevice,
		SubnetIPv4CIDR: secSubnet,
		SubnetID:       "subnet-included",
		NetworkCard:    defaultNetworkCard,
	}

	m.awsutils.EXPECT().GetPrimaryENI().Return(primaryENIid)
	m.awsutils.EXPECT().IsSubnetExcluded(ctx, "subnet-included").Return(false, nil)

	excluded, err = mockContext.excludedENIBasedOnSubnetTags(ctx, secENIid, secEniMetadata)
	assert.NoError(t, err)
	assert.False(t, excluded, "ENI should not be excluded when subnet is not excluded")
	assert.False(t, mockContext.dataStoreAccess.GetDataStore(defaultNetworkCard).IsENIExcludedForPodIPs(secENIid))
}

func TestExcludedENIBasedOnSubnetTags_IPv6(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()
	ctx := context.Background()

	mockContext := &IPAMContext{
		awsClient:          m.awsutils,
		dataStoreAccess:    testDatastorewithPrefix(),
		enableIPv4:         false,
		enableIPv6:         true,
		useSubnetDiscovery: true,
	}

	// Add ENI to datastore
	err := mockContext.dataStoreAccess.GetDataStore(defaultNetworkCard).AddENI(primaryENIid, primaryDevice, true, false, false, 0, "")
	assert.NoError(t, err)

	primary := true
	testAddr1 := v6ipaddr01
	eniMetadata := awsutils.ENIMetadata{
		ENIID:          primaryENIid,
		MAC:            primaryMAC,
		DeviceNumber:   primaryDevice,
		SubnetIPv4CIDR: primarySubnet,
		SubnetID:       "subnet-excluded",
		NetworkCard:    defaultNetworkCard,
		IPv4Addresses: []ec2types.NetworkInterfacePrivateIpAddress{
			{PrivateIpAddress: &testAddr1, Primary: &primary},
		},
	}

	// Test case: IPv6 mode - ENI should be excluded but not marked in datastore
	m.awsutils.EXPECT().GetPrimaryENI().Return(primaryENIid)
	m.awsutils.EXPECT().IsSubnetExcluded(ctx, "subnet-excluded").Return(true, nil)

	excluded, err := mockContext.excludedENIBasedOnSubnetTags(ctx, primaryENIid, eniMetadata)
	assert.NoError(t, err)
	assert.True(t, excluded, "ENI should be excluded when subnet is excluded in IPv6 mode")
	// In IPv6 mode, ENI is not marked as excluded in datastore
	assert.False(t, mockContext.dataStoreAccess.GetDataStore(defaultNetworkCard).IsENIExcludedForPodIPs(primaryENIid))
}

func TestExcludedENIBasedOnSubnetTags_Error(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()
	ctx := context.Background()

	mockContext := &IPAMContext{
		awsClient:          m.awsutils,
		dataStoreAccess:    testDatastore(),
		enableIPv4:         true,
		enableIPv6:         false,
		useSubnetDiscovery: true,
	}

	// Add ENI to datastore
	err := mockContext.dataStoreAccess.GetDataStore(defaultNetworkCard).AddENI(primaryENIid, primaryDevice, true, false, false, 0, "")
	assert.NoError(t, err)

	primary := true
	testAddr1 := ipaddr01
	eniMetadata := awsutils.ENIMetadata{
		ENIID:          primaryENIid,
		MAC:            primaryMAC,
		DeviceNumber:   primaryDevice,
		SubnetIPv4CIDR: primarySubnet,
		SubnetID:       "subnet-test",
		NetworkCard:    defaultNetworkCard,
		IPv4Addresses: []ec2types.NetworkInterfacePrivateIpAddress{
			{PrivateIpAddress: &testAddr1, Primary: &primary},
		},
	}

	// Test case: IsSubnetExcluded returns error
	m.awsutils.EXPECT().GetPrimaryENI().Return(primaryENIid)
	m.awsutils.EXPECT().IsSubnetExcluded(ctx, "subnet-test").Return(false, errors.New("API error"))

	excluded, err := mockContext.excludedENIBasedOnSubnetTags(ctx, primaryENIid, eniMetadata)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "API error")
	assert.False(t, excluded, "ENI should not be excluded when error occurs")
}

func TestNodeInit_IPv6_PrimaryENIExcluded(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()
	ctx := context.Background()

	fakeCheckpoint := datastore.CheckpointData{
		Version:     datastore.CheckpointFormatVersion,
		Allocations: []datastore.CheckpointEntry{},
	}

	mockContext := &IPAMContext{
		awsClient:              m.awsutils,
		k8sClient:              m.k8sClient,
		maxIPsPerENI:           224,
		maxPrefixesPerENI:      1,
		maxENI:                 2,
		warmENITarget:          1,
		warmIPTarget:           1,
		primaryIP:              make(map[string]string),
		terminating:            int32(0),
		networkClient:          m.network,
		numNetworkCards:        1,
		dataStoreAccess:        &datastore.DataStoreAccess{DataStores: []*datastore.DataStore{datastore.NewDataStore(log, datastore.NewTestCheckpoint(fakeCheckpoint), true, defaultNetworkCard)}},
		myNodeName:             myNodeName,
		enablePrefixDelegation: true,
		enableIPv4:             false,
		enableIPv6:             true,
		withApiServer:          true,
		useSubnetDiscovery:     true,
	}

	eni1 := getDummyENIMetadataWithV6Prefix()

	cidrs := []string{vpcIPv6CIDR}
	primaryIPv6 := net.ParseIP(v6ipaddr01)

	// Setup expectations for primary ENI being excluded
	m.awsutils.EXPECT().GetENILimit().Return(2)
	m.awsutils.EXPECT().DescribeAllENIs(gomock.Any()).Return(awsutils.DescribeAllENIsResult{
		ENIMetadata:             []awsutils.ENIMetadata{eni1},
		TagMap:                  map[string]awsutils.TagMap{},
		TrunkENI:                "",
		EFAENIs:                 make(map[string]bool),
		EFAOnlyENIByNetworkCard: []string{""},
		ENIsByNetworkCard:       [][]string{defaultNetworkCard: {eni1.ENIID}},
	}, nil)
	m.awsutils.EXPECT().SetEFAOnlyENIs(gomock.Any()).Times(1)
	m.awsutils.EXPECT().GetVPCIPv6CIDRs().Return(cidrs, nil).AnyTimes()
	m.network.EXPECT().SetupHostNetwork(cidrs, eni1.MAC, &primaryIPv6, false, true).Return(nil)
	m.network.EXPECT().CleanUpStaleAWSChains(false, true).Return(nil)
	m.awsutils.EXPECT().GetPrimaryENI().AnyTimes().Return(primaryENIid)
	m.awsutils.EXPECT().GetPrimaryENImac().Return(eni1.MAC)
	m.awsutils.EXPECT().IsPrimaryENI(primaryENIid).Return(true).AnyTimes()
	m.awsutils.EXPECT().SetUnmanagedNetworkCards(gomock.Any()).AnyTimes()
	m.awsutils.EXPECT().IsUnmanagedENI(gomock.Any()).Return(false).AnyTimes()
	m.awsutils.EXPECT().IsUnmanagedNIC(gomock.Any()).Return(false).AnyTimes()
	m.awsutils.EXPECT().IsEfaOnlyENI(gomock.Any(), gomock.Any()).Return(false).AnyTimes()
	m.awsutils.EXPECT().TagENI(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	m.awsutils.EXPECT().GetIPv6PrefixesFromEC2(gomock.Any(), gomock.Any()).AnyTimes().Return(eni1.IPv6Prefixes, nil)
	m.awsutils.EXPECT().GetLocalIPv6().Return(primaryIPv6).AnyTimes()
	m.awsutils.EXPECT().RefreshSGIDs(gomock.Any(), gomock.Any(), gomock.Any()).AnyTimes().Return(nil)
	m.awsutils.EXPECT().IsTrunkingCompatible().Return(false).AnyTimes()

	var rules []netlink.Rule
	m.network.EXPECT().GetRuleList(mockContext.enableIPv6).Return(rules, nil).AnyTimes()
	m.network.EXPECT().GetRouteTableNumberForENI(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), true).AnyTimes().Return(0, false, nil)
	m.network.EXPECT().GetExternalServiceCIDRs().Return(nil).AnyTimes()
	m.network.EXPECT().UpdateExternalServiceIpRules(gomock.Any(), gomock.Any()).AnyTimes()
	m.network.EXPECT().SetupENINetwork(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).AnyTimes()

	// Mock subnet exclusion check - primary ENI is excluded
	m.awsutils.EXPECT().IsSubnetExcluded(gomock.Any(), "subnet-excluded").Return(true, nil).AnyTimes()

	// Expect ENI allocation since primary is excluded
	m.awsutils.EXPECT().AllocENI(gomock.Any(), nil, "", 1, defaultNetworkCard).Return(secENIid, nil).AnyTimes()

	secEniMetadata := awsutils.ENIMetadata{
		ENIID:        secENIid,
		MAC:          secMAC,
		DeviceNumber: secDevice,
		SubnetID:     "subnet-included",
		NetworkCard:  defaultNetworkCard,
	}
	m.awsutils.EXPECT().WaitForENIAndIPsAttached(secENIid, 1).Return(secEniMetadata, nil).AnyTimes()
	m.awsutils.EXPECT().IsSubnetExcluded(gomock.Any(), "subnet-included").Return(false, nil).AnyTimes()

	fakeNode := v1.Node{
		TypeMeta:   metav1.TypeMeta{Kind: "Node"},
		ObjectMeta: metav1.ObjectMeta{Name: myNodeName},
		Spec:       v1.NodeSpec{ProviderID: testNodeProviderID},
		Status:     v1.NodeStatus{},
	}
	m.k8sClient.Create(ctx, &fakeNode)
	m.awsutils.EXPECT().InitHyperPodFromProviderID(context.TODO(), testNodeProviderID).Return(nil).Times(1)
	os.Setenv("MY_NODE_NAME", myNodeName)

	err := mockContext.nodeInit(context.TODO())
	assert.NoError(t, err)
}

func TestDsBackingStorePath(t *testing.T) {
	tests := []struct {
		name     string
		envValue string
		want     string
	}{
		{"default path when env not set", "", defaultBackingStorePath},
		{"custom path from env", "/custom/path/ipam.json", "/custom/path/ipam.json"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.envValue != "" {
				os.Setenv(envBackingStorePath, tt.envValue)
				defer os.Unsetenv(envBackingStorePath)
			} else {
				os.Unsetenv(envBackingStorePath)
			}
			assert.Equal(t, tt.want, dsBackingStorePath())
		})
	}
}

func TestGetMinimumIPTarget(t *testing.T) {
	tests := []struct {
		name     string
		envValue string
		want     int
	}{
		{"not set returns default", "", noMinimumIPTarget},
		{"valid positive value", "10", 10},
		{"zero value", "0", 0},
		{"negative value returns default", "-5", noMinimumIPTarget},
		{"invalid string returns default", "invalid", noMinimumIPTarget},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.envValue != "" {
				os.Setenv(envMinimumIPTarget, tt.envValue)
				defer os.Unsetenv(envMinimumIPTarget)
			} else {
				os.Unsetenv(envMinimumIPTarget)
			}
			assert.Equal(t, tt.want, getMinimumIPTarget())
		})
	}
}

func TestDisableLeakedENICleanup(t *testing.T) {
	tests := []struct {
		name         string
		ipv6Enabled  string
		disableClean string
		want         bool
	}{
		{"default returns false", "false", "false", false},
		{"explicitly disabled", "false", "true", true},
		{"ipv6 enabled disables cleanup", "true", "false", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			os.Setenv(envEnableIPv6, tt.ipv6Enabled)
			os.Setenv(envDisableLeakedENICleanup, tt.disableClean)
			defer os.Unsetenv(envEnableIPv6)
			defer os.Unsetenv(envDisableLeakedENICleanup)
			assert.Equal(t, tt.want, disableLeakedENICleanup())
		})
	}
}

func TestEnableMultiNICSupport(t *testing.T) {
	tests := []struct {
		name     string
		envValue string
		want     bool
	}{
		{"default false", "", false},
		{"enabled", "true", true},
		{"disabled", "false", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.envValue != "" {
				os.Setenv(envEnableMultiNICSupport, tt.envValue)
				defer os.Unsetenv(envEnableMultiNICSupport)
			} else {
				os.Unsetenv(envEnableMultiNICSupport)
			}
			assert.Equal(t, tt.want, enableMultiNICSupport())
		})
	}
}

func TestUsePrefixDelegation(t *testing.T) {
	tests := []struct {
		name     string
		envValue string
		want     bool
	}{
		{"default false", "", false},
		{"enabled", "true", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.envValue != "" {
				os.Setenv(envEnableIpv4PrefixDelegation, tt.envValue)
				defer os.Unsetenv(envEnableIpv4PrefixDelegation)
			} else {
				os.Unsetenv(envEnableIpv4PrefixDelegation)
			}
			assert.Equal(t, tt.want, usePrefixDelegation())
		})
	}
}

func TestIsIPv4Enabled(t *testing.T) {
	tests := []struct {
		name     string
		envValue string
		want     bool
	}{
		{"default false", "", false},
		{"enabled", "true", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.envValue != "" {
				os.Setenv(envEnableIPv4, tt.envValue)
				defer os.Unsetenv(envEnableIPv4)
			} else {
				os.Unsetenv(envEnableIPv4)
			}
			assert.Equal(t, tt.want, isIPv4Enabled())
		})
	}
}

func TestIsIPv6Enabled(t *testing.T) {
	tests := []struct {
		name     string
		envValue string
		want     bool
	}{
		{"default false", "", false},
		{"enabled", "true", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.envValue != "" {
				os.Setenv(envEnableIPv6, tt.envValue)
				defer os.Unsetenv(envEnableIPv6)
			} else {
				os.Unsetenv(envEnableIPv6)
			}
			assert.Equal(t, tt.want, isIPv6Enabled())
		})
	}
}

func TestEnableManageUntaggedMode(t *testing.T) {
	tests := []struct {
		name     string
		envValue string
		want     bool
	}{
		{"default true", "", true},
		{"disabled", "false", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.envValue != "" {
				os.Setenv(envManageUntaggedENI, tt.envValue)
				defer os.Unsetenv(envManageUntaggedENI)
			} else {
				os.Unsetenv(envManageUntaggedENI)
			}
			assert.Equal(t, tt.want, enableManageUntaggedMode())
		})
	}
}

func TestEnablePodIPAnnotation(t *testing.T) {
	tests := []struct {
		name     string
		envValue string
		want     bool
	}{
		{"default false", "", false},
		{"enabled", "true", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.envValue != "" {
				os.Setenv(envAnnotatePodIP, tt.envValue)
				defer os.Unsetenv(envAnnotatePodIP)
			} else {
				os.Unsetenv(envAnnotatePodIP)
			}
			assert.Equal(t, tt.want, EnablePodIPAnnotation())
		})
	}
}

func TestEnablePodENI(t *testing.T) {
	tests := []struct {
		name     string
		envValue string
		want     bool
	}{
		{"default false", "", false},
		{"enabled", "true", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.envValue != "" {
				os.Setenv(envEnablePodENI, tt.envValue)
				defer os.Unsetenv(envEnablePodENI)
			} else {
				os.Unsetenv(envEnablePodENI)
			}
			assert.Equal(t, tt.want, EnablePodENI())
		})
	}
}

func TestDisableENIProvisioning(t *testing.T) {
	tests := []struct {
		name        string
		imdsOnly    string
		disableProv string
		want        bool
	}{
		{"default false", "false", "false", false},
		{"imds only mode disables provisioning", "true", "false", true},
		{"explicitly disabled", "false", "true", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			os.Setenv("ENABLE_IMDS_ONLY_MODE", tt.imdsOnly)
			os.Setenv(envDisableENIProvisioning, tt.disableProv)
			defer os.Unsetenv("ENABLE_IMDS_ONLY_MODE")
			defer os.Unsetenv(envDisableENIProvisioning)
			assert.Equal(t, tt.want, disableENIProvisioning())
		})
	}
}

func TestMinMax(t *testing.T) {
	assert.Equal(t, 5, min(5, 10))
	assert.Equal(t, 5, min(10, 5))
	assert.Equal(t, 5, min(5, 5))
	assert.Equal(t, 10, max(5, 10))
	assert.Equal(t, 10, max(10, 5))
	assert.Equal(t, 5, max(5, 5))
}

func TestReconcileCooldownCache_Add(t *testing.T) {
	cache := &ReconcileCooldownCache{cache: make(map[string]time.Time)}
	cidr := "10.0.0.0/24"
	cache.Add(cidr)
	cache.RLock()
	_, exists := cache.cache[cidr]
	cache.RUnlock()
	assert.True(t, exists)
}

func TestReconcileCooldownCache_Remove(t *testing.T) {
	cache := &ReconcileCooldownCache{cache: make(map[string]time.Time)}
	cidr := "10.0.0.0/24"
	cache.Add(cidr)
	cache.Remove(cidr)
	cache.RLock()
	_, exists := cache.cache[cidr]
	cache.RUnlock()
	assert.False(t, exists)
}

func TestReconcileCooldownCache_RecentlyFreed(t *testing.T) {
	cache := &ReconcileCooldownCache{cache: make(map[string]time.Time)}
	cidr := "10.0.0.0/24"
	found, recentlyFreed := cache.RecentlyFreed(cidr)
	assert.False(t, found)
	assert.False(t, recentlyFreed)
	cache.Add(cidr)
	found, recentlyFreed = cache.RecentlyFreed(cidr)
	assert.True(t, found)
	assert.True(t, recentlyFreed)
	cache.Lock()
	cache.cache[cidr] = time.Now().Add(-1 * time.Hour)
	cache.Unlock()
	found, recentlyFreed = cache.RecentlyFreed(cidr)
	assert.True(t, found)
	assert.False(t, recentlyFreed)
}

func TestIPAMContext_SetTerminating(t *testing.T) {
	c := &IPAMContext{}
	assert.False(t, c.isTerminating())
	c.setTerminating()
	assert.True(t, c.isTerminating())
}

func TestIPAMContext_WarmIPTargetsDefined(t *testing.T) {
	tests := []struct {
		name            string
		warmIPTarget    int
		minimumIPTarget int
		want            bool
	}{
		{"both not defined", noWarmIPTarget, noMinimumIPTarget, false},
		{"warmIPTarget defined", 5, noMinimumIPTarget, true},
		{"minimumIPTarget defined", noWarmIPTarget, 10, true},
		{"both defined", 5, 10, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := &IPAMContext{warmIPTarget: tt.warmIPTarget, minimumIPTarget: tt.minimumIPTarget}
			assert.Equal(t, tt.want, c.warmIPTargetsDefined())
		})
	}
}

func TestIPAMContext_WarmPrefixTargetDefined(t *testing.T) {
	tests := []struct {
		name                   string
		warmPrefixTarget       int
		enablePrefixDelegation bool
		want                   bool
	}{
		{"not defined", 0, false, false},
		{"defined with prefix delegation", 1, true, true},
		{"defined without prefix delegation", 1, false, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := &IPAMContext{warmPrefixTarget: tt.warmPrefixTarget, enablePrefixDelegation: tt.enablePrefixDelegation}
			assert.Equal(t, tt.want, c.warmPrefixTargetDefined())
		})
	}
}

func TestContainsInsufficientCIDRsOrSubnetIPs(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want bool
	}{
		{"nil error", nil, false},
		{"InsufficientCidrBlocks error", &smithy.GenericAPIError{Code: "InsufficientCidrBlocks"}, true},
		{"InsufficientFreeAddressesInSubnet error", &smithy.GenericAPIError{Code: "InsufficientFreeAddressesInSubnet"}, true},
		{"other error", &smithy.GenericAPIError{Code: "SomeOtherError"}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, containsInsufficientCIDRsOrSubnetIPs(tt.err))
		})
	}
}

func TestContainsPrivateIPAddressLimitExceededError(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want bool
	}{
		{"nil error", nil, false},
		{"PrivateIpAddressLimitExceeded error", &smithy.GenericAPIError{Code: "PrivateIpAddressLimitExceeded"}, true},
		{"other error", &smithy.GenericAPIError{Code: "SomeOtherError"}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, containsPrivateIPAddressLimitExceededError(tt.err))
		})
	}
}

// TestSetupENI_HyperPod_SubnetNotFound verifies that on HyperPod nodes where the ENI's
// subnet cannot be resolved by DescribeSubnets (cross-account topology), setupENI still
// correctly records primaryIP for the ENI. This prevents the reconcile path from later
// adding the primary IP to the pod IP pool.
func TestSetupENI_HyperPod_SubnetNotFound(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()

	mockContext := &IPAMContext{
		awsClient:          m.awsutils,
		networkClient:      m.network,
		primaryIP:          make(map[string]string),
		terminating:        int32(0),
		maxENI:             4,
		numNetworkCards:    1,
		enableIPv4:         true,
		useSubnetDiscovery: true,
	}
	mockContext.dataStoreAccess = testDatastore()

	primary := true
	notPrimary := false
	testAddr1 := ipaddr01
	testAddr2 := ipaddr02
	primaryENIMetadata := awsutils.ENIMetadata{
		ENIID:          primaryENIid,
		MAC:            primaryMAC,
		DeviceNumber:   primaryDevice,
		SubnetIPv4CIDR: primarySubnet,
		SubnetID:       "subnet-hyperpod-cross-account",
		NetworkCard:    defaultNetworkCard,
		IPv4Addresses: []ec2types.NetworkInterfacePrivateIpAddress{
			{PrivateIpAddress: &testAddr1, Primary: &primary},
			{PrivateIpAddress: &testAddr2, Primary: &notPrimary},
		},
	}

	m.awsutils.EXPECT().GetPrimaryENI().Return(primaryENIid).AnyTimes()
	m.network.EXPECT().GetRouteTableNumberForENI(defaultNetworkCard, gomock.Any(), primaryDevice, mockContext.maxENI, false).Times(1)
	// Simulate HyperPod: subnet not found in VPC returns not excluded, no error
	m.awsutils.EXPECT().IsSubnetExcluded(gomock.Any(), "subnet-hyperpod-cross-account").Return(false, nil)

	err := mockContext.setupENI(context.Background(), primaryENIMetadata.ENIID, primaryENIMetadata, false, false)
	assert.NoError(t, err)

	// The critical assertion: primaryIP must be recorded even when subnet can't be resolved
	assert.Equal(t, ipaddr01, mockContext.primaryIP[primaryENIid])
	assert.Equal(t, 1, len(mockContext.primaryIP))
}

// TestSetupENI_HyperPod_SubnetDiscoveryError verifies that when IsSubnetExcluded errors
// (e.g., DescribeSubnets throttled), setupENI fails open: it logs a warning and completes
// setup rather than aborting and leaving a half-configured ENI.
func TestSetupENI_HyperPod_SubnetDiscoveryError(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()

	mockContext := &IPAMContext{
		awsClient:          m.awsutils,
		networkClient:      m.network,
		primaryIP:          make(map[string]string),
		terminating:        int32(0),
		maxENI:             4,
		numNetworkCards:    1,
		enableIPv4:         true,
		useSubnetDiscovery: true,
	}
	mockContext.dataStoreAccess = testDatastore()

	primary := true
	notPrimary := false
	testAddr1 := ipaddr01
	testAddr2 := ipaddr02
	primaryENIMetadata := awsutils.ENIMetadata{
		ENIID:          primaryENIid,
		MAC:            primaryMAC,
		DeviceNumber:   primaryDevice,
		SubnetIPv4CIDR: primarySubnet,
		SubnetID:       "subnet-unreachable",
		NetworkCard:    defaultNetworkCard,
		IPv4Addresses: []ec2types.NetworkInterfacePrivateIpAddress{
			{PrivateIpAddress: &testAddr1, Primary: &primary},
			{PrivateIpAddress: &testAddr2, Primary: &notPrimary},
		},
	}

	m.awsutils.EXPECT().GetPrimaryENI().Return(primaryENIid).AnyTimes()
	m.network.EXPECT().GetRouteTableNumberForENI(defaultNetworkCard, gomock.Any(), primaryDevice, mockContext.maxENI, false).Times(1)
	// Simulate subnet discovery API failure
	m.awsutils.EXPECT().IsSubnetExcluded(gomock.Any(), "subnet-unreachable").Return(false, errors.New("API error"))

	err := mockContext.setupENI(context.Background(), primaryENIMetadata.ENIID, primaryENIMetadata, false, false)
	assert.NoError(t, err)
	assert.Equal(t, ipaddr01, mockContext.primaryIP[primaryENIid])
	assert.False(t, mockContext.dataStoreAccess.GetDataStore(defaultNetworkCard).IsENIExcludedForPodIPs(primaryENIid))
}

// TestReconcile_HyperPod_PrimaryIPSkipped verifies that the reconcile path correctly
// skips the primary IP when c.primaryIP[eni] is properly set. This is the end-to-end
// scenario for HyperPod: after setupENI records the primary IP (even with subnet
// excluded), the reconcile path must not add it to the datastore.
func TestReconcile_HyperPod_PrimaryIPSkipped(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()
	ctx := context.Background()

	mockContext := &IPAMContext{
		awsClient:       m.awsutils,
		networkClient:   m.network,
		primaryIP:       make(map[string]string),
		terminating:     int32(0),
		numNetworkCards: 1,
	}
	mockContext.reconcileCooldownCache.cache = make(map[string]time.Time)
	mockContext.dataStoreAccess = testDatastore()

	// Set up the datastore with the ENI registered
	_ = mockContext.dataStoreAccess.GetDataStore(defaultNetworkCard).AddENI(primaryENIid, primaryDevice, true, false, false, 0, "")

	// Simulate HyperPod fix: primaryIP is correctly recorded
	mockContext.primaryIP[primaryENIid] = ipaddr01

	// Add a secondary IP to the datastore (normal operation)
	secondaryIP := net.IPNet{IP: net.ParseIP(ipaddr02), Mask: net.IPv4Mask(255, 255, 255, 255)}
	_ = mockContext.dataStoreAccess.GetDataStore(defaultNetworkCard).AddIPv4CidrToStore(primaryENIid, secondaryIP, false)

	// IMDS returns both primary and secondary IPs for the ENI
	primary := true
	notPrimary := false
	testAddr1 := ipaddr01
	testAddr2 := ipaddr02
	attachedIPs := []ec2types.NetworkInterfacePrivateIpAddress{
		{PrivateIpAddress: &testAddr1, Primary: &primary},
		{PrivateIpAddress: &testAddr2, Primary: &notPrimary},
	}

	// Run the reconcile function
	seenIPs := mockContext.verifyAndAddIPsToDatastore(ctx, primaryENIid, attachedIPs, false, defaultNetworkCard)

	// Primary IP should NOT be in seenIPs (it was skipped)
	assert.False(t, seenIPs[ipaddr01], "Primary IP should be skipped during reconcile")
	// Secondary IP should be in seenIPs
	assert.True(t, seenIPs[ipaddr02], "Secondary IP should be seen during reconcile")

	// Verify datastore only has the secondary IP, not the primary
	curENIs := mockContext.dataStoreAccess.GetDataStore(defaultNetworkCard).GetENIInfos()
	assert.Equal(t, 1, curENIs.TotalIPs, "Only secondary IP should be in the datastore")
}

// TestReconcile_HyperPod_PrimaryIPNotSet_WithoutFix simulates the pre-fix behavior
// where primaryIP was empty due to setupENI failing before recording it. Without the
// fix, the reconcile path would add the primary IP to the pool. This test documents
// the bug behavior and verifies the fix prevents it.
func TestReconcile_HyperPod_PrimaryIPNotSet_WithoutFix(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()
	ctx := context.Background()

	mockContext := &IPAMContext{
		awsClient:       m.awsutils,
		networkClient:   m.network,
		primaryIP:       make(map[string]string),
		terminating:     int32(0),
		numNetworkCards: 1,
	}
	mockContext.reconcileCooldownCache.cache = make(map[string]time.Time)
	mockContext.dataStoreAccess = testDatastore()

	// Set up the datastore with the ENI registered
	_ = mockContext.dataStoreAccess.GetDataStore(defaultNetworkCard).AddENI(primaryENIid, primaryDevice, true, false, false, 0, "")

	// Simulate the BUG scenario: primaryIP is NOT set (empty string)
	// This happened pre-fix when setupENI returned error before recording primaryIP
	// mockContext.primaryIP[primaryENIid] is intentionally NOT set

	// IMDS returns both primary and secondary IPs
	primary := true
	notPrimary := false
	testAddr1 := ipaddr01
	testAddr2 := ipaddr02
	attachedIPs := []ec2types.NetworkInterfacePrivateIpAddress{
		{PrivateIpAddress: &testAddr1, Primary: &primary},
		{PrivateIpAddress: &testAddr2, Primary: &notPrimary},
	}

	// Run reconcile - with primaryIP[eni] == "", the string comparison
	// `strPrivateIPv4 == c.primaryIP[eni]` won't match for "10.10.10.11"
	seenIPs := mockContext.verifyAndAddIPsToDatastore(ctx, primaryENIid, attachedIPs, false, defaultNetworkCard)

	// Without primaryIP set, BOTH IPs get added (this is the bug the fix prevents)
	assert.True(t, seenIPs[ipaddr01], "Without primaryIP set, primary IP is incorrectly treated as a regular IP")
	assert.True(t, seenIPs[ipaddr02])

	// This documents the bug: TotalIPs is 2 (primary + secondary) instead of 1
	curENIs := mockContext.dataStoreAccess.GetDataStore(defaultNetworkCard).GetENIInfos()
	assert.Equal(t, 2, curENIs.TotalIPs, "Bug: primary IP was added to pool because primaryIP map was empty")
}

func TestIPAMContext_InInsufficientCidrCoolingPeriod(t *testing.T) {
	tests := []struct {
		name                      string
		lastInsufficientCidrError time.Time
		want                      bool
	}{
		{"no previous error", time.Time{}, false},
		{"recent error within cooling period", time.Now().Add(-30 * time.Second), true},
		{"old error outside cooling period", time.Now().Add(-2 * time.Minute), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := &IPAMContext{lastInsufficientCidrError: tt.lastInsufficientCidrError}
			assert.Equal(t, tt.want, c.inInsufficientCidrCoolingPeriod())
		})
	}
}

// With subnet discovery, an unfilled ENI whose subnet is exhausted is skipped so that a new ENI can be
// tried in another subnet. If that ENI allocation also fails, ipamd must enter the InsufficientCidr
// cooldown instead of retrying both EC2 calls on every pool-check tick.
func TestIncreaseDatastorePoolSubnetDiscoveryENIFailureStartsCooldown(t *testing.T) {
	tests := []struct {
		name                   string
		enablePrefixDelegation bool
		firstAllocCount        int
		eniAllocCount          int
	}{
		{"secondary IP mode", false, 14, 14},
		{"prefix delegation", true, 1, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := setup(t)
			defer m.ctrl.Finish()
			ctx := context.Background()

			ds := testDatastore()
			if tt.enablePrefixDelegation {
				ds = testDatastorewithPrefix()
			}
			_ = ds.GetDataStore(defaultNetworkCard).AddENI(primaryENIid, primaryDevice, true, false, false, networkutils.CalculateRouteTableId(primaryDevice, 0), "")

			mockContext := &IPAMContext{
				awsClient:              m.awsutils,
				k8sClient:              m.k8sClient,
				maxIPsPerENI:           14,
				maxPrefixesPerENI:      16,
				maxENI:                 4,
				warmENITarget:          1,
				warmPrefixTarget:       1,
				dataStoreAccess:        ds,
				networkClient:          m.network,
				useSubnetDiscovery:     true,
				enablePrefixDelegation: tt.enablePrefixDelegation,
				primaryIP:              make(map[string]string),
				terminating:            int32(0),
				unmanagedENI:           []int{0},
			}

			m.awsutils.EXPECT().IsTrunkingCompatible().Return(false).AnyTimes()
			insufficientErr := &smithy.GenericAPIError{Code: INSUFFICIENT_CIDR_BLOCKS, Message: "no free CIDR blocks", Fault: smithy.FaultClient}
			m.awsutils.EXPECT().AllocIPAddresses(gomock.Any(), primaryENIid, tt.firstAllocCount).Return(nil, insufficientErr)
			m.awsutils.EXPECT().AllocIPAddresses(gomock.Any(), primaryENIid, 1).Return(nil, insufficientErr)
			m.awsutils.EXPECT().AllocENI(gomock.Any(), nil, "", tt.eniAllocCount, defaultNetworkCard).Return("", &smithy.GenericAPIError{
				Code:    "InvalidParameterValue",
				Message: "There aren't sufficient free Ipv4 addresses or prefixes",
				Fault:   smithy.FaultClient,
			})

			assert.NoError(t, mockContext.increaseDatastorePool(ctx, defaultNetworkCard))
			assert.True(t, mockContext.inInsufficientCidrCoolingPeriod(), "cooldown should start when both the unfilled ENI and a new ENI fail")

			// Within the cooldown the next tick must not call EC2 again; gomock fails on any unexpected call.
			assert.NoError(t, mockContext.increaseDatastorePool(ctx, defaultNetworkCard))
		})
	}
}

func newIPv6TestContext(m *testMocks) *IPAMContext {
	ds := testDatastorewithPrefix()
	_ = ds.GetDataStore(defaultNetworkCard).AddENI(primaryENIid, primaryDevice, true, false, false, networkutils.CalculateRouteTableId(primaryDevice, 0), "")
	return &IPAMContext{
		awsClient:       m.awsutils,
		networkClient:   m.network,
		dataStoreAccess: ds,
		enableIPv6:      true,
		enableIPv4:      false,
	}
}

func TestTryIPv6DatastoreSelfHeal_HappyPath(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()

	c := newIPv6TestContext(m)
	m.awsutils.EXPECT().GetIPv6PrefixesFromEC2(gomock.Any(), primaryENIid).Return([]ec2types.Ipv6PrefixSpecification{}, nil)
	prefix := "2001:db8::/80"
	m.awsutils.EXPECT().AllocIPv6Prefixes(gomock.Any(), primaryENIid).Return([]*string{&prefix}, nil)

	c.tryIPv6DatastoreSelfHeal(context.Background())
}

func TestTryIPv6DatastoreSelfHeal_NoENIInDatastore(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()

	c := &IPAMContext{
		awsClient:       m.awsutils,
		networkClient:   m.network,
		dataStoreAccess: testDatastorewithPrefix(),
		enableIPv6:      true,
		enableIPv4:      false,
	}

	c.tryIPv6DatastoreSelfHeal(context.Background())
}

func TestTryIPv6DatastoreSelfHeal_AllocError(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()

	c := newIPv6TestContext(m)
	m.awsutils.EXPECT().GetIPv6PrefixesFromEC2(gomock.Any(), primaryENIid).Return([]ec2types.Ipv6PrefixSpecification{}, nil)
	m.awsutils.EXPECT().AllocIPv6Prefixes(gomock.Any(), primaryENIid).Return(nil, assert.AnError)

	c.tryIPv6DatastoreSelfHeal(context.Background())
}

func TestTryIPv6DatastoreSelfHeal_SkipsWhenPrefixAttached(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()

	c := newIPv6TestContext(m)
	ds := c.dataStoreAccess.GetDataStore(defaultNetworkCard)
	_, ipnet, _ := net.ParseCIDR("2001:db8::/80")
	_ = ds.AddIPv6CidrToStore(primaryENIid, *ipnet, true)

	c.tryIPv6DatastoreSelfHeal(context.Background())
}

func TestTryIPv6DatastoreSelfHeal_SkipsTrunkENI(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()

	c := newIPv6TestContext(m)
	ds := c.dataStoreAccess.GetDataStore(defaultNetworkCard)
	// A trunk ENI in the datastore must never be touched by self-heal.
	// No EC2 mock expectations are set for secENIid, so a call against it fails the test.
	assert.NoError(t, ds.AddENI(secENIid, secDevice, false, true, false, networkutils.CalculateRouteTableId(secDevice, 0), ""))

	m.awsutils.EXPECT().GetIPv6PrefixesFromEC2(gomock.Any(), primaryENIid).Return([]ec2types.Ipv6PrefixSpecification{}, nil)
	prefix := "2001:db8::/80"
	m.awsutils.EXPECT().AllocIPv6Prefixes(gomock.Any(), primaryENIid).Return([]*string{&prefix}, nil)

	c.tryIPv6DatastoreSelfHeal(context.Background())
}

func TestTryIPv6DatastoreSelfHeal_CustomNetworkingSkipsPrimary(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()

	c := newIPv6TestContext(m)
	c.useCustomNetworking = true
	ds := c.dataStoreAccess.GetDataStore(defaultNetworkCard)
	// With custom networking, eth0 (primary) is not used for pod IPs, so self-heal
	// must target the secondary ENI instead. No mock expectations on primaryENIid.
	assert.NoError(t, ds.AddENI(secENIid, secDevice, false, false, false, networkutils.CalculateRouteTableId(secDevice, 0), ""))

	m.awsutils.EXPECT().GetIPv6PrefixesFromEC2(gomock.Any(), secENIid).Return([]ec2types.Ipv6PrefixSpecification{}, nil)
	prefix := "2001:db8::/80"
	m.awsutils.EXPECT().AllocIPv6Prefixes(gomock.Any(), secENIid).Return([]*string{&prefix}, nil)

	c.tryIPv6DatastoreSelfHeal(context.Background())
}

func TestTryIPv6DatastoreSelfHeal_SkipsExcludedENI(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()

	c := newIPv6TestContext(m)
	ds := c.dataStoreAccess.GetDataStore(defaultNetworkCard)
	// An ENI excluded from pod IPs must never be touched.
	assert.NoError(t, ds.AddENI(secENIid, secDevice, false, false, false, networkutils.CalculateRouteTableId(secDevice, 0), ""))
	assert.NoError(t, ds.SetENIExcludedForPodIPs(secENIid, true))

	m.awsutils.EXPECT().GetIPv6PrefixesFromEC2(gomock.Any(), primaryENIid).Return([]ec2types.Ipv6PrefixSpecification{}, nil)
	prefix := "2001:db8::/80"
	m.awsutils.EXPECT().AllocIPv6Prefixes(gomock.Any(), primaryENIid).Return([]*string{&prefix}, nil)

	c.tryIPv6DatastoreSelfHeal(context.Background())
}

func hyperPodTestContext(m *testMocks, maxENI int, numNetworkCards int) *IPAMContext {
	dataStores := make([]*datastore.DataStore, numNetworkCards)
	for i := range dataStores {
		dataStores[i] = datastore.NewDataStore(log, datastore.NewTestCheckpoint(datastore.CheckpointData{Version: datastore.CheckpointFormatVersion}), false, i)
	}
	return &IPAMContext{
		awsClient:       m.awsutils,
		dataStoreAccess: &datastore.DataStoreAccess{DataStores: dataStores},
		maxENI:          maxENI,
		unmanagedENI:    make([]int, numNetworkCards),
		numNetworkCards: numNetworkCards,
	}
}

// TestHasRoomForEniHyperPodReservedSlot verifies that the HyperPod-owned ENI at device index 0, which is not in the
// datastore, is subtracted from the ENI limit on network card 0 (e.g. ml.c5.xlarge: maxENI=4, 3 visible ENIs).
func TestHasRoomForEniHyperPodReservedSlot(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()
	m.awsutils.EXPECT().IsTrunkingCompatible().Return(false).AnyTimes()

	c := hyperPodTestContext(m, 4, 1)
	ds := c.dataStoreAccess.GetDataStore(DefaultNetworkCardIndex)
	for i := 1; i <= 2; i++ {
		assert.NoError(t, ds.AddENI(fmt.Sprintf("eni-%d", i), i, i == 1, false, false, networkutils.CalculateRouteTableId(i, 0), ""))
	}

	m.isHyperPod = true
	assert.True(t, c.hasRoomForEni(DefaultNetworkCardIndex), "2 of 3 usable slots used")

	assert.NoError(t, ds.AddENI("eni-3", 3, false, false, false, networkutils.CalculateRouteTableId(3, 0), ""))
	assert.False(t, c.hasRoomForEni(DefaultNetworkCardIndex), "all 3 usable slots used")

	m.isHyperPod = false
	assert.True(t, c.hasRoomForEni(DefaultNetworkCardIndex), "no reserved slot on non-HyperPod nodes")
}

// TestHasRoomForEniHyperPodSingleSlotNetworkCard covers instance types such as p5.48xlarge with 2 ENIs on network
// card 0, where HyperPod leaves room for only the ENI the node already has.
func TestHasRoomForEniHyperPodSingleSlotNetworkCard(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()
	m.awsutils.EXPECT().IsTrunkingCompatible().Return(false).AnyTimes()
	m.isHyperPod = true

	c := hyperPodTestContext(m, 2, 1)
	assert.NoError(t, c.dataStoreAccess.GetDataStore(DefaultNetworkCardIndex).AddENI("eni-1", 1, true, false, false, networkutils.CalculateRouteTableId(1, 0), ""))
	assert.False(t, c.hasRoomForEni(DefaultNetworkCardIndex))
}

// TestHasRoomForEniHyperPodNonDefaultNetworkCard verifies that HyperPod nodes never allocate ENIs on network cards
// other than 0, since AttachClusterNodeNetworkInterface always attaches to network card 0.
func TestHasRoomForEniHyperPodNonDefaultNetworkCard(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()
	m.awsutils.EXPECT().IsTrunkingCompatible().Return(false).AnyTimes()

	c := hyperPodTestContext(m, 2, 2)
	assert.True(t, c.hasRoomForEni(1))

	m.isHyperPod = true
	assert.False(t, c.hasRoomForEni(1))
}

// TestMarkUnmanagedNetworkCardsHyperPod verifies that HyperPod nodes only manage network card 0, even with
// ENABLE_MULTI_NIC set.
// TestInitHyperPodDisablesMultiNIC verifies that HyperPod nodes, where SageMaker only attaches ENIs to network card 0,
// turn off multi-NIC support for every reader of enableMultiNICSupport and only manage network card 0.
func TestInitHyperPodDisablesMultiNIC(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()
	m.awsutils.EXPECT().InitHyperPodFromProviderID(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	m.awsutils.EXPECT().SetUnmanagedNetworkCards(gomock.Any()).AnyTimes()
	m.awsutils.EXPECT().IsUnmanagedENI(gomock.Any()).Return(false).AnyTimes()
	efaOnly := make([]string, 3)
	enisByCard := [][]string{{"eni-0"}, {"eni-1"}, {"eni-2"}}

	c := hyperPodTestContext(m, 2, 3)
	c.enableMultiNICSupport = true
	assert.NoError(t, c.initHyperPod(context.Background(), "aws:///us-west-2a/i-0abc123def4567890"))
	assert.True(t, c.enableMultiNICSupport)
	assert.Equal(t, []bool{false, false, false}, c.markUnmanagedNetworkCards(efaOnly, enisByCard))

	m.isHyperPod = true
	c = hyperPodTestContext(m, 2, 3)
	c.enableMultiNICSupport = true
	assert.NoError(t, c.initHyperPod(context.Background(), "aws:///us-west-2a/sagemaker/cluster/hyperpod-abc-i-0abc123def4567890"))
	assert.False(t, c.enableMultiNICSupport)
	assert.Equal(t, []bool{false, true, true}, c.markUnmanagedNetworkCards(efaOnly, enisByCard))
}

func unfilledDemandContext(t *testing.T, m *testMocks) *IPAMContext {
	t.Helper()
	c := &IPAMContext{
		awsClient:       m.awsutils,
		networkClient:   m.network,
		primaryIP:       make(map[string]string),
		dataStoreAccess: testDatastore(),
		maxIPsPerENI:    14,
		maxENI:          4,
		warmENITarget:   defaultWarmENITarget,
		maxPods:         110,
		numNetworkCards: 1,
	}
	ds := c.dataStoreAccess.GetDataStore(defaultNetworkCard)
	assert.NoError(t, ds.AddENI(primaryENIid, primaryDevice, true, false, false, networkutils.CalculateRouteTableId(primaryDevice, 0), ""))
	return c
}

func TestUnfilledDemandIsKeyedOnThePodNotTheSandbox(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()

	c := unfilledDemandContext(t, m)
	for i := 0; i < 50; i++ {
		c.recordUnfilledDemand(defaultNetworkCard, unfilledDemandKey("default", "pod-a", fmt.Sprintf("sandbox-%d", i)))
	}
	assert.Equal(t, 1, c.unfilledDemandCount(defaultNetworkCard),
		"kubelet retries with a fresh sandbox, so repeated attempts by one pod are one unit of demand")

	c.recordUnfilledDemand(defaultNetworkCard, unfilledDemandKey("other", "pod-a", "sandbox-x"))
	assert.Equal(t, 2, c.unfilledDemandCount(defaultNetworkCard), "the namespace is part of the identity")

	c.recordUnfilledDemand(defaultNetworkCard, unfilledDemandKey("", "", "sandbox-y"))
	assert.Equal(t, 3, c.unfilledDemandCount(defaultNetworkCard), "an unnamed pod falls back to the sandbox")
}

func TestUnfilledDemandExpires(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()

	c := unfilledDemandContext(t, m)
	c.recordUnfilledDemand(defaultNetworkCard, "default/stale")
	c.recordUnfilledDemand(defaultNetworkCard, "default/fresh")
	c.unfilledDemand[defaultNetworkCard]["default/stale"] = time.Now().Add(-unfilledDemandTTL - time.Second)

	assert.Equal(t, 1, c.unfilledDemandCount(defaultNetworkCard),
		"a pod that stopped retrying stops counting, so a deleted pending pod cannot pin the pool open")
}

func TestUnfilledDemandIsPerNetworkCard(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()

	c := unfilledDemandContext(t, m)
	c.recordUnfilledDemand(defaultNetworkCard, "default/pod-a")
	c.recordUnfilledDemand(1, "default/pod-a")
	assert.Equal(t, 1, c.unfilledDemandCount(defaultNetworkCard))
	assert.Equal(t, 1, c.unfilledDemandCount(1))

	c.clearUnfilledDemand("default/pod-a")
	assert.Equal(t, 0, c.unfilledDemandCount(defaultNetworkCard))
	assert.Equal(t, 0, c.unfilledDemandCount(1), "a pod served by one card is no longer demand on any card")
}

func waitingPods(c *IPAMContext, networkCard int, n int) {
	for i := 0; i < n; i++ {
		c.recordUnfilledDemand(networkCard, fmt.Sprintf("default/pod-%d", i))
	}
}

func demandContext(m *testMocks, pd bool, wit int, mit int) *IPAMContext {
	c := &IPAMContext{
		awsClient:              m.awsutils,
		networkClient:          m.network,
		primaryIP:              make(map[string]string),
		enablePrefixDelegation: pd,
		maxIPsPerENI:           14,
		maxPrefixesPerENI:      1,
		maxENI:                 4,
		warmENITarget:          defaultWarmENITarget,
		warmIPTarget:           wit,
		minimumIPTarget:        mit,
		warmPrefixTarget:       defaultWarmPrefixTarget,
		maxPods:                110,
		numNetworkCards:        1,
	}
	if pd {
		c.dataStoreAccess = testDatastorewithPrefix()
		c.maxIPsPerENI = 16
	} else {
		c.dataStoreAccess = testDatastore()
	}
	return c
}

func coolingAddresses(t *testing.T, c *IPAMContext, n int) *datastore.DataStore {
	t.Helper()
	ds := c.dataStoreAccess.GetDataStore(defaultNetworkCard)
	assert.NoError(t, ds.AddENI(primaryENIid, primaryDevice, true, false, false, networkutils.CalculateRouteTableId(primaryDevice, 0), ""))
	for i := 1; i <= n; i++ {
		assert.NoError(t, ds.AddIPv4CidrToStore(primaryENIid, net.IPNet{
			IP: net.ParseIP(fmt.Sprintf("10.40.0.%d", i)), Mask: net.CIDRMask(32, 32),
		}, false))
	}
	for i := 1; i <= n; i++ {
		key := datastore.IPAMKey{NetworkName: "net0", ContainerID: fmt.Sprintf("cool-%d", i), IfName: "eth0"}
		_, _, _, err := ds.AssignPodIPv4Address(key, datastore.IPAMMetadata{K8SPodNamespace: "default", K8SPodName: fmt.Sprintf("gone-%d", i)})
		assert.NoError(t, err)
		_, _, _, _, _, err = ds.UnassignPodIPAddress(key)
		assert.NoError(t, err)
	}
	return ds
}

func TestUnfilledDemandRaisesShortInEveryWarmTargetConfiguration(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()

	cases := []struct {
		name             string
		prefixDelegation bool
		warmIPTarget     int
		minimumIPTarget  int
		demand           int
		wantShort        int
		wantEnabled      bool
	}{
		{"a warm target below the demand is raised to the demand", false, 2, 0, 4, 4, true},
		{"a warm target above the demand is left alone", false, 9, 0, 4, 9, true},
		{"a minimum only configuration is raised to the demand", false, 0, 3, 4, 4, true},
		{"rank 1 stays inactive when no IP target is set", false, 0, 0, 4, 0, false},
		{"a warm target of sixteen in prefix mode still pulls one prefix", true, 16, 0, 4, 1, true},
		{"a warm target of thirty two in prefix mode pulls two prefixes", true, 32, 0, 4, 2, true},
		{"zero demand leaves a configuration at its stock shortfall", false, 2, 0, 0, 2, true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := demandContext(m, tc.prefixDelegation, tc.warmIPTarget, tc.minimumIPTarget)
			waitingPods(c, defaultNetworkCard, tc.demand)
			short, _, enabled := c.datastoreTargetState(nil, defaultNetworkCard)
			assert.Equal(t, tc.wantEnabled, enabled)
			assert.Equal(t, tc.wantShort, short)
		})
	}
}

func TestDemandAndTheWarmTargetCombineAsAMaxNotASum(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()

	for _, tc := range []struct{ warmIPTarget, demand, wantShort int }{
		{5, 0, 5}, {5, 3, 5}, {3, 5, 5}, {5, 5, 5}, {2, 7, 7},
	} {
		c := demandContext(m, false, tc.warmIPTarget, 0)
		waitingPods(c, defaultNetworkCard, tc.demand)
		short, _, _ := c.datastoreTargetState(nil, defaultNetworkCard)
		assert.Equal(t, tc.wantShort, short,
			"warm target %d with %d waiting must be the max, a sum would ask for %d",
			tc.warmIPTarget, tc.demand, tc.warmIPTarget+tc.demand)
	}
}

func TestCoolingAddressesDoNotHideAWaitingPod(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()

	for _, tc := range []struct {
		name         string
		warmIPTarget int
	}{
		{"the default configuration with no warm target set", 0},
		{"WARM_IP_TARGET of one", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := demandContext(m, false, tc.warmIPTarget, 0)
			ds := coolingAddresses(t, c, 14)
			stats := ds.GetIPStats(ipV4AddrFamily)
			assert.Equal(t, 14, stats.TotalIPs)
			assert.Equal(t, 14, stats.CooldownIPs)
			assert.Equal(t, 14, stats.AvailableAddresses(), "the stock accounting counts every cooling address")
			assert.Equal(t, 0, stats.AssignableAddresses(), "none of them can be assigned to a pod")

			assert.False(t, c.isDatastorePoolTooLow()[defaultNetworkCard].IsLow,
				"with nothing waiting the node must not grow, that is upstream 1451")

			waitingPods(c, defaultNetworkCard, 1)
			assert.True(t, c.isDatastorePoolTooLow()[defaultNetworkCard].IsLow,
				"one refused pod with no assignable address is an unambiguous shortfall")

			if tc.warmIPTarget == noWarmIPTarget {
				assert.Equal(t, 14, c.GetENIResourcesToAllocate(defaultNetworkCard),
					"the default path still asks for a full ENI of addresses, demand does not switch it to rank 1 sizing")
			}
		})
	}
}

func TestCoolingPrefixesDoNotHideAWaitingPod(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()

	{
		c := demandContext(m, true, 0, 0)
		ds := c.dataStoreAccess.GetDataStore(defaultNetworkCard)
		assert.NoError(t, ds.AddENI(primaryENIid, primaryDevice, true, false, false, networkutils.CalculateRouteTableId(primaryDevice, 0), ""))
		_, prefix, err := net.ParseCIDR("10.41.0.0/28")
		assert.NoError(t, err)
		assert.NoError(t, ds.AddIPv4CidrToStore(primaryENIid, *prefix, true))
		for i := 1; i <= 16; i++ {
			key := datastore.IPAMKey{NetworkName: "net0", ContainerID: fmt.Sprintf("pcool-%d", i), IfName: "eth0"}
			_, _, _, err := ds.AssignPodIPv4Address(key, datastore.IPAMMetadata{K8SPodNamespace: "default", K8SPodName: fmt.Sprintf("pgone-%d", i)})
			assert.NoError(t, err)
			_, _, _, _, _, err = ds.UnassignPodIPAddress(key)
			assert.NoError(t, err)
		}
		stats := ds.GetIPStats(ipV4AddrFamily)
		assert.Equal(t, 16, stats.CooldownIPs)
		assert.Equal(t, 0, stats.AssignableAddresses())

		assert.False(t, c.isDatastorePoolTooLow()[defaultNetworkCard].IsLow,
			"a churned but idle prefix must not pull another one")

		waitingPods(c, defaultNetworkCard, 1)
		assert.True(t, c.isDatastorePoolTooLow()[defaultNetworkCard].IsLow,
			"one refused pod with every address cooling must grow")
	}
}

func TestPrefixModeGrowsWholePrefixesForWaitingPods(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()

	_, numIPsPerPrefix, _ := datastore.GetPrefixDelegationDefaults()
	assert.Equal(t, 16, numIPsPerPrefix, "the quantum is what makes one waiting pod cost a whole /28")

	for _, tc := range []struct{ demand, wantPrefixes int }{
		{0, 1}, {1, 1}, {15, 1}, {16, 1}, {17, 2}, {32, 2}, {33, 3},
	} {
		c := demandContext(m, true, numIPsPerPrefix, 0)
		waitingPods(c, defaultNetworkCard, tc.demand)
		short, _, enabled := c.datastoreTargetState(nil, defaultNetworkCard)
		assert.True(t, enabled)
		assert.Equal(t, tc.wantPrefixes, short, "demand %d", tc.demand)
		assert.Equal(t, max(1, tc.wantPrefixes), c.getPrefixesNeeded(defaultNetworkCard), "demand %d", tc.demand)
	}
}

func TestGrowingForWaitingPodsReleasesOnceTheyAreServed(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()

	c := demandContext(m, false, 0, 2)
	ds := coolingAddresses(t, c, 14)
	waitingPods(c, defaultNetworkCard, 2)

	short, over, _ := c.datastoreTargetState(nil, defaultNetworkCard)
	assert.Equal(t, 2, short, "two refused pods against fourteen cooling addresses is a shortfall of two")
	assert.Equal(t, 0, over)

	for i := 15; i <= 16; i++ {
		assert.NoError(t, ds.AddIPv4CidrToStore(primaryENIid, net.IPNet{
			IP: net.ParseIP(fmt.Sprintf("10.40.0.%d", i)), Mask: net.CIDRMask(32, 32),
		}, false))
	}
	short, over, _ = c.datastoreTargetState(nil, defaultNetworkCard)
	assert.Equal(t, 0, short, "the demand is filled, so a second allocation is not requested")
	assert.Equal(t, 0, over, "the two new addresses are earmarked for the waiting pods")

	for i := 0; i < 2; i++ {
		c.clearUnfilledDemand(fmt.Sprintf("default/pod-%d", i))
	}
	short, over, _ = c.datastoreTargetState(nil, defaultNetworkCard)
	assert.Equal(t, 0, short)
	assert.Equal(t, 2, over, "the surplus is offered for release once the waiting pods are served")
}

func TestTryFreeENIHoldsTheENIThatWaitingPodsNeed(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()

	c := demandContext(m, false, 1, 0)
	ds := c.dataStoreAccess.GetDataStore(defaultNetworkCard)
	assert.NoError(t, ds.AddENI(secENIid, secDevice, false, false, false, networkutils.CalculateRouteTableId(secDevice, 0), ""))
	for i := 1; i <= 14; i++ {
		assert.NoError(t, ds.AddIPv4CidrToStore(secENIid, net.IPNet{
			IP: net.ParseIP(fmt.Sprintf("10.20.0.%d", i)), Mask: net.CIDRMask(32, 32),
		}, false))
	}

	stats := ds.GetIPStats(ipV4AddrFamily)
	assert.Equal(t, 14, stats.AvailableAddresses())
	assert.Equal(t, 1, c.demandSizedWarmIPTarget(c.warmIPTarget, defaultNetworkCard))
	_, over, _ := c.datastoreTargetState(stats, defaultNetworkCard)
	assert.Equal(t, 13, over, "with nothing waiting, everything above the warm target is offered for release")

	waitingPods(c, defaultNetworkCard, 2)
	assert.Equal(t, 2, c.demandSizedWarmIPTarget(c.warmIPTarget, defaultNetworkCard),
		"tryFreeENI must pass the waiting-pod count, or getDeletableENI treats the ENI as spare")
	_, over, _ = c.datastoreTargetState(stats, defaultNetworkCard)
	assert.Equal(t, 12, over, "two of the fourteen are earmarked for the waiting pods")
	assert.Equal(t, "", ds.RemoveUnusedENIFromStore(c.warmIPTarget, c.minimumIPTarget, c.warmPrefixTarget),
		"a young ENI is never deletable, which is the outer rate limit on any attach/detach loop")
}

func TestAddressesForGrowthSwitchesOnDemandNotOnConfiguration(t *testing.T) {
	stats := &datastore.DataStoreStats{TotalIPs: 10, AssignedIPs: 4, CooldownIPs: 3}
	assert.Equal(t, 6, addressesForGrowth(stats, 0), "with nothing waiting the accounting is stock")
	assert.Equal(t, 3, addressesForGrowth(stats, 1), "one refused pod switches the count to the assignable addresses")
	assert.Equal(t, 3, addressesForGrowth(stats, 9), "the count does not scale with the demand")
}

func churnOneIPAMDPod(t *testing.T, ds *datastore.DataStore, sandbox string) {
	t.Helper()
	key := datastore.IPAMKey{NetworkName: "net0", ContainerID: sandbox, IfName: "eth0"}
	_, _, _, err := ds.AssignPodIPv4Address(key, datastore.IPAMMetadata{K8SPodNamespace: "default", K8SPodName: sandbox})
	assert.NoError(t, err)
	_, _, _, _, _, err = ds.UnassignPodIPAddress(key)
	assert.NoError(t, err)
}

func TestAPoolAtItsWarmTargetDoesNotGrowForOneCoolingAddress(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()

	for _, tc := range []struct {
		name     string
		enablePD bool
	}{
		{"secondary IP mode", false},
		{"prefix delegation", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := demandContext(m, tc.enablePD, 0, 0)
			c.maxPods = 500
			ds := c.dataStoreAccess.GetDataStore(defaultNetworkCard)
			assert.NoError(t, ds.AddENI(primaryENIid, primaryDevice, true, false, false, networkutils.CalculateRouteTableId(primaryDevice, 0), ""))

			if tc.enablePD {
				c.warmPrefixTarget = 1
				c.maxIPsPerENI = 256
				c.maxPrefixesPerENI = 16
				_, ipnet, err := net.ParseCIDR("10.42.0.0/28")
				assert.NoError(t, err)
				assert.NoError(t, ds.AddIPv4CidrToStore(primaryENIid, *ipnet, true))
			} else {
				c.warmENITarget = 1
				c.maxIPsPerENI = 3
				for _, a := range []string{"10.42.1.1", "10.42.1.2", "10.42.1.3"} {
					assert.NoError(t, ds.AddIPv4CidrToStore(primaryENIid, net.IPNet{IP: net.ParseIP(a), Mask: net.CIDRMask(32, 32)}, false))
				}
			}

			churnOneIPAMDPod(t, ds, "churn-1")
			assert.Equal(t, 1, ds.GetIPStats(ipV4AddrFamily).CooldownIPs)

			assert.False(t, c.isDatastorePoolTooLow()[defaultNetworkCard].IsLow,
				"the pool is at its warm target and no pod has been refused, so growing here is the spurious growth that forced a default-off flag on #3927")

			waitingPods(c, defaultNetworkCard, 1)
			assert.True(t, c.isDatastorePoolTooLow()[defaultNetworkCard].IsLow,
				"a refused pod against a cooling address is an unambiguous shortfall")
		})
	}
}

func TestShouldRemoveExtraENIsDoesNotCountCoolingAddresses(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()

	c := demandContext(m, false, 0, 0)
	c.warmENITarget = 1
	c.maxIPsPerENI = 14

	atTarget := &datastore.DataStoreStats{TotalIPs: 28, AssignedIPs: 0, CooldownIPs: 0}
	assert.True(t, c.shouldRemoveExtraENIs(atTarget, defaultNetworkCard),
		"two idle ENIs' worth of addresses is one more than the target needs")

	churning := &datastore.DataStoreStats{TotalIPs: 28, AssignedIPs: 0, CooldownIPs: 1}
	assert.False(t, c.shouldRemoveExtraENIs(churning, defaultNetworkCard),
		"a cooling address is being held for the next pod, so it is not part of a spare ENI")
}

func TestExtraPrefixesOverWarmTargetExcludesACoolingPrefix(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()

	c := demandContext(m, true, 0, 0)
	c.warmPrefixTarget = 1
	ds := c.dataStoreAccess.GetDataStore(defaultNetworkCard)
	assert.NoError(t, ds.AddENI(primaryENIid, primaryDevice, true, false, false, networkutils.CalculateRouteTableId(primaryDevice, 0), ""))
	for _, cidr := range []string{"10.43.0.0/28", "10.43.0.16/28", "10.43.0.32/28"} {
		_, ipnet, err := net.ParseCIDR(cidr)
		assert.NoError(t, err)
		assert.NoError(t, ds.AddIPv4CidrToStore(primaryENIid, *ipnet, true))
	}
	assert.Equal(t, 2, c.computeExtraPrefixesOverWarmTarget(defaultNetworkCard),
		"three free prefixes against a warm prefix target of one")
	assert.True(t, c.isDatastorePoolTooHigh(ds.GetIPStats(ipV4AddrFamily), defaultNetworkCard))

	churnOneIPAMDPod(t, ds, "churn-1")

	assert.Equal(t, 1, c.computeExtraPrefixesOverWarmTarget(defaultNetworkCard),
		"the prefix holding a cooling address is not offered for release")
}

func TestPrefixesNeededForTheWarmTargetCountCoolingAddresses(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()

	c := demandContext(m, true, 16, 0)
	ds := c.dataStoreAccess.GetDataStore(defaultNetworkCard)
	assert.NoError(t, ds.AddENI(primaryENIid, primaryDevice, true, false, false, networkutils.CalculateRouteTableId(primaryDevice, 0), ""))
	for _, cidr := range []string{"10.44.0.0/28", "10.44.0.16/28"} {
		_, ipnet, err := net.ParseCIDR(cidr)
		assert.NoError(t, err)
		assert.NoError(t, ds.AddIPv4CidrToStore(primaryENIid, *ipnet, true))
	}

	_, over, enabled := c.datastoreTargetState(nil, defaultNetworkCard)
	assert.True(t, enabled)
	assert.Equal(t, 1, over, "two idle prefixes against a warm target of sixteen leaves one spare")

	churnOneIPAMDPod(t, ds, "churn-1")

	_, over, enabled = c.datastoreTargetState(nil, defaultNetworkCard)
	assert.True(t, enabled)
	assert.Equal(t, 0, over, "the cooling address occupies prefix space, so neither prefix is spare")
}

func TestCoolingAddressIsNotSurplus(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()

	c := &IPAMContext{
		awsClient:       m.awsutils,
		networkClient:   m.network,
		primaryIP:       make(map[string]string),
		dataStoreAccess: testDatastore(),
		maxIPsPerENI:    14,
		maxENI:          4,
		warmENITarget:   defaultWarmENITarget,
		warmIPTarget:    1,
		maxPods:         110,
		numNetworkCards: 1,
	}
	ds := c.dataStoreAccess.GetDataStore(defaultNetworkCard)
	_ = ds.AddENI(primaryENIid, 0, true, false, false, networkutils.CalculateRouteTableId(0, 0), "")
	for _, a := range []string{ipaddr01, ipaddr02, ipaddr03} {
		_ = ds.AddIPv4CidrToStore(primaryENIid, net.IPNet{IP: net.ParseIP(a), Mask: net.IPv4Mask(255, 255, 255, 255)}, false)
	}
	keys := []datastore.IPAMKey{
		{NetworkName: "net0", ContainerID: "sandbox-1", IfName: "eth0"},
		{NetworkName: "net0", ContainerID: "sandbox-2", IfName: "eth0"},
	}
	for _, k := range keys {
		_, _, _, err := ds.AssignPodIPv4Address(k, datastore.IPAMMetadata{K8SPodNamespace: "default", K8SPodName: k.ContainerID})
		assert.NoError(t, err)
	}

	stats := ds.GetIPStats(ipV4AddrFamily)
	_, over, _ := c.datastoreTargetState(stats, defaultNetworkCard)
	assert.Equal(t, 0, over)
	assert.False(t, c.isDatastorePoolTooHigh(stats, defaultNetworkCard))

	_, _, _, _, _, err := ds.UnassignPodIPAddress(keys[0])
	assert.NoError(t, err)

	stats = ds.GetIPStats(ipV4AddrFamily)
	assert.Equal(t, 1, stats.CooldownIPs)
	_, over, _ = c.datastoreTargetState(stats, defaultNetworkCard)
	assert.Equal(t, 0, over, "the cooling address is held for the next pod, so the pool is not over target")
	assert.False(t, c.isDatastorePoolTooHigh(stats, defaultNetworkCard),
		"a single pod churn must not trigger a release at WARM_IP_TARGET=1")
	assert.Len(t, ds.FindFreeableCidrs(primaryENIid), 1,
		"only the genuinely idle address is a release candidate")
}

func multiCardDemandContext(m *testMocks, cards ...int) *IPAMContext {
	var stores []*datastore.DataStore
	for _, card := range cards {
		stores = append(stores, datastore.NewDataStore(log, datastore.NullCheckpoint{}, false, card))
	}
	return &IPAMContext{
		awsClient:       m.awsutils,
		networkClient:   m.network,
		primaryIP:       make(map[string]string),
		dataStoreAccess: &datastore.DataStoreAccess{DataStores: stores},
		enableIPv4:      true,
		maxIPsPerENI:    14,
		maxENI:          4,
		warmENITarget:   defaultWarmENITarget,
		maxPods:         110,
		numNetworkCards: len(cards),
	}
}

func TestDemandCardForPodIsStableAcrossRetries(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()

	c := multiCardDemandContext(m, 0, 1, 2, 3)
	first := c.demandCardForPod("default/pod-a")
	for i := 0; i < 100; i++ {
		assert.Equal(t, first, c.demandCardForPod("default/pod-a"),
			"every retry by one pod must pick the same card, or one pod becomes several units of demand")
	}
}

func TestDemandCardForPodSpreadsOverEveryCard(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()

	c := multiCardDemandContext(m, 0, 1, 2, 3)
	picked := map[int]int{}
	for i := 0; i < 400; i++ {
		picked[c.demandCardForPod(fmt.Sprintf("default/pod-%d", i))]++
	}
	assert.Len(t, picked, 4, "demand from distinct pods must reach every card, not pile onto one")
}

func TestDemandCardForPodReturnsAManagedCard(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()

	c := multiCardDemandContext(m, 0, 2, 3)
	picked := map[int]int{}
	for i := 0; i < 400; i++ {
		card := c.demandCardForPod(fmt.Sprintf("default/pod-%d", i))
		assert.Contains(t, []int{0, 2, 3}, card,
			"card indices are not contiguous when a card is unmanaged, so the hash indexes the data store list")
		picked[card]++
	}
	assert.Len(t, picked, 3)
}

func TestDemandCardForPodIsCardZeroOnASingleCardNode(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()

	c := multiCardDemandContext(m, 0)
	assert.Equal(t, defaultNetworkCard, c.demandCardForPod("default/pod-a"))
}

func TestUnfilledDemandIsNotRecordedWhereNothingConsumesIt(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()

	cases := []struct {
		name     string
		mutate   func(*IPAMContext)
		recorded bool
	}{
		{name: "IPv4 with ENI provisioning", mutate: func(*IPAMContext) {}, recorded: true},
		{name: "IPv6", mutate: func(c *IPAMContext) { c.enableIPv6 = true }, recorded: false},
		{name: "ENI provisioning disabled", mutate: func(c *IPAMContext) { c.disableENIProvisioning = true }, recorded: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := unfilledDemandContext(t, m)
			tc.mutate(c)
			for i := 0; i < 1000; i++ {
				c.recordUnfilledDemand(defaultNetworkCard, fmt.Sprintf("default/pod-%d", i))
			}
			if tc.recorded {
				assert.Len(t, c.unfilledDemand[defaultNetworkCard], 1000)
				return
			}
			assert.Empty(t, c.unfilledDemand,
				"nothing reads recorded demand in this mode and unfilledDemandCount never runs to prune it, so each refused pod would leak a map entry for the life of the process")
		})
	}
}

func secondaryCardPrefixContext(m *testMocks) *IPAMContext {
	return &IPAMContext{
		awsClient:              m.awsutils,
		networkClient:          m.network,
		primaryIP:              make(map[string]string),
		enableIPv4:             true,
		enablePrefixDelegation: true,
		dataStoreAccess: &datastore.DataStoreAccess{DataStores: []*datastore.DataStore{
			datastore.NewDataStore(log, datastore.NullCheckpoint{}, true, defaultNetworkCard),
			datastore.NewDataStore(log, datastore.NullCheckpoint{}, true, 1),
		}},
		maxIPsPerENI:      256,
		maxPrefixesPerENI: 16,
		maxENI:            4,
		warmENITarget:     defaultWarmENITarget,
		warmIPTarget:      noWarmIPTarget,
		minimumIPTarget:   noMinimumIPTarget,
		warmPrefixTarget:  defaultWarmPrefixTarget,
		maxPods:           110,
		numNetworkCards:   2,
	}
}

func addPrefixesToCard(t *testing.T, c *IPAMContext, networkCard int, prefixes ...string) *datastore.DataStore {
	t.Helper()
	ds := c.dataStoreAccess.GetDataStore(networkCard)
	eniID := fmt.Sprintf("eni-card-%d", networkCard)
	assert.NoError(t, ds.AddENI(eniID, networkCard, networkCard == defaultNetworkCard, false, false,
		networkutils.CalculateRouteTableId(networkCard, networkCard), ""))
	for _, prefix := range prefixes {
		_, cidr, err := net.ParseCIDR(prefix)
		assert.NoError(t, err)
		assert.NoError(t, ds.AddIPv4CidrToStore(eniID, *cidr, true))
	}
	return ds
}

func TestSecondaryCardReportsShortInPrefixesNotAddresses(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()

	cases := []struct {
		waiting        int
		wantShort      int
		wantToAllocate int
	}{
		{waiting: 1, wantShort: 1, wantToAllocate: 1},
		{waiting: 8, wantShort: 1, wantToAllocate: 1},
		{waiting: 20, wantShort: 2, wantToAllocate: 2},
		{waiting: 33, wantShort: 3, wantToAllocate: 3},
	}

	for _, tc := range cases {
		t.Run(fmt.Sprintf("%d waiting pods", tc.waiting), func(t *testing.T) {
			c := secondaryCardPrefixContext(m)
			waitingPods(c, 1, tc.waiting)

			short, _, enabled := c.datastoreTargetState(nil, 1)
			assert.True(t, enabled)
			assert.Equal(t, tc.wantShort, short,
				"getPrefixesNeeded reads this as a prefix count, so an address shortage returned raw allocates a /28 per waiting pod")
			assert.Equal(t, tc.wantToAllocate, c.getPrefixesNeeded(1))
		})
	}
}

func TestSecondaryCardReportsOverInPrefixesNotAddresses(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()

	t.Run("one free prefix is the minimum, not surplus", func(t *testing.T) {
		c := secondaryCardPrefixContext(m)
		addPrefixesToCard(t, c, 1, prefix01)

		stats := c.dataStoreAccess.GetDataStore(1).GetIPStats(ipV4AddrFamily)
		assert.Equal(t, 16, stats.TotalIPs)

		_, over, enabled := c.datastoreTargetState(stats, 1)
		assert.True(t, enabled)
		assert.Equal(t, 0, over,
			"a raw address surplus of 15 is read as 15 freeable prefixes, which releases the card's only prefix and leaves it below its minimum")
		assert.False(t, c.isDatastorePoolTooHigh(stats, 1))
	})

	t.Run("one spare prefix beside a used one is one prefix over", func(t *testing.T) {
		c := secondaryCardPrefixContext(m)
		ds := addPrefixesToCard(t, c, 1, prefix01, prefix02)
		_, _, _, err := ds.AssignPodIPv4Address(
			datastore.IPAMKey{NetworkName: "net0", ContainerID: "sandbox-1", IfName: "eth0"},
			datastore.IPAMMetadata{K8SPodNamespace: "default", K8SPodName: "pod-1"})
		assert.NoError(t, err)

		stats := ds.GetIPStats(ipV4AddrFamily)
		assert.Equal(t, 32, stats.TotalIPs)
		assert.Equal(t, 1, stats.AssignedIPs)

		_, over, enabled := c.datastoreTargetState(stats, 1)
		assert.True(t, enabled)
		assert.Equal(t, 1, over, "one of the two prefixes is freeable and the other covers the warm target")
		assert.True(t, c.isDatastorePoolTooHigh(stats, 1))
	})
}

func TestSecondaryCardDecreaseDoesNotReleaseItsLastPrefix(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()

	m.awsutils.EXPECT().DeallocPrefixAddresses(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	m.awsutils.EXPECT().DeallocIPAddresses(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).AnyTimes()

	t.Run("the only prefix on the card is held, not released", func(t *testing.T) {
		c := secondaryCardPrefixContext(m)
		c.reconcileCooldownCache.cache = make(map[string]time.Time)
		ds := addPrefixesToCard(t, c, 1, prefix01)

		before := ds.GetIPStats(ipV4AddrFamily)
		assert.Equal(t, 1, before.TotalPrefixes)
		assert.Equal(t, 0, before.AssignedIPs)
		assert.Equal(t, 1, ds.GetFreeablePrefixes(),
			"the card has to hold one releasable prefix going in, or it surviving the sweep says nothing about the gate")

		c.tryUnassignCidrsFromAll(context.Background(), 1)

		after := ds.GetIPStats(ipV4AddrFamily)
		assert.Equal(t, 1, after.TotalPrefixes,
			"tryUnassignCidrsFromAll consumes over as a count of freeable CIDRs, so an over returned as 15 raw addresses releases the only prefix on a secondary card and leaves it with zero addresses, below its own MINIMUM_IP_TARGET of 1, after which the card allocates and releases one prefix in a loop")
		assert.Equal(t, 16, after.TotalIPs,
			"under prefix delegation the one address this card is required to keep warm can only be held by holding the whole /28")
	})

	t.Run("a free prefix beside a used one is still released", func(t *testing.T) {
		c := secondaryCardPrefixContext(m)
		c.reconcileCooldownCache.cache = make(map[string]time.Time)
		ds := addPrefixesToCard(t, c, 1, prefix01, prefix02)
		_, _, _, err := ds.AssignPodIPv4Address(
			datastore.IPAMKey{NetworkName: "net0", ContainerID: "sandbox-1", IfName: "eth0"},
			datastore.IPAMMetadata{K8SPodNamespace: "default", K8SPodName: "pod-1"})
		assert.NoError(t, err)

		before := ds.GetIPStats(ipV4AddrFamily)
		assert.Equal(t, 2, before.TotalPrefixes)
		assert.Equal(t, 1, before.AssignedIPs)
		assert.Equal(t, 1, ds.GetFreeablePrefixes(),
			"one pod on one of two prefixes has to leave exactly one prefix releasable, or this case passes with the release path never running")

		c.tryUnassignCidrsFromAll(context.Background(), 1)

		after := ds.GetIPStats(ipV4AddrFamily)
		assert.Equal(t, 1, after.TotalPrefixes,
			"a second prefix on a secondary card is real surplus and still has to go, which is what proves the case above survives on the prefix-count gate rather than on a release path that is inert in this harness")
		assert.Equal(t, 1, after.AssignedIPs,
			"the used prefix is the survivor, so the sweep took the free prefix and not the one carrying the pod")
	})
}

// With prefix delegation EC2 reports an exhausted subnet as InvalidParameterValue, which starts the
// InsufficientCidr cooldown. Any other case only gets the general backoff.
func TestIncreaseDatastorePoolInvalidParameterValueOnENIAllocation(t *testing.T) {
	tests := []struct {
		name                   string
		enablePrefixDelegation bool
		errCode                string
		wantCooldown           bool
		wantBackoff            time.Duration
	}{
		{"prefix delegation starts the cooldown", true, "InvalidParameterValue", true, 0},
		{"secondary IP mode uses the general backoff", false, "InvalidParameterValue", false, ipPoolMonitorInterval},
		{"prefix delegation throttling uses the general backoff", true, "RequestLimitExceeded", false, ipPoolMonitorInterval},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := setup(t)
			defer m.ctrl.Finish()
			ctx := context.Background()

			ds := testDatastore()
			if tt.enablePrefixDelegation {
				ds = testDatastorewithPrefix()
			}
			c := &IPAMContext{
				awsClient:              m.awsutils,
				k8sClient:              m.k8sClient,
				networkClient:          m.network,
				maxIPsPerENI:           14,
				maxPrefixesPerENI:      16,
				maxENI:                 4,
				warmENITarget:          1,
				warmPrefixTarget:       1,
				enablePrefixDelegation: tt.enablePrefixDelegation,
				primaryIP:              make(map[string]string),
				unmanagedENI:           []int{0},
				dataStoreAccess:        ds,
			}

			allocErr := &smithy.GenericAPIError{Code: tt.errCode, Message: "There aren't sufficient free Ipv4 addresses or prefixes"}
			m.awsutils.EXPECT().IsTrunkingCompatible().AnyTimes().Return(false)
			m.awsutils.EXPECT().AllocENI(gomock.Any(), nil, "", gomock.Any(), defaultNetworkCard).Times(1).Return("", allocErr)

			assert.NoError(t, c.increaseDatastorePool(ctx, defaultNetworkCard))
			assert.Equal(t, tt.wantCooldown, c.inInsufficientCidrCoolingPeriod())
			assert.Equal(t, tt.wantBackoff, c.poolIncreaseBackoffs[defaultNetworkCard].delay)
			// The next pool-check tick must not call EC2 again; gomock fails on any unexpected call.
			assert.NoError(t, c.increaseDatastorePool(ctx, defaultNetworkCard))
		})
	}
}

// A new ENI in another subnet after the existing ENI's subnet ran out is a success and resets the backoff.
func TestIncreaseDatastorePoolSubnetDiscoveryENISuccessResetsBackoff(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()
	ctx := context.Background()

	ds := testDatastorewithPrefix()
	_ = ds.GetDataStore(defaultNetworkCard).AddENI(primaryENIid, primaryDevice, true, false, false, networkutils.CalculateRouteTableId(primaryDevice, 0), "")

	c := &IPAMContext{
		awsClient:              m.awsutils,
		k8sClient:              m.k8sClient,
		networkClient:          m.network,
		maxIPsPerENI:           14,
		maxPrefixesPerENI:      16,
		maxENI:                 4,
		warmENITarget:          1,
		warmPrefixTarget:       1,
		enablePrefixDelegation: true,
		useSubnetDiscovery:     true,
		primaryIP:              make(map[string]string),
		unmanagedENI:           []int{0},
		dataStoreAccess:        ds,
		poolIncreaseBackoffs:   map[int]poolIncreaseBackoff{defaultNetworkCard: {lastFailure: time.Now().Add(-time.Minute), delay: 40 * time.Second}},
	}

	insufficientErr := &smithy.GenericAPIError{Code: INSUFFICIENT_CIDR_BLOCKS, Message: "no free CIDR blocks", Fault: smithy.FaultClient}
	m.awsutils.EXPECT().IsTrunkingCompatible().Return(false).AnyTimes()
	m.awsutils.EXPECT().GetPrimaryENI().Return(primaryENIid).AnyTimes()
	m.awsutils.EXPECT().AllocIPAddresses(gomock.Any(), primaryENIid, gomock.Any()).Return(nil, insufficientErr).Times(2)
	m.awsutils.EXPECT().AllocENI(gomock.Any(), nil, "", 1, defaultNetworkCard).Return(secENIid, nil)
	m.awsutils.EXPECT().WaitForENIAndIPsAttached(secENIid, 1).Return(awsutils.ENIMetadata{
		ENIID:          secENIid,
		MAC:            secMAC,
		DeviceNumber:   secDevice,
		SubnetIPv4CIDR: secSubnet,
		SubnetID:       "subnet-secondary",
		NetworkCard:    defaultNetworkCard,
	}, nil)
	m.awsutils.EXPECT().IsSubnetExcluded(gomock.Any(), gomock.Any()).Return(false, nil).AnyTimes()
	m.network.EXPECT().GetRouteTableNumberForENI(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(0, false, nil)
	m.network.EXPECT().SetupENINetwork(gomock.Any(), secMAC, defaultNetworkCard, secSubnet, gomock.Any(), false, gomock.Any(), gomock.Any()).Return(nil)

	assert.NoError(t, c.increaseDatastorePool(ctx, defaultNetworkCard))
	assert.False(t, c.inInsufficientCidrCoolingPeriod())
	assert.Equal(t, time.Duration(0), c.poolIncreaseBackoffs[defaultNetworkCard].delay)
}

func TestRecordPoolIncreaseResult(t *testing.T) {
	c := &IPAMContext{}
	failure := errors.New("ec2 error")
	var got []time.Duration
	for range 7 {
		c.recordPoolIncreaseResult(defaultNetworkCard, failure)
		got = append(got, c.poolIncreaseBackoffs[defaultNetworkCard].delay)
	}
	assert.Equal(t, []time.Duration{5 * time.Second, 10 * time.Second, 20 * time.Second, 40 * time.Second, 80 * time.Second, 120 * time.Second, 120 * time.Second}, got)
	assert.True(t, c.inPoolIncreaseBackoff(defaultNetworkCard))

	c.recordPoolIncreaseResult(defaultNetworkCard, nil)
	assert.False(t, c.inPoolIncreaseBackoff(defaultNetworkCard))
}

// A failed increase on one network card must not delay the pool increase on another.
func TestIncreaseDatastorePoolBackoffIsPerNetworkCard(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()
	ctx := context.Background()
	const otherCard = 1

	newDataStore := func(networkCard int) *datastore.DataStore {
		return datastore.NewDataStore(log, datastore.NewTestCheckpoint(datastore.CheckpointData{Version: datastore.CheckpointFormatVersion}), false, networkCard)
	}
	c := &IPAMContext{
		awsClient:       m.awsutils,
		k8sClient:       m.k8sClient,
		networkClient:   m.network,
		maxIPsPerENI:    14,
		maxENI:          4,
		warmENITarget:   1,
		primaryIP:       make(map[string]string),
		unmanagedENI:    []int{0, 0},
		dataStoreAccess: &datastore.DataStoreAccess{DataStores: []*datastore.DataStore{newDataStore(defaultNetworkCard), newDataStore(otherCard)}},
	}

	throttled := &smithy.GenericAPIError{Code: "RequestLimitExceeded", Message: "Request limit exceeded"}
	m.awsutils.EXPECT().IsTrunkingCompatible().AnyTimes().Return(false)
	m.awsutils.EXPECT().AllocENI(gomock.Any(), nil, "", gomock.Any(), otherCard).Times(1).Return("", throttled)
	// gomock fails the test if this card's call is skipped.
	m.awsutils.EXPECT().AllocENI(gomock.Any(), nil, "", gomock.Any(), defaultNetworkCard).Times(1).Return("", throttled)

	assert.NoError(t, c.increaseDatastorePool(ctx, otherCard))
	assert.NoError(t, c.increaseDatastorePool(ctx, defaultNetworkCard))
	// The failed card is still in backoff, so it makes no second EC2 call.
	assert.NoError(t, c.increaseDatastorePool(ctx, otherCard))
}

func TestInitHyperPodDisablesSubnetDiscovery(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()
	m.awsutils.EXPECT().InitHyperPodFromProviderID(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()

	c := hyperPodTestContext(m, 2, 1)
	c.useSubnetDiscovery = true
	assert.NoError(t, c.initHyperPod(context.Background(), "aws:///us-west-2a/i-0abc123def4567890"))
	assert.True(t, c.useSubnetDiscovery)

	m.isHyperPod = true
	c = hyperPodTestContext(m, 2, 1)
	c.useSubnetDiscovery = true
	assert.NoError(t, c.initHyperPod(context.Background(), "aws:///us-west-2a/sagemaker/cluster/hyperpod-abc-i-0abc123def4567890"))
	assert.False(t, c.useSubnetDiscovery)
}

func cardOrder(stores []*datastore.DataStore) []int {
	cards := make([]int, 0, len(stores))
	for _, ds := range stores {
		cards = append(cards, ds.GetNetworkCard())
	}
	return cards
}

func TestWalkOrderForPodStartsAtTheCardItsDemandIsRecordedOn(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()

	c := multiCardDemandContext(m, 0, 1, 2, 3)
	for i := 0; i < 200; i++ {
		podKey := fmt.Sprintf("default/pod-%d", i)
		order := cardOrder(c.walkOrderForPod(podKey))
		assert.Equal(t, c.demandCardForPod(podKey), order[0],
			"the walk has to begin on the card the pod grew an address on, or the address goes to whichever retry reaches card 0 first")
	}
}

func TestWalkOrderForPodVisitsEveryCardExactlyOnce(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()

	c := multiCardDemandContext(m, 0, 1, 2, 3)
	for i := 0; i < 200; i++ {
		order := cardOrder(c.walkOrderForPod(fmt.Sprintf("default/pod-%d", i)))
		assert.ElementsMatch(t, []int{0, 1, 2, 3}, order,
			"rotating the walk must not drop a card or visit one twice, or a pod can be refused while an address is free")
	}
}

func TestWalkOrderForPodIsAContiguousRotation(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()

	c := multiCardDemandContext(m, 0, 1, 2, 3)
	for i := 0; i < 200; i++ {
		order := cardOrder(c.walkOrderForPod(fmt.Sprintf("default/pod-%d", i)))
		for j := 1; j < len(order); j++ {
			assert.Equal(t, (order[j-1]+1)%len(order), order[j],
				"the order must stay ascending from the start card and wrap, so the fallback after a refusal is the next card and not an arbitrary one")
		}
	}
}

func TestWalkOrderForPodIsStableAcrossRetries(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()

	c := multiCardDemandContext(m, 0, 1, 2, 3)
	first := cardOrder(c.walkOrderForPod("default/pod-a"))
	for i := 0; i < 20; i++ {
		assert.Equal(t, first, cardOrder(c.walkOrderForPod("default/pod-a")),
			"every kubelet retry for one sandbox has to take the same order, or the demand it recorded is spent on a different card")
	}
}

func TestWalkOrderForPodIsUnrotatedWithoutAPodKey(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()

	c := multiCardDemandContext(m, 0, 1, 2, 3)
	assert.Equal(t, []int{0, 1, 2, 3}, cardOrder(c.walkOrderForPod("")),
		"a request with no pod key recorded no demand, so it must keep the old card-0-first order")
}

func TestWalkOrderForPodIsUnrotatedOnASingleCardNode(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()

	c := multiCardDemandContext(m, 0)
	assert.Equal(t, []int{0}, cardOrder(c.walkOrderForPod("default/pod-a")),
		"one card has no rotation to do, and the single-card path must not allocate a new slice")
}

func TestWalkOrderForPodRotatesWithNonContiguousCardNumbers(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()

	c := multiCardDemandContext(m, 0, 3)
	for i := 0; i < 100; i++ {
		podKey := fmt.Sprintf("default/pod-%d", i)
		order := cardOrder(c.walkOrderForPod(podKey))
		assert.ElementsMatch(t, []int{0, 3}, order)
		assert.Equal(t, c.demandCardForPod(podKey), order[0])
	}
}
