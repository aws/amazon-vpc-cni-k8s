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

package flowoffload

import (
	"fmt"
	"net"
	"strings"

	"github.com/vishvananda/netlink"
	"golang.org/x/sys/unix"
)

// NetlinkOps is the netlink subset used to find pod veths and ENI links.
type NetlinkOps interface {
	RouteListFiltered(family int, filter *netlink.Route, filterMask uint64) ([]netlink.Route, error)
	LinkByIndex(index int) (netlink.Link, error)
	LinkList() ([]netlink.Link, error)
}

type hostNetlink struct{}

func (hostNetlink) RouteListFiltered(family int, filter *netlink.Route, mask uint64) ([]netlink.Route, error) {
	return netlink.RouteListFiltered(family, filter, mask)
}
func (hostNetlink) LinkByIndex(i int) (netlink.Link, error) { return netlink.LinkByIndex(i) }
func (hostNetlink) LinkList() ([]netlink.Link, error)       { return netlink.LinkList() }

// HostNetlink returns NetlinkOps for the current (host) network namespace.
func HostNetlink() NetlinkOps { return hostNetlink{} }

// HostVethFunc returns a lookup of the host-side veth for a pod IP, found
// through the pod's /32 route in the main table that the CNI plugin installs.
// It returns ErrNotReady until that route and a veth link exist.
func HostVethFunc(nl NetlinkOps) func(ip net.IP) (string, error) {
	return func(ip net.IP) (string, error) {
		ip4 := ip.To4()
		if ip4 == nil {
			return "", fmt.Errorf("flowoffload: %s is not an IPv4 address", ip)
		}
		filter := &netlink.Route{
			Dst:   &net.IPNet{IP: ip4, Mask: net.CIDRMask(32, 32)},
			Table: unix.RT_TABLE_MAIN,
		}
		routes, err := nl.RouteListFiltered(netlink.FAMILY_V4, filter, netlink.RT_FILTER_DST|netlink.RT_FILTER_TABLE)
		if err != nil {
			return "", fmt.Errorf("flowoffload: route lookup for %s: %w", ip4, err)
		}
		for _, r := range routes {
			link, err := nl.LinkByIndex(r.LinkIndex)
			if err != nil {
				continue
			}
			if link.Type() == "veth" {
				return link.Attrs().Name, nil
			}
		}
		return "", ErrNotReady
	}
}

// ENIDevicesFunc returns a lookup of the link names of the ENIs whose MAC
// addresses macs returns. Pod veths are never ENIs, even if a MAC collides.
func ENIDevicesFunc(nl NetlinkOps, macs func() ([]string, error)) func() ([]string, error) {
	return func() ([]string, error) {
		want, err := macs()
		if err != nil {
			return nil, fmt.Errorf("flowoffload: listing ENI MACs: %w", err)
		}
		wanted := make(map[string]bool, len(want))
		for _, m := range want {
			wanted[strings.ToLower(m)] = true
		}
		links, err := nl.LinkList()
		if err != nil {
			return nil, fmt.Errorf("flowoffload: listing links: %w", err)
		}
		var devs []string
		for _, l := range links {
			if l.Type() == "veth" {
				continue
			}
			hw := l.Attrs().HardwareAddr
			if len(hw) > 0 && wanted[strings.ToLower(hw.String())] {
				devs = append(devs, l.Attrs().Name)
			}
		}
		return devs, nil
	}
}
