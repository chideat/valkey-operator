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
	"strings"
	"time"

	"github.com/chideat/valkey-operator/api/core"
	rdsv1alpha1 "github.com/chideat/valkey-operator/api/rds/v1alpha1"
	"github.com/chideat/valkey-operator/api/v1alpha1"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// The direct upgrade specs take an instance of every older version the suite tests straight
// to the newest one, skipping the versions in between, as a user who stayed on an old
// version does. Data written before the upgrade must be read back after it, and every node
// must run the newest version. They run in the job of the version upgraded from, so the
// newest version's job has none.

// newestVersion is the version the direct upgrade specs upgrade to: the newest the suite
// tests.
func newestVersion() string {
	if len(supportedVersions) == 0 {
		return ""
	}
	return supportedVersions[len(supportedVersions)-1]
}

// newDirectUpgradeInstance builds an instance of the given architecture at version, or
// returns nil when version is the newest and there is nothing to upgrade to.
func newDirectUpgradeInstance(arch core.Arch, version string, accessType corev1.ServiceType) *rdsv1alpha1.Valkey {
	if newest := newestVersion(); newest == "" || version == newest {
		return nil
	}

	inst := &rdsv1alpha1.Valkey{
		ObjectMeta: metav1.ObjectMeta{
			Name: fmt.Sprintf("%s-upgrade-%s-%s", arch,
				strings.ReplaceAll(version, ".", ""), accessSuffix(accessType)),
			Namespace: testNamespace,
		},
		Spec: rdsv1alpha1.ValkeySpec{
			Arch:    arch,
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
		},
	}
	switch arch {
	case core.ValkeyCluster:
		inst.Spec.Replicas.Shards = 3
		inst.Spec.AffinityPolicy = ptr.To(core.AntiAffinityInShard)
	case core.ValkeyFailover:
		inst.Spec.Sentinel = &v1alpha1.SentinelSettings{
			SentinelSpec: v1alpha1.SentinelSpec{Replicas: 3},
		}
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

// directUpgradeTestData upgrades an instance of the architecture to the newest version.
func directUpgradeTestData(arch core.Arch, archLabel string) TestData {
	labels := []string{archLabel, "upgrade"}
	skipUnlessOlder := func(inst *rdsv1alpha1.Valkey) {
		if inst == nil {
			Skip("the direct upgrade specs run for the versions older than the newest")
		}
	}
	return TestData{
		When: "direct upgrade to the newest version",
		BeforeEach: func(version string, accessType corev1.ServiceType) *rdsv1alpha1.Valkey {
			return newDirectUpgradeInstance(arch, version, accessType)
		},
		Specs: []Spec{
			{
				Name:   "deploy the instance to upgrade",
				Labels: append(labels, "deploy"),
				Func: func(ctx context.Context, inst *rdsv1alpha1.Valkey) {
					skipUnlessOlder(inst)
					Expect(k8sClient.Create(ctx, inst)).To(Succeed())
					time.Sleep(time.Second * 30)
					waitInstanceStatusReady(ctx, inst, time.Minute*10)
					Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(inst), inst)).To(Succeed())
					checkInstanceWrite(ctx, inst, valkeyDefaultUsername, defaultUserPassword(ctx, inst))
				},
			},
			{
				Name:    "upgrade straight to the newest version",
				Labels:  labels,
				Timeout: 45 * time.Minute,
				Func: func(ctx context.Context, inst *rdsv1alpha1.Valkey) {
					skipUnlessOlder(inst)
					patchInstanceVersion(ctx, inst, newestVersion(), 45*time.Minute)
					Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(inst), inst)).To(Succeed())
					checkInstanceVersion(ctx, inst, valkeyDefaultUsername, defaultUserPassword(ctx, inst), newestVersion())
					checkInstanceRead(ctx, inst, valkeyDefaultUsername, defaultUserPassword(ctx, inst))
					checkInstanceWrite(ctx, inst, valkeyDefaultUsername, defaultUserPassword(ctx, inst))
				},
			},
			{
				Name:   "delete the upgraded instance",
				Labels: append(labels, "delete"),
				Func: func(ctx context.Context, inst *rdsv1alpha1.Valkey) {
					skipUnlessOlder(inst)
					deleteInstance(ctx, inst)
				},
			},
		},
	}
}

func init() {
	clusterTestCases = append(clusterTestCases, directUpgradeTestData(core.ValkeyCluster, "cluster"))
	failoverTestCases = append(failoverTestCases, directUpgradeTestData(core.ValkeyFailover, "failover"))
	replicationTestCases = append(replicationTestCases, directUpgradeTestData(core.ValkeyReplica, "replication"))
}
