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
	"errors"
	"strconv"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/alicebob/miniredis/v2/server"
	"github.com/chideat/valkey-operator/api/core"
	"github.com/chideat/valkey-operator/api/v1alpha1"
	"github.com/chideat/valkey-operator/internal/testutil"
	"github.com/chideat/valkey-operator/pkg/kubernetes/clientset/mocks"
	"github.com/chideat/valkey-operator/pkg/types"
	vkcli "github.com/chideat/valkey-operator/pkg/valkey"
	"github.com/chideat/valkey-operator/pkg/version"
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

// fakeMasterClient answers SENTINEL MASTER like a sentinel node with the given master.
type fakeMasterClient struct {
	vkcli.ValkeyClient
	ip, flags string
	epoch     int
	err       error
}

func (f *fakeMasterClient) Do(context.Context, string, ...any) (any, error) {
	if f.err != nil {
		return nil, f.err
	}
	var reply []any
	for _, v := range []string{"ip", f.ip, "port", "6379", "flags", f.flags, "config-epoch", strconv.Itoa(f.epoch)} {
		reply = append(reply, []byte(v))
	}
	return reply, nil
}

// Sentinel nodes that were registered with different masters keep them: a sentinel node takes
// over another master only with a higher config epoch, and all of them have the same. The
// operator must see that. It must not see it while a failover is spread, or it would register
// the nodes that already have the new master with the old one.
func TestMultipleMaster(t *testing.T) {
	const first, second = "10.0.0.1", "10.0.0.2"
	master := func(ip string, epoch int) *fakeMasterClient {
		return &fakeMasterClient{ip: ip, flags: "master", epoch: epoch}
	}
	noMaster := &fakeMasterClient{err: errors.New("ERR No such master with that name")}
	tests := []struct {
		name    string
		nodes   []*fakeMasterClient
		want    bool
		wantErr error
	}{
		{name: "one master", nodes: []*fakeMasterClient{master(first, 0), master(first, 0), master(first, 0)}},
		{name: "one master, and a node that does not know its epoch yet", nodes: []*fakeMasterClient{master(first, 4), master(first, 0)}},
		{name: "a new instance registered with two masters", want: true,
			nodes: []*fakeMasterClient{master(first, 0), master(first, 0), master(second, 0)}},
		{name: "two masters after a failover", want: true,
			nodes: []*fakeMasterClient{master(first, 4), master(first, 4), master(second, 4)}},
		{name: "a failover reached one node first", nodes: []*fakeMasterClient{master(first, 4), master(first, 4), master(second, 5)}},
		{name: "a failover reached all nodes but one", nodes: []*fakeMasterClient{master(second, 5), master(first, 4), master(second, 5)}},
		{name: "a node that is behind does not hide two masters", want: true,
			nodes: []*fakeMasterClient{master(first, 0), master(first, 4), master(second, 4)}},
		{name: "a node without a master", nodes: []*fakeMasterClient{noMaster, master(first, 0), master(first, 0)}},
		{name: "a node that is failing over", wantErr: ErrDoFailover,
			nodes: []*fakeMasterClient{master(first, 0), {ip: second, flags: "s_down,o_down,master,failover_in_progress"}}},
		{name: "a node that does not answer", wantErr: assert.AnError,
			nodes: []*fakeMasterClient{master(first, 0), master(second, 0), {err: assert.AnError}}},
		{name: "no node", wantErr: ErrNoUseableNode},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mon := &SentinelMonitor{groupName: "mymaster"}
			for _, client := range tt.nodes {
				mon.nodes = append(mon.nodes, &SentinelNode{client: client})
			}
			got, err := mon.MultipleMaster(context.Background())
			assert.ErrorIs(t, err, tt.wantErr)
			assert.Equal(t, tt.want, got)
		})
	}
}

// When sentinel nodes split without a majority, masterPicking previously checked `versions > 0`,
// which was always true after the first node and made the most-data selection unreachable.
func TestMasterPicking(t *testing.T) {
	const firstIP, secondIP = "10.0.0.1", "10.0.0.2"
	mnode := func(ip string) *vkcli.SentinelMonitorNode {
		return &vkcli.SentinelMonitorNode{IP: ip, Port: "6379", Flags: "master"}
	}
	vnode := func(name, ip string, ver version.ValkeyVersion, dbsize, uptime int64) *testutil.FakeValkeyNode {
		return testutil.NewFakeValkeyNode(name, ip, 6379, core.NodeRoleMaster).
			WithVersion(ver).
			WithInfo(vkcli.NodeInfo{Dbsize: dbsize, UptimeInSeconds: uptime}).
			WithConfig(map[string]string{"replica-priority": "100"})
	}

	tests := []struct {
		name   string
		nodes  []types.ValkeyNode
		mnodes []*vkcli.SentinelMonitorNode
		wantIP string
	}{
		{
			name: "same version prefers the primary with data over an empty primary listed first",
			nodes: []types.ValkeyNode{
				vnode("empty", firstIP, "9.2", 0, 200),
				vnode("full", secondIP, "9.2", 1000, 50),
			},
			mnodes: []*vkcli.SentinelMonitorNode{mnode(firstIP), mnode(secondIP)},
			wantIP: secondIP,
		},
		{
			name: "same version and equal data prefers the longer-running primary",
			nodes: []types.ValkeyNode{
				vnode("newer", firstIP, "9.2", 1000, 30),
				vnode("older", secondIP, "9.2", 1000, 300),
			},
			mnodes: []*vkcli.SentinelMonitorNode{mnode(firstIP), mnode(secondIP)},
			wantIP: secondIP,
		},
		{
			name: "same version and both empty still picks the longer-running primary",
			nodes: []types.ValkeyNode{
				vnode("newer", firstIP, "9.2", 0, 30),
				vnode("older", secondIP, "9.2", 0, 300),
			},
			mnodes: []*vkcli.SentinelMonitorNode{mnode(firstIP), mnode(secondIP)},
			wantIP: secondIP,
		},
		{
			name: "different versions prefers the newer version during an upgrade",
			nodes: []types.ValkeyNode{
				vnode("old", firstIP, "8.1", 1000, 300),
				vnode("new", secondIP, "9.2", 1000, 30),
			},
			mnodes: []*vkcli.SentinelMonitorNode{mnode(firstIP), mnode(secondIP)},
			wantIP: secondIP,
		},
		{
			name: "no matching ready master returns nil",
			nodes: []types.ValkeyNode{
				vnode("stopping", firstIP, "9.2", 1000, 300).WithConfig(map[string]string{"replica-priority": "0"}),
			},
			mnodes: []*vkcli.SentinelMonitorNode{mnode(firstIP)},
			wantIP: "",
		},
	}

	mon := &SentinelMonitor{}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			inst := testutil.NewFakeFailoverInstance(&v1alpha1.Failover{}).WithNodes(tt.nodes...)
			got := mon.masterPicking(context.Background(), inst, tt.mnodes)
			if tt.wantIP == "" {
				assert.Nil(t, got)
			} else {
				require.NotNil(t, got)
				assert.Equal(t, tt.wantIP, got.IP)
			}
		})
	}
}
