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

package builder

import (
	"reflect"
	"testing"

	"github.com/chideat/valkey-operator/pkg/version"
)

func TestIsForbiddenValkeyConfig(t *testing.T) {
	tests := []struct {
		key  string
		want bool
	}{
		{"requirepass", true},
		{"masterauth", true},
		{"masteruser", true},
		// the 8.0+ spellings — aliases of the above, so equally able to carry a password
		{"primaryauth", true},
		{"primaryuser", true},
		{"tls-key-file-pass", true},
		{"tls-client-key-file-pass", true},
		// Valkey 9.2's second certificate: no file is mounted for it, and its key password
		// would be plaintext in the ConfigMap
		{"tls-alt-cert-file", true},
		{"tls-alt-key-file", true},
		{"tls-alt-key-file-pass", true},
		{"TLS-Alt-Key-File-Pass", true},
		{"aclfile", true},
		// the bus port is fixed in the pods and announced, the file layout and the unix
		// socket are the operator's
		{"cluster-port", true},
		{"appenddirname", true},
		{"unixsocketgroup", true},

		// Valkey matches directive names case-insensitively, so a differently-cased key
		// must not slip past the filter and reach a rendered config file.
		{"RequirePass", true},
		{"MASTERAUTH", true},
		{"PrimaryAuth", true},
		{"  requirepass  ", true},

		// ordinary tunables stay allowed
		{"maxmemory", false},
		{"maxmemory-policy", false},
		{"tcp-backlog", false},
		{"forkless-infrastructure-enabled", false},
		{"", false},
	}

	for _, tt := range tests {
		t.Run(tt.key, func(t *testing.T) {
			if got := IsForbiddenValkeyConfig(tt.key); got != tt.want {
				t.Errorf("IsForbiddenValkeyConfig(%q) = %v, want %v", tt.key, got, tt.want)
			}
		})
	}
}

func TestIsACLConfig(t *testing.T) {
	tests := []struct {
		key  string
		want bool
	}{
		{"user", true},
		{"role", true},
		{" User ", true},
		{"ROLE", true},
		{"aclfile", false},
		{"acllog-max-len", false},
		{"maxmemory", false},
		{"", false},
	}
	for _, tt := range tests {
		t.Run(tt.key, func(t *testing.T) {
			if got := IsACLConfig(tt.key); got != tt.want {
				t.Errorf("IsACLConfig(%q) = %v, want %v", tt.key, got, tt.want)
			}
		})
	}
}

// immutableValkeyConfigs are the configs, aliases included, that Valkey 7.2, 8.0, 8.1,
// 9.0, 9.1 and 9.2 flag IMMUTABLE_CONFIG in src/config.c: CONFIG SET refuses them.
// client-default-resp and req-res-logfile are left out, as release builds do not have them
// (they are compiled only with LOG_REQ_RES). Add the new ones when a version is supported.
var immutableValkeyConfigs = []string{
	"aclfile", "always-show-logo", "aof-rewrite-cpulist", "aof_rewrite_cpulist",
	"appenddirname", "appendfilename", "bgsave-cpulist", "bgsave_cpulist", "bio-cpulist",
	"bio_cpulist", "cluster-config-file", "cluster-databases", "cluster-enabled",
	"cluster-port", "daemonize", "databases", "disable-thp", "enable-debug-assert",
	"enable-debug-command", "enable-module-command", "enable-protected-configs",
	"forkless-infrastructure-enabled", "hash-seed", "io-threads", "io-threads-do-reads",
	"logfile", "mptcp", "pidfile", "rdbchecksum", "rdma-completion-vector", "rdma-rx-size",
	"repl-mptcp", "replicaof", "server-cpulist", "server_cpulist", "set-proc-title",
	"slaveof", "socket-mark-id", "supervised", "syslog-enabled", "syslog-facility",
	"syslog-ident", "tcp-backlog", "unixsocket", "unixsocketgroup", "unixsocketperm",
}

// A custom config Valkey reads only at startup is either forbidden or rolls the pods.
// Applied with CONFIG SET, which refuses it, the update fails and is retried forever.
func TestValkeyConfigRestartPolicy_CoversImmutableConfigs(t *testing.T) {
	for _, key := range immutableValkeyConfigs {
		if policy := ValkeyConfigRestartPolicy[key]; policy != Forbid && policy != RequireRestart {
			t.Errorf("ValkeyConfigRestartPolicy[%q] = %q, want %q or %q", key, policy, RequireRestart, Forbid)
		}
	}
}

// A config Valkey reads only at startup refuses CONFIG SET, so a change to it must roll
// the pods; applied live, the update fails and is retried forever.
func TestValkeyConfigRestartPolicy(t *testing.T) {
	tests := []struct {
		key  string
		want ValkeyConfigSettingRule
	}{
		{"databases", RequireRestart},
		{"io-threads", RequireRestart},
		// immutable from Valkey 9.2
		{"forkless-infrastructure-enabled", RequireRestart},
		{"cluster-databases", RequireRestart},
		{"hash-seed", RequireRestart},
		{"enable-debug-command", RequireRestart},
		{"server_cpulist", RequireRestart},
		// modifiable at runtime in Valkey 9.2
		{"forkless-policy", ""},
		{"repl-compression", ""},
		{"hotkeys-top-k", ""},
		{"maxmemory", ""},
	}

	for _, tt := range tests {
		t.Run(tt.key, func(t *testing.T) {
			if got := ValkeyConfigRestartPolicy[tt.key]; got != tt.want {
				t.Errorf("ValkeyConfigRestartPolicy[%q] = %q, want %q", tt.key, got, tt.want)
			}
		})
	}
}

func TestValkeyConfigValuesString(t *testing.T) {
	tests := []struct {
		name   string
		values *ValkeyConfigValues
		want   string
	}{
		{
			name:   "Nil values",
			values: nil,
			want:   "",
		},
		{
			name:   "Empty values",
			values: &ValkeyConfigValues{},
			want:   "",
		},
		{
			name:   "Single value",
			values: &ValkeyConfigValues{"test"},
			want:   "test",
		},
		{
			name:   "Multiple values",
			values: &ValkeyConfigValues{"b", "c", "a"},
			want:   "a b c", // Should be sorted
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.values.String(); got != tt.want {
				t.Errorf("ValkeyConfigValues.String() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestLoadValkeyConfig(t *testing.T) {
	tests := []struct {
		name    string
		data    string
		want    ValkeyConfig
		wantErr bool
	}{
		{
			name:    "Empty config",
			data:    "",
			want:    ValkeyConfig{},
			wantErr: false,
		},
		{
			name:    "Config with comments",
			data:    "# This is a comment\n",
			want:    ValkeyConfig{},
			wantErr: false,
		},
		{
			name:    "Config with empty lines",
			data:    "\n\n\n",
			want:    ValkeyConfig{},
			wantErr: false,
		},
		{
			name:    "Config with invalid format",
			data:    "invalid format",
			want:    ValkeyConfig{"invalid": ValkeyConfigValues{"format"}},
			wantErr: false,
		},
		{
			name: "Valid config with single value per key",
			data: "maxmemory 100mb\nsave 900 1",
			want: ValkeyConfig{
				"maxmemory": ValkeyConfigValues{"100mb"},
				"save":      ValkeyConfigValues{"900 1"},
			},
			wantErr: false,
		},
		{
			name: "Valid config with quoted value",
			data: `maxmemory "100mb"`,
			want: ValkeyConfig{
				"maxmemory": ValkeyConfigValues{"100mb"},
			},
			wantErr: false,
		},
		{
			name: "Valid config with multiple values for same key",
			data: "save 900 1\nsave 300 10\nsave 60 10000",
			want: ValkeyConfig{
				"save": ValkeyConfigValues{"900 1", "300 10", "60 10000"},
			},
			wantErr: false,
		},
		{
			name: "Config with forbidden settings",
			data: "bind 0.0.0.0\nport 6379\nmaxmemory 100mb",
			want: ValkeyConfig{
				"maxmemory": ValkeyConfigValues{"100mb"},
			},
			wantErr: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := LoadValkeyConfig(tt.data)
			if (err != nil) != tt.wantErr {
				t.Errorf("LoadValkeyConfig() error = %v, wantErr %v", err, tt.wantErr)
				return
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("LoadValkeyConfig() = %v, want %v", got, tt.want)
			}
		})
	}
}

// compareNilOrEqual compares two maps, considering nil and empty map as equal
func compareNilOrEqual(t *testing.T, label string, got, want map[string]ValkeyConfigValues) {
	if (got == nil && len(want) == 0) || (want == nil && len(got) == 0) {
		// Both are effectively empty, so they're equal
		return
	}

	if !reflect.DeepEqual(got, want) {
		t.Errorf("ValkeyConfig.Diff() %s = %v, want %v", label, got, want)
	}
}

func TestValkeyConfigDiff(t *testing.T) {
	tests := []struct {
		name        string
		old         ValkeyConfig
		new         ValkeyConfig
		wantAdded   map[string]ValkeyConfigValues
		wantChanged map[string]ValkeyConfigValues
		wantDeleted map[string]ValkeyConfigValues
	}{
		{
			name:        "Both configs empty",
			old:         ValkeyConfig{},
			new:         ValkeyConfig{},
			wantAdded:   nil,
			wantChanged: nil,
			wantDeleted: nil,
		},
		{
			name: "Old config empty",
			old:  ValkeyConfig{},
			new: ValkeyConfig{
				"maxmemory": ValkeyConfigValues{"100mb"},
			},
			wantAdded: ValkeyConfig{
				"maxmemory": ValkeyConfigValues{"100mb"},
			},
			wantChanged: nil,
			wantDeleted: nil,
		},
		{
			name: "New config empty",
			old: ValkeyConfig{
				"maxmemory": ValkeyConfigValues{"100mb"},
			},
			new:         ValkeyConfig{},
			wantAdded:   nil,
			wantChanged: nil,
			wantDeleted: ValkeyConfig{
				"maxmemory": ValkeyConfigValues{"100mb"},
			},
		},
		{
			name: "Identical configs",
			old: ValkeyConfig{
				"maxmemory": ValkeyConfigValues{"100mb"},
				"save":      ValkeyConfigValues{"900 1"},
			},
			new: ValkeyConfig{
				"maxmemory": ValkeyConfigValues{"100mb"},
				"save":      ValkeyConfigValues{"900 1"},
			},
			wantAdded:   nil,
			wantChanged: nil,
			wantDeleted: nil,
		},
		{
			name: "Added keys",
			old: ValkeyConfig{
				"maxmemory": ValkeyConfigValues{"100mb"},
			},
			new: ValkeyConfig{
				"maxmemory": ValkeyConfigValues{"100mb"},
				"save":      ValkeyConfigValues{"900 1"},
			},
			wantAdded: map[string]ValkeyConfigValues{
				"save": {"900 1"},
			},
			wantChanged: map[string]ValkeyConfigValues{},
			wantDeleted: map[string]ValkeyConfigValues{},
		},
		{
			name: "Changed keys",
			old: ValkeyConfig{
				"maxmemory": ValkeyConfigValues{"100mb"},
				"save":      ValkeyConfigValues{"900 1"},
			},
			new: ValkeyConfig{
				"maxmemory": ValkeyConfigValues{"200mb"},
				"save":      ValkeyConfigValues{"900 1"},
			},
			wantAdded: map[string]ValkeyConfigValues{},
			wantChanged: map[string]ValkeyConfigValues{
				"maxmemory": {"200mb"},
			},
			wantDeleted: map[string]ValkeyConfigValues{},
		},
		{
			name: "Deleted keys",
			old: ValkeyConfig{
				"maxmemory": ValkeyConfigValues{"100mb"},
				"save":      ValkeyConfigValues{"900 1"},
			},
			new: ValkeyConfig{
				"maxmemory": ValkeyConfigValues{"100mb"},
			},
			wantAdded:   map[string]ValkeyConfigValues{},
			wantChanged: map[string]ValkeyConfigValues{},
			wantDeleted: map[string]ValkeyConfigValues{
				"save": {"900 1"},
			},
		},
		{
			name: "Added, changed and deleted keys",
			old: ValkeyConfig{
				"maxmemory":        ValkeyConfigValues{"100mb"},
				"save":             ValkeyConfigValues{"900 1"},
				"maxmemory-policy": ValkeyConfigValues{"allkeys-lru"},
			},
			new: ValkeyConfig{
				"maxmemory":        ValkeyConfigValues{"200mb"},
				"appendonly":       ValkeyConfigValues{"yes"},
				"maxmemory-policy": ValkeyConfigValues{"allkeys-lru"},
			},
			wantAdded: map[string]ValkeyConfigValues{
				"appendonly": {"yes"},
			},
			wantChanged: map[string]ValkeyConfigValues{
				"maxmemory": {"200mb"},
			},
			wantDeleted: map[string]ValkeyConfigValues{
				"save": {"900 1"},
			},
		},
		{
			name: "Same value but different order in values",
			old: ValkeyConfig{
				"save": ValkeyConfigValues{"900 1", "300 10"},
			},
			new: ValkeyConfig{
				"save": ValkeyConfigValues{"300 10", "900 1"},
			},
			wantAdded:   nil,
			wantChanged: nil,
			wantDeleted: nil,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			added, changed, deleted := tt.old.Diff(tt.new)
			compareNilOrEqual(t, "added", added, tt.wantAdded)
			compareNilOrEqual(t, "changed", changed, tt.wantChanged)
			compareNilOrEqual(t, "deleted", deleted, tt.wantDeleted)
		})
	}
}

// A config removed from the config file kept its value on the running nodes until their
// next restart: the update-config actors dropped it from the ConfigMap and applied nothing.
func TestResetRemovedValkeyConfigs(t *testing.T) {
	removed := func(keys ...string) ValkeyConfig {
		conf := ValkeyConfig{}
		for _, key := range keys {
			conf[key] = ValkeyConfigValues{"x"}
		}
		return conf
	}
	tests := []struct {
		name        string
		ver         string
		removed     ValkeyConfig
		kept        ValkeyConfig
		wantResets  map[string]string
		wantRestart bool
	}{
		{name: "configs with a default", ver: "9.2", removed: removed("slowlog-max-len", "maxmemory-policy", "Hz"),
			wantResets: map[string]string{"slowlog-max-len": "128", "maxmemory-policy": "noeviction", "hz": "10"}},
		{name: "a default of several words", ver: "8.0", removed: removed("save"),
			wantResets: map[string]string{"save": "3600 1 300 100 60 10000"}},
		{name: "a config read only at startup", ver: "9.2", removed: removed("databases"), wantRestart: true},
		{name: "a config a start script sets", ver: "9.2", removed: removed("tls-replication"), wantRestart: true},
		{name: "an alias of a config a start script sets", ver: "9.2", removed: removed("slave-priority"), wantRestart: true},
		{name: "a config whose default depends on the host", ver: "9.2", removed: removed("maxclients"), wantRestart: true},
		{name: "no config", ver: "9.2", removed: removed("maxmemroy-policy"), wantRestart: true},
		{name: "a user line", ver: "9.2", removed: removed("user"), wantRestart: true},
		{name: "a version without defaults", ver: "10.0", removed: removed("slowlog-max-len"), wantRestart: true},
		{name: "a deprecated name", ver: "9.2", removed: removed("dynamic-hz")},
		{name: "renamed to the name it is an alias of", ver: "9.2", removed: removed("slave-read-only"),
			kept: ValkeyConfig{"replica-read-only": {"no"}}},
		{name: "renamed to an alias", ver: "9.2", removed: removed("commandlog-slow-execution-max-len"),
			kept: ValkeyConfig{"slowlog-max-len": {"256"}}},
		{name: "both kinds", ver: "9.2", removed: removed("hz", "databases"),
			wantResets: map[string]string{"hz": "10"}, wantRestart: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resets, restart := ResetRemovedValkeyConfigs(version.ValkeyVersion(tt.ver), tt.removed, tt.kept)
			if !reflect.DeepEqual(resets, tt.wantResets) || restart != tt.wantRestart {
				t.Errorf("ResetRemovedValkeyConfigs() = %v, %v, want %v, %v", resets, restart, tt.wantResets, tt.wantRestart)
			}
		})
	}
}
