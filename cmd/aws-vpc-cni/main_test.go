package main

import (
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	awsConflist = "../../misc/10-aws.conflist"
	devNull     = "/dev/null"
	nodeIP      = "10.0.0.0"
)

var getPrimaryIPMock = func(ipv4 bool) (string, error) {
	if ipv4 {
		return "10.0.0.0", nil
	}
	return "2600::", nil
}

// Validate that generateJSON runs against default conflist without error
func TestGenerateJSON(t *testing.T) {
	err := generateJSON(awsConflist, devNull, getPrimaryIPMock)
	assert.NoError(t, err)
}

// Validate that generateJSON runs without error when bandwidth plugin is added to the default conflist
func TestGenerateJSONPlusBandwidth(t *testing.T) {
	_ = os.Setenv(envEnBandwidthPlugin, "true")
	err := generateJSON(awsConflist, devNull, getPrimaryIPMock)
	assert.NoError(t, err)
}

// Validate that generateJSON runs without error when tuning plugin is added to the default conflist
func TestGenerateJSONPlusTuning(t *testing.T) {
	_ = os.Setenv(envDisablePodV6, "true")
	err := generateJSON(awsConflist, devNull, getPrimaryIPMock)
	assert.NoError(t, err)
}

// Validate that generateJSON runs without error when the bandwidth and tuning plugins are added to the default conflist
func TestGenerateJSONPlusBandwidthAndTuning(t *testing.T) {
	_ = os.Setenv(envEnBandwidthPlugin, "true")
	_ = os.Setenv(envDisablePodV6, "true")
	err := generateJSON(awsConflist, devNull, getPrimaryIPMock)
	assert.NoError(t, err)
}

// Validate setting environment POD_MTU/AWS_VPC_ENI_MTU, takes effect for egress-cni plugin
func TestEgressCNIPluginIPv4EgressTakesMTUEnvVar(t *testing.T) {
	_ = os.Setenv(envEnIPv4Egress, "true")
	_ = os.Setenv(envPodMTU, "5000")

	// Use a temporary file for the parsed output.
	tmpfile, err := os.CreateTemp("", "temp-aws-vpc-cni.conflist")
	assert.NoError(t, err)
	defer os.Remove(tmpfile.Name())

	err = generateJSON(awsConflist, tmpfile.Name(), getPrimaryIPMock)
	assert.NoError(t, err)

	// Read the json file and verify the MTU value for the egress-cni plugin
	var jsonData map[string]interface{}
	jsonFile, err := os.ReadFile(tmpfile.Name())
	assert.NoError(t, err)

	err = json.Unmarshal(jsonFile, &jsonData)
	assert.NoError(t, err)

	plugins, _ := jsonData["plugins"].([]interface{})
	assert.Equal(t, "egress-cni", plugins[1].(map[string]interface{})["type"])
	assert.Equal(t, "5000", plugins[1].(map[string]interface{})["mtu"])
}

func TestEgressCNIPluginIPv6EgressTakesMTUEnvVar(t *testing.T) {
	_ = os.Setenv(envEnIPv6Egress, "true")
	_ = os.Setenv(envPodMTU, "8000")

	// Use a temporary file for the parsed output.
	tmpfile, err := os.CreateTemp("", "temp-aws-vpc-cni.conflist")
	assert.NoError(t, err)
	defer os.Remove(tmpfile.Name())

	err = generateJSON(awsConflist, tmpfile.Name(), getPrimaryIPMock)
	assert.NoError(t, err)

	// Read the json file and verify the MTU value for the egress-cni plugin
	var jsonData map[string]interface{}
	jsonFile, err := os.ReadFile(tmpfile.Name())
	assert.NoError(t, err)

	err = json.Unmarshal(jsonFile, &jsonData)
	assert.NoError(t, err)

	plugins, _ := jsonData["plugins"].([]interface{})
	assert.Equal(t, "egress-cni", plugins[1].(map[string]interface{})["type"])
	assert.Equal(t, "8000", plugins[1].(map[string]interface{})["mtu"])
}

func TestGenerateJSONNetworkPolicyMode(t *testing.T) {
	for _, tc := range []struct {
		name      string
		mode      string
		unset     bool
		bandwidth string
	}{
		{name: "unset", unset: true, bandwidth: "false"},
		{name: "standard", mode: "standard", bandwidth: "false"},
		{name: "standard with chained plugin", mode: "standard", bandwidth: "true"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(envEnBandwidthPlugin, tc.bandwidth)
			t.Setenv(envDisablePodV6, "false")
			t.Setenv(envNetworkPolicyMode, tc.mode)
			if tc.unset {
				_ = os.Unsetenv(envNetworkPolicyMode)
			}
			out := t.TempDir() + "/10-aws.conflist"
			assert.NoError(t, generateJSON(awsConflist, out, getPrimaryIPMock))

			var jsonData map[string]interface{}
			jsonFile, err := os.ReadFile(out)
			assert.NoError(t, err)
			assert.NoError(t, json.Unmarshal(jsonFile, &jsonData))
			plugins, _ := jsonData["plugins"].([]interface{})
			got, _ := plugins[0].(map[string]interface{})["networkPolicyMode"].(string)
			assert.Equal(t, tc.mode, got)
		})
	}
}

func TestMTUValidation(t *testing.T) {
	// By default, ENI MTU and pod MTU should be valid
	assert.True(t, validateMTU(envEniMTU))
	assert.True(t, validateMTU(envPodMTU))

	// Non-integer values should fail
	_ = os.Setenv(envEniMTU, "true")
	_ = os.Setenv(envPodMTU, "abc")
	assert.False(t, validateMTU(envEniMTU))
	assert.False(t, validateMTU(envPodMTU))

	// Integer values within IPv4 range should succeed
	_ = os.Setenv(envEniMTU, "5000")
	_ = os.Setenv(envPodMTU, "3000")
	assert.True(t, validateMTU(envEniMTU))
	assert.True(t, validateMTU(envPodMTU))

	// Integer values outside IPv4 range should fail
	_ = os.Setenv(envEniMTU, "10000")
	_ = os.Setenv(envPodMTU, "500")
	assert.False(t, validateMTU(envEniMTU))
	assert.False(t, validateMTU(envPodMTU))

	// Integer values within IPv6 range should succeed
	_ = os.Setenv(envEnIPv6, "true")
	_ = os.Setenv(envEniMTU, "5000")
	_ = os.Setenv(envPodMTU, "3000")
	assert.True(t, validateMTU(envEniMTU))
	assert.True(t, validateMTU(envPodMTU))

	// Integer values outside IPv6 range should fail
	_ = os.Setenv(envEniMTU, "10000")
	_ = os.Setenv(envPodMTU, "1200")
	assert.False(t, validateMTU(envEniMTU))
	assert.False(t, validateMTU(envPodMTU))
}

// Env values with quotes or backslashes must be written as one JSON string.
func TestGenerateJSONEscapesEnvValues(t *testing.T) {
	value := `/var/log/a\"b\\c.log`
	for _, tc := range []struct {
		name, ipv6, env, field string
		plugin                 int
	}{
		{"plugin log level", "false", envPluginLogLevel, "pluginLogLevel", 1},
		{"plugin log file", "false", envPluginLogFile, "pluginLogFile", 0},
		{"egress v6 log file", "false", envEgressV6PluginLogFile, "pluginLogFile", 1},
		{"egress v4 log file", "true", envEgressV4PluginLogFile, "pluginLogFile", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(envEnBandwidthPlugin, "false")
			t.Setenv(envDisablePodV6, "false")
			t.Setenv(envEnIPv6, tc.ipv6)
			t.Setenv(tc.env, value)
			out := t.TempDir() + "/10-aws.conflist"
			require.NoError(t, generateJSON(awsConflist, out, getPrimaryIPMock))

			raw, err := os.ReadFile(out)
			require.NoError(t, err)
			var conf struct {
				Plugins []map[string]interface{} `json:"plugins"`
			}
			require.NoError(t, json.Unmarshal(raw, &conf))
			require.Len(t, conf.Plugins, 3)
			assert.Equal(t, value, conf.Plugins[tc.plugin][tc.field])
		})
	}
}

func setFakeProbe(t *testing.T, exitCode string) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(dir+"/grpc-health-probe", []byte("#!/bin/sh\nexit "+exitCode+"\n"), 0o755))
	wd, err := os.Getwd()
	require.NoError(t, err)
	require.NoError(t, os.Chdir(dir))
	t.Cleanup(func() { _ = os.Chdir(wd) })
}

func runWaitForIPAM(exited <-chan struct{}) <-chan bool {
	res := make(chan bool, 1)
	go func() { res <- waitForIPAM(exited) }()
	return res
}

func TestWaitForIPAM(t *testing.T) {
	t.Run("probe succeeds immediately", func(t *testing.T) {
		setFakeProbe(t, "0")
		select {
		case ok := <-runWaitForIPAM(make(chan struct{})):
			assert.True(t, ok)
		case <-time.After(5 * time.Second):
			t.Fatal("waitForIPAM did not return")
		}
	})
	t.Run("child exits before ready", func(t *testing.T) {
		setFakeProbe(t, "1")
		exited := make(chan struct{})
		res := runWaitForIPAM(exited)
		time.Sleep(200 * time.Millisecond)
		close(exited)
		select {
		case ok := <-res:
			assert.False(t, ok)
		case <-time.After(5 * time.Second):
			t.Fatal("waitForIPAM kept probing after the child exited")
		}
	})
	t.Run("child already exited", func(t *testing.T) {
		setFakeProbe(t, "1")
		exited := make(chan struct{})
		close(exited)
		select {
		case ok := <-runWaitForIPAM(exited):
			assert.False(t, ok)
		case <-time.After(5 * time.Second):
			t.Fatal("waitForIPAM did not return")
		}
	})
	t.Run("child exits after ready", func(t *testing.T) {
		setFakeProbe(t, "0")
		exited := make(chan struct{})
		ok := <-runWaitForIPAM(exited)
		close(exited)
		assert.True(t, ok)
	})
}
