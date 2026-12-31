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

	ec2types "github.com/aws/aws-sdk-go-v2/service/ec2/types"
	"github.com/golang/mock/gomock"

	"github.com/aws/amazon-vpc-cni-k8s/pkg/awsutils"
	"github.com/aws/amazon-vpc-cni-k8s/pkg/flowoffload"
	"github.com/aws/amazon-vpc-cni-k8s/pkg/ipamd/datastore"
	"github.com/aws/amazon-vpc-cni-k8s/pkg/networkutils"
	pb "github.com/aws/amazon-vpc-cni-k8s/rpc"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	testclient "sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

type fakeFlowOffload struct {
	added   []flowoffload.PodRef
	deleted []string
	syncs   int
}

func (f *fakeFlowOffload) PodAdded(r flowoffload.PodRef) { f.added = append(f.added, r) }
func (f *fakeFlowOffload) PodDeleted(ip net.IP, cid string) {
	f.deleted = append(f.deleted, ip.String()+" "+cid)
}
func (f *fakeFlowOffload) SyncDevices() { f.syncs++ }

// newFlowOffloadServer returns an RPC server with one ENI holding ips.
func newFlowOffloadServer(t *testing.T, ips ...string) (*server, *fakeFlowOffload) {
	t.Helper()
	m := setup(t)
	t.Cleanup(m.ctrl.Finish)
	m.awsutils.EXPECT().GetVPCIPv4CIDRs().Return([]string{"10.10.0.0/16"}, nil).AnyTimes()
	m.network.EXPECT().UseExternalSNAT().Return(true).AnyTimes()

	ds := datastore.NewDataStore(log, datastore.NullCheckpoint{}, false, 0)
	require.NoError(t, ds.AddENI("eni-1", 0, true, false, false, networkutils.CalculateRouteTableId(0, 0), ""))
	for _, ip := range ips {
		require.NoError(t, ds.AddIPv4CidrToStore("eni-1", net.IPNet{IP: net.ParseIP(ip), Mask: net.IPv4Mask(255, 255, 255, 255)}, false))
	}
	fake := &fakeFlowOffload{}
	ctx := &IPAMContext{
		awsClient:       m.awsutils,
		maxIPsPerENI:    14,
		maxENI:          4,
		warmENITarget:   1,
		networkClient:   m.network,
		enableIPv4:      true,
		dataStoreAccess: &datastore.DataStoreAccess{DataStores: []*datastore.DataStore{ds}},
		flowOffload:     fake,
	}
	withInsights(ctx)
	return &server{version: "1.2.3", ipamContext: ctx}, fake
}

func addReq(cid string) *pb.AddNetworkRequest {
	return &pb.AddNetworkRequest{
		ClientVersion: "1.2.3", Netns: "netns", NetworkName: "net0", ContainerID: cid, IfName: "eth0",
		K8S_POD_NAME: "web-0", K8S_POD_NAMESPACE: "shop",
	}
}

func delReq(cid string) *pb.DelNetworkRequest {
	return &pb.DelNetworkRequest{
		ClientVersion: "1.2.3", NetworkName: "net0", ContainerID: cid, IfName: "eth0",
		K8S_POD_NAME: "web-0", K8S_POD_NAMESPACE: "shop", Reason: "PodDeleted",
	}
}

func TestAddNetworkNotifiesFlowOffload(t *testing.T) {
	s, fake := newFlowOffloadServer(t, "192.168.1.100")
	resp, err := s.AddNetwork(context.Background(), addReq("cid-1"))
	require.NoError(t, err)
	require.True(t, resp.Success)

	require.Len(t, fake.added, 1)
	assert.Equal(t, "shop", fake.added[0].Namespace)
	assert.Equal(t, "web-0", fake.added[0].Name)
	assert.Equal(t, "cid-1", fake.added[0].ContainerID)
	assert.Equal(t, "192.168.1.100", fake.added[0].IP.String())
}

func TestAddNetworkFailureDoesNotNotifyFlowOffload(t *testing.T) {
	s, fake := newFlowOffloadServer(t) // no IPs available
	resp, _ := s.AddNetwork(context.Background(), addReq("cid-1"))
	assert.False(t, resp.Success)
	assert.Empty(t, fake.added)
}

func TestDelNetworkNotifiesFlowOffload(t *testing.T) {
	s, fake := newFlowOffloadServer(t, "192.168.1.100")
	_, err := s.AddNetwork(context.Background(), addReq("cid-1"))
	require.NoError(t, err)

	resp, err := s.DelNetwork(context.Background(), delReq("cid-1"))
	require.NoError(t, err)
	require.True(t, resp.Success)
	assert.Equal(t, []string{"192.168.1.100 cid-1"}, fake.deleted)
}

func TestDelNetworkUnknownSandboxDoesNotNotifyFlowOffload(t *testing.T) {
	s, fake := newFlowOffloadServer(t, "192.168.1.100")
	_, _ = s.DelNetwork(context.Background(), delReq("never-added"))
	assert.Empty(t, fake.deleted)
}

func TestNilFlowOffloadIsSafe(t *testing.T) {
	s, _ := newFlowOffloadServer(t, "192.168.1.100")
	s.ipamContext.flowOffload = nil
	resp, err := s.AddNetwork(context.Background(), addReq("cid-1"))
	require.NoError(t, err)
	assert.True(t, resp.Success)
	_, err = s.DelNetwork(context.Background(), delReq("cid-1"))
	assert.NoError(t, err)
}

func TestSetupENISyncsFlowOffloadDevices(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish()
	fake := &fakeFlowOffload{}
	c := &IPAMContext{
		awsClient: m.awsutils, networkClient: m.network, primaryIP: map[string]string{},
		maxENI: 4, numNetworkCards: 1, flowOffload: fake,
	}
	c.dataStoreAccess = testDatastore()
	primary := true
	addr := ipaddr01
	eni := awsutils.ENIMetadata{
		ENIID: primaryENIid, MAC: primaryMAC, DeviceNumber: primaryDevice, SubnetIPv4CIDR: primarySubnet,
		IPv4Addresses: []ec2types.NetworkInterfacePrivateIpAddress{{PrivateIpAddress: &addr, Primary: &primary}},
	}
	m.awsutils.EXPECT().GetPrimaryENI().Return(primaryENIid)
	m.network.EXPECT().GetRouteTableNumberForENI(defaultNetworkCard, gomock.Any(), primaryDevice, c.maxENI, false).Times(1)
	require.NoError(t, c.setupENI(context.Background(), eni.ENIID, eni, false, false))
	assert.Equal(t, 1, fake.syncs, "a newly set up ENI must be registered with the flowtable")

	sec := getSecondaryENIMetadata()
	m.awsutils.EXPECT().GetPrimaryENI().Return(primaryENIid)
	m.network.EXPECT().GetRouteTableNumberForENI(defaultNetworkCard, gomock.Any(), secDevice, c.maxENI, false).Times(1)
	m.network.EXPECT().SetupENINetwork(gomock.Any(), secMAC, defaultNetworkCard, secSubnet, maxENIPerNIC, false, gomock.Any(), gomock.Any()).Return(errors.New("route failed"))
	assert.Error(t, c.setupENI(context.Background(), sec.ENIID, sec, false, false))
	assert.Equal(t, 1, fake.syncs, "no sync when ENI setup fails")
}

func TestFlowOffloadGetPodWithoutKubeClient(t *testing.T) {
	c := &IPAMContext{} // kube client creation failed at startup
	_, err := c.flowOffloadGetPod("web-0", "shop")
	assert.Error(t, err, "must fail (and the pod stay on the normal datapath), not panic")
}

func TestStartFlowOffloadSkippedWithoutIPv4(t *testing.T) {
	c := &IPAMContext{enableIPv4: false, enableIPv6: true}
	c.startFlowOffload(context.Background())
	assert.Nil(t, c.flowOffload, "IPv6-only clusters do not run IPv4 flow offload")
}

func TestFlowOffloadGetPodWithoutAPIServer(t *testing.T) {
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "web-0", Namespace: "shop"}}
	c := &IPAMContext{k8sClient: testclient.NewClientBuilder().WithObjects(pod).Build(), withApiServer: false}
	_, err := c.flowOffloadGetPod("web-0", "shop")
	assert.Error(t, err, "no lookup (which could block) while ipamd runs without API server connectivity")
}

// Flow offload gets ENI MACs from what ipamd already learned while setting up
// ENIs, not from IMDS calls of its own.
func TestFlowOffloadENIMACsComeFromENISetup(t *testing.T) {
	m := setup(t)
	defer m.ctrl.Finish() // fails on any unexpected IMDS call (GetAttachedENIs)
	c := &IPAMContext{
		awsClient: m.awsutils, networkClient: m.network, primaryIP: map[string]string{},
		maxENI: 4, numNetworkCards: 1, flowOffload: &fakeFlowOffload{},
	}
	c.dataStoreAccess = testDatastore()
	primary := true
	addr := ipaddr01
	eni := awsutils.ENIMetadata{
		ENIID: primaryENIid, MAC: primaryMAC, DeviceNumber: primaryDevice, SubnetIPv4CIDR: primarySubnet,
		IPv4Addresses: []ec2types.NetworkInterfacePrivateIpAddress{{PrivateIpAddress: &addr, Primary: &primary}},
	}
	m.awsutils.EXPECT().GetPrimaryENI().Return(primaryENIid)
	m.network.EXPECT().GetRouteTableNumberForENI(defaultNetworkCard, gomock.Any(), primaryDevice, c.maxENI, false).Times(1)
	require.NoError(t, c.setupENI(context.Background(), eni.ENIID, eni, false, false))

	macs, err := c.attachedENIMACs()
	require.NoError(t, err)
	assert.Equal(t, []string{primaryMAC}, macs)
}

func TestFlowOffloadENIMACsForgetDetachedENIs(t *testing.T) {
	var e eniMACs
	assert.Empty(t, e.list())
	e.add("0A:00:00:00:00:01")
	e.add("0a:00:00:00:00:02")
	e.add("")
	assert.Equal(t, []string{"0a:00:00:00:00:01", "0a:00:00:00:00:02"}, e.list())
	e.retain([]awsutils.ENIMetadata{{MAC: "0a:00:00:00:00:02"}}) // the first ENI was detached
	assert.Equal(t, []string{"0a:00:00:00:00:02"}, e.list())
}

// SetAPIServerConnectivity (ipamd's background API check) rewrites
// withApiServer and k8sClient while the flow offload controller reads pods on
// its own goroutine. Run with -race.
func TestFlowOffloadGetPodWhileConnectivityChanges(t *testing.T) {
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "web-0", Namespace: "shop"}}
	c := &IPAMContext{k8sClient: testclient.NewClientBuilder().WithObjects(pod).Build()}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 4; i++ {
			c.SetAPIServerConnectivity(i%2 == 0)
		}
	}()
	for {
		select {
		case <-done:
			return
		default:
			_, _ = c.flowOffloadGetPod("web-0", "shop")
		}
	}
}

func TestFlowOffloadGetPodWithAPIServer(t *testing.T) {
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "web-0", Namespace: "shop"}}
	c := &IPAMContext{k8sClient: testclient.NewClientBuilder().WithObjects(pod).Build(), withApiServer: true}
	c.setFlowOffloadAPI() // as New does
	got, err := c.flowOffloadGetPod("web-0", "shop")
	require.NoError(t, err)
	assert.Equal(t, "web-0", got.Name)
}

// The pod UID from the CNI ADD reaches the controller, which uses it to check
// that the pod object it reads belongs to this sandbox.
func TestAddNetworkPassesPodUIDToFlowOffload(t *testing.T) {
	s, fake := newFlowOffloadServer(t, "192.168.1.100")
	req := addReq("cid-1")
	req.K8S_POD_UID = "uid-1"
	resp, err := s.AddNetwork(context.Background(), req)
	require.NoError(t, err)
	require.True(t, resp.Success)
	require.Len(t, fake.added, 1)
	assert.Equal(t, "uid-1", fake.added[0].UID)
}

func TestFlowOffloadAssignments(t *testing.T) {
	s, _ := newFlowOffloadServer(t, "192.168.1.100", "192.168.1.101")
	c := s.ipamContext
	_, err := s.AddNetwork(context.Background(), addReq("cid-1"))
	require.NoError(t, err)
	got := c.dataStoreAccess.GetDataStore(0).AllocatedIPs()
	require.Len(t, got, 1)
	assert.Equal(t, map[string]string{got[0].IP: "cid-1"}, c.flowOffloadAssignments())
}

// The DEL event is queued as soon as the IP is released, before the pod
// annotation update (an API call that can stall), so the controller can't
// program the released IP in between.
func TestDelNetworkNotifiesFlowOffloadBeforeAnnotatingThePod(t *testing.T) {
	s, fake := newFlowOffloadServer(t, "192.168.1.100")
	_, err := s.AddNetwork(context.Background(), addReq("cid-1"))
	require.NoError(t, err)
	var atAnnotate []string
	called := false
	s.ipamContext.enablePodIPAnnotation = true
	s.ipamContext.k8sClient = testclient.NewClientBuilder().WithInterceptorFuncs(interceptor.Funcs{
		Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
			called = true
			atAnnotate = append([]string(nil), fake.deleted...)
			return c.Get(ctx, key, obj, opts...)
		},
	}).Build()
	resp, err := s.DelNetwork(context.Background(), delReq("cid-1"))
	require.NoError(t, err)
	require.True(t, resp.Success)
	require.True(t, called, "the pod annotation was updated")
	assert.Equal(t, []string{"192.168.1.100 cid-1"}, atAnnotate)
	assert.Equal(t, []string{"192.168.1.100 cid-1"}, fake.deleted, "notified once")
}

func TestFlowOffloadOwner(t *testing.T) {
	s, _ := newFlowOffloadServer(t, "192.168.1.100", "192.168.1.101")
	c := s.ipamContext
	_, err := s.AddNetwork(context.Background(), addReq("cid-1"))
	require.NoError(t, err)
	ip := net.ParseIP(c.dataStoreAccess.GetDataStore(0).AllocatedIPs()[0].IP)
	cid, ok := c.flowOffloadOwner(ip)
	assert.True(t, ok)
	assert.Equal(t, "cid-1", cid)
	_, ok = c.flowOffloadOwner(net.ParseIP("192.168.1.250"))
	assert.False(t, ok, "unknown IP")
	_, err = s.DelNetwork(context.Background(), delReq("cid-1"))
	require.NoError(t, err)
	_, ok = c.flowOffloadOwner(ip)
	assert.False(t, ok, "released IP")
}
