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
	"strings"
	"testing"

	"github.com/chideat/valkey-operator/api/core"
	"github.com/chideat/valkey-operator/api/v1alpha1"
	"github.com/chideat/valkey-operator/internal/builder/aclbuilder"
	"github.com/chideat/valkey-operator/internal/testutil"
	"github.com/chideat/valkey-operator/internal/valkey/failover/monitor"
	"github.com/chideat/valkey-operator/pkg/kubernetes/clientset/mocks"
	"github.com/chideat/valkey-operator/pkg/types"
	"github.com/chideat/valkey-operator/pkg/valkey"
	"github.com/chideat/valkey-operator/pkg/version"
	"github.com/go-logr/logr"
	"github.com/stretchr/testify/mock"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/tools/record"
)

func TestRuleEngine_isPasswordChanged_surfacesACLLoadError(t *testing.T) {
	ctx := context.Background()
	inst := testutil.NewFakeFailoverInstance(&v1alpha1.Failover{
		ObjectMeta: metav1.ObjectMeta{Name: "demo", Namespace: "ns"},
	})
	cmName := aclbuilder.GenerateACLConfigMapName(inst.Arch(), inst.GetName())

	cli := mocks.NewClientSet(t)
	cli.On("GetConfigMap", mock.Anything, "ns", cmName).Return(&corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: cmName, Namespace: "ns"},
		Data: map[string]string{
			"operator": `{"name":"operator","role":"Operator","password":{"secretName":"op-pw"},"rules":[{"categories":["all"],"keyPatterns":["*"]}]}`,
			"default":  `{"name":"default","role":"Developer","password":{"secretName":"def-pw"},"rules":[{"categories":["all"],"keyPatterns":["*"]}]}`,
		},
	}, nil).Once()
	cli.On("GetSecret", mock.Anything, "ns", "op-pw").Return(&corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "op-pw", Namespace: "ns"},
		Data:       map[string][]byte{"password": []byte("operator-password")},
	}, nil).Maybe()
	cli.On("GetSecret", mock.Anything, "ns", "def-pw").Return(&corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "def-pw", Namespace: "ns"},
		Data:       map[string][]byte{"password-sha256": []byte("not-a-hash")},
	}, nil).Once()

	engine, err := NewRuleEngine(cli, record.NewFakeRecorder(10), logr.Discard())
	if err != nil {
		t.Fatalf("NewRuleEngine() error = %v", err)
	}

	res := engine.isPasswordChanged(ctx, inst, logr.Discard())
	if res == nil {
		t.Fatal("expected non-nil ActorResult")
	}
	if res.NextCommand() != CommandRequeue {
		t.Errorf("NextCommand() = %s, want %s", res.NextCommand(), CommandRequeue)
	}
	if res.Err() == nil || !strings.Contains(res.Err().Error(), "load default user password failed") {
		t.Errorf("Err() = %v, want load default user password error", res.Err())
	}
}

// unmonitoredMonitor is a FailoverMonitor whose nodes are not all monitored, as when the
// primary of a replica instance has restarted with a new address.
type unmonitoredMonitor struct{}

func (unmonitoredMonitor) Policy() v1alpha1.FailoverPolicy { return v1alpha1.ManualFailoverPolicy }
func (unmonitoredMonitor) Master(ctx context.Context, flags ...bool) (*valkey.SentinelMonitorNode, error) {
	return nil, monitor.ErrNoMaster
}
func (unmonitoredMonitor) Replicas(ctx context.Context) ([]*valkey.SentinelMonitorNode, error) {
	return nil, nil
}
func (unmonitoredMonitor) Inited(ctx context.Context) (bool, error)           { return true, nil }
func (unmonitoredMonitor) AllNodeMonitored(ctx context.Context) (bool, error) { return false, nil }
func (unmonitoredMonitor) MultipleMaster(ctx context.Context) (bool, error)   { return false, nil }
func (unmonitoredMonitor) UpdateConfig(ctx context.Context, params map[string]string) error {
	return nil
}
func (unmonitoredMonitor) Failover(ctx context.Context) error                       { return nil }
func (unmonitoredMonitor) Monitor(ctx context.Context, node types.ValkeyNode) error { return nil }
func (unmonitoredMonitor) Reset(ctx context.Context) error                          { return nil }

// While the pods rolled to another version, isConfigChanged returned CommandEnsureResource
// and Inspect never reached the node checks. A replica instance, which has no sentinel,
// then kept its restarted primary: it came back empty, and the StatefulSet restarted the
// replica that still had the data.
func TestRuleEngine_versionRollStillHealsTheMonitor(t *testing.T) {
	ctx := context.Background()
	// the fake node runs 8.0; the instance is being moved to 9.2
	inst := testutil.NewFakeFailoverInstance(&v1alpha1.Failover{
		ObjectMeta: metav1.ObjectMeta{Name: "demo", Namespace: "ns"},
	}).WithVersion(version.ValkeyVersion("9.2")).
		WithNodes(testutil.NewFakeValkeyNode("rfr-demo-0", "10.0.0.1", 6379, core.NodeRoleReplica)).
		WithMonitor(unmonitoredMonitor{})

	engine, err := NewRuleEngine(mocks.NewClientSet(t), record.NewFakeRecorder(10), logr.Discard())
	if err != nil {
		t.Fatalf("NewRuleEngine() error = %v", err)
	}

	if res := engine.isConfigChanged(ctx, inst, logr.Discard()); res != nil {
		t.Fatalf("isConfigChanged() = %s during a version roll, want nil so the node checks run", res.NextCommand())
	}
	if res := engine.isNodesHealthy(ctx, inst, logr.Discard()); res == nil || res.NextCommand() != CommandHealMonitor {
		t.Errorf("isNodesHealthy() = %v, want %s", res, CommandHealMonitor)
	}
}

type healthyMonitor struct {
	unmonitoredMonitor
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
