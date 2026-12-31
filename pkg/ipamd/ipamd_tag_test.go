package ipamd

import (
	"context"
	"errors"
	"net"
	"os"
	"testing"

	"github.com/aws/amazon-vpc-cni-k8s/pkg/awsutils"
	"github.com/aws/amazon-vpc-cni-k8s/pkg/ipamd/datastore"
	"github.com/aws/amazon-vpc-cni-k8s/pkg/networkutils"
	"github.com/aws/amazon-vpc-cni-k8s/pkg/vpc"
	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/vishvananda/netlink"
	v1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

var errThrottled = errors.New("RequestLimitExceeded: Request limit exceeded")

func TestNodeInitTagFailureIsNotFatal(t *testing.T) {
	tests := []struct {
		name        string
		failENIs    []string
		trunk       string
		wantPending []string
	}{
		{"primary ENI tag fails", []string{primaryENIid}, "", []string{primaryENIid}},
		{"secondary ENI tag fails", []string{secENIid}, "", []string{secENIid}},
		{"all tags fail", []string{primaryENIid, secENIid}, "", []string{primaryENIid, secENIid}},
		{"trunk ENI is never tagged", []string{secENIid}, secENIid, nil},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			m := setup(t)
			defer m.ctrl.Finish()
			ctx := context.Background()

			mockContext := &IPAMContext{
				awsClient:       m.awsutils,
				k8sClient:       m.k8sClient,
				maxIPsPerENI:    14,
				maxENI:          4,
				warmENITarget:   1,
				warmIPTarget:    3,
				numNetworkCards: 1,
				primaryIP:       make(map[string]string),
				networkClient:   m.network,
				dataStoreAccess: &datastore.DataStoreAccess{
					DataStores: []*datastore.DataStore{datastore.NewDataStore(log, datastore.NewTestCheckpoint(datastore.CheckpointData{Version: datastore.CheckpointFormatVersion}), false, defaultNetworkCard)},
				},
				myNodeName:    myNodeName,
				enableIPv4:    true,
				withApiServer: true,
			}
			mockContext.unmanagedENI = make([]int, mockContext.numNetworkCards)

			eni1, eni2, _ := getDummyENIMetadata()
			fail := map[string]bool{}
			for _, id := range tc.failENIs {
				fail[id] = true
			}
			var tagged []string
			m.awsutils.EXPECT().TagENI(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
				func(_ context.Context, id string, _ map[string]string) error {
					assert.NotEqual(t, tc.trunk, id, "trunk ENI must not be tagged")
					tagged = append(tagged, id)
					if fail[id] {
						return errThrottled
					}
					return nil
				}).AnyTimes()

			var cidrs []string
			m.awsutils.EXPECT().GetENILimit().Return(4)
			m.awsutils.EXPECT().GetENIIPv4Limit().Return(14)
			m.awsutils.EXPECT().GetNetworkCards().Return([]vpc.NetworkCard{{NetworkCardIndex: 0, MaximumNetworkInterfaces: 4}}).AnyTimes()
			m.awsutils.EXPECT().SetUnmanagedNetworkCards(gomock.Any()).AnyTimes()
			m.awsutils.EXPECT().IsUnmanagedNIC(gomock.Any()).Return(false).AnyTimes()
			m.awsutils.EXPECT().IsEfaOnlyENI(gomock.Any(), gomock.Any()).Return(false).AnyTimes()
			m.awsutils.EXPECT().GetIPv4sFromEC2(gomock.Any(), eni1.ENIID).AnyTimes().Return(eni1.IPv4Addresses, nil)
			m.awsutils.EXPECT().GetIPv4sFromEC2(gomock.Any(), eni2.ENIID).AnyTimes().Return(eni2.IPv4Addresses, nil)
			m.awsutils.EXPECT().IsUnmanagedENI(gomock.Any()).Return(false).AnyTimes()
			m.network.EXPECT().GetRouteTableNumberForENI(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), false).AnyTimes()

			primaryIP := net.ParseIP(ipaddr01)
			m.awsutils.EXPECT().GetVPCIPv4CIDRs().AnyTimes().Return(cidrs, nil)
			m.awsutils.EXPECT().GetPrimaryENImac().Return("")
			m.network.EXPECT().SetupHostNetwork(cidrs, "", &primaryIP, false, false).Return(nil)
			m.network.EXPECT().CleanUpStaleAWSChains(true, false).Return(nil)
			m.awsutils.EXPECT().GetPrimaryENI().AnyTimes().Return(primaryENIid)
			m.awsutils.EXPECT().RefreshSGIDs(gomock.Any(), gomock.Any(), gomock.Any()).AnyTimes().Return(nil)
			resp := awsutils.DescribeAllENIsResult{
				ENIMetadata:             []awsutils.ENIMetadata{eni1, eni2},
				TagMap:                  map[string]awsutils.TagMap{},
				TrunkENI:                tc.trunk,
				EFAENIs:                 make(map[string]bool),
				EFAOnlyENIByNetworkCard: []string{""},
				ENIsByNetworkCard:       [][]string{defaultNetworkCard: {eni1.ENIID, eni2.ENIID}},
			}
			m.awsutils.EXPECT().DescribeAllENIs(gomock.Any()).Return(resp, nil)
			m.awsutils.EXPECT().SetEFAOnlyENIs(resp.EFAOnlyENIByNetworkCard).Times(1)
			m.network.EXPECT().SetupENINetwork(gomock.Any(), gomock.Any(), defaultNetworkCard, gomock.Any(), maxENIPerNIC, gomock.Any(), gomock.Any(), gomock.Any()).AnyTimes()
			m.awsutils.EXPECT().GetLocalIPv4().Return(primaryIP).AnyTimes()
			var rules []netlink.Rule
			m.network.EXPECT().GetRuleList(false).Return(rules, nil).AnyTimes()
			m.network.EXPECT().UpdateRuleListBySrc(gomock.Any(), gomock.Any()).AnyTimes()
			m.network.EXPECT().GetExternalServiceCIDRs().Return(nil).AnyTimes()
			m.network.EXPECT().UpdateExternalServiceIpRules(gomock.Any(), gomock.Any()).AnyTimes()

			maxPods, _ := resource.ParseQuantity("500")
			m.k8sClient.Create(ctx, &v1.Node{
				TypeMeta:   metav1.TypeMeta{Kind: "Node"},
				ObjectMeta: metav1.ObjectMeta{Name: myNodeName},
				Spec:       v1.NodeSpec{ProviderID: testNodeProviderID},
				Status:     v1.NodeStatus{Capacity: v1.ResourceList{v1.ResourcePods: maxPods}},
			})
			m.awsutils.EXPECT().InitHyperPodFromProviderID(ctx, testNodeProviderID).Return(nil).Times(1)
			m.awsutils.EXPECT().AllocIPAddresses(gomock.Any(), gomock.Any(), gomock.Any()).AnyTimes()
			os.Setenv("MY_NODE_NAME", myNodeName)

			assert.NoError(t, mockContext.nodeInit(ctx))
			var pending []string
			for id := range mockContext.eniTagPending {
				pending = append(pending, id)
			}
			assert.ElementsMatch(t, tc.wantPending, pending)
			assert.Equal(t, 2, len(mockContext.dataStoreAccess.GetDataStore(defaultNetworkCard).GetENIInfos().ENIs))

			// the next reconcile retries exactly the ENIs that failed at init
			tagged, fail = nil, map[string]bool{}
			m.awsutils.EXPECT().GetAttachedENIs().Return([]awsutils.ENIMetadata{eni1, eni2}, nil)
			mockContext.nodeIPPoolReconcile(ctx, 0)
			assert.ElementsMatch(t, tc.wantPending, tagged)
			assert.Empty(t, mockContext.eniTagPending)
		})
	}
}

func TestNodeIPPoolReconcileRetriesPendingTags(t *testing.T) {
	tests := []struct {
		name         string
		disable      bool
		tagErr       error
		wantTagCalls int
		wantPending  bool
	}{
		{"tag succeeds on retry", false, nil, 1, false},
		{"tag still throttled keeps it pending", false, errThrottled, 1, true},
		{"provisioning disabled drops it without tagging", true, nil, 0, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			m := setup(t)
			defer m.ctrl.Finish()
			ctx := context.Background()

			mockContext := &IPAMContext{
				awsClient:       m.awsutils,
				networkClient:   m.network,
				primaryIP:       make(map[string]string),
				maxENI:          4,
				numNetworkCards: 1,
				dataStoreAccess: testDatastore(),
			}
			meta := getPrimaryENIMetadata()
			m.awsutils.EXPECT().GetPrimaryENI().AnyTimes().Return(primaryENIid)
			m.awsutils.EXPECT().IsUnmanagedENI(primaryENIid).AnyTimes().Return(false)
			m.awsutils.EXPECT().IsUnmanagedNIC(meta.NetworkCard).AnyTimes().Return(false)
			m.awsutils.EXPECT().SetUnmanagedNetworkCards(gomock.Any()).AnyTimes()
			m.awsutils.EXPECT().IsEfaOnlyENI(defaultNetworkCard, primaryENIid).AnyTimes().Return(false)
			m.awsutils.EXPECT().GetIPv4sFromEC2(gomock.Any(), primaryENIid).AnyTimes().Return(meta.IPv4Addresses, nil)
			m.awsutils.EXPECT().GetAttachedENIs().Return([]awsutils.ENIMetadata{meta}, nil).AnyTimes()
			m.awsutils.EXPECT().DescribeAllENIs(gomock.Any()).Return(awsutils.DescribeAllENIsResult{
				ENIMetadata:             []awsutils.ENIMetadata{meta},
				TagMap:                  map[string]awsutils.TagMap{},
				EFAENIs:                 map[string]bool{},
				EFAOnlyENIByNetworkCard: []string{""},
				ENIsByNetworkCard:       [][]string{defaultNetworkCard: {primaryENIid}},
			}, nil).AnyTimes()
			m.network.EXPECT().GetRouteTableNumberForENI(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), false).AnyTimes()

			// first reconcile adds the ENI to the datastore; its tag call is the existing new-ENI path
			m.awsutils.EXPECT().TagENI(gomock.Any(), primaryENIid, gomock.Any()).Return(nil).Times(1)
			mockContext.nodeIPPoolReconcile(ctx, 0)

			mockContext.disableENIProvisioning = tc.disable
			mockContext.eniTagPending = map[string]awsutils.TagMap{primaryENIid: {"k": "v"}}
			if tc.wantTagCalls > 0 {
				m.awsutils.EXPECT().TagENI(gomock.Any(), primaryENIid, awsutils.TagMap{"k": "v"}).Return(tc.tagErr).Times(tc.wantTagCalls)
			}
			mockContext.nodeIPPoolReconcile(ctx, 0)
			assert.Equal(t, tc.wantPending, len(mockContext.eniTagPending) == 1)
			assert.Equal(t, 1, len(mockContext.dataStoreAccess.GetDataStore(defaultNetworkCard).GetENIInfos().ENIs))
		})
	}
}

func TestNodeIPPoolReconcilePendingTagSkipsAndCleanup(t *testing.T) {
	pendingTags := awsutils.TagMap{"k": "v"}
	freshTags := awsutils.TagMap{"fresh": "1"}
	tests := []struct {
		name         string
		trunk        bool
		disable      bool
		notInStore   bool
		detached     bool
		notPending   bool
		wantTags     awsutils.TagMap
		wantTagCalls int
		wantENIs     int
	}{
		{name: "secondary ENI in the datastore is retried", wantTags: pendingTags, wantTagCalls: 1, wantENIs: 2},
		{name: "trunk ENI is dropped without tagging", trunk: true, wantENIs: 2},
		{name: "provisioning disabled drops it without tagging", disable: true, wantENIs: 2},
		{name: "detached ENI is dropped without tagging", detached: true, wantENIs: 1},
		{name: "ENI added by reconcile is tagged once and not retried", notInStore: true, wantTags: freshTags, wantTagCalls: 1, wantENIs: 2},
		{name: "nothing pending makes no tag call", notPending: true, wantENIs: 2},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			m := setup(t)
			defer m.ctrl.Finish()
			ctx := context.Background()

			mockContext := &IPAMContext{
				awsClient:              m.awsutils,
				networkClient:          m.network,
				primaryIP:              make(map[string]string),
				maxENI:                 4,
				numNetworkCards:        1,
				dataStoreAccess:        testDatastore(),
				disableENIProvisioning: tc.disable,
			}
			mockContext.enableManageUntaggedMode = true
			ds := mockContext.dataStoreAccess.GetDataStore(defaultNetworkCard)
			assert.NoError(t, ds.AddENI(primaryENIid, primaryDevice, true, false, false, networkutils.CalculateRouteTableId(primaryDevice, 0), ""))
			if !tc.notInStore {
				assert.NoError(t, ds.AddENI(secENIid, secDevice, false, tc.trunk, false, networkutils.CalculateRouteTableId(secDevice, 0), ""))
			}
			if !tc.notPending {
				mockContext.eniTagPending = map[string]awsutils.TagMap{secENIid: pendingTags}
			}

			primary, secondary := getPrimaryENIMetadata(), getSecondaryENIMetadata()
			attached := []awsutils.ENIMetadata{primary, secondary}
			if tc.detached {
				attached = attached[:1]
			}
			m.awsutils.EXPECT().GetAttachedENIs().Return(attached, nil)
			m.awsutils.EXPECT().GetPrimaryENI().AnyTimes().Return(primaryENIid)
			m.awsutils.EXPECT().IsUnmanagedENI(gomock.Any()).AnyTimes().Return(false)
			m.awsutils.EXPECT().IsUnmanagedNIC(gomock.Any()).AnyTimes().Return(false)
			m.awsutils.EXPECT().IsEfaOnlyENI(gomock.Any(), gomock.Any()).AnyTimes().Return(false)
			m.awsutils.EXPECT().SetUnmanagedNetworkCards(gomock.Any()).AnyTimes()
			m.awsutils.EXPECT().SetUnmanagedENIs(gomock.Any()).AnyTimes()
			m.awsutils.EXPECT().GetIPv4sFromEC2(gomock.Any(), primaryENIid).AnyTimes().Return(primary.IPv4Addresses, nil)
			m.awsutils.EXPECT().GetIPv4sFromEC2(gomock.Any(), secENIid).AnyTimes().Return(secondary.IPv4Addresses, nil)
			m.network.EXPECT().GetRouteTableNumberForENI(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), false).AnyTimes()
			m.network.EXPECT().SetupENINetwork(gomock.Any(), secMAC, defaultNetworkCard, secSubnet, maxENIPerNIC, gomock.Any(), gomock.Any(), gomock.Any()).AnyTimes()
			if tc.notInStore {
				m.awsutils.EXPECT().DescribeAllENIs(gomock.Any()).Return(awsutils.DescribeAllENIsResult{
					ENIMetadata:             attached,
					TagMap:                  map[string]awsutils.TagMap{secENIid: freshTags},
					EFAENIs:                 map[string]bool{},
					EFAOnlyENIByNetworkCard: []string{""},
					ENIsByNetworkCard:       [][]string{defaultNetworkCard: {primaryENIid, secENIid}},
				}, nil)
			}
			// gomock fails the test on any other TagENI call, including one for the primary ENI.
			m.awsutils.EXPECT().TagENI(gomock.Any(), secENIid, tc.wantTags).Return(nil).Times(tc.wantTagCalls)

			mockContext.nodeIPPoolReconcile(ctx, 0)

			assert.Empty(t, mockContext.eniTagPending)
			assert.Equal(t, tc.wantENIs, len(ds.GetENIInfos().ENIs))
		})
	}
}
