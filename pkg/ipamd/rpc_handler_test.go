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
	"fmt"
	"net"
	"os"
	"testing"
	"time"

	"github.com/aws/amazon-vpc-cni-k8s/pkg/ipamd/datastore"
	"github.com/aws/amazon-vpc-cni-k8s/pkg/networkutils"
	"github.com/aws/amazon-vpc-cni-k8s/rpc"
	multiErr "github.com/hashicorp/go-multierror"

	pb "github.com/aws/amazon-vpc-cni-k8s/rpc"

	"github.com/aws/amazon-vpc-cni-k8s/utils/prometheusmetrics"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	testclient "sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestServer_VersionCheck(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()

	mockContext := &IPAMContext{
		awsClient:       m.awsutils,
		maxIPsPerENI:    14,
		maxENI:          4,
		warmENITarget:   1,
		warmIPTarget:    3,
		networkClient:   m.network,
		dataStoreAccess: datastore.InitializeDataStores([]bool{false}, "test", false, log),
	}

	m.awsutils.EXPECT().GetVPCIPv4CIDRs().Return([]string{}, nil).AnyTimes()
	m.awsutils.EXPECT().GetVPCIPv6CIDRs().Return([]string{}, nil).AnyTimes()
	m.network.EXPECT().UseExternalSNAT().Return(true).AnyTimes()

	rpcServer := server{
		version:     "1.2.3",
		ipamContext: mockContext,
	}

	// Happy path

	addReq := &pb.AddNetworkRequest{
		ClientVersion: "1.2.3",
		Netns:         "netns",
		NetworkName:   "net0",
		ContainerID:   "cid",
		IfName:        "eni",
	}

	_, err := rpcServer.AddNetwork(context.TODO(), addReq)
	assert.NoError(t, err)

	delReq := &pb.DelNetworkRequest{
		ClientVersion: "1.2.3",
		NetworkName:   "net0",
		ContainerID:   "cid",
		IfName:        "eni",
	}
	_, err = rpcServer.DelNetwork(context.TODO(), delReq)
	var expectedErr error
	expectedErr = multiErr.Append(expectedErr, datastore.ErrUnknownPod)
	assert.EqualError(t, err, expectedErr.Error())

	// Sad path

	addReq.ClientVersion = "1.2.4"
	_, err = rpcServer.AddNetwork(context.TODO(), addReq)
	assert.Error(t, err)

	delReq.ClientVersion = "1.2.4"
	_, err = rpcServer.DelNetwork(context.TODO(), delReq)
	assert.Error(t, err)
}

func TestServer_AddNetwork(t *testing.T) {
	maxENIsPerCard := 4
	type getVPCIPv4CIDRsCall struct {
		cidrs []string
		err   error
	}
	type getVPCIPv6CIDRsCall struct {
		cidrs []string
		err   error
	}
	type useExternalSNATCall struct {
		useExternalSNAT bool
	}
	type getExcludeSNATCIDRsCall struct {
		snatExclusionCIDRs []string
	}

	type ENIConfig struct {
		IPs          []string
		DeviceNumber int
		IsPrimary    bool
		Subnet       string
	}

	type fields struct {
		managedNetworkCards           int
		ipV4AddressByENIID            map[int]map[string]ENIConfig
		ipV6PrefixByENIID             map[int]map[string]ENIConfig
		getVPCIPv4CIDRsCalls          []getVPCIPv4CIDRsCall
		getVPCIPv6CIDRsCalls          []getVPCIPv6CIDRsCall
		useExternalSNATCalls          []useExternalSNATCall
		getExcludeSNATCIDRsCalls      []getExcludeSNATCIDRsCall
		ipV4Enabled                   bool
		ipV6Enabled                   bool
		prefixDelegationEnabled       bool
		enableMultiNICSupport         bool
		podsRequireMultiNICAttachment bool
		// refusedSubnets are the subnets EC2 recently refused for lack of addresses.
		refusedSubnets []string
	}
	tests := []struct {
		name   string
		fields fields
		want   *pb.AddNetworkReply
		// wantInsightSubnets are the subnets eks_insight must name once the failure has
		// persisted. Empty means no series at all.
		wantInsightSubnets []string
		wantErr            error
	}{
		{
			name: "successfully allocated IPv4Address & use externalSNAT",
			fields: fields{
				managedNetworkCards: 1,
				ipV4AddressByENIID: map[int]map[string]ENIConfig{
					0: {"eni-1": {IPs: []string{"192.168.1.100"}, DeviceNumber: 0, IsPrimary: true}}},
				getVPCIPv4CIDRsCalls: []getVPCIPv4CIDRsCall{
					{
						cidrs: []string{"10.10.0.0/16"},
					},
				},
				useExternalSNATCalls: []useExternalSNATCall{
					{
						useExternalSNAT: true,
					},
				},
				ipV4Enabled: true,
				ipV6Enabled: false,
			},
			want: &pb.AddNetworkReply{
				Success: true,
				IPAllocationMetadata: []*rpc.IPAllocationMetadata{
					{
						IPv4Addr:     "192.168.1.100",
						IPv6Addr:     "",
						DeviceNumber: int32(0),
						RouteTableId: int32(254),
					},
				},
				UseExternalSNAT: true,
				VPCv4CIDRs:      []string{"10.10.0.0/16"},
			},
		},
		{
			name: "successfully allocated IPv4Address for multiple NIC pods",
			fields: fields{
				managedNetworkCards: 2,
				ipV4AddressByENIID: map[int]map[string]ENIConfig{
					0: {"eni-1": {IPs: []string{"192.168.1.100"}, DeviceNumber: 0, IsPrimary: true}},
					1: {"eni-2": {IPs: []string{"192.168.16.100"}, DeviceNumber: 1, IsPrimary: false}},
				}, getVPCIPv4CIDRsCalls: []getVPCIPv4CIDRsCall{
					{
						cidrs: []string{"10.10.0.0/16"},
					},
				},
				useExternalSNATCalls: []useExternalSNATCall{
					{
						useExternalSNAT: false,
					},
				},
				getExcludeSNATCIDRsCalls: []getExcludeSNATCIDRsCall{
					{
						snatExclusionCIDRs: []string{"10.12.0.0/16", "10.13.0.0/16"},
					},
				},
				ipV4Enabled:                   true,
				ipV6Enabled:                   false,
				enableMultiNICSupport:         true,
				podsRequireMultiNICAttachment: true,
			},
			want: &pb.AddNetworkReply{
				Success: true,
				IPAllocationMetadata: []*rpc.IPAllocationMetadata{
					{
						IPv4Addr:     "192.168.1.100",
						IPv6Addr:     "",
						DeviceNumber: int32(0),
						RouteTableId: int32(254),
					},
					{
						IPv4Addr:     "192.168.16.100",
						IPv6Addr:     "",
						DeviceNumber: int32(1),
						RouteTableId: int32(10101), // Network Card * DeviceNumber + Max ENIs per card + 1
					},
				},
				UseExternalSNAT: false,
				VPCv4CIDRs:      []string{"10.10.0.0/16", "10.12.0.0/16", "10.13.0.0/16"},
			},
		},
		{
			name: "successfully allocated IPv4Address & not use externalSNAT",
			fields: fields{
				managedNetworkCards: 1,
				ipV4AddressByENIID: map[int]map[string]ENIConfig{
					0: {"eni-1": {IPs: []string{"192.168.1.100"}, DeviceNumber: 0, IsPrimary: true}},
				},
				getVPCIPv4CIDRsCalls: []getVPCIPv4CIDRsCall{
					{
						cidrs: []string{"10.10.0.0/16"},
					},
				},
				useExternalSNATCalls: []useExternalSNATCall{
					{
						useExternalSNAT: false,
					},
				},
				getExcludeSNATCIDRsCalls: []getExcludeSNATCIDRsCall{
					{
						snatExclusionCIDRs: []string{"10.12.0.0/16", "10.13.0.0/16"},
					},
				},
				ipV4Enabled:                   true,
				ipV6Enabled:                   false,
				enableMultiNICSupport:         true,
				podsRequireMultiNICAttachment: false,
			},
			want: &pb.AddNetworkReply{
				Success: true,
				IPAllocationMetadata: []*rpc.IPAllocationMetadata{
					{
						IPv4Addr:     "192.168.1.100",
						IPv6Addr:     "",
						DeviceNumber: int32(0),
						RouteTableId: int32(254),
					},
				},
				UseExternalSNAT: false,
				VPCv4CIDRs:      []string{"10.10.0.0/16", "10.12.0.0/16", "10.13.0.0/16"},
			},
		},
		{
			name: "failed allocating IPv4Address",
			fields: fields{
				managedNetworkCards: 1,
				ipV4AddressByENIID:  map[int]map[string]ENIConfig{},
				ipV4Enabled:         true,
				ipV6Enabled:         false,
			},
			want: &pb.AddNetworkReply{
				Success:              false,
				IPAllocationMetadata: []*rpc.IPAllocationMetadata{},
			},
		},
		// Covers the wiring: a failed ADD must reach the eks_insight hook. The naming
		// rules themselves are covered in eksinsight_handler_test.go.
		{
			name: "failed allocating IPv4Address names the refused subnet",
			fields: fields{
				managedNetworkCards: 1,
				ipV4AddressByENIID: map[int]map[string]ENIConfig{
					0: {"eni-1": {IPs: nil, DeviceNumber: 0, IsPrimary: true, Subnet: "subnet-0aaa000000000001"}},
				},
				ipV4Enabled:    true,
				ipV6Enabled:    false,
				refusedSubnets: []string{"subnet-0aaa000000000001"},
			},
			want: &pb.AddNetworkReply{
				Success:              false,
				IPAllocationMetadata: []*rpc.IPAllocationMetadata{},
			},
			wantInsightSubnets: []string{"subnet-0aaa000000000001"},
		},
		{
			name: "failed allocating IPv4Address from any datastore - no IPs available",
			fields: fields{
				managedNetworkCards:   2,
				ipV4AddressByENIID:    map[int]map[string]ENIConfig{},
				ipV4Enabled:           true,
				ipV6Enabled:           false,
				enableMultiNICSupport: true,
			},
			want: &pb.AddNetworkReply{
				Success:              false,
				IPAllocationMetadata: []*rpc.IPAllocationMetadata{},
			},
		},
		{
			name: "Pods require multinic attachment but multinic is not enabled",
			fields: fields{
				managedNetworkCards:           1,
				ipV4AddressByENIID:            map[int]map[string]ENIConfig{0: {}},
				ipV4Enabled:                   true,
				ipV6Enabled:                   false,
				enableMultiNICSupport:         false,
				podsRequireMultiNICAttachment: true,
			},
			want: &pb.AddNetworkReply{
				Success:              false,
				IPAllocationMetadata: []*rpc.IPAllocationMetadata{},
			},
		},
		{
			name: "failed allocating IPv4Address from first datastore but second datastore has IPs",
			fields: fields{
				managedNetworkCards: 2,
				ipV4AddressByENIID: map[int]map[string]ENIConfig{
					0: {},
					1: {"eni-1": {IPs: []string{"192.168.1.100"}, DeviceNumber: 0, IsPrimary: false}},
				},
				getVPCIPv4CIDRsCalls: []getVPCIPv4CIDRsCall{
					{
						cidrs: []string{"10.10.0.0/16"},
					},
				},
				useExternalSNATCalls: []useExternalSNATCall{
					{
						useExternalSNAT: true,
					},
				},
				ipV4Enabled:           true,
				ipV6Enabled:           false,
				enableMultiNICSupport: true,
			},
			want: &pb.AddNetworkReply{
				Success: true,
				IPAllocationMetadata: []*rpc.IPAllocationMetadata{
					{
						IPv4Addr:     "192.168.1.100",
						IPv6Addr:     "",
						DeviceNumber: int32(0),
						RouteTableId: int32(10100),
					},
				},
				UseExternalSNAT: true,
				VPCv4CIDRs:      []string{"10.10.0.0/16"},
			},
		},
		{
			name: "failed allocating IPv4Address from first datastore and pod requires multi-nic attachment",
			fields: fields{
				managedNetworkCards: 2,
				ipV4AddressByENIID: map[int]map[string]ENIConfig{
					0: {},
					1: {"eni-1": {IPs: []string{"192.168.1.100"}, DeviceNumber: 0, IsPrimary: false}},
				},
				ipV4Enabled:                   true,
				ipV6Enabled:                   false,
				enableMultiNICSupport:         true,
				podsRequireMultiNICAttachment: true,
			},
			want: &pb.AddNetworkReply{
				Success:              false,
				IPAllocationMetadata: []*rpc.IPAllocationMetadata{},
			},
		},
		{
			name: "successfully allocated IPv6Address in PD mode",
			fields: fields{
				managedNetworkCards: 1,
				ipV6PrefixByENIID: map[int]map[string]ENIConfig{
					0: {
						"eni-1": {IPs: []string{"2001:db8::/64"}, DeviceNumber: 0, IsPrimary: true},
					},
				},
				getVPCIPv6CIDRsCalls: []getVPCIPv6CIDRsCall{
					{
						cidrs: []string{"2001:db8::/56"},
					},
				},
				ipV4Enabled:             false,
				ipV6Enabled:             true,
				prefixDelegationEnabled: true,
			},
			want: &pb.AddNetworkReply{
				Success: true,
				IPAllocationMetadata: []*rpc.IPAllocationMetadata{
					{
						IPv4Addr:     "",
						IPv6Addr:     "2001:db8::",
						DeviceNumber: int32(0),
						RouteTableId: int32(254),
					},
				},
				VPCv6CIDRs: []string{"2001:db8::/56"},
			},
		},
		{
			name: "successfully allocated IPv6Address multinic pods",
			fields: fields{
				managedNetworkCards: 2,
				ipV6PrefixByENIID: map[int]map[string]ENIConfig{
					0: {
						"eni-1": {IPs: []string{"2001:db8::/64"}, DeviceNumber: 0, IsPrimary: true},
					},
					1: {
						"eni-2": {IPs: []string{"2001:db8:0:01::/64"}, DeviceNumber: 1, IsPrimary: false},
					},
				},
				getVPCIPv6CIDRsCalls: []getVPCIPv6CIDRsCall{
					{
						cidrs: []string{"2001:db8::/56"},
					},
				},
				ipV4Enabled:                   false,
				ipV6Enabled:                   true,
				prefixDelegationEnabled:       true,
				enableMultiNICSupport:         true,
				podsRequireMultiNICAttachment: true,
			},
			want: &pb.AddNetworkReply{
				Success: true,
				IPAllocationMetadata: []*rpc.IPAllocationMetadata{
					{
						IPv4Addr:     "",
						IPv6Addr:     "2001:db8::",
						DeviceNumber: int32(0),
						RouteTableId: int32(254),
					},
					{
						IPv4Addr:     "",
						IPv6Addr:     "2001:db8:0:1::",
						DeviceNumber: int32(1),
						RouteTableId: int32(10101),
					},
				},
				VPCv6CIDRs: []string{"2001:db8::/56"},
			},
		},
		{
			name: "failed allocating IPv6Address - No IP addresses available",
			fields: fields{
				managedNetworkCards:     1,
				ipV6PrefixByENIID:       map[int]map[string]ENIConfig{},
				ipV4Enabled:             true,
				ipV6Enabled:             false,
				prefixDelegationEnabled: true,
			},
			want: &pb.AddNetworkReply{
				Success:              false,
				IPAllocationMetadata: []*rpc.IPAllocationMetadata{},
			},
		},
		// The datastore refuses this for a reason other than a shortage, so the subnet is
		// not named even though EC2 refused it.
		{
			name: "failed allocating IPv6Address - PD disabled",
			fields: fields{
				managedNetworkCards: 1,
				ipV6PrefixByENIID: map[int]map[string]ENIConfig{
					0: {
						"eni-1": {IPs: []string{"2001:db8::/64"}, DeviceNumber: 0, IsPrimary: true, Subnet: "subnet-0aaa000000000001"},
					},
				},
				ipV4Enabled:             false,
				ipV6Enabled:             true,
				prefixDelegationEnabled: false,
				refusedSubnets:          []string{"subnet-0aaa000000000001"},
			},
			want: &pb.AddNetworkReply{
				Success:              false,
				IPAllocationMetadata: []*rpc.IPAllocationMetadata{},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Reset the counter for each test case
			prometheusmetrics.AddIPCnt = prometheus.NewCounter(prometheus.CounterOpts{
				Name: "awscni_add_ip_req_count",
				Help: "Number of add IP address requests",
			})

			m := setup(t)
			defer m.ctrl.Finish()

			for _, call := range tt.fields.getVPCIPv4CIDRsCalls {
				m.awsutils.EXPECT().GetVPCIPv4CIDRs().Return(call.cidrs, call.err)
			}
			for _, call := range tt.fields.getVPCIPv6CIDRsCalls {
				m.awsutils.EXPECT().GetVPCIPv6CIDRs().Return(call.cidrs, call.err)
			}
			for _, call := range tt.fields.useExternalSNATCalls {
				m.network.EXPECT().UseExternalSNAT().Return(call.useExternalSNAT)
			}
			for _, call := range tt.fields.getExcludeSNATCIDRsCalls {
				m.network.EXPECT().GetExcludeSNATCIDRs().Return(call.snatExclusionCIDRs)
			}
			var dsList []*datastore.DataStore
			for i := 0; i < tt.fields.managedNetworkCards; i++ {
				dsList = append(dsList, datastore.NewDataStore(log, datastore.NullCheckpoint{}, tt.fields.prefixDelegationEnabled, i))
			}

			dsAccess := &datastore.DataStoreAccess{DataStores: dsList}

			for networkCard, eniMap := range tt.fields.ipV4AddressByENIID {
				for eniID, eniConfig := range eniMap {
					dsAccess.GetDataStore(networkCard).AddENI(eniID, eniConfig.DeviceNumber, eniConfig.IsPrimary, false, false, networkutils.CalculateRouteTableId(eniConfig.DeviceNumber, networkCard), eniConfig.Subnet)
					for _, ipv4Address := range eniConfig.IPs {
						ipv4Addr := net.IPNet{IP: net.ParseIP(ipv4Address), Mask: net.IPv4Mask(255, 255, 255, 255)}
						dsAccess.GetDataStore(networkCard).AddIPv4CidrToStore(eniID, ipv4Addr, false)
					}
				}
			}

			for networkCard, eniMap := range tt.fields.ipV6PrefixByENIID {
				for eniID, eniConfig := range eniMap {
					dsAccess.GetDataStore(networkCard).AddENI(eniID, eniConfig.DeviceNumber, eniConfig.IsPrimary, false, false, networkutils.CalculateRouteTableId(eniConfig.DeviceNumber, networkCard), eniConfig.Subnet)
					for _, ipv6Prefix := range eniConfig.IPs {
						_, ipnet, _ := net.ParseCIDR(ipv6Prefix)
						dsAccess.GetDataStore(networkCard).AddIPv6CidrToStore(eniID, *ipnet, true)
					}
				}
			}

			mockContext := &IPAMContext{
				awsClient:              m.awsutils,
				maxIPsPerENI:           14,
				maxENI:                 maxENIsPerCard,
				warmENITarget:          1,
				warmIPTarget:           3,
				networkClient:          m.network,
				enableIPv4:             tt.fields.ipV4Enabled,
				enableIPv6:             tt.fields.ipV6Enabled,
				enablePrefixDelegation: tt.fields.prefixDelegationEnabled,
				dataStoreAccess:        dsAccess,
				enableMultiNICSupport:  tt.fields.enableMultiNICSupport,
			}
			// Its own registry on a hand-wound clock, so the test can serve the 60 second
			// hold-down without sleeping and without sharing process-wide state.
			clk := withInsights(mockContext)
			refuse(mockContext, tt.fields.refusedSubnets...)

			s := &server{
				version:     "1.2.3",
				ipamContext: mockContext,
			}

			req := &pb.AddNetworkRequest{
				ClientVersion:              "1.2.3",
				Netns:                      "netns",
				NetworkName:                "net0",
				ContainerID:                "cid",
				IfName:                     "eni",
				RequiresMultiNICAttachment: tt.fields.podsRequireMultiNICAttachment,
			}

			before := testutil.ToFloat64(prometheusmetrics.AddIPCnt)
			resp, err := s.AddNetwork(context.Background(), req)
			assert.Equal(t, before+1, testutil.ToFloat64(prometheusmetrics.AddIPCnt),
				"AddNetwork must increment AddIPCnt exactly once")
			if tt.wantErr != nil {
				assert.EqualError(t, err, tt.wantErr.Error())
			} else {
				assert.NoError(t, err)
				for index, _ := range tt.want.IPAllocationMetadata {
					assert.Equal(t, tt.want.IPAllocationMetadata[index].IPv4Addr, resp.IPAllocationMetadata[index].IPv4Addr)
					assert.Equal(t, tt.want.IPAllocationMetadata[index].IPv6Addr, resp.IPAllocationMetadata[index].IPv6Addr)
					assert.Equal(t, tt.want.IPAllocationMetadata[index].DeviceNumber, resp.IPAllocationMetadata[index].DeviceNumber)
					assert.Equal(t, tt.want.IPAllocationMetadata[index].RouteTableId, resp.IPAllocationMetadata[index].RouteTableId)
				}

				assert.Equal(t, tt.want.UseExternalSNAT, resp.UseExternalSNAT)
				assert.Equal(t, tt.want.VPCv4CIDRs, resp.VPCv4CIDRs)
				assert.Equal(t, tt.want.VPCv6CIDRs, resp.VPCv6CIDRs)
				assert.Equal(t, tt.want.Success, resp.Success)
			}

			// A single failed ADD never publishes, which is the hold-down keeping ordinary
			// pod churn out of the metric. Retry every failure as kubelet does until the
			// hold-down is served, then assert on the series a scrape would see.
			if tt.want != nil && !tt.want.Success {
				for i := 0; i < 4; i++ {
					clk.advance(20 * time.Second)
					before := testutil.ToFloat64(prometheusmetrics.AddIPCnt)
					_, err := s.AddNetwork(context.Background(), req)
					require.NoError(t, err)
					assert.Equal(t, before+1, testutil.ToFloat64(prometheusmetrics.AddIPCnt),
						"AddNetwork must increment AddIPCnt exactly once")
				}
			}
			assert.Equal(t, tt.wantInsightSubnets, published(t, mockContext),
				"eks_insight must name exactly the refused subnets this node draws from")
		})
	}
}

func TestServer_GetNetworkPolicyConfigs(t *testing.T) {
	tests := []struct {
		name         string
		enableIPv6   bool
		localIPv4    net.IP
		localIPv6    net.IP
		wantNodeIPv4 string
		wantNodeIPv6 string
	}{
		{
			name:         "ipv4 cluster populates NodeIPv4 only",
			enableIPv6:   false,
			localIPv4:    net.ParseIP("192.168.1.10"),
			wantNodeIPv4: "192.168.1.10",
			wantNodeIPv6: "",
		},
		{
			name:         "ipv6 cluster populates NodeIPv6 only",
			enableIPv6:   true,
			localIPv6:    net.ParseIP("2600:1f13::1"),
			wantNodeIPv4: "",
			wantNodeIPv6: "2600:1f13::1",
		},
		{
			name:         "ipv4 cluster with nil local IP leaves NodeIPv4 empty",
			enableIPv6:   false,
			localIPv4:    nil,
			wantNodeIPv4: "",
			wantNodeIPv6: "",
		},
		{
			name:         "ipv6 cluster with nil local IP leaves NodeIPv6 empty",
			enableIPv6:   true,
			localIPv6:    nil,
			wantNodeIPv4: "",
			wantNodeIPv6: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := setup(t)
			defer m.ctrl.Finish()

			mockContext := &IPAMContext{
				awsClient:             m.awsutils,
				networkPolicyMode:     "standard",
				enableMultiNICSupport: true,
				enableIPv6:            tt.enableIPv6,
			}
			// Only the branch matching enableIPv6 is exercised by the handler.
			if tt.enableIPv6 {
				m.awsutils.EXPECT().GetLocalIPv6().Return(tt.localIPv6).AnyTimes()
			} else {
				m.awsutils.EXPECT().GetLocalIPv4().Return(tt.localIPv4).AnyTimes()
			}
			m.awsutils.EXPECT().GetInstanceID().Return("i-0123456789abcdef0").AnyTimes()
			m.awsutils.EXPECT().GetRegion().Return("us-west-2").AnyTimes()

			rpcServer := server{
				ipamContext: mockContext,
			}

			resp, err := rpcServer.GetNetworkPolicyConfigs(context.TODO(), nil)
			assert.NoError(t, err)
			assert.Equal(t, "standard", resp.NetworkPolicyMode)
			assert.True(t, resp.MultiNICEnabled)
			assert.Equal(t, tt.wantNodeIPv4, resp.NodeIPv4)
			assert.Equal(t, tt.wantNodeIPv6, resp.NodeIPv6)
			assert.Equal(t, "i-0123456789abcdef0", resp.InstanceID)
			assert.Equal(t, "us-west-2", resp.Region)
		})
	}
}

func TestRunRPCHandler_UnixSocket(t *testing.T) {
	socketPath := t.TempDir() + "/ipamd.sock"

	m := setup(t)
	defer m.ctrl.Finish()

	mockContext := &IPAMContext{
		awsClient:       m.awsutils,
		networkClient:   m.network,
		dataStoreAccess: datastore.InitializeDataStores([]bool{false}, "test", false, log),
	}

	errCh := make(chan error, 1)
	go func() {
		errCh <- mockContext.runRPCHandlerWithSocketPath("1.0.0", socketPath)
	}()

	// Wait for the socket to appear
	timeout := time.After(5 * time.Second)
	for {
		info, err := os.Stat(socketPath)
		if err == nil {
			assert.Equal(t, os.FileMode(0660), info.Mode().Perm(), "Socket should have 0660 permissions")

			conn, err := net.Dial("unix", socketPath)
			assert.NoError(t, err, "Should be able to connect to Unix socket")
			if conn != nil {
				conn.Close()
			}
			// Clean up: close the listener to stop the gRPC server goroutine
			t.Cleanup(func() {
				os.Remove(socketPath)
			})
			return
		}
		select {
		case e := <-errCh:
			t.Fatalf("Server failed to start: %v", e)
		case <-timeout:
			t.Fatalf("Timed out waiting for socket to appear")
		default:
			time.Sleep(10 * time.Millisecond)
		}
	}
}

func TestRunRPCHandler_RemovesStaleSocket(t *testing.T) {
	socketPath := t.TempDir() + "/ipamd.sock"

	// Create a stale regular file to simulate leftover from a previous run
	require.NoError(t, os.WriteFile(socketPath, []byte("stale"), 0600))

	m := setup(t)
	defer m.ctrl.Finish()

	mockContext := &IPAMContext{
		awsClient:       m.awsutils,
		networkClient:   m.network,
		dataStoreAccess: datastore.InitializeDataStores([]bool{false}, "test", false, log),
	}

	errCh := make(chan error, 1)
	go func() {
		errCh <- mockContext.runRPCHandlerWithSocketPath("1.0.0", socketPath)
	}()

	// Wait for the socket to appear — proves the stale file was removed and replaced
	timeout := time.After(5 * time.Second)
	for {
		info, err := os.Stat(socketPath)
		if err == nil && info.Mode()&os.ModeSocket != 0 {
			conn, err := net.Dial("unix", socketPath)
			assert.NoError(t, err, "Should be able to connect after stale socket removal")
			if conn != nil {
				conn.Close()
			}
			t.Cleanup(func() {
				os.Remove(socketPath)
			})
			return
		}
		select {
		case e := <-errCh:
			t.Fatalf("Server failed to start: %v", e)
		case <-timeout:
			t.Fatalf("Timed out waiting for socket to appear")
		default:
			time.Sleep(10 * time.Millisecond)
		}
	}
}

func TestRunRPCHandler_CreatesSocketDirectory(t *testing.T) {
	socketPath := t.TempDir() + "/sub/dir/ipamd.sock"

	m := setup(t)
	defer m.ctrl.Finish()

	mockContext := &IPAMContext{
		awsClient:       m.awsutils,
		networkClient:   m.network,
		dataStoreAccess: datastore.InitializeDataStores([]bool{false}, "test", false, log),
	}

	errCh := make(chan error, 1)
	go func() {
		errCh <- mockContext.runRPCHandlerWithSocketPath("1.0.0", socketPath)
	}()

	// Wait for the socket to appear — proves MkdirAll created intermediate directories
	timeout := time.After(5 * time.Second)
	for {
		if _, err := os.Stat(socketPath); err == nil {
			t.Cleanup(func() {
				os.Remove(socketPath)
			})
			return
		}
		select {
		case e := <-errCh:
			t.Fatalf("Server failed to start: %v", e)
		case <-timeout:
			t.Fatalf("Timed out waiting for socket to appear")
		default:
			time.Sleep(10 * time.Millisecond)
		}
	}
}

func TestServer_DelNetwork_PodENI_InvalidAnnotation(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()

	mockContext := &IPAMContext{
		awsClient:       m.awsutils,
		k8sClient:       m.k8sClient,
		enablePodENI:    true,
		enableIPv4:      true,
		networkClient:   m.network,
		dataStoreAccess: datastore.InitializeDataStores([]bool{false}, "test", false, log),
	}

	tests := []struct {
		name       string
		podName    string
		podUID     string
		requestUID string
		annotation string
		wantErr    bool
		wantMsg    string
	}{
		{
			name:       "malformed JSON annotation returns error",
			podName:    "test-pod-malformed-json",
			podUID:     "test-uid",
			requestUID: "test-uid",
			annotation: "not-valid-json",
			wantErr:    true,
		},
		{
			name:       "empty JSON array annotation returns error",
			podName:    "test-pod-empty-array",
			podUID:     "test-uid",
			requestUID: "test-uid",
			annotation: "[]",
			wantErr:    true,
			wantMsg:    "parsed PodENIData is empty",
		},
		{
			name:       "pod UID mismatch returns error",
			podName:    "test-pod-uid-mismatch",
			podUID:     "actual-uid",
			requestUID: "wrong-uid",
			annotation: `[{"eniId":"eni-abc","ifAddress":"01:23:45:67:89:ab","privateIp":"10.0.0.1","vlanID":1,"subnetCidr":"10.0.0.0/24"}]`,
			wantErr:    true,
			wantMsg:    "pod UID mismatch",
		},
		{
			name:       "valid annotation succeeds",
			podName:    "test-pod-valid",
			podUID:     "test-uid",
			requestUID: "test-uid",
			annotation: `[{"eniId":"eni-abc","ifAddress":"01:23:45:67:89:ab","privateIp":"10.0.0.1","vlanID":1,"subnetCidr":"10.0.0.0/24"}]`,
			wantErr:    false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Create a pod with the given annotation
			pod := corev1.Pod{
				ObjectMeta: metav1.ObjectMeta{
					Name:      tt.podName,
					Namespace: "default",
					UID:       types.UID(tt.podUID),
					Annotations: map[string]string{
						"vpc.amazonaws.com/pod-eni": tt.annotation,
					},
				},
			}
			err := m.k8sClient.Create(context.TODO(), &pod)
			require.NoError(t, err)

			rpcServer := server{
				version:     "1.0.0",
				ipamContext: mockContext,
			}

			delReq := &pb.DelNetworkRequest{
				ClientVersion:     "1.0.0",
				K8S_POD_NAME:      pod.Name,
				K8S_POD_NAMESPACE: pod.Namespace,
				K8S_POD_UID:       tt.requestUID,
				NetworkName:       "net0",
				ContainerID:       "container-id",
				IfName:            "eth0",
				Reason:            "PodDeleted",
			}

			resp, err := rpcServer.DelNetwork(context.TODO(), delReq)

			if tt.wantErr {
				assert.False(t, resp.Success)
				assert.Error(t, err)
				if tt.wantMsg != "" {
					assert.Contains(t, err.Error(), tt.wantMsg)
				}
			} else {
				assert.True(t, resp.Success)
				assert.NoError(t, err)
			}
		})
	}
}

func TestServer_DelNetwork_PodNotFound(t *testing.T) {
	// Reset the counter for this test
	prometheusmetrics.DelIPCnt = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "awscni_del_ip_req_count",
			Help: "Number of delete IP address requests",
		},
		[]string{"reason"},
	)

	m := setup(t)
	defer m.ctrl.Finish()

	// Create a k8s client that will return NotFound for the pod
	k8sSchema := runtime.NewScheme()
	clientgoscheme.AddToScheme(k8sSchema)

	// Create a test client that doesn't have the pod (will return NotFound on Get)
	k8sClient := testclient.NewClientBuilder().WithScheme(k8sSchema).Build()

	// Create an empty datastore to simulate pod not in datastore (will return ErrUnknownPod)
	dsAccess := datastore.InitializeDataStores([]bool{false}, "test", false, log)

	mockContext := &IPAMContext{
		awsClient:       m.awsutils,
		maxIPsPerENI:    14,
		maxENI:          4,
		warmENITarget:   1,
		warmIPTarget:    3,
		networkClient:   m.network,
		dataStoreAccess: dsAccess,
		k8sClient:       k8sClient,
		enablePodENI:    true, // Enable pod ENI to trigger the GetPod call in DelNetwork
	}

	m.awsutils.EXPECT().GetVPCIPv4CIDRs().Return([]string{}, nil).AnyTimes()
	m.awsutils.EXPECT().GetVPCIPv6CIDRs().Return([]string{}, nil).AnyTimes()
	m.network.EXPECT().UseExternalSNAT().Return(true).AnyTimes()

	rpcServer := server{
		version:     "1.2.3",
		ipamContext: mockContext,
	}

	delReq := &pb.DelNetworkRequest{
		ClientVersion:     "1.2.3",
		NetworkName:       "net0",
		ContainerID:       "cid",
		IfName:            "eni",
		K8S_POD_NAME:      "test-pod",
		K8S_POD_NAMESPACE: "default",
		K8S_POD_UID:       "test-uid",
		Reason:            "test-reason",
	}

	resp, err := rpcServer.DelNetwork(context.TODO(), delReq)

	// Verify DelNetwork returns success when pod has already been deleted from Kubernetes.
	// The fix in GetPod() returns raw Kubernetes errors so k8serror.IsNotFound() works correctly.
	assert.NoError(t, err)
	assert.True(t, resp.Success, "DelNetwork should return success when pod is not found")
}

func TestAddNetworkRecordsAndClearsUnfilledDemand(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()

	mockContext := &IPAMContext{
		awsClient:       m.awsutils,
		networkClient:   m.network,
		primaryIP:       make(map[string]string),
		dataStoreAccess: testDatastore(),
		enableIPv4:      true,
		maxIPsPerENI:    14,
		maxENI:          4,
		warmENITarget:   1,
		warmIPTarget:    noWarmIPTarget,
		maxPods:         110,
		numNetworkCards: 1,
	}
	ds := mockContext.dataStoreAccess.GetDataStore(defaultNetworkCard)
	require.NoError(t, ds.AddENI(primaryENIid, primaryDevice, true, false, false, networkutils.CalculateRouteTableId(primaryDevice, 0), ""))

	m.awsutils.EXPECT().GetVPCIPv4CIDRs().Return([]string{}, nil).AnyTimes()
	m.network.EXPECT().UseExternalSNAT().Return(true).AnyTimes()

	rpcServer := server{version: "1.2.3", ipamContext: mockContext}
	req := func(containerID string) *pb.AddNetworkRequest {
		return &pb.AddNetworkRequest{
			ClientVersion:     "1.2.3",
			Netns:             "netns",
			NetworkName:       "net0",
			ContainerID:       containerID,
			IfName:            "eth0",
			K8S_POD_NAME:      "pod-a",
			K8S_POD_NAMESPACE: "default",
		}
	}

	for i := 0; i < 4; i++ {
		resp, err := rpcServer.AddNetwork(context.TODO(), req(fmt.Sprintf("sandbox-%d", i)))
		assert.NoError(t, err)
		assert.False(t, resp.Success, "there is no address in the data store, so the ADD fails")
	}
	assert.Equal(t, 1, mockContext.unfilledDemandCount(defaultNetworkCard),
		"four sandbox attempts by one pod are one unit of demand")

	require.NoError(t, ds.AddIPv4CidrToStore(primaryENIid, net.IPNet{IP: net.ParseIP(ipaddr01), Mask: net.IPv4Mask(255, 255, 255, 255)}, false))
	resp, err := rpcServer.AddNetwork(context.TODO(), req("sandbox-4"))
	assert.NoError(t, err)
	assert.True(t, resp.Success)
	assert.Equal(t, 0, mockContext.unfilledDemandCount(defaultNetworkCard),
		"the pod has its address, so it is no longer demand")
}

func TestAddNetworkRecordsDemandPerPod(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()

	mockContext := &IPAMContext{
		awsClient:       m.awsutils,
		networkClient:   m.network,
		primaryIP:       make(map[string]string),
		dataStoreAccess: testDatastore(),
		enableIPv4:      true,
		maxIPsPerENI:    14,
		maxENI:          4,
		warmENITarget:   1,
		warmIPTarget:    noWarmIPTarget,
		maxPods:         110,
		numNetworkCards: 1,
	}
	ds := mockContext.dataStoreAccess.GetDataStore(defaultNetworkCard)
	require.NoError(t, ds.AddENI(primaryENIid, primaryDevice, true, false, false, networkutils.CalculateRouteTableId(primaryDevice, 0), ""))

	m.awsutils.EXPECT().GetVPCIPv4CIDRs().Return([]string{}, nil).AnyTimes()
	m.network.EXPECT().UseExternalSNAT().Return(true).AnyTimes()

	rpcServer := server{version: "1.2.3", ipamContext: mockContext}
	for i := 0; i < 7; i++ {
		resp, err := rpcServer.AddNetwork(context.TODO(), &pb.AddNetworkRequest{
			ClientVersion:     "1.2.3",
			Netns:             "netns",
			NetworkName:       "net0",
			ContainerID:       fmt.Sprintf("sandbox-%d", i),
			IfName:            "eth0",
			K8S_POD_NAME:      fmt.Sprintf("pod-%d", i),
			K8S_POD_NAMESPACE: "default",
		})
		assert.NoError(t, err)
		assert.False(t, resp.Success)
	}

	assert.Equal(t, 7, mockContext.unfilledDemandCount(defaultNetworkCard),
		"seven distinct pods are seven units of demand")
}

func multiCardAddNetworkContext(m *testMocks, cards int) *IPAMContext {
	var dsList []*datastore.DataStore
	for i := 0; i < cards; i++ {
		dsList = append(dsList, datastore.NewDataStore(log, datastore.NullCheckpoint{}, false, i))
	}
	return &IPAMContext{
		awsClient:             m.awsutils,
		networkClient:         m.network,
		primaryIP:             make(map[string]string),
		dataStoreAccess:       &datastore.DataStoreAccess{DataStores: dsList},
		enableIPv4:            true,
		enableMultiNICSupport: true,
		maxIPsPerENI:          14,
		maxENI:                4,
		warmENITarget:         1,
		warmIPTarget:          noWarmIPTarget,
		maxPods:               110,
		numNetworkCards:       cards,
	}
}

func addCardAddresses(t *testing.T, c *IPAMContext, card int, addrs ...string) {
	t.Helper()
	ds := c.dataStoreAccess.GetDataStore(card)
	eniID := fmt.Sprintf("eni-card-%d", card)
	require.NoError(t, ds.AddENI(eniID, card, card == defaultNetworkCard, false, false,
		networkutils.CalculateRouteTableId(card, card), ""))
	for _, addr := range addrs {
		require.NoError(t, ds.AddIPv4CidrToStore(eniID,
			net.IPNet{IP: net.ParseIP(addr), Mask: net.IPv4Mask(255, 255, 255, 255)}, false))
	}
}

func demandByCard(c *IPAMContext, cards int) map[int]int {
	byCard := map[int]int{}
	for card := 0; card < cards; card++ {
		if n := len(c.unfilledDemand[card]); n > 0 {
			byCard[card] = n
		}
	}
	return byCard
}

func refusedAdd(t *testing.T, c *IPAMContext, podName string, multiNIC bool) {
	t.Helper()
	rpcServer := server{version: "1.2.3", ipamContext: c}
	resp, err := rpcServer.AddNetwork(context.TODO(), &pb.AddNetworkRequest{
		ClientVersion:              "1.2.3",
		Netns:                      "netns",
		NetworkName:                "net0",
		ContainerID:                "sandbox-0",
		IfName:                     "eth0",
		K8S_POD_NAME:               podName,
		K8S_POD_NAMESPACE:          "default",
		RequiresMultiNICAttachment: multiNIC,
	})
	assert.NoError(t, err)
	assert.False(t, resp.Success, "the ADD must fail, or there is no demand to record")
}

func TestAddNetworkRecordsSingleNICDemandOnOneCardOnly(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()

	c := multiCardAddNetworkContext(m, 3)
	for card := 0; card < 3; card++ {
		addCardAddresses(t, c, card)
	}
	m.awsutils.EXPECT().GetVPCIPv4CIDRs().Return([]string{}, nil).AnyTimes()
	m.network.EXPECT().UseExternalSNAT().Return(true).AnyTimes()

	refusedAdd(t, c, "pod-c", false)

	hashed := c.demandCardForPod("default/pod-c")
	assert.NotEqual(t, defaultNetworkCard, hashed, "pick a pod name off card 0, or the placement assertion proves nothing")
	assert.Equal(t, map[int]int{hashed: 1}, demandByCard(c, 3),
		"one address on any card serves this pod, so recording it on all three grows three pools and wastes two allocations, a /28 each under prefix delegation")
}

func TestAddNetworkRecordsMultiNICDemandOnEveryShortCardInOnePass(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()

	c := multiCardAddNetworkContext(m, 3)
	addCardAddresses(t, c, 0, ipaddr01)
	addCardAddresses(t, c, 1)
	addCardAddresses(t, c, 2)
	m.awsutils.EXPECT().GetVPCIPv4CIDRs().Return([]string{}, nil).AnyTimes()
	m.network.EXPECT().UseExternalSNAT().Return(true).AnyTimes()

	refusedAdd(t, c, "multi", true)

	assert.Equal(t, map[int]int{0: 1, 1: 1, 2: 1}, demandByCard(c, 3),
		"the walk stops at the first card that refuses, so cards 0 and 2 would only be discovered on later retries; card 0 is short too, since it gave its last address to an attempt whose retry arrives under a new sandbox")
}

func TestAddNetworkRecordsNoMultiNICDemandOnACardWithASpareAddress(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()

	c := multiCardAddNetworkContext(m, 3)
	addCardAddresses(t, c, 0, ipaddr01)
	addCardAddresses(t, c, 1)
	addCardAddresses(t, c, 2, ipaddr02)
	m.awsutils.EXPECT().GetVPCIPv4CIDRs().Return([]string{}, nil).AnyTimes()
	m.network.EXPECT().UseExternalSNAT().Return(true).AnyTimes()

	refusedAdd(t, c, "multi", true)

	assert.Equal(t, map[int]int{0: 1, 1: 1}, demandByCard(c, 3),
		"card 2 can serve the retry without growing, so it is not short and must not be recorded")
}
