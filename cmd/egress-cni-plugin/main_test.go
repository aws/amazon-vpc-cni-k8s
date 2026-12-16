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
	"os"
	"strings"
	"testing"

	"github.com/containernetworking/cni/pkg/skel"
	_ns "github.com/containernetworking/plugins/pkg/ns"
	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"

	mock_ipamwrapper "github.com/aws/amazon-vpc-cni-k8s/pkg/hostipamwrapper/mocks"
	mock_iptables "github.com/aws/amazon-vpc-cni-k8s/pkg/iptableswrapper/mocks"
	mock_netlinkwrapper "github.com/aws/amazon-vpc-cni-k8s/pkg/netlinkwrapper/mocks"
	mock_nswrapper "github.com/aws/amazon-vpc-cni-k8s/pkg/nswrapper/mocks"
	mock_procsyswrapper "github.com/aws/amazon-vpc-cni-k8s/pkg/procsyswrapper/mocks"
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
		fmt.Sprintf("nat POSTROUTING -s fd00::10 -j %s -m comment --comment name: \"aws-cni\" id: \"%s\"", snatChainV6, containerIDV6)}
	assert.EqualValues(t, expectIptablesRules, actualIptablesRules)

	expectRouteAdd := []string{"{Ifindex: 100 Dst: fd00::10/128 Src: <nil> Gw: <nil> Flags: [] Table: 0 Realm: 0}"}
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

const prevResult = `{"cniVersion":"1.0.0","interfaces":[{"name":"eth0"}],"ips":[],"dns":{}}`

// egressStdin returns the plugin config for a pod with the given node IP, runtimeConfig and prevResult
func egressStdin(nodeIP, runtimeConfig, prevResult string) []byte {
	return []byte(fmt.Sprintf(`{
		"cniVersion":"1.0.0",
		"mtu":"9001",
		"name":"aws-cni",
		"enabled":"true",
		"nodeIP":"%s",
		"ipam":{"type":"host-local"},
		"pluginLogFile":"egress-plugin.log",
		"pluginLogLevel":"DEBUG",
		"runtimeConfig":%s,
		"prevResult":%s,
		"type":"egress-cni"
	}`, nodeIP, runtimeConfig, prevResult))
}

func TestCmdAddV4EgressPodAnnotation(t *testing.T) {
	const nodeIPv4, nodeIPv6 = "192.168.1.123", "2600::"
	annotation := func(value string) string {
		return fmt.Sprintf(`{"io.kubernetes.cri.pod-annotations":{"k8s.amazonaws.com/enableV4Egress":"%s"}}`, value)
	}

	tests := []struct {
		name          string
		nodeIP        string
		runtimeConfig string
		wantEgress    bool
	}{
		{"false skips IPv4 egress", nodeIPv4, annotation("false"), false},
		{"False skips IPv4 egress", nodeIPv4, annotation("False"), false},
		{"true keeps IPv4 egress", nodeIPv4, annotation("true"), true},
		{"invalid value keeps IPv4 egress", nodeIPv4, annotation("disabled"), true},
		{"empty value keeps IPv4 egress", nodeIPv4, annotation(""), true},
		{"other annotations keep IPv4 egress", nodeIPv4, `{"io.kubernetes.cri.pod-annotations":{"foo":"false"}}`, true},
		{"null annotations keep IPv4 egress", nodeIPv4, `{"io.kubernetes.cri.pod-annotations":null}`, true},
		{"no runtimeConfig keeps IPv4 egress", nodeIPv4, `null`, true},
		{"false does not affect IPv6 egress", nodeIPv6, annotation("false"), true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			ipam := mock_ipamwrapper.NewMockHostIpam(ctrl)
			ec := egressContext{Ipam: ipam}
			// IPAM is the first step of setting up egress; failing it ends ADD there.
			errIPAM := errors.New("ipam called")
			if tt.wantEgress {
				ipam.EXPECT().ExecAdd("host-local", gomock.Any()).Return(nil, errIPAM)
				ipam.EXPECT().ExecDel("host-local", gomock.Any()).Return(nil)
			}

			err := add(&skel.CmdArgs{ContainerID: containerIDV4, IfName: "eth0", StdinData: egressStdin(tt.nodeIP, tt.runtimeConfig, prevResult)}, &ec)
			fmt.Println()

			if tt.wantEgress {
				assert.ErrorContains(t, err, errIPAM.Error())
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

// DEL does not look at the annotation: it succeeds for a pod that was created without IPv4 egress.
func TestCmdDelV4EgressPodAnnotation(t *testing.T) {
	ctrl := gomock.NewController(t)
	ns := mock_nswrapper.NewMockNS(ctrl)
	ipam := mock_ipamwrapper.NewMockHostIpam(ctrl)
	link := mock_netlinkwrapper.NewMockNetLink(ctrl)
	ec := egressContext{Ipam: ipam, Ns: ns, NsPath: "/var/run/netns/cni-xxxx", Link: link, IPTablesIface: mock_iptables.NewMockIPTablesIface(ctrl)}
	ipam.EXPECT().ExecDel("host-local", gomock.Any()).Return(nil)
	ns.EXPECT().WithNetNSPath(ec.NsPath, gomock.Any()).DoAndReturn(
		func(_ string, f func(_ns.NetNS) error) error { return f(nil) })
	link.EXPECT().LinkByName(egressIPv4InterfaceName).Return(nil, errors.New("Link not found"))

	assert.NoError(t, del(&skel.CmdArgs{ContainerID: containerIDV4, IfName: "eth0", StdinData: egressStdin("192.168.1.123",
		`{"io.kubernetes.cri.pod-annotations":{"k8s.amazonaws.com/enableV4Egress":"false"}}`, prevResult)}, &ec))
}

// The config is logged on every ADD and DEL, but pod annotations can hold data that does not belong in the log.
func TestPodAnnotationsAreNotLogged(t *testing.T) {
	tests := []struct {
		name    string
		enabled string
		value   string
		wantLog string
	}{
		{"opted out", "true", "false", "pod opted out of IPv4 egress"},
		{"invalid value", "true", "invalid-value", "ignoring pod annotation k8s.amazonaws.com/enableV4Egress"},
		{"egress disabled", "false", "invalid-value", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			ipam := mock_ipamwrapper.NewMockHostIpam(ctrl)
			// Reached by ADD with an invalid value, and by DEL unless egress is disabled
			ipam.EXPECT().ExecAdd("host-local", gomock.Any()).Return(nil, errors.New("ipam called")).AnyTimes()
			ipam.EXPECT().ExecDel("host-local", gomock.Any()).Return(nil).AnyTimes()
			ec := egressContext{Ipam: ipam, IPTablesIface: mock_iptables.NewMockIPTablesIface(ctrl)}

			logFile := t.TempDir() + "/egress.log"
			stdin := string(egressStdin("192.168.1.123", fmt.Sprintf(
				`{"io.kubernetes.cri.pod-annotations":{"k8s.amazonaws.com/enableV4Egress":"%s","other-key":"other-value"}}`, tt.value),
				prevResult))
			stdin = strings.Replace(stdin, "egress-plugin.log", logFile, 1)
			stdin = strings.Replace(stdin, `"enabled":"true"`, `"enabled":"`+tt.enabled+`"`, 1)
			args := &skel.CmdArgs{ContainerID: containerIDV4, IfName: "eth0", StdinData: []byte(stdin)}

			for _, cmd := range []struct {
				wantLog []string
				run     func(*skel.CmdArgs, *egressContext) error
			}{{[]string{"Received an Add request", tt.wantLog}, add}, {[]string{"Received a Del request"}, del}} {
				assert.NoError(t, os.RemoveAll(logFile))
				_ = cmd.run(args, &ec)
				fmt.Println()

				raw, err := os.ReadFile(logFile)
				assert.NoError(t, err)
				log := string(raw)
				for _, want := range cmd.wantLog {
					assert.Contains(t, log, want)
				}
				assert.NotContains(t, log, "other-key")
				assert.NotContains(t, log, "other-value")
				assert.NotContains(t, log, "invalid-value")
			}
		})
	}
}
