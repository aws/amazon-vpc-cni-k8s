// Copyright Amazon.com Inc. or its affiliates. All Rights Reserved.
//
// Licensed under the Apache License, Version 2.0 (the "License"). You may
// not use this file except in compliance with the License. A copy of the
// License is located at
//
//      http://aws.amazon.com/apache2.0/
//
// or in the "license" file accompanying this file. This file is distributed
// on an "AS IS" BASIS, WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either
// express or implied. See the License for the specific language governing
// permissions and limitations under the License.

package eksinsight

import (
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestOnlyAddressShortagesAreRecordedAsWarnings(t *testing.T) {
	for _, tc := range []struct {
		name     string
		err      error
		recorded bool
	}{
		{"insufficient addresses", apiError(insufficientFreeAddresses), true},
		{"insufficient prefixes", apiError(insufficientCidrBlocks), true},
		{"throttled", apiError("RequestLimitExceeded"), false},
		{"no permission", apiError("UnauthorizedOperation"), false},
		{"not an API error", errors.New("boom"), false},
		{"no error", nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, _ := newTestRefusals()
			r.RefusedAddAsWarningIf(tc.err, subnetA)
			if tc.recorded {
				assert.Equal(t, []string{subnetA}, r.TakeWarnings())
			} else {
				assert.Empty(t, r.TakeWarnings())
			}
		})
	}
}

func TestAnEmptySubnetIDIsNeverRecordedAsAWarning(t *testing.T) {
	r, _ := newTestRefusals()
	r.RefusedAddAsWarningIf(apiError(insufficientFreeAddresses), "")
	assert.Empty(t, r.TakeWarnings())
}

// Each refusal is handed over once, so a stale entry here cannot keep refreshing the registry.
func TestTakeWarningsForgetsWhatItReturns(t *testing.T) {
	r, _ := newTestRefusals()
	r.RefusedAddAsWarningIf(apiError(insufficientFreeAddresses), subnetA)

	require.Equal(t, []string{subnetA}, r.TakeWarnings())
	assert.Empty(t, r.TakeWarnings(), "taken once")
}

func TestTakeWarningsReturnsEverySubnetRefused(t *testing.T) {
	r, _ := newTestRefusals()
	r.RefusedAddAsWarningIf(apiError(insufficientFreeAddresses), subnetA)
	r.RefusedAddAsWarningIf(apiError(insufficientCidrBlocks), subnetB)

	assert.ElementsMatch(t, []string{subnetA, subnetB}, r.TakeWarnings())
}

// Two cards refused in the same subnet is one entry: the warning describes the subnet.
func TestWarningsAreNotPerCard(t *testing.T) {
	r, _ := newTestRefusals()
	r.RefusedAddAsWarningIf(apiError(insufficientFreeAddresses), subnetA)
	r.RefusedAddAsWarningIf(apiError(insufficientFreeAddresses), subnetA)

	assert.Equal(t, []string{subnetA}, r.TakeWarnings())
}

// The case the warning exists for: createENI is refused in one subnet, succeeds in another, and
// AllocENI clears the card. The error record goes; the warning stays.
func TestWarningsSurviveClearingTheCard(t *testing.T) {
	r, _ := newTestRefusals()
	r.RefusedCardIf(apiError(insufficientFreeAddresses), 0, subnetA)
	r.RefusedAddAsWarningIf(apiError(insufficientFreeAddresses), subnetA)

	r.Cleared(0)

	assert.Empty(t, r.Recent(0), "the card grew, so nothing is blocking it")
	assert.Equal(t, []string{subnetA}, r.TakeWarnings(), "but subnet A is still low")
}

// The TTL only catches an entry nothing came back for.
func TestAWarningNothingTakesExpires(t *testing.T) {
	r, clk := newTestRefusals()
	r.RefusedAddAsWarningIf(apiError(insufficientFreeAddresses), subnetA)

	clk.advance(refusalTTL + time.Second)
	assert.Empty(t, r.TakeWarnings())
}

func TestAWarningTakenInsideTheTTLIsReturned(t *testing.T) {
	r, clk := newTestRefusals()
	r.RefusedAddAsWarningIf(apiError(insufficientFreeAddresses), subnetA)

	clk.advance(refusalTTL - time.Second)
	assert.Equal(t, []string{subnetA}, r.TakeWarnings())
}

// An expired entry is deleted, not just skipped, so a later call cannot return it.
func TestAnExpiredWarningIsForgottenNotJustSkipped(t *testing.T) {
	r, clk := newTestRefusals()
	r.RefusedAddAsWarningIf(apiError(insufficientFreeAddresses), subnetA)

	clk.advance(refusalTTL + time.Second)
	require.Empty(t, r.TakeWarnings())

	clk.t = clk.t.Add(-refusalTTL) // a clock that went backwards must not resurrect it
	assert.Empty(t, r.TakeWarnings())
}

func TestWarningsAndCardRefusalsAreIndependent(t *testing.T) {
	r, _ := newTestRefusals()
	r.RefusedAddAsWarningIf(apiError(insufficientFreeAddresses), subnetA)

	assert.Empty(t, r.Recent(0), "a warning is not a card refusal")
	assert.Equal(t, []string{subnetA}, r.TakeWarnings())

	r.RefusedCardIf(apiError(insufficientFreeAddresses), 0, subnetB)
	assert.Equal(t, []string{subnetB}, r.Recent(0))
	assert.Empty(t, r.TakeWarnings(), "a card refusal is not a warning")
}

func TestResetDropsWarningsToo(t *testing.T) {
	r, _ := newTestRefusals()
	r.RefusedAddAsWarningIf(apiError(insufficientFreeAddresses), subnetA)
	r.Reset()
	assert.Empty(t, r.TakeWarnings())
}

func TestANilRefusalsIsANoOpForWarnings(t *testing.T) {
	var r *Refusals
	assert.NotPanics(t, func() {
		r.RefusedAddAsWarningIf(apiError(insufficientFreeAddresses), subnetA)
		assert.Nil(t, r.TakeWarnings())
	})
}

func TestConcurrentWarningRefusalsDoNotRace(t *testing.T) {
	r, _ := newTestRefusals()
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(3)
		go func() { defer wg.Done(); r.RefusedAddAsWarningIf(apiError(insufficientFreeAddresses), subnetA) }()
		go func() { defer wg.Done(); r.TakeWarnings() }()
		go func() { defer wg.Done(); r.Cleared(0) }()
	}
	wg.Wait()
}
