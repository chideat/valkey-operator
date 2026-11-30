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

package node

import (
	"context"
	"strings"
	"testing"
)

func TestValidateACLPasswordRules(t *testing.T) {
	const hash = "9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08"

	valid := [][]string{
		nil,
		{},
		{">Str0ng!Passw0rd"},
		{"#" + hash},
		{">Str0ng!Passw0rd", "#" + hash},
	}
	for _, rules := range valid {
		if err := validateACLPasswordRules(rules); err != nil {
			t.Errorf("validateACLPasswordRules(%v) unexpected error: %v", rules, err)
		}
	}

	invalid := []struct {
		name  string
		rules []string
	}{
		{name: "empty string", rules: []string{""}},
		{name: "bare >", rules: []string{">"}},
		{name: "bare #", rules: []string{"#"}},
		{name: "raw plaintext", rules: []string{"Str0ng!Passw0rd"}},
		{name: "acl modifier", rules: []string{"nopass"}},
		{name: "second element invalid", rules: []string{"#" + hash, "raw"}},
	}
	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			n := &ValkeyNode{}
			_, err := n.SetACLUser(context.Background(), "app", tc.rules, "+@all ~*")
			if err == nil {
				t.Fatalf("SetACLUser(%v) expected error, got nil", tc.rules)
			}
			// Never leak a potentially plaintext input in the error message.
			if tc.name == "raw plaintext" && strings.Contains(err.Error(), "Str0ng!Passw0rd") {
				t.Errorf("error message leaked password: %v", err)
			}
		})
	}
}
