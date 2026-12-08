/*
Copyright 2024 chideat.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package v1alpha1

import (
	"context"
	"strings"
	"testing"

	"github.com/chideat/valkey-operator/api/core"
	rdsv1alpha1 "github.com/chideat/valkey-operator/api/rds/v1alpha1"
	"github.com/chideat/valkey-operator/api/v1alpha1"
)

func TestValidateChecksCustomConfigs(t *testing.T) {
	valkey := func(ver string, configs map[string]string) *rdsv1alpha1.Valkey {
		inst := owValkey("", "")
		inst.Spec.Version = ver
		inst.Spec.CustomConfigs = configs
		return inst
	}
	const typo = `spec.customConfigs[maxmemroy-policy]: Invalid value: "maxmemroy-policy"`
	validator := &ValkeyCustomValidator{}
	ctx := context.Background()

	for _, tt := range []struct {
		name    string
		valkey  *rdsv1alpha1.Valkey
		wantErr string
	}{
		{name: "known configs", valkey: valkey("9.1", map[string]string{"maxmemory-policy": "noeviction"})},
		{name: "a misspelt config", valkey: valkey("9.1", map[string]string{"maxmemroy-policy": "noeviction"}), wantErr: typo},
		{name: "a user", valkey: valkey("9.1", map[string]string{"user": "bob on nopass"}), wantErr: "spec.customConfigs[user]: Forbidden"},
	} {
		t.Run("create: "+tt.name, func(t *testing.T) {
			_, err := validator.ValidateCreate(ctx, tt.valkey)
			if tt.wantErr == "" && err != nil || tt.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tt.wantErr)) {
				t.Errorf("error = %v, want %q", err, tt.wantErr)
			}
		})
	}

	// An instance created before the check keeps its key through unrelated updates.
	old := valkey("9.1", map[string]string{"maxmemroy-policy": "noeviction"})
	for _, tt := range []struct {
		name    string
		valkey  *rdsv1alpha1.Valkey
		wantErr string
	}{
		{name: "an unrelated change", valkey: valkey("9.1", map[string]string{"maxmemroy-policy": "noeviction", "maxmemory-policy": "allkeys-lru"})},
		{name: "removing the bad key", valkey: valkey("9.1", map[string]string{})},
		{name: "a new bad key", valkey: valkey("9.1", map[string]string{"maxmemroy-policy": "noeviction", "user": "bob"}), wantErr: "spec.customConfigs[user]: Forbidden"},
		{name: "changing the bad key", valkey: valkey("9.1", map[string]string{"maxmemroy-policy": "allkeys-lru"}), wantErr: typo},
		{name: "an upgrade", valkey: valkey("9.2", map[string]string{"maxmemroy-policy": "noeviction"}), wantErr: typo},
	} {
		t.Run("update: "+tt.name, func(t *testing.T) {
			_, err := validator.ValidateUpdate(ctx, old, tt.valkey)
			if tt.wantErr == "" && err != nil || tt.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tt.wantErr)) {
				t.Errorf("error = %v, want %q", err, tt.wantErr)
			}
		})
	}
}

func TestValidateChecksSentinelCustomConfigs(t *testing.T) {
	const typo = `spec.sentinel.customConfigs[sentinel-down-after-milliseconds]: Invalid value`
	valkey := func(configs map[string]string) *rdsv1alpha1.Valkey {
		inst := owValkey("", "")
		inst.Spec.Version = "9.1"
		inst.Spec.Sentinel.CustomConfigs = configs
		return inst
	}
	referenced := valkey(map[string]string{"sentinel-down-after-milliseconds": "30000"})
	referenced.Spec.Sentinel.SentinelReference = &v1alpha1.SentinelReference{}
	replica := valkey(map[string]string{"sentinel-down-after-milliseconds": "30000"})
	replica.Spec.Arch = core.ValkeyReplica
	replica.Spec.Replicas.ReplicasOfShard = 1

	validator := &ValkeyCustomValidator{}
	ctx := context.Background()
	for _, tt := range []struct {
		name    string
		valkey  *rdsv1alpha1.Valkey
		wantErr string
	}{
		{name: "known configs and a user", valkey: valkey(map[string]string{"tcp-keepalive": "300", "user": "bob on nopass"})},
		{name: "a name that is no directive", valkey: valkey(map[string]string{"sentinel-down-after-milliseconds": "30000"}), wantErr: typo},
		{name: "sentinel nodes run elsewhere", valkey: referenced},
		{name: "no sentinel nodes", valkey: replica},
	} {
		t.Run("create: "+tt.name, func(t *testing.T) {
			_, err := validator.ValidateCreate(ctx, tt.valkey)
			if tt.wantErr == "" && err != nil || tt.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tt.wantErr)) {
				t.Errorf("error = %v, want %q", err, tt.wantErr)
			}
		})
	}

	old := valkey(map[string]string{"sentinel-down-after-milliseconds": "30000"})
	if _, err := validator.ValidateUpdate(ctx, old, valkey(map[string]string{"sentinel-down-after-milliseconds": "30000", "tcp-keepalive": "300"})); err != nil {
		t.Errorf("update keeping a key accepted before: error = %v, want none", err)
	}
	if _, err := validator.ValidateUpdate(ctx, old, valkey(map[string]string{"sentinel-down-after-milliseconds": "60000"})); err == nil || !strings.Contains(err.Error(), typo) {
		t.Errorf("update changing the bad key: error = %v, want %q", err, typo)
	}
}
