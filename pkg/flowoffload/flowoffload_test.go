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
	"math"
	"testing"

	"github.com/google/nftables"
	"github.com/google/nftables/binaryutil"
	"github.com/google/nftables/expr"
	"github.com/stretchr/testify/assert"
	"golang.org/x/sys/unix"
)

func TestRequested(t *testing.T) {
	for _, tc := range []struct {
		name string
		ann  map[string]string
		want bool
	}{
		{"no annotations", nil, false},
		{"other annotation only", map[string]string{"foo": "enabled"}, false},
		{"enabled", map[string]string{AnnotationKey: "enabled"}, true},
		{"true", map[string]string{AnnotationKey: "true"}, true},
		{"case and space insensitive", map[string]string{AnnotationKey: " Enabled "}, true},
		{"disabled", map[string]string{AnnotationKey: "disabled"}, false},
		{"false", map[string]string{AnnotationKey: "false"}, false},
		{"empty", map[string]string{AnnotationKey: ""}, false},
		{"garbage", map[string]string{AnnotationKey: "yes please"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, Requested(tc.ann))
		})
	}
}

func TestGateRuleExprs(t *testing.T) {
	ifaces := &nftables.Set{Name: IfacesSetName, ID: 9}
	want := []expr.Any{
		&expr.Meta{Key: expr.MetaKeyNFPROTO, Register: 1},
		&expr.Cmp{Op: expr.CmpOpEq, Register: 1, Data: []byte{unix.NFPROTO_IPV4}},
		&expr.Meta{Key: expr.MetaKeyIIFNAME, Register: 1},
		&expr.Lookup{SourceRegister: 1, SetName: IfacesSetName, SetID: 9},
		&expr.Meta{Key: expr.MetaKeyOIFNAME, Register: 1},
		&expr.Lookup{SourceRegister: 1, SetName: IfacesSetName, SetID: 9},
		&expr.Verdict{Kind: expr.VerdictJump, Chain: OffloadChainName},
	}
	assert.Equal(t, want, gateRuleExprs(ifaces), "cheap gate in the base chain: packets of pods that did not opt in stop here")
}

func TestOffloadRuleExprs(t *testing.T) {
	set := &nftables.Set{Name: SetName, ID: 7}
	want := func(offset uint32) []expr.Any {
		return []expr.Any{
			&expr.Meta{Key: expr.MetaKeyNFPROTO, Register: 1},
			&expr.Cmp{Op: expr.CmpOpEq, Register: 1, Data: []byte{unix.NFPROTO_IPV4}},
			&expr.Payload{DestRegister: 1, Base: expr.PayloadBaseNetworkHeader, Offset: offset, Len: 4},
			&expr.Lookup{SourceRegister: 1, SetName: SetName, SetID: 7},
			&expr.Meta{Key: expr.MetaKeyL4PROTO, Register: 1},
			&expr.Cmp{Op: expr.CmpOpEq, Register: 1, Data: []byte{unix.IPPROTO_TCP}},
			&expr.Ct{Key: expr.CtKeySTATE, Register: 1},
			&expr.Bitwise{
				SourceRegister: 1, DestRegister: 1, Len: 4,
				Mask: binaryutil.NativeEndian.PutUint32(expr.CtStateBitESTABLISHED),
				Xor:  binaryutil.NativeEndian.PutUint32(0),
			},
			&expr.Cmp{Op: expr.CmpOpNeq, Register: 1, Data: []byte{0, 0, 0, 0}},
			&expr.Counter{},
			&expr.FlowOffload{Name: FlowtableName},
		}
	}
	assert.Equal(t, want(12), offloadRuleExprs(set, ipv4SrcOffset), "saddr rule")
	assert.Equal(t, want(16), offloadRuleExprs(set, ipv4DstOffset), "daddr rule")
}

func TestOffloadChainNameIsNotAnNftKeyword(t *testing.T) {
	// `nft list ruleset` output must be valid `nft -f` input; "offload" is a keyword.
	assert.NotEqual(t, "offload", OffloadChainName)
}

func TestParseOwner(t *testing.T) {
	cid, veth := parseOwner(ownerComment("abc123", "eni1a2b3c"))
	assert.Equal(t, "abc123", cid)
	assert.Equal(t, "eni1a2b3c", veth)
	cid, veth = parseOwner("abc123") // earlier prototype: owner only
	assert.Equal(t, "abc123", cid)
	assert.Equal(t, "", veth)
	cid, veth = parseOwner("") // earlier prototype: no owner
	assert.Equal(t, "", cid)
	assert.Equal(t, "", veth)
}

// The forward chain must run after every other FORWARD hook (the iptables
// security table at 50, an admin's own nftables chains): flow add offloads a
// flow immediately, so a hook that runs later and drops the packet would be
// bypassed by the rest of the flow.
func TestForwardChainRunsAfterOtherForwardHooks(t *testing.T) {
	assert.Equal(t, nftables.ChainPriority(math.MaxInt32), ChainPriority)
}
