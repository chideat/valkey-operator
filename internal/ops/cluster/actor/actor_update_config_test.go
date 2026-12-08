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
	"fmt"
	"strings"
	"testing"

	"github.com/chideat/valkey-operator/api/core"
	"github.com/chideat/valkey-operator/api/v1alpha1"
	"github.com/chideat/valkey-operator/internal/actor"
	"github.com/chideat/valkey-operator/internal/builder"
	"github.com/chideat/valkey-operator/internal/builder/clusterbuilder"
	"github.com/chideat/valkey-operator/internal/testutil"
	"github.com/chideat/valkey-operator/pkg/kubernetes/clientset/mocks"
	"github.com/chideat/valkey-operator/pkg/version"
	"github.com/go-logr/logr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// updateConfigTest runs the actor on a 9.2 cluster whose last-applied config had the new
// config plus oldLines, with one ready node.
func updateConfigTest(t *testing.T, customConfigs map[string]string, oldLines string, node *testutil.FakeValkeyNode) (*testutil.FakeClusterInstance, *actor.ActorResult) {
	t.Helper()
	ctx := context.Background()
	clientMock := &mocks.ClientSet{}
	inst := testutil.NewFakeClusterInstance(&v1alpha1.Cluster{
		ObjectMeta: metav1.ObjectMeta{Name: "test-cluster", Namespace: "default"},
		Spec:       v1alpha1.ClusterSpec{CustomConfigs: customConfigs},
	}).WithVersion(version.ValkeyVersion("9.2")).WithNodes(node)

	newCm, err := clusterbuilder.NewConfigMapForCR(inst)
	require.NoError(t, err)
	oldCm := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{
			Name:      newCm.Name,
			Namespace: newCm.Namespace,
			Annotations: map[string]string{
				builder.LastAppliedConfigAnnotationKey: newCm.Data[builder.ValkeyConfigKey] + oldLines,
			},
		},
		Data: newCm.Data,
	}
	clientMock.On("GetConfigMap", ctx, "default", newCm.Name).Return(oldCm, nil)
	clientMock.On("UpdateConfigMap", ctx, "default", mock.Anything).Return(nil)

	result := NewUpdateConfigActor(clientMock, logr.Discard()).Do(ctx, inst)
	clientMock.AssertNumberOfCalls(t, "UpdateConfigMap", 2)
	return inst, result
}

func readyNode() *testutil.FakeValkeyNode {
	return testutil.NewFakeValkeyNode("drc-test-cluster-0-0", "10.0.0.1", 6379, core.NodeRoleMaster).WithReady()
}

// A config removed from the config file kept its value on the running nodes until their
// next restart: the actor dropped it from the ConfigMap and applied nothing.
func TestUpdateConfig_RemovedConfigGetsItsDefault(t *testing.T) {
	node := readyNode()
	inst, result := updateConfigTest(t, nil, "maxmemory-policy allkeys-lru\nhz 50\n", node)

	assert.Nil(t, result)
	assert.Equal(t, [][]any{
		{"config", "set", "hz", "10"},
		{"config", "set", "maxmemory-policy", "noeviction"},
	}, node.Setups())
	assert.Zero(t, inst.Restarts())
}

// Renamed to the name it stands for: the old name is not reset over the new value.
func TestUpdateConfig_RenamedConfigKeepsTheNewValue(t *testing.T) {
	node := readyNode()
	ctx := context.Background()
	clientMock := &mocks.ClientSet{}
	inst := testutil.NewFakeClusterInstance(&v1alpha1.Cluster{
		ObjectMeta: metav1.ObjectMeta{Name: "test-cluster", Namespace: "default"},
		Spec:       v1alpha1.ClusterSpec{CustomConfigs: map[string]string{"commandlog-slow-execution-max-len": "256"}},
	}).WithVersion(version.ValkeyVersion("9.2")).WithNodes(node)
	newCm, err := clusterbuilder.NewConfigMapForCR(inst)
	require.NoError(t, err)
	newData := newCm.Data[builder.ValkeyConfigKey]
	require.Contains(t, newData, "commandlog-slow-execution-max-len 256\n")
	oldCm := newCm.DeepCopy()
	oldCm.Annotations = map[string]string{builder.LastAppliedConfigAnnotationKey: strings.Replace(newData,
		"commandlog-slow-execution-max-len 256\n", "slowlog-max-len 128\n", 1)}
	clientMock.On("GetConfigMap", ctx, "default", newCm.Name).Return(oldCm, nil)
	clientMock.On("UpdateConfigMap", ctx, "default", mock.Anything).Return(nil)

	result := NewUpdateConfigActor(clientMock, logr.Discard()).Do(ctx, inst)

	assert.Nil(t, result)
	assert.Equal(t, [][]any{{"config", "set", "commandlog-slow-execution-max-len", "256"}}, node.Setups())
	assert.Zero(t, inst.Restarts())
}

func TestUpdateConfig_RemovedConfigWithoutDefaultRestarts(t *testing.T) {
	for _, removed := range []string{"databases 32\n", "cluster-announce-ip 10.0.0.9\n", "maxmemroy-policy bogus\n"} {
		t.Run(removed, func(t *testing.T) {
			node := readyNode()
			inst, result := updateConfigTest(t, nil, removed, node)

			assert.Nil(t, result)
			assert.Empty(t, node.Setups())
			assert.Equal(t, 1, inst.Restarts())
		})
	}
}

// The defaults come from a table, so a node that refuses one is restarted rather than
// left retrying a value the user cannot fix.
func TestUpdateConfig_RefusedDefaultRestarts(t *testing.T) {
	node := readyNode().WithSetupErr(fmt.Errorf("ERR CONFIG SET failed"))
	inst, result := updateConfigTest(t, nil, "hz 50\n", node)

	assert.Nil(t, result)
	assert.Equal(t, 1, inst.Restarts())
}

// A refused value the user set is still theirs to fix: it is retried, not restarted.
func TestUpdateConfig_RefusedChangedValueRequeues(t *testing.T) {
	node := readyNode().WithSetupErr(fmt.Errorf("ERR CONFIG SET failed"))
	ctx := context.Background()
	clientMock := &mocks.ClientSet{}
	inst := testutil.NewFakeClusterInstance(&v1alpha1.Cluster{
		ObjectMeta: metav1.ObjectMeta{Name: "test-cluster", Namespace: "default"},
		Spec:       v1alpha1.ClusterSpec{CustomConfigs: map[string]string{"maxmemory-policy": "bogus"}},
	}).WithVersion(version.ValkeyVersion("9.2")).WithNodes(node)
	newCm, err := clusterbuilder.NewConfigMapForCR(inst)
	require.NoError(t, err)
	oldCm := newCm.DeepCopy()
	oldCm.Annotations = map[string]string{builder.LastAppliedConfigAnnotationKey: "maxmemory-policy noeviction\n"}
	clientMock.On("GetConfigMap", ctx, "default", newCm.Name).Return(oldCm, nil)
	clientMock.On("UpdateConfigMap", ctx, "default", mock.Anything).Return(nil)

	result := NewUpdateConfigActor(clientMock, logr.Discard()).Do(ctx, inst)

	require.NotNil(t, result)
	assert.Error(t, result.Err())
	assert.Zero(t, inst.Restarts())
}

// A refused reset followed by an accepted one still restarts: each reset is its own Setup,
// as Setup may report only the error of its last command.
func TestUpdateConfig_RefusedDefaultBeforeAnAcceptedOneRestarts(t *testing.T) {
	node := readyNode().WithSetupRefusing("hz")
	inst, result := updateConfigTest(t, nil, "hz 50\nslowlog-max-len 1024\n", node)

	assert.Nil(t, result)
	assert.Equal(t, 1, inst.Restarts())
}
