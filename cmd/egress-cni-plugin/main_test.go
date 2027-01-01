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
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"testing"

	"github.com/containernetworking/cni/pkg/skel"
	"github.com/containernetworking/cni/pkg/types"
	current "github.com/containernetworking/cni/pkg/types/100"
	cnins "github.com/containernetworking/plugins/pkg/ns"
	"github.com/coreos/go-iptables/iptables"
	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/vishvananda/netlink"

	mock_ipamwrapper "github.com/aws/amazon-vpc-cni-k8s/pkg/hostipamwrapper/mocks"
	"github.com/aws/amazon-vpc-cni-k8s/pkg/iptableswrapper"
	mock_iptables "github.com/aws/amazon-vpc-cni-k8s/pkg/iptableswrapper/mocks"
	mock_netlinkwrapper "github.com/aws/amazon-vpc-cni-k8s/pkg/netlinkwrapper/mocks"
	mock_nswrapper "github.com/aws/amazon-vpc-cni-k8s/pkg/nswrapper/mocks"
	mock_procsyswrapper "github.com/aws/amazon-vpc-cni-k8s/pkg/procsyswrapper/mocks"
	"github.com/aws/amazon-vpc-cni-k8s/pkg/utils/logger"
	mock_veth "github.com/aws/amazon-vpc-cni-k8s/pkg/vethwrapper/mocks"
)

const (
	snatChainV4 = "CNI-E4-5740307710ebfd5fb24f5"
	snatChainV6 = "CNI-E6-e335b08ae90730d0a659a"

	containerIDV4 = "containerId-123"
	containerIDV6 = "containerId-789"
)

func TestCmdAddV4(t *testing.T) {
	ctrl := gomock.NewController(t)

	args := &skel.CmdArgs{
		ContainerID: containerIDV4,
		IfName:      "eth0",
		StdinData: []byte(`{
				"cniVersion":"1.0.0",
				"mtu":"9001",
				"name":"aws-cni",
				"enabled":"true",
				"nodeIP": "192.168.1.123",
				"ipam": {"type":"host-local","ranges":[[{"subnet": "169.254.172.0/22"}]],"routes":[{"dst":"0.0.0.0"}],"dataDir":"/run/cni/v6pd/egress-v4-ipam"},
				"pluginLogFile":"egress-plugin.log",
				"pluginLogLevel":"DEBUG",
				"podSGEnforcingMode":"strict",
				"prevResult":
					{
					"cniVersion":"1.0.0",
					"interfaces":
						[
							{"name":"eni36e5b0ee702"},
							{"name":"eth0","sandbox":"/var/run/netns/cni-266298c1-b141-9c7f-f26b-97ff084f3fcc"},
							{"name":"dummy36e5b0ee702","mac":"0","sandbox":"0"}],
					"ips":
						[{"version":"6","interface":1,"address":"2600:1f16:828:c404:af46:9f44:d2ea:4569/128"}],
					"dns":{}
					},
				"type":"aws-cni",
				"vethPrefix":"eni"
		}`),
	}

	ec := egressContext{
		Procsys:       mock_procsyswrapper.NewMockProcSys(ctrl),
		Ns:            mock_nswrapper.NewMockNS(ctrl),
		NsPath:        "/var/run/netns/cni-xxxx",
		ArgsIfName:    args.IfName,
		IPTablesIface: mock_iptables.NewMockIPTablesIface(ctrl),
		Ipam:          mock_ipamwrapper.NewMockHostIpam(ctrl),
		Link:          mock_netlinkwrapper.NewMockNetLink(ctrl),
		Veth:          mock_veth.NewMockVeth(ctrl),
	}

	var actualIptablesRules, actualRouteAdd, actualRouteDel []string
	err := SetupAddExpectV4(ec, snatChainV4, &actualIptablesRules, &actualRouteAdd, &actualRouteDel)
	assert.Nil(t, err)

	err = add(args, &ec)
	assert.Nil(t, err)

	expectIptablesRules := []string{
		fmt.Sprintf("nat %s -d 224.0.0.0/4 -j ACCEPT -m comment --comment name: \"aws-cni\" id: \"%s\"", snatChainV4, containerIDV4),
		fmt.Sprintf("nat %s -j SNAT --to-source 192.168.1.123 -m comment --comment name: \"aws-cni\" id: \"%s\" --random-fully", snatChainV4, containerIDV4),
		fmt.Sprintf("nat POSTROUTING -s 169.254.172.10 -j %s -m comment --comment name: \"aws-cni\" id: \"%s\"", snatChainV4, containerIDV4)}
	assert.EqualValues(t, expectIptablesRules, actualIptablesRules)

	expectRouteDel := []string{"route del: {Ifindex: 2 Dst: 169.254.172.0/22 Src: <nil> Gw: <nil> Flags: [] Table: 0 Realm: 0}"}
	assert.EqualValues(t, expectRouteDel, actualRouteDel)

	expectRouteAdd := []string{
		"route add: {Ifindex: 2 Dst: 169.254.172.1/32 Src: 169.254.172.10 Gw: <nil> Flags: [] Table: 0 Realm: 0}",
		"route add: {Ifindex: 2 Dst: 169.254.172.0/22 Src: 169.254.172.10 Gw: 169.254.172.1 Flags: [] Table: 0 Realm: 0}",
		"route add: {Ifindex: 100 Dst: 169.254.172.10/32 Src: <nil> Gw: <nil> Flags: [] Table: 0 Realm: 0}"}
	assert.EqualValues(t, expectRouteAdd, actualRouteAdd)

	// the unit test write some output string not ends with '\n' and this cause go runner unable to interpret that a test was run.
	// Adding a newline, keeps a clean output
	fmt.Println()
}

func TestCmdDelV4(t *testing.T) {
	ctrl := gomock.NewController(t)

	args := &skel.CmdArgs{
		ContainerID: containerIDV4,
		IfName:      "eth0",
		StdinData: []byte(`{
				"cniVersion":"1.0.0",
				"mtu":"9001",
				"name":"aws-cni",
				"enabled":"true",
				"nodeIP": "192.168.1.123",
				"ipam": {"type":"host-local","ranges":[[{"subnet": "169.254.172.0/22"}]],"routes":[{"dst":"0.0.0.0"}],"dataDir":"/run/cni/v6pd/egress-v4-ipam"},
				"pluginLogFile":"egress-plugin.log",
				"pluginLogLevel":"DEBUG",
				"podSGEnforcingMode":"strict",
				"prevResult":
					{
					"cniVersion":"1.0.0",
					"interfaces":
						[
							{"name":"eni36e5b0ee702"},
							{"name":"eth0","sandbox":"/var/run/netns/cni-266298c1-b141-9c7f-f26b-97ff084f3fcc"},
							{"name":"dummy36e5b0ee702","mac":"0","sandbox":"0"}],
					"ips":
						[{"version":"4","interface":1,"address":"192.168.13.226/32"}],
					"dns":{}
					},
				"type":"aws-cni",
				"vethPrefix":"eni"
		}`),
	}

	ec := egressContext{
		Ns:            mock_nswrapper.NewMockNS(ctrl),
		NsPath:        "/var/run/netns/cni-xxxx",
		IPTablesIface: mock_iptables.NewMockIPTablesIface(ctrl),
		Ipam:          mock_ipamwrapper.NewMockHostIpam(ctrl),
		Link:          mock_netlinkwrapper.NewMockNetLink(ctrl),
	}

	ec.SnatChain = snatChainV4

	var actualIptablesDel []string
	err := SetupDelExpectV4(ec, &actualIptablesDel)
	assert.Nil(t, err)

	err = del(args, &ec)
	assert.Nil(t, err)

	expectIptablesDel := []string{
		fmt.Sprintf("nat POSTROUTING -s 169.254.172.10 -j %s -m comment --comment name: \"aws-cni\" id: \"containerId-123\"", snatChainV4),
		fmt.Sprintf("clear chain nat %s", snatChainV4),
		fmt.Sprintf("del chain nat %s", snatChainV4)}
	assert.EqualValues(t, expectIptablesDel, actualIptablesDel)
}

func TestCmdAddV6(t *testing.T) {
	ctrl := gomock.NewController(t)

	args := &skel.CmdArgs{
		ContainerID: containerIDV6,
		IfName:      "eth0",
		StdinData: []byte(`{
				"cniVersion":"1.0.0",
				"mtu":"9001",
				"name":"aws-cni",
				"enabled":"true",
				"nodeIP": "2600::",
				"ipam": {"type":"host-local","ranges":[[{"subnet": "fd00::ac:00/118"}]],"routes":[{"dst":"::/0"}],"dataDir":"/run/cni/v4pd/egress-v6-ipam"},
				"pluginLogFile":"egress-plugin.log",
				"pluginLogLevel":"DEBUG",
				"podSGEnforcingMode":"strict",
				"prevResult":
					{
					"cniVersion":"1.0.0",
					"interfaces":
						[
							{"name":"eni36e5b0ee702"},
							{"name":"eth0","sandbox":"/var/run/netns/cni-266298c1-b141-9c7f-f26b-97ff084f3fcc"},
							{"name":"dummy36e5b0ee702","mac":"0","sandbox":"0"}],
					"ips":
						[{"version":"4","interface":1,"address":"192.168.13.226/32"}],
					"dns":{}
					},
				"type":"aws-cni",
				"vethPrefix":"eni"
		}`),
	}

	ec := egressContext{
		Procsys:       mock_procsyswrapper.NewMockProcSys(ctrl),
		Ns:            mock_nswrapper.NewMockNS(ctrl),
		NsPath:        "/var/run/netns/cni-xxxx",
		ArgsIfName:    args.IfName,
		IPTablesIface: mock_iptables.NewMockIPTablesIface(ctrl),
		Ipam:          mock_ipamwrapper.NewMockHostIpam(ctrl),
		Link:          mock_netlinkwrapper.NewMockNetLink(ctrl),
		Veth:          mock_veth.NewMockVeth(ctrl),
	}

	var actualIptablesRules, actualRouteAdd, actualRouteReplace []string
	err := SetupAddExpectV6(ec, snatChainV6, &actualIptablesRules, &actualRouteAdd, &actualRouteReplace)
	assert.Nil(t, err)

	err = add(args, &ec)
	assert.Nil(t, err)

	expectIptablesRules := []string{
		fmt.Sprintf("nat %s -d ff00::/8 -j ACCEPT -m comment --comment name: \"aws-cni\" id: \"%s\"", snatChainV6, containerIDV6),
		fmt.Sprintf("nat %s -j SNAT --to-source 2600:: -m comment --comment name: \"aws-cni\" id: \"%s\" --random-fully", snatChainV6, containerIDV6),
		fmt.Sprintf("nat POSTROUTING -s fd00::ac:10 -j %s -m comment --comment name: \"aws-cni\" id: \"%s\"", snatChainV6, containerIDV6)}
	assert.EqualValues(t, expectIptablesRules, actualIptablesRules)

	expectRouteAdd := []string{"{Ifindex: 100 Dst: fd00::ac:10/128 Src: <nil> Gw: <nil> Flags: [] Table: 0 Realm: 0}"}
	assert.EqualValues(t, expectRouteAdd, actualRouteAdd)

	expectRouteReplace := []string{"{Ifindex: 2 Dst: ::/0 Src: <nil> Gw: fe80::10 Flags: [] Table: 0 Realm: 0}"}
	assert.EqualValues(t, expectRouteReplace, actualRouteReplace)

	// the unit test write some output string not ends with '\n' and this cause go runner unable to interpret that a test was run.
	// Adding a newline, keeps a clean output
	fmt.Println()
}

func TestCmdDelV6(t *testing.T) {
	ctrl := gomock.NewController(t)

	args := &skel.CmdArgs{
		ContainerID: containerIDV6,
		IfName:      "eth0",
		StdinData: []byte(`{
				"cniVersion":"1.0.0",
				"mtu":"9001",
				"name":"aws-cni",
				"enabled":"true",
				"nodeIP": "2600::",
				"ipam": {"type":"host-local","ranges":[[{"subnet": "fd00::ac:00/118"}]],"routes":[{"dst":"::/0"}],"dataDir":"/run/cni/v4pd/egress-v6-ipam"},
				"pluginLogFile":"egress-plugin.log",
				"pluginLogLevel":"DEBUG",
				"podSGEnforcingMode":"strict",
				"prevResult":
					{
					"cniVersion":"1.0.0",
					"interfaces":
						[
							{"name":"eni36e5b0ee702"},
							{"name":"eth0","sandbox":"/var/run/netns/cni-266298c1-b141-9c7f-f26b-97ff084f3fcc"},
							{"name":"dummy36e5b0ee702","mac":"0","sandbox":"0"}],
					"ips":
						[{"version":"4","interface":1,"address":"192.168.13.226/32"}],
					"dns":{}
					},
				"type":"aws-cni",
				"vethPrefix":"eni"
		}`),
	}
	ec := egressContext{
		Ns:            mock_nswrapper.NewMockNS(ctrl),
		NsPath:        "/var/run/netns/cni-xxxx",
		Ipam:          mock_ipamwrapper.NewMockHostIpam(ctrl),
		Link:          mock_netlinkwrapper.NewMockNetLink(ctrl),
		IPTablesIface: mock_iptables.NewMockIPTablesIface(ctrl),
	}

	var actualIptablesDel []string
	err := SetupDelExpectV6(ec, snatChainV6, &actualIptablesDel)
	assert.Nil(t, err)

	err = del(args, &ec)
	assert.Nil(t, err)

	expectIptablesDel := []string{
		fmt.Sprintf("nat POSTROUTING -s fd00::10 -j %s -m comment --comment name: \"aws-cni\" id: \"%s\"", snatChainV6, containerIDV6),
		fmt.Sprintf("clear chain nat %s", snatChainV6),
		fmt.Sprintf("del chain nat %s", snatChainV6)}
	assert.EqualValues(t, expectIptablesDel, actualIptablesDel)
}

func TestCleanupFailedAddReturnsFalseWhenSNATCleanupFails(t *testing.T) {
	ctrl := gomock.NewController(t)
	ipt := mock_iptables.NewMockIPTablesIface(ctrl)
	src := net.ParseIP("169.254.172.10")
	snatChain := "CNI-E4-test"
	snatComment := `name: "aws-cni" id: "container-a"`
	ec := egressContext{
		IPTablesIface: ipt,
		SnatChain:     snatChain,
		SnatComment:   snatComment,
		NetConf:       &NetConf{NetConf: types.NetConf{Name: "aws-cni"}},
		Log:           logger.New(&logger.Configuration{LogLevel: "ERROR"}),
	}

	ipt.EXPECT().List("raw", "PREROUTING").Return(nil, nil)
	ipt.EXPECT().List("nat", "POSTROUTING").Return(nil, nil)
	ipt.EXPECT().Delete("nat", "POSTROUTING",
		"-s", src.String(), "-j", snatChain, "-m", "comment", "--comment", snatComment,
	).Return(errors.New("iptables busy"))

	assert.False(t, ec.cleanupFailedAdd(src))
}

func TestCleanupFailedAddReturnsTrueWhenSNATCleanupSucceeds(t *testing.T) {
	ctrl := gomock.NewController(t)
	ipt := mock_iptables.NewMockIPTablesIface(ctrl)
	src := net.ParseIP("fd00::ac:10")
	snatChain := "CNI-E6-test"
	snatComment := `name: "aws-cni" id: "container-a"`
	ec := egressContext{
		IPTablesIface: ipt,
		SnatChain:     snatChain,
		SnatComment:   snatComment,
		NetConf:       &NetConf{NetConf: types.NetConf{Name: "aws-cni"}},
		Log:           logger.New(&logger.Configuration{LogLevel: "ERROR"}),
	}

	ipt.EXPECT().List("raw", "PREROUTING").Return(nil, nil)
	ipt.EXPECT().List("nat", "POSTROUTING").Return(nil, nil)
	ipt.EXPECT().Delete("nat", "POSTROUTING",
		"-s", src.String(), "-j", snatChain, "-m", "comment", "--comment", snatComment,
	).Return(nil)
	ipt.EXPECT().ClearChain("nat", snatChain).Return(nil)
	ipt.EXPECT().DeleteChain("nat", snatChain).Return(nil)

	assert.True(t, ec.cleanupFailedAdd(src))
}

func TestCmdDelContinuesWhenStaleSNATCleanupFails(t *testing.T) {
	ctrl := gomock.NewController(t)
	ipt := mock_iptables.NewMockIPTablesIface(ctrl)
	dataDir := t.TempDir()
	assert.NoError(t, os.MkdirAll(filepath.Join(dataDir, "aws-cni"), 0o755))
	ec := egressContext{
		IPTablesIface: ipt,
		SnatChain:     snatChainV4,
		SnatComment:   `name: "aws-cni" id: "containerId-123"`,
		NetConf: &NetConf{
			NetConf:     types.NetConf{Name: "aws-cni", IPAM: types.IPAM{Type: "host-local"}},
			IfName:      egressIPv4InterfaceName,
			IPAMDataDir: dataDir,
		},
		Log: logger.New(&logger.Configuration{LogLevel: "ERROR"}),
	}

	gomock.InOrder(
		ipt.EXPECT().List("nat", "POSTROUTING").Return(nil, errors.New("xtables lock timeout")),
		ipt.EXPECT().List("nat", "POSTROUTING").Return(nil, nil),
	)
	ipt.EXPECT().List("raw", "PREROUTING").Return(nil, nil)

	ec.cmdDelEgress(true)
}

func TestCleanupFailedAddReleasesWhenIPTablesUnavailable(t *testing.T) {
	ec := egressContext{SnatChain: "CNI-E4-test"}
	assert.True(t, ec.cleanupFailedAdd(net.ParseIP("169.254.172.10")))
}

func TestAddReleasesIPAMWhenIPTablesUnavailable(t *testing.T) {
	ctrl := gomock.NewController(t)
	ipam := mock_ipamwrapper.NewMockHostIpam(ctrl)
	ipam.EXPECT().ExecAdd("host-local", gomock.Any()).Return(&current.Result{
		CNIVersion: "1.0.0",
		IPs: []*current.IPConfig{{
			Address: net.IPNet{
				IP:   net.ParseIP("169.254.172.10"),
				Mask: net.CIDRMask(22, 32),
			},
		}},
	}, nil)
	ipam.EXPECT().ExecDel("host-local", gomock.Any()).Return(nil)

	ec := egressContext{
		Ipam: ipam,
		IptCreator: func(iptables.Protocol) (iptableswrapper.IPTablesIface, error) {
			return nil, errors.New("iptables unavailable")
		},
	}
	args := &skel.CmdArgs{
		ContainerID: containerIDV4,
		IfName:      "eth0",
		StdinData: []byte(`{
			"cniVersion":"1.0.0",
			"mtu":"9001",
			"name":"aws-cni",
			"enabled":"true",
			"nodeIP":"192.168.1.123",
			"ipam":{"type":"host-local"},
			"prevResult":{
				"cniVersion":"1.0.0",
				"interfaces":[{"name":"eth0","sandbox":"/var/run/netns/cni-test"}],
				"ips":[{"version":"6","interface":0,"address":"2600:1f16:828:c404:af46:9f44:d2ea:4569/128"}],
				"dns":{}
			}
		}`),
	}

	assert.ErrorContains(t, add(args, &ec), "iptables unavailable")
}

func TestCmdDelMissingNetnsReleasesIPAM(t *testing.T) {
	ctrl := gomock.NewController(t)
	ipam := mock_ipamwrapper.NewMockHostIpam(ctrl)
	ipam.EXPECT().ExecDel("host-local", gomock.Any()).Return(nil)

	missingNetns := filepath.Join(t.TempDir(), "missing-netns")
	ns := mock_nswrapper.NewMockNS(ctrl)
	ns.EXPECT().WithNetNSPath(missingNetns, gomock.Any()).Return(errors.New("netns not found"))

	ec := egressContext{
		Ns:            ns,
		NsPath:        missingNetns,
		Ipam:          ipam,
		IPTablesIface: mock_iptables.NewMockIPTablesIface(ctrl),
	}
	ec.IPTablesIface.(*mock_iptables.MockIPTablesIface).EXPECT().List("nat", "POSTROUTING").Return(nil, nil)
	ec.IPTablesIface.(*mock_iptables.MockIPTablesIface).EXPECT().List("raw", "PREROUTING").Return(nil, nil)
	args := &skel.CmdArgs{
		ContainerID: containerIDV4,
		IfName:      "eth0",
		StdinData: []byte(`{
			"cniVersion":"1.0.0",
			"name":"aws-cni",
			"enabled":"true",
			"nodeIP":"192.168.1.123",
			"ipam":{"type":"host-local"}
		}`),
	}

	assert.NoError(t, del(args, &ec))
}

func TestCmdDelMissingNetnsCleansStateFromSNATComment(t *testing.T) {
	ctrl := gomock.NewController(t)
	ipt := mock_iptables.NewMockIPTablesIface(ctrl)
	ipam := mock_ipamwrapper.NewMockHostIpam(ctrl)
	ipam.EXPECT().ExecDel("host-local", gomock.Any()).Return(nil)

	missingNetns := filepath.Join(t.TempDir(), "missing-netns")
	ns := mock_nswrapper.NewMockNS(ctrl)
	ns.EXPECT().WithNetNSPath(missingNetns, gomock.Any()).Return(errors.New("netns not found"))

	src := net.ParseIP("169.254.172.10")
	snatComment := `name: "aws-cni" id: "containerId-123"`
	staleRule := `-A POSTROUTING -s 169.254.172.10/32 -j ` + snatChainV4 +
		` -m comment --comment "name: \"aws-cni\" id: \"containerId-123\""`

	ipt.EXPECT().List("nat", "POSTROUTING").Return([]string{staleRule}, nil).Times(2)
	ipt.EXPECT().List("raw", "PREROUTING").Return(nil, nil)
	ipt.EXPECT().Delete("nat", "POSTROUTING",
		"-s", "169.254.172.10/32", "-j", snatChainV4,
		"-m", "comment", "--comment", snatComment,
	).Return(nil)
	ipt.EXPECT().Delete("nat", "POSTROUTING",
		"-s", src.String(), "-j", snatChainV4, "-m", "comment", "--comment", snatComment,
	).Return(nil)
	ipt.EXPECT().ClearChain("nat", snatChainV4).Return(nil)
	ipt.EXPECT().DeleteChain("nat", snatChainV4).Return(nil)

	ec := egressContext{
		Ns:            ns,
		NsPath:        missingNetns,
		Ipam:          ipam,
		IPTablesIface: ipt,
	}
	args := &skel.CmdArgs{
		ContainerID: containerIDV4,
		IfName:      "eth0",
		StdinData: []byte(`{
			"cniVersion":"1.0.0",
			"name":"aws-cni",
			"enabled":"true",
			"nodeIP":"192.168.1.123",
			"ipam":{"type":"host-local"}
		}`),
	}

	assert.NoError(t, del(args, &ec))
}

func TestCmdDelStaleNetnsFileReleasesIPAM(t *testing.T) {
	ctrl := gomock.NewController(t)
	ipam := mock_ipamwrapper.NewMockHostIpam(ctrl)
	ipam.EXPECT().ExecDel("host-local", gomock.Any()).Return(nil).Times(1)

	staleNetns := filepath.Join(t.TempDir(), "cni-stale")
	assert.NoError(t, os.WriteFile(staleNetns, nil, 0o600))
	_, nsErr := cnins.GetNS(staleNetns)
	assert.Error(t, nsErr)
	ns := mock_nswrapper.NewMockNS(ctrl)
	ns.EXPECT().WithNetNSPath(staleNetns, gomock.Any()).Return(nsErr)

	ipt := mock_iptables.NewMockIPTablesIface(ctrl)
	ipt.EXPECT().List("nat", "POSTROUTING").Return(nil, nil).AnyTimes()
	ipt.EXPECT().List("raw", "PREROUTING").Return(nil, nil)

	ec := egressContext{
		Ns:            ns,
		NsPath:        staleNetns,
		Ipam:          ipam,
		IPTablesIface: ipt,
	}
	args := &skel.CmdArgs{
		ContainerID: containerIDV4,
		IfName:      "eth0",
		StdinData: []byte(`{
			"cniVersion":"1.0.0",
			"name":"aws-cni",
			"enabled":"true",
			"nodeIP":"192.168.1.123",
			"ipam":{"type":"host-local"}
		}`),
	}

	assert.NoError(t, del(args, &ec))
}

func TestCmdDelAddrListErrorReleasesIPAM(t *testing.T) {
	ctrl := gomock.NewController(t)
	ipam := mock_ipamwrapper.NewMockHostIpam(ctrl)
	ipam.EXPECT().ExecDel("host-local", gomock.Any()).Return(nil).Times(1)

	netnsPath := filepath.Join(t.TempDir(), "cni-live")
	assert.NoError(t, os.WriteFile(netnsPath, nil, 0o600))
	ns := mock_nswrapper.NewMockNS(ctrl)
	ns.EXPECT().WithNetNSPath(netnsPath, gomock.Any()).DoAndReturn(
		func(_ string, f func(cnins.NetNS) error) error {
			return f(nil)
		})

	link := mock_netlinkwrapper.NewMockNetLink(ctrl)
	link.EXPECT().LinkByName(egressIPv4InterfaceName).Return(
		&netlink.Veth{LinkAttrs: netlink.LinkAttrs{Name: egressIPv4InterfaceName, Index: 2}}, nil)
	link.EXPECT().AddrList(gomock.Any(), netlink.FAMILY_V4).Return(nil, errors.New("netlink receive: interrupted system call"))

	ipt := mock_iptables.NewMockIPTablesIface(ctrl)
	ipt.EXPECT().List("nat", "POSTROUTING").Return(nil, nil).AnyTimes()
	ipt.EXPECT().List("raw", "PREROUTING").Return(nil, nil)

	ec := egressContext{
		Ns:            ns,
		NsPath:        netnsPath,
		Ipam:          ipam,
		Link:          link,
		IPTablesIface: ipt,
	}
	args := &skel.CmdArgs{
		ContainerID: containerIDV4,
		IfName:      "eth0",
		StdinData: []byte(`{
			"cniVersion":"1.0.0",
			"name":"aws-cni",
			"enabled":"true",
			"nodeIP":"192.168.1.123",
			"ipam":{"type":"host-local"}
		}`),
	}

	assert.NoError(t, del(args, &ec))
}

func delArgsV4() *skel.CmdArgs {
	return &skel.CmdArgs{
		ContainerID: containerIDV4,
		IfName:      "eth0",
		StdinData: []byte(`{
			"cniVersion":"1.0.0",
			"name":"aws-cni",
			"enabled":"true",
			"nodeIP":"192.168.1.123",
			"ipam":{"type":"host-local"}
		}`),
	}
}

func TestCmdDelReleasesIPAMWhenCleanupFails(t *testing.T) {
	staleRule := `-A POSTROUTING -s 169.254.172.10/32 -j ` + snatChainV4 +
		` -m comment --comment "name: \"aws-cni\" id: \"containerId-123\""`
	snatComment := `name: "aws-cni" id: "containerId-123"`

	tests := []struct {
		name      string
		setupIPT  func(ipt *mock_iptables.MockIPTablesIface)
		noIPTable bool
	}{
		{
			name: "snat.Del fails",
			setupIPT: func(ipt *mock_iptables.MockIPTablesIface) {
				ipt.EXPECT().List("nat", "POSTROUTING").Return([]string{staleRule}, nil).Times(2)
				ipt.EXPECT().List("raw", "PREROUTING").Return(nil, nil)
				ipt.EXPECT().Delete("nat", "POSTROUTING",
					"-s", "169.254.172.10/32", "-j", snatChainV4,
					"-m", "comment", "--comment", snatComment,
				).Return(nil)
				ipt.EXPECT().Delete("nat", "POSTROUTING",
					"-s", "169.254.172.10", "-j", snatChainV4, "-m", "comment", "--comment", snatComment,
				).Return(nil)
				ipt.EXPECT().ClearChain("nat", snatChainV4).Return(errors.New("xtables lock timeout"))
			},
		},
		{
			name: "nat List fails in comment lookup",
			setupIPT: func(ipt *mock_iptables.MockIPTablesIface) {
				ipt.EXPECT().List("nat", "POSTROUTING").Return(nil, errors.New("xtables lock timeout"))
				ipt.EXPECT().List("raw", "PREROUTING").Return(nil, nil)
			},
		},
		{
			name:      "iptables cannot be created",
			noIPTable: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			ipam := mock_ipamwrapper.NewMockHostIpam(ctrl)
			ipam.EXPECT().ExecDel("host-local", gomock.Any()).Return(nil).Times(1)

			missingNetns := filepath.Join(t.TempDir(), "missing-netns")
			ns := mock_nswrapper.NewMockNS(ctrl)
			ns.EXPECT().WithNetNSPath(missingNetns, gomock.Any()).Return(errors.New("netns not found")).AnyTimes()

			ec := egressContext{Ns: ns, NsPath: missingNetns, Ipam: ipam}
			if tc.noIPTable {
				ec.IptCreator = func(iptables.Protocol) (iptableswrapper.IPTablesIface, error) {
					return nil, errors.New("iptables unavailable")
				}
			} else {
				ipt := mock_iptables.NewMockIPTablesIface(ctrl)
				tc.setupIPT(ipt)
				ec.IPTablesIface = ipt
			}

			assert.NoError(t, del(delArgsV4(), &ec))
		})
	}
}
