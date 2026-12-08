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
	"os/exec"
	"slices"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	rdsv1alpha1 "github.com/chideat/valkey-operator/api/rds/v1alpha1"
	"github.com/chideat/valkey-operator/test/utils"
)

var (
	skipDeployOperator    = (utils.GetEnv("SKIP_DEPLOY_OPERATOR") != "")
	skipDeployPrometheus  = (utils.GetEnv("SKIP_DEPLOY_PROMETHEUS") != "")
	skipDeployCertManager = (utils.GetEnv("SKIP_DEPLOY_CERT_MANAGER") != "")
	skipClusterTests      = (utils.GetEnv("SKIP_CLUSTER_TESTS") != "")
	skipFailoverTests     = (utils.GetEnv("SKIP_FAILOVER_TESTS") != "")
	skipReplicationTests  = (utils.GetEnv("SKIP_REPLICATION_TESTS") != "")
	skipVersions          = strings.Split(utils.GetEnv("SKIP_VERSIONS"), ",")

	namespace = utils.GetEnv("NAMESPACE", "valkey-system")
)

var (
	supportedVersions = []string{"7.2", "8.0", "8.1", "9.0", "9.1", "9.2"}

	// Access modes every version is exercised against. ClusterIP is the default
	// an instance gets when access.serviceType is unset, NodePort the exposed
	// path; the two reach the instance through different service wiring, so a
	// regression in one is invisible from the other.
	testedServiceTypes = []corev1.ServiceType{
		corev1.ServiceTypeClusterIP,
		corev1.ServiceTypeNodePort,
	}
)

func init() {
	// Filter out skipped versions
	filteredVersions := []string{}
	for _, v := range supportedVersions {
		if !slices.Contains(skipVersions, v) {
			filteredVersions = append(filteredVersions, v)
		}
	}
	supportedVersions = filteredVersions
}

type TestParameter struct {
	Version     string
	ServiceType corev1.ServiceType
}

var _ = Describe("controller", Ordered, func() {
	BeforeAll(func() {
		if !skipDeployPrometheus {
			By("installing prometheus operator")
			Expect(utils.InstallPrometheusOperator()).To(Succeed())
		}

		if !skipDeployCertManager {
			By("installing the cert-manager")
			Expect(utils.InstallCertManager()).To(Succeed())
		}

		By("creating manager namespace")
		_ = k8sClient.Create(context.Background(), &corev1.Namespace{
			ObjectMeta: metav1.ObjectMeta{
				Name: namespace,
			},
		})

		By("creating test namespace")
		_ = k8sClient.Create(context.Background(), &corev1.Namespace{
			ObjectMeta: metav1.ObjectMeta{
				Name: testNamespace,
			},
		})

		// clean all valkey instances in the test namespace
		By("cleaning all valkey instances in the test namespace")
		valkeyList := &rdsv1alpha1.ValkeyList{}
		err := k8sClient.List(context.Background(), valkeyList, &client.ListOptions{
			Namespace: testNamespace,
		})
		Expect(err).To(Succeed())
		for _, item := range valkeyList.Items {
			Expect(k8sClient.Delete(context.Background(), &item)).To(Succeed())
		}
		if len(valkeyList.Items) > 0 {
			time.Sleep(time.Second * 5)
		}

		// An operator installed before the suite may have turned ready only now.
		if skipDeployOperator {
			By("waiting for the admission webhooks to answer")
			waitForAdmission(context.Background())
		}
	})

	AfterAll(func() {
		if !skipDeployPrometheus {
			By("uninstalling the Prometheus manager bundle")
			utils.UninstallPrometheusOperator()
		}

		if !skipDeployCertManager {
			By("uninstalling the cert-manager bundle")
			utils.UninstallCertManager()
		}
	})

	Context("Operator", Label("operator"), func() {
		BeforeEach(func() {
			if skipDeployOperator {
				Skip("skipping the operator deployment")
			}
		})

		It("should run successfully", func() {
			var controllerPodName string
			var err error

			// projectimage stores the name of the image used in the example
			var projectimage = "example.com/valkey-operator:v0.0.1"

			By("building the manager(Operator) image")
			cmd := exec.Command("make", "docker-build", fmt.Sprintf("IMG=%s", projectimage))
			_, err = utils.Run(cmd)
			ExpectWithOffset(1, err).NotTo(HaveOccurred())

			By("loading the the manager(Operator) image on Kind")
			err = utils.LoadImageToKindClusterWithName(projectimage)
			ExpectWithOffset(1, err).NotTo(HaveOccurred())

			By("installing CRDs")
			cmd = exec.Command("make", "install")
			_, err = utils.Run(cmd)
			ExpectWithOffset(1, err).NotTo(HaveOccurred())

			By("deploying the controller-manager")
			cmd = exec.Command("make", "deploy", fmt.Sprintf("IMG=%s", projectimage))
			_, err = utils.Run(cmd)
			ExpectWithOffset(1, err).NotTo(HaveOccurred())

			By("validating that the controller-manager pod is running as expected")
			verifyControllerUp := func() error {
				// Get pod name
				cmd = exec.Command("kubectl", "get",
					"pods", "-l", "control-plane=controller-manager",
					"-o", "go-template={{ range .items }}"+
						"{{ if not .metadata.deletionTimestamp }}"+
						"{{ .metadata.name }}"+
						"{{ \"\\n\" }}{{ end }}{{ end }}",
					"-n", namespace,
				)

				podOutput, err := utils.Run(cmd)
				ExpectWithOffset(2, err).NotTo(HaveOccurred())
				podNames := utils.GetNonEmptyLines(string(podOutput))
				if len(podNames) != 1 {
					return fmt.Errorf("expect 1 controller pods running, but got %d", len(podNames))
				}
				controllerPodName = podNames[0]
				ExpectWithOffset(2, controllerPodName).Should(ContainSubstring("controller-manager"))

				// Validate pod status
				cmd = exec.Command("kubectl", "get",
					"pods", controllerPodName, "-o", "jsonpath={.status.phase}",
					"-n", namespace,
				)
				status, err := utils.Run(cmd)
				ExpectWithOffset(2, err).NotTo(HaveOccurred())
				if string(status) != "Running" {
					return fmt.Errorf("controller pod in %s status", status)
				}
				return nil
			}
			EventuallyWithOffset(1, verifyControllerUp, time.Minute, time.Second).Should(Succeed())

			By("waiting for the admission webhooks to answer")
			waitForAdmission(context.Background())
		})
	})

	Context("webhook validation", Label("webhook"), func() {
		It("webhook rejects version downgrade", SpecTimeout(time.Minute*5), func(ctx context.Context) {
			inst := newClusterInstance("9.0", corev1.ServiceTypeNodePort)
			By("create valkey instance at version 9.0")
			Expect(k8sClient.Create(ctx, inst)).To(Succeed())
			// No need to wait for ready — we only need the CR to exist in the API server.
			// The webhook fires on the UPDATE request regardless of instance readiness.

			By("attempt to downgrade version to 8.1 (retry on conflict until webhook responds)")
			// The operator reconciles the CR concurrently, causing resourceVersion conflicts.
			// Kubernetes checks resourceVersion before calling admission webhooks, so we must
			// retry with a fresh Get until we get a definitive response (webhook rejection or success).
			var updateErr error
			Eventually(func() bool {
				if err := k8sClient.Get(ctx, client.ObjectKeyFromObject(inst), inst); err != nil {
					return false
				}
				inst.Spec.Version = "8.1"
				updateErr = k8sClient.Update(ctx, inst)
				// Retry only on optimistic-concurrency conflict; any other result is final.
				return updateErr == nil || !apierrors.IsConflict(updateErr)
			}).WithTimeout(time.Minute).WithPolling(time.Second*2).Should(BeTrue(),
				"update did not get a definitive response (kept getting conflict errors)")
			Expect(updateErr).To(HaveOccurred(), "version downgrade should have been rejected by webhook")
			Expect(updateErr.Error()).To(ContainSubstring("downgrade"))

			By("cleanup")
			Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(inst), inst)).To(Succeed())
			deleteInstance(ctx, inst)
		})
	})

	Context("create and test cluster instance", Label("cluster"), func() {
		BeforeEach(func() {
			if skipClusterTests {
				Skip("skipping the cluster tests")
			}
		})

		var (
			inst *rdsv1alpha1.Valkey
		)

		// Generate test parameters for all supported versions against each access mode
		testParameters := []TestParameter{}
		for _, version := range supportedVersions {
			for _, serviceType := range testedServiceTypes {
				testParameters = append(testParameters, TestParameter{
					Version:     version,
					ServiceType: serviceType,
				})
			}
		}

		for _, param := range testParameters {
			Context(fmt.Sprintf("version %s access %s", param.Version, param.ServiceType),
				Label("v"+param.Version, string(param.ServiceType)), func() {
				for _, cases := range clusterTestCases {
					Context(cases.When, func() {
						if cases.BeforeEach != nil {
							BeforeEach(func() {
								inst = cases.BeforeEach(param.Version, param.ServiceType)
							})
						}
						for _, spec := range cases.Specs {
							if spec.Skip {
								continue
							}
							opts := []any{
								func(ctx context.Context) {
									spec.Func(ctx, inst)
								},
							}
							if len(spec.Labels) > 0 {
								opts = append(opts, Label(spec.Labels...))
							}
							if spec.Timeout > 0 {
								opts = append(opts, SpecTimeout(spec.Timeout))
							} else {
								opts = append(opts, SpecTimeout(time.Minute*30))
							}
							It(spec.Name, opts...)
						}

						if cases.AfterEach != nil {
							AfterEach(func() {
								cases.AfterEach(inst)
							})
						}
					})
				}
			})
		}
	})

	Context("create and test failover instance", Label("failover"), func() {
		BeforeEach(func() {
			if skipFailoverTests {
				Skip("skipping the failover tests")
			}
		})

		var (
			inst *rdsv1alpha1.Valkey
		)

		// Generate test parameters for all supported versions against each access mode
		testParameters := []TestParameter{}
		for _, version := range supportedVersions {
			for _, serviceType := range testedServiceTypes {
				testParameters = append(testParameters, TestParameter{
					Version:     version,
					ServiceType: serviceType,
				})
			}
		}

		for _, param := range testParameters {
			Context(fmt.Sprintf("version %s access %s", param.Version, param.ServiceType),
				Label("v"+param.Version, string(param.ServiceType)), func() {
				for _, cases := range failoverTestCases {
					Context(cases.When, func() {
						if cases.BeforeEach != nil {
							BeforeEach(func() {
								inst = cases.BeforeEach(param.Version, param.ServiceType)
							})
						}
						for _, spec := range cases.Specs {
							if spec.Skip {
								continue
							}
							opts := []any{
								func(ctx context.Context) {
									spec.Func(ctx, inst)
								},
							}
							if len(spec.Labels) > 0 {
								opts = append(opts, Label(spec.Labels...))
							}
							if spec.Timeout > 0 {
								opts = append(opts, SpecTimeout(spec.Timeout))
							} else {
								opts = append(opts, SpecTimeout(time.Minute*30))
							}
							It(spec.Name, opts...)
						}

						if cases.AfterEach != nil {
							AfterEach(func() {
								cases.AfterEach(inst)
							})
						}
					})
				}
			})
		}
	})

	Context("create and test replica instance", Label("replica"), func() {
		BeforeEach(func() {
			if skipReplicationTests {
				Skip("skipping the replica tests")
			}
		})

		var (
			inst *rdsv1alpha1.Valkey
		)

		// Generate test parameters for all supported versions against each access mode
		testParameters := []TestParameter{}
		for _, version := range supportedVersions {
			for _, serviceType := range testedServiceTypes {
				testParameters = append(testParameters, TestParameter{
					Version:     version,
					ServiceType: serviceType,
				})
			}
		}

		for _, param := range testParameters {
			Context(fmt.Sprintf("version %s access %s", param.Version, param.ServiceType),
				Label("v"+param.Version, string(param.ServiceType)), func() {
				for _, cases := range replicationTestCases {
					Context(cases.When, func() {
						if cases.BeforeEach != nil {
							BeforeEach(func() {
								inst = cases.BeforeEach(param.Version, param.ServiceType)
							})
						}
						for _, spec := range cases.Specs {
							if spec.Skip {
								continue
							}
							opts := []any{
								func(ctx context.Context) {
									spec.Func(ctx, inst)
								},
							}
							if len(spec.Labels) > 0 {
								opts = append(opts, Label(spec.Labels...))
							}
							if spec.Timeout > 0 {
								opts = append(opts, SpecTimeout(spec.Timeout))
							} else {
								opts = append(opts, SpecTimeout(time.Minute*30))
							}
							It(spec.Name, opts...)
						}

						if cases.AfterEach != nil {
							AfterEach(func() {
								cases.AfterEach(inst)
							})
						}
					})
				}
			})
		}
	})
})
