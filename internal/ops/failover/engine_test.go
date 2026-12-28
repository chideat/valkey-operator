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

package failover

import (
	"context"
	"testing"

	"github.com/chideat/valkey-operator/api/core"
	"github.com/chideat/valkey-operator/api/v1alpha1"
	"github.com/chideat/valkey-operator/internal/testutil"
	"github.com/chideat/valkey-operator/pkg/kubernetes/clientset/mocks"
	"github.com/chideat/valkey-operator/pkg/types"
	"github.com/chideat/valkey-operator/pkg/valkey"
	"github.com/go-logr/logr"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/tools/record"
)

type healthyMonitor struct {
	types.FailoverMonitor
	master *valkey.SentinelMonitorNode
}

func (m healthyMonitor) AllNodeMonitored(context.Context) (bool, error) { return true, nil }
func (m healthyMonitor) Master(context.Context, ...bool) (*valkey.SentinelMonitorNode, error) {
	return m.master, nil
}

type notReadyNode struct {
	*testutil.FakeValkeyNode
}

func (notReadyNode) IsReady() bool { return false }

// When the sentinel nodes monitor a node whose role is still replica, waiting for another
// check to fire lets Sentinel mark the node down after down-after-milliseconds and fail over
// to any other replica (including one without data). isNodesHealthy must route to HealMonitor.
func TestRuleEngine_isNodesHealthy_healsMonitoredMasterWithReplicaRole(t *testing.T) {
	const masterIP = "10.0.0.1"
	mon := healthyMonitor{master: &valkey.SentinelMonitorNode{IP: masterIP, Port: "6379", Flags: "master"}}

	tests := []struct {
		name     string
		node     types.ValkeyNode
		wantHeal bool
	}{
		{
			name:     "monitored master reporting replica role routes to HealMonitor",
			node:     testutil.NewFakeValkeyNode("rfr-demo-0", masterIP, 6379, core.NodeRoleReplica).WithConfig(map[string]string{"replica-priority": "100"}),
			wantHeal: true,
		},
		{
			name: "monitored master reporting master role is healthy",
			node: testutil.NewFakeValkeyNode("rfr-demo-0", masterIP, 6379, core.NodeRoleMaster).WithConfig(map[string]string{"replica-priority": "100"}),
		},
		{
			name: "stopping monitored node with replica-priority 0 is not promoted",
			node: testutil.NewFakeValkeyNode("rfr-demo-0", masterIP, 6379, core.NodeRoleReplica).WithConfig(map[string]string{"replica-priority": "0"}),
		},
		{
			name: "not-ready monitored node with unknown role is left alone",
			node: notReadyNode{testutil.NewFakeValkeyNode("rfr-demo-0", masterIP, 6379, core.NodeRoleNone)},
		},
	}

	engine, err := NewRuleEngine(mocks.NewClientSet(t), record.NewFakeRecorder(10), logr.Discard())
	if err != nil {
		t.Fatalf("NewRuleEngine() error = %v", err)
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			inst := testutil.NewFakeFailoverInstance(&v1alpha1.Failover{
				ObjectMeta: metav1.ObjectMeta{Name: "demo", Namespace: "ns"},
			}).WithNodes(tt.node).WithMonitor(mon)

			res := engine.isNodesHealthy(context.Background(), inst, logr.Discard())
			if tt.wantHeal {
				if res == nil || res.NextCommand() != CommandHealMonitor {
					t.Fatalf("isNodesHealthy() = %v, want %s", res, CommandHealMonitor)
				}
			} else if res != nil {
				t.Fatalf("isNodesHealthy() = %v, want nil", res)
			}
		})
	}
}
