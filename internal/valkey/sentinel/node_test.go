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

package sentinel

import (
	"context"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/chideat/valkey-operator/internal/builder/sentinelbuilder"
	"github.com/chideat/valkey-operator/pkg/types/user"
	vkcli "github.com/chideat/valkey-operator/pkg/valkey"
	"github.com/chideat/valkey-operator/pkg/version"
	"github.com/go-logr/logr"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
)

// newServedSentinelNode returns a sentinel node whose container is ready and that reaches
// the server s with password pw.
func newServedSentinelNode(t *testing.T, s *miniredis.Miniredis, pw string) *ValkeySentinelNode {
	t.Helper()
	port, err := strconv.Atoi(s.Port())
	if err != nil {
		t.Fatal(err)
	}
	password, err := user.NewPassword(&corev1.Secret{Data: map[string][]byte{user.PasswordSecretKey: []byte(pw)}})
	if err != nil {
		t.Fatal(err)
	}
	return &ValkeySentinelNode{
		Pod: corev1.Pod{
			Spec: corev1.PodSpec{Containers: []corev1.Container{{
				Name:  sentinelbuilder.SentinelContainerName,
				Ports: []corev1.ContainerPort{{Name: sentinelbuilder.SentinelContainerPortName, ContainerPort: int32(port)}},
			}}},
			Status: corev1.PodStatus{
				PodIPs: []corev1.PodIP{{IP: s.Host()}},
				ContainerStatuses: []corev1.ContainerStatus{{
					Name:    sentinelbuilder.SentinelContainerName,
					Started: ptr.To(true),
					State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{
						StartedAt: metav1.NewTime(time.Now().Add(-time.Minute)),
					}},
				}},
			},
		},
		localUser: &user.User{Password: password},
		logger:    logr.Discard(),
	}
}

// While the sentinel nodes roll to a new password, one that does not have it yet is reached
// as the local user, the one its pod runs with. That holds for a node without any password
// too, which answers AUTH with an error of its own instead of refusing the password.
func TestValkeySentinelNode_getConnect_PasswordFallback(t *testing.T) {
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

			n := newServedSentinelNode(t, s, "new")
			n.newUser, n.localUser = n.localUser, &user.User{}
			if tt.running != "" {
				n.localUser = newServedSentinelNode(t, s, tt.running).localUser
			}

			cli, err := n.getConnect(context.Background(), n)
			if err != nil {
				t.Fatalf("getConnect() error = %v, want none", err)
			}
			_ = cli.Close()
		})
	}
}

// Setup runs every command it is given and must return the error of each that failed,
// matching ValkeyNode.Setup, without echoing command arguments that may carry a password.
func TestValkeySentinelNode_Setup(t *testing.T) {
	tests := []struct {
		name      string
		cmds      [][]any
		wantErr   []string
		forbidErr []string
		wantSet   []string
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
			name:      "every failure is returned without command arguments",
			cmds:      [][]any{{"SET", "secret-pass"}, {"SET", "a", "1"}, {"OTHERCMD"}},
			wantErr:   []string{"SET", "OTHERCMD"},
			forbidErr: []string{"secret-pass"},
			wantSet:   []string{"a"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := miniredis.RunT(t)
			s.RequireAuth("pw")
			n := newServedSentinelNode(t, s, "pw")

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
			for _, forbid := range tt.forbidErr {
				if strings.Contains(err.Error(), forbid) {
					t.Errorf("Setup() error = %q, must not include %q", err, forbid)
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

// A sentinel node's INFO is loaded only once its container is ready. Until then, a node
// whose image tag tells no version has an unknown version, not a nil dereference:
// SafeVersion asks every node, including one that is still starting.
func TestValkeySentinelNode_CurrentVersion(t *testing.T) {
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
			n := &ValkeySentinelNode{
				Pod: corev1.Pod{Spec: corev1.PodSpec{Containers: []corev1.Container{
					{Name: sentinelbuilder.SentinelContainerName, Image: tt.image},
				}}},
				info: tt.info,
			}
			if got := n.CurrentVersion(); got != tt.want {
				t.Errorf("CurrentVersion() = %q, want %q", got, tt.want)
			}
		})
	}
}
