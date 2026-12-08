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

	"github.com/chideat/valkey-operator/internal/builder"
	vkcli "github.com/chideat/valkey-operator/pkg/valkey"
	"github.com/chideat/valkey-operator/pkg/version"
	corev1 "k8s.io/api/core/v1"
)

// A node's INFO is loaded only once its container is ready. Until then, a node whose
// image tag tells no version has an unknown version, not a nil dereference: SafeVersion
// asks every node, including one that is still starting.
func TestValkeyNode_CurrentVersion(t *testing.T) {
	const digest = "valkey/valkey@sha256:0000000000000000000000000000000000000000000000000000000000000000"
	tests := []struct {
		name  string
		image string
		info  *vkcli.NodeInfo
		want  version.ValkeyVersion
	}{
		{name: "from the image tag", image: "valkey/valkey:9.1", want: "9.1"},
		{name: "from INFO", image: digest, info: &vkcli.NodeInfo{Version: "9.1.4"}, want: "9.1"},
		{name: "INFO not loaded yet", image: digest, want: version.ValkeyVersionUnknown},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			n := &ValkeyNode{
				Pod: corev1.Pod{Spec: corev1.PodSpec{Containers: []corev1.Container{
					{Name: builder.ServerContainerName, Image: tt.image},
				}}},
				info: tt.info,
			}
			if got := n.CurrentVersion(); got != tt.want {
				t.Errorf("CurrentVersion() = %q, want %q", got, tt.want)
			}
		})
	}
}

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

// A user is applied with one ACL SETUSER, so that Valkey takes all of it or none of it, and
// keeps the subscribers of channels the rules still allow.
func TestACLSetUserCommand(t *testing.T) {
	tests := []struct {
		name      string
		passwords []string
		rules     string
		want      []any
	}{
		{
			name:      "passwords and rules",
			passwords: []string{">secret", "#5e884898da28047151d0e56f8dc6292773603d0d6aabbdd62a11ef721d1542d8"},
			rules:     "+@all -acl ~* &*",
			want: []any{"ACL", "SETUSER", "app", "reset",
				">secret", "#5e884898da28047151d0e56f8dc6292773603d0d6aabbdd62a11ef721d1542d8",
				"+@all", "-acl", "~*", "&*", "on"},
		},
		{
			name:  "no password",
			rules: "+get ~app:*",
			want:  []any{"ACL", "SETUSER", "app", "reset", "nopass", "+get", "~app:*", "on"},
		},
		{
			name:      "extra spaces between rules make no empty rule",
			passwords: []string{">secret"},
			rules:     " +get  ~app:* db=2 ",
			want:      []any{"ACL", "SETUSER", "app", "reset", ">secret", "+get", "~app:*", "db=2", "on"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := aclSetUserCommand("app", tt.passwords, tt.rules)
			if len(got) != len(tt.want) {
				t.Fatalf("aclSetUserCommand() = %v, want %v", got, tt.want)
			}
			for i := range got {
				if got[i] != tt.want[i] {
					t.Fatalf("aclSetUserCommand() = %v, want %v", got, tt.want)
				}
			}
		})
	}
}
