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
	"fmt"
	"strconv"
	"strings"
	"testing"

	"github.com/chideat/valkey-operator/api/core"
	"github.com/chideat/valkey-operator/api/v1alpha1"
	"github.com/chideat/valkey-operator/internal/testutil"
	"github.com/chideat/valkey-operator/pkg/types/user"
	vkcli "github.com/chideat/valkey-operator/pkg/valkey"
	"github.com/stretchr/testify/assert"
	"k8s.io/utils/ptr"
)

// fakeQuorumClient is a sentinel node with the master 10.0.0.1 and the given quorum, or without a
// master if that is 0. It keeps the commands that change something.
type fakeQuorumClient struct {
	vkcli.ValkeyClient
	quorum int
	setErr error
	got    []string
}

func (f *fakeQuorumClient) keep(cmd ...any) {
	f.got = append(f.got, strings.TrimSpace(fmt.Sprintln(cmd...)))
}

func (f *fakeQuorumClient) Do(_ context.Context, cmd string, args ...any) (any, error) {
	if args[0] != "MASTER" {
		f.keep(append([]any{cmd}, args...)...)
		if args[0] == "SET" && f.setErr == nil {
			f.quorum = args[3].(int)
		}
		return nil, f.setErr
	}
	if f.quorum == 0 {
		return nil, errors.New("ERR No such master with that name")
	}
	var reply []any
	for _, v := range []string{"ip", "10.0.0.1", "port", "6379", "flags", "master", "quorum", strconv.Itoa(f.quorum),
		"down-after-milliseconds", "30000", "failover-timeout", "180000", "parallel-syncs", "1"} {
		reply = append(reply, []byte(v))
	}
	return reply, nil
}

func (f *fakeQuorumClient) Pipeline(_ context.Context, cmds [][]any) ([]vkcli.PipelineResult, error) {
	for _, cmd := range cmds {
		f.keep(cmd...)
	}
	return make([]vkcli.PipelineResult, len(cmds)), nil
}

// newQuorumMonitor is the monitor of an instance with that many sentinel nodes, of which it has
// reached the given ones.
func newQuorumMonitor(sentinels int, quorum *int32, reached ...*fakeQuorumClient) *SentinelMonitor {
	inst := newFakeInstance(nil, nil).WithUsers(&user.User{Name: "operator", Role: user.RoleOperator, Password: &user.Password{}})
	inst.Definition().Spec.Sentinel = &v1alpha1.SentinelSettings{Quorum: quorum}
	inst.Definition().Status.Monitor.Nodes = make([]v1alpha1.SentinelMonitorNode, sentinels)
	mon := &SentinelMonitor{failover: inst, groupName: "mymaster"}
	for _, client := range reached {
		mon.nodes = append(mon.nodes, &SentinelNode{client: client})
	}
	return mon
}

// The quorum was the majority of the sentinel nodes the operator had reached. The names of new
// sentinel pods resolve one after another, so the first of three nodes got a quorum of 1, and a
// node that already had the right one was registered again with 1 when it was reached alone.
func TestMonitorUsesTheMajorityOfAllSentinelNodes(t *testing.T) {
	tests := []struct {
		name      string
		sentinels int
		set       *int32
		reached   []*fakeQuorumClient
		want      string // the quorum the nodes are registered with, "" if they are left as they are
	}{
		{name: "one of three", sentinels: 3, reached: []*fakeQuorumClient{{}}, want: "2"},
		{name: "all three", sentinels: 3, reached: []*fakeQuorumClient{{}, {}, {}}, want: "2"},
		{name: "three of five", sentinels: 5, reached: []*fakeQuorumClient{{}, {}, {}}, want: "3"},
		{name: "one of three that has the right quorum", sentinels: 3, reached: []*fakeQuorumClient{{quorum: 2}}},
		{name: "one that is set", sentinels: 3, set: ptr.To[int32](3), reached: []*fakeQuorumClient{{}}, want: "3"},
		{name: "a set 1", sentinels: 3, set: ptr.To[int32](1), reached: []*fakeQuorumClient{{}, {}, {}}, want: "1"},
		{name: "a set 0, which Valkey refuses, counts as not set", sentinels: 3, set: ptr.To[int32](0), reached: []*fakeQuorumClient{{}}, want: "2"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mon := newQuorumMonitor(tt.sentinels, tt.set, tt.reached...)
			err := mon.Monitor(context.Background(), testutil.NewFakeValkeyNode("node", "10.0.0.1", 6379, core.NodeRoleMaster))
			assert.NoError(t, err)
			for _, node := range tt.reached {
				if tt.want == "" {
					assert.Empty(t, node.got)
				} else {
					assert.Contains(t, node.got, "SENTINEL MONITOR mymaster 10.0.0.1 6379 "+tt.want)
				}
			}
		})
	}
}

// Nothing looked at the quorum of a running instance: not at one that was registered with 1, and
// not at a spec.sentinel.quorum that was changed.
func TestUpdateConfigCorrectsTheQuorum(t *testing.T) {
	const two, three = "SENTINEL SET mymaster quorum 2", "SENTINEL SET mymaster quorum 3"
	refused := errors.New("NOPERM this user has no permissions to run the 'sentinel|set' command")
	tests := []struct {
		name    string
		set     *int32
		reached []*fakeQuorumClient
		want    [][]string
	}{
		{name: "one node has 1", reached: []*fakeQuorumClient{{quorum: 2}, {quorum: 1}, {quorum: 2}}, want: [][]string{nil, {two}, nil}},
		{name: "only the one with 1 is reached", reached: []*fakeQuorumClient{{quorum: 1}}, want: [][]string{{two}}},
		{name: "only one with the right quorum is reached", reached: []*fakeQuorumClient{{quorum: 2}}, want: [][]string{nil}},
		{name: "another one is set", set: ptr.To[int32](3), reached: []*fakeQuorumClient{{quorum: 2}, {quorum: 3}}, want: [][]string{{three}, nil}},
		{name: "a node without a master", reached: []*fakeQuorumClient{{}, {quorum: 1}}, want: [][]string{nil, {two}}},
		{name: "a node that refuses it holds up neither the others nor the pass",
			reached: []*fakeQuorumClient{{quorum: 1, setErr: refused}, {quorum: 1}}, want: [][]string{{two}, {two}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mon := newQuorumMonitor(3, tt.set, tt.reached...)
			assert.NoError(t, mon.UpdateConfig(context.Background(), nil))
			for i, node := range tt.reached {
				assert.Equal(t, tt.want[i], node.got, "node %d", i)
			}

			// the next pass finds nothing to do, except for the node that refused
			assert.NoError(t, mon.UpdateConfig(context.Background(), nil))
			for i, node := range tt.reached {
				if node.setErr == nil {
					assert.Equal(t, tt.want[i], node.got, "node %d in the next pass", i)
				}
			}
		})
	}
}
