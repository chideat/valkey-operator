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
	"crypto/tls"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	certmetav1 "github.com/cert-manager/cert-manager/pkg/apis/meta/v1"
	"github.com/chideat/valkey-operator/api/core"
	"github.com/chideat/valkey-operator/api/v1alpha1"
	"github.com/chideat/valkey-operator/internal/actor"
	"github.com/chideat/valkey-operator/internal/builder"
	"github.com/chideat/valkey-operator/internal/builder/sentinelbuilder"
	"github.com/chideat/valkey-operator/internal/testutil"
	"github.com/chideat/valkey-operator/pkg/kubernetes/clientset/mocks"
	"github.com/chideat/valkey-operator/pkg/types"
	"github.com/chideat/valkey-operator/pkg/version"
	"github.com/go-logr/logr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	policyv1 "k8s.io/api/policy/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	kerrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// mockSentinelInstance implements types.SentinelInstance for testing.
type mockSentinelInstance struct {
	*v1alpha1.Sentinel
	nodeCount int
}

// types.Object
func (m *mockSentinelInstance) GetObjectKind() schema.ObjectKind { return m.Sentinel.GetObjectKind() }
func (m *mockSentinelInstance) DeepCopyObject() runtime.Object   { return m.Sentinel.DeepCopy() }
func (m *mockSentinelInstance) NamespacedName() client.ObjectKey {
	return client.ObjectKeyFromObject(m.Sentinel)
}
func (m *mockSentinelInstance) Version() version.ValkeyVersion     { return version.ValkeyVersion("7.2") }
func (m *mockSentinelInstance) SafeVersion() version.ValkeyVersion { return version.ValkeyVersion("7.2") }
func (m *mockSentinelInstance) IsReady() bool                  { return true }
func (m *mockSentinelInstance) Restart(ctx context.Context, annotationKeyVal ...string) error {
	return nil
}
func (m *mockSentinelInstance) Refresh(ctx context.Context) error { return nil }

// types.Instance
func (m *mockSentinelInstance) Arch() core.Arch                     { return core.ValkeySentinel }
func (m *mockSentinelInstance) Issuer() *certmetav1.IssuerReference { return nil }
func (m *mockSentinelInstance) Users() types.Users                  { return nil }
func (m *mockSentinelInstance) TLSConfig() *tls.Config              { return nil }
func (m *mockSentinelInstance) IsInService() bool                   { return true }
func (m *mockSentinelInstance) IsACLUserExists() bool               { return false }
func (m *mockSentinelInstance) IsACLAppliedToAll() bool             { return false }
func (m *mockSentinelInstance) IsResourceFullfilled(ctx context.Context) (bool, error) {
	return true, nil
}
func (m *mockSentinelInstance) UpdateStatus(ctx context.Context, st types.InstanceStatus, message string) error {
	return nil
}
func (m *mockSentinelInstance) SendEventf(eventtype, reason, messageFmt string, args ...any) {}
func (m *mockSentinelInstance) Logger() logr.Logger                                          { return logr.Discard() }

// types.SentinelInstance
func (m *mockSentinelInstance) Definition() *v1alpha1.Sentinel { return m.Sentinel }
func (m *mockSentinelInstance) Replication() types.SentinelReplication {
	return nil
}
func (m *mockSentinelInstance) Nodes() []types.SentinelNode {
	return make([]types.SentinelNode, m.nodeCount)
}
func (m *mockSentinelInstance) RawNodes(ctx context.Context) ([]corev1.Pod, error) {
	return nil, nil
}
func (m *mockSentinelInstance) Clusters(ctx context.Context) ([]string, error) { return nil, nil }
func (m *mockSentinelInstance) GetPassword() (string, error)                   { return "", nil }
func (m *mockSentinelInstance) Selector() map[string]string {
	return map[string]string{"app": "sentinel"}
}

func newTestSentinelInstance(name, ns string) *mockSentinelInstance {
	return &mockSentinelInstance{
		Sentinel: &v1alpha1.Sentinel{
			ObjectMeta: metav1.ObjectMeta{
				Name:      name,
				Namespace: ns,
			},
			Spec: v1alpha1.SentinelSpec{},
		},
	}
}

// TestSentinelActorEnsureResource_Pause_AllPodsDeleted verifies that when the pause
// annotation is set and no sentinel nodes exist, the actor returns the Pause command.
func TestSentinelActorEnsureResource_Pause_AllPodsDeleted(t *testing.T) {
	ctx := context.Background()
	clientMock := &mocks.ClientSet{}
	inst := newTestSentinelInstance("test-sentinel", "default")

	// Set pause annotation
	inst.Sentinel.Spec.PodAnnotations = map[string]string{
		builder.PauseAnnotationKey: "2026-03-14T00:00:00Z",
	}

	// ensurePauseStatefulSet: STS not found → returns nil
	clientMock.On("GetStatefulSet", ctx, "default", mock.AnythingOfType("string")).
		Return(nil, kerrors.NewNotFound(schema.GroupResource{Resource: "statefulsets"}, "rfs-test-sentinel"))

	// Nodes() returns 0 → actor returns Pause
	inst.nodeCount = 0

	a := NewEnsureResourceActor(clientMock, logr.Discard())
	result := a.Do(ctx, inst)

	assert.NotNil(t, result)
	assert.Equal(t, actor.CommandPaused, result.NextCommand())
	clientMock.AssertExpectations(t)
}

// TestSentinelActorEnsureResource_Pause_PodsExist verifies that when the pause
// annotation is set but sentinel nodes still exist, the actor returns Requeue.
func TestSentinelActorEnsureResource_Pause_PodsExist(t *testing.T) {
	ctx := context.Background()
	clientMock := &mocks.ClientSet{}
	inst := newTestSentinelInstance("test-sentinel", "default")

	// Set pause annotation
	inst.Sentinel.Spec.PodAnnotations = map[string]string{
		builder.PauseAnnotationKey: "2026-03-14T00:00:00Z",
	}

	// ensurePauseStatefulSet: STS found with replicas=0 → no update needed
	sts := &appsv1.StatefulSet{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "rfs-test-sentinel",
			Namespace: "default",
		},
		Spec: appsv1.StatefulSetSpec{
			Replicas: ptr.To(int32(0)),
		},
	}
	clientMock.On("GetStatefulSet", ctx, "default", mock.AnythingOfType("string")).
		Return(sts, nil)

	// Nodes() returns 1 → actor returns Requeue
	inst.nodeCount = 1

	a := NewEnsureResourceActor(clientMock, logr.Discard())
	result := a.Do(ctx, inst)

	assert.NotNil(t, result)
	assert.Equal(t, actor.CommandRequeue, result.NextCommand())
	clientMock.AssertExpectations(t)
}

// TestSentinelActorEnsureResource_Pause_STSScaleDown verifies that when the STS has
// non-zero replicas and pause is requested, the actor scales the STS to zero.
func TestSentinelActorEnsureResource_Pause_STSScaleDown(t *testing.T) {
	ctx := context.Background()
	clientMock := &mocks.ClientSet{}
	inst := newTestSentinelInstance("test-sentinel", "default")

	inst.Sentinel.Spec.PodAnnotations = map[string]string{
		builder.PauseAnnotationKey: "2026-03-14T00:00:00Z",
	}

	// STS with replicas=3 → actor scales to 0
	sts := &appsv1.StatefulSet{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "rfs-test-sentinel",
			Namespace: "default",
		},
		Spec: appsv1.StatefulSetSpec{
			Replicas: ptr.To(int32(3)),
		},
	}
	clientMock.On("GetStatefulSet", ctx, "default", mock.AnythingOfType("string")).
		Return(sts, nil)
	clientMock.On("UpdateStatefulSet", ctx, "default", mock.Anything).Return(nil)

	inst.nodeCount = 0

	a := NewEnsureResourceActor(clientMock, logr.Discard())
	result := a.Do(ctx, inst)

	assert.NotNil(t, result)
	assert.Equal(t, actor.CommandPaused, result.NextCommand())
	clientMock.AssertCalled(t, "UpdateStatefulSet", ctx, "default", mock.Anything)
	clientMock.AssertExpectations(t)
}

// TestEnsurePodDisruptionBudgetNoticesOverwrites: the budget is updated when
// its overwrites are added or removed, although its spec stays the same.
func TestEnsurePodDisruptionBudgetNoticesOverwrites(t *testing.T) {
	labels := core.Overwrite{Kind: core.OverwriteKindPodDisruptionBudget, Patch: apiextensionsv1.JSON{Raw: []byte(`{"metadata":{"labels":{"team":"cache"}}}`)}}
	newInst := func(overwrites ...core.Overwrite) *testutil.FakeSentinelInstance {
		return testutil.NewFakeSentinelInstance(&v1alpha1.Sentinel{
			ObjectMeta: metav1.ObjectMeta{Name: "demo", Namespace: "default"},
			Spec:       v1alpha1.SentinelSpec{Replicas: 3, Overwrites: overwrites},
		})
	}
	live := func(overwrites ...core.Overwrite) *policyv1.PodDisruptionBudget {
		pdb, err := sentinelbuilder.GeneratePodDisruptionBudget(newInst(overwrites...))
		require.NoError(t, err)
		return pdb
	}
	for _, tc := range []struct {
		name   string
		live   *policyv1.PodDisruptionBudget
		inst   *testutil.FakeSentinelInstance
		update bool
	}{
		{"no overwrites", live(), newInst(), false},
		{"the same overwrites", live(labels), newInst(labels), false},
		{"overwrites added", live(), newInst(labels), true},
		{"overwrites removed", live(labels), newInst(), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			clientMock := &mocks.ClientSet{}
			clientMock.On("GetPodDisruptionBudget", ctx, "default", tc.live.Name).Return(tc.live, nil)
			clientMock.On("UpdatePodDisruptionBudget", ctx, "default", mock.Anything).Return(nil).Maybe()

			a := &actorEnsureResource{client: clientMock, logger: logr.Discard()}
			assert.Nil(t, a.ensurePodDisruptionBudget(ctx, tc.inst, logr.Discard()))
			if tc.update {
				clientMock.AssertCalled(t, "UpdatePodDisruptionBudget", ctx, "default", mock.Anything)
			} else {
				clientMock.AssertNotCalled(t, "UpdatePodDisruptionBudget", ctx, "default", mock.Anything)
			}
		})
	}
}

// podSentinelNode is a sentinel node backed by the pod the test gives it.
type podSentinelNode struct {
	types.SentinelNode
	pod *corev1.Pod
}

func (n podSentinelNode) Definition() *corev1.Pod { return n.pod }
func (n podSentinelNode) IsTerminating() bool     { return n.pod.DeletionTimestamp != nil }

// readySentinelReplication is a StatefulSet whose status counts all its pods
// ready.
type readySentinelReplication struct {
	types.SentinelReplication
	sts   *appsv1.StatefulSet
	nodes []types.SentinelNode
}

func (r readySentinelReplication) Definition() *appsv1.StatefulSet { return r.sts }
func (r readySentinelReplication) IsReady() bool                   { return true }
func (r readySentinelReplication) Nodes() []types.SentinelNode     { return r.nodes }

type replicatedSentinel struct {
	*testutil.FakeSentinelInstance
	replication types.SentinelReplication
}

func (r replicatedSentinel) Replication() types.SentinelReplication { return r.replication }

// withSentinelPods gives inst a StatefulSet of pods that have been Ready for
// an hour; the one named deleting is shutting down, and still Ready until it
// stops.
func withSentinelPods(inst *testutil.FakeSentinelInstance, deleting string) replicatedSentinel {
	sen := inst.Definition()
	var nodes []types.SentinelNode
	for i := range int(sen.Spec.Replicas) {
		pod := &corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: fmt.Sprintf("%s-%d", sentinelbuilder.SentinelStatefulSetName(sen.Name), i), Namespace: sen.Namespace},
			Status: corev1.PodStatus{Conditions: []corev1.PodCondition{{
				Type: corev1.PodReady, Status: corev1.ConditionTrue, LastTransitionTime: metav1.NewTime(time.Now().Add(-time.Hour)),
			}}},
		}
		if pod.Name == deleting {
			pod.DeletionTimestamp = ptr.To(metav1.Now())
		}
		nodes = append(nodes, podSentinelNode{pod: pod})
	}
	sts := &appsv1.StatefulSet{
		Spec:   appsv1.StatefulSetSpec{Replicas: ptr.To(sen.Spec.Replicas)},
		Status: appsv1.StatefulSetStatus{ReadyReplicas: sen.Spec.Replicas},
	}
	return replicatedSentinel{FakeSentinelInstance: inst, replication: readySentinelReplication{sts: sts, nodes: nodes}}
}

// TestPodRestartsWaitForTheDeletedPod: after changing a pod Service the actor
// deletes that pod, so the pod reads its new address when it starts, and does
// the next one on a later reconcile. A deleted pod stays Ready while it shuts
// down, so without waiting for it to go the next reconcile would delete
// another sentinel before the first is back.
func TestPodRestartsWaitForTheDeletedPod(t *testing.T) {
	must := func(svc *corev1.Service, err error) *corev1.Service {
		t.Helper()
		require.NoError(t, err)
		return svc
	}
	newSentinel := func(access core.InstanceAccess) *v1alpha1.Sentinel {
		return &v1alpha1.Sentinel{
			ObjectMeta: metav1.ObjectMeta{Name: "demo", Namespace: "default"},
			Spec: v1alpha1.SentinelSpec{
				Replicas: 3,
				Access:   v1alpha1.SentinelInstanceAccess{InstanceAccess: access},
			},
		}
	}

	t.Run("pod Services", func(t *testing.T) {
		// spec.access.annotations changed, and rfs-demo-2 was restarted for it.
		access := core.InstanceAccess{ServiceType: corev1.ServiceTypeClusterIP, Annotations: map[string]string{"note": "new"}}
		old, updated := newSentinel(core.InstanceAccess{ServiceType: corev1.ServiceTypeClusterIP}), newSentinel(access)
		live := map[string]*corev1.Service{
			"rfs-demo-0": must(sentinelbuilder.GeneratePodService(testutil.NewFakeSentinelInstance(old), 0)),
			"rfs-demo-1": must(sentinelbuilder.GeneratePodService(testutil.NewFakeSentinelInstance(old), 1)),
			"rfs-demo-2": must(sentinelbuilder.GeneratePodService(testutil.NewFakeSentinelInstance(updated), 2)),
		}
		for _, tc := range []struct {
			name     string
			deleting string
			wait     bool
		}{
			{"while rfs-demo-2 shuts down", "rfs-demo-2", true},
			{"once rfs-demo-2 is back", "", false},
		} {
			t.Run(tc.name, func(t *testing.T) {
				ctx := context.Background()
				clientMock := &mocks.ClientSet{}
				for name, svc := range live {
					clientMock.On("GetService", ctx, "default", name).Return(svc.DeepCopy(), nil)
				}
				clientMock.On("UpdateService", ctx, "default", mock.Anything).Return(nil).Maybe()
				clientMock.On("GetPod", ctx, "default", mock.Anything).Return(nil, nil).Maybe()

				a := &actorEnsureResource{client: clientMock, logger: logr.Discard()}
				ret := a.ensureValkeyPodService(ctx, withSentinelPods(testutil.NewFakeSentinelInstance(newSentinel(access)), tc.deleting), logr.Discard())
				if tc.wait {
					assert.Equal(t, actor.Requeue(), ret)
					clientMock.AssertNotCalled(t, "UpdateService", ctx, "default", mock.Anything)
				} else {
					assert.Nil(t, ret)
					clientMock.AssertCalled(t, "UpdateService", ctx, "default", mock.MatchedBy(func(svc *corev1.Service) bool { return svc.Name == "rfs-demo-1" }))
				}
			})
		}
	})

	t.Run("node port Services", func(t *testing.T) {
		// rfs-demo-2 has a node port outside spec.access.ports; rfs-demo-0 was
		// moved to one of them and restarted.
		access := core.InstanceAccess{ServiceType: corev1.ServiceTypeNodePort, Ports: "30001,30002,30003"}
		sen := newSentinel(access)
		live := map[string]*corev1.Service{
			"rfs-demo-0": must(sentinelbuilder.GeneratePodNodePortService(testutil.NewFakeSentinelInstance(sen), 0, 30001)),
			"rfs-demo-1": must(sentinelbuilder.GeneratePodNodePortService(testutil.NewFakeSentinelInstance(sen), 1, 30002)),
			"rfs-demo-2": must(sentinelbuilder.GeneratePodNodePortService(testutil.NewFakeSentinelInstance(sen), 2, 31000)),
		}
		for _, tc := range []struct {
			name     string
			deleting string
			wait     bool
		}{
			{"while rfs-demo-0 shuts down", "rfs-demo-0", true},
			{"once rfs-demo-0 is back", "", false},
		} {
			t.Run(tc.name, func(t *testing.T) {
				ctx := context.Background()
				clientMock := &mocks.ClientSet{}
				var items []corev1.Service
				for _, name := range []string{"rfs-demo-0", "rfs-demo-1", "rfs-demo-2"} {
					items = append(items, *live[name])
					clientMock.On("GetService", ctx, "default", name).Return(live[name].DeepCopy(), nil)
				}
				clientMock.On("GetServiceByLabels", ctx, "default", mock.Anything).Return(&corev1.ServiceList{Items: items}, nil)
				clientMock.On("UpdateService", ctx, "default", mock.Anything).Return(nil).Maybe()
				clientMock.On("GetPod", ctx, "default", mock.Anything).Return(nil, nil).Maybe()

				a := &actorEnsureResource{client: clientMock, logger: logr.Discard()}
				ret := a.ensureValkeySpecifiedNodePortService(ctx, withSentinelPods(testutil.NewFakeSentinelInstance(sen), tc.deleting), logr.Discard())
				if tc.wait {
					assert.Equal(t, actor.Requeue(), ret)
					clientMock.AssertNotCalled(t, "UpdateService", ctx, "default", mock.Anything)
				} else {
					assert.Nil(t, ret)
					clientMock.AssertCalled(t, "UpdateService", ctx, "default", mock.MatchedBy(func(svc *corev1.Service) bool {
						return svc.Name == "rfs-demo-2" && svc.Spec.Ports[0].NodePort == 30003
					}))
				}
			})
		}
	})
}

// TestEnsureServiceNoticesOverwrites: IsServiceChanged misses overwrites that
// are removed; the checksum catches them. A changed pod Service restarts its
// pod, unless the node ports come from spec.access.ports.
func TestEnsureServiceNoticesOverwrites(t *testing.T) {
	label := func(target core.OverwriteTarget) core.Overwrite {
		return core.Overwrite{Kind: core.OverwriteKindService, Target: target,
			Patch: apiextensionsv1.JSON{Raw: []byte(`{"metadata":{"labels":{"team":"cache"}}}`)}}
	}
	headless, pod := label(core.OverwriteTargetHeadless), label(core.OverwriteTargetPod)
	clusterIP := core.InstanceAccess{ServiceType: corev1.ServiceTypeClusterIP}
	nodePort := core.InstanceAccess{ServiceType: corev1.ServiceTypeNodePort, Ports: "30001,30002,30003"}
	newInst := func(access core.InstanceAccess, overwrites ...core.Overwrite) *testutil.FakeSentinelInstance {
		return testutil.NewFakeSentinelInstance(&v1alpha1.Sentinel{
			ObjectMeta: metav1.ObjectMeta{Name: "demo", Namespace: "default"},
			Spec: v1alpha1.SentinelSpec{
				Replicas:   3,
				Access:     v1alpha1.SentinelInstanceAccess{InstanceAccess: access},
				Overwrites: overwrites,
			},
		})
	}
	// live holds the Services as the operator wrote them for overwrites.
	live := func(access core.InstanceAccess, overwrites ...core.Overwrite) (map[string]*corev1.Service, []corev1.Service) {
		inst := newInst(access, overwrites...)
		svc, err := sentinelbuilder.GenerateSentinelHeadlessService(inst)
		require.NoError(t, err)
		ret := map[string]*corev1.Service{svc.Name: svc}
		var pods []corev1.Service
		for i := range 3 {
			var port int32
			if access.Ports != "" {
				port = int32(30001 + i)
			}
			svc, err := sentinelbuilder.GeneratePodNodePortService(inst, i, port)
			require.NoError(t, err)
			ret[svc.Name] = svc
			pods = append(pods, *svc)
		}
		return ret, pods
	}
	for _, tc := range []struct {
		name       string
		access     core.InstanceAccess
		live, inst []core.Overwrite
		updated    []string
		restarted  string
	}{
		{"no overwrites", clusterIP, nil, nil, nil, ""},
		{"the same overwrites", clusterIP, []core.Overwrite{headless, pod}, []core.Overwrite{headless, pod}, nil, ""},
		{"headless overwrites removed", clusterIP, []core.Overwrite{headless}, nil, []string{"rfs-demo"}, ""},
		// One pod per reconcile, starting with the last.
		{"pod overwrites removed", clusterIP, []core.Overwrite{pod}, nil, []string{"rfs-demo-2"}, "rfs-demo-2"},
		// This path compares with the live Service first, so an added label
		// is what only the checksum catches.
		{"node port overwrites added", nodePort, nil, []core.Overwrite{pod}, []string{"rfs-demo-0", "rfs-demo-1", "rfs-demo-2"}, ""},
		{"node port overwrites removed", nodePort, []core.Overwrite{pod}, nil, []string{"rfs-demo-0", "rfs-demo-1", "rfs-demo-2"}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			services, pods := live(tc.access, tc.live...)
			clientMock := &mocks.ClientSet{}
			clientMock.On("GetServiceByLabels", ctx, "default", mock.Anything).Return(&corev1.ServiceList{Items: pods}, nil)
			for name, svc := range services {
				clientMock.On("GetService", ctx, "default", name).Return(svc, nil)
			}
			var updated []string
			clientMock.On("UpdateService", ctx, "default", mock.Anything).Return(nil).
				Run(func(args mock.Arguments) { updated = append(updated, args.Get(2).(*corev1.Service).Name) }).Maybe()
			clientMock.On("GetPod", ctx, "default", mock.Anything).Return(&corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: tc.restarted}}, nil).Maybe()
			clientMock.On("DeletePod", ctx, "default", tc.restarted).Return(nil).Maybe()

			a := &actorEnsureResource{client: clientMock, logger: logr.Discard()}
			ret := a.ensureService(ctx, newInst(tc.access, tc.inst...), logr.Discard())
			assert.Equal(t, tc.updated, updated)
			if tc.restarted != "" {
				assert.NotNil(t, ret)
				clientMock.AssertCalled(t, "DeletePod", ctx, "default", tc.restarted)
			} else {
				assert.Nil(t, ret)
				clientMock.AssertNotCalled(t, "DeletePod", ctx, "default", mock.Anything)
			}
		})
	}
}

// TestEnsureServiceWithoutIPFamily: a Sentinel without spec.access.ipFamilyPrefer leaves the
// IP families of its Services to the API server. The actor took what the API server filled in
// for a change of the pod Services: it restarted the last pod, again and again, and never got
// to the StatefulSet.
func TestEnsureServiceWithoutIPFamily(t *testing.T) {
	for _, access := range []core.InstanceAccess{
		{ServiceType: corev1.ServiceTypeClusterIP},
		{ServiceType: corev1.ServiceTypeNodePort, Ports: "30001,30002,30003"},
	} {
		t.Run(string(access.ServiceType), func(t *testing.T) {
			ctx := context.Background()
			inst := testutil.NewFakeSentinelInstance(&v1alpha1.Sentinel{
				ObjectMeta: metav1.ObjectMeta{Name: "demo", Namespace: "default"},
				Spec: v1alpha1.SentinelSpec{
					Replicas: 3,
					Access:   v1alpha1.SentinelInstanceAccess{InstanceAccess: access},
				},
			})

			headless, err := sentinelbuilder.GenerateSentinelHeadlessService(inst)
			require.NoError(t, err)
			live := []corev1.Service{*headless}
			for i := range 3 {
				var port int32
				if access.Ports != "" {
					port = int32(30001 + i)
				}
				svc, err := sentinelbuilder.GeneratePodNodePortService(inst, i, port)
				require.NoError(t, err)
				live = append(live, *svc)
			}

			clientMock := &mocks.ClientSet{}
			for i := range live {
				require.Empty(t, live[i].Spec.IPFamilies)
				live[i].Spec.IPFamilies = []corev1.IPFamily{corev1.IPv4Protocol}
				live[i].Spec.IPFamilyPolicy = ptr.To(corev1.IPFamilyPolicySingleStack)
				clientMock.On("GetService", ctx, "default", live[i].Name).Return(&live[i], nil)
			}
			clientMock.On("GetServiceByLabels", ctx, "default", mock.Anything).Return(&corev1.ServiceList{Items: live}, nil)
			clientMock.On("UpdateService", ctx, "default", mock.Anything).Return(nil).Maybe()
			clientMock.On("GetPod", ctx, "default", mock.Anything).Return(&corev1.Pod{}, nil).Maybe()
			clientMock.On("DeletePod", ctx, "default", mock.Anything).Return(nil).Maybe()

			a := &actorEnsureResource{client: clientMock, logger: logr.Discard()}
			assert.Nil(t, a.ensureService(ctx, inst, logr.Discard()))
			clientMock.AssertNotCalled(t, "UpdateService", ctx, "default", mock.Anything)
			clientMock.AssertNotCalled(t, "DeletePod", ctx, "default", mock.Anything)
		})
	}
}

// TestEnsureNodePortServiceFitsTheOldType: when spec.access.ports turns the
// pod Services from ClusterIP into NodePort, the actor first updates them with
// their old type. An externalTrafficPolicy from the overwrites, which only the
// NodePort type takes, must wait for that, or the API server rejects the update
// on every reconcile.
func TestEnsureNodePortServiceFitsTheOldType(t *testing.T) {
	newInst := func(access core.InstanceAccess, overwrites ...core.Overwrite) *testutil.FakeSentinelInstance {
		return testutil.NewFakeSentinelInstance(&v1alpha1.Sentinel{
			ObjectMeta: metav1.ObjectMeta{Name: "demo", Namespace: "default"},
			Spec: v1alpha1.SentinelSpec{
				Replicas:   3,
				Access:     v1alpha1.SentinelInstanceAccess{InstanceAccess: access},
				Overwrites: overwrites,
			},
		})
	}
	live := newInst(core.InstanceAccess{ServiceType: corev1.ServiceTypeClusterIP})
	pods := []corev1.Service{}
	services := map[string]*corev1.Service{}
	for i := range 3 {
		svc, err := sentinelbuilder.GeneratePodService(live, i)
		require.NoError(t, err)
		svc.Spec.Type = corev1.ServiceTypeClusterIP
		pods = append(pods, *svc)
		services[svc.Name] = svc
	}
	headless, err := sentinelbuilder.GenerateSentinelHeadlessService(live)
	require.NoError(t, err)
	services[headless.Name] = headless

	ctx := context.Background()
	clientMock := &mocks.ClientSet{}
	clientMock.On("GetServiceByLabels", ctx, "default", mock.Anything).Return(&corev1.ServiceList{Items: pods}, nil)
	for name, svc := range services {
		clientMock.On("GetService", ctx, "default", name).Return(svc, nil)
	}
	// The pods exist; without a pod to restart, step 3 goes on to the next Service.
	clientMock.On("GetPod", ctx, "default", mock.Anything).Return(nil, nil)
	var types []corev1.ServiceType
	clientMock.On("UpdateService", ctx, "default", mock.Anything).Return(nil).Run(func(args mock.Arguments) {
		svc := args.Get(2).(*corev1.Service)
		types = append(types, svc.Spec.Type)
		if svc.Spec.Type == corev1.ServiceTypeClusterIP {
			assert.Empty(t, svc.Spec.ExternalTrafficPolicy, "the API server rejects it on a ClusterIP Service")
		}
	})

	inst := newInst(core.InstanceAccess{ServiceType: corev1.ServiceTypeNodePort, Ports: "30001,30002,30003"}, core.Overwrite{
		Kind:   core.OverwriteKindService,
		Target: core.OverwriteTargetPod,
		Patch:  apiextensionsv1.JSON{Raw: []byte(`{"metadata":{"labels":{"team":"cache"}},"spec":{"externalTrafficPolicy":"Local"}}`)},
	})
	a := &actorEnsureResource{client: clientMock, logger: logr.Discard()}
	assert.Nil(t, a.ensureService(ctx, inst, logr.Discard()))
	assert.Contains(t, types, corev1.ServiceTypeClusterIP, "the overwrites changed, so the Services are updated with their old type first")
	assert.Contains(t, types, corev1.ServiceTypeNodePort)
}

// aclConfigMap returns the ACL ConfigMap of the sentinel demo, with the names of the password
// secrets of its default user.
func aclConfigMap(t *testing.T, secrets ...string) *corev1.ConfigMap {
	defaultUser := map[string]any{"name": "default", "role": "Developer", "rules": []any{
		map[string]any{"categories": []string{"all"}, "keyPatterns": []string{"*"}, "channels": []string{"*"}},
	}}
	if secrets[0] != "" {
		defaultUser["password"] = map[string]string{"secretName": secrets[0]}
	}
	for _, name := range secrets[1:] {
		defaultUser["additionalPasswords"] = []any{map[string]string{"secretName": name}}
	}
	data, err := json.Marshal(defaultUser)
	require.NoError(t, err)
	return &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: "rfs-acl-demo", Namespace: "default"},
		Data:       map[string]string{"default": string(data)},
	}
}

// TestEnsureACLConfigMap: the ConfigMap has the password of the sentinel nodes and, once that
// has changed, the one before it. Another user in it stays as it is.
func TestEnsureACLConfigMap(t *testing.T) {
	const app = `{"name":"app","rules":[{"allowedCommands":["sentinel|get-master-addr-by-name"]}]}`
	for _, tc := range []struct {
		name   string
		live   []string // the secrets in the ConfigMap so far, nil if there is none
		secret string
		want   []string // the secrets written, nil for nothing
	}{
		{"new instance", nil, "first", []string{"first"}},
		{"new instance without a password", nil, "", []string{""}},
		{"no change", []string{"second", "first"}, "second", nil},
		{"no password, no change", []string{""}, "", nil},
		{"another secret", []string{"first"}, "second", []string{"second", "first"}},
		{"another one again", []string{"second", "first"}, "third", []string{"third", "second"}},
		{"first password", []string{""}, "first", []string{"first"}},
		{"password removed", []string{"first"}, "", []string{"", "first"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, clientMock := context.Background(), &mocks.ClientSet{}
			if tc.live == nil {
				clientMock.On("GetConfigMap", ctx, "default", "rfs-acl-demo").Return(nil, kerrors.NewNotFound(schema.GroupResource{}, ""))
			} else {
				live := aclConfigMap(t, tc.live...)
				live.Data["app"] = app
				clientMock.On("GetConfigMap", ctx, "default", "rfs-acl-demo").Return(live, nil)
			}
			var written *corev1.ConfigMap
			for _, method := range []string{"CreateIfNotExistsConfigMap", "UpdateConfigMap"} {
				clientMock.On(method, ctx, "default", mock.Anything).
					Run(func(args mock.Arguments) { written = args.Get(2).(*corev1.ConfigMap) }).Return(nil)
			}

			inst := testutil.NewFakeSentinelInstance(&v1alpha1.Sentinel{
				ObjectMeta: metav1.ObjectMeta{Name: "demo", Namespace: "default"},
				Spec:       v1alpha1.SentinelSpec{Access: v1alpha1.SentinelInstanceAccess{DefaultPasswordSecret: tc.secret}},
			})
			a := &actorEnsureResource{client: clientMock, logger: logr.Discard()}
			require.Nil(t, a.ensureACLConfigMap(ctx, inst, logr.Discard()))
			if tc.want == nil {
				assert.Nil(t, written)
				return
			}
			require.NotNil(t, written)
			assert.Equal(t, "rfs-acl-demo", written.Name)
			assert.JSONEq(t, aclConfigMap(t, tc.want...).Data["default"], written.Data["default"])
			if tc.live != nil {
				assert.Equal(t, app, written.Data["app"])
			}
		})
	}
}

// TestSentinelNodesWaitForTheACLConfigMap: no sentinel node restarts with another password
// before the ConfigMap tells its clients of it.
func TestSentinelNodesWaitForTheACLConfigMap(t *testing.T) {
	clientMock := &mocks.ClientSet{}
	for _, method := range []string{"CreateOrUpdateServiceAccount", "CreateOrUpdateRole", "CreateOrUpdateRoleBinding"} {
		clientMock.On(method, mock.Anything, "default", mock.Anything).Return(nil).Maybe()
	}
	clientMock.On("CreateOrUpdateClusterRole", mock.Anything, mock.Anything).Return(nil).Maybe()
	clientMock.On("GetClusterRoleBinding", mock.Anything, mock.Anything).Return(nil, kerrors.NewNotFound(schema.GroupResource{}, "")).Maybe()
	clientMock.On("CreateClusterRoleBinding", mock.Anything, mock.Anything).Return(nil).Maybe()
	clientMock.On("GetConfigMap", mock.Anything, "default", "rfs-demo").Return(&corev1.ConfigMap{}, nil)
	clientMock.On("UpdateIfConfigMapChanged", mock.Anything, mock.Anything).Return(nil)
	clientMock.On("GetConfigMap", mock.Anything, "default", "rfs-acl-demo").Return(aclConfigMap(t, "first"), nil)
	clientMock.On("UpdateConfigMap", mock.Anything, "default", mock.Anything).Return(fmt.Errorf("no answer"))

	inst := testutil.NewFakeSentinelInstance(&v1alpha1.Sentinel{
		ObjectMeta: metav1.ObjectMeta{Name: "demo", Namespace: "default"},
		Spec:       v1alpha1.SentinelSpec{Replicas: 3, Access: v1alpha1.SentinelInstanceAccess{DefaultPasswordSecret: "second"}},
	})
	// a call for the StatefulSet is not expected, and would panic
	require.NotNil(t, NewEnsureResourceActor(clientMock, logr.Discard()).Do(context.Background(), inst))
}
