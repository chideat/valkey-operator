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

package monitor

import (
	"context"
	"strconv"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/alicebob/miniredis/v2/server"
	"github.com/chideat/valkey-operator/api/v1alpha1"
	"github.com/chideat/valkey-operator/pkg/kubernetes/clientset/mocks"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
)

// While spec.sentinel.access.defaultPasswordSecret changes, the sentinel nodes still run
// with what was set before, so the monitor has to reach them with the previous password.
// The first password was the case it missed: a node without one answers AUTH with an error
// of its own, the node was dropped, and without a usable sentinel node the reconcile never
// got to the step that gives the sentinel nodes the password.
func TestNewSentinelMonitor_PasswordFallback(t *testing.T) {
	tests := []struct {
		name      string
		running   string // the password the sentinel node runs with, none if empty
		secret    string
		oldSecret string
	}{
		{name: "the first password is set", secret: "new"},
		{name: "the password is changed", running: "old-pw", secret: "new", oldSecret: "old"},
		{name: "the password is removed", running: "old-pw", oldSecret: "old"},
		{name: "the node already has the new password", running: "new-pw", secret: "new", oldSecret: "old"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()

			s := miniredis.RunT(t)
			s.RequireAuth(tt.running)
			// miniredis has no server section in its INFO
			s.Server().SetPreHook(func(c *server.Peer, cmd string, args ...string) bool {
				if cmd != "INFO" {
					return false
				}
				c.WriteBulk("# Server\r\nvalkey_version:9.2.2\r\n")
				return true
			})
			port, err := strconv.ParseInt(s.Port(), 10, 32)
			require.NoError(t, err)

			clientMock := &mocks.ClientSet{}
			for _, name := range []string{"old", "new"} {
				clientMock.On("GetSecret", ctx, "default", name).Return(&corev1.Secret{
					Data: map[string][]byte{"password": []byte(name + "-pw")},
				}, nil).Maybe()
			}

			inst := newFakeInstance(nil, nil)
			inst.Definition().Status.Monitor = v1alpha1.MonitorStatus{
				Policy:            v1alpha1.SentinelFailoverPolicy,
				PasswordSecret:    tt.secret,
				OldPasswordSecret: tt.oldSecret,
				Nodes:             []v1alpha1.SentinelMonitorNode{{IP: s.Host(), Port: int32(port)}},
			}

			mon, err := NewSentinelMonitor(ctx, clientMock, inst)
			require.NoError(t, err)
			assert.Len(t, mon.nodes, 1, "the sentinel node must be usable")
		})
	}
}
