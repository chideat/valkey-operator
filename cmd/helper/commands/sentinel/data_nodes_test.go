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
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/chideat/valkey-operator/pkg/valkey"
	"github.com/go-logr/logr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/urfave/cli/v2"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

// A data pod that the sentinel nodes could not tell the primary started as one, with no data,
// while a node with the data was running next to it.
func Test_pickPrimary(t *testing.T) {
	node := func(addr, role string, keys int64) dataNode {
		return dataNode{addr: addr, info: &valkey.NodeInfo{Role: role, Dbsize: keys}}
	}
	tests := []struct {
		name     string
		nodes    []dataNode
		wantAddr string
		wantWait bool
	}{
		{name: "follow the primary with data", nodes: []dataNode{node("10.0.0.1:6379", "master", 1000)}, wantAddr: "10.0.0.1:6379"},
		{name: "follow the primary with the most data, of two",
			nodes: []dataNode{node("10.0.0.1:6379", "master", 10), node("10.0.0.2:6379", "master", 1000)}, wantAddr: "10.0.0.2:6379"},
		{name: "follow the primary with the most data, whichever answers first",
			nodes: []dataNode{node("10.0.0.2:6379", "master", 1000), node("10.0.0.1:6379", "master", 10)}, wantAddr: "10.0.0.2:6379"},
		{name: "follow the primary, not its replica",
			nodes: []dataNode{node("10.0.0.2:6379", "slave", 1000), node("10.0.0.1:6379", "master", 1000)}, wantAddr: "10.0.0.1:6379"},
		{name: "wait when only a replica has the data", nodes: []dataNode{node("10.0.0.2:6379", "slave", 1000)}, wantWait: true},
		{name: "wait when a replica has the data and the primary has none",
			nodes: []dataNode{node("10.0.0.1:6379", "master", 0), node("10.0.0.2:6379", "slave", 1000)}, wantWait: true},
		{name: "start when the only primary has no data", nodes: []dataNode{node("10.0.0.1:6379", "master", 0)}},
		{name: "start when no node has data",
			nodes: []dataNode{node("10.0.0.1:6379", "master", 0), node("10.0.0.2:6379", "slave", 0)}},
		{name: "start when a node gave no answer", nodes: []dataNode{{addr: "10.0.0.1:6379"}}},
		{name: "start when no data node is running"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			addr, wait := pickPrimary(tt.nodes)
			assert.Equal(t, tt.wantAddr, addr)
			assert.Equal(t, tt.wantWait, wait)
		})
	}
}

// A node that must not start gave up after one lookup. Where the sentinel nodes refuse a connection
// that was after 50 seconds, and only the next container saw what happened after that.
func Test_findPrimary(t *testing.T) {
	type answer struct {
		addr string
		wait bool
	}
	noMaster := errors.New("no master found")
	tests := []struct {
		name     string
		failover []error  // what the sentinel nodes say in each lookup, the last one from then on
		asked    []answer // what the data nodes say in each lookup, the last one from then on
		want     string
		wantErr  error
		lookups  int
	}{
		{name: "the sentinel nodes name one", failover: []error{nil}, lookups: 1},
		{name: "a data node is one", failover: []error{noMaster}, asked: []answer{{addr: "10.0.0.1:6379"}},
			want: "10.0.0.1:6379", lookups: 1},
		{name: "no node has data", failover: []error{noMaster}, asked: []answer{{}}, wantErr: noMaster, lookups: 1},
		{name: "a replica has the data until the sentinel nodes name one", failover: []error{noMaster, noMaster, nil},
			asked: []answer{{wait: true}}, lookups: 3},
		{name: "a replica has the data until a data node is one", failover: []error{noMaster},
			asked: []answer{{wait: true}, {addr: "10.0.0.2:6379"}}, want: "10.0.0.2:6379", lookups: 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()

			lookups := 0
			addr, err := findPrimary(ctx, time.Millisecond, func() error {
				lookups++
				return tt.failover[min(lookups, len(tt.failover))-1]
			}, func() (string, bool) {
				said := tt.asked[min(lookups, len(tt.asked))-1]
				return said.addr, said.wait
			})
			assert.Equal(t, tt.want, addr)
			assert.ErrorIs(t, err, tt.wantErr)
			assert.Equal(t, tt.lookups, lookups)
		})
	}

	t.Run("a replica has the data until the time is up", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
		defer cancel()

		lookups := 0
		addr, err := findPrimary(ctx, time.Millisecond, func() error {
			lookups++
			return noMaster
		}, func() (string, bool) { return "", true })
		assert.Empty(t, addr)
		var exit cli.ExitCoder
		require.ErrorAs(t, err, &exit)
		assert.Equal(t, ExitCodeNoPrimary, exit.ExitCode())
		assert.Greater(t, lookups, 1)
	})
}

// A node with a data set of its own starts as it always did: only a node with nothing to load
// asks the other data nodes.
func Test_hasDataSet(t *testing.T) {
	t.Run("an empty directory has none", func(t *testing.T) {
		assert.False(t, hasDataSet(t.TempDir()))
	})
	t.Run("a directory with other files has none", func(t *testing.T) {
		dir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(dir, "announce.conf"), []byte("replica-announce-port 6379"), 0o600))
		require.NoError(t, os.Mkdir(filepath.Join(dir, aofDirName), 0o700))
		assert.False(t, hasDataSet(dir))
	})
	t.Run("an RDB file is one", func(t *testing.T) {
		dir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(dir, rdbFileName), []byte("REDIS"), 0o600))
		assert.True(t, hasDataSet(dir))
	})
	t.Run("an empty RDB file still counts as one so local data is not blindly discarded", func(t *testing.T) {
		dir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(dir, rdbFileName), nil, 0o600))
		assert.True(t, hasDataSet(dir))
	})
	t.Run("append-only files are one", func(t *testing.T) {
		dir := t.TempDir()
		require.NoError(t, os.Mkdir(filepath.Join(dir, aofDirName), 0o700))
		require.NoError(t, os.WriteFile(filepath.Join(dir, aofDirName, "appendonly.aof.manifest"), nil, 0o600))
		assert.True(t, hasDataSet(dir))
	})
	t.Run("a directory that cannot be read counts as one", func(t *testing.T) {
		dir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(dir, aofDirName), []byte("not a directory"), 0o600))
		assert.True(t, hasDataSet(dir))
	})
}

func Test_siblingPodIPs(t *testing.T) {
	const namespace = "default"
	data := map[string]string{"app.kubernetes.io/name": "demo", "app.kubernetes.io/component": "valkey"}
	owner := []metav1.OwnerReference{{Kind: "StatefulSet", Name: "rfr-demo"}}
	pod := func(name, ip string, labels map[string]string, owners []metav1.OwnerReference) *corev1.Pod {
		return &corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace, Labels: labels, OwnerReferences: owners},
			Status:     corev1.PodStatus{PodIP: ip},
		}
	}
	stopping := pod("rfr-demo-2", "10.0.0.3", data, owner)
	stopping.DeletionTimestamp = &metav1.Time{}
	stopping.Finalizers = []string{"test"}

	client := fake.NewSimpleClientset(
		&appsv1.StatefulSet{
			ObjectMeta: metav1.ObjectMeta{Name: "rfr-demo", Namespace: namespace},
			Spec:       appsv1.StatefulSetSpec{Selector: &metav1.LabelSelector{MatchLabels: data}},
		},
		pod("rfr-demo-0", "10.0.0.1", data, owner),
		pod("rfr-demo-1", "10.0.0.2", data, owner),
		stopping,
		pod("rfr-demo-3", "", data, owner),
		pod("rfs-demo-0", "10.0.0.9", map[string]string{"app.kubernetes.io/name": "demo", "app.kubernetes.io/component": "sentinel"},
			[]metav1.OwnerReference{{Kind: "StatefulSet", Name: "rfs-demo"}}),
		pod("rfr-other-0", "10.0.0.8", map[string]string{"app.kubernetes.io/name": "other", "app.kubernetes.io/component": "valkey"},
			[]metav1.OwnerReference{{Kind: "StatefulSet", Name: "rfr-other"}}),
		pod("alone", "10.0.0.7", map[string]string{"app.kubernetes.io/name": "alone"}, nil),
	)

	t.Run("the other pods of the StatefulSet that have an address, a stopping one too", func(t *testing.T) {
		ips, err := siblingPodIPs(context.Background(), client, namespace, "rfr-demo-0")
		require.NoError(t, err)
		assert.ElementsMatch(t, []string{"10.0.0.2", "10.0.0.3"}, ips)
	})
	t.Run("none for a pod without a StatefulSet", func(t *testing.T) {
		ips, err := siblingPodIPs(context.Background(), client, namespace, "alone")
		require.NoError(t, err)
		assert.Empty(t, ips)
	})
	t.Run("an error for a pod that is not there", func(t *testing.T) {
		_, err := siblingPodIPs(context.Background(), client, namespace, "rfr-demo-9")
		assert.Error(t, err)
	})
}

// Each unreachable sibling dial blocks for the client's 5s dial timeout even after ctx expires.
// Stopping the loop once ctx is done keeps AskDataNodes bounded before the startup probe fires.
func Test_askSiblingNodesStopsWhenTimeIsUp(t *testing.T) {
	t.Run("already cancelled context asks no node", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		asked := 0
		addr, wait := askSiblingNodes(ctx, []string{"10.0.0.1", "10.0.0.2", "10.0.0.3"}, func(context.Context, string) (*dataNode, error) {
			asked++
			return nil, errors.New("should not be called")
		}, logr.Discard())
		assert.Empty(t, addr)
		assert.False(t, wait)
		assert.Zero(t, asked)
	})

	t.Run("context expiring mid-loop stops asking and uses collected answers", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())

		var asked []string
		addr, wait := askSiblingNodes(ctx, []string{"10.0.0.1", "10.0.0.2", "10.0.0.3"}, func(_ context.Context, ip string) (*dataNode, error) {
			asked = append(asked, ip)
			if ip == "10.0.0.1" {
				cancel()
				return &dataNode{addr: "10.0.0.1:6379", info: &valkey.NodeInfo{Role: valkey.MasterRole, Dbsize: 100}}, nil
			}
			return nil, errors.New("timeout")
		}, logr.Discard())
		assert.Equal(t, []string{"10.0.0.1"}, asked)
		assert.Equal(t, "10.0.0.1:6379", addr)
		assert.False(t, wait)
	})
}
