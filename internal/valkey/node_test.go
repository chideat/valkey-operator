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
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/chideat/valkey-operator/internal/builder"
	"github.com/chideat/valkey-operator/pkg/types/user"
	vkcli "github.com/chideat/valkey-operator/pkg/valkey"
	"github.com/chideat/valkey-operator/pkg/version"
	"github.com/go-logr/logr"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
)

// newServedNode returns a node whose container is ready and that reaches the server s as
// the user operator with password pw.
func newServedNode(t *testing.T, s *miniredis.Miniredis, pw string) *ValkeyNode {
	t.Helper()
	port, err := strconv.Atoi(s.Port())
	if err != nil {
		t.Fatal(err)
	}
	password, err := user.NewPassword(&corev1.Secret{Data: map[string][]byte{user.PasswordSecretKey: []byte(pw)}})
	if err != nil {
		t.Fatal(err)
	}
	return &ValkeyNode{
		Pod: corev1.Pod{
			Spec: corev1.PodSpec{Containers: []corev1.Container{{
				Name:  builder.ServerContainerName,
				Ports: []corev1.ContainerPort{{Name: builder.ServerContainerName, ContainerPort: int32(port)}},
			}}},
			Status: corev1.PodStatus{
				PodIPs: []corev1.PodIP{{IP: s.Host()}},
				ContainerStatuses: []corev1.ContainerStatus{{
					Name:    builder.ServerContainerName,
					Started: ptr.To(true),
					State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{
						StartedAt: metav1.NewTime(time.Now().Add(-time.Minute)),
					}},
				}},
			},
		},
		localUser: &user.User{Name: "operator", Password: password},
		logger:    logr.Discard(),
	}
}

// A node that does not have the new password yet is reached as the local user, the one its
// pod runs with. That holds for a node without any password too, which answers AUTH with an
// error of its own instead of refusing the password.
func TestValkeyNode_getValkeyConnect_PasswordFallback(t *testing.T) {
	tests := []struct {
		name    string
		running string // the password the node runs with, none if empty
	}{
		{name: "the node has no password"},
		{name: "the node has another password", running: "old"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := miniredis.RunT(t)
			s.RequireAuth(tt.running)

			n := newServedNode(t, s, "new")
			n.newUser = &user.User{Name: user.DefaultUserName, Password: n.localUser.Password}
			n.localUser = &user.User{Name: user.DefaultUserName}
			if tt.running != "" {
				n.localUser.Password = newServedNode(t, s, tt.running).localUser.Password
			}

			cli, err := n.getValkeyConnect(context.Background(), n)
			if err != nil {
				t.Fatalf("getValkeyConnect() error = %v, want none", err)
			}
			_ = cli.Close()
		})
	}
}

// Setup runs every command it is given and must return the error of each that failed. It
// returned only the last command's error, so the update-config actors took a refused
// CONFIG SET followed by an accepted one as applied: the refused value stayed in the
// ConfigMap, and the pod crashed on it at its next restart.
func TestValkeyNode_Setup(t *testing.T) {
	tests := []struct {
		name    string
		cmds    [][]any
		wantErr []string
		wantSet []string
	}{
		{
			name:    "every command succeeds",
			cmds:    [][]any{{"SET", "a", "1"}, {"SET", "b", "2"}},
			wantSet: []string{"a", "b"},
		},
		{
			name:    "a failed command before an accepted one",
			cmds:    [][]any{{"SET", "a", "1"}, {"NOSUCHCMD"}, {"SET", "b", "2"}},
			wantErr: []string{"NOSUCHCMD"},
			wantSet: []string{"a", "b"},
		},
		{
			name:    "the last command fails",
			cmds:    [][]any{{"SET", "a", "1"}, {"NOSUCHCMD"}},
			wantErr: []string{"NOSUCHCMD"},
			wantSet: []string{"a"},
		},
		{
			name:    "every failure is returned",
			cmds:    [][]any{{"NOSUCHCMD"}, {"SET", "a", "1"}, {"OTHERCMD"}},
			wantErr: []string{"NOSUCHCMD", "OTHERCMD"},
			wantSet: []string{"a"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := miniredis.RunT(t)
			s.RequireUserAuth("operator", "pw")
			n := newServedNode(t, s, "pw")

			err := n.Setup(context.Background(), tt.cmds...)
			if len(tt.wantErr) == 0 && err != nil {
				t.Fatalf("Setup() error = %v, want none", err)
			}
			if len(tt.wantErr) > 0 && err == nil {
				t.Fatalf("Setup() error = nil, want one naming %v", tt.wantErr)
			}
			for _, want := range tt.wantErr {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("Setup() error = %q, want it to name %s", err, want)
				}
			}
			// a failure does not stop the commands after it
			for _, key := range tt.wantSet {
				if !s.Exists(key) {
					t.Errorf("key %s was not set", key)
				}
			}
		})
	}
}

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
