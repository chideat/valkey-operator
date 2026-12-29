package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"strings"
	"time"

	"github.com/chideat/valkey-operator/api/core"
	rdsv1alpha1 "github.com/chideat/valkey-operator/api/rds/v1alpha1"
	"github.com/chideat/valkey-operator/api/v1alpha1"
	"github.com/chideat/valkey-operator/internal/builder"
	"github.com/chideat/valkey-operator/internal/builder/aclbuilder"
	"github.com/chideat/valkey-operator/internal/builder/clusterbuilder"
	"github.com/chideat/valkey-operator/internal/builder/failoverbuilder"
	"github.com/chideat/valkey-operator/internal/builder/sentinelbuilder"
	"github.com/chideat/valkey-operator/internal/util"
	security "github.com/chideat/valkey-operator/pkg/security/password"
	"github.com/chideat/valkey-operator/pkg/types/user"
	"github.com/chideat/valkey-operator/test/utils"
	"github.com/valkey-io/valkey-go"
	"k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

var (
	testNamespace               = utils.GetEnv("NAMESPACE", "valkey-test")
	defaltStorageClass          = utils.GetEnv("STORAGE_CLASS")
	valkeyDefaultUsername       = "default"
	valkeyDefaultSenPassword, _ = security.GeneratePassword(12)
)

// accessSuffix distinguishes instance names per access mode. Each version is
// deployed once per mode, so without it the two runs would collide on the same
// name in the same namespace.
func accessSuffix(serviceType corev1.ServiceType) string {
	switch serviceType {
	case corev1.ServiceTypeNodePort:
		return "np"
	case corev1.ServiceTypeLoadBalancer:
		return "lb"
	default:
		return "cip"
	}
}

func generateValkeyUserInstanceName(inst *rdsv1alpha1.Valkey, username string) string {
	switch inst.Spec.Arch {
	case core.ValkeyCluster:
		return fmt.Sprintf("cluster-acl-%s-%s", inst.GetName(), username)
	}
	return fmt.Sprintf("failover-acl-%s-%s", inst.GetName(), username)
}

func createInstanceUser(ctx context.Context, inst *rdsv1alpha1.Valkey, username, password, aclRules string) {
	secretName := fmt.Sprintf("valkey-user-%s-%s-%d", inst.Name, username, time.Now().Unix())
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      secretName,
			Namespace: inst.GetNamespace(),
		},
		Type: corev1.SecretTypeOpaque,
		Data: map[string][]byte{
			"password": []byte(password),
		},
	}
	Expect(k8sClient.Create(ctx, secret)).To(Succeed())

	if aclRules == "" {
		aclRules = fmt.Sprintf("+@all ~* &*")
	}

	user := v1alpha1.User{
		ObjectMeta: metav1.ObjectMeta{
			Name:      generateValkeyUserInstanceName(inst, username),
			Namespace: inst.GetNamespace(),
		},
		Spec: v1alpha1.UserSpec{
			AccountType:     v1alpha1.CustomAccount,
			Arch:            inst.Spec.Arch,
			InstanceName:    inst.GetName(),
			Username:        username,
			PasswordSecrets: []string{secretName},
			AclRules:        aclRules,
		},
	}
	Expect(k8sClient.Create(ctx, &user)).To(Succeed())
	Eventually(func() bool {
		if err := k8sClient.Get(ctx, client.ObjectKeyFromObject(&user), &user); err == nil {
			return user.Status.Phase == v1alpha1.UserReady
		} else {
			GinkgoWriter.Printf("failed to get valkey user: %v", err)
		}
		return false
	}).WithTimeout(time.Minute * 5).WithPolling(time.Second * 10).Should(BeTrue())
}

// defaultUserPassword returns the password of the instance's default user. The operator
// generates one for every instance it creates, in the secret the default User reads.
func defaultUserPassword(ctx context.Context, inst *rdsv1alpha1.Valkey) string {
	var user v1alpha1.User
	Expect(k8sClient.Get(ctx, client.ObjectKey{
		Namespace: inst.GetNamespace(),
		Name:      generateValkeyUserInstanceName(inst, valkeyDefaultUsername),
	}, &user)).To(Succeed())
	Expect(user.Spec.PasswordSecrets).NotTo(BeEmpty())

	var secret corev1.Secret
	Expect(k8sClient.Get(ctx, client.ObjectKey{Namespace: inst.GetNamespace(), Name: user.Spec.PasswordSecrets[0]}, &secret)).To(Succeed())
	return string(secret.Data["password"])
}

// waitDefaultUserReady waits until the User controller has applied the default user's
// password to the nodes. Until then the default user has none and takes any password,
// so a check that a client is turned away has to wait for this.
func waitDefaultUserReady(ctx context.Context, inst *rdsv1alpha1.Valkey) *v1alpha1.User {
	var user v1alpha1.User
	userKey := client.ObjectKey{Namespace: inst.GetNamespace(), Name: generateValkeyUserInstanceName(inst, valkeyDefaultUsername)}
	By("waiting for the default user to be ready")
	Eventually(func() bool {
		if err := k8sClient.Get(ctx, userKey, &user); err != nil {
			GinkgoWriter.Printf("failed to get the default user: %v", err)
			return false
		}
		return user.Status.Phase == v1alpha1.UserReady
	}).WithTimeout(time.Minute * 5).WithPolling(time.Second * 10).Should(BeTrue())
	return &user
}

// rotateDefaultUserPassword changes the default user's password the way a user does, in
// the secret its User reads; the User controller applies it to the nodes. It returns
// the new password.
func rotateDefaultUserPassword(ctx context.Context, inst *rdsv1alpha1.Valkey) string {
	user := waitDefaultUserReady(ctx, inst)
	Expect(user.Spec.PasswordSecrets).NotTo(BeEmpty())

	password, err := security.GeneratePassword(security.MaxUserPasswordLen)
	Expect(err).To(Succeed())
	By("writing a new password into the default user's secret")
	Eventually(func() error {
		var secret corev1.Secret
		if err := k8sClient.Get(ctx, client.ObjectKey{Namespace: inst.GetNamespace(), Name: user.Spec.PasswordSecrets[0]}, &secret); err != nil {
			return err
		}
		secret.Data["password"] = []byte(password)
		return k8sClient.Update(ctx, &secret)
	}).WithTimeout(time.Minute).WithPolling(time.Second * 5).Should(Succeed())
	return password
}

// sentinelPassword returns the password the sentinel nodes of a failover instance
// require, or "" when they require none. The operator generates one for every failover
// instance it creates.
func sentinelPassword(ctx context.Context, inst *rdsv1alpha1.Valkey) (string, error) {
	if inst.Spec.Sentinel == nil || inst.Spec.Sentinel.Access.DefaultPasswordSecret == "" {
		return "", nil
	}
	var secret corev1.Secret
	if err := k8sClient.Get(ctx, client.ObjectKey{
		Namespace: inst.GetNamespace(),
		Name:      inst.Spec.Sentinel.Access.DefaultPasswordSecret,
	}, &secret); err != nil {
		return "", err
	}
	return string(secret.Data["password"]), nil
}

// newSentinelNodeClient connects to a single sentinel node of a failover instance with
// the given password.
func newSentinelNodeClient(ctx context.Context, inst *rdsv1alpha1.Valkey, password string) (valkey.Client, error) {
	var senInst v1alpha1.Sentinel
	if err := k8sClient.Get(ctx, client.ObjectKeyFromObject(inst), &senInst); err != nil {
		return nil, err
	}
	if len(senInst.Status.Nodes) == 0 {
		return nil, fmt.Errorf("sentinel %s reports no nodes", senInst.GetName())
	}
	return dialSentinelNode(ctx, inst, senInst.Status.Nodes[0], password)
}

// dialSentinelNode connects to the given sentinel node of a failover instance.
func dialSentinelNode(ctx context.Context, inst *rdsv1alpha1.Valkey, node core.ValkeyNode, password string) (valkey.Client, error) {
	options := valkey.ClientOption{
		InitAddress:       []string{net.JoinHostPort(node.IP, node.Port)},
		Password:          password,
		ClientName:        "e2e-tests",
		DisableCache:      true,
		ForceSingleClient: true,
	}
	if inst.Spec.Access.EnableTLS {
		tlsSecret, err := getInstanceTLSSecret(ctx, inst)
		if err != nil {
			return nil, err
		}
		if options.TLSConfig, err = util.LoadCertConfigFromSecret(tlsSecret); err != nil {
			return nil, fmt.Errorf("load tls config for %s failed: %w", inst.GetName(), err)
		}
	}
	return valkey.NewClient(options)
}

// keepSentinelPodsAway deletes the sentinel pods of a failover instance, and every new one the
// StatefulSet makes, until the function it returns is called: an outage of all sentinel nodes.
// It returns once none of them answers any more.
func keepSentinelPodsAway(ctx context.Context, inst *rdsv1alpha1.Valkey) (back func()) {
	var senInst v1alpha1.Sentinel
	Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(inst), &senInst)).To(Succeed())
	Expect(senInst.Status.Nodes).NotTo(BeEmpty())
	var addrs []string
	for _, node := range senInst.Status.Nodes {
		addrs = append(addrs, net.JoinHostPort(node.IP, node.Port))
	}

	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		for {
			var pods corev1.PodList
			if err := k8sClient.List(ctx, &pods, client.InNamespace(inst.GetNamespace()),
				client.MatchingLabels(sentinelbuilder.GenerateSelectorLabels(inst.GetName()))); err == nil {
				for i := range pods.Items {
					if pods.Items[i].DeletionTimestamp == nil {
						_ = k8sClient.Delete(ctx, &pods.Items[i], client.GracePeriodSeconds(0))
					}
				}
			}
			select {
			case <-stop:
				return
			case <-ctx.Done():
				return
			// a new pod cannot answer this soon: its init container runs first
			case <-time.After(time.Second * 3):
			}
		}
	}()
	var once bool
	back = func() {
		if !once {
			once = true
			close(stop)
			<-done
		}
	}

	// a deleted pod goes on answering for a while
	quiet := 0
	Eventually(func() int {
		for _, addr := range addrs {
			if conn, err := net.DialTimeout("tcp", addr, time.Second*2); err == nil {
				_ = conn.Close()
				quiet = 0
				return quiet
			}
		}
		quiet += 1
		return quiet
	}).WithTimeout(time.Minute * 3).WithPolling(time.Second * 2).Should(BeNumerically(">=", 5))
	return back
}

// waitPodReady waits until the pod of that name is ready, and tells whether it was in time.
func waitPodReady(ctx context.Context, name string, timeout time.Duration) bool {
	for end := time.Now().Add(timeout); time.Now().Before(end); time.Sleep(time.Second * 2) {
		var pod corev1.Pod
		if err := k8sClient.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: name}, &pod); err != nil || pod.DeletionTimestamp != nil {
			continue
		}
		for _, cond := range pod.Status.Conditions {
			if cond.Type == corev1.PodReady && cond.Status == corev1.ConditionTrue {
				return true
			}
		}
	}
	return false
}

// serverContainerLasted returns how long the server container of the data pod of that name had run
// when it ended the last time, or 0 if it has not ended yet.
func serverContainerLasted(ctx context.Context, name string) (time.Duration, error) {
	var pod corev1.Pod
	if err := k8sClient.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: name}, &pod); err != nil {
		return 0, err
	}
	for _, status := range pod.Status.ContainerStatuses {
		if ended := status.LastTerminationState.Terminated; status.Name == builder.ServerContainerName && ended != nil {
			return ended.FinishedAt.Sub(ended.StartedAt.Time), nil
		}
	}
	return 0, nil
}

// waitServerContainerRunning waits until the server container of the data pod of that name runs.
// The start script comes first in it, so the server need not be up yet.
func waitServerContainerRunning(ctx context.Context, name string) {
	Eventually(func() bool {
		var pod corev1.Pod
		if err := k8sClient.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: name}, &pod); err != nil || pod.DeletionTimestamp != nil {
			return false
		}
		for _, status := range pod.Status.ContainerStatuses {
			if status.Name == builder.ServerContainerName {
				return status.State.Running != nil
			}
		}
		return false
	}).WithTimeout(time.Minute * 3).WithPolling(time.Second).Should(BeTrue())
}

// nameSentinelPassword has the sentinel nodes of a failover instance use the password in the
// named secret, or none if the name is empty.
func nameSentinelPassword(ctx context.Context, inst *rdsv1alpha1.Valkey, secretName string) {
	Eventually(func() error {
		if err := k8sClient.Get(ctx, client.ObjectKeyFromObject(inst), inst); err != nil {
			return err
		}
		inst.Spec.Sentinel.Access.DefaultPasswordSecret = secretName
		return k8sClient.Update(ctx, inst)
	}).WithTimeout(time.Minute).WithPolling(time.Second * 5).Should(Succeed())
	// inst is what admission made of the update
	Expect(inst.Spec.Sentinel.Access.DefaultPasswordSecret).To(Equal(secretName))
}

// waitSentinelPassword waits until every sentinel node of a failover instance requires the
// password it names or, if it names none, takes a client without one.
func waitSentinelPassword(ctx context.Context, inst *rdsv1alpha1.Valkey) {
	password, err := sentinelPassword(ctx, inst)
	Expect(err).To(Succeed())
	takes := func(node core.ValkeyNode, password string) bool {
		c, err := dialSentinelNode(ctx, inst, node, password)
		if err == nil {
			c.Close()
		}
		return err == nil
	}
	Eventually(func() (int, error) {
		var senInst v1alpha1.Sentinel
		if err := k8sClient.Get(ctx, client.ObjectKeyFromObject(inst), &senInst); err != nil {
			return 0, err
		}
		count := 0
		for _, node := range senInst.Status.Nodes {
			// A node without a password takes any, so the right one alone proves nothing.
			if takes(node, password) && (password == "" || !takes(node, "")) {
				count++
			}
		}
		return count, nil
	}).WithTimeout(time.Minute * 10).WithPolling(time.Second * 5).Should(BeNumerically(">=", int(inst.Spec.Sentinel.Replicas)))
}

// instanceACLUsers returns the users in the ACL ConfigMap of the data nodes or, with the sentinel
// arch, of the sentinel nodes of an instance.
func instanceACLUsers(ctx context.Context, inst *rdsv1alpha1.Valkey, arch core.Arch) map[string]user.User {
	var cm corev1.ConfigMap
	Expect(k8sClient.Get(ctx, client.ObjectKey{
		Namespace: inst.GetNamespace(),
		Name:      aclbuilder.GenerateACLConfigMapName(arch, inst.GetName()),
	}, &cm)).To(Succeed())
	users := map[string]user.User{}
	for name, data := range cm.Data {
		var u user.User
		Expect(json.Unmarshal([]byte(data), &u)).To(Succeed(), "user %s in %s", name, cm.GetName())
		users[name] = u
	}
	return users
}

// tryACLRules gives the rules of a user to a user made up for it on every sentinel node, and
// returns the first refusal.
func tryACLRules(ctx context.Context, inst *rdsv1alpha1.Valkey, u user.User) error {
	password, err := sentinelPassword(ctx, inst)
	if err != nil {
		return err
	}
	var senInst v1alpha1.Sentinel
	if err := k8sClient.Get(ctx, client.ObjectKeyFromObject(inst), &senInst); err != nil {
		return err
	}
	const name = "e2e-rules"
	args := []string{"SETUSER", name, "reset"}
	for _, rule := range u.Rules {
		args = append(args, strings.Fields(rule.Encode())...)
	}
	for _, node := range senInst.Status.Nodes {
		c, err := dialSentinelNode(ctx, inst, node, password)
		if err != nil {
			return err
		}
		err = c.Do(ctx, c.B().Arbitrary("ACL").Args(args...).Build()).Error()
		_ = c.Do(ctx, c.B().Arbitrary("ACL").Args("DELUSER", name).Build()).Error()
		c.Close()
		if err != nil {
			return fmt.Errorf("sentinel node %s refuses %q: %w", node.PodName, args[3:], err)
		}
	}
	return nil
}

// checkSentinelACLUsers checks the ACL ConfigMap of the sentinel nodes: the default user has the
// password the instance names and, if there is one, the previous one, and the sentinel nodes take
// the rules of every user in it.
func checkSentinelACLUsers(ctx context.Context, inst *rdsv1alpha1.Valkey, previousSecret string) {
	Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(inst), inst)).To(Succeed())
	users := instanceACLUsers(ctx, inst, core.ValkeySentinel)
	Expect(users).To(HaveKey(user.DefaultUserName))

	defaultUser := users[user.DefaultUserName]
	Expect(defaultUser.GetPassword().GetSecretName()).To(Equal(inst.Spec.Sentinel.Access.DefaultPasswordSecret))
	previous := ""
	for _, p := range defaultUser.AdditionalPasswords {
		previous += p.GetSecretName()
	}
	Expect(previous).To(Equal(previousSecret))

	for name, u := range users {
		Expect(tryACLRules(ctx, inst, u)).To(Succeed(), "user %s", name)
	}
}

func deleteInstance(ctx context.Context, inst *rdsv1alpha1.Valkey) {
	if inst.Spec.Storage != nil && inst.Spec.Storage.StorageClassName != nil {
		By("update instance with delete pvc")
		Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(inst), inst)).To(Succeed())
		inst.Finalizers = []string{"delete-pvc"}
		Expect(k8sClient.Update(ctx, inst)).To(Succeed())
		waitInstanceStatusReady(ctx, inst, time.Second*30)
	}

	Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(inst), inst)).To(Succeed())
	Expect(k8sClient.Delete(ctx, inst)).To(Succeed())
}

func waitInstanceStatusReady(ctx context.Context, inst *rdsv1alpha1.Valkey, timeout time.Duration) {
	const defaultStatusCheckThreshold = 3
	threshold := defaultStatusCheckThreshold
	Eventually(func() bool {
		if err := k8sClient.Get(ctx, client.ObjectKeyFromObject(inst), inst); err == nil {
			if inst.Status.Phase == rdsv1alpha1.Ready {
				threshold -= 1
			} else {
				threshold = defaultStatusCheckThreshold
			}
			return threshold == 0
		} else {
			GinkgoWriter.Printf("failed to get valkey instance: %v", err)
		}
		return false
	}).WithTimeout(timeout).WithPolling(time.Second * 10).Should(BeTrue())

	labels := failoverbuilder.GenerateSelectorLabels(inst.Name)
	if inst.Spec.Arch == core.ValkeyCluster {
		labels = clusterbuilder.GenerateClusterLabels(inst.Name, nil)
	}
	var stsList appsv1.StatefulSetList
	Expect(k8sClient.List(ctx, &stsList, client.InNamespace(testNamespace), client.MatchingLabels(labels))).To(Succeed())
	if inst.Spec.Arch == core.ValkeyCluster {
		Expect(stsList.Items).To(HaveLen(int(inst.Spec.Replicas.Shards)))
	}
	for _, sts := range stsList.Items {
		Expect(sts.Status.ReadyReplicas).To(Equal(*sts.Spec.Replicas))
		Expect(sts.Status.ReadyReplicas).To(Equal(inst.Spec.Replicas.ReplicasOfShard))
		Expect(sts.Status.UpdateRevision).To(Equal(sts.Status.CurrentRevision))
	}

	if inst.Spec.Arch == core.ValkeyFailover {
		labels := sentinelbuilder.GenerateSelectorLabels(inst.Name)

		var stsList appsv1.StatefulSetList
		Expect(k8sClient.List(ctx, &stsList, client.InNamespace(testNamespace), client.MatchingLabels(labels))).To(Succeed())
		Expect(stsList.Items).To(HaveLen(1))
		for _, sts := range stsList.Items {
			Expect(sts.Status.ReadyReplicas).To(Equal(*sts.Spec.Replicas))
			Expect(sts.Status.ReadyReplicas).To(Equal(inst.Spec.Sentinel.Replicas))
			Expect(sts.Status.UpdateRevision).To(Equal(sts.Status.CurrentRevision))
		}
	}
}

func newValkeyClient(ctx context.Context, inst *rdsv1alpha1.Valkey, username, password string) (valkey.Client, error) {
	var addrs []string
	if inst.Spec.Arch == core.ValkeyCluster {
		for _, node := range inst.Status.Nodes {
			addrs = append(addrs, net.JoinHostPort(node.IP, node.Port))
		}
	} else if inst.Spec.Arch == core.ValkeyFailover {
		// get sentinel address
		var senInst v1alpha1.Sentinel
		Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(inst), &senInst)).To(Succeed())
		for _, node := range senInst.Status.Nodes {
			addrs = append(addrs, net.JoinHostPort(node.IP, node.Port))
		}
	} else if inst.Spec.Arch == core.ValkeyReplica {
		// Use master node IP:Port from status (NodePort address) — DNS service is internal-only
		for _, node := range inst.Status.Nodes {
			if node.Role == "master" {
				addrs = append(addrs, net.JoinHostPort(node.IP, node.Port))
				break
			}
		}
		if len(addrs) == 0 && len(inst.Status.Nodes) > 0 {
			addrs = []string{net.JoinHostPort(inst.Status.Nodes[0].IP, inst.Status.Nodes[0].Port)}
		}
	}
	// the password stays out of the log: the logs of CI runs are public
	GinkgoWriter.Printf("valkey instance %s address: %v, username: %s\n", inst.GetName(), addrs, username)

	options := valkey.ClientOption{
		Username:     username,
		Password:     password,
		InitAddress:  addrs,
		ClientName:   "e2e-tests",
		DisableCache: true, // prevents CLIENT TRACKING which restricted users can't run
	}
	if inst.Spec.Access.EnableTLS {
		// Build the client config with the operator's own helper rather than a
		// copy of it. The nodes are dialled by IP while the issued certificate
		// carries DNS SANs only, so this is exactly the case the helper has to
		// get right, and running it here puts it under test against a real
		// cert-manager certificate instead of a self-minted one.
		tlsSecret, err := getInstanceTLSSecret(ctx, inst)
		if err != nil {
			return nil, err
		}
		tlsConf, err := util.LoadCertConfigFromSecret(tlsSecret)
		if err != nil {
			return nil, fmt.Errorf("load tls config for %s failed: %w", inst.GetName(), err)
		}
		options.TLSConfig = tlsConf
		// Sentinel connections are configured separately: newSentinelOpt
		// overwrites the client's TLSConfig with SentinelOption.TLSConfig, so
		// setting only the one above leaves the sentinel dialled in plaintext
		// and the node answers the handshake with "wrong version number".
		// Every pod of an instance serves the same certificate, so the same
		// config is correct for both.
		options.Sentinel.TLSConfig = tlsConf
	}
	if inst.Spec.Arch == core.ValkeyFailover {
		// Assign the fields rather than the struct: replacing it would discard
		// the sentinel TLS config set above.
		options.Sentinel.MasterSet = "mymaster"
		sentinelPass, err := sentinelPassword(ctx, inst)
		if err != nil {
			return nil, fmt.Errorf("load sentinel password for %s failed: %w", inst.GetName(), err)
		}
		options.Sentinel.Password = sentinelPass
	} else if inst.Spec.Arch == core.ValkeyCluster {
		options.ShuffleInit = true
	}
	c, err := valkey.NewClient(options)
	if err != nil {
		return nil, err
	}
	// A cluster client fetches its slot map when it is constructed. If the
	// cluster is still settling — right after a config-propagation pod restart,
	// or ACL-triggered reconnects during user create/delete — that snapshot can
	// be missing slots. Every later command on an uncovered slot then fails with
	// "the slot has no valkey node", and the client does not recover on its own:
	// it treats the slot as legitimately empty and never re-fetches. So wait
	// until the cluster reports full slot coverage (cluster_state:ok) and routing
	// works across a spread of slots, rebuilding the client between attempts so
	// it captures a complete topology before any caller uses it.
	if inst.Spec.Arch == core.ValkeyCluster {
		deadline := time.Now().Add(time.Minute * 3)
		for {
			probeErr := func() error {
				// cluster_state flips to ok only once all 16384 slots are
				// assigned, so it is a reliable "fully settled" signal. CLUSTER
				// INFO is unkeyed and works even while the slot map is partial.
				info, e := c.Do(ctx, c.B().ClusterInfo().Build()).ToString()
				if e != nil {
					return e
				}
				if !strings.Contains(info, "cluster_state:ok") {
					return fmt.Errorf("cluster not fully settled: %s", strings.SplitN(info, "\r\n", 2)[0])
				}
				for i := range 16 {
					key := fmt.Sprintf("e2e-routable-probe-%d", i)
					if e := c.Do(ctx, c.B().Get().Key(key).Build()).Error(); e != nil && !valkey.IsValkeyNil(e) {
						return e
					}
				}
				return nil
			}()
			if probeErr == nil {
				break
			}
			if time.Now().After(deadline) {
				c.Close()
				return nil, probeErr
			}
			// Rebuild so the next attempt re-fetches the (now more complete) slot
			// map; a stale client will not re-fetch a slot it believes is empty.
			c.Close()
			time.Sleep(time.Second)
			if c, err = valkey.NewClient(options); err != nil {
				return nil, err
			}
		}
	}
	return c, nil
}

func checkInstanceRead(ctx context.Context, inst *rdsv1alpha1.Valkey, username, password string) {
	By("checking read valkey")
	Eventually(func() error {
		client, err := newValkeyClient(ctx, inst, username, password)
		if err != nil {
			return fmt.Errorf("create client failed: %w", err)
		}
		defer client.Close()

		for i := range 1000 {
			key := fmt.Sprintf("key-%d", i)
			val, err := client.Do(ctx, client.B().Get().Key(key).Build()).ToString()
			if err != nil {
				return fmt.Errorf("get %s failed: %w", key, err)
			}
			if val != key {
				return fmt.Errorf("expected %s, got %s", key, val)
			}
		}
		return nil
	}).WithTimeout(time.Minute * 5).WithPolling(time.Second * 5).Should(Succeed())
}

func checkInstanceWrite(ctx context.Context, inst *rdsv1alpha1.Valkey, username, password string) {
	By("checking write valkey")
	// Mirror checkInstanceRead: rebuild the client and retry the whole loop so a
	// transient cluster-routing gap (e.g. "the slot has no valkey node" while an
	// ACL change churns connections) does not fail the spec — the cluster is
	// healthy and the write succeeds once the client's slot map settles.
	Eventually(func() error {
		client, err := newValkeyClient(ctx, inst, username, password)
		if err != nil {
			return fmt.Errorf("create client failed: %w", err)
		}
		defer client.Close()

		for i := range 1000 {
			key := fmt.Sprintf("key-%d", i)
			if err := client.Do(ctx, client.B().Set().Key(key).Value(key).Build()).Error(); err != nil {
				return fmt.Errorf("set %s failed: %w", key, err)
			}
		}
		return nil
	}).WithTimeout(time.Minute * 5).WithPolling(time.Second * 5).Should(Succeed())
}

type Spec struct {
	Name    string
	Labels  []string
	Timeout time.Duration
	Skip    bool
	Func    func(context.Context, *rdsv1alpha1.Valkey)
}

type TestData struct {
	When       string
	BeforeEach func(version string, accessType corev1.ServiceType) *rdsv1alpha1.Valkey
	Specs      []Spec
	AfterEach  func(*rdsv1alpha1.Valkey)
}

var clusterTestCases = []TestData{
	{
		BeforeEach: func(version string, accessType corev1.ServiceType) *rdsv1alpha1.Valkey {
			inst := &rdsv1alpha1.Valkey{
				ObjectMeta: metav1.ObjectMeta{
					Name:      fmt.Sprintf("cluster-valkey-%s-%s", strings.ReplaceAll(version, ".", "-"), accessSuffix(accessType)),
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
					CustomConfigs: map[string]string{},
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
					Capacity:         ptr.To(resource.MustParse("1Gi")),
				}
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
				Name:   "deploy valkey",
				Labels: []string{"cluster", "deploy"},
				Func: func(ctx context.Context, inst *rdsv1alpha1.Valkey) {
					By("create valkey instance")
					Expect(k8sClient.Create(ctx, inst)).To(Succeed())

					time.Sleep(time.Second * 30)

					By("checking valkey instance created")
					waitInstanceStatusReady(ctx, inst, time.Minute*10)
				},
			},
			{
				Name:   "read/write data",
				Labels: []string{"cluster", "readwrite"},
				Func: func(ctx context.Context, inst *rdsv1alpha1.Valkey) {
					Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(inst), inst)).To(Succeed())
					checkInstanceWrite(ctx, inst, valkeyDefaultUsername, defaultUserPassword(ctx, inst))
					checkInstanceRead(ctx, inst, valkeyDefaultUsername, defaultUserPassword(ctx, inst))
				},
			},
			{
				Name:   "rotate the default user's password",
				Labels: []string{"cluster", "user", "default"},
				Func: func(ctx context.Context, inst *rdsv1alpha1.Valkey) {
					oldPassword := defaultUserPassword(ctx, inst)
					newPassword := rotateDefaultUserPassword(ctx, inst)

					Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(inst), inst)).To(Succeed())
					checkInstanceRead(ctx, inst, valkeyDefaultUsername, newPassword)
					checkInstanceWrite(ctx, inst, valkeyDefaultUsername, newPassword)
					// The User controller sets the new password one node at a time.
					Eventually(func() error {
						c, err := newValkeyClient(ctx, inst, valkeyDefaultUsername, oldPassword)
						if err == nil {
							c.Close()
						}
						return err
					}).WithTimeout(time.Minute*5).WithPolling(time.Second*5).Should(HaveOccurred(), "the old password still works after the rotation")
				},
			},
			{
				Name:   "create and delete users",
				Labels: []string{"cluster", "user"},
				Func: func(ctx context.Context, inst *rdsv1alpha1.Valkey) {
					for _, username := range []string{"user1", "user2", "user3"} {
						password, _ := security.GeneratePassword(12)
						By(fmt.Sprintf("create user %s", username))
						createInstanceUser(ctx, inst, username, password, "+@all ~* &* -acl")

						Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(inst), inst)).To(Succeed())
						checkInstanceRead(ctx, inst, username, password)
						checkInstanceWrite(ctx, inst, username, password)

						By("delete user")
						Expect(k8sClient.Delete(ctx, &v1alpha1.User{
							ObjectMeta: metav1.ObjectMeta{
								Name:      generateValkeyUserInstanceName(inst, username),
								Namespace: inst.GetNamespace(),
							},
						})).To(Succeed())

						By("check user deleted")
						Eventually(func() bool {
							var user v1alpha1.User
							if err := k8sClient.Get(ctx, client.ObjectKey{
								Name:      generateValkeyUserInstanceName(inst, username),
								Namespace: inst.GetNamespace(),
							}, &user); err != nil {
								if errors.IsNotFound(err) {
									return true
								}
							}
							return false
						}).WithTimeout(time.Minute).WithPolling(time.Second * 10).Should(BeTrue())
					}
				},
			},
			{
				Name:   "scale up to 5 shards",
				Labels: []string{"cluster", "scale", "up"},
				Func: func(ctx context.Context, inst *rdsv1alpha1.Valkey) {
					By("update valkey instance to 5 shards")
					Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(inst), inst)).To(Succeed())
					inst.Spec.Replicas.Shards = 5
					Expect(k8sClient.Update(ctx, inst)).To(Succeed())

					time.Sleep(time.Minute)

					waitInstanceStatusReady(ctx, inst, time.Minute*30)
					Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(inst), inst)).To(Succeed())
					checkInstanceRead(ctx, inst, valkeyDefaultUsername, defaultUserPassword(ctx, inst))
					checkInstanceWrite(ctx, inst, valkeyDefaultUsername, defaultUserPassword(ctx, inst))
				},
			},
			{
				Name:   "scale down to 3 shards",
				Labels: []string{"cluster", "scale", "down"},
				Func: func(ctx context.Context, inst *rdsv1alpha1.Valkey) {
					By("update valkey instance to 3 shards")
					Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(inst), inst)).To(Succeed())
					inst.Spec.Replicas.Shards = 3
					Expect(k8sClient.Update(ctx, inst)).To(Succeed())

					time.Sleep(time.Minute)

					waitInstanceStatusReady(ctx, inst, time.Minute*30)
					Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(inst), inst)).To(Succeed())
					checkInstanceRead(ctx, inst, valkeyDefaultUsername, defaultUserPassword(ctx, inst))
					checkInstanceWrite(ctx, inst, valkeyDefaultUsername, defaultUserPassword(ctx, inst))
				},
			},
			{
				Name:   "restart valkey",
				Labels: []string{"cluster", "restart"},
				Func: func(ctx context.Context, inst *rdsv1alpha1.Valkey) {
					By("update valkey instance to restart")
					Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(inst), inst)).To(Succeed())
					inst.Spec.PodAnnotations = map[string]string{
						builder.RestartAnnotationKey: time.Now().Format(time.RFC3339Nano),
					}
					Expect(k8sClient.Update(ctx, inst)).To(Succeed())

					time.Sleep(time.Minute)

					waitInstanceStatusReady(ctx, inst, time.Minute*10)
					Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(inst), inst)).To(Succeed())
					checkInstanceRead(ctx, inst, valkeyDefaultUsername, defaultUserPassword(ctx, inst))
					checkInstanceWrite(ctx, inst, valkeyDefaultUsername, defaultUserPassword(ctx, inst))
				},
			},
			{
				Name:   "update valkey",
				Labels: []string{"cluster", "update"},
				Func: func(ctx context.Context, inst *rdsv1alpha1.Valkey) {
					By("update valkey instance resources")
					Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(inst), inst)).To(Succeed())
					inst.Spec.Resources = corev1.ResourceRequirements{
						Limits: corev1.ResourceList{
							corev1.ResourceCPU:    resource.MustParse("300m"),
							corev1.ResourceMemory: resource.MustParse("300Mi"),
						},
						Requests: corev1.ResourceList{
							corev1.ResourceCPU:    resource.MustParse("300m"),
							corev1.ResourceMemory: resource.MustParse("300Mi"),
						},
					}
					Expect(k8sClient.Update(ctx, inst)).To(Succeed())

					time.Sleep(time.Minute)

					waitInstanceStatusReady(ctx, inst, time.Minute*10)
					Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(inst), inst)).To(Succeed())
					checkInstanceRead(ctx, inst, valkeyDefaultUsername, defaultUserPassword(ctx, inst))
					checkInstanceWrite(ctx, inst, valkeyDefaultUsername, defaultUserPassword(ctx, inst))
				},
			},
			{
				Name:   "delete valkey",
				Labels: []string{"cluster", "delete"},
				Func: func(ctx context.Context, inst *rdsv1alpha1.Valkey) {
					deleteInstance(ctx, inst)
				},
			},
		},
	},
}

var failoverTestCases = []TestData{
	{
		BeforeEach: func(version string, accessType corev1.ServiceType) *rdsv1alpha1.Valkey {
			inst := &rdsv1alpha1.Valkey{
				ObjectMeta: metav1.ObjectMeta{
					Name:      fmt.Sprintf("failover-valkey-%s-%s", strings.ReplaceAll(version, ".", "-"), accessSuffix(accessType)),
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
					CustomConfigs: map[string]string{},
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
					Capacity:         ptr.To(resource.MustParse("1Gi")),
				}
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
				Name:   "deploy valkey",
				Labels: []string{"failover", "deploy"},
				Func: func(ctx context.Context, inst *rdsv1alpha1.Valkey) {
					By("create valkey instance")
					Expect(k8sClient.Create(ctx, inst)).To(Succeed())

					time.Sleep(time.Second * 30)

					By("checking valkey instance created")
					waitInstanceStatusReady(ctx, inst, time.Minute*10)
				},
			},
			{
				Name:   "read/write data",
				Labels: []string{"failover", "readwrite"},
				Func: func(ctx context.Context, inst *rdsv1alpha1.Valkey) {
					Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(inst), inst)).To(Succeed())
					checkInstanceWrite(ctx, inst, valkeyDefaultUsername, defaultUserPassword(ctx, inst))
					checkInstanceRead(ctx, inst, valkeyDefaultUsername, defaultUserPassword(ctx, inst))
				},
			},
			{
				Name:   "rotate the default user's password",
				Labels: []string{"failover", "user", "default"},
				Func: func(ctx context.Context, inst *rdsv1alpha1.Valkey) {
					oldPassword := defaultUserPassword(ctx, inst)
					newPassword := rotateDefaultUserPassword(ctx, inst)

					Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(inst), inst)).To(Succeed())
					checkInstanceRead(ctx, inst, valkeyDefaultUsername, newPassword)
					checkInstanceWrite(ctx, inst, valkeyDefaultUsername, newPassword)
					// The User controller sets the new password one node at a time.
					Eventually(func() error {
						c, err := newValkeyClient(ctx, inst, valkeyDefaultUsername, oldPassword)
						if err == nil {
							c.Close()
						}
						return err
					}).WithTimeout(time.Minute*5).WithPolling(time.Second*5).Should(HaveOccurred(), "the old password still works after the rotation")
				},
			},
			{
				Name:   "create and delete users",
				Labels: []string{"failover", "user"},
				Func: func(ctx context.Context, inst *rdsv1alpha1.Valkey) {
					for _, username := range []string{"user1", "user2", "user3"} {
						password, _ := security.GeneratePassword(12)
						By(fmt.Sprintf("create user %s", username))
						createInstanceUser(ctx, inst, username, password, "+@all ~* &* -acl")

						Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(inst), inst)).To(Succeed())
						checkInstanceRead(ctx, inst, username, password)
						checkInstanceWrite(ctx, inst, username, password)

						By("delete user")
						Expect(k8sClient.Delete(ctx, &v1alpha1.User{
							ObjectMeta: metav1.ObjectMeta{
								Name:      generateValkeyUserInstanceName(inst, username),
								Namespace: inst.GetNamespace(),
							},
						})).To(Succeed())

						By("check user deleted")
						Eventually(func() bool {
							var user v1alpha1.User
							if err := k8sClient.Get(ctx, client.ObjectKey{
								Name:      generateValkeyUserInstanceName(inst, username),
								Namespace: inst.GetNamespace(),
							}, &user); err != nil {
								if errors.IsNotFound(err) {
									return true
								}
							}
							return false
						}).WithTimeout(time.Minute).WithPolling(time.Second * 10).Should(BeTrue())
					}
				},
			},
			{
				Name:   "scale up to 3 replicas",
				Labels: []string{"failover", "scale", "up"},
				Func: func(ctx context.Context, inst *rdsv1alpha1.Valkey) {
					By("update valkey instance to 3 replicas")
					Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(inst), inst)).To(Succeed())
					inst.Spec.Replicas.ReplicasOfShard = 3
					Expect(k8sClient.Update(ctx, inst)).To(Succeed())

					time.Sleep(time.Minute)

					waitInstanceStatusReady(ctx, inst, time.Minute*10)
					Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(inst), inst)).To(Succeed())
					checkInstanceRead(ctx, inst, valkeyDefaultUsername, defaultUserPassword(ctx, inst))
					checkInstanceWrite(ctx, inst, valkeyDefaultUsername, defaultUserPassword(ctx, inst))
				},
			},
			{
				Name:   "scale down to 2 replicas",
				Labels: []string{"failover", "scale", "down"},
				Func: func(ctx context.Context, inst *rdsv1alpha1.Valkey) {
					By("update valkey instance to 1 replicas")
					Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(inst), inst)).To(Succeed())
					inst.Spec.Replicas.ReplicasOfShard = 2
					Expect(k8sClient.Update(ctx, inst)).To(Succeed())

					time.Sleep(time.Minute)

					waitInstanceStatusReady(ctx, inst, time.Minute*10)
					Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(inst), inst)).To(Succeed())
					checkInstanceRead(ctx, inst, valkeyDefaultUsername, defaultUserPassword(ctx, inst))
					checkInstanceWrite(ctx, inst, valkeyDefaultUsername, defaultUserPassword(ctx, inst))
				},
			},
			{
				Name: "restart valkey",
				Func: func(ctx context.Context, inst *rdsv1alpha1.Valkey) {
					By("update valkey instance to restart")
					Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(inst), inst)).To(Succeed())
					inst.Spec.PodAnnotations = map[string]string{
						builder.RestartAnnotationKey: time.Now().Format(time.RFC3339Nano),
					}
					Expect(k8sClient.Update(ctx, inst)).To(Succeed())

					time.Sleep(time.Minute)

					waitInstanceStatusReady(ctx, inst, time.Minute*10)
					Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(inst), inst)).To(Succeed())
					checkInstanceRead(ctx, inst, valkeyDefaultUsername, defaultUserPassword(ctx, inst))
					checkInstanceWrite(ctx, inst, valkeyDefaultUsername, defaultUserPassword(ctx, inst))
				},
			},
			{
				Name:   "update valkey",
				Labels: []string{"failover", "update"},
				Func: func(ctx context.Context, inst *rdsv1alpha1.Valkey) {
					By("update valkey instance resources")
					Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(inst), inst)).To(Succeed())
					inst.Spec.Resources = corev1.ResourceRequirements{
						Limits: corev1.ResourceList{
							corev1.ResourceCPU:    resource.MustParse("300m"),
							corev1.ResourceMemory: resource.MustParse("300Mi"),
						},
						Requests: corev1.ResourceList{
							corev1.ResourceCPU:    resource.MustParse("300m"),
							corev1.ResourceMemory: resource.MustParse("300Mi"),
						},
					}
					Expect(k8sClient.Update(ctx, inst)).To(Succeed())

					time.Sleep(time.Minute)

					waitInstanceStatusReady(ctx, inst, time.Minute*10)
					Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(inst), inst)).To(Succeed())
					checkInstanceRead(ctx, inst, valkeyDefaultUsername, defaultUserPassword(ctx, inst))
					checkInstanceWrite(ctx, inst, valkeyDefaultUsername, defaultUserPassword(ctx, inst))
				},
			},
			{
				Name:   "delete valkey",
				Labels: []string{"failover", "delete"},
				Func: func(ctx context.Context, inst *rdsv1alpha1.Valkey) {
					deleteInstance(ctx, inst)
				},
			},
		},
	},
}

var replicationTestCases = []TestData{
	{
		BeforeEach: func(version string, accessType corev1.ServiceType) *rdsv1alpha1.Valkey {
			inst := &rdsv1alpha1.Valkey{
				ObjectMeta: metav1.ObjectMeta{
					Name:      fmt.Sprintf("replica-valkey-%s-%s", strings.ReplaceAll(version, ".", "-"), accessSuffix(accessType)),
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
					CustomConfigs: map[string]string{},
					Access: core.InstanceAccess{
						ServiceType: accessType,
					},
					Exporter: &rdsv1alpha1.ValkeyExporter{},
				},
			}
			if defaltStorageClass != "" {
				inst.Spec.Storage = &core.Storage{
					StorageClassName: ptr.To(defaltStorageClass),
					Capacity:         ptr.To(resource.MustParse("1Gi")),
				}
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
				Name:   "deploy valkey",
				Labels: []string{"replica", "deploy"},
				Func: func(ctx context.Context, inst *rdsv1alpha1.Valkey) {
					By("create valkey instance")
					Expect(k8sClient.Create(ctx, inst)).To(Succeed())

					time.Sleep(time.Second * 30)

					By("checking valkey instance created")
					waitInstanceStatusReady(ctx, inst, time.Minute*10)
				},
			},
			{
				Name:   "read/write data",
				Labels: []string{"replica", "readwrite"},
				Func: func(ctx context.Context, inst *rdsv1alpha1.Valkey) {
					Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(inst), inst)).To(Succeed())
					checkInstanceWrite(ctx, inst, valkeyDefaultUsername, defaultUserPassword(ctx, inst))
					checkInstanceRead(ctx, inst, valkeyDefaultUsername, defaultUserPassword(ctx, inst))
				},
			},
			{
				Name:   "rotate the default user's password",
				Labels: []string{"replica", "user", "default"},
				Func: func(ctx context.Context, inst *rdsv1alpha1.Valkey) {
					oldPassword := defaultUserPassword(ctx, inst)
					newPassword := rotateDefaultUserPassword(ctx, inst)

					Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(inst), inst)).To(Succeed())
					checkInstanceRead(ctx, inst, valkeyDefaultUsername, newPassword)
					checkInstanceWrite(ctx, inst, valkeyDefaultUsername, newPassword)
					// The User controller sets the new password one node at a time.
					Eventually(func() error {
						c, err := newValkeyClient(ctx, inst, valkeyDefaultUsername, oldPassword)
						if err == nil {
							c.Close()
						}
						return err
					}).WithTimeout(time.Minute*5).WithPolling(time.Second*5).Should(HaveOccurred(), "the old password still works after the rotation")
				},
			},
			{
				Name:   "create and delete users",
				Labels: []string{"replica", "user"},
				Func: func(ctx context.Context, inst *rdsv1alpha1.Valkey) {
					for _, username := range []string{"user1", "user2", "user3"} {
						password, _ := security.GeneratePassword(12)
						By(fmt.Sprintf("create user %s", username))
						createInstanceUser(ctx, inst, username, password, "+@all ~* &* -acl")

						Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(inst), inst)).To(Succeed())
						checkInstanceRead(ctx, inst, username, password)
						checkInstanceWrite(ctx, inst, username, password)

						By("delete user")
						Expect(k8sClient.Delete(ctx, &v1alpha1.User{
							ObjectMeta: metav1.ObjectMeta{
								Name:      generateValkeyUserInstanceName(inst, username),
								Namespace: inst.GetNamespace(),
							},
						})).To(Succeed())

						By("check user deleted")
						Eventually(func() bool {
							var user v1alpha1.User
							if err := k8sClient.Get(ctx, client.ObjectKey{
								Name:      generateValkeyUserInstanceName(inst, username),
								Namespace: inst.GetNamespace(),
							}, &user); err != nil {
								if errors.IsNotFound(err) {
									return true
								}
							}
							return false
						}).WithTimeout(time.Minute).WithPolling(time.Second * 10).Should(BeTrue())
					}
				},
			},
			{
				Name:   "restart valkey",
				Labels: []string{"replica", "restart"},
				Func: func(ctx context.Context, inst *rdsv1alpha1.Valkey) {
					By("restart valkey instance to restart")
					Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(inst), inst)).To(Succeed())
					inst.Spec.PodAnnotations = map[string]string{
						builder.RestartAnnotationKey: time.Now().Format(time.RFC3339Nano),
					}
					Expect(k8sClient.Update(ctx, inst)).To(Succeed())

					time.Sleep(time.Minute)

					waitInstanceStatusReady(ctx, inst, time.Minute*10)
					Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(inst), inst)).To(Succeed())
					checkInstanceWrite(ctx, inst, valkeyDefaultUsername, defaultUserPassword(ctx, inst))
					checkInstanceRead(ctx, inst, valkeyDefaultUsername, defaultUserPassword(ctx, inst))
				},
			},
			{
				Name:   "update valkey",
				Labels: []string{"replica", "update"},
				Func: func(ctx context.Context, inst *rdsv1alpha1.Valkey) {
					By("update valkey instance resources")
					Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(inst), inst)).To(Succeed())
					inst.Spec.Resources = corev1.ResourceRequirements{
						Limits: corev1.ResourceList{
							corev1.ResourceCPU:    resource.MustParse("300m"),
							corev1.ResourceMemory: resource.MustParse("300Mi"),
						},
						Requests: corev1.ResourceList{
							corev1.ResourceCPU:    resource.MustParse("300m"),
							corev1.ResourceMemory: resource.MustParse("300Mi"),
						},
					}
					Expect(k8sClient.Update(ctx, inst)).To(Succeed())

					time.Sleep(time.Minute)

					waitInstanceStatusReady(ctx, inst, time.Minute*10)
					Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(inst), inst)).To(Succeed())
					checkInstanceWrite(ctx, inst, valkeyDefaultUsername, defaultUserPassword(ctx, inst))
					checkInstanceRead(ctx, inst, valkeyDefaultUsername, defaultUserPassword(ctx, inst))
				},
			},
			{
				Name:   "delete instance",
				Labels: []string{"replica", "delete"},
				Func: func(ctx context.Context, inst *rdsv1alpha1.Valkey) {
					deleteInstance(ctx, inst)
				},
			},
		},
	},
}
