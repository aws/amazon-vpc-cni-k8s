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

package hostipamwrapper

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/containernetworking/plugins/plugins/ipam/host-local/backend/disk"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func storeNetconf(dataDir string) []byte {
	return []byte(fmt.Sprintf(`{
		"cniVersion": "1.0.0",
		"name": "aws-cni",
		"type": "egress-cni",
		"ipam": {"type": "host-local", "ranges": [[{"subnet": "169.254.172.0/22"}]], "dataDir": %q}
	}`, dataDir))
}

func TestAllocatedIPsReadsHostLocalStore(t *testing.T) {
	dataDir := t.TempDir()
	netconf := storeNetconf(dataDir)

	// Reserve the way host-local's ADD does, so the test breaks if the network name or dataDir mapping drifts
	store, err := disk.New("aws-cni", dataDir)
	require.NoError(t, err)
	podIP := net.ParseIP("169.254.172.10")
	reserved, err := store.Reserve("pod-a", "eth0", podIP, "0")
	require.NoError(t, err)
	require.True(t, reserved)
	_, err = store.Reserve("pod-b", "eth0", net.ParseIP("169.254.172.11"), "0")
	require.NoError(t, err)
	require.NoError(t, store.Close())

	ipam := NewIpam()
	ips, err := ipam.AllocatedIPs(netconf, "pod-a", "eth0")
	require.NoError(t, err)
	assert.Len(t, ips, 1)
	assert.True(t, podIP.Equal(ips[0]), "got %v", ips)

	ips, err = ipam.AllocatedIPs(netconf, "pod-gone", "eth0")
	require.NoError(t, err)
	assert.Empty(t, ips, "a container host-local holds nothing for must yield no IPs")

	// an entry that cannot be read may be this container's IP, so the lookup must fail rather than miss it
	require.NoError(t, os.Mkdir(filepath.Join(dataDir, "aws-cni", "169.254.172.12"), 0o700))
	_, err = ipam.AllocatedIPs(netconf, "pod-a", "eth0")
	assert.Error(t, err)

	ips, err = ipam.AllocatedIPs([]byte(strings.Replace(string(netconf), "aws-cni", "never-used", 1)), "pod-a", "eth0")
	require.NoError(t, err)
	assert.Empty(t, ips, "a store host-local never created holds nothing")
}

func TestAllocatedIPsHoldsHostLocalLock(t *testing.T) {
	dataDir := t.TempDir()
	store, err := disk.New("aws-cni", dataDir) // a separate open file, so its flock contends like host-local's
	require.NoError(t, err)
	defer store.Close()
	require.NoError(t, store.Lock())

	done := make(chan error, 1)
	go func() {
		_, err := NewIpam().AllocatedIPs(storeNetconf(dataDir), "pod-a", "eth0")
		done <- err
	}()
	select {
	case <-done:
		t.Fatal("read the store while host-local held its lock")
	case <-time.After(200 * time.Millisecond):
	}
	require.NoError(t, store.Unlock())
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("lookup still blocked after host-local released its lock")
	}

	// the lookup must release the lock on return, or host-local's DEL that follows would wait forever
	relocked := make(chan error, 1)
	go func() { relocked <- store.Lock() }()
	select {
	case err := <-relocked:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("lookup kept the store lock after returning")
	}
}

func TestDirtyMarkers(t *testing.T) {
	dataDir := filepath.Join(t.TempDir(), "egress-v4-ipam")
	netconf := storeNetconf(dataDir)
	ip, other, ip6 := net.ParseIP("169.254.172.10"), net.ParseIP("169.254.172.11"), net.ParseIP("fd00::ac:a")

	dirty, err := IsDirty(netconf, ip)
	require.NoError(t, err)
	assert.False(t, dirty, "no marker yet")

	require.NoError(t, MarkDirty(netconf, []net.IP{ip, other, ip6}, "pod-a"))
	for _, i := range []net.IP{ip, other, ip6} {
		dirty, err = IsDirty(netconf, i)
		require.NoError(t, err)
		assert.True(t, dirty, "%s must be dirty", i)
	}
	data, err := os.ReadFile(filepath.Join(dataDir+"-dirty", "aws-cni", "169.254.172.11"))
	require.NoError(t, err)
	assert.Equal(t, "pod-a", string(data), "the marker records the container, for debugging")

	// host-local's own release deletes every store file holding the container key; the marker must survive it,
	// and the store lookup must not mistake it for an allocation
	store, err := disk.New("aws-cni", dataDir)
	require.NoError(t, err)
	_, err = store.Reserve("pod-a", "eth0", ip, "0")
	require.NoError(t, err)
	require.NoError(t, store.ReleaseByID("pod-a", "eth0"))
	require.NoError(t, store.Close())
	dirty, err = IsDirty(netconf, ip)
	require.NoError(t, err)
	assert.True(t, dirty, "host-local's release deleted the marker")
	ips, err := NewIpam().AllocatedIPs(netconf, "pod-a", "eth0")
	require.NoError(t, err)
	assert.Empty(t, ips)

	require.NoError(t, ClearDirty(netconf, ip))
	require.NoError(t, ClearDirty(netconf, ip), "clearing an absent marker is a no-op")
	dirty, err = IsDirty(netconf, ip)
	require.NoError(t, err)
	assert.False(t, dirty)
	dirty, err = IsDirty(netconf, other)
	require.NoError(t, err)
	assert.True(t, dirty, "clearing one IP must leave the others marked")

	// a marker path that cannot be checked fails closed rather than reading as clean
	blocked := filepath.Join(t.TempDir(), "egress-v4-ipam")
	require.NoError(t, os.WriteFile(blocked+"-dirty", nil, 0o600))
	_, err = IsDirty(storeNetconf(blocked), ip)
	assert.Error(t, err)
	assert.Error(t, MarkDirty(storeNetconf(blocked), []net.IP{ip}, "pod-a"))
}
