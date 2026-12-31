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
	"errors"
	"net"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/vishvananda/netlink"
	"golang.org/x/sys/unix"
)

type fakeNetlink struct {
	routes  []netlink.Route
	links   map[int]netlink.Link
	listErr error
	filter  *netlink.Route
	mask    uint64
}

func (f *fakeNetlink) RouteListFiltered(family int, filter *netlink.Route, mask uint64) ([]netlink.Route, error) {
	f.filter, f.mask = filter, mask
	var out []netlink.Route
	for _, r := range f.routes {
		if r.Dst != nil && filter.Dst != nil && r.Dst.String() == filter.Dst.String() && r.Table == filter.Table {
			out = append(out, r)
		}
	}
	return out, nil
}

func (f *fakeNetlink) LinkByIndex(i int) (netlink.Link, error) {
	if l, ok := f.links[i]; ok {
		return l, nil
	}
	return nil, errors.New("no such link")
}

func (f *fakeNetlink) LinkList() ([]netlink.Link, error) {
	if f.listErr != nil {
		return nil, f.listErr
	}
	var out []netlink.Link
	for i := 1; i <= len(f.links)+10; i++ {
		if l, ok := f.links[i]; ok {
			out = append(out, l)
		}
	}
	return out, nil
}

func hostRoute(ip string, link int, table int) netlink.Route {
	return netlink.Route{Dst: &net.IPNet{IP: net.ParseIP(ip).To4(), Mask: net.CIDRMask(32, 32)}, LinkIndex: link, Table: table}
}

func mac(s string) net.HardwareAddr {
	m, _ := net.ParseMAC(s)
	return m
}

func TestHostVethFindsPodVeth(t *testing.T) {
	nl := &fakeNetlink{
		routes: []netlink.Route{hostRoute("10.0.0.5", 7, unix.RT_TABLE_MAIN)},
		links:  map[int]netlink.Link{7: &netlink.Veth{LinkAttrs: netlink.LinkAttrs{Name: "eni1234", Index: 7}}},
	}
	veth, err := HostVethFunc(nl)(net.ParseIP("10.0.0.5"))
	require.NoError(t, err)
	assert.Equal(t, "eni1234", veth)
	assert.Equal(t, unix.RT_TABLE_MAIN, nl.filter.Table)
	assert.Equal(t, uint64(netlink.RT_FILTER_DST|netlink.RT_FILTER_TABLE), nl.mask)
}

func TestHostVethNotReadyWithoutRoute(t *testing.T) {
	nl := &fakeNetlink{links: map[int]netlink.Link{}}
	_, err := HostVethFunc(nl)(net.ParseIP("10.0.0.5"))
	assert.ErrorIs(t, err, ErrNotReady)
}

func TestHostVethIgnoresNonVethRoute(t *testing.T) {
	// e.g. an IP routed out of an ENI rather than to a pod
	nl := &fakeNetlink{
		routes: []netlink.Route{hostRoute("10.0.0.6", 2, unix.RT_TABLE_MAIN)},
		links:  map[int]netlink.Link{2: &netlink.Device{LinkAttrs: netlink.LinkAttrs{Name: "ens5", Index: 2}}},
	}
	_, err := HostVethFunc(nl)(net.ParseIP("10.0.0.6"))
	assert.ErrorIs(t, err, ErrNotReady)
}

func TestENIDevicesMatchesMACsAndSkipsVeths(t *testing.T) {
	nl := &fakeNetlink{links: map[int]netlink.Link{
		1: &netlink.Device{LinkAttrs: netlink.LinkAttrs{Name: "lo", Index: 1}},
		2: &netlink.Device{LinkAttrs: netlink.LinkAttrs{Name: "ens5", Index: 2, HardwareAddr: mac("02:00:00:00:00:01")}},
		3: &netlink.Device{LinkAttrs: netlink.LinkAttrs{Name: "ens6", Index: 3, HardwareAddr: mac("02:00:00:00:00:02")}},
		4: &netlink.Veth{LinkAttrs: netlink.LinkAttrs{Name: "enicollide", Index: 4, HardwareAddr: mac("02:00:00:00:00:02")}},
		5: &netlink.Device{LinkAttrs: netlink.LinkAttrs{Name: "ens7", Index: 5, HardwareAddr: mac("02:00:00:00:00:09")}},
	}}
	devs, err := ENIDevicesFunc(nl, func() ([]string, error) {
		return []string{"02:00:00:00:00:01", "02:00:00:00:00:02"}, nil
	})()
	require.NoError(t, err)
	assert.Equal(t, []string{"ens5", "ens6"}, devs)
}

func TestENIDevicesPropagatesErrors(t *testing.T) {
	_, err := ENIDevicesFunc(&fakeNetlink{}, func() ([]string, error) { return nil, errors.New("imds down") })()
	assert.Error(t, err)
	_, err = ENIDevicesFunc(&fakeNetlink{listErr: errors.New("netlink")}, func() ([]string, error) { return []string{"02:00:00:00:00:01"}, nil })()
	assert.Error(t, err)
}
