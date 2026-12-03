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
	"sync"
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
	}
	tests := []struct {
		name    string
		fields  fields
		want    *pb.AddNetworkReply
		wantErr error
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
		{
			name: "failed allocating IPv6Address - PD disabled",
			fields: fields{
				managedNetworkCards: 1,
				ipV6PrefixByENIID: map[int]map[string]ENIConfig{
					0: {
						"eni-1": {IPs: []string{"2001:db8::/64"}, DeviceNumber: 0, IsPrimary: true},
					},
				},
				ipV4Enabled:             false,
				ipV6Enabled:             true,
				prefixDelegationEnabled: false,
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
					dsAccess.GetDataStore(networkCard).AddENI(eniID, eniConfig.DeviceNumber, eniConfig.IsPrimary, false, false, networkutils.CalculateRouteTableId(eniConfig.DeviceNumber, networkCard), "")
					for _, ipv4Address := range eniConfig.IPs {
						ipv4Addr := net.IPNet{IP: net.ParseIP(ipv4Address), Mask: net.IPv4Mask(255, 255, 255, 255)}
						dsAccess.GetDataStore(networkCard).AddIPv4CidrToStore(eniID, ipv4Addr, false)
					}
				}
			}

			for networkCard, eniMap := range tt.fields.ipV6PrefixByENIID {
				for eniID, eniConfig := range eniMap {
					dsAccess.GetDataStore(networkCard).AddENI(eniID, eniConfig.DeviceNumber, eniConfig.IsPrimary, false, false, networkutils.CalculateRouteTableId(eniConfig.DeviceNumber, networkCard), "")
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

			resp, err := s.AddNetwork(context.Background(), req)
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

			// Add more detailed assertion messages
			assert.Equal(t, float64(1), testutil.ToFloat64(prometheusmetrics.AddIPCnt),
				"AddIPCnt should be incremented exactly once for test case: %s", tt.name)
		})
	}
}

func TestNoAvailableIPAddrsIncrementsOncePerAdd(t *testing.T) {
	eniIDs := []string{"eni-0", "eni-1", "eni-2", "eni-3"}
	tests := []struct {
		name         string
		networkCards int
	}{
		{"single network card", 1},
		{"four network cards", 4},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			prometheusmetrics.NoAvailableIPAddrs = prometheus.NewCounter(prometheus.CounterOpts{
				Name: "awscni_no_available_ip_addresses",
				Help: "The number of pod IP assignments that fail due to no available IP addresses",
			})

			m := setup(t)
			defer m.ctrl.Finish()

			var dsList []*datastore.DataStore
			for i := 0; i < tt.networkCards; i++ {
				ds := datastore.NewDataStore(log, datastore.NullCheckpoint{}, false, i)
				ds.AddENI(eniIDs[i], i, i == 0, false, false, networkutils.CalculateRouteTableId(i, i), "")
				dsList = append(dsList, ds)
			}

			s := &server{
				version: "1.2.3",
				ipamContext: &IPAMContext{
					awsClient:       m.awsutils,
					maxIPsPerENI:    14,
					maxENI:          4,
					networkClient:   m.network,
					enableIPv4:      true,
					dataStoreAccess: &datastore.DataStoreAccess{DataStores: dsList},
				},
			}

			resp, err := s.AddNetwork(context.Background(), &pb.AddNetworkRequest{
				ClientVersion: "1.2.3",
				Netns:         "netns",
				NetworkName:   "net0",
				ContainerID:   "cid",
				IfName:        "eni",
			})
			require.NoError(t, err)
			assert.False(t, resp.Success)
			assert.Equal(t, float64(1), testutil.ToFloat64(prometheusmetrics.NoAvailableIPAddrs),
				"the counter must advance once per ADD, not once per network card")
		})
	}
}

const waitTestClientVersion = "1.2.3"

// waitTestNoSleep is shorter than the datastore's retry interval, so an elapsed
// time under it proves the request returned without waiting for a retry tick.
const waitTestNoSleep = 200 * time.Millisecond

type waitTestEnv struct {
	server *server
	stores []*datastore.DataStore
	mocks  *testMocks
}

func newWaitTestEnv(t *testing.T, networkCards, ipsPerCard int, waitPeriod time.Duration) *waitTestEnv {
	t.Helper()
	resetWaitTestMetrics()

	m := setup(t)
	m.awsutils.EXPECT().GetVPCIPv4CIDRs().Return([]string{"10.0.0.0/8"}, nil).AnyTimes()
	m.awsutils.EXPECT().GetVPCIPv6CIDRs().Return([]string{}, nil).AnyTimes()
	m.network.EXPECT().UseExternalSNAT().Return(true).AnyTimes()
	m.network.EXPECT().GetExcludeSNATCIDRs().Return(nil).AnyTimes()

	var stores []*datastore.DataStore
	for card := 0; card < networkCards; card++ {
		ds := datastore.NewDataStore(log, datastore.NullCheckpoint{}, false, card)
		require.NoError(t, ds.AddENI(waitTestENIID(card), card, card == 0, false, false,
			networkutils.CalculateRouteTableId(card, card), ""))
		for i := 0; i < ipsPerCard; i++ {
			require.NoError(t, ds.AddIPv4CidrToStore(waitTestENIID(card), waitTestCardIP(card, i), false))
		}
		stores = append(stores, ds)
	}

	return &waitTestEnv{
		server: &server{
			version: waitTestClientVersion,
			ipamContext: &IPAMContext{
				awsClient:              m.awsutils,
				maxIPsPerENI:           14,
				maxENI:                 4,
				networkClient:          m.network,
				enableIPv4:             true,
				enableMultiNICSupport:  networkCards > 1,
				dataStoreAccess:        &datastore.DataStoreAccess{DataStores: stores},
				ipAssignmentWaitPeriod: waitPeriod,
			},
		},
		stores: stores,
		mocks:  m,
	}
}

func waitTestENIID(card int) string {
	return fmt.Sprintf("eni-%d", card)
}

func waitTestCardIP(card, index int) net.IPNet {
	return net.IPNet{
		IP:   net.ParseIP(fmt.Sprintf("10.%d.0.%d", card, index+2)),
		Mask: net.IPv4Mask(255, 255, 255, 255),
	}
}

func resetWaitTestMetrics() {
	prometheusmetrics.AddIPWaitCnt = prometheus.NewCounter(prometheus.CounterOpts{
		Name: "awscni_add_ip_wait_count",
		Help: "The number of pod IP assignments that waited for an address to become available in the datastore",
	})
	prometheusmetrics.NoAvailableIPAddrs = prometheus.NewCounter(prometheus.CounterOpts{
		Name: "awscni_no_available_ip_addresses",
		Help: "The number of pod IP assignments that fail due to no available IP addresses",
	})
	prometheusmetrics.AddIPCnt = prometheus.NewCounter(prometheus.CounterOpts{
		Name: "awscni_add_ip_req_count",
		Help: "Number of add IP address requests",
	})
}

func waitTestAddRequest(containerID string, multiNIC bool) *pb.AddNetworkRequest {
	return &pb.AddNetworkRequest{
		ClientVersion:              waitTestClientVersion,
		Netns:                      "netns",
		NetworkName:                "net0",
		ContainerID:                containerID,
		IfName:                     "eni",
		RequiresMultiNICAttachment: multiNIC,
	}
}

func (env *waitTestEnv) parkAdds(n int) func() {
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			_, _ = env.server.AddNetwork(context.Background(), waitTestAddRequest(fmt.Sprintf("cid-parked-%d", id), false))
		}(i)
	}
	return wg.Wait
}

func TestWaitPeriodZeroIsOnePass(t *testing.T) {
	env := newWaitTestEnv(t, 1, 0, 0)
	defer env.mocks.ctrl.Finish()

	start := time.Now()
	resp, err := env.server.AddNetwork(context.Background(), waitTestAddRequest("cid", false))
	elapsed := time.Since(start)

	require.NoError(t, err)
	assert.False(t, resp.Success)
	assert.Less(t, elapsed, waitTestNoSleep,
		"with the wait disabled the pass must run once and return without sleeping")
	assert.Equal(t, float64(0), testutil.ToFloat64(prometheusmetrics.AddIPWaitCnt),
		"a disabled wait must not be counted as a wait")
	assert.Equal(t, float64(1), testutil.ToFloat64(prometheusmetrics.NoAvailableIPAddrs))
}

func TestWaitTimeoutReturnsTodaysError(t *testing.T) {
	const period = time.Second
	env := newWaitTestEnv(t, 1, 0, period)
	defer env.mocks.ctrl.Finish()

	start := time.Now()
	resp, err := env.server.AddNetwork(context.Background(), waitTestAddRequest("cid", false))
	elapsed := time.Since(start)

	require.NoError(t, err)
	assert.False(t, resp.Success)
	assert.Empty(t, resp.IPAllocationMetadata)
	assert.GreaterOrEqual(t, elapsed, period)
	assert.Less(t, elapsed, 2*period)
	assert.Equal(t, float64(1), testutil.ToFloat64(prometheusmetrics.AddIPWaitCnt),
		"the counter must advance once per request that waits, not once per attempt")
	assert.Equal(t, float64(1), testutil.ToFloat64(prometheusmetrics.NoAvailableIPAddrs))
}

func TestWaiterServedMidWait(t *testing.T) {
	const period = 3 * time.Second
	const arrival = 300 * time.Millisecond
	env := newWaitTestEnv(t, 1, 0, period)
	defer env.mocks.ctrl.Finish()

	go func() {
		time.Sleep(arrival)
		_ = env.stores[0].AddIPv4CidrToStore(waitTestENIID(0), waitTestCardIP(0, 0), false)
	}()

	start := time.Now()
	resp, err := env.server.AddNetwork(context.Background(), waitTestAddRequest("cid", false))
	elapsed := time.Since(start)

	require.NoError(t, err)
	assert.True(t, resp.Success)
	require.Len(t, resp.IPAllocationMetadata, 1)
	assert.Equal(t, "10.0.0.2", resp.IPAllocationMetadata[0].IPv4Addr)
	assert.GreaterOrEqual(t, elapsed, arrival)
	assert.Less(t, elapsed, period)
	assert.Equal(t, float64(1), testutil.ToFloat64(prometheusmetrics.AddIPWaitCnt))
	assert.Equal(t, float64(0), testutil.ToFloat64(prometheusmetrics.NoAvailableIPAddrs),
		"an ADD served mid-wait is not a failed assignment")
}

func TestTimeoutDoesNotMultiplyAcrossNetworkCards(t *testing.T) {
	const period = time.Second
	env := newWaitTestEnv(t, 4, 0, period)
	defer env.mocks.ctrl.Finish()

	start := time.Now()
	resp, err := env.server.AddNetwork(context.Background(), waitTestAddRequest("cid", false))
	elapsed := time.Since(start)

	require.NoError(t, err)
	assert.False(t, resp.Success)
	assert.GreaterOrEqual(t, elapsed, period)
	assert.Less(t, elapsed, 2*period,
		"the bound is per ADD, not per network card: four empty cards must cost one period")
	assert.Equal(t, float64(1), testutil.ToFloat64(prometheusmetrics.NoAvailableIPAddrs))
}

func TestNonExhaustionErrorFailsFast(t *testing.T) {
	env := newWaitTestEnv(t, 1, 0, 5*time.Second)
	defer env.mocks.ctrl.Finish()
	env.server.ipamContext.enableIPv4 = false
	env.server.ipamContext.enableIPv6 = true

	start := time.Now()
	resp, err := env.server.AddNetwork(context.Background(), waitTestAddRequest("cid", false))
	elapsed := time.Since(start)

	require.NoError(t, err)
	assert.False(t, resp.Success)
	assert.Less(t, elapsed, waitTestNoSleep,
		"an error other than datastore exhaustion must not be retried")
	assert.Equal(t, float64(0), testutil.ToFloat64(prometheusmetrics.AddIPWaitCnt))
	assert.Equal(t, float64(0), testutil.ToFloat64(prometheusmetrics.NoAvailableIPAddrs))
}

func TestPartialMultiNICReentryIsIdempotent(t *testing.T) {
	const period = 3 * time.Second
	const arrival = 300 * time.Millisecond
	env := newWaitTestEnv(t, 3, 0, period)
	defer env.mocks.ctrl.Finish()

	require.NoError(t, env.stores[0].AddIPv4CidrToStore(waitTestENIID(0), waitTestCardIP(0, 0), false))
	require.NoError(t, env.stores[1].AddIPv4CidrToStore(waitTestENIID(1), waitTestCardIP(1, 0), false))

	go func() {
		time.Sleep(arrival)
		_ = env.stores[2].AddIPv4CidrToStore(waitTestENIID(2), waitTestCardIP(2, 0), false)
	}()

	start := time.Now()
	resp, err := env.server.AddNetwork(context.Background(), waitTestAddRequest("cid", true))
	elapsed := time.Since(start)

	require.NoError(t, err)
	assert.True(t, resp.Success)

	// Without these two the fixture could serve every card on the first pass and
	// the test would assert nothing about re-entry.
	require.GreaterOrEqual(t, elapsed, arrival,
		"the third card was already populated, so the retry loop was never entered")
	require.Equal(t, float64(1), testutil.ToFloat64(prometheusmetrics.AddIPWaitCnt),
		"the request did not enter the wait, so re-entry was never exercised")

	require.Len(t, resp.IPAllocationMetadata, 3,
		"a pod partly served on earlier cards must not double-append on re-entry")

	seen := map[string]bool{}
	for _, md := range resp.IPAllocationMetadata {
		assert.False(t, seen[md.IPv4Addr], "address %s appears twice", md.IPv4Addr)
		seen[md.IPv4Addr] = true
	}
	assert.Equal(t, 1, env.stores[0].GetIPStats("4").AssignedIPs,
		"a retried pass assigned a second address on an already-served card")
}

func TestDatastoreLockIsFreeThroughoutWait(t *testing.T) {
	const period = 1500 * time.Millisecond
	env := newWaitTestEnv(t, 1, 0, period)
	defer env.mocks.ctrl.Finish()

	join := env.parkAdds(8)

	deadline := time.Now().Add(period)
	probes := 0
	var worst time.Duration
	for time.Now().Before(deadline) {
		start := time.Now()
		env.stores[0].GetIPStats("4")
		if d := time.Since(start); d > worst {
			worst = d
		}
		probes++
		time.Sleep(10 * time.Millisecond)
	}
	join()

	assert.Greater(t, probes, 20, "the probe loop must have run during the wait")
	assert.Less(t, worst, 100*time.Millisecond,
		"the datastore lock must be acquirable throughout the wait, worst probe %s", worst)
}

func TestUnassignCompletesWhileAddsAreWaiting(t *testing.T) {
	const period = 1500 * time.Millisecond
	env := newWaitTestEnv(t, 1, 1, period)
	defer env.mocks.ctrl.Finish()

	held, err := env.server.AddNetwork(context.Background(), waitTestAddRequest("cid-held", false))
	require.NoError(t, err)
	require.True(t, held.Success)

	join := env.parkAdds(8)
	time.Sleep(200 * time.Millisecond)

	start := time.Now()
	_, ip, _, _, _, err := env.stores[0].UnassignPodIPAddress(datastore.IPAMKey{
		ContainerID: "cid-held",
		IfName:      "eni",
		NetworkName: "net0",
	})
	elapsed := time.Since(start)
	join()

	require.NoError(t, err)
	assert.Equal(t, "10.0.0.2", ip)
	assert.Less(t, elapsed, 100*time.Millisecond,
		"an unassign must not block behind parked ADDs, took %s", elapsed)
}

func TestDelNetworkCompletesWhileAddsAreWaiting(t *testing.T) {
	const period = 1500 * time.Millisecond
	env := newWaitTestEnv(t, 1, 1, period)
	defer env.mocks.ctrl.Finish()

	held, err := env.server.AddNetwork(context.Background(), waitTestAddRequest("cid-held", false))
	require.NoError(t, err)
	require.True(t, held.Success)

	join := env.parkAdds(8)
	time.Sleep(200 * time.Millisecond)

	start := time.Now()
	del, err := env.server.DelNetwork(context.Background(), &pb.DelNetworkRequest{
		ClientVersion: waitTestClientVersion,
		NetworkName:   "net0",
		ContainerID:   "cid-held",
		IfName:        "eni",
		Reason:        "PodDeleted",
	})
	elapsed := time.Since(start)
	join()

	require.NoError(t, err)
	assert.True(t, del.Success)
	assert.Less(t, elapsed, 200*time.Millisecond,
		"a DEL must not block behind parked ADDs, took %s", elapsed)
}

func TestWaitEndsWhenTheClientGivesUp(t *testing.T) {
	const period = 10 * time.Second
	const giveUpAfter = 300 * time.Millisecond
	env := newWaitTestEnv(t, 1, 0, period)
	defer env.mocks.ctrl.Finish()

	ctx, cancel := context.WithTimeout(context.Background(), giveUpAfter)
	defer cancel()

	start := time.Now()
	resp, err := env.server.AddNetwork(ctx, waitTestAddRequest("cid", false))
	elapsed := time.Since(start)

	require.NoError(t, err)
	assert.False(t, resp.Success)
	assert.GreaterOrEqual(t, elapsed, giveUpAfter)
	assert.Less(t, elapsed, period,
		"a cancelled request must stop waiting rather than run to the bound, took %s", elapsed)
	assert.Equal(t, float64(1), testutil.ToFloat64(prometheusmetrics.NoAvailableIPAddrs))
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
