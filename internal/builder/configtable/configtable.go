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

// Package configtable knows which directives the config file of each supported Valkey
// version accepts. A directive the server does not know stops it at startup ("Bad
// directive or wrong number of arguments"), so a custom config can be checked against it
// before it reaches a ConfigMap. names_generated.go is written by
// hack/valkey-config-table.py from src/config.c of each version.
package configtable

import (
	"strings"

	"github.com/chideat/valkey-operator/pkg/version"
)

var nameSets = func() map[version.ValkeyVersion]map[string]struct{} {
	sets := make(map[version.ValkeyVersion]map[string]struct{}, len(names))
	for v, list := range names {
		set := make(map[string]struct{}, len(list))
		for _, name := range list {
			set[name] = struct{}{}
		}
		sets[version.ValkeyVersion(v)] = set
	}
	return sets
}()

// Accepts reports whether the config file of Valkey ver accepts the directive name; Valkey
// matches names case-insensitively. known is false when the table has no list for ver, an
// unknown or a newer version, and accepted is then meaningless.
func Accepts(ver version.ValkeyVersion, name string) (accepted, known bool) {
	set, known := nameSets[ver]
	if !known {
		return false, false
	}
	_, accepted = set[strings.ToLower(strings.TrimSpace(name))]
	return accepted, true
}
