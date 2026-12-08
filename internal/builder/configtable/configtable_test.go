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

package configtable

import (
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/chideat/valkey-operator/pkg/version"
)

func TestAccepts(t *testing.T) {
	tests := []struct {
		name         string
		ver          version.ValkeyVersion
		directive    string
		wantAccepted bool
		wantKnown    bool
	}{
		{name: "a config", ver: "9.2", directive: "maxmemory-policy", wantAccepted: true, wantKnown: true},
		{name: "names are matched case-insensitively", ver: "7.2", directive: " MaxMemory-Policy ", wantAccepted: true, wantKnown: true},
		{name: "a misspelt config", ver: "9.2", directive: "maxmemroy-policy", wantKnown: true},
		{name: "an alias", ver: "9.2", directive: "slaveof", wantAccepted: true, wantKnown: true},
		{name: "a hidden config", ver: "9.2", directive: "enable-debug-assert", wantAccepted: true, wantKnown: true},
		{name: "a deprecated name the loader ignores", ver: "9.2", directive: "io-threads-do-reads", wantAccepted: true, wantKnown: true},
		{name: "a file-only directive", ver: "8.0", directive: "rename-command", wantAccepted: true, wantKnown: true},
		{name: "role is a directive from 9.2", ver: "9.2", directive: "role", wantAccepted: true, wantKnown: true},
		{name: "role before 9.2", ver: "9.1", directive: "role", wantKnown: true},
		{name: "a config new in 9.2", ver: "9.2", directive: "forkless-policy", wantAccepted: true, wantKnown: true},
		{name: "a config new in 9.2, on 9.1", ver: "9.1", directive: "forkless-policy", wantKnown: true},
		{name: "a test-build config", ver: "9.2", directive: "client-default-resp", wantKnown: true},
		{name: "an unknown version", ver: "10.0", directive: "maxmemory-policy"},
		{name: "no version", ver: version.ValkeyVersionUnknown, directive: "maxmemory-policy"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			accepted, known := Accepts(tt.ver, tt.directive)
			if accepted != tt.wantAccepted || known != tt.wantKnown {
				t.Errorf("Accepts(%q, %q) = %v, %v, want %v, %v", tt.ver, tt.directive, accepted, known, tt.wantAccepted, tt.wantKnown)
			}
		})
	}
}

func TestDefault(t *testing.T) {
	tests := []struct {
		name      string
		ver       version.ValkeyVersion
		config    string
		wantValue string
		wantOK    bool
	}{
		{name: "a config", ver: "9.2", config: "maxmemory-policy", wantValue: "noeviction", wantOK: true},
		{name: "names are matched case-insensitively", ver: "7.2", config: " SlowLog-Max-Len ", wantValue: "128", wantOK: true},
		{name: "an empty value", ver: "9.1", config: "notify-keyspace-events", wantValue: "", wantOK: true},
		{name: "a value of several words", ver: "8.0", config: "save", wantValue: "3600 1 300 100 60 10000", wantOK: true},
		{name: "an alias", ver: "9.2", config: "slave-read-only", wantValue: "yes", wantOK: true},
		{name: "an immutable config", ver: "9.2", config: "databases"},
		{name: "a protected config", ver: "9.2", config: "dir"},
		{name: "a config whose value depends on the host", ver: "9.2", config: "maxclients"},
		{name: "a deprecated name", ver: "9.2", config: "dynamic-hz"},
		{name: "a directive", ver: "9.2", config: "rename-command"},
		{name: "an unknown version", ver: "10.0", config: "maxmemory-policy"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			value, ok := Default(tt.ver, tt.config)
			if value != tt.wantValue || ok != tt.wantOK {
				t.Errorf("Default(%q, %q) = %q, %v, want %q, %v", tt.ver, tt.config, value, ok, tt.wantValue, tt.wantOK)
			}
		})
	}
}

func TestIsDeprecated(t *testing.T) {
	for _, tt := range []struct {
		ver    version.ValkeyVersion
		config string
		want   bool
	}{
		{"9.2", "dynamic-hz", true},
		{"9.2", "IO-Threads-Do-Reads", true},
		{"8.0", "dynamic-hz", false},
		{"9.2", "hz", false},
		{"10.0", "dynamic-hz", false},
	} {
		if got := IsDeprecated(tt.ver, tt.config); got != tt.want {
			t.Errorf("IsDeprecated(%q, %q) = %v, want %v", tt.ver, tt.config, got, tt.want)
		}
	}
}

func TestCanonical(t *testing.T) {
	for _, tt := range []struct {
		ver    version.ValkeyVersion
		config string
		want   string
	}{
		{"9.2", "slave-read-only", "replica-read-only"},
		{"9.2", "Slave-Priority", "replica-priority"},
		{"9.2", "replica-read-only", "replica-read-only"},
		{"9.2", "slowlog-max-len", "commandlog-slow-execution-max-len"},
		{"8.0", "slowlog-max-len", "slowlog-max-len"},
		{"7.2", "masterauth", "masterauth"},
		{"10.0", "slave-read-only", "slave-read-only"},
	} {
		if got := Canonical(tt.ver, tt.config); got != tt.want {
			t.Errorf("Canonical(%q, %q) = %q, want %q", tt.ver, tt.config, got, tt.want)
		}
	}
}

// Every version spec.version accepts has a list, so adding a version to the API without
// regenerating the table fails here instead of leaving the version unchecked.
func TestEverySupportedVersionHasNames(t *testing.T) {
	src, err := os.ReadFile("../../../api/rds/v1alpha1/valkey_types.go")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`(?m)^\s*// \+kubebuilder:validation:Enum=(.*)\n\s*Version string`).FindSubmatch(src)
	if m == nil {
		t.Fatal("no Enum marker on ValkeySpec.Version")
	}
	for _, v := range strings.Split(string(m[1]), ";") {
		v = strings.Trim(v, `"`)
		if _, known := Accepts(version.ValkeyVersion(v), "maxmemory"); !known {
			t.Errorf("no config names for Valkey %s; run hack/valkey-config-table.py", v)
		}
		// without defaults, removing any custom config would roll the pods
		if _, ok := Default(version.ValkeyVersion(v), "maxmemory"); !ok {
			t.Errorf("no config defaults for Valkey %s; run hack/valkey-config-table.py", v)
		}
	}
}
