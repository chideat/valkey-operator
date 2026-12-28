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
	"time"

	"github.com/chideat/valkey-operator/api/core"
	rdsv1alpha1 "github.com/chideat/valkey-operator/api/rds/v1alpha1"
	"github.com/chideat/valkey-operator/api/v1alpha1"
	"github.com/chideat/valkey-operator/internal/builder/failoverbuilder"
	"github.com/chideat/valkey-operator/test/utils"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	corev1 "k8s.io/api/core/v1"
	storagev1 "k8s.io/api/storage/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// The sentinel-outage specs in failoverExtraSpecs run with EmptyDir by default when
// STORAGE_CLASS is unset. On an instance with persistent storage, a restarting data pod
// keeps its dump.rdb on its PVC and skips peer lookup (hasDataSet returns true so a full
// restart never discards the only copy on disk). These specs exercise the same sentinel
// outages against a PVC-backed failover instance.

func storageTestVersion() string {
	if v := utils.GetEnv("STORAGE_TEST_VERSION"); v != "" {
		return v
	}
	if len(supportedVersions) == 0 {
		return ""
	}
	return supportedVersions[len(supportedVersions)-1]
}

// resolveStorageClass returns STORAGE_CLASS when set, otherwise the cluster's default
// StorageClass (e.g. "standard" on kind). Empty string means no dynamic StorageClass is usable.
func resolveStorageClass(ctx context.Context) string {
	if defaltStorageClass != "" {
		return defaltStorageClass
	}
	var list storagev1.StorageClassList
	if err := k8sClient.List(ctx, &list); err != nil {
		return ""
	}
	for i := range list.Items {
		sc := &list.Items[i]
		if sc.Annotations["storageclass.kubernetes.io/is-default-class"] == "true" ||
			sc.Annotations["storageclass.beta.kubernetes.io/is-default-class"] == "true" {
			return sc.Name
		}
	}
	return ""
}

func newStorageFailoverInstance(version string, accessType corev1.ServiceType) *rdsv1alpha1.Valkey {
	if version == "" || version != storageTestVersion() {
		return nil
	}
	sc := resolveStorageClass(context.Background())
	if sc == "" {
		return nil
	}

	inst := &rdsv1alpha1.Valkey{
		ObjectMeta: metav1.ObjectMeta{
			Name:      fmt.Sprintf("failover-pvc-%s", accessSuffix(accessType)),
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
			Storage: &core.Storage{
				StorageClassName: ptr.To(sc),
				Capacity:         ptr.To(resource.MustParse("1Gi")),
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

func failoverStorageSpecs() []Spec {
	return []Spec{
		{
			Name:   "deploy a failover instance with storage",
			Labels: []string{"failover", "storage", "deploy"},
			Func: func(ctx context.Context, inst *rdsv1alpha1.Valkey) {
				if inst == nil {
					Skip("storage failover tests run on one version and require a StorageClass")
				}
				if err := k8sClient.Create(ctx, inst); err != nil && !errors.IsAlreadyExists(err) {
					Expect(err).To(Succeed())
				}
				time.Sleep(time.Second * 30)
				waitInstanceStatusReady(ctx, inst, time.Minute*10)
				createInstanceUser(ctx, inst, "default", valkeyDefaultPassword, "+@all ~* &* -acl")

				By("verifying persistent volume claims are bound")
				var pvcs corev1.PersistentVolumeClaimList
				Expect(k8sClient.List(ctx, &pvcs,
					client.InNamespace(inst.GetNamespace()),
					client.MatchingLabels(failoverbuilder.GenerateCommonLabels(inst.GetName())),
				)).To(Succeed())
				Expect(pvcs.Items).To(HaveLen(int(inst.Spec.Replicas.ReplicasOfShard)))
				for _, pvc := range pvcs.Items {
					Expect(pvc.Status.Phase).To(Equal(corev1.ClaimBound))
				}

				Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(inst), inst)).To(Succeed())
				checkInstanceWrite(ctx, inst, valkeyDefaultUsername, valkeyDefaultPassword)
			},
		},
		{
			// Graceful restart of the replica persists dump.rdb to its PVC, so the restarted pod
			// takes the hasDataSet == true path while the sentinel nodes are away. The primary is
			// then stopped as in a roll, and all keys must survive once the sentinel nodes return.
			Name:    "restarting the data pods with storage without the sentinel nodes keeps the data",
			Labels:  []string{"failover", "storage", "sentinel-outage"},
			Timeout: 40 * time.Minute,
			Func: func(ctx context.Context, inst *rdsv1alpha1.Valkey) {
				if inst == nil {
					Skip("storage failover tests run on one version and require a StorageClass")
				}
				Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(inst), inst)).To(Succeed())
				checkInstanceWrite(ctx, inst, valkeyDefaultUsername, valkeyDefaultPassword)
				primary, replica := getSentinelReplicaInfo(ctx, inst)
				Expect(primary).NotTo(BeEmpty())
				Expect(replica).NotTo(BeEmpty())

				By("keeping the sentinel nodes away")
				back := keepSentinelPodsAway(ctx, inst)
				defer back()

				By("restarting the replica")
				killPod(ctx, testNamespace, replica)
				if !waitPodReady(ctx, replica, time.Minute*4) {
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
				checkInstanceRead(ctx, inst, valkeyDefaultUsername, valkeyDefaultPassword)
			},
		},
		{
			// Stopping the primary while the sentinel nodes are away on a PVC-backed instance:
			// both pods keep their persisted datasets and the instance must recover with all keys.
			Name:    "stopping the primary with storage without the sentinel nodes keeps the data",
			Labels:  []string{"failover", "storage", "sentinel-outage"},
			Timeout: 40 * time.Minute,
			Func: func(ctx context.Context, inst *rdsv1alpha1.Valkey) {
				if inst == nil {
					Skip("storage failover tests run on one version and require a StorageClass")
				}
				Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(inst), inst)).To(Succeed())
				checkInstanceWrite(ctx, inst, valkeyDefaultUsername, valkeyDefaultPassword)
				primary, replica := getSentinelReplicaInfo(ctx, inst)
				Expect(primary).NotTo(BeEmpty())
				Expect(replica).NotTo(BeEmpty())

				By("keeping the sentinel nodes away")
				back := keepSentinelPodsAway(ctx, inst)
				defer back()

				By("stopping the primary")
				killPod(ctx, testNamespace, primary)
				if waitPodReady(ctx, primary, time.Minute*3) {
					time.Sleep(time.Second * 30)
				}

				By("letting the sentinel nodes come back")
				back()
				time.Sleep(time.Minute)
				waitInstanceStatusReady(ctx, inst, time.Minute*15)
				checkInstanceRead(ctx, inst, valkeyDefaultUsername, valkeyDefaultPassword)
			},
		},
		{
			Name:   "delete the failover instance with storage",
			Labels: []string{"failover", "storage", "delete"},
			Func: func(ctx context.Context, inst *rdsv1alpha1.Valkey) {
				if inst == nil {
					Skip("storage failover tests run on one version and require a StorageClass")
				}
				deleteInstance(ctx, inst)
			},
		},
	}
}

func init() {
	failoverTestCases = append(failoverTestCases, TestData{
		When:       "with storage",
		BeforeEach: newStorageFailoverInstance,
		Specs:      failoverStorageSpecs(),
	})
}
