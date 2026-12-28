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
	"net"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/chideat/valkey-operator/api/core"
	rdsv1alpha1 "github.com/chideat/valkey-operator/api/rds/v1alpha1"
	"github.com/chideat/valkey-operator/api/v1alpha1"
	"github.com/chideat/valkey-operator/internal/builder/aclbuilder"
	"github.com/chideat/valkey-operator/internal/builder/sentinelbuilder"
	"github.com/chideat/valkey-operator/test/utils"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/valkey-io/valkey-go"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func followupsTestVersion() string {
	if v := utils.GetEnv("FOLLOWUPS_TEST_VERSION"); v != "" {
		return v
	}
	if len(supportedVersions) == 0 {
		return ""
	}
	return supportedVersions[len(supportedVersions)-1]
}

func failoverOperatorCredentials(ctx context.Context, inst *rdsv1alpha1.Valkey) (username, password string) {
	var operator corev1.Secret
	Expect(k8sClient.Get(ctx, client.ObjectKey{
		Namespace: inst.GetNamespace(),
		Name:      aclbuilder.GenerateACLOperatorSecretName(core.ValkeyFailover, inst.GetName()),
	}, &operator)).To(Succeed())
	return string(operator.Data["username"]), string(operator.Data["password"])
}

func dialSingleValkeyNode(addr, username, password string) (valkey.Client, error) {
	return valkey.NewClient(valkey.ClientOption{
		Username:          username,
		Password:          password,
		InitAddress:       []string{addr},
		ClientName:        "e2e-tests",
		DisableCache:      true,
		ForceSingleClient: true,
	})
}

func podContainerLogs(ctx context.Context, namespace, podName, container string) (string, error) {
	clientset, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		return "", err
	}
	raw, err := clientset.CoreV1().Pods(namespace).GetLogs(podName, &corev1.PodLogOptions{
		Container: container,
	}).DoRaw(ctx)
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

func parseInfoField(info, key string) string {
	prefix := key + ":"
	for _, line := range strings.Split(info, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, prefix) {
			return strings.TrimSpace(strings.TrimPrefix(line, prefix))
		}
	}
	return ""
}

func newFailoverFollowupsInstance(version string, accessType corev1.ServiceType) *rdsv1alpha1.Valkey {
	if version == "" || version != followupsTestVersion() {
		return nil
	}
	inst := &rdsv1alpha1.Valkey{
		ObjectMeta: metav1.ObjectMeta{
			Name:      fmt.Sprintf("failover-followups-%s", accessSuffix(accessType)),
			Namespace: testNamespace,
		},
		Spec: rdsv1alpha1.ValkeySpec{
			Arch:    core.ValkeyFailover,
			Version: version,
			Replicas: &rdsv1alpha1.ValkeyReplicas{
				ReplicasOfShard: 3,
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

	var tmpInst rdsv1alpha1.Valkey
	if err := k8sClient.Get(context.Background(), client.ObjectKeyFromObject(inst), &tmpInst); err == nil {
		return &tmpInst
	} else if !errors.IsNotFound(err) {
		AbortSuite(fmt.Sprintf("failed to get valkey instance: %v", err))
	}
	return inst
}

func newClusterFollowupsInstance(version string, accessType corev1.ServiceType) *rdsv1alpha1.Valkey {
	if version == "" || version != followupsTestVersion() {
		return nil
	}
	inst := &rdsv1alpha1.Valkey{
		ObjectMeta: metav1.ObjectMeta{
			Name:      fmt.Sprintf("cluster-followups-%s", accessSuffix(accessType)),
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

	var tmpInst rdsv1alpha1.Valkey
	if err := k8sClient.Get(context.Background(), client.ObjectKeyFromObject(inst), &tmpInst); err == nil {
		return &tmpInst
	} else if !errors.IsNotFound(err) {
		AbortSuite(fmt.Sprintf("failed to get valkey instance: %v", err))
	}
	return inst
}

func failoverFollowupsSpecs() []Spec {
	return []Spec{
		{
			Name:   "deploy failover instance for follow-up resilience tests",
			Labels: []string{"failover", "resilience", "deploy"},
			Func: func(ctx context.Context, inst *rdsv1alpha1.Valkey) {
				if inst == nil {
					Skip("follow-up resilience tests run on one version")
				}
				if err := k8sClient.Create(ctx, inst); err != nil && !errors.IsAlreadyExists(err) {
					Expect(err).To(Succeed())
				}
				time.Sleep(time.Second * 30)
				waitInstanceStatusReady(ctx, inst, time.Minute*10)
				createInstanceUser(ctx, inst, "default", valkeyDefaultPassword, "+@all ~* &* -acl")

				Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(inst), inst)).To(Succeed())
				checkInstanceWrite(ctx, inst, valkeyDefaultUsername, valkeyDefaultPassword)
			},
		},
		{
			// run_sentinel.sh routes stdout through a FIFO into unbuffered sed so valkey-server
			// runs directly as PID 1 and receives SIGTERM while auth-pass stays masked in logs.
			Name:    "sentinel pod masks auth-pass in logs and restarts cleanly on SIGTERM",
			Labels:  []string{"failover", "resilience", "sentinel-script"},
			Timeout: 15 * time.Minute,
			Func: func(ctx context.Context, inst *rdsv1alpha1.Valkey) {
				if inst == nil {
					Skip("follow-up resilience tests run on one version")
				}
				Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(inst), inst)).To(Succeed())
				_, opPass := failoverOperatorCredentials(ctx, inst)
				Expect(opPass).NotTo(BeEmpty())

				senPass, err := sentinelPassword(ctx, inst)
				Expect(err).To(Succeed())
				senInst := getFailoverSentinelInst(ctx, inst)
				Expect(senInst.Status.Nodes).To(HaveLen(int(inst.Spec.Sentinel.Replicas)))
				targetNode := senInst.Status.Nodes[0]

				By("triggering a SENTINEL SET auth-pass event on a sentinel node")
				sc, err := dialSentinelNode(ctx, inst, targetNode, senPass)
				Expect(err).To(Succeed())
				Expect(sc.Do(ctx, sc.B().Arbitrary("SENTINEL", "SET", "mymaster", "auth-pass", opPass).Build()).Error()).To(Succeed())
				sc.Close()

				By("checking sentinel logs stream through the FIFO and mask auth-pass")
				var logs string
				Eventually(func() (string, error) {
					var err error
					logs, err = podContainerLogs(ctx, inst.GetNamespace(), targetNode.PodName, sentinelbuilder.SentinelContainerName)
					return logs, err
				}).WithTimeout(time.Second * 30).WithPolling(time.Second * 2).Should(And(
					ContainSubstring("Sentinel ID is"),
					ContainSubstring("+set"),
				))
				Expect(logs).NotTo(ContainSubstring(opPass))
				if strings.Contains(logs, "auth-pass") {
					Expect(logs).To(ContainSubstring("auth-pass ******"))
				}

				By("gracefully deleting the sentinel pod and verifying clean recreation")
				start := time.Now()
				killPod(ctx, inst.GetNamespace(), targetNode.PodName)
				Expect(time.Since(start)).To(BeNumerically("<", 2*time.Minute))
				Expect(waitPodReady(ctx, targetNode.PodName, time.Minute*5)).To(BeTrue())
				waitInstanceStatusReady(ctx, inst, time.Minute*5)

				Eventually(func() ([]map[string]string, error) {
					return sentinelNodeMasters(ctx, inst)
				}).WithTimeout(time.Minute).WithPolling(time.Second * 2).Should(HaveLen(int(inst.Spec.Sentinel.Replicas)))

				Eventually(func() (string, error) {
					return podContainerLogs(ctx, inst.GetNamespace(), targetNode.PodName, sentinelbuilder.SentinelContainerName)
				}).WithTimeout(time.Second * 30).WithPolling(time.Second * 2).Should(And(
					ContainSubstring("Sentinel ID is"),
					Not(ContainSubstring(opPass)),
				))
			},
		},
		{
			// When the sentinel-monitored primary unexpectedly reports role=slave (with normal
			// replica-priority), isNodesHealthy must route to CommandHealMonitor so the operator
			// runs REPLICAOF NO ONE within one reconcile (~15s), well before Sentinel's ~50s
			// role-mismatch sdown threshold triggers a failover.
			Name:    "a monitored primary that reports replica role is healed back to master",
			Labels:  []string{"failover", "resilience", "heal-master"},
			Timeout: 15 * time.Minute,
			Func: func(ctx context.Context, inst *rdsv1alpha1.Valkey) {
				if inst == nil {
					Skip("follow-up resilience tests run on one version")
				}
				Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(inst), inst)).To(Succeed())
				checkInstanceWrite(ctx, inst, valkeyDefaultUsername, valkeyDefaultPassword)

				opUser, opPass := failoverOperatorCredentials(ctx, inst)
				var primaryAddr string
				for _, node := range inst.Status.Nodes {
					if node.Role == "master" {
						primaryAddr = net.JoinHostPort(node.IP, node.Port)
						break
					}
				}
				Expect(primaryAddr).NotTo(BeEmpty())
				Expect(sentinelNodePrimaries(ctx, inst)).To(HaveEach(primaryAddr))

				By("demoting the monitored primary to a replica without changing replica-priority")
				c, err := dialSingleValkeyNode(primaryAddr, opUser, opPass)
				Expect(err).To(Succeed())
				defer c.Close()
				Expect(c.Do(ctx, c.B().Replicaof().Host("127.0.0.1").Port(1).Build()).Error()).To(Succeed())

				info, err := c.Do(ctx, c.B().Info().Section("replication").Build()).ToString()
				Expect(err).To(Succeed())
				Expect(parseInfoField(info, "role")).To(Equal("slave"))

				By("verifying the operator heals the same primary back to master before Sentinel fails over")
				Eventually(func() error {
					info, err := c.Do(ctx, c.B().Info().Section("replication").Build()).ToString()
					if err != nil {
						return err
					}
					if role := parseInfoField(info, "role"); role != "master" {
						return fmt.Errorf("primary %s role = %q, want master", primaryAddr, role)
					}
					primaries, err := sentinelNodePrimaries(ctx, inst)
					if err != nil {
						return err
					}
					for _, p := range primaries {
						if p != primaryAddr {
							return fmt.Errorf("sentinel primary = %q, want original %q", p, primaryAddr)
						}
					}
					return nil
				}).WithTimeout(time.Second * 45).WithPolling(time.Second * 2).Should(Succeed())

				waitInstanceStatusReady(ctx, inst, time.Minute*5)
				checkInstanceRead(ctx, inst, valkeyDefaultUsername, valkeyDefaultPassword)
				checkInstanceWrite(ctx, inst, valkeyDefaultUsername, valkeyDefaultPassword)
			},
		},
		{
			// With 3 data nodes and 3 sentinel nodes split 1:1:1 across 3 online primaries of the
			// same version, there is no sentinel majority, so SentinelMonitor.masterPicking must
			// choose the node with the most keys rather than the first node in StatefulSet order.
			// Putting a non-zero smaller dataset (10 keys) on ordinal 0 ensures actor_heal_monitor's
			// zero-key guard cannot mask a broken masterPicking.
			Name:    "sentinel split with no majority picks the primary with the most data",
			Labels:  []string{"failover", "resilience", "master-picking"},
			Timeout: 15 * time.Minute,
			Func: func(ctx context.Context, inst *rdsv1alpha1.Valkey) {
				if inst == nil {
					Skip("follow-up resilience tests run on one version")
				}
				Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(inst), inst)).To(Succeed())
				Expect(inst.Status.Nodes).To(HaveLen(3))
				checkInstanceWrite(ctx, inst, valkeyDefaultUsername, valkeyDefaultPassword)

				opUser, opPass := failoverOperatorCredentials(ctx, inst)
				senPass, err := sentinelPassword(ctx, inst)
				Expect(err).To(Succeed())

				sortedNodes := func(cur *rdsv1alpha1.Valkey) []core.ValkeyNode {
					nodes := append([]core.ValkeyNode(nil), cur.Status.Nodes...)
					slices.SortFunc(nodes, func(a, b core.ValkeyNode) int {
						return strings.Compare(a.PodName, b.PodName)
					})
					return nodes
				}

				By("waiting for all 3 data nodes to replicate the dataset")
				Eventually(func() error {
					Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(inst), inst)).To(Succeed())
					for _, node := range inst.Status.Nodes {
						c, err := dialSingleValkeyNode(net.JoinHostPort(node.IP, node.Port), opUser, opPass)
						if err != nil {
							return err
						}
						size, err := c.Do(ctx, c.B().Dbsize().Build()).AsInt64()
						c.Close()
						if err != nil {
							return err
						}
						if size < 1000 {
							return fmt.Errorf("node %s dbsize = %d, want >= 1000", node.PodName, size)
						}
					}
					return nil
				}).WithTimeout(time.Minute * 2).WithPolling(time.Second * 2).Should(Succeed())

				// Ensure the current primary is NOT ordinal 0 so that winner strictly follows
				// firstLoser (ordinal 0) in inst.Nodes().
				nodes := sortedNodes(inst)
				if nodes[0].Role == "master" {
					By("failing over off ordinal 0 so the full dataset sits on a higher ordinal")
					node0Addr := net.JoinHostPort(nodes[0].IP, nodes[0].Port)
					senInst := getFailoverSentinelInst(ctx, inst)
					sc, err := dialSentinelNode(ctx, inst, senInst.Status.Nodes[0], senPass)
					Expect(err).To(Succeed())
					Expect(sc.Do(ctx, sc.B().Arbitrary("SENTINEL", "FAILOVER", "mymaster").Build()).Error()).To(Succeed())
					sc.Close()

					Eventually(func() ([]string, error) {
						return sentinelNodePrimaries(ctx, inst)
					}).WithTimeout(time.Minute * 2).WithPolling(time.Second * 2).Should(And(
						HaveLen(3),
						Not(ContainElement(node0Addr)),
					))
					waitInstanceStatusReady(ctx, inst, time.Minute*5)
					Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(inst), inst)).To(Succeed())
					nodes = sortedNodes(inst)
				}

				firstLoser := nodes[0]
				Expect(firstLoser.Role).NotTo(Equal("master"))
				var winner, secondLoser core.ValkeyNode
				for _, node := range nodes[1:] {
					if node.Role == "master" {
						winner = node
					} else {
						secondLoser = node
					}
				}
				Expect(winner.PodName).NotTo(BeEmpty())
				Expect(secondLoser.PodName).NotTo(BeEmpty())

				firstLoserAddr := net.JoinHostPort(firstLoser.IP, firstLoser.Port)
				secondLoserAddr := net.JoinHostPort(secondLoser.IP, secondLoser.Port)
				winnerAddr := net.JoinHostPort(winner.IP, winner.Port)

				firstClient, err := dialSingleValkeyNode(firstLoserAddr, opUser, opPass)
				Expect(err).To(Succeed())
				defer firstClient.Close()
				secondClient, err := dialSingleValkeyNode(secondLoserAddr, opUser, opPass)
				Expect(err).To(Succeed())
				defer secondClient.Close()
				winnerClient, err := dialSingleValkeyNode(winnerAddr, opUser, opPass)
				Expect(err).To(Succeed())
				defer winnerClient.Close()

				senNodes := getFailoverSentinelInst(ctx, inst).Status.Nodes
				Expect(senNodes).To(HaveLen(3))
				quorum := strconv.Itoa(1 + len(senNodes)/2)
				var senClients []valkey.Client
				for _, sn := range senNodes {
					sc, err := dialSentinelNode(ctx, inst, sn, senPass)
					Expect(err).To(Succeed())
					defer sc.Close()
					senClients = append(senClients, sc)
				}

				By("splitting all 3 sentinels 1:1:1 across 3 online masters (10 keys on ordinal 0, 0 keys, and 1000 keys on winner)")
				targets := []string{firstLoserAddr, secondLoserAddr, winnerAddr}
				Eventually(func() error {
					if err := firstClient.Do(ctx, firstClient.B().Replicaof().No().One().Build()).Error(); err != nil {
						return err
					}
					if err := firstClient.Do(ctx, firstClient.B().Flushall().Build()).Error(); err != nil {
						return err
					}
					for i := range 10 {
						k := fmt.Sprintf("split-loser-%d", i)
						if err := firstClient.Do(ctx, firstClient.B().Set().Key(k).Value(k).Build()).Error(); err != nil {
							return err
						}
					}

					if err := secondClient.Do(ctx, secondClient.B().Replicaof().No().One().Build()).Error(); err != nil {
						return err
					}
					if err := secondClient.Do(ctx, secondClient.B().Flushall().Build()).Error(); err != nil {
						return err
					}

					if err := winnerClient.Do(ctx, winnerClient.B().Replicaof().No().One().Build()).Error(); err != nil {
						return err
					}
					size, err := winnerClient.Do(ctx, winnerClient.B().Dbsize().Build()).AsInt64()
					if err != nil {
						return err
					}
					if size < 1000 {
						for i := range 1000 {
							k := fmt.Sprintf("key-%d", i)
							if err := winnerClient.Do(ctx, winnerClient.B().Set().Key(k).Value(k).Build()).Error(); err != nil {
								return err
							}
						}
					}

					for _, sc := range senClients {
						_ = sc.Do(ctx, sc.B().Arbitrary("SENTINEL", "REMOVE", "mymaster").Build()).Error()
					}
					for i, sc := range senClients {
						ip, port, err := net.SplitHostPort(targets[i])
						if err != nil {
							return err
						}
						sentinelCmd := func(args ...string) valkey.Completed {
							return sc.B().Arbitrary("SENTINEL").Args(args...).Build()
						}
						for _, res := range sc.DoMulti(ctx,
							sentinelCmd("MONITOR", "mymaster", ip, port, quorum),
							sentinelCmd("SET", "mymaster", "auth-user", opUser),
							sentinelCmd("SET", "mymaster", "auth-pass", opPass),
						) {
							if err := res.Error(); err != nil {
								return err
							}
						}
					}

					primaries, err := sentinelNodePrimaries(ctx, inst)
					if err != nil {
						return err
					}
					seen := map[string]struct{}{}
					for _, p := range primaries {
						seen[p] = struct{}{}
					}
					if len(seen) != 3 {
						return fmt.Errorf("expected 3 distinct sentinel primaries, got %v", primaries)
					}
					return nil
				}).WithTimeout(time.Minute).WithPolling(time.Second * 2).Should(Succeed())

				By("verifying all sentinels converge on the primary with 1000 keys")
				Eventually(func() ([]string, error) {
					return sentinelNodePrimaries(ctx, inst)
				}).WithTimeout(time.Minute * 2).WithPolling(time.Second * 2).Should(HaveEach(winnerAddr))

				waitInstanceStatusReady(ctx, inst, time.Minute*5)
				checkInstanceRead(ctx, inst, valkeyDefaultUsername, valkeyDefaultPassword)
				checkInstanceWrite(ctx, inst, valkeyDefaultUsername, valkeyDefaultPassword)

				// Confirm ordinal 0's smaller split dataset did not win.
				loserErr := winnerClient.Do(ctx, winnerClient.B().Get().Key("split-loser-0").Build()).Error()
				Expect(valkey.IsValkeyNil(loserErr)).To(BeTrue(), "expected split-loser-0 to be absent, got err=%v", loserErr)
			},
		},
		{
			Name:   "delete failover follow-up resilience instance",
			Labels: []string{"failover", "resilience", "delete"},
			Func: func(ctx context.Context, inst *rdsv1alpha1.Valkey) {
				if inst == nil {
					Skip("follow-up resilience tests run on one version")
				}
				deleteInstance(ctx, inst)
			},
		},
	}
}

func clusterFollowupsSpecs() []Spec {
	return []Spec{
		{
			Name:   "deploy cluster instance for follow-up resilience tests",
			Labels: []string{"cluster", "resilience", "deploy"},
			Func: func(ctx context.Context, inst *rdsv1alpha1.Valkey) {
				if inst == nil {
					Skip("follow-up resilience tests run on one version")
				}
				if err := k8sClient.Create(ctx, inst); err != nil && !errors.IsAlreadyExists(err) {
					Expect(err).To(Succeed())
				}
				time.Sleep(time.Second * 30)
				waitInstanceStatusReady(ctx, inst, time.Minute*10)
				createInstanceUser(ctx, inst, "default", valkeyDefaultPassword, "+@all ~* &* -acl")

				Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(inst), inst)).To(Succeed())
				checkInstanceWrite(ctx, inst, valkeyDefaultUsername, valkeyDefaultPassword)
			},
		},
		{
			// Deleting a cluster pod while its server container is starting must exit promptly on
			// SIGTERM instead of waiting out the 300s termination grace period.
			Name:    "a cluster pod deleted while starting ends promptly and cluster recovers",
			Labels:  []string{"cluster", "resilience", "cluster-script"},
			Timeout: 20 * time.Minute,
			Func: func(ctx context.Context, inst *rdsv1alpha1.Valkey) {
				if inst == nil {
					Skip("follow-up resilience tests run on one version")
				}
				Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(inst), inst)).To(Succeed())
				Expect(inst.Status.Nodes).NotTo(BeEmpty())

				targetPod := inst.Status.Nodes[0].PodName
				for _, node := range inst.Status.Nodes {
					if node.Role == "slave" || node.Role == "replica" {
						targetPod = node.PodName
						break
					}
				}

				By("restarting the cluster pod and deleting it as soon as its server container starts")
				killPod(ctx, testNamespace, targetPod)
				waitServerContainerRunning(ctx, targetPod)

				start := time.Now()
				killPod(ctx, testNamespace, targetPod)
				Expect(time.Since(start)).To(BeNumerically("<", 2*time.Minute))

				waitInstanceStatusReady(ctx, inst, time.Minute*10)
				Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(inst), inst)).To(Succeed())
				checkInstanceRead(ctx, inst, valkeyDefaultUsername, valkeyDefaultPassword)
				checkInstanceWrite(ctx, inst, valkeyDefaultUsername, valkeyDefaultPassword)
			},
		},
		{
			Name:   "delete cluster follow-up resilience instance",
			Labels: []string{"cluster", "resilience", "delete"},
			Func: func(ctx context.Context, inst *rdsv1alpha1.Valkey) {
				if inst == nil {
					Skip("follow-up resilience tests run on one version")
				}
				deleteInstance(ctx, inst)
			},
		},
	}
}

func init() {
	failoverTestCases = append(failoverTestCases, TestData{
		When:       "follow-up resilience",
		BeforeEach: newFailoverFollowupsInstance,
		Specs:      failoverFollowupsSpecs(),
	})
	clusterTestCases = append(clusterTestCases, TestData{
		When:       "follow-up resilience",
		BeforeEach: newClusterFollowupsInstance,
		Specs:      clusterFollowupsSpecs(),
	})
}
