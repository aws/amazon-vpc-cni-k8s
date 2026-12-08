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

// Package hostipamwrapper is a wrapper method for the hostipam package
package hostipamwrapper

import (
	"net"
	"os"
	"path/filepath"
	"strings"

	"github.com/containernetworking/cni/pkg/types"
	current "github.com/containernetworking/cni/pkg/types/100"
	_ipam "github.com/containernetworking/plugins/pkg/ipam"
	"github.com/containernetworking/plugins/plugins/ipam/host-local/backend/allocator"
	"github.com/containernetworking/plugins/plugins/ipam/host-local/backend/disk"
)

// HostIpam is an interface created to make code unit testable.
// Both the hostipam package version and mocked version implement the same interface
type HostIpam interface {
	ExecAdd(plugin string, netconf []byte) (types.Result, error)

	ExecCheck(plugin string, netconf []byte) error

	ExecDel(plugin string, netconf []byte) error

	ConfigureIface(ifName string, res *current.Result) error

	// AllocatedIPs returns the IPs the host-local store holds for the container interface,
	// i.e. the IPs that ExecDel with the same netconf would release
	AllocatedIPs(netconf []byte, containerID, ifName string) ([]net.IP, error)
}

type hostipam struct{}

// NewIpam return a new HostIpam object
func NewIpam() HostIpam {
	return &hostipam{}
}
func (h *hostipam) ExecAdd(plugin string, netconf []byte) (types.Result, error) {
	return _ipam.ExecAdd(plugin, netconf)
}

func (h *hostipam) ExecCheck(plugin string, netconf []byte) error {
	return _ipam.ExecCheck(plugin, netconf)
}

func (h *hostipam) ExecDel(plugin string, netconf []byte) error {
	return _ipam.ExecDel(plugin, netconf)
}

func (h *hostipam) ConfigureIface(ifName string, res *current.Result) error {
	return _ipam.ConfigureIface(ifName, res)
}

// AllocatedIPs reads the store directly because disk.Store.GetByID skips files it cannot read,
// and DEL must fail rather than release an IP whose flows it never saw.
func (h *hostipam) AllocatedIPs(netconf []byte, containerID, ifName string) ([]net.IP, error) {
	id := strings.TrimSpace(containerID)
	var ips []net.IP
	err := withLockedStore(netconf, func(dir string) error {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return err
		}
		for _, e := range entries {
			ip := net.ParseIP(e.Name()) // nil for the lock and last_reserved_ip files
			if ip == nil {
				continue
			}
			data, err := os.ReadFile(filepath.Join(dir, e.Name()))
			if err != nil {
				return err
			}
			// match the bare-ID form too, as host-local's own release does for stores written before it recorded ifName
			if owner := strings.TrimSpace(string(data)); owner == id+disk.LineBreak+ifName || owner == id {
				ips = append(ips, ip)
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return ips, nil
}

// withLockedStore runs fn on the host-local store directory of netconf under the lock host-local takes to
// allocate and release, so fn never sees a change in progress. fn must not invoke host-local: it would wait
// for the same lock.
func withLockedStore(netconf []byte, fn func(dir string) error) error {
	ipamConf, _, err := allocator.LoadIPAMConfig(netconf, "")
	if err != nil {
		return err
	}
	dataDir := ipamConf.DataDir
	if dataDir == "" {
		dataDir = "/var/lib/cni/networks" // host-local's default
	}
	store, err := disk.New(ipamConf.Name, dataDir) // creates the store directory and its lock file if missing
	if err != nil {
		return err
	}
	defer store.Close()
	if err = store.Lock(); err != nil {
		return err
	}
	defer store.Unlock()
	return fn(filepath.Join(dataDir, ipamConf.Name))
}
