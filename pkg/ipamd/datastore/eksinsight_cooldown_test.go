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

package datastore

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

// The eks_insight hold-down is derived from this value, so a wrong default would change the
// gate with nothing else catching it. Constructed through NewDataStore so the environment
// variable is read the way it is in production.
func TestGetIPCooldownPeriodReportsTheConfiguredValue(t *testing.T) {
	t.Run("the configured value", func(t *testing.T) {
		t.Setenv("IP_COOLDOWN_PERIOD", "45")
		ds := NewDataStore(Testlog, NullCheckpoint{}, false, 0)
		assert.Equal(t, 45*time.Second, ds.GetIPCooldownPeriod())
	})

	t.Run("the default when unset", func(t *testing.T) {
		ds := NewDataStore(Testlog, NullCheckpoint{}, false, 0)
		assert.Equal(t, 30*time.Second, ds.GetIPCooldownPeriod())
	})
}
