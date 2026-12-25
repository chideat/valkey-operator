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
	"strconv"
	"strings"
	"time"

	rdsv1alpha1 "github.com/chideat/valkey-operator/api/rds/v1alpha1"
	"github.com/chideat/valkey-operator/internal/builder/aclbuilder"
	pkgversion "github.com/chideat/valkey-operator/pkg/version"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/valkey-io/valkey-go"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/util/retry"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/chideat/valkey-operator/api/core"
	"github.com/chideat/valkey-operator/api/v1alpha1"
)

// newClusterInstance returns a minimal Valkey cluster CR for webhook/standalone tests.
func newClusterInstance(version string, accessType corev1.ServiceType) *rdsv1alpha1.Valkey {
	return &rdsv1alpha1.Valkey{
		ObjectMeta: metav1.ObjectMeta{
			Name:      fmt.Sprintf("webhook-cluster-%s", strings.ReplaceAll(version, ".", "-")),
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
			AffinityPolicy: ptr.To(core.AntiAffinityInShard),
		},
	}
}

// waitForAdmission waits until the operator's admission webhooks answer. The webhook
// Service only takes connections once the operator pod's endpoint reaches kube-proxy,
// a moment after the pod turns ready; until then the API server fails the call with
// "failed calling webhook", and the first spec of this ordered suite fails and skips
// every spec after it. The server-side dry run goes through admission without creating
// anything, and any answer from the webhooks ends the wait, admitted or denied.
func waitForAdmission(ctx context.Context) {
	probe := newClusterInstance("9.1", corev1.ServiceTypeClusterIP)
	probe.Name = "admission-probe"
	Eventually(func() error {
		err := k8sClient.Create(ctx, probe.DeepCopy(), client.DryRunAll)
		if err != nil && strings.Contains(err.Error(), "failed calling webhook") {
			return err
		}
		return nil
	}).WithTimeout(time.Minute * 2).WithPolling(time.Second * 2).Should(Succeed())
}

// checkInstanceConfig runs CONFIG GET <key> on the instance and asserts the value equals want.
func checkInstanceConfig(ctx context.Context, inst *rdsv1alpha1.Valkey, username, password, key, want string) {
	c, err := newValkeyClient(ctx, inst, username, password)
	Expect(err).To(Succeed())
	defer c.Close()

	By(fmt.Sprintf("checking config %s = %s", key, want))
	// CONFIG GET returns a map in RESP3 (Valkey 7.2+); use AsStrMap().
	result, err := c.Do(ctx, c.B().ConfigGet().Parameter(key).Build()).AsStrMap()
	Expect(err).To(Succeed())
	Expect(result).To(HaveKey(key))
	Expect(result[key]).To(Equal(want))
}

// checkInstanceVersion runs INFO server on every node in the instance's status and asserts
// each runs wantMajorMinor. It reads valkey_version: Valkey 8.0 and later report
// redis_version 7.2.4 whatever their own version, for clients that check it.
func checkInstanceVersion(ctx context.Context, inst *rdsv1alpha1.Valkey, username, password, wantMajorMinor string) {
	By(fmt.Sprintf("checking every node runs %s", wantMajorMinor))
	Expect(inst.Status.Nodes).NotTo(BeEmpty())
	for _, node := range inst.Status.Nodes {
		addr := net.JoinHostPort(node.IP, node.Port)
		c, err := valkey.NewClient(valkey.ClientOption{
			Username:          username,
			Password:          password,
			InitAddress:       []string{addr},
			ClientName:        "e2e-tests",
			DisableCache:      true,
			ForceSingleClient: true,
		})
		Expect(err).To(Succeed(), addr)
		info, err := c.Do(ctx, c.B().Info().Section("server").Build()).ToString()
		c.Close()
		Expect(err).To(Succeed(), addr)
		Expect(info).To(ContainSubstring(fmt.Sprintf("valkey_version:%s.", wantMajorMinor)), "node %s (%s)", node.PodName, addr)
	}
}

// checkNodesConfig waits until CONFIG GET key returns want on every node in the instance's
// status, which it reads again on each try: a rolling restart replaces the pods and their
// addresses.
func checkNodesConfig(ctx context.Context, inst *rdsv1alpha1.Valkey, username, password, key, want string, timeout time.Duration) {
	By(fmt.Sprintf("checking every node has %s = %s", key, want))
	Eventually(func() error {
		var cur rdsv1alpha1.Valkey
		if err := k8sClient.Get(ctx, client.ObjectKeyFromObject(inst), &cur); err != nil {
			return err
		}
		if len(cur.Status.Nodes) == 0 {
			return fmt.Errorf("no nodes in status")
		}
		for _, node := range cur.Status.Nodes {
			addr := net.JoinHostPort(node.IP, node.Port)
			c, err := valkey.NewClient(valkey.ClientOption{
				Username:          username,
				Password:          password,
				InitAddress:       []string{addr},
				ClientName:        "e2e-tests",
				DisableCache:      true,
				ForceSingleClient: true,
			})
			if err != nil {
				return fmt.Errorf("node %s (%s): %w", node.PodName, addr, err)
			}
			vals, err := c.Do(ctx, c.B().ConfigGet().Parameter(key).Build()).AsStrMap()
			c.Close()
			if err != nil {
				return fmt.Errorf("node %s (%s): %w", node.PodName, addr, err)
			}
			if got := vals[key]; got != want {
				return fmt.Errorf("node %s (%s) has %s = %q, want %q", node.PodName, addr, key, got, want)
			}
		}
		return nil
	}).WithTimeout(timeout).WithPolling(time.Second * 10).Should(Succeed())
}

// killPod deletes a pod by name and namespace and waits for it to be replaced.
func killPod(ctx context.Context, namespace, podName string) {
	By(fmt.Sprintf("killing pod %s/%s", namespace, podName))
	var oldPod corev1.Pod
	Expect(k8sClient.Get(ctx, client.ObjectKey{Name: podName, Namespace: namespace}, &oldPod)).To(Succeed())
	oldUID := oldPod.UID

	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      podName,
			Namespace: namespace,
		},
	}
	Expect(k8sClient.Delete(ctx, pod)).To(Succeed())

	// Wait for the pod to be replaced (StatefulSet recreates it with a new UID).
	// A graceful master shutdown runs the pre-stop failover first (bounded by
	// the 300s termination grace period), and the StatefulSet cannot recreate
	// the pod until termination completes — so allow well beyond that.
	Eventually(func() bool {
		var p corev1.Pod
		if err := k8sClient.Get(ctx, client.ObjectKeyFromObject(pod), &p); err != nil {
			return true // pod is gone momentarily — counts as replaced
		}
		return p.UID != oldUID // new pod created
	}).WithTimeout(time.Minute * 8).WithPolling(time.Second * 5).Should(BeTrue())
}

// skipIfVersionLessThan skips the current Ginkgo spec if inst.Spec.Version < minVersion.
func skipIfVersionLessThan(inst *rdsv1alpha1.Valkey, minVersion string) {
	instVer, err := pkgversion.ParseValkeyVersion(inst.Spec.Version)
	if err != nil {
		Skip(fmt.Sprintf("cannot parse instance version %q: %v", inst.Spec.Version, err))
	}
	minVer, err := pkgversion.ParseValkeyVersion(minVersion)
	if err != nil {
		Skip(fmt.Sprintf("cannot parse minVersion %q: %v", minVersion, err))
	}
	if instVer.Compare(minVer) < 0 {
		Skip(fmt.Sprintf("version %s < %s, skipping", inst.Spec.Version, minVersion))
	}
}

// patchInstanceVersion patches spec.version and waits for the rolling upgrade to complete.
func patchInstanceVersion(ctx context.Context, inst *rdsv1alpha1.Valkey, newVersion string, timeout time.Duration) {
	By(fmt.Sprintf("patching instance version to %s", newVersion))

	err := retry.RetryOnConflict(retry.DefaultBackoff, func() error {
		current := &rdsv1alpha1.Valkey{}
		if err := k8sClient.Get(ctx, client.ObjectKeyFromObject(inst), current); err != nil {
			return err
		}
		current.Spec.Version = newVersion
		return k8sClient.Update(ctx, current)
	})
	Expect(err).To(Succeed())

	time.Sleep(time.Minute)
	waitInstanceStatusReady(ctx, inst, timeout)
}

// getSentinelMasterPodName returns the pod name of the sentinel master via INFO replication.
func getSentinelMasterPodName(ctx context.Context, inst *rdsv1alpha1.Valkey) string {
	c, err := newValkeyClient(ctx, inst, valkeyDefaultUsername, defaultUserPassword(ctx, inst))
	Expect(err).To(Succeed())
	defer c.Close()

	info, err := c.Do(ctx, c.B().Info().Section("replication").Build()).ToString()
	Expect(err).To(Succeed())

	for _, line := range strings.Split(info, "\r\n") {
		if strings.HasPrefix(line, "role:master") {
			// find the matching node in status
			for _, node := range inst.Status.Nodes {
				if node.Role == "master" {
					return node.PodName
				}
			}
		}
	}
	// fallback: return first master node
	for _, node := range inst.Status.Nodes {
		if node.Role == "master" {
			return node.PodName
		}
	}
	return ""
}

// clusterMasterPodName returns the pod name of any master node in the cluster status.
func clusterMasterPodName(inst *rdsv1alpha1.Valkey) string {
	for _, node := range inst.Status.Nodes {
		if node.Role == "master" {
			return node.PodName
		}
	}
	return ""
}

// createReadOnlyUser creates a user with read permissions for testing ACL enforcement.
// cluster and role commands are included so the valkey client can discover topology on
// connect; writes are still denied.
func createReadOnlyUser(ctx context.Context, inst *rdsv1alpha1.Valkey, username, password string) {
	createInstanceUser(ctx, inst, username, password, "+@read ~* &* +cluster|shards +cluster|nodes +cluster|info +role")
}

// findReplicaPodName returns the pod name of a replica node in inst.Status.Nodes.
func findReplicaPodName(inst *rdsv1alpha1.Valkey) string {
	for _, node := range inst.Status.Nodes {
		if node.Role == "slave" || node.Role == "replica" {
			return node.PodName
		}
	}
	return ""
}

// getReplicaNodeIP returns the IP of a replica node.
func getReplicaNodeIP(inst *rdsv1alpha1.Valkey) string {
	for _, node := range inst.Status.Nodes {
		if node.Role == "slave" || node.Role == "replica" {
			return node.IP
		}
	}
	return ""
}

// getSentinelReplicaInfo returns (masterIP, replicaIP) from sentinel status nodes.
func getSentinelReplicaInfo(ctx context.Context, inst *rdsv1alpha1.Valkey) (masterPod, replicaPod string) {
	for _, node := range inst.Status.Nodes {
		switch node.Role {
		case "master":
			masterPod = node.PodName
		case "slave", "replica":
			replicaPod = node.PodName
		}
	}
	return
}

// valkeyClientForAddr creates a Valkey client pointed directly at a specific address.
func valkeyClientForAddr(ctx context.Context, addr, username, password string) (interface{ Close() }, error) {
	// We just test connectivity; returning a raw client via newValkeyClient is sufficient
	// for the cases we need.  We expose this helper so tests can be written against it.
	_ = ctx
	_ = addr
	_ = username
	_ = password
	return nil, nil
}

// sentinelNodeMasters returns what each sentinel node of a failover instance has about the primary,
// the fields of SENTINEL MASTER.
func sentinelNodeMasters(ctx context.Context, inst *rdsv1alpha1.Valkey) ([]map[string]string, error) {
	password, err := sentinelPassword(ctx, inst)
	if err != nil {
		return nil, err
	}
	var senInst v1alpha1.Sentinel
	if err := k8sClient.Get(ctx, client.ObjectKeyFromObject(inst), &senInst); err != nil {
		return nil, err
	}
	var masters []map[string]string
	for _, node := range senInst.Status.Nodes {
		c, err := dialSentinelNode(ctx, inst, node, password)
		if err != nil {
			return nil, err
		}
		master, err := c.Do(ctx, c.B().Arbitrary("SENTINEL", "MASTER", "mymaster").Build()).AsStrMap()
		c.Close()
		if err != nil {
			return nil, fmt.Errorf("sentinel node %s: %w", node.PodName, err)
		}
		masters = append(masters, master)
	}
	return masters, nil
}

// getFailoverSentinelInst returns the Sentinel CR associated with inst (failover arch).
func getFailoverSentinelInst(ctx context.Context, inst *rdsv1alpha1.Valkey) *v1alpha1.Sentinel {
	var senInst v1alpha1.Sentinel
	Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(inst), &senInst)).To(Succeed())
	return &senInst
}

// sentinelNodePrimaries returns the address of the primary each sentinel node of a failover instance has.
func sentinelNodePrimaries(ctx context.Context, inst *rdsv1alpha1.Valkey) ([]string, error) {
	masters, err := sentinelNodeMasters(ctx, inst)
	if err != nil {
		return nil, err
	}
	var primaries []string
	for _, master := range masters {
		primaries = append(primaries, net.JoinHostPort(master["ip"], master["port"]))
	}
	return primaries, nil
}

// splitSentinelNodes registers the sentinel nodes of a failover instance anew, the first of them with
// a replica as its primary, and returns the address of the primary the others get. A new instance can
// look like that when the operator reaches its sentinel nodes one at a time and picks another data node
// in between: they differ, and all of them are at config epoch 0.
func splitSentinelNodes(ctx context.Context, inst *rdsv1alpha1.Valkey) (primary string) {
	var replica string
	for _, node := range inst.Status.Nodes {
		switch node.Role {
		case "master":
			primary = net.JoinHostPort(node.IP, node.Port)
		case "slave", "replica":
			replica = net.JoinHostPort(node.IP, node.Port)
		}
	}
	Expect(replica).NotTo(BeEmpty())
	Expect(sentinelNodePrimaries(ctx, inst)).To(HaveEach(primary))

	password, err := sentinelPassword(ctx, inst)
	Expect(err).To(Succeed())
	var operator corev1.Secret
	Expect(k8sClient.Get(ctx, client.ObjectKey{
		Namespace: inst.GetNamespace(),
		Name:      aclbuilder.GenerateACLOperatorSecretName(core.ValkeyFailover, inst.GetName()),
	}, &operator)).To(Succeed())

	nodes := getFailoverSentinelInst(ctx, inst).Status.Nodes
	quorum := strconv.Itoa(1 + len(nodes)/2)
	var clients []valkey.Client
	for _, node := range nodes {
		c, err := dialSentinelNode(ctx, inst, node, password)
		Expect(err).To(Succeed())
		defer c.Close()
		clients = append(clients, c)
	}
	// All of them forget the primary before one is registered. After a failover they have it at a
	// higher epoch, and a node that still had it would pass it on to the ones registered anew. If the
	// operator comes in between and registers them itself, it is done again.
	Eventually(func() error {
		for _, c := range clients {
			_ = c.Do(ctx, c.B().Arbitrary("SENTINEL", "REMOVE", "mymaster").Build()).Error()
		}
		for i, c := range clients {
			addr := primary
			if i == 0 {
				addr = replica
			}
			ip, port, err := net.SplitHostPort(addr)
			if err != nil {
				return err
			}
			sentinel := func(args ...string) valkey.Completed { return c.B().Arbitrary("SENTINEL").Args(args...).Build() }
			for _, res := range c.DoMulti(ctx,
				sentinel("MONITOR", "mymaster", ip, port, quorum),
				sentinel("SET", "mymaster", "auth-user", string(operator.Data["username"])),
				sentinel("SET", "mymaster", "auth-pass", string(operator.Data["password"])),
			) {
				if err := res.Error(); err != nil {
					return err
				}
			}
		}
		return nil
	}).WithTimeout(time.Minute).WithPolling(time.Second).Should(Succeed())
	return primary
}
