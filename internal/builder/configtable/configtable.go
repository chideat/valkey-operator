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

// Package configtable knows, for each supported Valkey version, which directives its config
// file accepts and the default value of each config. A directive the server does not know
// stops it at startup ("Bad directive or wrong number of arguments"), so a custom config can
// be checked against it before it reaches a ConfigMap; and a config removed from the file
// can be given its default on a running server. hack/valkey-config-table.py writes
// names_generated.go from src/config.c of each version and defaults_generated.go from a
// fresh server of each version.
package configtable

import (
	"strings"

	"github.com/chideat/valkey-operator/pkg/version"
)

var (
	nameSets       = toSets(names)
	deprecatedSets = toSets(deprecated)
)

func toSets(lists map[string][]string) map[version.ValkeyVersion]map[string]struct{} {
	sets := make(map[version.ValkeyVersion]map[string]struct{}, len(lists))
	for v, list := range lists {
		set := make(map[string]struct{}, len(list))
		for _, name := range list {
			set[name] = struct{}{}
		}
		sets[version.ValkeyVersion(v)] = set
	}
	return sets
}

func normalize(name string) string {
	return strings.ToLower(strings.TrimSpace(name))
}

// Accepts reports whether the config file of Valkey ver accepts the directive name; Valkey
// matches names case-insensitively. known is false when the table has no list for ver, an
// unknown or a newer version, and accepted is then meaningless.
func Accepts(ver version.ValkeyVersion, name string) (accepted, known bool) {
	set, known := nameSets[ver]
	if !known {
		return false, false
	}
	_, accepted = set[normalize(name)]
	return accepted, true
}

// IsDeprecated reports whether the config file of Valkey ver accepts name only to ignore it.
func IsDeprecated(ver version.ValkeyVersion, name string) bool {
	_, ok := deprecatedSets[ver][normalize(name)]
	return ok
}

// Canonical returns the name that name stands for in Valkey ver when it is an alias, such as
// replica-read-only for slave-read-only, and name itself otherwise, lowercased.
func Canonical(ver version.ValkeyVersion, name string) string {
	name = normalize(name)
	if canonical, ok := aliases[string(ver)][name]; ok {
		return canonical
	}
	return name
}

// Default returns the value of a config on a fresh server of Valkey ver, in the form CONFIG
// SET accepts. ok is false when the table has no defaults for ver, or none for name: the
// config is immutable or protected, its value depends on the host (maxclients), or it is
// no config at all.
func Default(ver version.ValkeyVersion, name string) (value string, ok bool) {
	value, ok = defaults[string(ver)][normalize(name)]
	return value, ok
}
