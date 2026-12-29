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

package e2e

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/chideat/valkey-operator/api/core"
	rdsv1alpha1 "github.com/chideat/valkey-operator/api/rds/v1alpha1"
	"github.com/chideat/valkey-operator/api/v1alpha1"
	security "github.com/chideat/valkey-operator/pkg/security/password"
	"github.com/chideat/valkey-operator/pkg/types/user"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/valkey-io/valkey-go"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
)

// isVersionSkipped returns true if the given version is in the SKIP_VERSIONS list.
func isVersionSkipped(v string) bool {
	return slices.Contains(skipVersions, v)
}

// commonAdditionalSpecs returns Spec entries shared across cluster, failover, and replication
// test cases (ACL enforcement, auth rejection, config hot-reload, data types, version-gated).
func commonAdditionalSpecs(archLabel string) []Spec {
	return []Spec{
		{
			Name:   "ACL enforcement: restricted user cannot run write commands",
			Labels: []string{archLabel, "acl"},
			Func: func(ctx context.Context, inst *rdsv1alpha1.Valkey) {
				Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(inst), inst)).To(Succeed())
				readPassword, _ := security.GeneratePassword(12)
				createReadOnlyUser(ctx, inst, "e2e-readonly", readPassword)

				c, err := newValkeyClient(ctx, inst, "e2e-readonly", readPassword)
				Expect(err).To(Succeed())
				defer c.Close()

				By("checking write is denied with NOPERM")
				err = c.Do(ctx, c.B().Set().Key("acl-write-test").Value("val").Build()).Error()
				Expect(err).To(HaveOccurred())
				Expect(err.Error()).To(ContainSubstring("NOPERM"))

				By("checking read is allowed (no NOPERM)")
				getErr := c.Do(ctx, c.B().Get().Key("key-0").Build()).Error()
				if getErr != nil {
					Expect(getErr.Error()).NotTo(ContainSubstring("NOPERM"))
				}
			},
		},
		{
			Name:   "wrong password is rejected",
			Labels: []string{archLabel, "auth"},
			Func: func(ctx context.Context, inst *rdsv1alpha1.Valkey) {
				Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(inst), inst)).To(Succeed())
				_, err := newValkeyClient(ctx, inst, valkeyDefaultUsername, "totally-wrong-password-xyz-123")
				Expect(err).To(HaveOccurred())
			},
		},
		{
			// The operator gives the default user of every instance it creates a
			// password, so a client without one is turned away (issue #104).
			Name:   "a client without the default user's password is rejected",
			Labels: []string{archLabel, "auth"},
			Func: func(ctx context.Context, inst *rdsv1alpha1.Valkey) {
				Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(inst), inst)).To(Succeed())
				_, err := newValkeyClient(ctx, inst, "", "")
				Expect(err).To(HaveOccurred())
			},
		},
		{
			Name:   "custom config change propagates to pods",
			Labels: []string{archLabel, "config"},
			Func: func(ctx context.Context, inst *rdsv1alpha1.Valkey) {
				Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(inst), inst)).To(Succeed())
				if inst.Spec.CustomConfigs == nil {
					inst.Spec.CustomConfigs = map[string]string{}
				}
				inst.Spec.CustomConfigs["slowlog-log-slower-than"] = "9999"
				Expect(k8sClient.Update(ctx, inst)).To(Succeed())

				time.Sleep(time.Second * 30)
				waitInstanceStatusReady(ctx, inst, time.Minute*5)

				Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(inst), inst)).To(Succeed())
				checkInstanceConfig(ctx, inst, valkeyDefaultUsername, defaultUserPassword(ctx, inst), "slowlog-log-slower-than", "9999")
			},
		},
		{
			// The operator applies a user again whenever it reconciles it: when the user
			// changes, and for every user each time the operator starts. Rules that keep a
			// channel must keep the user's subscribers connected.
			Name:   "re-applying a user keeps its subscribers",
			Labels: []string{archLabel, "user", "pubsub"},
			Func: func(ctx context.Context, inst *rdsv1alpha1.Valkey) {
				Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(inst), inst)).To(Succeed())
				const username, channel = "subscriber", "e2e-subscriber"
				password, _ := security.GeneratePassword(12)
				createInstanceUser(ctx, inst, username, password, "+@all ~* &* -acl")

				sub, err := newValkeyClient(ctx, inst, username, password)
				Expect(err).To(Succeed())
				defer sub.Close()
				subCtx, cancel := context.WithCancel(ctx)
				defer cancel()
				received := make(chan string, 64)
				ended := make(chan error, 1)
				go func() {
					defer GinkgoRecover()
					ended <- sub.Receive(subCtx, sub.B().Subscribe().Channel(channel).Build(), func(m valkey.PubSubMessage) {
						received <- m.Message
					})
				}()

				pub, err := newValkeyClient(ctx, inst, valkeyDefaultUsername, defaultUserPassword(ctx, inst))
				Expect(err).To(Succeed())
				defer pub.Close()
				publishUntilReceived := func(msg string) {
					Eventually(func() bool {
						_ = pub.Do(ctx, pub.B().Publish().Channel(channel).Message(msg).Build()).Error()
						for {
							select {
							case m := <-received:
								if m == msg {
									return true
								}
							case <-time.After(time.Second):
								return false
							}
						}
					}).WithTimeout(time.Minute).WithPolling(time.Second).Should(BeTrue(), "the subscriber did not receive %q", msg)
				}
				publishUntilReceived("before")

				By("changing the user's rules, which the operator applies to every node")
				var u v1alpha1.User
				Expect(k8sClient.Get(ctx, client.ObjectKey{Namespace: inst.Namespace, Name: generateValkeyUserInstanceName(inst, username)}, &u)).To(Succeed())
				u.Spec.AclRules = "+@all ~* &* -acl -echo"
				Expect(k8sClient.Update(ctx, &u)).To(Succeed())
				// applied once a new connection of the user is refused ECHO, which is harmless and,
				// unlike DEBUG, not refused by a server option before the ACL check
				Eventually(func() error {
					c, err := newValkeyClient(ctx, inst, username, password)
					if err != nil {
						return err
					}
					defer c.Close()
					err = c.Do(ctx, c.B().Echo().Message("e2e").Build()).Error()
					if err != nil && strings.Contains(err.Error(), "NOPERM") {
						return nil
					}
					return fmt.Errorf("ECHO is still allowed: %v", err)
				}).WithTimeout(time.Minute * 2).WithPolling(time.Second * 5).Should(Succeed())
				Eventually(func() v1alpha1.UserPhase {
					_ = k8sClient.Get(ctx, client.ObjectKeyFromObject(&u), &u)
					return u.Status.Phase
				}).WithTimeout(time.Minute).WithPolling(time.Second * 5).Should(Equal(v1alpha1.UserReady))

				publishUntilReceived("after")
				Expect(ended).NotTo(Receive(), "the subscription ended when the user was applied again")
			},
		},
		{
			// Valkey reads set-proc-title only at startup and refuses CONFIG SET for it, so the
			// operator has to roll the pods, every shard's, for the value to reach the nodes.
			Name:    "restart-only config change rolls every pod",
			Labels:  []string{archLabel, "config", "restart-config"},
			Timeout: 30 * time.Minute,
			Func: func(ctx context.Context, inst *rdsv1alpha1.Valkey) {
				Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(inst), inst)).To(Succeed())
				if inst.Spec.CustomConfigs == nil {
					inst.Spec.CustomConfigs = map[string]string{}
				}
				inst.Spec.CustomConfigs["set-proc-title"] = "no"
				Expect(k8sClient.Update(ctx, inst)).To(Succeed())

				time.Sleep(time.Second * 30)
				waitInstanceStatusReady(ctx, inst, time.Minute*20)
				checkNodesConfig(ctx, inst, valkeyDefaultUsername, defaultUserPassword(ctx, inst), "set-proc-title", "no", time.Minute*20)
			},
		},
		{
			Name:    "a removed config gets its default on the running nodes",
			Labels:  []string{archLabel, "config", "remove-config"},
			Timeout: 15 * time.Minute,
			Func: func(ctx context.Context, inst *rdsv1alpha1.Valkey) {
				password := defaultUserPassword(ctx, inst)
				Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(inst), inst)).To(Succeed())
				if inst.Spec.CustomConfigs == nil {
					inst.Spec.CustomConfigs = map[string]string{}
				}
				inst.Spec.CustomConfigs["slowlog-max-len"] = "1234"
				Expect(k8sClient.Update(ctx, inst)).To(Succeed())
				checkNodesConfig(ctx, inst, valkeyDefaultUsername, password, "slowlog-max-len", "1234", time.Minute*5)

				By("removing the custom config")
				Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(inst), inst)).To(Succeed())
				delete(inst.Spec.CustomConfigs, "slowlog-max-len")
				Expect(k8sClient.Update(ctx, inst)).To(Succeed())
				// 128 is the default of every supported version
				checkNodesConfig(ctx, inst, valkeyDefaultUsername, password, "slowlog-max-len", "128", time.Minute*5)
			},
		},
		{
			Name:   "hash, list, sorted set, and set operations",
			Labels: []string{archLabel, "datatypes"},
			Func: func(ctx context.Context, inst *rdsv1alpha1.Valkey) {
				Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(inst), inst)).To(Succeed())
				c, err := newValkeyClient(ctx, inst, valkeyDefaultUsername, defaultUserPassword(ctx, inst))
				Expect(err).To(Succeed())
				defer c.Close()

				By("testing hash operations")
				for i := range 10 {
					key := fmt.Sprintf("hash-%d", i)
					Expect(c.Do(ctx, c.B().Hset().Key(key).FieldValue().FieldValue("f", fmt.Sprintf("v%d", i)).Build()).Error()).To(Succeed())
					val, err := c.Do(ctx, c.B().Hget().Key(key).Field("f").Build()).ToString()
					Expect(err).To(Succeed())
					Expect(val).To(Equal(fmt.Sprintf("v%d", i)))
				}

				By("testing list operations")
				for i := range 10 {
					key := fmt.Sprintf("list-%d", i)
					Expect(c.Do(ctx, c.B().Lpush().Key(key).Element(fmt.Sprintf("item%d", i)).Build()).Error()).To(Succeed())
					vals, err := c.Do(ctx, c.B().Lrange().Key(key).Start(0).Stop(-1).Build()).AsStrSlice()
					Expect(err).To(Succeed())
					Expect(vals).To(ContainElement(fmt.Sprintf("item%d", i)))
				}

				By("testing sorted set operations")
				for i := range 10 {
					key := fmt.Sprintf("zset-%d", i)
					Expect(c.Do(ctx, c.B().Zadd().Key(key).ScoreMember().ScoreMember(float64(i), fmt.Sprintf("m%d", i)).Build()).Error()).To(Succeed())
					members, err := c.Do(ctx, c.B().Zrange().Key(key).Min("0").Max("-1").Build()).AsStrSlice()
					Expect(err).To(Succeed())
					Expect(members).To(ContainElement(fmt.Sprintf("m%d", i)))
				}

				By("testing set operations")
				for i := range 10 {
					key := fmt.Sprintf("set-%d", i)
					Expect(c.Do(ctx, c.B().Sadd().Key(key).Member(fmt.Sprintf("m%d", i)).Build()).Error()).To(Succeed())
					members, err := c.Do(ctx, c.B().Smembers().Key(key).Build()).AsStrSlice()
					Expect(err).To(Succeed())
					Expect(members).To(ContainElement(fmt.Sprintf("m%d", i)))
				}
			},
		},
		{
			Name:   "latency-tracking enabled for Valkey 9.0+",
			Labels: []string{archLabel, "config", "version"},
			Func: func(ctx context.Context, inst *rdsv1alpha1.Valkey) {
				Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(inst), inst)).To(Succeed())
				skipIfVersionLessThan(inst, "9.0")
				checkInstanceConfig(ctx, inst, valkeyDefaultUsername, defaultUserPassword(ctx, inst), "latency-tracking", "yes")
			},
		},
	}
}

func newClusterExtraInstance(version string, accessType corev1.ServiceType) *rdsv1alpha1.Valkey {
	inst := &rdsv1alpha1.Valkey{
		ObjectMeta: metav1.ObjectMeta{
			Name:      fmt.Sprintf("cluster-extra-%s-%s", strings.ReplaceAll(version, ".", "-"), accessSuffix(accessType)),
			Namespace: testNamespace,
		},
		Spec: rdsv1alpha1.ValkeySpec{
			Arch:    core.ValkeyCluster,
			Version: version,
			Replicas: &rdsv1alpha1.ValkeyReplicas{
				Shards:          3,
				ReplicasOfShard: 2,
			},
			Resources: corev1.ResourceRequirements{
				Limits: corev1.ResourceList{
					corev1.ResourceCPU:    resource.MustParse("200m"),
					corev1.ResourceMemory: resource.MustParse("200Mi"),
				},
				Requests: corev1.ResourceList{
					corev1.ResourceCPU:    resource.MustParse("200m"),
					corev1.ResourceMemory: resource.MustParse("200Mi"),
				},
			},
			Access: core.InstanceAccess{
				ServiceType: accessType,
			},
			Exporter:       &rdsv1alpha1.ValkeyExporter{},
			AffinityPolicy: ptr.To(core.AntiAffinityInShard),
		},
	}
	if defaltStorageClass != "" {
		inst.Spec.Storage = &core.Storage{
			StorageClassName: ptr.To(defaltStorageClass),
		}
	}
	var tmpInst rdsv1alpha1.Valkey
	if err := k8sClient.Get(context.Background(), client.ObjectKeyFromObject(inst), &tmpInst); err == nil {
		return &tmpInst
	} else if !errors.IsNotFound(err) {
		AbortSuite(fmt.Sprintf("failed to get valkey instance: %v", err))
	}
	return inst
}

func newFailoverExtraInstance(version string, accessType corev1.ServiceType) *rdsv1alpha1.Valkey {
	inst := &rdsv1alpha1.Valkey{
		ObjectMeta: metav1.ObjectMeta{
			Name:      fmt.Sprintf("failover-extra-%s-%s", strings.ReplaceAll(version, ".", "-"), accessSuffix(accessType)),
			Namespace: testNamespace,
		},
		Spec: rdsv1alpha1.ValkeySpec{
			Arch:    core.ValkeyFailover,
			Version: version,
			Replicas: &rdsv1alpha1.ValkeyReplicas{
				ReplicasOfShard: 2,
			},
			Resources: corev1.ResourceRequirements{
				Limits: corev1.ResourceList{
					corev1.ResourceCPU:    resource.MustParse("200m"),
					corev1.ResourceMemory: resource.MustParse("200Mi"),
				},
				Requests: corev1.ResourceList{
					corev1.ResourceCPU:    resource.MustParse("200m"),
					corev1.ResourceMemory: resource.MustParse("200Mi"),
				},
			},
			Access: core.InstanceAccess{
				ServiceType: accessType,
			},
			Exporter: &rdsv1alpha1.ValkeyExporter{},
			Sentinel: &v1alpha1.SentinelSettings{
				SentinelSpec: v1alpha1.SentinelSpec{
					Replicas: 3,
				},
			},
		},
	}
	if defaltStorageClass != "" {
		inst.Spec.Storage = &core.Storage{
			StorageClassName: ptr.To(defaltStorageClass),
		}
	}
	var tmpInst rdsv1alpha1.Valkey
	if err := k8sClient.Get(context.Background(), client.ObjectKeyFromObject(inst), &tmpInst); err == nil {
		return &tmpInst
	} else if !errors.IsNotFound(err) {
		AbortSuite(fmt.Sprintf("failed to get valkey instance: %v", err))
	}
	return inst
}

func newReplicaExtraInstance(version string, accessType corev1.ServiceType) *rdsv1alpha1.Valkey {
	inst := &rdsv1alpha1.Valkey{
		ObjectMeta: metav1.ObjectMeta{
			Name:      fmt.Sprintf("replica-extra-%s-%s", strings.ReplaceAll(version, ".", "-"), accessSuffix(accessType)),
			Namespace: testNamespace,
		},
		Spec: rdsv1alpha1.ValkeySpec{
			Arch:    core.ValkeyReplica,
			Version: version,
			Replicas: &rdsv1alpha1.ValkeyReplicas{
				ReplicasOfShard: 1,
			},
			Resources: corev1.ResourceRequirements{
				Limits: corev1.ResourceList{
					corev1.ResourceCPU:    resource.MustParse("200m"),
					corev1.ResourceMemory: resource.MustParse("200Mi"),
				},
				Requests: corev1.ResourceList{
					corev1.ResourceCPU:    resource.MustParse("200m"),
					corev1.ResourceMemory: resource.MustParse("200Mi"),
				},
			},
			Access: core.InstanceAccess{
				ServiceType: accessType,
			},
			Exporter: &rdsv1alpha1.ValkeyExporter{},
		},
	}
	if defaltStorageClass != "" {
		inst.Spec.Storage = &core.Storage{
			StorageClassName: ptr.To(defaltStorageClass),
		}
	}
	var tmpInst rdsv1alpha1.Valkey
	if err := k8sClient.Get(context.Background(), client.ObjectKeyFromObject(inst), &tmpInst); err == nil {
		return &tmpInst
	} else if !errors.IsNotFound(err) {
		AbortSuite(fmt.Sprintf("failed to get valkey instance: %v", err))
	}
	return inst
}

func init() {
	// ---- Cluster extra test cases ----
	clusterExtraSpecs := append(
		[]Spec{
			{
				Name:   "deploy cluster for extra tests",
				Labels: []string{"cluster", "deploy"},
				Func: func(ctx context.Context, inst *rdsv1alpha1.Valkey) {
					By("create valkey instance")
					Expect(k8sClient.Create(ctx, inst)).To(Succeed())
					time.Sleep(time.Second * 30)
					waitInstanceStatusReady(ctx, inst, time.Minute*5)
					waitDefaultUserReady(ctx, inst)
					Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(inst), inst)).To(Succeed())
					checkInstanceWrite(ctx, inst, valkeyDefaultUsername, defaultUserPassword(ctx, inst))
				},
			},
		},
		append(
			commonAdditionalSpecs("cluster"),
			[]Spec{
				{
					Name:    "cluster recovers after a master pod is killed",
					Labels:  []string{"cluster", "resilience"},
					Timeout: 15 * time.Minute,
					Func: func(ctx context.Context, inst *rdsv1alpha1.Valkey) {
						Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(inst), inst)).To(Succeed())
						masterPod := clusterMasterPodName(inst)
						if masterPod == "" {
							Skip("no master pod found in status nodes")
						}
						killPod(ctx, testNamespace, masterPod)
						time.Sleep(time.Second * 30)
						waitInstanceStatusReady(ctx, inst, time.Minute*10)
						Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(inst), inst)).To(Succeed())
						checkInstanceRead(ctx, inst, valkeyDefaultUsername, defaultUserPassword(ctx, inst))
						checkInstanceWrite(ctx, inst, valkeyDefaultUsername, defaultUserPassword(ctx, inst))
					},
				},
				{
					Name:   "delete cluster extra instance",
					Labels: []string{"cluster", "delete"},
					Func: func(ctx context.Context, inst *rdsv1alpha1.Valkey) {
						deleteInstance(ctx, inst)
					},
				},
			}...,
		)...,
	)

	clusterTestCases = append(clusterTestCases,
		TestData{
			When:       "additional cluster tests",
			BeforeEach: newClusterExtraInstance,
			Specs:      clusterExtraSpecs,
		},
		// Version upgrade: 8.1 → 9.0
		TestData{
			When: "version upgrade 8.1 to 9.0",
			BeforeEach: func(version string, accessType corev1.ServiceType) *rdsv1alpha1.Valkey {
				if version != "8.1" {
					return nil
				}
				inst := &rdsv1alpha1.Valkey{
					ObjectMeta: metav1.ObjectMeta{
						Name:      fmt.Sprintf("cluster-upgrade-81-90-%s", accessSuffix(accessType)),
						Namespace: testNamespace,
					},
					Spec: rdsv1alpha1.ValkeySpec{
						Arch:    core.ValkeyCluster,
						Version: "8.1",
						Replicas: &rdsv1alpha1.ValkeyReplicas{
							Shards:          3,
							ReplicasOfShard: 2,
						},
						Resources: corev1.ResourceRequirements{
							Limits: corev1.ResourceList{
								corev1.ResourceCPU:    resource.MustParse("200m"),
								corev1.ResourceMemory: resource.MustParse("200Mi"),
							},
							Requests: corev1.ResourceList{
								corev1.ResourceCPU:    resource.MustParse("200m"),
								corev1.ResourceMemory: resource.MustParse("200Mi"),
							},
						},
						Access: core.InstanceAccess{
							ServiceType: accessType,
						},
						AffinityPolicy: ptr.To(core.AntiAffinityInShard),
					},
				}
				var tmpInst rdsv1alpha1.Valkey
				if err := k8sClient.Get(context.Background(), client.ObjectKeyFromObject(inst), &tmpInst); err == nil {
					return &tmpInst
				} else if !errors.IsNotFound(err) {
					AbortSuite(fmt.Sprintf("failed to get valkey instance: %v", err))
				}
				return inst
			},
			Specs: []Spec{
				{
					Name:   "deploy at 8.1 for upgrade test",
					Labels: []string{"cluster", "upgrade"},
					Func: func(ctx context.Context, inst *rdsv1alpha1.Valkey) {
						if inst == nil || isVersionSkipped("9.0") {
							Skip("upgrade test only runs for version 8.1 when 9.0 is available")
						}
						Expect(k8sClient.Create(ctx, inst)).To(Succeed())
						time.Sleep(time.Second * 30)
						waitInstanceStatusReady(ctx, inst, time.Minute*5)
						checkInstanceWrite(ctx, inst, valkeyDefaultUsername, defaultUserPassword(ctx, inst))
					},
				},
				{
					Name:    "upgrade from 8.1 to 9.0 completes rolling update",
					Labels:  []string{"cluster", "upgrade"},
					Timeout: 45 * time.Minute,
					Func: func(ctx context.Context, inst *rdsv1alpha1.Valkey) {
						if inst == nil || isVersionSkipped("9.0") {
							Skip("upgrade test only runs for version 8.1 when 9.0 is available")
						}
						patchInstanceVersion(ctx, inst, "9.0", 45*time.Minute)
						Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(inst), inst)).To(Succeed())
						checkInstanceConfig(ctx, inst, valkeyDefaultUsername, defaultUserPassword(ctx, inst), "latency-tracking", "yes")
						checkInstanceRead(ctx, inst, valkeyDefaultUsername, defaultUserPassword(ctx, inst))
						checkInstanceWrite(ctx, inst, valkeyDefaultUsername, defaultUserPassword(ctx, inst))
					},
				},
				{
					Name:   "delete upgrade 8.1→9.0 instance",
					Labels: []string{"cluster", "upgrade", "delete"},
					Func: func(ctx context.Context, inst *rdsv1alpha1.Valkey) {
						if inst == nil || isVersionSkipped("9.0") {
							Skip("upgrade test only runs for version 8.1 when 9.0 is available")
						}
						deleteInstance(ctx, inst)
					},
				},
			},
		},
		// Version upgrade: 9.0 → 9.1
		TestData{
			When: "version upgrade 9.0 to 9.1",
			BeforeEach: func(version string, accessType corev1.ServiceType) *rdsv1alpha1.Valkey {
				if version != "9.0" {
					return nil
				}
				inst := &rdsv1alpha1.Valkey{
					ObjectMeta: metav1.ObjectMeta{
						Name:      fmt.Sprintf("cluster-upgrade-90-91-%s", accessSuffix(accessType)),
						Namespace: testNamespace,
					},
					Spec: rdsv1alpha1.ValkeySpec{
						Arch:    core.ValkeyCluster,
						Version: "9.0",
						Replicas: &rdsv1alpha1.ValkeyReplicas{
							Shards:          3,
							ReplicasOfShard: 2,
						},
						Resources: corev1.ResourceRequirements{
							Limits: corev1.ResourceList{
								corev1.ResourceCPU:    resource.MustParse("200m"),
								corev1.ResourceMemory: resource.MustParse("200Mi"),
							},
							Requests: corev1.ResourceList{
								corev1.ResourceCPU:    resource.MustParse("200m"),
								corev1.ResourceMemory: resource.MustParse("200Mi"),
							},
						},
						Access: core.InstanceAccess{
							ServiceType: accessType,
						},
						AffinityPolicy: ptr.To(core.AntiAffinityInShard),
					},
				}
				var tmpInst rdsv1alpha1.Valkey
				if err := k8sClient.Get(context.Background(), client.ObjectKeyFromObject(inst), &tmpInst); err == nil {
					return &tmpInst
				} else if !errors.IsNotFound(err) {
					AbortSuite(fmt.Sprintf("failed to get valkey instance: %v", err))
				}
				return inst
			},
			Specs: []Spec{
				{
					Name:   "deploy at 9.0 for upgrade test",
					Labels: []string{"cluster", "upgrade"},
					Func: func(ctx context.Context, inst *rdsv1alpha1.Valkey) {
						if inst == nil || isVersionSkipped("9.1") {
							Skip("upgrade test only runs for version 9.0 when 9.1 is available")
						}
						Expect(k8sClient.Create(ctx, inst)).To(Succeed())
						time.Sleep(time.Second * 30)
						waitInstanceStatusReady(ctx, inst, time.Minute*5)
						checkInstanceWrite(ctx, inst, valkeyDefaultUsername, defaultUserPassword(ctx, inst))
					},
				},
				{
					Name:    "upgrade from 9.0 to 9.1 completes rolling update",
					Labels:  []string{"cluster", "upgrade"},
					Timeout: 45 * time.Minute,
					Func: func(ctx context.Context, inst *rdsv1alpha1.Valkey) {
						if inst == nil || isVersionSkipped("9.1") {
							Skip("upgrade test only runs for version 9.0 when 9.1 is available")
						}
						patchInstanceVersion(ctx, inst, "9.1", 45*time.Minute)
						Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(inst), inst)).To(Succeed())
						checkInstanceConfig(ctx, inst, valkeyDefaultUsername, defaultUserPassword(ctx, inst), "latency-tracking", "yes")
						checkInstanceRead(ctx, inst, valkeyDefaultUsername, defaultUserPassword(ctx, inst))
						checkInstanceWrite(ctx, inst, valkeyDefaultUsername, defaultUserPassword(ctx, inst))
					},
				},
				{
					Name:   "delete upgrade 9.0→9.1 instance",
					Labels: []string{"cluster", "upgrade", "delete"},
					Func: func(ctx context.Context, inst *rdsv1alpha1.Valkey) {
						if inst == nil || isVersionSkipped("9.1") {
							Skip("upgrade test only runs for version 9.0 when 9.1 is available")
						}
						deleteInstance(ctx, inst)
					},
				},
			},
		},
	)

	// ---- Failover extra test cases ----
	failoverExtraSpecs := append(
		[]Spec{
			{
				Name:   "deploy failover for extra tests",
				Labels: []string{"failover", "deploy"},
				Func: func(ctx context.Context, inst *rdsv1alpha1.Valkey) {
					Expect(k8sClient.Create(ctx, inst)).To(Succeed())
					time.Sleep(time.Second * 30)
					waitInstanceStatusReady(ctx, inst, time.Minute*5)
					waitDefaultUserReady(ctx, inst)
					Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(inst), inst)).To(Succeed())
					checkInstanceWrite(ctx, inst, valkeyDefaultUsername, defaultUserPassword(ctx, inst))
				},
			},
		},
		append(
			commonAdditionalSpecs("failover"),
			[]Spec{
				{
					// The operator reaches new sentinel nodes one at a time. The first was registered with
					// a quorum of 1, could keep it, and could then begin a failover when only its own
					// connection to the primary was broken. Here one node is given that quorum.
					Name:   "a sentinel node with a quorum of 1 gets that of the majority",
					Labels: []string{"failover", "config"},
					Func: func(ctx context.Context, inst *rdsv1alpha1.Valkey) {
						Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(inst), inst)).To(Succeed())
						before, err := sentinelNodeMasters(ctx, inst)
						Expect(err).To(Succeed())
						Expect(before).To(HaveLen(int(inst.Spec.Sentinel.Replicas)))

						password, err := sentinelPassword(ctx, inst)
						Expect(err).To(Succeed())
						c, err := newSentinelNodeClient(ctx, inst, password)
						Expect(err).To(Succeed())
						defer c.Close()
						Expect(c.Do(ctx, c.B().Arbitrary("SENTINEL", "SET", "mymaster", "quorum", "1").Build()).Error()).To(Succeed())

						var after []map[string]string
						Eventually(func() ([]map[string]string, error) {
							var err error
							after, err = sentinelNodeMasters(ctx, inst)
							return after, err
						}).WithTimeout(time.Minute).WithPolling(time.Second * 2).Should(HaveEach(HaveKeyWithValue("quorum", "2")))

						// This time begins anew when a node is reset or registered again, and until it has
						// found the replicas and the other nodes then, it cannot fail over.
						for i := range after {
							was, err := strconv.Atoi(before[i]["role-reported-time"])
							Expect(err).To(Succeed())
							is, err := strconv.Atoi(after[i]["role-reported-time"])
							Expect(err).To(Succeed())
							Expect(is).To(BeNumerically(">=", was))
						}
					},
				},
				{
					// A quorum that was changed only reached a sentinel node that was registered again.
					Name:   "a changed sentinel quorum reaches the running nodes",
					Labels: []string{"failover", "config"},
					Func: func(ctx context.Context, inst *rdsv1alpha1.Valkey) {
						for _, step := range []struct {
							set  *int32
							want string
						}{
							{set: ptr.To[int32](3), want: "3"},
							{want: "2"},
						} {
							Eventually(func() error {
								if err := k8sClient.Get(ctx, client.ObjectKeyFromObject(inst), inst); err != nil {
									return err
								}
								inst.Spec.Sentinel.Quorum = step.set
								return k8sClient.Update(ctx, inst)
							}).WithTimeout(time.Minute).WithPolling(time.Second * 5).Should(Succeed())
							Eventually(func() ([]map[string]string, error) {
								return sentinelNodeMasters(ctx, inst)
							}).WithTimeout(time.Minute).WithPolling(time.Second * 2).Should(HaveEach(HaveKeyWithValue("quorum", step.want)))
						}
					},
				},
				{
					// The operator gives the sentinel nodes of every failover instance
					// it creates a password; without it a client could, among other
					// things, run SENTINEL FAILOVER.
					Name:   "sentinel rejects a client without its password",
					Labels: []string{"failover", "auth"},
					Func: func(ctx context.Context, inst *rdsv1alpha1.Valkey) {
						Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(inst), inst)).To(Succeed())
						Expect(inst.Spec.Sentinel.Access.DefaultPasswordSecret).NotTo(BeEmpty())

						_, err := newSentinelNodeClient(ctx, inst, "")
						Expect(err).To(HaveOccurred())

						password, err := sentinelPassword(ctx, inst)
						Expect(err).To(Succeed())
						c, err := newSentinelNodeClient(ctx, inst, password)
						Expect(err).To(Succeed())
						defer c.Close()
						Expect(c.Do(ctx, c.B().Ping().Build()).Error()).To(Succeed())
					},
				},
				{
					// The ACL of the two kinds of node is not the same. A sentinel has few of the
					// commands of a data node and refuses a rule that names any other, and with one
					// in its ACL file it does not even start.
					Name:   "sentinel takes the users of its own ACL ConfigMap only",
					Labels: []string{"failover", "auth", "sentinel-acl"},
					Func: func(ctx context.Context, inst *rdsv1alpha1.Valkey) {
						checkSentinelACLUsers(ctx, inst, "")

						dataUsers := instanceACLUsers(ctx, inst, core.ValkeyFailover)
						Expect(dataUsers).To(HaveKey(user.DefaultOperatorUserName))
						Expect(instanceACLUsers(ctx, inst, core.ValkeySentinel)).NotTo(HaveKey(user.DefaultOperatorUserName))
						Expect(tryACLRules(ctx, inst, dataUsers[user.DefaultOperatorUserName])).To(MatchError(ContainSubstring("Unknown command")))
					},
				},
				{
					// From one password to none, and from none to another. The sentinel nodes take
					// it one after another, and in between the operator and the data pods have to
					// get on with both kinds. The operator restarts the data pods at the same time,
					// so the primary stops while the sentinel nodes differ. It still has to hand
					// over, or an instance without storage, as this one is by default, loses its data.
					Name:    "changing the sentinel password keeps the data",
					Labels:  []string{"failover", "auth", "sentinel-password"},
					Timeout: 30 * time.Minute,
					Func: func(ctx context.Context, inst *rdsv1alpha1.Valkey) {
						Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(inst), inst)).To(Succeed())
						checkInstanceWrite(ctx, inst, valkeyDefaultUsername, defaultUserPassword(ctx, inst))

						By("removing the password")
						generated := inst.Spec.Sentinel.Access.DefaultPasswordSecret
						nameSentinelPassword(ctx, inst, "")
						waitSentinelPassword(ctx, inst)
						waitInstanceStatusReady(ctx, inst, time.Minute*5)
						checkSentinelACLUsers(ctx, inst, generated)

						By("setting a first password")
						secret := &corev1.Secret{
							ObjectMeta: metav1.ObjectMeta{
								Name:      fmt.Sprintf("%s-sentinel-password", inst.GetName()),
								Namespace: inst.GetNamespace(),
							},
							Data: map[string][]byte{"password": []byte(valkeyDefaultSenPassword)},
						}
						Expect(controllerutil.SetControllerReference(inst, secret, k8sClient.Scheme())).To(Succeed())
						Expect(k8sClient.Create(ctx, secret)).To(Succeed())
						nameSentinelPassword(ctx, inst, secret.GetName())
						waitSentinelPassword(ctx, inst)
						waitInstanceStatusReady(ctx, inst, time.Minute*5)
						checkSentinelACLUsers(ctx, inst, "")

						checkInstanceRead(ctx, inst, valkeyDefaultUsername, defaultUserPassword(ctx, inst))
						checkInstanceWrite(ctx, inst, valkeyDefaultUsername, defaultUserPassword(ctx, inst))
					},
				},
				{
					Name:    "sentinel promotes replica when master is killed",
					Labels:  []string{"failover", "resilience"},
					Timeout: 15 * time.Minute,
					Func: func(ctx context.Context, inst *rdsv1alpha1.Valkey) {
						Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(inst), inst)).To(Succeed())
						masterPod, _ := getSentinelReplicaInfo(ctx, inst)
						if masterPod == "" {
							Skip("no master pod found in failover status nodes")
						}
						killPod(ctx, testNamespace, masterPod)
						time.Sleep(time.Second * 30)
						waitInstanceStatusReady(ctx, inst, time.Minute*10)
						Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(inst), inst)).To(Succeed())
						checkInstanceWrite(ctx, inst, valkeyDefaultUsername, defaultUserPassword(ctx, inst))
						checkInstanceRead(ctx, inst, valkeyDefaultUsername, defaultUserPassword(ctx, inst))
					},
				},
				{
					// The sentinel nodes of a new instance can end up with different primaries. None of
					// them takes over the primary of another one, and the instance stays in Initializing
					// until they have the same. Here one of them has the replica. After 50 seconds or
					// more it takes that for down, and only then does the operator register the nodes
					// anew without looking for this. It looks every 15 seconds.
					Name:    "sentinel nodes with different primaries are brought together",
					Labels:  []string{"failover", "resilience"},
					Timeout: 15 * time.Minute,
					Func: func(ctx context.Context, inst *rdsv1alpha1.Valkey) {
						Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(inst), inst)).To(Succeed())
						primary := splitSentinelNodes(ctx, inst)
						Eventually(func() ([]string, error) {
							return sentinelNodePrimaries(ctx, inst)
						}).WithTimeout(time.Second * 45).WithPolling(time.Second * 2).Should(HaveEach(primary))

						waitInstanceStatusReady(ctx, inst, time.Minute*5)
						checkInstanceRead(ctx, inst, valkeyDefaultUsername, defaultUserPassword(ctx, inst))
						checkInstanceWrite(ctx, inst, valkeyDefaultUsername, defaultUserPassword(ctx, inst))
					},
				},
				{
					// A data pod looks for the primary before it starts the server, and without the
					// sentinel nodes that takes about a minute. A pod that was deleted in that time went on,
					// started the server, and was gone only after its grace period of 300 seconds.
					Name:    "a data pod that looks for the primary ends when it is deleted",
					Labels:  []string{"failover", "sentinel-outage"},
					Timeout: 30 * time.Minute,
					Func: func(ctx context.Context, inst *rdsv1alpha1.Valkey) {
						Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(inst), inst)).To(Succeed())
						checkInstanceWrite(ctx, inst, valkeyDefaultUsername, defaultUserPassword(ctx, inst))
						_, replica := getSentinelReplicaInfo(ctx, inst)
						Expect(replica).NotTo(BeEmpty())

						By("keeping the sentinel nodes away")
						back := keepSentinelPodsAway(ctx, inst)
						defer back()

						By("restarting the replica")
						killPod(ctx, testNamespace, replica)
						waitServerContainerRunning(ctx, replica)

						By("deleting the new pod while it looks for the primary")
						start := time.Now()
						killPod(ctx, testNamespace, replica)
						Expect(time.Since(start)).To(BeNumerically("<", 2*time.Minute))

						By("letting the sentinel nodes come back")
						back()
						time.Sleep(time.Minute)
						waitInstanceStatusReady(ctx, inst, time.Minute*15)
						checkInstanceRead(ctx, inst, valkeyDefaultUsername, defaultUserPassword(ctx, inst))
					},
				},
				{
					// The order of a roll, by hand and while no sentinel node is there: the replica is
					// restarted, and once it is ready the primary is stopped, the ordinary way and with
					// its preStop hook. The restarted pod cannot ask the sentinel nodes for the primary.
					// The other pod has all the data until it is stopped, so whatever the instance does
					// about it, the data has to be there afterwards. This spec and the next one run
					// last, because a failure leaves the instance without its data.
					Name:    "restarting the data pods without the sentinel nodes keeps the data",
					Labels:  []string{"failover", "sentinel-outage"},
					Timeout: 40 * time.Minute,
					Func: func(ctx context.Context, inst *rdsv1alpha1.Valkey) {
						Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(inst), inst)).To(Succeed())
						checkInstanceWrite(ctx, inst, valkeyDefaultUsername, defaultUserPassword(ctx, inst))
						primary, replica := getSentinelReplicaInfo(ctx, inst)
						Expect(primary).NotTo(BeEmpty())
						Expect(replica).NotTo(BeEmpty())

						By("keeping the sentinel nodes away")
						back := keepSentinelPodsAway(ctx, inst)
						defer back()

						By("restarting the replica")
						killPod(ctx, testNamespace, replica)
						if !waitPodReady(ctx, replica, time.Minute*4) {
							// a pod that waits for the sentinel nodes is not ready, and a roll would
							// not go on to the primary before it is
							By("letting the sentinel nodes come back, for the replica is not ready without them")
							back()
							Expect(waitPodReady(ctx, replica, time.Minute*10)).To(BeTrue())
						}

						By("stopping the primary, as a roll does once the other pod is ready")
						Expect(k8sClient.Delete(ctx, &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: primary, Namespace: testNamespace}})).To(Succeed())
						time.Sleep(time.Second * 15)

						By("letting the sentinel nodes come back")
						back()
						time.Sleep(time.Minute)
						waitInstanceStatusReady(ctx, inst, time.Minute*15)
						checkInstanceRead(ctx, inst, valkeyDefaultUsername, defaultUserPassword(ctx, inst))
					},
				},
				{
					// The primary is stopped while no sentinel node is there, and the replica is left as
					// it is: it has all the data, and nobody can make it the primary. The pod that takes
					// the place of the primary has no data and cannot ask the sentinel nodes. If it starts
					// as a primary, it has the address of the old one where that address is kept, as with
					// node ports, and the replica loads its empty data set. Whatever the pod does while
					// the sentinel nodes are away, the data has to be there afterwards.
					Name:    "stopping the primary without the sentinel nodes keeps the data",
					Labels:  []string{"failover", "sentinel-outage"},
					Timeout: 40 * time.Minute,
					Func: func(ctx context.Context, inst *rdsv1alpha1.Valkey) {
						Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(inst), inst)).To(Succeed())
						checkInstanceWrite(ctx, inst, valkeyDefaultUsername, defaultUserPassword(ctx, inst))
						primary, replica := getSentinelReplicaInfo(ctx, inst)
						Expect(primary).NotTo(BeEmpty())
						Expect(replica).NotTo(BeEmpty())

						By("keeping the sentinel nodes away")
						back := keepSentinelPodsAway(ctx, inst)
						defer back()

						By("stopping the primary")
						killPod(ctx, testNamespace, primary)
						// The new pod looks for a primary for about a minute. If it then starts as one,
						// the replica needs a moment to find it and to load its data set.
						if waitPodReady(ctx, primary, time.Minute*3) {
							time.Sleep(time.Second * 30)
						} else {
							// It waits for the replica to become the primary. Its container has to last
							// until the startup probe ends it, after 120 seconds at the earliest. One that
							// ends by itself leaves the next one only the rest of that time.
							Eventually(func() (time.Duration, error) {
								return serverContainerLasted(ctx, primary)
							}).WithTimeout(time.Minute * 3).WithPolling(time.Second * 5).Should(BeNumerically(">=", time.Second*110))
						}

						By("letting the sentinel nodes come back")
						back()
						time.Sleep(time.Minute)
						waitInstanceStatusReady(ctx, inst, time.Minute*15)
						checkInstanceRead(ctx, inst, valkeyDefaultUsername, defaultUserPassword(ctx, inst))
					},
				},
				{
					Name:   "delete failover extra instance",
					Labels: []string{"failover", "delete"},
					Func: func(ctx context.Context, inst *rdsv1alpha1.Valkey) {
						deleteInstance(ctx, inst)
					},
				},
			}...,
		)...,
	)

	failoverTestCases = append(failoverTestCases,
		TestData{
			When:       "additional failover tests",
			BeforeEach: newFailoverExtraInstance,
			Specs:      failoverExtraSpecs,
		},
	)

	// ---- Replication extra test cases ----
	replicaExtraSpecs := append(
		[]Spec{
			{
				Name:   "deploy replica for extra tests",
				Labels: []string{"replica", "deploy"},
				Func: func(ctx context.Context, inst *rdsv1alpha1.Valkey) {
					Expect(k8sClient.Create(ctx, inst)).To(Succeed())
					time.Sleep(time.Second * 30)
					waitInstanceStatusReady(ctx, inst, time.Minute*5)
					waitDefaultUserReady(ctx, inst)
					Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(inst), inst)).To(Succeed())
					checkInstanceWrite(ctx, inst, valkeyDefaultUsername, defaultUserPassword(ctx, inst))
				},
			},
		},
		append(
			commonAdditionalSpecs("replica"),
			[]Spec{
				{
					Name:   "scale to 2 replicas and verify reads distribute",
					Labels: []string{"replica", "scale"},
					Func: func(ctx context.Context, inst *rdsv1alpha1.Valkey) {
						Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(inst), inst)).To(Succeed())
						inst.Spec.Replicas.ReplicasOfShard = 2
						Expect(k8sClient.Update(ctx, inst)).To(Succeed())
						time.Sleep(time.Minute)
						waitInstanceStatusReady(ctx, inst, time.Minute*5)
						Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(inst), inst)).To(Succeed())
						checkInstanceRead(ctx, inst, valkeyDefaultUsername, defaultUserPassword(ctx, inst))
						checkInstanceWrite(ctx, inst, valkeyDefaultUsername, defaultUserPassword(ctx, inst))
					},
				},
				{
					Name:   "delete replica extra instance",
					Labels: []string{"replica", "delete"},
					Func: func(ctx context.Context, inst *rdsv1alpha1.Valkey) {
						deleteInstance(ctx, inst)
					},
				},
			}...,
		)...,
	)

	replicationTestCases = append(replicationTestCases,
		TestData{
			When:       "additional replication tests",
			BeforeEach: newReplicaExtraInstance,
			Specs:      replicaExtraSpecs,
		},
	)
}
