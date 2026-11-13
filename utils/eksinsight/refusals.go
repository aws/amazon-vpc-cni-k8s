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
	"time"

	"github.com/aws/smithy-go"
)

// refusalTTL is how long a refusal stays usable. ipamd waits 2 minutes after an insufficient
// addresses error before asking that subnet again, so this must outlast that wait to stay
// fresh during a shortage.
const refusalTTL = 150 * time.Second

// The EC2 error codes that mean a subnet could not supply what was asked of it. Which one
// comes back depends on whether addresses or prefixes were requested.
const (
	insufficientCidrBlocks    = "InsufficientCidrBlocks"
	insufficientFreeAddresses = "InsufficientFreeAddressesInSubnet"
)

// cardSubnet identifies a refusal that belongs to one network card.
type cardSubnet struct {
	card   int
	subnet string
}

// refusal is when a subnet was first and most recently refused for a card. firstSeen is kept
// so a later warning about warm pool refills can read how long a subnet has been refusing.
type refusal struct {
	firstSeen time.Time
	lastSeen  time.Time
}

// Refusals records, per network card, the subnets EC2 refused for lack of addresses or
// prefixes when ipamd tried to grow that card. A card's record is cleared as soon as the card
// obtains addresses, prefixes or an ENI, so it holds only refusals that are still blocking it.
// It is safe for concurrent use.
type Refusals struct {
	mu      sync.Mutex
	now     func() time.Time
	perCard map[cardSubnet]refusal
}

// NewRefusals returns an empty Refusals, reading the clock through now. A nil now means
// time.Now.
func NewRefusals(now func() time.Time) *Refusals {
	if now == nil {
		now = time.Now
	}
	return &Refusals{
		now:     now,
		perCard: map[cardSubnet]refusal{},
	}
}

// RefusedCardIf records that EC2 refused this subnet when ipamd tried to grow this card,
// whether by topping up an ENI or by creating one. Does nothing unless err is EC2 reporting a
// shortage.
func (r *Refusals) RefusedCardIf(err error, card int, subnetID string) {
	if r == nil || subnetID == "" || !isAddressShortage(err) {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	key := cardSubnet{card: card, subnet: subnetID}
	at := r.now()
	entry, known := r.perCard[key]
	if !known || at.Sub(entry.lastSeen) > refusalTTL {
		entry.firstSeen = at
	}
	entry.lastSeen = at
	r.perCard[key] = entry
}

// isAddressShortage reports whether err is EC2 refusing for lack of addresses or prefixes.
func isAddressShortage(err error) bool {
	var apiErr smithy.APIError
	if !errors.As(err, &apiErr) {
		return false
	}
	code := apiErr.ErrorCode()
	return code == insufficientCidrBlocks || code == insufficientFreeAddresses
}

// Cleared records that this card obtained addresses, prefixes or an ENI. ipamd grew the card,
// so nothing it was refused along the way is still blocking it.
func (r *Refusals) Cleared(card int) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for key := range r.perCard {
		if key.card == card {
			delete(r.perCard, key)
		}
	}
}

// Recent returns the subnets refused within the last refusalTTL when ipamd tried to grow this
// card. Older entries are forgotten.
func (r *Refusals) Recent(card int) []string {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()

	now := r.now()
	recent := make([]string, 0, len(r.perCard))
	for key, entry := range r.perCard {
		if now.Sub(entry.lastSeen) > refusalTTL {
			delete(r.perCard, key)
			continue
		}
		if key.card == card {
			recent = append(recent, key.subnet)
		}
	}
	return recent
}

// Reset drops all recorded refusals. For tests.
func (r *Refusals) Reset() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.perCard = map[cardSubnet]refusal{}
}
