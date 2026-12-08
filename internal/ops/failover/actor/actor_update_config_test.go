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
	"testing"

	"github.com/chideat/valkey-operator/api/core"
	"github.com/chideat/valkey-operator/api/v1alpha1"
	"github.com/chideat/valkey-operator/internal/actor"
	"github.com/chideat/valkey-operator/internal/builder"
	"github.com/chideat/valkey-operator/internal/builder/failoverbuilder"
	ops "github.com/chideat/valkey-operator/internal/ops/failover"
	"github.com/chideat/valkey-operator/internal/testutil"
	"github.com/chideat/valkey-operator/pkg/kubernetes/clientset/mocks"
	"github.com/chideat/valkey-operator/pkg/version"
	"github.com/go-logr/logr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	kerrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

func newTestFailoverInstance(name, ns string, customConfigs map[string]string) *testutil.FakeFailoverInstance {
	rf := &v1alpha1.Failover{
		ObjectMeta: metav1.ObjectMeta{
			Name:      name,
			Namespace: ns,
		},
		Spec: v1alpha1.FailoverSpec{
			CustomConfigs: customConfigs,
		},
	}
	return testutil.NewFakeFailoverInstance(rf).
		WithVersion(version.ValkeyVersion("7.2")).
		WithSelector(map[string]string{"app": "valkey"})
}

func TestActorUpdateConfig_ConfigMapNotFound(t *testing.T) {
	ctx := context.Background()
	clientMock := &mocks.ClientSet{}
	inst := newTestFailoverInstance("test-failover", "default", nil)

	clientMock.On("GetConfigMap", ctx, "default", mock.AnythingOfType("string")).
		Return(nil, kerrors.NewNotFound(schema.GroupResource{Resource: "configmaps"}, "rfr-test-failover"))

	a := NewSentinelUpdateConfig(clientMock, logr.Discard())
	result := a.Do(ctx, inst)

	assert.NotNil(t, result)
	assert.Equal(t, ops.CommandEnsureResource, result.NextCommand())
	assert.Error(t, result.Err())
	clientMock.AssertExpectations(t)
}

func TestActorUpdateConfig_ConfigUnchanged(t *testing.T) {
	ctx := context.Background()
	clientMock := &mocks.ClientSet{}
	inst := newTestFailoverInstance("test-failover", "default", nil)

	newCm, err := failoverbuilder.GenerateConfigMap(inst)
	require.NoError(t, err)

	// LastApplied matches new config → no diff → no intermediate update
	oldCm := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{
			Name:      newCm.Name,
			Namespace: newCm.Namespace,
			Annotations: map[string]string{
				builder.LastAppliedConfigAnnotationKey: newCm.Data[builder.ValkeyConfigKey],
			},
		},
		Data: newCm.Data,
	}

	clientMock.On("GetConfigMap", ctx, "default", newCm.Name).Return(oldCm, nil)
	clientMock.On("UpdateConfigMap", ctx, "default", mock.Anything).Return(nil)

	a := NewSentinelUpdateConfig(clientMock, logr.Discard())
	result := a.Do(ctx, inst)

	assert.Nil(t, result)
	clientMock.AssertNumberOfCalls(t, "UpdateConfigMap", 1)
	clientMock.AssertExpectations(t)
}

func TestActorUpdateConfig_HotConfigChanged(t *testing.T) {
	ctx := context.Background()
	clientMock := &mocks.ClientSet{}
	inst := newTestFailoverInstance("test-failover", "default", map[string]string{
		"maxmemory": "200mb",
	})
	// no nodes → no node.Setup calls needed

	newCm, err := failoverbuilder.GenerateConfigMap(inst)
	require.NoError(t, err)

	// Old last-applied has maxmemory=100mb; new has 200mb → "maxmemory" in changed (hot-config)
	oldCm := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{
			Name:      newCm.Name,
			Namespace: newCm.Namespace,
			Annotations: map[string]string{
				builder.LastAppliedConfigAnnotationKey: "maxmemory 100mb\n",
			},
		},
		Data: newCm.Data,
	}

	clientMock.On("GetConfigMap", ctx, "default", newCm.Name).Return(oldCm, nil)
	// First call: update CM with last-applied annotation; second call: final update
	clientMock.On("UpdateConfigMap", ctx, "default", mock.Anything).Return(nil)

	a := NewSentinelUpdateConfig(clientMock, logr.Discard())
	result := a.Do(ctx, inst)

	assert.Nil(t, result)
	clientMock.AssertNumberOfCalls(t, "UpdateConfigMap", 2)
	clientMock.AssertExpectations(t)
}

func TestActorUpdateConfig_RestartRequiredChanged(t *testing.T) {
	ctx := context.Background()
	clientMock := &mocks.ClientSet{}
	// tcp-backlog is in RequireRestart policy
	inst := newTestFailoverInstance("test-failover", "default", map[string]string{
		"tcp-backlog": "512",
	})

	newCm, err := failoverbuilder.GenerateConfigMap(inst)
	require.NoError(t, err)

	// Old last-applied has tcp-backlog=128; new has 512 → triggers restart
	oldCm := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{
			Name:      newCm.Name,
			Namespace: newCm.Namespace,
			Annotations: map[string]string{
				builder.LastAppliedConfigAnnotationKey: "tcp-backlog 128\n",
			},
		},
		Data: newCm.Data,
	}

	clientMock.On("GetConfigMap", ctx, "default", newCm.Name).Return(oldCm, nil)
	clientMock.On("UpdateConfigMap", ctx, "default", mock.Anything).Return(nil)

	a := NewSentinelUpdateConfig(clientMock, logr.Discard())
	result := a.Do(ctx, inst)

	// Restart called on inst (restartErr=nil), so result should be nil
	assert.Nil(t, result)
	clientMock.AssertNumberOfCalls(t, "UpdateConfigMap", 2)
	clientMock.AssertExpectations(t)
}

// removedConfigTest runs the actor on an instance whose last-applied config had the new
// config plus removedLines, with one ready node.
func removedConfigTest(t *testing.T, removedLines string, node *testutil.FakeValkeyNode) (*testutil.FakeFailoverInstance, *actor.ActorResult) {
	t.Helper()
	ctx := context.Background()
	clientMock := &mocks.ClientSet{}
	inst := newTestFailoverInstance("test-failover", "default", nil).WithNodes(node)

	newCm, err := failoverbuilder.GenerateConfigMap(inst)
	require.NoError(t, err)
	oldCm := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{
			Name:      newCm.Name,
			Namespace: newCm.Namespace,
			Annotations: map[string]string{
				builder.LastAppliedConfigAnnotationKey: newCm.Data[builder.ValkeyConfigKey] + removedLines,
			},
		},
		Data: newCm.Data,
	}
	clientMock.On("GetConfigMap", ctx, "default", newCm.Name).Return(oldCm, nil)
	clientMock.On("UpdateConfigMap", ctx, "default", mock.Anything).Return(nil)

	result := NewSentinelUpdateConfig(clientMock, logr.Discard()).Do(ctx, inst)
	clientMock.AssertNumberOfCalls(t, "UpdateConfigMap", 2)
	return inst, result
}

// A config removed from the config file kept its value on the running nodes until their
// next restart: the actor dropped it from the ConfigMap and applied nothing.
func TestActorUpdateConfig_RemovedConfigGetsItsDefault(t *testing.T) {
	node := testutil.NewFakeValkeyNode("rfr-test-0", "10.0.0.1", 6379, core.NodeRoleMaster).WithReady()
	inst, result := removedConfigTest(t, "slowlog-max-len 1024\n", node)

	assert.Nil(t, result)
	assert.Equal(t, [][]any{{"config", "set", "slowlog-max-len", "128"}}, node.Setups())
	assert.Zero(t, inst.Restarts())
}

func TestActorUpdateConfig_RemovedConfigWithoutDefaultRestarts(t *testing.T) {
	for _, removed := range []string{"databases 32\n", "maxclients 5000\n", "tls-replication yes\n"} {
		t.Run(removed, func(t *testing.T) {
			node := testutil.NewFakeValkeyNode("rfr-test-0", "10.0.0.1", 6379, core.NodeRoleMaster).WithReady()
			inst, result := removedConfigTest(t, removed, node)

			assert.Nil(t, result)
			assert.Empty(t, node.Setups())
			assert.Equal(t, 1, inst.Restarts())
		})
	}
}

// The defaults come from a table, so a node that refuses one is restarted rather than
// left retrying a value the user cannot fix.
func TestActorUpdateConfig_RefusedDefaultRestarts(t *testing.T) {
	node := testutil.NewFakeValkeyNode("rfr-test-0", "10.0.0.1", 6379, core.NodeRoleMaster).
		WithReady().WithSetupErr(fmt.Errorf("ERR CONFIG SET failed"))
	inst, result := removedConfigTest(t, "slowlog-max-len 1024\n", node)

	assert.Nil(t, result)
	assert.Equal(t, 1, inst.Restarts())
}

func TestActorUpdateConfig_RemovedDeprecatedConfigNeedsNothing(t *testing.T) {
	node := testutil.NewFakeValkeyNode("rfr-test-0", "10.0.0.1", 6379, core.NodeRoleMaster).WithReady()
	inst, result := removedConfigTest(t, "lua-replicate-commands yes\n", node)

	assert.Nil(t, result)
	assert.Empty(t, node.Setups())
	assert.Zero(t, inst.Restarts())
}
