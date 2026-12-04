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

// refusalTTL is how long a refusal stays usable. Longer than the 2 minutes ipamd waits before
// asking a refused subnet again, so a record stays fresh for as long as a shortage lasts.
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

// refusal is when a subnet was first and most recently refused for a card.
type refusal struct {
	firstSeen time.Time
	lastSeen  time.Time
}

// Refusals records, per network card, the subnets EC2 refused when ipamd tried to grow that
// card. A card's record is cleared once the card obtains addresses, prefixes or an ENI, so it
// holds only refusals still blocking it. Safe for concurrent use.
//
// warningSubnets is a hand-off buffer for the capacity warning. It is flat, not per card: a
// subnet being low is a property of the subnet, not of the card that asked. Cleared leaves it
// alone, so a card growing into one subnet does not retract what another subnet said.
type Refusals struct {
	mu             sync.Mutex
	now            func() time.Time
	perCard        map[cardSubnet]refusal
	warningSubnets map[string]time.Time
}

// NewRefusals returns an empty Refusals, reading the clock through now. A nil now means
// time.Now.
func NewRefusals(now func() time.Time) *Refusals {
	if now == nil {
		now = time.Now
	}
	return &Refusals{
		now:            now,
		perCard:        map[cardSubnet]refusal{},
		warningSubnets: map[string]time.Time{},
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

// RefusedAddAsWarningIf notes a subnet EC2 refused, for the capacity warning. Must be called at
// the refusal: createENI returns as soon as one subnet works and AllocENI then clears the card,
// so a subnet refused on the way to a working ENI leaves no other trace. Does nothing unless err
// is EC2 reporting a shortage.
func (r *Refusals) RefusedAddAsWarningIf(err error, subnetID string) {
	if r == nil || subnetID == "" || !isAddressShortage(err) {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.warningSubnets[subnetID] = r.now()
}

// TakeWarnings returns the subnets refused since the last call and forgets them, so the registry
// receives each refusal once and its own window decides how long it is reported. The TTL only
// catches an entry nothing came back for.
func (r *Refusals) TakeWarnings() []string {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()

	now := r.now()
	taken := make([]string, 0, len(r.warningSubnets))
	for subnet, at := range r.warningSubnets {
		if now.Sub(at) <= refusalTTL {
			taken = append(taken, subnet)
		}
		delete(r.warningSubnets, subnet)
	}
	return taken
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
	r.warningSubnets = map[string]time.Time{}
}
