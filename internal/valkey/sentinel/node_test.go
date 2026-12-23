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
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/chideat/valkey-operator/internal/builder/sentinelbuilder"
	"github.com/chideat/valkey-operator/pkg/types/user"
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
