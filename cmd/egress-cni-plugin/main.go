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

package main

import (
	"fmt"
	"net"
	"runtime"
	"strconv"

	"github.com/containernetworking/cni/pkg/skel"
	"github.com/containernetworking/cni/pkg/types"
	current "github.com/containernetworking/cni/pkg/types/100"
	cniversion "github.com/containernetworking/cni/pkg/version"
	"github.com/containernetworking/plugins/pkg/utils"

	"github.com/aws/amazon-vpc-cni-k8s/cmd/egress-cni-plugin/snat"
)

var version string

func init() {
	// this ensures that main runs only on main thread (thread group leader).
	// since namespace ops (unshare, setns) are done for a single thread, we
	// must ensure that the goroutine does not jump from OS thread to thread
	runtime.LockOSThread()
}

func main() {
	skel.PluginMain(cmdAdd, nil, cmdDel, cniversion.All, fmt.Sprintf("egress CNI plugin %s", version))
}

func cmdAdd(args *skel.CmdArgs) error {
	ec := NewEgressAddContext(args.Netns, args.IfName)
	return add(args, &ec)
}

func add(args *skel.CmdArgs, ec *egressContext) (err error) {
	ec.NetConf, ec.Log, err = LoadConf(args.StdinData)
	if err != nil {
		return fmt.Errorf("failed to parse config: %v", err)
	}

	ec.Log.Debugf("Received an Add request: nsPath: %s conf=%+v", ec.NsPath, *ec.NetConf)
	ec.ContainerID = args.ContainerID
	// uncomment following lines to debug inputs
	//stdin := args.StdinData
	//args.StdinData = nil
	//ec.Log.Debugf("args: %+v, stdinData: %+v", *args, string(stdin))
	//args.StdinData = stdin

	if ec.NetConf.PrevResult == nil {
		ec.Log.Debugf("must be called as a chained plugin")
		return fmt.Errorf("must be called as a chained plugin")
	}

	ec.Result, err = current.GetResult(ec.NetConf.PrevResult)
	if err != nil {
		ec.Log.Errorf("failed to get PrevResult: %v", err)
		return err
	}
	// Convert MTU from string to int
	ec.Mtu, err = strconv.Atoi(ec.NetConf.MTU)
	if err != nil {
		ec.Log.Errorf("failed to parse MTU: %s, err: %v", ec.NetConf.MTU, err)
		return err
	}
	// We will not be vending out this as a separate plugin by itself, and it is only intended to be used as a
	// chained plugin to VPC CNI. We only need this plugin to kick in if egress is enabled in VPC CNI. So, the
	// value of an env variable in VPC CNI determines whether this plugin should be enabled and this is an attempt to
	// pass through the variable configured in VPC CNI.
	if ec.NetConf.Enabled != "true" {
		return types.PrintResult(ec.Result, ec.NetConf.CNIVersion)
	}

	// Invoke ipam del if err to avoid ip leak
	defer func() {
		if err != nil {
			releaseIPAM := true
			if ec.TmpResult != nil && len(ec.TmpResult.IPs) > 0 {
				releaseIPAM = ec.cleanupFailedAdd(ec.TmpResult.IPs[0].Address.IP)
			}
			if releaseIPAM {
				_ = ec.Ipam.ExecDel(ec.NetConf.IPAM.Type, args.StdinData)
			}
		}
	}()
	err = ec.hostLocalIpamAdd(args.StdinData)
	if err != nil {
		ec.Log.Errorf("failed to get one ip address from host-local ipam: %v", err)
		return err
	}

	ec.SnatComment = utils.FormatComment(ec.NetConf.Name, args.ContainerID)
	if ec.NetConf.NodeIP.To4() == nil { // NodeIP is not IPv4 address, pod IPv6 egress for eks IPv4 cluster
		if ec.NetConf.NodeIP == nil || !ec.NetConf.NodeIP.IsGlobalUnicast() {
			return fmt.Errorf("global unicast IPv6 not found in host primary interface which is mandatory to support IPv6 egress")
		}
		ec.SnatChain = utils.MustFormatChainNameWithPrefix(ec.NetConf.Name, args.ContainerID, "E6-")
		ec.NetConf.IfName = egressIPv6InterfaceName
		err = ec.cmdAddEgressV6()
	} else { // NodeIP is IPv4 address, pod IPv4 egress for eks IPv6 cluster
		ec.SnatChain = utils.MustFormatChainNameWithPrefix(ec.NetConf.Name, args.ContainerID, "E4-")
		ec.NetConf.IfName = egressIPv4InterfaceName
		err = ec.cmdAddEgressV4()
	}
	return err
}

// cleanupFailedAdd removes any host state created by a failed ADD. It returns
// true only when IPAM can safely release the address.
func (ec *egressContext) cleanupFailedAdd(ip net.IP) bool {
	if ec.IPTablesIface == nil || ec.SnatChain == "" {
		return true
	}
	cleanupSucceeded := true
	if jumpErr := removeJumpsToChain(ec.IPTablesIface, "nat", "POSTROUTING", ec.SnatChain); jumpErr != nil {
		ec.Log.Errorf("failed to clean up stale SNAT jumps for %s: %v", ip, jumpErr)
		cleanupSucceeded = false
	}
	if snatErr := snat.Del(ec.IPTablesIface, ip, ec.SnatChain, ec.SnatComment); snatErr != nil {
		ec.Log.Errorf("failed to clean up SNAT state for %s: %v", ip, snatErr)
		cleanupSucceeded = false
	}
	if !cleanupSucceeded {
		// Keep the guard and add a fail-closed DROP so the address cannot be
		// used for source spoofing while the cleanup is incomplete.
		if guardErr := ec.ensureTemporarySourceGuardDrop(ip); guardErr != nil {
			ec.Log.Errorf("failed to add temporary source guard for %s: %v", ip, guardErr)
		}
		return false
	}
	if guardErr := ec.deleteHostSourceGuard(ip); guardErr != nil {
		ec.Log.Errorf("failed to clean up source guard for %s: %v", ip, guardErr)
		if tempErr := ec.ensureTemporarySourceGuardDrop(ip); tempErr != nil {
			ec.Log.Errorf("failed to add temporary source guard for %s: %v", ip, tempErr)
		}
		return false
	}
	return true
}

func cmdDel(args *skel.CmdArgs) error {
	ec := NewEgressDelContext(args.Netns)
	return del(args, &ec)
}

func del(args *skel.CmdArgs, ec *egressContext) (err error) {
	ec.NetConf, ec.Log, err = LoadConf(args.StdinData)
	if err != nil {
		return fmt.Errorf("failed to parse config: %v", err)
	}
	ec.Log.Debugf("Received a Del request: nsPath: %s conf=%+v", ec.NsPath, *ec.NetConf)
	ec.ContainerID = args.ContainerID

	// We only need this plugin to kick in if egress is enabled
	if ec.NetConf.Enabled != "true" {
		ec.Log.Debugf("egress-cni plugin is disabled")
		return nil
	}

	ec.SnatComment = utils.FormatComment(ec.NetConf.Name, args.ContainerID)
	var ipv4 bool
	if ec.NetConf.NodeIP.To4() == nil { // NodeIP is not IPv4 address
		ipv4 = false
		ec.SnatChain = utils.MustFormatChainNameWithPrefix(ec.NetConf.Name, args.ContainerID, "E6-")
		// IPv6 egress
		ec.NetConf.IfName = egressIPv6InterfaceName
	} else {
		ipv4 = true
		ec.SnatChain = utils.MustFormatChainNameWithPrefix(ec.NetConf.Name, args.ContainerID, "E4-")
		// IPv4 egress
		ec.NetConf.IfName = egressIPv4InterfaceName
	}

	cmdErr := ec.cmdDelEgress(ipv4)
	if cmdErr != nil {
		return cmdErr
	}
	if ipamErr := ec.Ipam.ExecDel(ec.NetConf.IPAM.Type, args.StdinData); ipamErr != nil {
		ec.Log.Debugf("running IPAM plugin failed: %v", ipamErr)
		return fmt.Errorf("running IPAM plugin failed: %v", ipamErr)
	}
	return nil
}
