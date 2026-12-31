package main

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/containernetworking/cni/libcni"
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

// Validate that chaining a plugin only appends to the conflist, and does not change the plugins that are already in it
func TestGenerateJSONChainedPluginKeepsConflist(t *testing.T) {
	customConflist := t.TempDir() + "/custom.conflist"
	require.NoError(t, os.WriteFile(customConflist, []byte(`{
  "cniVersion": "0.4.0",
  "cniVersions": ["0.3.1", "0.4.0"],
  "name": "aws-cni",
  "disableCheck": true,
  "plugins": [
    {"name": "aws-cni", "type": "aws-cni", "vethPrefix": "__VETHPREFIX__", "mtu": "__MTU__"},
    {"type": "portmap", "capabilities": {"portMappings": true}, "snat": false, "conditionsV4": ["!", "-d", "192.0.2.0/24"]},
    {"type": "tuning", "mtu": 1500, "allmulti": true},
    {"type": "custom", "id": 9007199254740993}
  ]
}`), 0644))

	generate := func(t *testing.T, conflist, bandwidth, disablePodV6 string) map[string]interface{} {
		t.Setenv(envEnBandwidthPlugin, bandwidth)
		t.Setenv(envDisablePodV6, disablePodV6)
		out := t.TempDir() + "/10-aws.conflist"
		require.NoError(t, generateJSON(conflist, out, getPrimaryIPMock))
		file, err := os.Open(out)
		require.NoError(t, err)
		defer file.Close()
		decoder := json.NewDecoder(file)
		decoder.UseNumber()
		var conf map[string]interface{}
		require.NoError(t, decoder.Decode(&conf))
		return conf
	}

	for _, tc := range []struct {
		name, conflist, bandwidth, disablePodV6 string
		chained                                 []string
	}{
		{"default conflist with bandwidth", awsConflist, "true", "false", []string{"bandwidth"}},
		{"default conflist with tuning", awsConflist, "false", "true", []string{"tuning"}},
		{"custom conflist with bandwidth", customConflist, "true", "false", []string{"bandwidth"}},
		{"custom conflist with tuning", customConflist, "false", "true", []string{"tuning"}},
		{"custom conflist with both", customConflist, "true", "true", []string{"bandwidth", "tuning"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			want := generate(t, tc.conflist, "false", "false")
			got := generate(t, tc.conflist, tc.bandwidth, tc.disablePodV6)

			plugins := got["plugins"].([]interface{})
			kept := len(want["plugins"].([]interface{}))
			var chained []string
			for _, plugin := range plugins[kept:] {
				chained = append(chained, plugin.(map[string]interface{})["type"].(string))
			}
			assert.Equal(t, tc.chained, chained)
			got["plugins"] = plugins[:kept]
			assert.Equal(t, want, got)
		})
	}
}

// Validate that the top-level fields of NetConfList are read in any case, and that all other keys are not changed
func TestGenerateJSONChainedPluginTopLevelKeyCase(t *testing.T) {
	t.Setenv(envEnBandwidthPlugin, "true")
	t.Setenv(envDisablePodV6, "false")
	conflist := t.TempDir() + "/custom.conflist"
	require.NoError(t, os.WriteFile(conflist, []byte(`{
  "CNIVersion": "0.4.0",
  "Name": "aws-cni",
  "disablecheck": true,
  "vendorData": "a",
  "VendorData": "b",
  "PLuGiNs": [{"type": "aws-cni", "vendorData": "c", "VendorData": "d", "Plugins": "e"}]
}`), 0644))

	out := t.TempDir() + "/10-aws.conflist"
	require.NoError(t, generateJSON(conflist, out, getPrimaryIPMock))
	got, err := os.ReadFile(out)
	require.NoError(t, err)
	assert.JSONEq(t, `{
  "cniVersion": "0.4.0",
  "name": "aws-cni",
  "disableCheck": true,
  "vendorData": "a",
  "VendorData": "b",
  "plugins": [
    {"type": "aws-cni", "vendorData": "c", "VendorData": "d", "Plugins": "e"},
    {"type": "bandwidth", "capabilities": {"bandwidth": true}}
  ]
}`, string(got))
}

// Validate that a plugin is chained to a conflist without a plugins list, because libcni also loads the plugins from the directory with the name of the network
func TestGenerateJSONChainedPluginWithPluginDirectory(t *testing.T) {
	t.Setenv(envEnBandwidthPlugin, "true")
	t.Setenv(envDisablePodV6, "false")
	for name, content := range map[string]string{
		"no plugins":   `{"cniVersion": "0.4.0", "name": "aws-cni"}`,
		"null plugins": `{"cniVersion": "0.4.0", "name": "aws-cni", "plugins": null}`,
	} {
		t.Run(name, func(t *testing.T) {
			conflist := t.TempDir() + "/custom.conflist"
			require.NoError(t, os.WriteFile(conflist, []byte(content), 0644))
			confDir := t.TempDir()
			require.NoError(t, os.Mkdir(confDir+"/aws-cni", 0755))
			require.NoError(t, os.WriteFile(confDir+"/aws-cni/10-aws-cni.conf", []byte(`{"type": "aws-cni"}`), 0644))

			require.NoError(t, generateJSON(conflist, confDir+"/10-aws.conflist", getPrimaryIPMock))
			list, err := libcni.NetworkConfFromFile(confDir + "/10-aws.conflist")
			require.NoError(t, err)
			var types []string
			for _, plugin := range list.Plugins {
				types = append(types, plugin.Network.Type)
			}
			assert.Equal(t, []string{"bandwidth", "aws-cni"}, types)
		})
	}
}

// Validate that a conflist that libcni cannot load, or that has data after the JSON object, is an error before the output file is replaced
func TestGenerateJSONChainedPluginInvalidConflist(t *testing.T) {
	t.Setenv(envEnBandwidthPlugin, "true")
	t.Setenv(envDisablePodV6, "false")
	for name, content := range map[string]string{
		"plugins object":    `{"name": "aws-cni", "plugins": {}}`,
		"plugin number":     `{"name": "aws-cni", "plugins": [{"type": "aws-cni"}, 42]}`,
		"string capability": `{"name": "aws-cni", "plugins": [{"type": "portmap", "capabilities": {"portMappings": "true"}}]}`,
		"null":              `null`,
		"data after JSON":   `{"name": "aws-cni", "plugins": []} {}`,
	} {
		t.Run(name, func(t *testing.T) {
			conflist := t.TempDir() + "/custom.conflist"
			require.NoError(t, os.WriteFile(conflist, []byte(content), 0644))
			out := t.TempDir() + "/10-aws.conflist"
			require.NoError(t, os.WriteFile(out, []byte("previous"), 0644))
			assert.Error(t, generateJSON(conflist, out, getPrimaryIPMock))
			got, err := os.ReadFile(out)
			require.NoError(t, err)
			assert.Equal(t, "previous", string(got))
		})
	}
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
