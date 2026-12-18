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
	"encoding/json"
	stderrors "errors"
	"fmt"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	multiErr "github.com/hashicorp/go-multierror"
	"github.com/pkg/errors"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/samber/lo"
	"golang.org/x/net/context"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/health"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/reflection"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/emptypb"

	"github.com/aws/amazon-vpc-cni-k8s/pkg/ipamd/datastore"
	"github.com/aws/amazon-vpc-cni-k8s/pkg/networkutils"
	"github.com/aws/amazon-vpc-cni-k8s/rpc"
	"github.com/aws/amazon-vpc-cni-k8s/utils/eksinsight"
	"github.com/aws/amazon-vpc-cni-k8s/utils/prometheusmetrics"
	k8serror "k8s.io/apimachinery/pkg/api/errors"
)

const (
	ipamdGRPCSocketPath   = "/var/run/aws-node/ipamd.sock"
	grpcHealthServiceName = "grpc.health.v1.aws-node"

	vpccniPodIPKey = "vpc.amazonaws.com/pod-ips"

	defaultIpPerPodRequired = 1
)

// server controls RPC service responses.
type server struct {
	rpc.UnimplementedCNIBackendServer
	rpc.UnimplementedConfigServerBackendServer
	rpc.UnimplementedNPBackendServer
	version     string
	ipamContext *IPAMContext
}

// PodENIData is used to parse the list of ENIs in the branch ENI pod annotation
type PodENIData struct {
	ENIID        string `json:"eniId"`
	IfAddress    string `json:"ifAddress"`
	PrivateIP    string `json:"privateIp"`
	IPV6Addr     string `json:"ipv6Addr"`
	VlanID       int    `json:"vlanID"`
	SubnetCIDR   string `json:"subnetCidr"`
	SubnetV6CIDR string `json:"subnetV6Cidr"`
}

// AddNetwork processes CNI add network request and return an IP address for container
func (s *server) AddNetwork(ctx context.Context, in *rpc.AddNetworkRequest) (*rpc.AddNetworkReply, error) {
	log.Infof("Received AddNetwork for NS %s, Sandbox %s, ifname %s",
		in.Netns, in.ContainerID, in.IfName)
	log.Debugf("AddNetworkRequest: %s", in)
	prometheusmetrics.AddIPCnt.Inc()

	// Do this early, but after logging trace
	if err := s.validateVersion(in.ClientVersion); err != nil {
		log.Warnf("Rejecting AddNetwork request: %v", err)
		return nil, err
	}

	failureResponse := rpc.AddNetworkReply{Success: false}
	var deviceNumber, vlanID, trunkENILinkIndex, routeTableId int
	var ipv4Addr, ipv6Addr, branchENIMAC, podENISubnetGW string
	var err error

	var ipamKey datastore.IPAMKey
	var ipamMetadata datastore.IPAMMetadata
	var errors error
	var resp rpc.AddNetworkReply
	// starvedCards are the network cards that ran out of addresses for this pod.
	var starvedCards []int

	// This will be a list of IPs. For now it's just one
	ipAddrs := []*rpc.IPAllocationMetadata{}

	// var interfacesCount int
	if s.ipamContext.enablePodENI {
		// Check pod spec for Branch ENI
		pod, err := s.ipamContext.GetPod(in.K8S_POD_NAME, in.K8S_POD_NAMESPACE)
		if err != nil {
			log.Warnf("Send AddNetworkReply: Failed to get pod: %v", err)
			return &failureResponse, nil
		}
		limits := pod.Spec.Containers[0].Resources.Limits

		for resName := range limits {
			if strings.HasPrefix(string(resName), "vpc.amazonaws.com/pod-eni") {

				if in.RequiresMultiNICAttachment {
					log.Info("SGP pod doesn't support multiple NIC attachments for pod, falling back to default one interface per pod")
				}
				// Check that we have a trunk
				trunkENI := s.ipamContext.dataStoreAccess.GetDataStore(DefaultNetworkCardIndex).GetTrunkENI()
				if trunkENI == "" {
					log.Warn("Send AddNetworkReply: No trunk ENI found, cannot add a pod ENI")
					return &failureResponse, nil
				}
				trunkENILinkIndex, err = s.ipamContext.getTrunkLinkIndex()
				if err != nil {
					log.Warn("Send AddNetworkReply: No trunk ENI Link Index found, cannot add a pod ENI")
					return &failureResponse, nil
				}
				val, branch := pod.Annotations["vpc.amazonaws.com/pod-eni"]
				if branch {
					// Parse JSON data
					var podENIData []PodENIData
					err := json.Unmarshal([]byte(val), &podENIData)
					if err != nil || len(podENIData) < 1 {
						log.Errorf("Failed to unmarshal PodENIData JSON: %v", err)
						return &failureResponse, nil
					}
					firstENI := podENIData[0]
					// Get pod IPv4 or IPv6 address based on mode
					if s.ipamContext.enableIPv6 {
						ipv6Addr = firstENI.IPV6Addr
					} else {
						ipv4Addr = firstENI.PrivateIP
					}
					branchENIMAC = firstENI.IfAddress
					vlanID = firstENI.VlanID
					log.Debugf("Pod vlandId: %d", vlanID)

					if (ipv4Addr == "" && ipv6Addr == "") || branchENIMAC == "" || vlanID == 0 {
						log.Errorf("Failed to parse pod-ENI annotation: %s", val)
						return &failureResponse, nil
					}
					var subnetCIDR *net.IPNet
					if s.ipamContext.enableIPv6 {
						_, subnetCIDR, err = net.ParseCIDR(firstENI.SubnetV6CIDR)
						if err != nil {
							log.Errorf("Failed to parse V6 subnet CIDR: %s", firstENI.SubnetV6CIDR)
							return &failureResponse, nil
						}
					} else {
						_, subnetCIDR, err = net.ParseCIDR(firstENI.SubnetCIDR)
						if err != nil {
							log.Errorf("Failed to parse V4 subnet CIDR: %s", firstENI.SubnetCIDR)
							return &failureResponse, nil
						}
					}
					var gw net.IP
					// For IPv6, the gateway is derived from the RA route on the primary ENI. The primary ENI is always in the same subnet as the trunk and branch ENI.
					// For IPv4, the gateway is always the .1 address for the subnet CIDR.
					if s.ipamContext.enableIPv6 {
						gw = networkutils.GetIPv6Gateway()
					} else {
						gw = networkutils.GetIPv4Gateway(subnetCIDR)
					}
					podENISubnetGW = gw.String()
					deviceNumber = -1 // Not needed for branch ENI, they depend on trunkENIDeviceIndex

					ipAddrs = append(ipAddrs, &rpc.IPAllocationMetadata{
						IPv4Addr:     ipv4Addr,
						IPv6Addr:     ipv6Addr,
						DeviceNumber: int32(deviceNumber),
						RouteTableId: int32(deviceNumber) + 1, // This will always be device number + 1 as SGP won't run on multi-NIC
					})
				} else {
					log.Infof("Send AddNetworkReply: failed to get Branch ENI resource")
					return &failureResponse, nil
				}
			}
		}
	}

	if s.ipamContext.enableIPv4 && ipv4Addr == "" ||
		s.ipamContext.enableIPv6 && ipv6Addr == "" {

		ipsRequired := defaultIpPerPodRequired
		ipsAllocated := 0

		if in.RequiresMultiNICAttachment {
			if !s.ipamContext.enableMultiNICSupport {
				log.Errorf("enable multi-nic feature on CNI for creating multi-nic-attachment pods %+v", in)
				return &failureResponse, nil
			}
			ipsRequired = len(s.ipamContext.dataStoreAccess.DataStores)
		}

		log.Infof("Required MultiNIC access %t, interfaces required %+v", in.RequiresMultiNICAttachment, ipsRequired)

		if in.ContainerID == "" || in.IfName == "" || in.NetworkName == "" {
			log.Errorf("Unable to generate IPAMKey from %+v", in)
			return &failureResponse, nil
		}

		for _, ds := range s.ipamContext.dataStoreAccess.DataStores {
			networkCard := ds.GetNetworkCard()
			if ipsAllocated == ipsRequired {
				break
			}

			ipamKey = datastore.IPAMKey{
				ContainerID: in.ContainerID,
				IfName:      in.IfName,
				NetworkName: in.NetworkName,
			}

			ipamMetadata = datastore.IPAMMetadata{
				K8SPodNamespace: in.K8S_POD_NAMESPACE,
				K8SPodName:      in.K8S_POD_NAME,
				InterfacesCount: ipsRequired,
			}

			ipv4Addr, ipv6Addr, deviceNumber, routeTableId, err = ds.AssignPodIPAddress(ipamKey, ipamMetadata, s.ipamContext.enableIPv4, s.ipamContext.enableIPv6)

			if err != nil {
				log.Warnf("Failed to assign IPs from network card %d: %v", networkCard, err)
				if stderrors.Is(err, datastore.ErrNoAvailableIPInDataStore) {
					starvedCards = append(starvedCards, networkCard)
				}
				// continue to look through other datastores till you are unable to find an IP address when ONLY 1 ip is required
				// if the last datastore also return ErrNoAvailableIPInDataStore, return an error
				if stderrors.Is(err, datastore.ErrNoAvailableIPInDataStore) && ipsRequired == defaultIpPerPodRequired && networkCard != len(s.ipamContext.dataStoreAccess.DataStores)-1 {
					continue
				}
				errors = multiErr.Append(errors, err)
				break
			}

			log.Infof("Assigned IP from network card: %d -> IPv4: %s, IPv6: %s, device number: %d, ", networkCard, ipv4Addr, ipv6Addr, deviceNumber)
			ipAddrs = append(ipAddrs, &rpc.IPAllocationMetadata{
				IPv4Addr:     ipv4Addr,
				IPv6Addr:     ipv6Addr,
				DeviceNumber: int32(deviceNumber),
				RouteTableId: int32(routeTableId),
			})

			ipsAllocated += 1
		}
	}

	if errors != nil {
		log.Errorf("Returning failure response for AddNetwork: %v", errors)
		// starvedCards is empty unless a card ran out of addresses, so this does nothing
		// for a failure with any other cause.
		s.recordPodIPAllocationFailure(starvedCards)
	} else {
		log.Infof("Address assigned from datastores:  %d", len(ipAddrs))
		var pbVPCV4cidrs, pbVPCV6cidrs []string
		var useExternalSNAT bool

		if s.ipamContext.enableIPv4 {
			pbVPCV4cidrs, err = s.ipamContext.awsClient.GetVPCIPv4CIDRs()
			if err != nil {
				return &failureResponse, err
			}
			for _, cidr := range pbVPCV4cidrs {
				log.Debugf("VPC CIDR %s", cidr)
			}
			useExternalSNAT = s.ipamContext.networkClient.UseExternalSNAT()
			if !useExternalSNAT {
				for _, cidr := range s.ipamContext.networkClient.GetExcludeSNATCIDRs() {
					log.Debugf("CIDR SNAT Exclusion %s", cidr)
					pbVPCV4cidrs = append(pbVPCV4cidrs, cidr)
				}
			}
		} else if s.ipamContext.enableIPv6 {
			pbVPCV6cidrs, err = s.ipamContext.awsClient.GetVPCIPv6CIDRs()
			if err != nil {
				return &failureResponse, err
			}
			for _, cidr := range pbVPCV6cidrs {
				log.Debugf("VPC V6 CIDR %s", cidr)
			}
		}

		if s.ipamContext.enablePodIPAnnotation {

			// We are only adding the pods primary IP to annotation
			ipAddr := lo.Ternary(s.ipamContext.enableIPv6, ipAddrs[0].GetIPv6Addr(), ipAddrs[0].GetIPv4Addr())
			err = s.ipamContext.AnnotatePod(in.K8S_POD_NAME, in.K8S_POD_NAMESPACE, vpccniPodIPKey, ipAddr, "")
			if err != nil {
				log.Errorf("Failed to add the pod annotation: %v", err)
				errors = multiErr.Append(errors, err)
			}
		}

		resp = rpc.AddNetworkReply{
			IPAllocationMetadata: ipAddrs,
			UseExternalSNAT:      useExternalSNAT,
			VPCv4CIDRs:           pbVPCV4cidrs,
			VPCv6CIDRs:           pbVPCV6cidrs,
			PodVlanId:            int32(vlanID),
			PodENIMAC:            branchENIMAC,
			PodENISubnetGW:       podENISubnetGW,
			ParentIfIndex:        int32(trunkENILinkIndex),
			NetworkPolicyMode:    s.ipamContext.networkPolicyMode,
		}
	}

	resp.Success = errors == nil
	if resp.Success && resp.PodVlanId == 0 {
		// Flow offload is decided asynchronously and never fails pod setup.
		var v4 []string
		for _, a := range resp.IPAllocationMetadata {
			v4 = append(v4, a.GetIPv4Addr())
		}
		s.ipamContext.notifyFlowOffloadAdded(in.K8S_POD_NAMESPACE, in.K8S_POD_NAME, in.ContainerID, in.K8S_POD_UID, v4)
	}
	log.Infof("Send AddNetworkReply: Success: %t IPAddr: %v, resp: %s, err: %v", resp.Success, resp.IPAllocationMetadata, &resp, err)
	return &resp, nil
}

func (s *server) validateVersion(clientVersion string) error {
	if s.version != clientVersion {
		return status.Errorf(codes.FailedPrecondition, "wrong client version %q (!= %q)", clientVersion, s.version)
	}
	return nil
}

func (s *server) DelNetwork(ctx context.Context, in *rpc.DelNetworkRequest) (*rpc.DelNetworkReply, error) {
	log.Infof("Received DelNetwork for Sandbox %s", in.ContainerID)
	log.Debugf("DelNetworkRequest: %s", in)
	prometheusmetrics.DelIPCnt.With(prometheus.Labels{"reason": in.Reason}).Inc()
	var ipv4Addr, ipv6Addr, cidrStr string

	// Do this early, but after logging trace
	if err := s.validateVersion(in.ClientVersion); err != nil {
		log.Warnf("Rejecting DelNetwork request: %v", err)
		return nil, err
	}

	ipamKey := datastore.IPAMKey{
		ContainerID: in.ContainerID,
		IfName:      in.IfName,
		NetworkName: in.NetworkName,
	}
	var errors error
	var ipAddr []*rpc.IPAllocationMetadata

	ipsToMatch := 1
	ipsFound := 0
	for _, ds := range s.ipamContext.dataStoreAccess.DataStores {
		networkCard := ds.GetNetworkCard()

		// All datastores will store this count in its datastore
		if ipsToMatch == ipsFound {
			break
		}

		eni, ip, deviceNumber, ipsAllocated, routeTableId, err := ds.UnassignPodIPAddress(ipamKey)
		if err == nil && s.ipamContext.enableIPv4 {
			// Queue the flow offload DEL as soon as the IP is released, before
			// the EC2 and API server calls below.
			s.ipamContext.notifyFlowOffloadDeleted(in.ContainerID, []string{ip})
		}

		// ipsAllocated will always be same in all datastores for a Pod, so this will not change ever between datastores
		if ipsAllocated > 0 {
			log.Debugf("IPs allocated for the pod: %d", ipsAllocated)
			ipsToMatch = ipsAllocated
		}

		if s.ipamContext.enableIPv4 {
			ipv4Addr = ip
			cidr := net.IPNet{IP: net.ParseIP(ip), Mask: net.IPv4Mask(255, 255, 255, 255)}
			cidrStr = cidr.String()
		} else if s.ipamContext.enableIPv6 {
			ipv6Addr = ip
		}

		if s.ipamContext.enableIPv4 && eni != nil {
			// cidrStr will be pod IP i.e, IP/32 for v4 (or) IP/128 for v6.
			// Case 1: PD is enabled but IP/32 key in AvailableIPv4Cidrs[cidrStr] exists, this means it is a secondary IP. Added IsPrefix check just for sanity.
			// So this IP should be released immediately.
			// Case 2: PD is disabled then IP/32 key in AvailableIPv4Cidrs[cidrStr] will not exists since key to AvailableIPv4Cidrs will be either /28 prefix or /32
			// secondary IP. Hence now see if we need free up a prefix is no other pods are using it.
			if s.ipamContext.enablePrefixDelegation && eni.AvailableIPv4Cidrs[cidrStr] != nil && eni.AvailableIPv4Cidrs[cidrStr].IsPrefix {
				log.Debugf("IP belongs to secondary pool with PD enabled so free IP from EC2")
				s.ipamContext.tryUnassignIPFromENI(ctx, eni.ID, networkCard)
			} else if !s.ipamContext.enablePrefixDelegation && eni.AvailableIPv4Cidrs[cidrStr] == nil {
				log.Debugf("IP belongs to prefix pool with PD disabled so try free prefix from EC2")
				s.ipamContext.tryUnassignPrefixFromENI(ctx, eni.ID, networkCard)
			}
		}

		if err == datastore.ErrUnknownPod {
			if s.ipamContext.enablePodENI {
				pod, err := s.ipamContext.GetPod(in.K8S_POD_NAME, in.K8S_POD_NAMESPACE)
				if err != nil {
					if k8serror.IsNotFound(err) {
						log.Warn("Send DelNetworkReply: pod not found")
						return &rpc.DelNetworkReply{Success: true}, nil
					}
					log.Warnf("Send DelNetworkReply: Failed to get pod spec: %v", err)
					return &rpc.DelNetworkReply{Success: false}, err
				}
				if string(pod.ObjectMeta.UID) != in.K8S_POD_UID {
					log.Errorf("Send DelNetworkReply: pod UID mismatch")
					err = fmt.Errorf("%w: got %s, expected %s", datastore.ErrPodUIDMismatch, in.K8S_POD_UID, pod.ObjectMeta.UID)
					return &rpc.DelNetworkReply{Success: false}, err
				}
				val, branch := pod.Annotations["vpc.amazonaws.com/pod-eni"]
				if branch {
					// Parse JSON data
					var podENIData []PodENIData
					err := json.Unmarshal([]byte(val), &podENIData)
					if err != nil {
						log.Errorf("Failed to unmarshal PodENIData JSON: %v", err)
						return &rpc.DelNetworkReply{Success: false}, err
					}
					if len(podENIData) < 1 {
						err = fmt.Errorf("parsed PodENIData is empty")
						log.Errorf("Failed to parse PodENIData: %v", err)
						return &rpc.DelNetworkReply{Success: false}, err
					}
					return &rpc.DelNetworkReply{
						Success:              true,
						PodVlanId:            int32(podENIData[0].VlanID),
						IPAllocationMetadata: []*rpc.IPAllocationMetadata{{IPv4Addr: podENIData[0].PrivateIP}},
						NetworkPolicyMode:    s.ipamContext.networkPolicyMode,
					}, err
				}
			}

			// If ip address is still empty, continue till we reach the end of datastore
			// This happens when pod is not in on network card 0, DS will return datastore.ErrUnknownPod
			if ip == "" && networkCard != len(s.ipamContext.dataStoreAccess.DataStores)-1 {
				log.Debugf("Pod doesn't belong to Network Card %d, looking into next datastore", networkCard)
				continue
			}
		}

		if err != nil {
			errors = multiErr.Append(errors, err)
		} else {
			ipAddr = append(ipAddr, &rpc.IPAllocationMetadata{
				IPv4Addr:     ipv4Addr,
				IPv6Addr:     ipv6Addr,
				DeviceNumber: int32(deviceNumber),
				RouteTableId: int32(routeTableId),
			})
			ipsFound += 1

			log.Debugf("IPs allocated for the pod: %d, IPs found: %d", ipsAllocated, ipsFound)
		}
	}

	if ipsFound > 0 && s.ipamContext.enablePodIPAnnotation {
		// On DEL, we pass IP being released
		ip := lo.Ternary(s.ipamContext.enableIPv6, ipAddr[0].GetIPv6Addr(), ipAddr[0].GetIPv4Addr())
		err := s.ipamContext.AnnotatePod(in.K8S_POD_NAME, in.K8S_POD_NAMESPACE, vpccniPodIPKey, "", ip)
		if err != nil {
			log.Errorf("Failed to delete the pod annotation: %v", err)
			errors = multiErr.Append(errors, err)
		}
	}

	log.Infof("Send DelNetworkReply: IPAddress: %+v, err: %v", ipAddr, errors)
	return &rpc.DelNetworkReply{
		Success:              errors == nil,
		IPAllocationMetadata: ipAddr,
		NetworkPolicyMode:    s.ipamContext.networkPolicyMode,
	}, errors
}

func (s *server) GetNetworkPolicyConfigs(ctx context.Context, e *emptypb.Empty) (*rpc.NetworkPolicyAgentConfigReply, error) {
	log.Infof("Received request for Network Policy Agent configs")

	resp := &rpc.NetworkPolicyAgentConfigReply{
		NetworkPolicyMode: s.ipamContext.networkPolicyMode,
		MultiNICEnabled:   s.ipamContext.enableMultiNICSupport,
		InstanceID:        s.ipamContext.awsClient.GetInstanceID(),
		Region:            s.ipamContext.awsClient.GetRegion(),
	}

	// Serve the node IP so the network policy agent doesn't query IMDS itself.
	if s.ipamContext.enableIPv6 {
		if ipv6 := s.ipamContext.awsClient.GetLocalIPv6(); ipv6 != nil {
			resp.NodeIPv6 = ipv6.String()
		}
	} else {
		if ipv4 := s.ipamContext.awsClient.GetLocalIPv4(); ipv4 != nil {
			resp.NodeIPv4 = ipv4.String()
		}
	}

	log.Infof("Send NetworkPolicyAgentConfigReply: NetworkPolicyMode: %v, MultiNICEnabled: %v, NodeIPv4: %v, NodeIPv6: %v, InstanceID: %v, Region: %v",
		resp.NetworkPolicyMode, resp.MultiNICEnabled, resp.NodeIPv4, resp.NodeIPv6, resp.InstanceID, resp.Region)
	return resp, nil
}

// RunRPCHandler handles request from gRPC
func (c *IPAMContext) RunRPCHandler(version string) error {
	return c.runRPCHandlerWithSocketPath(version, ipamdGRPCSocketPath)
}

func (c *IPAMContext) runRPCHandlerWithSocketPath(version string, socketPath string) error {
	log.Infof("Serving RPC Handler version %s on unix:%s", version, socketPath)

	// Ensure the parent directory exists
	if err := os.MkdirAll(filepath.Dir(socketPath), 0755); err != nil {
		return errors.Wrap(err, "ipamd: failed to create socket directory")
	}

	// Remove stale socket file from a previous run
	if err := os.Remove(socketPath); err != nil && !os.IsNotExist(err) {
		return errors.Wrap(err, "ipamd: failed to remove stale socket")
	}

	listener, err := net.Listen("unix", socketPath)
	if err != nil {
		log.Errorf("Failed to listen on Unix socket %s: %v", socketPath, err)
		return errors.Wrap(err, "ipamd: failed to listen on Unix socket")
	}

	// Restrict socket to root:root 0660. The CNI plugin runs as root (invoked by kubelet).
	if err := os.Chmod(socketPath, 0660); err != nil {
		listener.Close()
		_ = os.Remove(socketPath)
		return errors.Wrap(err, "ipamd: failed to set socket permissions")
	}

	grpcServer := grpc.NewServer()
	rpc.RegisterCNIBackendServer(grpcServer, &server{version: version, ipamContext: c})
	rpc.RegisterConfigServerBackendServer(grpcServer, &server{version: version, ipamContext: c})
	healthServer := health.NewServer()
	healthServer.SetServingStatus(grpcHealthServiceName, healthpb.HealthCheckResponse_SERVING)
	healthpb.RegisterHealthServer(grpcServer, healthServer)

	// Register reflection service on gRPC server.
	reflection.Register(grpcServer)

	// Add shutdown hook
	go c.shutdownListener()
	if err := grpcServer.Serve(listener); err != nil {
		log.Errorf("Failed to start server on Unix socket: %v", err)
		return errors.Wrap(err, "ipamd: failed to start server on Unix socket")
	}
	return nil
}

// shutdownListener - Listen to signals and set ipamd to be in status "terminating"
func (c *IPAMContext) shutdownListener() {
	log.Info("Setting up shutdown hook.")
	sig := make(chan os.Signal, 1)

	// Interrupt signal sent from terminal
	signal.Notify(sig, syscall.SIGINT)
	// Terminate signal sent from Kubernetes
	signal.Notify(sig, syscall.SIGTERM)

	<-sig
	log.Info("Received shutdown signal, setting 'terminating' to true")
	// We received an interrupt signal, shut down.
	c.setTerminating()
}

// recordPodIPAllocationFailure records the subnets to report as eks_insight after a failed
// AddNetwork. starvedCards are the network cards that ran out of addresses for this pod. A
// card's subnets are reported only while ipamd has no un-refused ENI left to grow on it, so
// a failure with any other cause reports nothing.
func (s *server) recordPodIPAllocationFailure(starvedCards []int) {
	var report []string
	for _, networkCard := range starvedCards {
		ds := s.ipamContext.dataStoreAccess.GetDataStore(networkCard)
		if ds == nil {
			continue
		}
		// The subnets ipamd tried to grow this card into and was refused. A card with no
		// evidence contributes nothing and does not silence the others.
		refused := s.ipamContext.eksRefusals.Recent(networkCard)
		if len(refused) == 0 || s.hasUnrefusedENIWithRoom(ds, refused) {
			continue
		}
		report = append(report, refused...)
	}
	if len(report) == 0 {
		return
	}
	s.ipamContext.eksInsights.Record(report, eksinsight.HoldDownFor(s.ipamContext.ipCooldown))
}

// hasUnrefusedENIWithRoom reports whether this card has an ENI that can take more addresses in
// a subnet EC2 did not refuse, counting room the way the pool manager does. Such an ENI is an
// alternative ipamd tops up instead of growing into a refused subnet. The primary ENI is
// skipped under custom networking, where it does not serve pod addresses.
func (s *server) hasUnrefusedENIWithRoom(ds *datastore.DataStore, refused []string) bool {
	refusedSet := make(map[string]struct{}, len(refused))
	for _, subnet := range refused {
		refusedSet[subnet] = struct{}{}
	}
	maxPerENI := s.ipamContext.maxIPsPerENI
	if s.ipamContext.enablePrefixDelegation {
		maxPerENI = s.ipamContext.maxPrefixesPerENI
	}
	for _, eni := range ds.GetAllocatableENIs(maxPerENI, s.ipamContext.useCustomNetworking) {
		if _, isRefused := refusedSet[eni.SubnetID]; !isRefused {
			return true
		}
	}
	return false
}
