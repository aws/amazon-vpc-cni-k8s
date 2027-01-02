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
	"fmt"
	"net"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/aws/amazon-vpc-cni-k8s/pkg/netlinkwrapper"
	"github.com/aws/amazon-vpc-cni-k8s/pkg/networkutils"
	"github.com/vishvananda/netlink"
	"golang.org/x/sys/unix"

	"github.com/aws/amazon-vpc-cni-k8s/pkg/utils/logger"
	"github.com/aws/amazon-vpc-cni-k8s/utils"
	"github.com/aws/amazon-vpc-cni-k8s/utils/prometheusmetrics"
	"github.com/pkg/errors"
	"github.com/prometheus/client_golang/prometheus"
)

const (
	// minENILifeTime is the shortest time before we consider deleting a newly created ENI
	minENILifeTime = 1 * time.Minute

	// vethCreationGracePeriod covers a pod whose IP was assigned but whose CNI ADD has not created the host veth yet.
	vethCreationGracePeriod = 1 * time.Minute

	// envIPCooldownPeriod (default 30 seconds) specifies the time after pod deletion before an IP can be assigned to a new pod
	envIPCooldownPeriod = "IP_COOLDOWN_PERIOD"

	// DuplicatedENIError is an error when caller tries to add an duplicate ENI to data store
	DuplicatedENIError = "data store: duplicate ENI"

	// IPAlreadyInStoreError is an error when caller tries to add an duplicate IP address to data store
	IPAlreadyInStoreError = "datastore: IP already in data store"

	// UnknownIPError is an error when caller tries to delete an IP which is unknown to data store
	UnknownIPError = "datastore: unknown IP"

	// IPInUseError is an error when caller tries to delete an IP where IP is still assigned to a Pod
	IPInUseError = "datastore: IP is used and can not be deleted"

	// ENIInUseError is an error when caller tries to delete an ENI where there are IP still assigned to a pod
	ENIInUseError = "datastore: ENI is used and can not be deleted"

	// UnknownENIError is an error when caller tries to access an ENI which is unknown to datastore
	UnknownENIError = "datastore: unknown ENI"
)

// On IPAMD/datastore restarts, we need to determine which pod IPs are already allocated. In VPC CNI <= 1.6,
// this was done by querying kubelet's CRI. This required scary access to the CRI socket, which could result
// in race conditions with the CRI's internal logic. Therefore, we transitioned to storing IP allocations
// ourselves in a persistent file (similar to host-ipam CNI plugin).
//
// The migration process took place over a series of phases:
//   Phase 0 (<= CNI 1.6): Read/write from CRI only
//   Phase 1 (CNI 1.7): Read from CRI. Write to CRI+file
//   Phase 2 (CNI 1.8): Read from file. Write to CRI+file
//   Phase 3 (CNI 1.12+): Read/write from file only
//
// Now that phase 3 has completed, IPAMD has no CRI dependency.

// Placeholders used for unknown values
const backfillNetworkName = "_migrated-from-cri"
const backfillNetworkIface = "unknown"

// ErrUnknownPod is an error when there is no pod in data store matching pod name, namespace, sandbox id
var ErrUnknownPod = errors.New("datastore: unknown pod")

// ErrPodUIDMismatch is an error when the pod with a DEL request's name and namespace has a different UID
var ErrPodUIDMismatch = errors.New("pod UID mismatch")

// ErrNoAvailableIPInDataStore is an error when IPAM cannot assign an IP address from the datastore
var ErrNoAvailableIPInDataStore = errors.New("AssignPodIPAddress: no available IP/Prefix addresses")

// IPAMKey is the IPAM primary key.  Quoting CNI spec:
//
//	Plugins that store state should do so using a primary key of
//	(network name, CNI_CONTAINERID, CNI_IFNAME).
type IPAMKey struct {
	NetworkName string `json:"networkName"`
	ContainerID string `json:"containerID"`
	IfName      string `json:"ifName"`
}

// IsZero returns true if object is equal to the golang zero/null value.
func (k IPAMKey) IsZero() bool {
	return k == IPAMKey{}
}

// String() implements the fmt.Stringer interface.
func (k IPAMKey) String() string {
	return fmt.Sprintf("%s/%s/%s", k.NetworkName, k.ContainerID, k.IfName)
}

// IPAMMetadata is the metadata associated with IP allocations.
type IPAMMetadata struct {
	K8SPodNamespace string `json:"k8sPodNamespace,omitempty"`
	K8SPodName      string `json:"k8sPodName,omitempty"`
	InterfacesCount int    `json:"interfacesCount,omitempty"`
}

// ENI represents a single ENI. Exported fields will be marshaled for introspection.
type ENI struct {
	// AWS ENI ID
	ID         string
	createTime time.Time
	// IsPrimary indicates whether ENI is a primary ENI
	IsPrimary bool
	// IsTrunk indicates whether this ENI is used to provide pods with dedicated ENIs
	IsTrunk bool
	// IsEFA indicates whether this ENI is tagged as an EFA
	IsEFA bool
	// DeviceNumber is the device number of ENI (0 means the primary ENI)
	DeviceNumber int
	// IPv4Addresses shows whether each address is assigned, the key is IP address, which must
	// be in dot-decimal notation with no leading zeros and no whitespace(eg: "10.1.0.253")
	// Key is the IP address - PD: "IP/28" and SIP: "IP/32"
	AvailableIPv4Cidrs map[string]*CidrInfo
	//IPv6CIDRs contains information tied to IPv6 Prefixes attached to the ENI
	IPv6Cidrs map[string]*CidrInfo
	// IsExcludedForPodIPs indicates whether this ENI should be excluded from pod IP allocation
	IsExcludedForPodIPs bool
	// RouteTableID is the route table ID associated with the ENI on the host
	RouteTableID int
	// SubnetID is the subnet which the ENI was created
	SubnetID string
}

// AddressInfo contains information about an IP, Exported fields will be marshaled for introspection.
type AddressInfo struct {
	Address string

	IPAMKey        IPAMKey
	IPAMMetadata   IPAMMetadata
	AssignedTime   time.Time
	UnassignedTime time.Time

	// routeTableUnknown is set when the address was restored to an ENI with another route table than the one its
	// pod was set up with.
	routeTableUnknown bool
}

// CidrInfo
type CidrInfo struct {
	// Either v4/v6 Host or LPM Prefix
	Cidr net.IPNet
	// Key is individual IP addresses from the Prefix - /32 (v4) or /128 (v6)
	IPAddresses map[string]*AddressInfo
	// true if Cidr here is an LPM prefix
	IsPrefix bool
	// IP Address Family of the Cidr
	AddressFamily string
}

func (cidr *CidrInfo) Size() int {
	ones, bits := cidr.Cidr.Mask.Size()
	return (1 << (bits - ones))
}

func (e *ENI) findAddressForSandbox(ipamKey IPAMKey) (*CidrInfo, *AddressInfo) {
	// Either v4 or v6 for now.
	// Check in V4 prefixes
	for _, availableCidr := range e.AvailableIPv4Cidrs {
		for _, addr := range availableCidr.IPAddresses {
			if addr.IPAMKey == ipamKey {
				return availableCidr, addr
			}
		}
	}

	// Check in V6 prefixes
	for _, availableCidr := range e.IPv6Cidrs {
		for _, addr := range availableCidr.IPAddresses {
			if addr.IPAMKey == ipamKey {
				return availableCidr, addr
			}
		}
	}
	return nil, nil
}

// AssignedIPv4Addresses is the number of IP addresses already assigned
func (e *ENI) AssignedIPv4Addresses() int {
	count := 0
	for _, availableCidr := range e.AvailableIPv4Cidrs {
		count += availableCidr.AssignedIPAddressesInCidr()
	}
	return count
}

// AssignedIPv6Addresses is the number of IPv6 addresses already assigned
func (e *ENI) AssignedIPv6Addresses() int {
	count := 0
	for _, availableCidr := range e.IPv6Cidrs {
		count += availableCidr.AssignedIPAddressesInCidr()
	}
	return count
}

// AssignedIPAddressesInCidr is the number of IP addresses already assigned in the IPv4 CIDR
func (cidr *CidrInfo) AssignedIPAddressesInCidr() int {
	count := 0
	//SIP : This will run just once and count will be 0 if addr is not assigned or addr is not allocated yet(unused IP)
	//PD : This will return count of number /32 assigned in /28 CIDR.
	for _, addr := range cidr.IPAddresses {
		if addr.Assigned() {
			count++
		}
	}
	return count
}

type CidrStats struct {
	AssignedIPs int
	CooldownIPs int
}

// Gets number of assigned IPs and the IPs in cooldown from a given CIDR
func (cidr *CidrInfo) GetIPStatsFromCidr(ipCooldownPeriod time.Duration) CidrStats {
	stats := CidrStats{}
	for _, addr := range cidr.IPAddresses {
		if addr.Assigned() {
			stats.AssignedIPs++
		} else if addr.inCoolingPeriod(ipCooldownPeriod) {
			stats.CooldownIPs++
		}
	}
	return stats
}

// Assigned returns true iff the address is allocated to a pod/sandbox.
func (addr AddressInfo) Assigned() bool {
	return !addr.IPAMKey.IsZero()
}

// getCooldownPeriod returns the time duration in seconds configured by the IP_COOLDOWN_PERIOD env variable
func getCooldownPeriod() time.Duration {
	cooldownVal, err, _ := utils.GetIntFromStringEnvVar(envIPCooldownPeriod, 30)
	if err != nil {
		return 30 * time.Second
	}
	return time.Duration(cooldownVal) * time.Second
}

// InCoolingPeriod checks whether an addr is in ipCooldownPeriod
func (addr AddressInfo) inCoolingPeriod(ipCooldownPeriod time.Duration) bool {
	return time.Since(addr.UnassignedTime) <= ipCooldownPeriod
}

// ENIPool is a collection of ENI, keyed by ENI ID
type ENIPool map[string]*ENI

// AssignedIPv4Addresses is the number of IP addresses already assigned
func (p *ENIPool) AssignedIPv4Addresses() int {
	count := 0
	for _, eni := range *p {
		count += eni.AssignedIPv4Addresses()
	}
	return count
}

// FindAddressForSandbox returns ENI and AddressInfo or (nil, nil) if not found
func (p *ENIPool) FindAddressForSandbox(ipamKey IPAMKey) (*ENI, *CidrInfo, *AddressInfo) {
	for _, eni := range *p {
		if availableCidr, addr := eni.findAddressForSandbox(ipamKey); addr != nil && availableCidr != nil {
			return eni, availableCidr, addr
		}
	}
	return nil, nil, nil
}

// orphanedAddress is an assignment whose IP left the pool through a forced removal. It is kept so the IP is not
// handed to another pod while the original pod may still be running, and is restored if the IP comes back.
type orphanedAddress struct {
	AddressInfo
	deviceNumber int
	routeTableID int
}

func ipv4CheckpointEntry(addr *AddressInfo) CheckpointEntry {
	return CheckpointEntry{
		IPAMKey:             addr.IPAMKey,
		IPv4:                addr.Address,
		AllocationTimestamp: addr.AssignedTime.UnixNano(),
		Metadata:            addr.IPAMMetadata,
	}
}

// PodIPInfo contains pod's IP and the device number of the ENI
type PodIPInfo struct {
	IPAMKey IPAMKey
	// IP is the IPv4 address of pod
	IP string
	// DeviceNumber is the device number of the ENI
	DeviceNumber int
}

// DataStore contains node level ENI/IP
type DataStore struct {
	total            int
	assigned         int
	allocatedPrefix  int
	eniPool          ENIPool
	lock             sync.Mutex
	log              logger.Logger
	backingStore     Checkpointer
	netLink          netlinkwrapper.NetLink
	isPDEnabled      bool
	ipCooldownPeriod time.Duration
	networkCard      int
	orphans          map[string]*orphanedAddress
}

// ENIInfos contains ENI IP information
type ENIInfos struct {
	// TotalIPs is the total number of IP addresses
	TotalIPs int
	// assigned is the number of IP addresses that has been assigned
	AssignedIPs int
	// ENIs contains ENI IP pool information
	ENIs map[string]ENI
}

// NewDataStore returns DataStore structure
func NewDataStore(log logger.Logger, backingStore Checkpointer, isPDEnabled bool, networkCard int) *DataStore {
	return &DataStore{
		eniPool:          make(ENIPool),
		log:              log,
		backingStore:     backingStore,
		netLink:          netlinkwrapper.NewNetLink(),
		isPDEnabled:      isPDEnabled,
		ipCooldownPeriod: getCooldownPeriod(),
		networkCard:      networkCard,
		orphans:          make(map[string]*orphanedAddress),
	}
}

// SetNetLink replaces the netlink client used to look up host veths, for tests outside this package.
func (ds *DataStore) SetNetLink(netLink netlinkwrapper.NetLink) {
	ds.netLink = netLink
}

// CheckpointFormatVersion is the version stamp used on stored checkpoints.
const CheckpointFormatVersion = "vpc-cni-ipam/1"

// CheckpointData is the format of stored checkpoints. Note this is
// deliberately a "dumb" format since efficiency is less important
// than version stability here.
type CheckpointData struct {
	Version     string            `json:"version"`
	Allocations []CheckpointEntry `json:"allocations"`
}

// CheckpointEntry is a "row" in the conceptual IPAM datastore, as stored
// in checkpoints.
type CheckpointEntry struct {
	IPAMKey
	IPv4                string       `json:"ipv4,omitempty"`
	IPv6                string       `json:"ipv6,omitempty"`
	AllocationTimestamp int64        `json:"allocationTimestamp"`
	Metadata            IPAMMetadata `json:"metadata"`
}

// ReadBackingStore initializes the IP allocation state from the
// configured backing store. Should be called before using data store.
func (ds *DataStore) ReadBackingStore(isv6Enabled bool) error {
	var data CheckpointData

	// Read from checkpoint file
	ds.log.Infof("Begin ipam state recovery from backing store")

	if err := ds.backingStore.Restore(&data); err != nil {
		// Assume that no file == no containers are currently in use, e.g. a fresh reboot just cleared everything out.
		// This is ok, and no-op.
		if os.IsNotExist(err) {
			ds.log.Debugf("backing store doesn't exists, assuming bootstrap on a new node")
			return nil
		}
		return errors.Wrap(err, "failed ipam state recovery from backing store")
	}
	if data.Version != CheckpointFormatVersion {
		return errors.Errorf("failed ipam state recovery due to unexpected checkpointVersion: %v/%v", data.Version, CheckpointFormatVersion)
	}
	if normalizedData, err := ds.normalizeCheckpointDataByPodVethExistence(data); err != nil {
		return errors.Wrap(err, "failed normalize checkpoint data with veth check")
	} else {
		data = normalizedData
	}

	ds.lock.Lock()
	defer ds.lock.Unlock()

	for _, allocation := range data.Allocations {
		ipAddr := net.ParseIP(allocation.IPv4)
		if isv6Enabled {
			ipAddr = net.ParseIP(allocation.IPv6)
		}
		found := false
	eniloop:
		for _, eni := range ds.eniPool {
			eniCidrs := eni.AvailableIPv4Cidrs
			if isv6Enabled {
				ds.log.Debugf("v6 is enabled")
				eniCidrs = eni.IPv6Cidrs
			}
			for _, cidr := range eniCidrs {
				ds.log.Debugf("Checking if IP: %v belongs to CIDR: %v", ipAddr, cidr.Cidr)
				if cidr.Cidr.Contains(ipAddr) {
					// Found!
					found = true
					if _, ok := cidr.IPAddresses[ipAddr.String()]; ok {
						return errors.New(IPAlreadyInStoreError)
					}
					addr := &AddressInfo{Address: ipAddr.String()}
					cidr.IPAddresses[ipAddr.String()] = addr
					ds.assignPodIPAddressUnsafe(addr, allocation.IPAMKey, allocation.Metadata, time.Unix(0, allocation.AllocationTimestamp))
					ds.log.Debugf("Recovered %s => %s/%s", allocation.IPAMKey, eni.ID, addr.Address)
					// Increment ENI IP usage upon finding assigned ips
					prometheusmetrics.EniIPsInUse.WithLabelValues(eni.ID).Inc()
					// Update prometheus for ips per cidr
					// Secondary IP mode will have /32:1 and Prefix mode will have /28:<number of /32s>
					prometheusmetrics.IpsPerCidr.With(prometheus.Labels{"cidr": cidr.Cidr.String()}).Inc()
					break eniloop
				}
			}
		}
		if !found {
			// IPv6 prefixes are never force-removed, so only an IPv4 allocation can be missing from the pool.
			if isv6Enabled || ipAddr == nil {
				ds.log.Infof("datastore: Sandbox %s uses unknown IP Address %s - presuming stale/dead",
					allocation.IPAMKey, ipAddr.String())
				continue
			}
			ds.log.Warnf("datastore: Sandbox %s uses IP %s that is not on any attached ENI, keeping it reserved until the pod is deleted",
				allocation.IPAMKey, ipAddr.String())
			ds.orphans[ipAddr.String()] = &orphanedAddress{AddressInfo: AddressInfo{
				Address:      ipAddr.String(),
				IPAMKey:      allocation.IPAMKey,
				IPAMMetadata: allocation.Metadata,
				AssignedTime: time.Unix(0, allocation.AllocationTimestamp),
			}}
		}
	}

	// Some entries may have been purged during recovery, so write to backing store
	if err := ds.writeBackingStoreUnsafe(); err != nil {
		ds.log.Warnf("Unable to update backing store after restoration: %v", err)
	}

	ds.log.Debugf("Completed ipam state recovery")
	return nil
}

func (ds *DataStore) writeBackingStoreUnsafe() error {
	allocations := make([]CheckpointEntry, 0, ds.assigned)

	for _, eni := range ds.eniPool {
		// Loop through ENI's v4 prefixes
		for _, assignedAddr := range eni.AvailableIPv4Cidrs {
			for _, addr := range assignedAddr.IPAddresses {
				if addr.Assigned() {
					allocations = append(allocations, ipv4CheckpointEntry(addr))
				}
			}
		}
		// Loop through ENI's v6 prefixes
		for _, assignedAddr := range eni.IPv6Cidrs {
			for _, addr := range assignedAddr.IPAddresses {
				if addr.Assigned() {
					entry := CheckpointEntry{
						IPAMKey:             addr.IPAMKey,
						IPv6:                addr.Address,
						AllocationTimestamp: addr.AssignedTime.UnixNano(),
						Metadata:            addr.IPAMMetadata,
					}
					allocations = append(allocations, entry)
				}
			}
		}
	}
	for _, orphan := range ds.orphans {
		if orphan.Assigned() {
			allocations = append(allocations, ipv4CheckpointEntry(&orphan.AddressInfo))
		}
	}

	data := CheckpointData{
		Version:     CheckpointFormatVersion,
		Allocations: allocations,
	}

	return ds.backingStore.Checkpoint(&data)
}

// AddENI add ENI to data store
func (ds *DataStore) AddENI(eniID string, deviceNumber int, isPrimary, isTrunk, isEFA bool, routeTableID int, subnetID string) error {
	ds.lock.Lock()
	defer ds.lock.Unlock()

	ds.log.Debugf("DataStore add an ENI %s", eniID)

	_, ok := ds.eniPool[eniID]
	if ok {
		return errors.New(DuplicatedENIError)
	}
	ds.eniPool[eniID] = &ENI{
		createTime:         time.Now(),
		IsPrimary:          isPrimary,
		IsTrunk:            isTrunk,
		IsEFA:              isEFA,
		ID:                 eniID,
		DeviceNumber:       deviceNumber,
		AvailableIPv4Cidrs: make(map[string]*CidrInfo),
		IPv6Cidrs:          make(map[string]*CidrInfo),
		RouteTableID:       routeTableID,
		SubnetID:           subnetID,
	}

	prometheusmetrics.Enis.Set(float64(len(ds.eniPool)))
	// Initialize ENI IPs In Use to 0 when an ENI is created
	prometheusmetrics.EniIPsInUse.WithLabelValues(eniID).Set(0)
	return nil
}

// SetENIExcludedForPodIPs marks an ENI as excluded from pod IP allocation
func (ds *DataStore) SetENIExcludedForPodIPs(eniID string, excluded bool) error {
	ds.lock.Lock()
	defer ds.lock.Unlock()

	eni, ok := ds.eniPool[eniID]
	if !ok {
		return errors.New(UnknownENIError)
	}

	eni.IsExcludedForPodIPs = excluded
	if excluded {
		ds.log.Infof("ENI %s marked as excluded from pod IP allocation", eniID)
	} else {
		ds.log.Infof("ENI %s marked as available for pod IP allocation", eniID)
	}
	return nil
}

// IsENIExcludedForPodIPs returns whether an ENI is excluded from pod IP allocation
func (ds *DataStore) IsENIExcludedForPodIPs(eniID string) bool {
	ds.lock.Lock()
	defer ds.lock.Unlock()

	eni, ok := ds.eniPool[eniID]
	if !ok {
		return false
	}

	return eni.IsExcludedForPodIPs
}

// AddIPv4AddressToStore adds IPv4 CIDR of an ENI to data store
func (ds *DataStore) AddIPv4CidrToStore(eniID string, ipv4Cidr net.IPNet, isPrefix bool) error {
	ds.lock.Lock()
	defer ds.lock.Unlock()

	strIPv4Cidr := ipv4Cidr.String()
	ds.log.Infof("Adding %s to DS for %s", strIPv4Cidr, eniID)
	curENI, ok := ds.eniPool[eniID]
	if !ok {
		ds.log.Infof("unknown ENI")
		return errors.New("add ENI's IP to datastore: unknown ENI")
	}
	// Already there
	_, ok = curENI.AvailableIPv4Cidrs[strIPv4Cidr]
	if ok {
		ds.log.Infof("IP already in DS")
		return errors.New(IPAlreadyInStoreError)
	}

	newCidrInfo := &CidrInfo{
		Cidr:          ipv4Cidr,
		IPAddresses:   make(map[string]*AddressInfo),
		IsPrefix:      isPrefix,
		AddressFamily: "4",
	}

	curENI.AvailableIPv4Cidrs[strIPv4Cidr] = newCidrInfo
	ds.orphanMovedAddressesUnsafe(curENI, newCidrInfo)
	ds.restoreOrphansUnsafe(curENI, newCidrInfo)

	ds.total += newCidrInfo.Size()
	if isPrefix {
		ds.allocatedPrefix++
		prometheusmetrics.TotalPrefixes.Set(float64(ds.allocatedPrefix))
	}
	prometheusmetrics.TotalIPs.Set(float64(ds.total))

	ds.log.Infof("Added ENI(%s)'s IP/Prefix %s to datastore", eniID, strIPv4Cidr)
	return nil
}

func (ds *DataStore) DelIPv4CidrFromStore(eniID string, cidr net.IPNet, force bool) error {
	ds.lock.Lock()
	defer ds.lock.Unlock()

	curENI, ok := ds.eniPool[eniID]
	if !ok {
		ds.log.Debugf("Unknown ENI %s while deleting the CIDR", eniID)
		return errors.New(UnknownENIError)
	}
	strIPv4Cidr := cidr.String()

	var deletableCidr *CidrInfo
	deletableCidr, ok = curENI.AvailableIPv4Cidrs[strIPv4Cidr]
	if !ok {
		ds.log.Debugf("Unknown %s CIDR", strIPv4Cidr)
		return errors.New(UnknownIPError)
	}

	// SIP case : This runs just once
	// PD case : if (force is false) then if there are any unassigned IPs, those will get freed but the first assigned IP will
	//  break the loop, should be fine since freed IPs will be reused for new pods.
	for _, addr := range deletableCidr.IPAddresses {
		if addr.Assigned() {
			if !force {
				return errors.New(IPInUseError)
			}
			prometheusmetrics.ForceRemovedIPs.Inc()
			ds.orphanAddressUnsafe(curENI, deletableCidr, addr)
		}
	}
	ds.total -= deletableCidr.Size()
	if deletableCidr.IsPrefix {
		ds.allocatedPrefix--
		prometheusmetrics.TotalPrefixes.Set(float64(ds.allocatedPrefix))
	}
	prometheusmetrics.TotalIPs.Set(float64(ds.total))
	delete(curENI.AvailableIPv4Cidrs, strIPv4Cidr)
	ds.log.Infof("Deleted ENI(%s)'s IP/Prefix %s from datastore", eniID, strIPv4Cidr)
	ds.restoreOrphansToPoolUnsafe()

	return nil
}

// DelIPv6CidrFromStore deletes IPv6 CIDR from the datastore
func (ds *DataStore) DelIPv6CidrFromStore(eniID string, cidr net.IPNet, force bool) error {
	ds.lock.Lock()
	defer ds.lock.Unlock()

	curENI, ok := ds.eniPool[eniID]
	if !ok {
		ds.log.Debugf("Unknown ENI %s while deleting the IPv6 CIDR", eniID)
		return errors.New(UnknownENIError)
	}
	strIPv6Cidr := cidr.String()

	var deletableCidr *CidrInfo
	deletableCidr, ok = curENI.IPv6Cidrs[strIPv6Cidr]
	if !ok {
		ds.log.Debugf("Unknown IPv6 CIDR %s", strIPv6Cidr)
		return errors.New(UnknownIPError)
	}

	// IPv6 only uses prefix delegation, check for any assigned IPs
	updateBackingStore := false
	for _, addr := range deletableCidr.IPAddresses {
		if addr.Assigned() {
			if !force {
				return errors.New(IPInUseError)
			}
			prometheusmetrics.ForceRemovedIPs.Inc()
			ds.unassignPodIPAddressUnsafe(addr)
			updateBackingStore = true
		}
	}
	if updateBackingStore {
		if err := ds.writeBackingStoreUnsafe(); err != nil {
			ds.log.Warnf("Unable to update backing store: %v", err)
			// Continuing because 'force'
		}
	}
	ds.total -= deletableCidr.Size()
	if deletableCidr.IsPrefix {
		ds.allocatedPrefix--
		prometheusmetrics.TotalPrefixes.Set(float64(ds.allocatedPrefix))
	}
	prometheusmetrics.TotalIPs.Set(float64(ds.total))
	delete(curENI.IPv6Cidrs, strIPv6Cidr)
	ds.log.Infof("Deleted ENI(%s)'s IPv6 Prefix %s from datastore", eniID, strIPv6Cidr)

	return nil
}

// AddIPv6AddressToStore adds IPv6 CIDR of an ENI to data store
func (ds *DataStore) AddIPv6CidrToStore(eniID string, ipv6Cidr net.IPNet, isPrefix bool) error {
	ds.lock.Lock()
	defer ds.lock.Unlock()

	strIPv6Cidr := ipv6Cidr.String()
	ds.log.Debugf("Adding %s to DS for %s", strIPv6Cidr, eniID)
	curENI, ok := ds.eniPool[eniID]
	ds.log.Debugf("ENI in pool %s", ok)

	if !ok {
		ds.log.Debugf("unkown ENI")
		return errors.New("add ENI's IP to datastore: unknown ENI")
	}
	// Check if already present in datastore.
	_, ok = curENI.IPv6Cidrs[strIPv6Cidr]
	ds.log.Debugf("IP not in DS")
	if ok {
		ds.log.Debugf("IPv6 prefix %s already in DS", strIPv6Cidr)
		return errors.New(IPAlreadyInStoreError)
	}

	ds.log.Debugf("Assigning IPv6CIDRs")
	if curENI.IPv6Cidrs == nil {
		curENI.IPv6Cidrs = make(map[string]*CidrInfo)
	}
	curENI.IPv6Cidrs[strIPv6Cidr] = &CidrInfo{
		Cidr:          ipv6Cidr,
		IPAddresses:   make(map[string]*AddressInfo),
		IsPrefix:      isPrefix,
		AddressFamily: "6",
	}
	ds.total += curENI.IPv6Cidrs[strIPv6Cidr].Size()
	if isPrefix {
		ds.allocatedPrefix++
	}
	prometheusmetrics.TotalIPs.Set(float64(ds.total))

	ds.log.Debugf("Added ENI(%s)'s IP/Prefix %s to datastore", eniID, strIPv6Cidr)
	return nil
}

func (ds *DataStore) AssignPodIPAddress(ipamKey IPAMKey, ipamMetadata IPAMMetadata, isIPv4Enabled bool, isIPv6Enabled bool) (ipv4Address string,
	ipv6Address string, deviceNumber int, routeTableId int, err error) {
	//Currently it's either v4 or v6. Dual Stack mode isn't supported.
	if isIPv4Enabled {
		ipv4Address, deviceNumber, routeTableId, err = ds.AssignPodIPv4Address(ipamKey, ipamMetadata)
	} else if isIPv6Enabled {
		ipv6Address, deviceNumber, routeTableId, err = ds.AssignPodIPv6Address(ipamKey, ipamMetadata)
	}
	return ipv4Address, ipv6Address, deviceNumber, routeTableId, err
}

// AssignPodIPv6Address assigns an IPv6 address to a pod.
// Returns the assigned IPv6 address, device number, route table ID, and an error.
func (ds *DataStore) AssignPodIPv6Address(ipamKey IPAMKey, ipamMetadata IPAMMetadata) (ipv6Address string, deviceNumber int, routeTableId int, err error) {
	ds.lock.Lock()
	defer ds.lock.Unlock()

	if !ds.isPDEnabled {
		return "", -1, 0, fmt.Errorf("PD is not enabled. V6 is only supported in PD mode")
	}
	ds.log.Debugf("AssignPodIPv6Address: IPv6 address pool stats: assigned %d", ds.assigned)

	if eni, _, addr := ds.eniPool.FindAddressForSandbox(ipamKey); addr != nil {
		ds.log.Infof("AssignPodIPv6Address: duplicate pod assign for sandbox %s", ipamKey)
		return addr.Address, eni.DeviceNumber, eni.RouteTableID, nil
	}

	// In IPv6 Prefix Delegation mode, eniPool will only have Primary ENI.
	for _, eni := range ds.eniPool {
		// Skip ENIs that are excluded from pod IP allocation
		if eni.IsExcludedForPodIPs {
			ds.log.Debugf("Skipping ENI %s as it is excluded from pod IP allocation", eni.ID)
			continue
		}

		if len(eni.IPv6Cidrs) == 0 {
			continue
		}
		for _, V6Cidr := range eni.IPv6Cidrs {
			if !V6Cidr.IsPrefix {
				continue
			}
			ipv6Address, err = ds.getFreeIPv6AddrFromCidr(V6Cidr)
			if err != nil {
				ds.log.Debugf("Unable to get IP address from prefix: %v", err)
				//In v6 mode, we (should) only have one CIDR/Prefix. So, we can bail out but we will let the loop
				//exit instead.
				continue
			}
			ds.log.Debugf("New v6 IP from PD pool- %s", ipv6Address)
			addr := &AddressInfo{Address: ipv6Address}
			V6Cidr.IPAddresses[ipv6Address] = addr

			ds.assignPodIPAddressUnsafe(addr, ipamKey, ipamMetadata, time.Now())
			if err := ds.writeBackingStoreUnsafe(); err != nil {
				ds.log.Warnf("Failed to update backing store: %v", err)
				// Important! Unwind assignment
				ds.unassignPodIPAddressUnsafe(addr)
				//Remove the IP from eni DB
				delete(V6Cidr.IPAddresses, addr.Address)
				return "", -1, 0, err
			}
			// Increment ENI IP usage on pod IPv6 allocation
			prometheusmetrics.EniIPsInUse.WithLabelValues(eni.ID).Inc()
			return addr.Address, eni.DeviceNumber, eni.RouteTableID, nil
		}
	}
	prometheusmetrics.NoAvailableIPAddrs.Inc()
	return "", -1, 0, ErrNoAvailableIPInDataStore
}

// assignmentCandidate is one place a new pod IP can come from: an IPv4 CIDR together with the
// ENI it hangs off.
type assignmentCandidate struct {
	eni  *ENI
	cidr *CidrInfo

	// The ranking keys below are only filled in by candidatesForAssignment in prefix
	// delegation mode, the one mode it orders. They stay zero everywhere else.
	canServe     bool
	cidrAssigned int
	eniAssigned  int
}

// candidatesForAssignment returns every CIDR pod IP allocation may draw from, in the order it
// should consider them. The caller must hold ds.lock: the candidates point into the datastore.
//
// Two things are worth reclaiming on a node: a /28 prefix, which EC2 only takes back once all
// 16 of its addresses are unassigned, and an ENI, which can only be detached once it holds no
// pods at all. Both need the pods packed together rather than spread out, so candidates are
// ranked by
//
//  1. whether the CIDR can serve an address at all. A prefix whose addresses are all either
//     assigned or still in IP_COOLDOWN_PERIOD has none to hand out, and a full prefix would
//     otherwise carry the highest rank below and be tried first on every pod add.
//  2. assigned addresses in the CIDR, descending. A new pod fills a gap in a prefix that is
//     already in use before it opens one that is still empty. No separate "prefer a used
//     prefix" rule is needed, since empty prefixes count 0 and so sort last on their own.
//  3. pods on the ENI, descending. This picks the ENI a new prefix is opened on, and decides
//     between two equally full prefixes on different ENIs.
//  4. device number, then the CIDR string, so the walk is reproducible across ipamd restarts.
//
// The CIDR is checked before the ENI, and that costs ENI packing nothing. A prefix that holds
// some pods always sits on an ENI that holds pods too, so taking an address from it never puts
// the first pod on an empty ENI. An ENI with no pods stays empty and can still be detached.
//
// Ordering does not defeat IP_COOLDOWN_PERIOD. A prefix that was recently full has no servable
// address, so under churn faster than the cooldown window allocation lands on emptier prefixes
// that still hold never-touched addresses - the opposite of packing. Only a shorter cooldown
// window fixes that; candidate order cannot.
//
// Secondary IP mode is deliberately left in Go map order. There every CidrInfo is a single /32,
// so an assigned one counts 1 and a free one counts 0, and fullest-first would sort every
// assigned address ahead of every free one. getUnusedIP fails on an assigned /32, so the loop
// would work through all of them before reaching the first address it can actually hand out -
// O(assigned) wasted attempts per pod add, where map order finds a free address in roughly one.
// Ordering the ENIs alone would help there, since ENI detach works the same in both modes, but
// that needs a guard of its own against a fully used ENI ranking first.
func (ds *DataStore) candidatesForAssignment() []assignmentCandidate {
	var candidates []assignmentCandidate
	for _, eni := range ds.eniPool {
		// Skip ENIs that are excluded from pod IP allocation
		if eni.IsExcludedForPodIPs {
			ds.log.Debugf("Skipping ENI %s as it is excluded from pod IP allocation", eni.ID)
			continue
		}
		for _, cidr := range eni.AvailableIPv4Cidrs {
			candidates = append(candidates, assignmentCandidate{eni: eni, cidr: cidr})
		}
	}
	if !ds.isPDEnabled || len(candidates) < 2 {
		return candidates
	}

	// GetIPStatsFromCidr counts the assigned and the cooling addresses in the one pass over the
	// CIDR that ranking needs anyway, and this runs on the pod add path. Once those two cover
	// every address the CIDR holds, nothing in it can be handed out.
	podsPerENI := make(map[string]int, len(ds.eniPool))
	for i := range candidates {
		stats := candidates[i].cidr.GetIPStatsFromCidr(ds.ipCooldownPeriod)
		candidates[i].cidrAssigned = stats.AssignedIPs
		candidates[i].canServe = stats.AssignedIPs+stats.CooldownIPs < candidates[i].cidr.Size()
		podsPerENI[candidates[i].eni.ID] += stats.AssignedIPs
	}
	for i := range candidates {
		candidates[i].eniAssigned = podsPerENI[candidates[i].eni.ID]
	}

	sort.Slice(candidates, func(a, b int) bool {
		if candidates[a].canServe != candidates[b].canServe {
			return candidates[a].canServe
		}
		if candidates[a].cidrAssigned != candidates[b].cidrAssigned {
			return candidates[a].cidrAssigned > candidates[b].cidrAssigned
		}
		if candidates[a].eniAssigned != candidates[b].eniAssigned {
			return candidates[a].eniAssigned > candidates[b].eniAssigned
		}
		if candidates[a].eni.DeviceNumber != candidates[b].eni.DeviceNumber {
			return candidates[a].eni.DeviceNumber < candidates[b].eni.DeviceNumber
		}
		return candidates[a].cidr.Cidr.String() < candidates[b].cidr.Cidr.String()
	})
	return candidates
}

// AssignPodIPv4Address assigns an IPv4 address to pod
// It returns the assigned IPv4 address, device number, route table ID, and error
func (ds *DataStore) AssignPodIPv4Address(ipamKey IPAMKey, ipamMetadata IPAMMetadata) (ipv4address string, deviceNumber int, routeTableId int, err error) {
	ds.lock.Lock()
	defer ds.lock.Unlock()

	ds.log.Debugf("AssignPodIPv4Address: IP address pool stats: total %d, assigned %d", ds.total, ds.assigned)

	if eni, _, addr := ds.eniPool.FindAddressForSandbox(ipamKey); addr != nil {
		ds.log.Infof("AssignPodIPv4Address: duplicate pod assign for sandbox %s", ipamKey)
		return addr.Address, eni.DeviceNumber, eni.RouteTableID, nil
	}

	for _, candidate := range ds.candidatesForAssignment() {
		eni, availableCidr := candidate.eni, candidate.cidr
		var addr *AddressInfo
		var strPrivateIPv4 string
		var err error

		if (ds.isPDEnabled && availableCidr.IsPrefix) || (!ds.isPDEnabled && !availableCidr.IsPrefix) {
			strPrivateIPv4, err = ds.getFreeIPv4AddrfromCidr(availableCidr)
			if err != nil {
				// Names the ENI, so an ENI running out of addresses is still visible here when
				// a later candidate serves the pod and the allocation as a whole succeeds.
				ds.log.Debugf("Unable to get IP address from CIDR on ENI %s: %v", eni.ID, err)
				// Check in next CIDR
				continue
			}
			ds.log.Debugf("New IP from CIDR pool- %s", strPrivateIPv4)
			if availableCidr.IPAddresses == nil {
				availableCidr.IPAddresses = make(map[string]*AddressInfo)
			}
			// Update prometheus for ips per cidr
			// Secondary IP mode will have /32:1 and Prefix mode will have /28:<number of /32s>
			prometheusmetrics.IpsPerCidr.With(prometheus.Labels{"cidr": availableCidr.Cidr.String()}).Inc()
		} else {
			// This can happen during upgrade or PD enable/disable knob toggle
			// ENI can have prefixes attached and no space for SIPs or vice versa
			continue
		}

		addr = availableCidr.IPAddresses[strPrivateIPv4]
		if addr == nil {
			// addr is nil when we are using a new IP from prefix or SIP pool
			// if addr is out of cooldown or not assigned, we can reuse addr
			addr = &AddressInfo{Address: strPrivateIPv4}
			ds.log.Debugf("Allocating new IP %s from CIDR %s for pod", strPrivateIPv4, availableCidr.Cidr.String())
		} else if !addr.UnassignedTime.IsZero() {
			// IP was previously used and is being reassigned
			timeSinceFree := time.Since(addr.UnassignedTime)
			ds.log.Debugf("Reassigning IP %s (was free for %v)", addr.Address, timeSinceFree.Round(time.Second))
		}

		availableCidr.IPAddresses[strPrivateIPv4] = addr
		ds.assignPodIPAddressUnsafe(addr, ipamKey, ipamMetadata, time.Now())

		if err := ds.writeBackingStoreUnsafe(); err != nil {
			ds.log.Warnf("Failed to update backing store: %v", err)
			// Important! Unwind assignment
			ds.unassignPodIPAddressUnsafe(addr)
			// Remove the IP from eni DB
			delete(availableCidr.IPAddresses, addr.Address)
			// Update prometheus for ips per cidr
			prometheusmetrics.IpsPerCidr.With(prometheus.Labels{"cidr": availableCidr.Cidr.String()}).Dec()
			return "", -1, 0, err
		}
		// Increment ENI IP usage on pod IPv4 allocation
		prometheusmetrics.EniIPsInUse.WithLabelValues(eni.ID).Inc()
		return addr.Address, eni.DeviceNumber, eni.RouteTableID, nil
	}

	// Reached only when no candidate could serve, so every ENI allocation may draw from came up
	// empty. The candidate walk interleaves ENIs, so the per-ENI report belongs here rather
	// than inside the walk.
	for _, eni := range ds.eniPool {
		if !eni.IsExcludedForPodIPs {
			ds.log.Debugf("AssignPodIPv4Address: ENI %s does not have available addresses", eni.ID)
		}
	}

	prometheusmetrics.NoAvailableIPAddrs.Inc()
	ds.log.Errorf("DataStore has no available IP/Prefix addresses")
	return "", -1, 0, ErrNoAvailableIPInDataStore
}

// assignPodIPAddressUnsafe mark Address as assigned.
func (ds *DataStore) assignPodIPAddressUnsafe(addr *AddressInfo, ipamKey IPAMKey, ipamMetadata IPAMMetadata, assignedTime time.Time) {
	ds.log.Infof("assignPodIPAddressUnsafe: Assign IP %v to sandbox %s with metadata %+v",
		addr.Address, ipamKey, ipamMetadata)

	if addr.Assigned() {
		panic("addr already assigned")
	}
	addr.IPAMKey = ipamKey // This marks the addr as assigned
	addr.IPAMMetadata = ipamMetadata
	addr.AssignedTime = assignedTime

	ds.assigned++
	// Prometheus gauge
	prometheusmetrics.AssignedIPs.Set(float64(ds.assigned))
}

// unassignPodIPAddressUnsafe mark Address as unassigned.
func (ds *DataStore) unassignPodIPAddressUnsafe(addr *AddressInfo) {
	if !addr.Assigned() {
		// Already unassigned
		return
	}
	ds.log.Infof("unassignPodIPAddressUnsafe: Unassign IP %v from sandbox %s",
		addr.Address, addr.IPAMKey)
	addr.IPAMKey = IPAMKey{} // unassign the addr
	addr.IPAMMetadata = IPAMMetadata{}
	ds.assigned--
	// Prometheus gauge
	prometheusmetrics.AssignedIPs.Set(float64(ds.assigned))
}

type DataStoreStats struct {
	// Total number of addresses allocated
	TotalIPs int
	// Total number of prefixes allocated
	TotalPrefixes int

	// Number of assigned addresses
	AssignedIPs int
	// Number of addresses in cooldown
	CooldownIPs int
}

func (stats *DataStoreStats) String() string {
	return fmt.Sprintf("Total IPs/Prefixes = %d/%d, AssignedIPs/CooldownIPs: %d/%d",
		stats.TotalIPs, stats.TotalPrefixes, stats.AssignedIPs, stats.CooldownIPs)
}

func (stats *DataStoreStats) AvailableAddresses() int {
	return stats.TotalIPs - stats.AssignedIPs
}

// GetIPStats returns DataStoreStats for addressFamily
func (ds *DataStore) GetIPStats(addressFamily string) *DataStoreStats {
	ds.lock.Lock()
	defer ds.lock.Unlock()

	stats := &DataStoreStats{
		TotalPrefixes: ds.allocatedPrefix,
	}
	for _, eni := range ds.eniPool {
		// Skip excluded ENIs when calculating available IPs for pod allocation
		if eni.IsExcludedForPodIPs {
			continue
		}

		AssignedCIDRs := eni.AvailableIPv4Cidrs
		if addressFamily == "6" {
			AssignedCIDRs = eni.IPv6Cidrs
		}
		for _, cidr := range AssignedCIDRs {
			if addressFamily == "4" && ((ds.isPDEnabled && cidr.IsPrefix) || (!ds.isPDEnabled && !cidr.IsPrefix)) {
				cidrStats := cidr.GetIPStatsFromCidr(ds.ipCooldownPeriod)
				stats.AssignedIPs += cidrStats.AssignedIPs
				stats.CooldownIPs += cidrStats.CooldownIPs
				stats.TotalIPs += cidr.Size()
			} else if addressFamily == "6" {
				stats.AssignedIPs += cidr.AssignedIPAddressesInCidr()
				stats.TotalIPs += cidr.Size()
			}
		}
	}
	return stats
}

// GetTrunkENI returns the trunk ENI ID or an empty string
func (ds *DataStore) GetTrunkENI() string {
	ds.lock.Lock()
	defer ds.lock.Unlock()
	for _, eni := range ds.eniPool {
		if eni.IsTrunk {
			return eni.ID
		}
	}
	return ""
}

// GetEFAENIs returns the a map containing all attached EFA ENIs
func (ds *DataStore) GetEFAENIs() map[string]bool {
	ds.lock.Lock()
	defer ds.lock.Unlock()
	ret := make(map[string]bool)
	for _, eni := range ds.eniPool {
		if eni.IsEFA {
			ret[eni.ID] = true
		}
	}
	return ret
}

// IsRequiredForWarmIPTarget determines if this ENI has warm IPs that are required to fulfill whatever WARM_IP_TARGET is set to.
func (ds *DataStore) isRequiredForWarmIPTarget(warmIPTarget int, eni *ENI) bool {
	otherWarmIPs := 0
	for _, other := range ds.eniPool {
		if other.ID != eni.ID {
			// Skip excluded ENIs when calculating warm IPs for pod allocation
			if other.IsExcludedForPodIPs {
				continue
			}
			for _, otherPrefixes := range other.AvailableIPv4Cidrs {
				if (ds.isPDEnabled && otherPrefixes.IsPrefix) || (!ds.isPDEnabled && !otherPrefixes.IsPrefix) {
					otherWarmIPs += otherPrefixes.Size() - otherPrefixes.AssignedIPAddressesInCidr()
				}
			}
		}
	}

	if ds.isPDEnabled {
		_, numIPsPerPrefix, _ := GetPrefixDelegationDefaults()
		numPrefixNeeded := DivCeil(warmIPTarget, numIPsPerPrefix)
		warmIPTarget = numPrefixNeeded * numIPsPerPrefix
	}
	return otherWarmIPs < warmIPTarget
}

// IsRequiredForMinimumIPTarget determines if this ENI is necessary to fulfill whatever MINIMUM_IP_TARGET is set to.
func (ds *DataStore) isRequiredForMinimumIPTarget(minimumIPTarget int, eni *ENI) bool {
	otherIPs := 0
	for _, other := range ds.eniPool {
		if other.ID != eni.ID {
			// Skip excluded ENIs when calculating total IPs for pod allocation
			if other.IsExcludedForPodIPs {
				continue
			}
			for _, otherPrefixes := range other.AvailableIPv4Cidrs {
				if (ds.isPDEnabled && otherPrefixes.IsPrefix) || (!ds.isPDEnabled && !otherPrefixes.IsPrefix) {
					otherIPs += otherPrefixes.Size()
				}
			}
		}
	}

	if ds.isPDEnabled {
		_, numIPsPerPrefix, _ := GetPrefixDelegationDefaults()
		numPrefixNeeded := DivCeil(minimumIPTarget, numIPsPerPrefix)
		minimumIPTarget = numPrefixNeeded * numIPsPerPrefix
	}
	return otherIPs < minimumIPTarget
}

// IsRequiredForWarmPrefixTarget determines if this ENI is necessary to fulfill whatever WARM_PREFIX_TARGET is set to.
func (ds *DataStore) isRequiredForWarmPrefixTarget(warmPrefixTarget int, eni *ENI) bool {
	freePrefixes := 0
	for _, other := range ds.eniPool {
		if other.ID != eni.ID {
			// Skip excluded ENIs when calculating free prefixes for pod allocation
			if other.IsExcludedForPodIPs {
				continue
			}
			for _, otherPrefixes := range other.AvailableIPv4Cidrs {
				if otherPrefixes.AssignedIPAddressesInCidr() == 0 {
					freePrefixes++
				}
			}
		}
	}
	return freePrefixes < warmPrefixTarget
}

func (ds *DataStore) getDeletableENI(warmIPTarget, minimumIPTarget, warmPrefixTarget int) *ENI {
	for _, eni := range ds.eniPool {
		if eni.IsPrimary {
			ds.log.Debugf("ENI %s cannot be deleted because it is primary", eni.ID)
			continue
		}

		if eni.isTooYoung() {
			ds.log.Debugf("ENI %s cannot be deleted because it is too young", eni.ID)
			continue
		}

		if eni.hasIPInCooling(ds.ipCooldownPeriod) {
			ds.log.Debugf("ENI %s cannot be deleted because has IPs in cooling", eni.ID)
			continue
		}

		if eni.hasPods() {
			ds.log.Debugf("ENI %s cannot be deleted because it has pods assigned", eni.ID)
			continue
		}

		if warmIPTarget != 0 && ds.isRequiredForWarmIPTarget(warmIPTarget, eni) {
			ds.log.Debugf("ENI %s cannot be deleted because it is required for WARM_IP_TARGET: %d", eni.ID, warmIPTarget)
			continue
		}

		if minimumIPTarget != 0 && ds.isRequiredForMinimumIPTarget(minimumIPTarget, eni) {
			ds.log.Debugf("ENI %s cannot be deleted because it is required for MINIMUM_IP_TARGET: %d", eni.ID, minimumIPTarget)
			continue
		}

		if ds.isPDEnabled && warmPrefixTarget != 0 && ds.isRequiredForWarmPrefixTarget(warmPrefixTarget, eni) {
			ds.log.Debugf("ENI %s cannot be deleted because it is required for WARM_PREFIX_TARGET: %d", eni.ID, warmPrefixTarget)
			continue
		}

		if eni.IsTrunk {
			ds.log.Debugf("ENI %s cannot be deleted because it is a trunk ENI", eni.ID)
			continue
		}

		if eni.IsEFA {
			ds.log.Debugf("ENI %s cannot be deleted because it is an EFA ENI", eni.ID)
			continue
		}

		ds.log.Debugf("getDeletableENI: found a deletable ENI %s", eni.ID)
		return eni
	}
	return nil
}

// IsTooYoung returns true if the ENI hasn't been around long enough to be deleted.
func (e *ENI) isTooYoung() bool {
	return time.Since(e.createTime) < minENILifeTime
}

// HasIPInCooling returns true if an IP address was unassigned recently.
func (e *ENI) hasIPInCooling(ipCooldownPeriod time.Duration) bool {
	for _, assignedaddr := range e.AvailableIPv4Cidrs {
		for _, addr := range assignedaddr.IPAddresses {
			if addr.inCoolingPeriod(ipCooldownPeriod) {
				return true
			}
		}
	}
	return false
}

// HasPods returns true if the ENI has pods assigned to it.
func (e *ENI) hasPods() bool {
	return e.AssignedIPv4Addresses() != 0
}

// GetAllocatableENIs finds ENIs in the datastore that needs more IP addresses allocated
func (ds *DataStore) GetAllocatableENIs(maxIPperENI int, skipPrimary bool) []*ENI {
	var enis []*ENI
	ds.lock.Lock()
	defer ds.lock.Unlock()
	for _, eni := range ds.eniPool {
		if (skipPrimary && eni.IsPrimary) || eni.IsTrunk {
			ds.log.Debugf("Skip needs IP check for trunk ENI of primary ENI when Custom Networking is enabled")
			continue
		}
		// Skip ENIs that are excluded from pod IP allocation
		if eni.IsExcludedForPodIPs {
			ds.log.Debugf("Skip needs IP check for ENI %s as it is excluded from pod IP allocation", eni.ID)
			continue
		}
		if len(eni.AvailableIPv4Cidrs) < maxIPperENI {
			ds.log.Debugf("Found ENI %s that has less than the maximum number of IP/Prefixes addresses allocated: cur=%d, max=%d",
				eni.ID, len(eni.AvailableIPv4Cidrs), maxIPperENI)
			enis = append(enis, eni)
		}
	}
	return enis
}

// RemoveUnusedENIFromStore removes a deletable ENI from the data store.
// It returns the name of the ENI which has been removed from the data store and needs to be deleted,
// or empty string if no ENI could be removed.
func (ds *DataStore) RemoveUnusedENIFromStore(warmIPTarget, minimumIPTarget, warmPrefixTarget int) string {
	ds.lock.Lock()
	defer ds.lock.Unlock()

	deletableENI := ds.getDeletableENI(warmIPTarget, minimumIPTarget, warmPrefixTarget)
	if deletableENI == nil {
		return ""
	}

	removableENI := deletableENI.ID
	for _, availableCidr := range ds.eniPool[removableENI].AvailableIPv4Cidrs {
		ds.total -= availableCidr.Size()
		if availableCidr.IsPrefix {
			ds.allocatedPrefix--
			prometheusmetrics.TotalPrefixes.Set(float64(ds.allocatedPrefix))
		}
	}
	ds.log.Infof("RemoveUnusedENIFromStore %s: IP/Prefix address pool stats: free %d addresses, total: %d, assigned: %d, total prefixes: %d",
		removableENI, len(ds.eniPool[removableENI].AvailableIPv4Cidrs), ds.total, ds.assigned, ds.allocatedPrefix)

	delete(ds.eniPool, removableENI)

	// Prometheus update
	prometheusmetrics.Enis.Set(float64(len(ds.eniPool)))
	// Delete ENI IPs In Use when ENI is removed
	prometheusmetrics.EniIPsInUse.DeleteLabelValues(removableENI)
	prometheusmetrics.TotalIPs.Set(float64(ds.total))
	return removableENI
}

// RemoveENIFromDataStore removes an ENI from the datastore. It returns nil on success, or an error.
func (ds *DataStore) RemoveENIFromDataStore(eniID string, force bool) error {
	ds.lock.Lock()
	defer ds.lock.Unlock()

	eni, ok := ds.eniPool[eniID]
	if !ok {
		return errors.New(UnknownENIError)
	}

	if eni.hasPods() {
		if !force {
			return errors.New(ENIInUseError)
		}
		// This scenario can occur if the reconciliation process discovered this ENI was detached
		// from the EC2 instance outside of the control of ipamd.
		ds.log.Warnf("Force removing eni %s with %d assigned pods", eniID, eni.AssignedIPv4Addresses())
		prometheusmetrics.ForceRemovedENIs.Inc()
		prometheusmetrics.ForceRemovedIPs.Add(float64(eni.AssignedIPv4Addresses()))
		for _, assignedaddr := range eni.AvailableIPv4Cidrs {
			for _, addr := range assignedaddr.IPAddresses {
				if addr.Assigned() {
					ds.orphanAddressUnsafe(eni, assignedaddr, addr)
				}
			}
		}
	}

	for _, assignedaddr := range eni.AvailableIPv4Cidrs {
		ds.total -= assignedaddr.Size()
		if assignedaddr.IsPrefix {
			ds.allocatedPrefix--
		}
	}

	ds.log.Infof("RemoveENIFromDataStore %s: IP/Prefix address pool stats: free %d addresses, total: %d, assigned: %d, total prefixes: %d",
		eniID, len(eni.AvailableIPv4Cidrs), ds.total, ds.assigned, ds.allocatedPrefix)
	delete(ds.eniPool, eniID)

	// Prometheus gauge
	prometheusmetrics.Enis.Set(float64(len(ds.eniPool)))
	// Delete ENI IPs In Use when ENI is removed
	prometheusmetrics.EniIPsInUse.DeleteLabelValues(eniID)
	ds.restoreOrphansToPoolUnsafe()
	return nil
}

// UnassignPodIPAddress:
// a) Finds the IP address based on PodName and PodNamespace.
// b) Marks the IP address as unassigned.
// Returns:
//   - *ENI: the ENI object associated with the IP address
//   - ip string: the IP address being unassigned
//   - deviceNumber int: the ENI's device number
//   - interfaces int: the number of interfaces associated with the pod
//   - routeTableId int: the ENI's route table ID
//   - err error: error if any occurred during unassignment
func (ds *DataStore) UnassignPodIPAddress(ipamKey IPAMKey) (e *ENI, ip string, deviceNumber int, interfaces int, routeTableId int, err error) {
	ds.lock.Lock()
	defer ds.lock.Unlock()
	ds.log.Debugf("UnassignPodIPAddress: IP address pool stats: total %d, assigned %d, sandbox %s", ds.total, ds.assigned, ipamKey)

	eni, availableCidr, addr := ds.eniPool.FindAddressForSandbox(ipamKey)
	if addr == nil {
		requestedKey := ipamKey
		// If the entry is not present in state file, check if it is present under placeholder value.
		// This scenario could happen if the pod was created by an older CNI version back when CRI read was done.
		ds.log.Debugf("UnassignPodIPAddress: Failed to find IPAM entry under full key, trying CRI-migrated version")
		ipamKey.NetworkName = backfillNetworkName
		ipamKey.IfName = backfillNetworkIface
		eni, availableCidr, addr = ds.eniPool.FindAddressForSandbox(ipamKey)

		// If entry is still not found, IPAMD has no knowledge of this pod, so there is nothing to do.
		if addr == nil {
			if orphan := ds.findOrphanForSandboxUnsafe(requestedKey, ipamKey); orphan != nil {
				return ds.unassignOrphanedPodIPUnsafe(orphan)
			}
			ds.log.Warnf("UnassignPodIPAddress: Failed to find sandbox %s", ipamKey)
			return nil, "", 0, -1, 0, ErrUnknownPod
		}
	}

	originalIPAMMetadata := addr.IPAMMetadata
	originalAssignedTime := addr.AssignedTime
	ds.unassignPodIPAddressUnsafe(addr)
	if err := ds.writeBackingStoreUnsafe(); err != nil {
		// Unwind un-assignment
		ds.assignPodIPAddressUnsafe(addr, ipamKey, originalIPAMMetadata, originalAssignedTime)
		return nil, "", 0, -1, 0, err
	}
	routeTableID := podRouteTableID(eni, addr)
	addr.routeTableUnknown = false
	addr.UnassignedTime = time.Now()

	// Debug log for IP entering cooldown
	cooldownExpiry := addr.UnassignedTime.Add(ds.ipCooldownPeriod)
	ds.log.Debugf("IP %s entering cooldown period of %v (available after %v)",
		addr.Address, ds.ipCooldownPeriod, cooldownExpiry.Format(time.RFC3339))

	//Update prometheus for ips per cidr
	prometheusmetrics.IpsPerCidr.With(prometheus.Labels{"cidr": availableCidr.Cidr.String()}).Dec()
	ds.log.Infof("UnassignPodIPAddress: sandbox %s's ipAddr %s, DeviceNumber %d",
		ipamKey, addr.Address, eni.DeviceNumber)
	// Decrement ENI IP usage when a pod is deallocated
	prometheusmetrics.EniIPsInUse.WithLabelValues(eni.ID).Dec()

	// Check if ENI is excluded and CIDR is now empty - cleanup if needed
	if eni.IsExcludedForPodIPs && availableCidr.AssignedIPAddressesInCidr() == 0 {
		ds.log.Infof("CIDR %s on excluded ENI %s is now empty, scheduling for cleanup", availableCidr.Cidr.String(), eni.ID)
		// Schedule async cleanup of the empty CIDR
		go ds.deallocateEmptyCIDR(eni.ID, availableCidr)
	}

	return eni, addr.Address, eni.DeviceNumber, podInterfacesCount(originalIPAMMetadata), routeTableID, nil
}

// podInterfacesCount treats 0 as 1: the property did not exist in the datastore when we restored, and a pod
// always has at least one interface.
func podInterfacesCount(metadata IPAMMetadata) int {
	if metadata.InterfacesCount == 0 {
		return 1
	}
	return metadata.InterfacesCount
}

// podRouteTableID returns the route table the pod's rule points at, or 0 (RT_TABLE_UNSPEC) if it is not known. With 0,
// the rule is deleted from whichever table it is in.
func podRouteTableID(eni *ENI, addr *AddressInfo) int {
	if addr.routeTableUnknown {
		return unix.RT_TABLE_UNSPEC
	}
	return eni.RouteTableID
}

// orphanAddressUnsafe moves an assigned address that is leaving the pool with its CIDR into ds.orphans.
func (ds *DataStore) orphanAddressUnsafe(eni *ENI, cidr *CidrInfo, addr *AddressInfo) {
	ds.log.Warnf("Force removing IP %s on ENI %s still assigned to sandbox %s (pod %s/%s), keeping it reserved until the pod is deleted",
		addr.Address, eni.ID, addr.IPAMKey, addr.IPAMMetadata.K8SPodNamespace, addr.IPAMMetadata.K8SPodName)
	ds.orphans[addr.Address] = &orphanedAddress{AddressInfo: *addr, deviceNumber: eni.DeviceNumber, routeTableID: podRouteTableID(eni, addr)}
	ds.assigned--
	prometheusmetrics.AssignedIPs.Set(float64(ds.assigned))
	prometheusmetrics.EniIPsInUse.WithLabelValues(eni.ID).Dec()
	prometheusmetrics.IpsPerCidr.With(prometheus.Labels{"cidr": cidr.Cidr.String()}).Dec()
}

// orphanMovedAddressesUnsafe orphans assigned addresses of other ENIs that fall inside a newly added CIDR: EC2 moved
// them, and their old ENI may only be cleaned up later in the reconcile.
func (ds *DataStore) orphanMovedAddressesUnsafe(newENI *ENI, newCidr *CidrInfo) {
	for _, eni := range ds.eniPool {
		if eni.ID == newENI.ID {
			continue
		}
		for _, cidr := range eni.AvailableIPv4Cidrs {
			for ip, addr := range cidr.IPAddresses {
				if addr.Assigned() && newCidr.Cidr.Contains(net.ParseIP(ip)) {
					ds.orphanAddressUnsafe(eni, cidr, addr)
					delete(cidr.IPAddresses, ip)
				}
			}
		}
	}
}

// restoreOrphansToPoolUnsafe restores orphans whose IP is already on another ENI in the pool.
func (ds *DataStore) restoreOrphansToPoolUnsafe() {
	if len(ds.orphans) == 0 {
		return
	}
	for _, eni := range ds.eniPool {
		for _, cidr := range eni.AvailableIPv4Cidrs {
			ds.restoreOrphansUnsafe(eni, cidr)
		}
	}
}

// restoreOrphansUnsafe puts orphaned addresses that fall inside a CIDR of the pool back into it, so they are
// not handed out while their pod may still be using them.
func (ds *DataStore) restoreOrphansUnsafe(eni *ENI, cidr *CidrInfo) {
	for ip, orphan := range ds.orphans {
		if !cidr.Cidr.Contains(net.ParseIP(ip)) {
			continue
		}
		if current := cidr.IPAddresses[ip]; current != nil && current.Assigned() {
			continue
		}
		delete(ds.orphans, ip)
		addr := &AddressInfo{Address: ip, UnassignedTime: orphan.UnassignedTime}
		cidr.IPAddresses[ip] = addr
		if !orphan.Assigned() {
			continue
		}
		ds.assignPodIPAddressUnsafe(addr, orphan.IPAMKey, orphan.IPAMMetadata, orphan.AssignedTime)
		addr.routeTableUnknown = orphan.routeTableID != eni.RouteTableID
		prometheusmetrics.EniIPsInUse.WithLabelValues(eni.ID).Inc()
		prometheusmetrics.IpsPerCidr.With(prometheus.Labels{"cidr": cidr.Cidr.String()}).Inc()
		ds.log.Infof("Restored force-removed IP %s to sandbox %s on ENI %s", ip, addr.IPAMKey, eni.ID)
	}
}

func (ds *DataStore) findOrphanForSandboxUnsafe(ipamKeys ...IPAMKey) *orphanedAddress {
	for _, orphan := range ds.orphans {
		for _, ipamKey := range ipamKeys {
			if orphan.IPAMKey == ipamKey {
				return orphan
			}
		}
	}
	return nil
}

// releaseOrphanUnsafe frees an orphaned address but keeps it in memory, unassigned, so that the cooldown still
// applies if its CIDR is added back. The returned func undoes the release.
func (ds *DataStore) releaseOrphanUnsafe(orphan *orphanedAddress) (undo func()) {
	original := *orphan
	orphan.IPAMKey = IPAMKey{}
	orphan.IPAMMetadata = IPAMMetadata{}
	orphan.UnassignedTime = time.Now()
	return func() { *orphan = original }
}

// ReleaseReplacedOrphan releases the IP a sandbox lost to a forced removal, once a new ADD gave the sandbox another IP.
// That IP can be on another network card, so this is called on every datastore.
func (ds *DataStore) ReleaseReplacedOrphan(ipamKey IPAMKey) {
	ds.lock.Lock()
	defer ds.lock.Unlock()
	orphan := ds.findOrphanForSandboxUnsafe(ipamKey)
	if orphan == nil {
		return
	}
	ds.releaseOrphanUnsafe(orphan)
	ds.log.Infof("Sandbox %s was re-added, released its force-removed IP %s", ipamKey, orphan.Address)
	if err := ds.writeBackingStoreUnsafe(); err != nil {
		ds.log.Warnf("Unable to update backing store: %v", err)
	}
}

func (ds *DataStore) unassignOrphanedPodIPUnsafe(orphan *orphanedAddress) (*ENI, string, int, int, int, error) {
	ipamKey, metadata := orphan.IPAMKey, orphan.IPAMMetadata
	undo := ds.releaseOrphanUnsafe(orphan)
	if err := ds.writeBackingStoreUnsafe(); err != nil {
		undo()
		return nil, "", 0, -1, 0, err
	}
	ds.log.Infof("UnassignPodIPAddress: sandbox %s's force-removed ipAddr %s, DeviceNumber %d", ipamKey, orphan.Address, orphan.deviceNumber)
	return nil, orphan.Address, orphan.deviceNumber, podInterfacesCount(metadata), orphan.routeTableID, nil
}

// PruneOrphanedAddresses releases orphaned addresses whose pod no longer has a host veth, and forgets released
// ones once their cooldown is over. A pod can outlive any fixed timeout, so liveness is the only bound.
func (ds *DataStore) PruneOrphanedAddresses() {
	if !ds.hasOrphans() {
		return
	}
	links, err := ds.netLink.LinkList()
	if err != nil {
		ds.log.Warnf("Unable to list links to check force-removed IPs: %v", err)
		return
	}

	ds.lock.Lock()
	defer ds.lock.Unlock()
	ds.forgetCooledDownOrphansUnsafe()
	if !ds.releaseStaleOrphansUnsafe(links) {
		return
	}
	if err := ds.writeBackingStoreUnsafe(); err != nil {
		ds.log.Warnf("Unable to update backing store: %v", err)
	}
}

func (ds *DataStore) hasOrphans() bool {
	ds.lock.Lock()
	defer ds.lock.Unlock()
	return len(ds.orphans) > 0
}

func (ds *DataStore) forgetCooledDownOrphansUnsafe() {
	for ip, orphan := range ds.orphans {
		if !orphan.Assigned() && !orphan.inCoolingPeriod(ds.ipCooldownPeriod) {
			delete(ds.orphans, ip)
		}
	}
}

func (ds *DataStore) releaseStaleOrphansUnsafe(links []netlink.Link) (released bool) {
	for ip, orphan := range ds.orphans {
		if !orphan.Assigned() || time.Since(orphan.AssignedTime) < vethCreationGracePeriod || ds.orphanPodHasVeth(orphan, links) {
			continue
		}
		ds.log.Warnf("Releasing force-removed IP %s of sandbox %s (pod %s/%s): host veth not found",
			ip, orphan.IPAMKey, orphan.IPAMMetadata.K8SPodNamespace, orphan.IPAMMetadata.K8SPodName)
		ds.releaseOrphanUnsafe(orphan)
		released = true
	}
	return released
}

// orphanPodHasVeth reports whether the orphan's pod still has a host veth. Unlike validateAllocationByPodVethExistence,
// which keeps such entries for backwards compatibility, an entry without pod metadata counts as gone: there is
// no veth name to check it against.
func (ds *DataStore) orphanPodHasVeth(orphan *orphanedAddress, links []netlink.Link) bool {
	if orphan.IPAMMetadata.K8SPodNamespace == "" || orphan.IPAMMetadata.K8SPodName == "" {
		return false
	}
	return ds.validateAllocationByPodVethExistence(ipv4CheckpointEntry(&orphan.AddressInfo), links) == nil
}

// AllocatedIPs returns a recent snapshot of allocated sandbox<->IPs.
// Note result may already be stale by the time you look at it.
func (ds *DataStore) AllocatedIPs() []PodIPInfo {
	ds.lock.Lock()
	defer ds.lock.Unlock()

	ret := make([]PodIPInfo, 0, ds.eniPool.AssignedIPv4Addresses())
	for _, eni := range ds.eniPool {
		for _, assignedaddr := range eni.AvailableIPv4Cidrs {
			for _, addr := range assignedaddr.IPAddresses {
				if addr.Assigned() {
					info := PodIPInfo{
						IPAMKey:      addr.IPAMKey,
						IP:           addr.Address,
						DeviceNumber: eni.DeviceNumber,
					}
					ret = append(ret, info)
				}
			}
		}
	}
	return ret
}

// FreeableIPs returns a list of unused and potentially freeable IPs.
// Note result may already be stale by the time you look at it.
func (ds *DataStore) FreeableIPs(eniID string) []net.IPNet {
	ds.lock.Lock()
	defer ds.lock.Unlock()

	eni := ds.eniPool[eniID]
	if eni == nil {
		// Can't free any IPs from an ENI we don't know about...
		return nil
	}

	freeable := make([]net.IPNet, 0, len(eni.AvailableIPv4Cidrs))
	for _, assignedaddr := range eni.AvailableIPv4Cidrs {
		if !assignedaddr.IsPrefix && assignedaddr.AssignedIPAddressesInCidr() == 0 {
			freeable = append(freeable, assignedaddr.Cidr)
		}
	}

	return freeable
}

// FreeablePrefixes returns a list of unused and potentially freeable prefixes (both IPv4 and IPv6).
// Note result may already be stale by the time you look at it.
func (ds *DataStore) FreeablePrefixes(eniID string) []net.IPNet {
	ds.lock.Lock()
	defer ds.lock.Unlock()

	eni := ds.eniPool[eniID]
	if eni == nil {
		// Can't free any Prefixes from an ENI we don't know about...
		return nil
	}

	freeable := make([]net.IPNet, 0, len(eni.AvailableIPv4Cidrs)+len(eni.IPv6Cidrs))

	// Check IPv4 prefixes
	for _, assignedaddr := range eni.AvailableIPv4Cidrs {
		if assignedaddr.IsPrefix && assignedaddr.AssignedIPAddressesInCidr() == 0 {
			freeable = append(freeable, assignedaddr.Cidr)
		}
	}

	// Check IPv6 prefixes (IPv6 only uses prefix delegation mode)
	for _, assignedaddr := range eni.IPv6Cidrs {
		if assignedaddr.AssignedIPAddressesInCidr() == 0 {
			freeable = append(freeable, assignedaddr.Cidr)
		}
	}

	return freeable
}

// GetENIInfos provides ENI and IP information about the datastore
func (ds *DataStore) GetENIInfos() *ENIInfos {
	ds.lock.Lock()
	defer ds.lock.Unlock()

	var eniInfos = ENIInfos{
		TotalIPs:    ds.total,
		AssignedIPs: ds.assigned,
		ENIs:        make(map[string]ENI, len(ds.eniPool)),
	}

	for eni, eniInfo := range ds.eniPool {
		tmpENIInfo := *eniInfo
		tmpENIInfo.AvailableIPv4Cidrs = make(map[string]*CidrInfo, len(eniInfo.AvailableIPv4Cidrs))
		tmpENIInfo.IPv6Cidrs = make(map[string]*CidrInfo, len(eniInfo.IPv6Cidrs))
		for cidr := range eniInfo.AvailableIPv4Cidrs {
			tmpENIInfo.AvailableIPv4Cidrs[cidr] = &CidrInfo{
				Cidr:        eniInfo.AvailableIPv4Cidrs[cidr].Cidr,
				IPAddresses: make(map[string]*AddressInfo, len(eniInfo.AvailableIPv4Cidrs[cidr].IPAddresses)),
				IsPrefix:    eniInfo.AvailableIPv4Cidrs[cidr].IsPrefix,
			}
			// Since IP Addresses might get removed, we need to make a deep copy here.
			for ip, ipAddrInfoRef := range eniInfo.AvailableIPv4Cidrs[cidr].IPAddresses {
				ipAddrInfo := *ipAddrInfoRef
				tmpENIInfo.AvailableIPv4Cidrs[cidr].IPAddresses[ip] = &ipAddrInfo
			}
		}
		for cidr := range eniInfo.IPv6Cidrs {
			tmpENIInfo.IPv6Cidrs[cidr] = &CidrInfo{
				Cidr:        eniInfo.IPv6Cidrs[cidr].Cidr,
				IPAddresses: make(map[string]*AddressInfo, len(eniInfo.IPv6Cidrs[cidr].IPAddresses)),
				IsPrefix:    eniInfo.IPv6Cidrs[cidr].IsPrefix,
			}
			// Since IP Addresses might get removed, we need to make a deep copy here.
			for ip, ipAddrInfoRef := range eniInfo.IPv6Cidrs[cidr].IPAddresses {
				ipAddrInfo := *ipAddrInfoRef
				tmpENIInfo.IPv6Cidrs[cidr].IPAddresses[ip] = &ipAddrInfo
			}
		}
		eniInfos.ENIs[eni] = tmpENIInfo
	}
	return &eniInfos
}

// GetIPCooldownPeriod returns the cooldown an address waits out after a pod releases it.
func (ds *DataStore) GetIPCooldownPeriod() time.Duration {
	ds.lock.Lock()
	defer ds.lock.Unlock()
	return ds.ipCooldownPeriod
}

// GetENIs provides the number of ENI in the datastore
func (ds *DataStore) GetENIs() int {
	ds.lock.Lock()
	defer ds.lock.Unlock()
	return len(ds.eniPool)
}

// GetENICIDRs returns the known (allocated & unallocated) ENI secondary IPs and Prefixes
func (ds *DataStore) GetENICIDRs(eniID string) ([]string, []string, error) {
	ds.lock.Lock()
	defer ds.lock.Unlock()

	eni, ok := ds.eniPool[eniID]
	if !ok {
		return nil, nil, errors.New(UnknownENIError)
	}

	var ipPool []string
	var prefixPool []string
	for _, assignedAddr := range eni.AvailableIPv4Cidrs {
		if !assignedAddr.IsPrefix {
			ipPool = append(ipPool, assignedAddr.Cidr.IP.String())
		} else {
			prefixPool = append(prefixPool, assignedAddr.Cidr.String())
		}
	}
	return ipPool, prefixPool, nil
}

// GetFreePrefixes return free prefixes
func (ds *DataStore) GetFreePrefixes() int {
	ds.lock.Lock()
	defer ds.lock.Unlock()

	freePrefixes := 0
	for _, other := range ds.eniPool {
		for _, otherPrefixes := range other.AvailableIPv4Cidrs {
			if otherPrefixes.IsPrefix && otherPrefixes.AssignedIPAddressesInCidr() == 0 {
				freePrefixes++
			}
		}
	}
	return freePrefixes
}

// getFreeIPv4AddrfromCidr returs a free IP/32 address from CIDR
func (ds *DataStore) getFreeIPv4AddrfromCidr(availableCidr *CidrInfo) (string, error) {
	if availableCidr == nil {
		ds.log.Errorf("Prefix datastore not initialized")
		return "", errors.New("Prefix datastore not initialized")
	}
	strPrivateIPv4, err := ds.getUnusedIP(availableCidr)
	if err != nil {
		ds.log.Debugf("Get free IP from prefix failed %v", err)
		return "", err
	}
	ds.log.Debugf("Returning Free IP %s", strPrivateIPv4)
	return strPrivateIPv4, nil
}

func (ds *DataStore) getFreeIPv6AddrFromCidr(IPv6Cidr *CidrInfo) (string, error) {
	if IPv6Cidr == nil {
		ds.log.Errorf("Prefix datastore not initialized")
		return "", errors.New("Prefix datastore not initialized")
	}
	ipv6Address, err := ds.getUnusedIP(IPv6Cidr)
	if err != nil {
		ds.log.Debugf("Get free IP from prefix failed %v", err)
		return "", err
	}
	ds.log.Debugf("Returning Free IP %s", ipv6Address)
	return ipv6Address, nil
}

/*
  /28 -> 10.1.1.1/32[out of cooldown], 10.1.1.2/32[out of cooldown], 10.1.1.3/32[assigned]
  cached ip = 10.1.1.1/32
  /28 ->  10.1.1.3/32[assigned]
  return 10.1.1.1/32
*/

func (ds *DataStore) getUnusedIP(availableCidr *CidrInfo) (string, error) {
	//Check if there is any IP out of cooldown
	var cachedIP string
	for _, addr := range availableCidr.IPAddresses {
		if !addr.Assigned() && !addr.inCoolingPeriod(ds.ipCooldownPeriod) {
			//if the IP is out of cooldown and not assigned then cache the first available IP
			//continue cleaning up the DB, this is to avoid stale entries and a new thread :)
			if cachedIP == "" {
				cachedIP = addr.Address
				// Debug log for IP released from cooldown
				timeSinceUnassigned := time.Since(addr.UnassignedTime)
				ds.log.Debugf("IP %s released from cooldown after %v, available for reassignment in CIDR %s",
					addr.Address, timeSinceUnassigned.Round(time.Second), availableCidr.Cidr.String())
			}
			//availableCidr.IPAddresses[addr.Address] = nil //Avoid mem leak - TODO
			delete(availableCidr.IPAddresses, addr.Address)
		}
	}

	if cachedIP != "" {
		return cachedIP, nil
	}

	//If not in cooldown then generate next IP
	ipnet := availableCidr.Cidr
	ip := availableCidr.Cidr.IP

	for ip := ip.Mask(ipnet.Mask); ipnet.Contains(ip); getNextIPAddr(ip) {
		strPrivateIPv4 := ip.String()
		if _, ok := availableCidr.IPAddresses[strPrivateIPv4]; ok {
			continue
		}
		ds.log.Debugf("Found a free IP not in DB - %s", strPrivateIPv4)
		return strPrivateIPv4, nil
	}

	return "", fmt.Errorf("no free IP available in the prefix - %s", availableCidr.Cidr.String())
}

func (ds *DataStore) GetNetworkCard() int {
	return ds.networkCard
}

func getNextIPAddr(ip net.IP) {
	for j := len(ip) - 1; j >= 0; j-- {
		ip[j]++
		if ip[j] > 0 {
			break
		}
	}
}

// Function to return PD defaults supported by VPC
func GetPrefixDelegationDefaults() (int, int, int) {
	numPrefixesPerENI := 1
	numIPsPerPrefix := 16
	supportedPrefixLen := 28

	return numPrefixesPerENI, numIPsPerPrefix, supportedPrefixLen
}

// FindFreeableCidrs finds and returns Cidrs that are not assigned to Pods but are attached
// to ENIs on the node.
func (ds *DataStore) FindFreeableCidrs(eniID string) []CidrInfo {
	ds.lock.Lock()
	defer ds.lock.Unlock()

	eni := ds.eniPool[eniID]
	if eni == nil {
		// Can't free any Cidrs from an ENI we don't know about...
		return nil
	}

	var freeable []CidrInfo
	for _, assignedaddr := range eni.AvailableIPv4Cidrs {
		if assignedaddr.AssignedIPAddressesInCidr() == 0 {
			tempFreeable := CidrInfo{
				Cidr:          assignedaddr.Cidr,
				IPAddresses:   nil,
				IsPrefix:      assignedaddr.IsPrefix,
				AddressFamily: assignedaddr.AddressFamily,
			}
			freeable = append(freeable, tempFreeable)
		}
	}
	return freeable

}

func DivCeil(x, y int) int {
	return (x + y - 1) / y
}

// CheckFreeableENIexists will return true if there is an ENI which is unused.
// Could have just called getDeletaleENI, this is just to optimize a bit.
func (ds *DataStore) CheckFreeableENIexists() bool {
	ds.lock.Lock()
	defer ds.lock.Unlock()

	for _, eni := range ds.eniPool {
		if eni.IsPrimary {
			ds.log.Debugf("ENI %s cannot be deleted because it is primary", eni.ID)
			continue
		}

		if eni.hasPods() {
			ds.log.Debugf("ENI %s cannot be deleted because it has pods assigned", eni.ID)
			continue
		}

		if eni.IsTrunk {
			ds.log.Debugf("ENI %s cannot be deleted because it is a trunk ENI", eni.ID)
			continue
		}

		if eni.IsEFA {
			ds.log.Debugf("ENI %s cannot be deleted because it is an EFA ENI", eni.ID)
			continue
		}

		ds.log.Debugf("Found a deletable ENI %s and we might be able to free", eni.ID)
		return true
	}
	return false
}

// NormalizeCheckpointDataByPodVethExistence will normalize checkpoint data by removing allocations that do not have a corresponding pod veth.
// This can happen if pods are deleted while IPAMD is inactive.
func (ds *DataStore) normalizeCheckpointDataByPodVethExistence(checkpoint CheckpointData) (CheckpointData, error) {
	hostNSLinks, err := ds.netLink.LinkList()
	if err != nil {
		return CheckpointData{}, err
	}
	var validatedAllocations []CheckpointEntry
	var staleAllocations []CheckpointEntry
	for _, allocation := range checkpoint.Allocations {
		if err := ds.validateAllocationByPodVethExistence(allocation, hostNSLinks); err != nil {
			ds.log.Warnf("stale IP allocation for ID(%v): IPv4(%v), IPv6(%v) due to %v", allocation.ContainerID, allocation.IPv4, allocation.IPv6, err)
			staleAllocations = append(staleAllocations, allocation)
		} else {
			validatedAllocations = append(validatedAllocations, allocation)
		}
	}
	checkpoint.Allocations = validatedAllocations
	// Stale allocations may have dangling IP rules that need cleanup
	if len(staleAllocations) > 0 {
		ds.PruneStaleAllocations(staleAllocations)
	}
	return checkpoint, nil
}

func (ds *DataStore) validateAllocationByPodVethExistence(allocation CheckpointEntry, hostNSLinks []netlink.Link) error {
	// for backwards compatibility, we skip the validation when metadata contains empty namespace/name.
	if allocation.Metadata.K8SPodNamespace == "" || allocation.Metadata.K8SPodName == "" {
		return nil
	}

	linkNameSuffix := networkutils.GeneratePodHostVethNameSuffix(allocation.Metadata.K8SPodNamespace, allocation.Metadata.K8SPodName)
	for _, link := range hostNSLinks {
		linkName := link.Attrs().Name
		if strings.HasSuffix(linkName, linkNameSuffix) {
			return nil
		}
	}
	return errors.Errorf("host-side veth not found for pod %v/%v", allocation.Metadata.K8SPodNamespace, allocation.Metadata.K8SPodName)
}

// For each stale allocation, cleanup leaked IP rules if they exist
func (ds *DataStore) PruneStaleAllocations(staleAllocations []CheckpointEntry) {
	ds.log.Info("Pruning potentially stale IP rules")
	for _, allocation := range staleAllocations {
		ds.DeleteToContainerRule(&allocation)
		ds.DeleteFromContainerRule(&allocation)
	}
}

func (ds *DataStore) DeleteToContainerRule(entry *CheckpointEntry) {
	ds.log.Infof("Delete toContainer rule for v4: %s, v6: %s", entry.IPv4, entry.IPv6)
	// Remove toContainer rule, if it exists. Note that toContainer rule will always be in main routing table.
	toContainerRule := ds.netLink.NewRule()
	toContainerRule.Priority = networkutils.ToContainerRulePriority
	toContainerRule.Table = unix.RT_TABLE_MAIN
	var addr *net.IPNet

	if entry.IPv4 != "" {
		addr = &net.IPNet{
			IP:   net.ParseIP(entry.IPv4),
			Mask: net.CIDRMask(32, 32),
		}
	} else {
		addr = &net.IPNet{
			IP:   net.ParseIP(entry.IPv6),
			Mask: net.CIDRMask(128, 128),
		}
	}
	toContainerRule.Dst = addr
	if err := ds.netLink.RuleDel(toContainerRule); err != nil && !networkutils.ContainsNoSuchRule(err) {
		// Continue to prune, even on deletion error
		ds.log.Errorf("failed to delete toContainer rule, addr=%s", addr.String())
	}
}

func (ds *DataStore) DeleteFromContainerRule(entry *CheckpointEntry) {
	ds.log.Infof("Delete fromContainer rule for v4: %s, v6: %s", entry.IPv4, entry.IPv6)
	// Remove fromContainer rule, if it exists. Note that fromContainer rule can be in any routing table,
	// so no table is set.
	fromContainerRule := ds.netLink.NewRule()
	fromContainerRule.Priority = networkutils.FromPodRulePriority
	fromContainerRule.Table = unix.RT_TABLE_UNSPEC
	var addr *net.IPNet

	if entry.IPv4 != "" {
		addr = &net.IPNet{
			IP:   net.ParseIP(entry.IPv4),
			Mask: net.CIDRMask(32, 32),
		}
	} else {
		addr = &net.IPNet{
			IP:   net.ParseIP(entry.IPv6),
			Mask: net.CIDRMask(128, 128),
		}
	}
	fromContainerRule.Src = addr
	if err := ds.netLink.RuleDel(fromContainerRule); err != nil && !networkutils.ContainsNoSuchRule(err) {
		// Continue to prune, even on deletion error
		ds.log.Errorf("failed to delete fromPod rule, addr=%s", addr.String())
	}
}

type DataStoreAccess struct {
	DataStores []*DataStore
}

func InitializeDataStores(skipNetworkCards []bool, defaultDataStorePath string, enablePD bool, log logger.Logger) *DataStoreAccess {

	var dsList = make([]*DataStore, 0, len(skipNetworkCards))
	for networkCard, shouldSkip := range skipNetworkCards {

		if !shouldSkip {
			dsBackingStorePath := defaultDataStorePath
			if networkCard > 0 {
				baseName := strings.TrimSuffix(defaultDataStorePath, ".json")
				dsBackingStorePath = fmt.Sprintf("%s-nic-%d.json", baseName, networkCard)
			}
			checkpointer := NewJSONFile(dsBackingStorePath)
			dsList = append(dsList, NewDataStore(log, checkpointer, enablePD, networkCard))
			log.Infof("initialized datastore for network cards index %d", networkCard)
		}
	}

	return &DataStoreAccess{
		DataStores: dsList,
	}
}

func (ds *DataStoreAccess) GetDataStore(networkCard int) *DataStore {

	for index, datastore := range ds.DataStores {
		if datastore.GetNetworkCard() == networkCard {
			return ds.DataStores[index]
		}
	}
	return nil
}

func (ds *DataStoreAccess) ReadAllDataStores(enableIPv6 bool) error {

	for _, datastore := range ds.DataStores {
		if err := datastore.ReadBackingStore(enableIPv6); err != nil {
			return errors.Wrap(err, "Error while reading datastore")
		}
	}
	return nil
}

// deallocateEmptyCIDR asynchronously deallocates an empty CIDR from an excluded ENI
func (ds *DataStore) deallocateEmptyCIDR(eniID string, cidrToCleanup *CidrInfo) {
	cidrStr := cidrToCleanup.Cidr.String()
	ds.log.Infof("Starting async cleanup for empty CIDR %s on excluded ENI %s", cidrStr, eniID)

	// Add delay to avoid race conditions with pod cleanup
	time.Sleep(5 * time.Second)

	ds.lock.Lock()
	defer ds.lock.Unlock()

	// Double-check that the CIDR is still empty and ENI is still excluded
	eni := ds.eniPool[eniID]
	if eni == nil {
		ds.log.Warnf("ENI %s not found during CIDR cleanup", eniID)
		return
	}

	if !eni.IsExcludedForPodIPs {
		ds.log.Infof("ENI %s is no longer excluded, skipping CIDR cleanup", eniID)
		return
	}

	// Find the CIDR in the appropriate map using AddressFamily
	var targetCidr *CidrInfo
	var isIPv4 bool = cidrToCleanup.AddressFamily == "4"

	if isIPv4 {
		targetCidr = eni.AvailableIPv4Cidrs[cidrStr]
	} else {
		targetCidr = eni.IPv6Cidrs[cidrStr]
	}

	if targetCidr == nil {
		ds.log.Warnf("CIDR %s not found on ENI %s during cleanup", cidrStr, eniID)
		return
	}

	// Check if CIDR is still empty
	if targetCidr.AssignedIPAddressesInCidr() > 0 {
		ds.log.Infof("CIDR %s on ENI %s is no longer empty, skipping cleanup", cidrStr, eniID)
		return
	}

	// Remove the empty CIDR from the ENI structure
	ds.log.Infof("Removing empty CIDR %s from excluded ENI %s in datastore", cidrStr, eniID)

	// Remove the CIDR from the appropriate ENI map
	if isIPv4 {
		delete(eni.AvailableIPv4Cidrs, cidrStr)
	} else {
		delete(eni.IPv6Cidrs, cidrStr)
	}

	// Update backing store
	if err := ds.writeBackingStoreUnsafe(); err != nil {
		ds.log.Warnf("Failed to write backing store after removing empty CIDR: %v", err)
		// Note: We continue since the CIDR removal from local state was successful
	}

	ds.log.Infof("Successfully removed empty CIDR %s from excluded ENI %s", cidrStr, eniID)
}
