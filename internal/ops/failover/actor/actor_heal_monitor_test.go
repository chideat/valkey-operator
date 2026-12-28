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

package actor

import (
	"context"
	"testing"

	"github.com/chideat/valkey-operator/api/core"
	"github.com/chideat/valkey-operator/api/v1alpha1"
	"github.com/chideat/valkey-operator/internal/actor"
	ops "github.com/chideat/valkey-operator/internal/ops/failover"
	"github.com/chideat/valkey-operator/internal/testutil"
	"github.com/chideat/valkey-operator/internal/valkey/failover/monitor"
	"github.com/chideat/valkey-operator/pkg/types"
	vkcli "github.com/chideat/valkey-operator/pkg/valkey"
	"github.com/go-logr/logr"
	"github.com/stretchr/testify/assert"
)

// fakeHealNode is a minimal ValkeyNode. The no-candidate path only exercises IsReady/Refresh
// (candidatePicker skips a not-ready node before touching anything else), so the embedded nil
// interface is never called.
type fakeHealNode struct {
	types.ValkeyNode
	ready bool
}

func (f *fakeHealNode) IsReady() bool                 { return f.ready }
func (f *fakeHealNode) Refresh(context.Context) error { return nil }

// fakeHealMonitor reports "no master" with no replicas — the all-Pending state.
type fakeHealMonitor struct {
	types.FailoverMonitor
}

func (fakeHealMonitor) Master(context.Context, ...bool) (*vkcli.SentinelMonitorNode, error) {
	return nil, monitor.ErrNoMaster
}
func (fakeHealMonitor) Inited(context.Context) (bool, error) { return false, nil }
func (fakeHealMonitor) Replicas(context.Context) ([]*vkcli.SentinelMonitorNode, error) {
	return nil, nil
}

type fakeHealInst struct {
	types.FailoverInstance
	nodes []types.ValkeyNode
}

func (f *fakeHealInst) Logger() logr.Logger            { return logr.Discard() }
func (f *fakeHealInst) Nodes() []types.ValkeyNode      { return f.nodes }
func (f *fakeHealInst) Monitor() types.FailoverMonitor { return fakeHealMonitor{} }

// TestHealMonitorEnsuresResourcesWhenNoCandidate covers the Pending-recovery fix: when every
// valkey node is not-ready (e.g. all Pending after an oversized-resource create) there is no
// usable master candidate, and HealMonitor must fall through to EnsureResource — so a later
// resource downscale reaches the StatefulSet template (Parallel pod management then reschedules
// the Pending pods) — instead of idle-Requeue looping forever.
func TestHealMonitorEnsuresResourcesWhenNoCandidate(t *testing.T) {
	notReady := func(n int) []types.ValkeyNode {
		nodes := make([]types.ValkeyNode, n)
		for i := range nodes {
			nodes[i] = &fakeHealNode{ready: false}
		}
		return nodes
	}
	tests := []struct {
		name  string
		nodes []types.ValkeyNode
	}{
		{name: "no nodes yet (statefulset just created)", nodes: nil},
		{name: "all nodes pending / not-ready", nodes: notReady(2)},
	}
	a := &actorHealMaster{logger: logr.Discard()}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			inst := &fakeHealInst{nodes: tt.nodes}
			res := a.Do(context.Background(), inst)
			if got := res.NextCommand(); got != ops.CommandEnsureResource {
				t.Fatalf("Do() command = %v, want CommandEnsureResource", got)
			}
		})
	}
}

// The picker's comparators returned 1 for "greater or equal", which sorts ascending: it
// chose the node with the least data, and with no data the shortest uptime, the opposite
// of what it is meant to prefer.
func TestCandidatePickerPrefersMostDataThenLongestUptime(t *testing.T) {
	node := func(name string, role core.NodeRole, dbsize, uptime int64) *testutil.FakeValkeyNode {
		return testutil.NewFakeValkeyNode(name, "10.0.0.1", 6379, role).
			WithInfo(vkcli.NodeInfo{Dbsize: dbsize, UptimeInSeconds: uptime})
	}
	tests := []struct {
		name  string
		nodes []types.ValkeyNode
		want  string
	}{
		{name: "the primary with the most data",
			nodes: []types.ValkeyNode{node("small", core.NodeRoleMaster, 10, 900), node("large", core.NodeRoleMaster, 1000, 5)},
			want:  "large"},
		{name: "the replica with the most data when no primary has any",
			nodes: []types.ValkeyNode{node("small", core.NodeRoleReplica, 10, 900), node("empty", core.NodeRoleMaster, 0, 900), node("large", core.NodeRoleReplica, 1000, 5)},
			want:  "large"},
		{name: "the longest uptime when no node has data",
			nodes: []types.ValkeyNode{node("young", core.NodeRoleMaster, 0, 5), node("old", core.NodeRoleReplica, 0, 900)},
			want:  "old"},
	}
	a := &actorHealMaster{logger: logr.Discard()}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			name := "<nil>"
			if got := a.candidatePicker(context.Background(), tt.nodes); got != nil {
				name = got.GetName()
			}
			if name != tt.want {
				t.Errorf("candidatePicker() = %s, want %s", name, tt.want)
			}
		})
	}
}

// A node whose preStop hook has set replica-priority 0 is stopping, and the picker leaves it
// out. With a node without data as the only other choice it registered that one, and the
// operator then made the stopping node, which had all the data, its replica.
func TestCandidatePickerTakesAStoppingNodeWhenItAloneHasData(t *testing.T) {
	node := func(name string, role core.NodeRole, dbsize int64, priority string) *testutil.FakeValkeyNode {
		return testutil.NewFakeValkeyNode(name, "10.0.0.1", 6379, role).
			WithInfo(vkcli.NodeInfo{Dbsize: dbsize, UptimeInSeconds: 60}).
			WithConfig(map[string]string{"replica-priority": priority})
	}
	tests := []struct {
		name  string
		nodes []types.ValkeyNode
		want  string
	}{
		{name: "the stopping primary when the other node has no data",
			nodes: []types.ValkeyNode{node("empty", core.NodeRoleMaster, 0, "101"), node("stopping", core.NodeRoleMaster, 1000, "0")},
			want:  "stopping"},
		{name: "the stopping node with the most data",
			nodes: []types.ValkeyNode{node("empty", core.NodeRoleMaster, 0, "101"), node("less", core.NodeRoleMaster, 10, "0"), node("more", core.NodeRoleReplica, 1000, "0")},
			want:  "more"},
		{name: "the node that stays when it has data too",
			nodes: []types.ValkeyNode{node("stays", core.NodeRoleReplica, 10, "101"), node("stopping", core.NodeRoleMaster, 1000, "0")},
			want:  "stays"},
		{name: "the node that stays when no node has data",
			nodes: []types.ValkeyNode{node("stays", core.NodeRoleMaster, 0, "101"), node("stopping", core.NodeRoleMaster, 0, "0")},
			want:  "stays"},
		{name: "no node when only a stopping one is there",
			nodes: []types.ValkeyNode{node("stopping", core.NodeRoleMaster, 1000, "0")},
			want:  "<nil>"},
	}
	a := &actorHealMaster{logger: logr.Discard()}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			name := "<nil>"
			if got := a.candidatePicker(context.Background(), tt.nodes); got != nil {
				name = got.GetName()
			}
			assert.Equal(t, tt.want, name)
		})
	}
}

// fakeHealSentinel is a monitor whose sentinel nodes agree on a primary. With multiple set only the
// majority of them does, and another one has a different primary.
type fakeHealSentinel struct {
	types.FailoverMonitor
	master      *vkcli.SentinelMonitorNode
	multiple    bool
	multipleErr error
	monitorErr  error
	monitored   []string
}

func (f *fakeHealSentinel) Master(context.Context, ...bool) (*vkcli.SentinelMonitorNode, error) {
	return f.master, nil
}
func (f *fakeHealSentinel) Inited(context.Context) (bool, error) { return true, nil }
func (f *fakeHealSentinel) Replicas(context.Context) ([]*vkcli.SentinelMonitorNode, error) {
	return nil, nil
}
func (f *fakeHealSentinel) MultipleMaster(context.Context) (bool, error) {
	return f.multiple, f.multipleErr
}
func (f *fakeHealSentinel) Monitor(_ context.Context, node types.ValkeyNode) error {
	f.monitored = append(f.monitored, node.GetName())
	return f.monitorErr
}

// healNode is a ready data node; master is the address it replicates from, "" for none.
func healNode(name, ip string, role core.NodeRole, dbsize int64, priority, master string) *testutil.FakeValkeyNode {
	node := testutil.NewFakeValkeyNode(name, ip, 6379, role).
		WithInfo(vkcli.NodeInfo{Dbsize: dbsize}).
		WithConfig(map[string]string{"replica-priority": priority})
	if master != "" {
		node.WithMaster(master, "6379")
	}
	return node
}

// While the primary the sentinel nodes know is stopping, the actor did nothing. A node that had
// started without finding the primary stayed a primary without data, the stopping one found no
// replica to hand over to, and its data was gone with it.
func TestHealMonitorBindsANodeWithoutDataToTheStoppingPrimary(t *testing.T) {
	const primaryIP, otherIP = "10.0.0.1", "10.0.0.2"
	tests := []struct {
		name    string
		primary *testutil.FakeValkeyNode
		other   *testutil.FakeValkeyNode
		want    []string
	}{
		{name: "a primary without data is bound to it",
			primary: healNode("stopping", primaryIP, core.NodeRoleMaster, 1000, "0", ""),
			other:   healNode("empty", otherIP, core.NodeRoleMaster, 0, "101", ""),
			want:    []string{primaryIP + ":6379"}},
		{name: "a replica without data of a primary that is gone is bound to it",
			primary: healNode("stopping", primaryIP, core.NodeRoleMaster, 1000, "0", ""),
			other:   healNode("empty", otherIP, core.NodeRoleReplica, 0, "101", "10.0.0.9"),
			want:    []string{primaryIP + ":6379"}},
		{name: "its replica that has not loaded the data yet is left alone",
			primary: healNode("stopping", primaryIP, core.NodeRoleMaster, 1000, "0", ""),
			other:   healNode("syncing", otherIP, core.NodeRoleReplica, 0, "101", primaryIP)},
		{name: "a node with data is left alone: in a hand-over it may be the next primary",
			primary: healNode("stopping", primaryIP, core.NodeRoleMaster, 1000, "0", ""),
			other:   healNode("promoted", otherIP, core.NodeRoleMaster, 1000, "101", "")},
		{name: "nothing is bound to a stopping primary without data",
			primary: healNode("stopping", primaryIP, core.NodeRoleMaster, 0, "0", ""),
			other:   healNode("empty", otherIP, core.NodeRoleMaster, 0, "101", "")},
	}
	a := &actorHealMaster{logger: logr.Discard()}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mon := &fakeHealSentinel{master: &vkcli.SentinelMonitorNode{IP: primaryIP, Port: "6379", Flags: "master"}}
			inst := testutil.NewFakeFailoverInstance(&v1alpha1.Failover{}).WithNodes(tt.primary, tt.other).WithMonitor(mon)

			res := a.Do(context.Background(), inst)
			assert.Equal(t, ops.CommandRequeue, res.NextCommand())
			assert.Equal(t, tt.want, tt.other.ReplicaOfs())
			assert.Empty(t, tt.primary.ReplicaOfs())
			assert.Empty(t, mon.monitored)
		})
	}
}

// The actor binds every node to the primary the sentinel nodes know. When that one had no data
// and another primary had, the one with the data was made its replica and loaded an empty data set.
func TestHealMonitorDoesNotBindANodeWithDataToAPrimaryWithout(t *testing.T) {
	const primaryIP, otherIP = "10.0.0.1", "10.0.0.2"
	tests := []struct {
		name          string
		primary       *testutil.FakeValkeyNode
		other         *testutil.FakeValkeyNode
		multiple      bool
		wantReplicaOf []string
		wantMonitored []string
		wantCommand   actor.Command
	}{
		{name: "a primary with data is registered as the primary instead",
			primary:       healNode("empty", primaryIP, core.NodeRoleMaster, 0, "100", ""),
			other:         healNode("full", otherIP, core.NodeRoleMaster, 1000, "101", ""),
			wantMonitored: []string{"full"},
			wantCommand:   ops.CommandRequeue},
		{name: "also when a sentinel node has the primary with data already",
			primary:       healNode("empty", primaryIP, core.NodeRoleMaster, 0, "100", ""),
			other:         healNode("full", otherIP, core.NodeRoleMaster, 1000, "101", ""),
			multiple:      true,
			wantMonitored: []string{"full"},
			wantCommand:   ops.CommandRequeue},
		{name: "a replica with data is bound to a primary without data, as before: the primary may have been emptied on purpose",
			primary:       healNode("empty", primaryIP, core.NodeRoleMaster, 0, "100", ""),
			other:         healNode("stale", otherIP, core.NodeRoleReplica, 1000, "101", "10.0.0.9"),
			wantReplicaOf: []string{primaryIP + ":6379"}},
		{name: "a node without data is bound to a primary without data, as before",
			primary:       healNode("empty", primaryIP, core.NodeRoleMaster, 0, "100", ""),
			other:         healNode("other", otherIP, core.NodeRoleMaster, 0, "101", ""),
			wantReplicaOf: []string{primaryIP + ":6379"}},
		{name: "a node with data is bound to a primary with data, as before",
			primary:       healNode("full", primaryIP, core.NodeRoleMaster, 1000, "100", ""),
			other:         healNode("other", otherIP, core.NodeRoleMaster, 10, "101", ""),
			wantReplicaOf: []string{primaryIP + ":6379"}},
	}
	a := &actorHealMaster{logger: logr.Discard()}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mon := &fakeHealSentinel{master: &vkcli.SentinelMonitorNode{IP: primaryIP, Port: "6379", Flags: "master"}, multiple: tt.multiple}
			inst := testutil.NewFakeFailoverInstance(&v1alpha1.Failover{}).WithNodes(tt.primary, tt.other).WithMonitor(mon)

			res := a.Do(context.Background(), inst)
			if tt.wantCommand == nil {
				assert.Nil(t, res)
			} else {
				assert.Equal(t, tt.wantCommand, res.NextCommand())
			}
			assert.Equal(t, tt.wantReplicaOf, tt.other.ReplicaOfs())
			assert.Equal(t, tt.wantMonitored, mon.monitored)
		})
	}
}

// With two of three sentinel nodes on one primary the actor found nothing to do, while the engine
// sent it here because the third one had another. The instance stayed in Initializing until that
// node took its primary for down.
func TestHealMonitorBringsTheSentinelNodesTogether(t *testing.T) {
	const primaryIP, replicaIP = "10.0.0.1", "10.0.0.2"
	tests := []struct {
		name          string
		mon           *fakeHealSentinel
		wantMonitored []string
		wantRequeue   bool
		wantErr       error
		wantEvents    int
	}{
		{name: "a sentinel node has another primary",
			mon:           &fakeHealSentinel{multiple: true},
			wantMonitored: []string{"primary"},
			wantRequeue:   true,
			wantEvents:    1},
		{name: "all have the same or will have it soon", mon: &fakeHealSentinel{}},
		{name: "a sentinel node cannot be asked",
			mon:         &fakeHealSentinel{multipleErr: assert.AnError},
			wantRequeue: true,
			wantErr:     assert.AnError},
		{name: "the primary cannot be registered",
			mon:           &fakeHealSentinel{multiple: true, monitorErr: assert.AnError},
			wantMonitored: []string{"primary"},
			wantRequeue:   true,
			wantErr:       assert.AnError},
	}
	a := &actorHealMaster{logger: logr.Discard()}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.mon.master = &vkcli.SentinelMonitorNode{IP: primaryIP, Port: "6379", Flags: "master"}
			inst := testutil.NewFakeFailoverInstance(&v1alpha1.Failover{}).WithMonitor(tt.mon).WithNodes(
				healNode("replica", replicaIP, core.NodeRoleReplica, 1000, "101", primaryIP),
				healNode("primary", primaryIP, core.NodeRoleMaster, 1000, "100", ""))

			res := a.Do(context.Background(), inst)
			if tt.wantRequeue {
				assert.Equal(t, ops.CommandRequeue, res.NextCommand())
				assert.ErrorIs(t, res.Err(), tt.wantErr)
			} else {
				assert.Nil(t, res)
			}
			assert.Equal(t, tt.wantMonitored, tt.mon.monitored)
			assert.Len(t, inst.Events(), tt.wantEvents)
		})
	}
}

// fakeNewSentinel is a monitor whose sentinel nodes know no primary yet. For each node it is
// told to monitor it keeps what the node had been told to replicate from by then.
type fakeNewSentinel struct {
	types.FailoverMonitor
	monitored map[string][]string
}

func (f *fakeNewSentinel) Master(context.Context, ...bool) (*vkcli.SentinelMonitorNode, error) {
	return nil, monitor.ErrNoMaster
}
func (f *fakeNewSentinel) Inited(context.Context) (bool, error) { return false, nil }
func (f *fakeNewSentinel) Replicas(context.Context) ([]*vkcli.SentinelMonitorNode, error) {
	return nil, nil
}
func (f *fakeNewSentinel) Monitor(_ context.Context, node types.ValkeyNode) error {
	if f.monitored == nil {
		f.monitored = map[string][]string{}
	}
	f.monitored[node.GetName()] = append([]string{}, node.(*testutil.FakeValkeyNode).ReplicaOfs()...)
	return nil
}

// The actor registered the node it had picked, and when that was a replica it made it the
// primary in a later pass. Until then the sentinel nodes watched a primary that said it was a
// replica. When that pass came a minute later, they had taken the node for down and failed
// over to the only replica they knew: a pod that had just started and had no data.
func TestHealMonitorMakesAReplicaThePrimaryBeforeItRegistersIt(t *testing.T) {
	const firstIP, secondIP = "10.0.0.1", "10.0.0.2"
	const noOne = "NO:ONE"
	tests := []struct {
		name          string
		nodes         []*testutil.FakeValkeyNode
		wantMonitored map[string][]string
		wantErr       bool
	}{
		{name: "a replica with data whose primary is stopping",
			nodes: []*testutil.FakeValkeyNode{
				healNode("stopping", firstIP, core.NodeRoleMaster, 1000, "0", ""),
				healNode("replica", secondIP, core.NodeRoleReplica, 1000, "101", firstIP)},
			wantMonitored: map[string][]string{"replica": {noOne}}},
		{name: "a replica with data whose primary is gone",
			nodes: []*testutil.FakeValkeyNode{
				healNode("replica", secondIP, core.NodeRoleReplica, 1000, "101", "10.0.0.9")},
			wantMonitored: map[string][]string{"replica": {noOne}}},
		{name: "a primary is registered as it is",
			nodes: []*testutil.FakeValkeyNode{
				healNode("primary", firstIP, core.NodeRoleMaster, 1000, "100", ""),
				healNode("replica", secondIP, core.NodeRoleReplica, 1000, "101", firstIP)},
			wantMonitored: map[string][]string{"primary": {}}},
		{name: "a stopping replica is registered as it is: a stopping node is made the primary nowhere",
			nodes: []*testutil.FakeValkeyNode{
				healNode("stopping", firstIP, core.NodeRoleReplica, 1000, "0", "10.0.0.9"),
				healNode("empty", secondIP, core.NodeRoleMaster, 0, "101", "")},
			wantMonitored: map[string][]string{"stopping": {}}},
		{name: "a replica that cannot be made the primary is not registered",
			nodes: []*testutil.FakeValkeyNode{
				healNode("replica", secondIP, core.NodeRoleReplica, 1000, "101", "10.0.0.9").WithReplicaOfErr(assert.AnError)},
			wantErr: true},
	}
	a := &actorHealMaster{logger: logr.Discard()}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mon := &fakeNewSentinel{}
			nodes := make([]types.ValkeyNode, len(tt.nodes))
			for i, node := range tt.nodes {
				nodes[i] = node
			}
			inst := testutil.NewFakeFailoverInstance(&v1alpha1.Failover{}).WithNodes(nodes...).WithMonitor(mon)

			res := a.Do(context.Background(), inst)
			if tt.wantErr {
				assert.Error(t, res.Err())
				assert.Empty(t, mon.monitored)
				return
			}
			assert.Nil(t, res)
			assert.Equal(t, tt.wantMonitored, mon.monitored)
			for _, node := range tt.nodes {
				if _, ok := tt.wantMonitored[node.GetName()]; !ok {
					assert.Empty(t, node.ReplicaOfs(), node.GetName())
				}
			}
		})
	}
}
