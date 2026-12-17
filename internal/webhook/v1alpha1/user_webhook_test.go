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

package v1alpha1

import (
	"context"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/chideat/valkey-operator/api/core"
	"github.com/chideat/valkey-operator/api/v1alpha1"
	"github.com/chideat/valkey-operator/internal/builder"
	"github.com/chideat/valkey-operator/internal/config"
	"github.com/chideat/valkey-operator/pkg/types/user"
)

// Mock mockBuildOwnerReferencesWithParents to return a valid owner reference
func mockBuildOwnerReferencesWithParents(object metav1.Object) []metav1.OwnerReference {
	return []metav1.OwnerReference{
		{
			APIVersion: "v1alpha1",
			Kind:       "MockObject",
			Name:       object.GetName(),
			UID:        object.GetUID(),
		},
	}
}

var _ = Describe("User Webhook", func() {
	var (
		ctx       context.Context
		obj       *v1alpha1.User
		validator UserCustomValidator
		defaulter UserCustomDefaulter
		namespace string
	)

	createSecret := func(name string, password string) *corev1.Secret {
		return &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{
				Name:      name,
				Namespace: namespace,
			},
			Data: map[string][]byte{
				"password": []byte(password),
			},
		}
	}

	createFailover := func(name string, isReady bool) *v1alpha1.Failover {
		phase := v1alpha1.FailoverPhaseCreating
		if isReady {
			phase = v1alpha1.FailoverPhaseReady
		}

		return &v1alpha1.Failover{
			ObjectMeta: metav1.ObjectMeta{
				Name:      name,
				Namespace: namespace,
				OwnerReferences: []metav1.OwnerReference{
					{
						APIVersion: "v1alpha1",
						Kind:       "Valkey",
						Name:       "test-user",
						Controller: ptr.To(true),
						UID:        types.UID("test-failover-uid"),
					},
				},
			},
			Spec: v1alpha1.FailoverSpec{
				Image:    "valkey/valkey:8.0",
				Replicas: 2,
				Resources: corev1.ResourceRequirements{
					Requests: corev1.ResourceList{
						corev1.ResourceCPU:    resource.MustParse("100m"),
						corev1.ResourceMemory: resource.MustParse("128Mi"),
					},
					Limits: corev1.ResourceList{
						corev1.ResourceCPU:    resource.MustParse("100m"),
						corev1.ResourceMemory: resource.MustParse("128Mi"),
					},
				},
				Sentinel: &v1alpha1.SentinelSettings{
					SentinelSpec: v1alpha1.SentinelSpec{
						Image:    "valkey/valkey:8.0",
						Replicas: 3,
						Resources: corev1.ResourceRequirements{
							Requests: corev1.ResourceList{
								corev1.ResourceCPU:    resource.MustParse("100m"),
								corev1.ResourceMemory: resource.MustParse("128Mi"),
							},
						},
					},
				},
			},
			Status: v1alpha1.FailoverStatus{
				Phase: phase,
			},
		}
	}

	createCluster := func(name string, isReady bool) *v1alpha1.Cluster {
		phase := v1alpha1.ClusterPhaseCreating
		if isReady {
			phase = v1alpha1.ClusterPhaseReady
		}

		return &v1alpha1.Cluster{
			ObjectMeta: metav1.ObjectMeta{
				Name:      name,
				Namespace: namespace,
				OwnerReferences: []metav1.OwnerReference{
					{
						APIVersion: "v1alpha1",
						Kind:       "Valkey",
						Name:       "test-user",
						Controller: ptr.To(true),
						UID:        types.UID("test-failover-uid"),
					},
				},
			},
			Spec: v1alpha1.ClusterSpec{
				Image: "valkey/valkey:8.0",
				Replicas: v1alpha1.ClusterReplicas{
					Shards:          3,
					ReplicasOfShard: 2,
				},
				Resources: corev1.ResourceRequirements{
					Requests: corev1.ResourceList{
						corev1.ResourceCPU:    resource.MustParse("100m"),
						corev1.ResourceMemory: resource.MustParse("128Mi"),
					},
					Limits: corev1.ResourceList{
						corev1.ResourceCPU:    resource.MustParse("100m"),
						corev1.ResourceMemory: resource.MustParse("128Mi"),
					},
				},
			},
			Status: v1alpha1.ClusterStatus{
				Phase: phase,
			},
		}
	}

	BeforeEach(func() {
		ctx = context.Background()
		namespace = "default"

		obj = &v1alpha1.User{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "test-user",
				Namespace: namespace,
			},
			Spec: v1alpha1.UserSpec{
				InstanceName:    "test-failover",
				Arch:            core.ValkeyFailover,
				Username:        "test-user",
				AccountType:     v1alpha1.CustomAccount,
				PasswordSecrets: []string{"test-password-secret"},
				AclRules:        "allkeys +@all -acl +get +set +zadd +zrange",
			},
		}

		validator = UserCustomValidator{
			mgrClient: k8sClient,
			apiReader: k8sClient,
		}
		defaulter = UserCustomDefaulter{
			mgrClient: k8sClient,
		}

		// Create a test password secret
		{
			secret := createSecret("test-password-secret", "Password12345@")
			Expect(k8sClient.Create(ctx, secret)).To(Succeed())
		}

		{
			secret := createSecret("test-password-secret-notsec", "Password")
			Expect(k8sClient.Create(ctx, secret)).To(Succeed())
		}

		{
			// Create a ready failover instance
			failover := createFailover("test-failover", true)
			Expect(k8sClient.Create(ctx, failover.DeepCopy())).To(Succeed())
			var tmpObj v1alpha1.Failover
			Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(failover), &tmpObj)).To(Succeed())
			tmpObj.Status = failover.Status
			Expect(k8sClient.Status().Update(ctx, &tmpObj)).To(Succeed())
		}

		{
			// Create a not ready failover instance
			failoverNotReady := createFailover("test-failover-notready", false)
			Expect(k8sClient.Create(ctx, failoverNotReady.DeepCopy())).To(Succeed())
			var tmpObj v1alpha1.Failover
			Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(failoverNotReady), &tmpObj)).To(Succeed())
			tmpObj.Status = failoverNotReady.Status
			Expect(k8sClient.Status().Update(ctx, &tmpObj)).To(Succeed())
		}

		{
			// Create a ready cluster instance
			cluster := createCluster("test-cluster", true)
			Expect(k8sClient.Create(ctx, cluster.DeepCopy())).To(Succeed())
			var tmpObj v1alpha1.Cluster
			Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(cluster), &tmpObj)).To(Succeed())
			tmpObj.Status = cluster.Status
			Expect(k8sClient.Status().Update(ctx, &tmpObj)).To(Succeed())
		}

		{
			// Create a not ready cluster instance
			clusterNotReady := createCluster("test-cluster-notready", false)
			Expect(k8sClient.Create(ctx, clusterNotReady.DeepCopy())).To(Succeed())
			var tmpObj v1alpha1.Cluster
			Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(clusterNotReady), &tmpObj)).To(Succeed())
			tmpObj.Status = clusterNotReady.Status
			Expect(k8sClient.Status().Update(ctx, &tmpObj)).To(Succeed())
		}
	})

	AfterEach(func() {
		Expect(k8sClient.Delete(ctx, &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "test-password-secret",
				Namespace: namespace,
			},
		})).To(Succeed())

		Expect(k8sClient.Delete(ctx, &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "test-password-secret-notsec",
				Namespace: namespace,
			},
		})).To(Succeed())

		Expect(k8sClient.Delete(ctx, &v1alpha1.Failover{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "test-failover",
				Namespace: namespace,
			},
		})).To(Succeed())
		Expect(k8sClient.Delete(ctx, &v1alpha1.Failover{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "test-failover-notready",
				Namespace: namespace,
			},
		})).To(Succeed())

		Expect(k8sClient.Delete(ctx, &v1alpha1.Cluster{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "test-cluster",
				Namespace: namespace,
			},
		})).To(Succeed())
		Expect(k8sClient.Delete(ctx, &v1alpha1.Cluster{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "test-cluster-notready",
				Namespace: namespace,
			},
		})).To(Succeed())

		k8sClient.Delete(ctx, obj)
	})

	Context("When applying defaults to User", func() {
		It("Should set default labels", func() {
			err := defaulter.Default(ctx, obj)
			Expect(err).NotTo(HaveOccurred())

			Expect(obj.Labels).To(HaveKeyWithValue(builder.ManagedByLabelKey, config.AppName))
			Expect(obj.Labels).To(HaveKeyWithValue(builder.InstanceNameLabelKey, obj.Spec.InstanceName))
		})

		It("Should modify ACL rules for non-system accounts", func() {
			obj.Spec.AclRules = "allkeys +@all +acl +get +set +zadd +zrange"

			err := defaulter.Default(ctx, obj)
			Expect(err).NotTo(HaveOccurred())

			// Non-system accounts should have 'acl' command disabled
			Expect(obj.Spec.AclRules).To(ContainSubstring("acl"))
			Expect(obj.Spec.AclRules).To(ContainSubstring("-acl"))
		})

		It("Should set owner references for Failover architecture", func() {
			{
				obj.Spec.Arch = core.ValkeyFailover
				obj.Spec.InstanceName = "test-failover"

				err := defaulter.Default(ctx, obj)
				Expect(err).NotTo(HaveOccurred())
				Expect(obj.OwnerReferences).NotTo(BeEmpty())
			}

			{
				obj.OwnerReferences = nil
				obj.Spec.Arch = core.ValkeyFailover
				obj.Spec.InstanceName = "test-failover-notexists"

				err := defaulter.Default(ctx, obj)
				Expect(err).NotTo(HaveOccurred())
				Expect(obj.OwnerReferences).To(BeEmpty())
			}
		})

		It("Should set owner references for Cluster architecture", func() {
			{
				obj.Spec.Arch = core.ValkeyCluster
				obj.Spec.InstanceName = "test-cluster"

				err := defaulter.Default(ctx, obj)
				Expect(err).NotTo(HaveOccurred())
				Expect(obj.OwnerReferences).NotTo(BeEmpty())
			}

			{
				obj.OwnerReferences = nil
				obj.Spec.Arch = core.ValkeyCluster
				obj.Spec.InstanceName = "test-cluster-notexists"

				err := defaulter.Default(ctx, obj)
				Expect(err).NotTo(HaveOccurred())
				Expect(obj.OwnerReferences).To(BeEmpty())
			}
		})

		It("Should preserve ACL commands for system accounts", func() {
			obj.Spec.AccountType = v1alpha1.SystemAccount
			obj.Spec.Username = user.DefaultOperatorUserName
			obj.Spec.AclRules = "allkeys +@all +acl"

			err := defaulter.Default(ctx, obj)
			Expect(err).NotTo(HaveOccurred())

			Expect(obj.Spec.AclRules).To(ContainSubstring("+acl"))
			Expect(obj.Spec.AclRules).NotTo(ContainSubstring("-acl"))
		})

		It("Should set nil obj", func() {
			err := defaulter.Default(ctx, nil)
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring("expected User object but got"))
		})
	})

	Context("When validating User creation", func() {
		It("Should validate system account has correct username", func() {
			obj.Spec.AccountType = v1alpha1.SystemAccount
			obj.Spec.Username = "not-operator"

			_, err := validator.ValidateCreate(ctx, obj)
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring("system account username must be operator"))
		})

		It("Should validate system account has ACL commands disabled", func() {
			obj.Spec.AccountType = v1alpha1.SystemAccount
			obj.Spec.Username = user.DefaultOperatorUserName
			obj.Spec.AclRules = "allkeys +@all -acl"

			_, err := validator.ValidateCreate(ctx, obj)
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring("system account must enable acl command"))
		})

		It("Should validate system account has ACL commands enabled", func() {
			obj.Spec.AccountType = v1alpha1.SystemAccount
			obj.Spec.Username = user.DefaultOperatorUserName
			obj.Spec.AclRules = "allkeys +@all +acl"

			_, err := validator.ValidateCreate(ctx, obj)
			Expect(err).NotTo(HaveOccurred())
		})

		It("Should validate password secret exists", func() {
			obj.Spec.PasswordSecrets = []string{}

			_, err := validator.ValidateCreate(ctx, obj)
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring("password secret can not be empty"))
		})

		It("Should validate password secret is valid", func() {
			obj.Spec.PasswordSecrets = []string{"non-existent-secret"}

			_, err := validator.ValidateCreate(ctx, obj)
			Expect(err).To(HaveOccurred())
		})

		It("Should validate password secret name is empty", func() {
			obj.Spec.PasswordSecrets = []string{""}

			_, err := validator.ValidateCreate(ctx, obj)
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring("password secret can not be empty"))
		})

		It("Should validate password secret not secure", func() {
			obj.Spec.PasswordSecrets = []string{"test-password-secret-notsec"}

			_, err := validator.ValidateCreate(ctx, obj)
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring("password should consists of letters, number and special characters"))
		})

		Context("with a password-sha256 secret", func() {
			// any well-formed digest: the webhook only checks the format
			const hash = "5f1e7b5b2f9d3c4ac1e1e4a1f5f84d1f2b2a8d2d8b1c0f7a9e3c6b5d4a3f2e1d"

			createHashedSecret := func(name string, data map[string]string) {
				secret := &corev1.Secret{
					ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace},
					Data:       map[string][]byte{},
				}
				for k, v := range data {
					secret.Data[k] = []byte(v)
				}
				Expect(k8sClient.Create(ctx, secret)).To(Succeed())
				DeferCleanup(func() {
					Expect(k8sClient.Delete(ctx, secret)).To(Succeed())
				})
			}

			It("Should accept a custom account without checking the plaintext", func() {
				createHashedSecret("test-password-secret-sha256", map[string]string{user.PasswordSHA256SecretKey: hash})
				obj.Spec.PasswordSecrets = []string{"test-password-secret-sha256"}

				_, err := validator.ValidateCreate(ctx, obj)
				Expect(err).NotTo(HaveOccurred())
			})

			It("Should reject a malformed hash", func() {
				createHashedSecret("test-password-secret-sha256-bad", map[string]string{user.PasswordSHA256SecretKey: "abc"})
				obj.Spec.PasswordSecrets = []string{"test-password-secret-sha256-bad"}

				_, err := validator.ValidateCreate(ctx, obj)
				Expect(err).To(HaveOccurred())
				Expect(err.Error()).To(ContainSubstring("64 hex characters"))
			})

			It("Should reject a secret with both password and password-sha256", func() {
				createHashedSecret("test-password-secret-sha256-both", map[string]string{
					user.PasswordSHA256SecretKey: hash,
					user.PasswordSecretKey:       "Password12345@",
				})
				obj.Spec.PasswordSecrets = []string{"test-password-secret-sha256-both"}

				_, err := validator.ValidateCreate(ctx, obj)
				Expect(err).To(HaveOccurred())
				Expect(err.Error()).To(ContainSubstring("must set only one of"))
			})

			It("Should reject it for a system account", func() {
				createHashedSecret("test-password-secret-sha256-sys", map[string]string{user.PasswordSHA256SecretKey: hash})
				obj.Spec.AccountType = v1alpha1.SystemAccount
				obj.Spec.Username = user.DefaultOperatorUserName
				obj.Spec.AclRules = "allkeys +@all +acl"
				obj.Spec.PasswordSecrets = []string{"test-password-secret-sha256-sys"}

				_, err := validator.ValidateCreate(ctx, obj)
				Expect(err).To(HaveOccurred())
				Expect(err.Error()).To(ContainSubstring("system account secret test-password-secret-sha256-sys can not use password-sha256"))
			})

			It("Should reject a hash with an empty password key", func() {
				// exactly one key: an empty password key still counts as present
				createHashedSecret("test-password-secret-sha256-empty-plain", map[string]string{
					user.PasswordSHA256SecretKey: hash,
					user.PasswordSecretKey:       "",
				})
				obj.Spec.PasswordSecrets = []string{"test-password-secret-sha256-empty-plain"}

				_, err := validator.ValidateCreate(ctx, obj)
				Expect(err).To(HaveOccurred())
				Expect(err.Error()).To(ContainSubstring("must set only one of"))
			})

			It("Should reject the operator username for a custom account", func() {
				createHashedSecret("test-password-secret-sha256-fake-op", map[string]string{user.PasswordSHA256SecretKey: hash})
				obj.Spec.AccountType = v1alpha1.CustomAccount
				obj.Spec.Username = user.DefaultOperatorUserName
				obj.Spec.PasswordSecrets = []string{"test-password-secret-sha256-fake-op"}

				_, err := validator.ValidateCreate(ctx, obj)
				Expect(err).To(HaveOccurred())
				Expect(err.Error()).To(ContainSubstring("reserved for the system account"))
			})

			It("Should still accept a system account whose secret does not exist yet", func() {
				obj.Spec.AccountType = v1alpha1.SystemAccount
				obj.Spec.Username = user.DefaultOperatorUserName
				obj.Spec.AclRules = "allkeys +@all +acl"
				obj.Spec.PasswordSecrets = []string{"test-password-secret-not-created"}

				_, err := validator.ValidateCreate(ctx, obj)
				Expect(err).NotTo(HaveOccurred())
			})

			It("Should reject a system account with no password secrets or an empty secret name", func() {
				obj.Spec.AccountType = v1alpha1.SystemAccount
				obj.Spec.Username = user.DefaultOperatorUserName
				obj.Spec.AclRules = "allkeys +@all +acl"

				obj.Spec.PasswordSecrets = []string{}
				_, err := validator.ValidateCreate(ctx, obj)
				Expect(err).To(HaveOccurred())
				Expect(err.Error()).To(ContainSubstring("password secret can not be empty"))

				obj.Spec.PasswordSecrets = []string{""}
				_, err = validator.ValidateCreate(ctx, obj)
				Expect(err).To(HaveOccurred())
				Expect(err.Error()).To(ContainSubstring("password secret can not be empty"))
			})

			It("Should reject a system account whose existing secret has an empty or missing password", func() {
				createHashedSecret("test-password-secret-sys-empty", map[string]string{user.PasswordSecretKey: ""})
				createHashedSecret("test-password-secret-sys-nokey", map[string]string{"username": "operator"})

				obj.Spec.AccountType = v1alpha1.SystemAccount
				obj.Spec.Username = user.DefaultOperatorUserName
				obj.Spec.AclRules = "allkeys +@all +acl"

				obj.Spec.PasswordSecrets = []string{"test-password-secret-sys-empty"}
				_, err := validator.ValidateCreate(ctx, obj)
				Expect(err).To(HaveOccurred())
				Expect(err.Error()).To(ContainSubstring("has an empty password"))

				obj.Spec.PasswordSecrets = []string{"test-password-secret-sys-nokey"}
				_, err = validator.ValidateCreate(ctx, obj)
				Expect(err).To(HaveOccurred())
				Expect(err.Error()).To(ContainSubstring("missing password or password-sha256"))
			})
		})

		It("Should validate acl rule is invalid", func() {
			{
				obj.Spec.AclRules = "afefwef @fwefae"

				_, err := validator.ValidateCreate(ctx, obj)
				Expect(err).To(HaveOccurred())
				Expect(err.Error()).To(ContainSubstring("unsupported "))
			}

			{
				obj.Spec.AclRules = "+afefwef +@fwefae"

				_, err := validator.ValidateCreate(ctx, obj)
				Expect(err).To(HaveOccurred())
				Expect(err.Error()).To(ContainSubstring("unsupported category"))
			}

			{
				obj.Spec.AclRules = "-@all"

				_, err := validator.ValidateCreate(ctx, obj)
				Expect(err).To(HaveOccurred())
				Expect(err.Error()).To(ContainSubstring("at least one category or command should be enabled"))
			}

			{
				obj.Spec.AclRules = "+@all -acl"

				_, err := validator.ValidateCreate(ctx, obj)
				Expect(err).To(HaveOccurred())
				Expect(err.Error()).To(ContainSubstring("at least one key pattern or channel pattern should be enabled"))
			}
		})

		It("Should validate instance is ready for Replica architecture", func() {
			obj.Spec.AccountType = v1alpha1.CustomAccount
			obj.Spec.Arch = core.ValkeyReplica
			obj.Spec.InstanceName = "test-failover"

			_, err := validator.ValidateCreate(ctx, obj)
			Expect(err).NotTo(HaveOccurred())
		})

		It("Should validate instance is not ready for Replica architecture", func() {
			obj.Spec.AccountType = v1alpha1.CustomAccount
			obj.Spec.Arch = core.ValkeyReplica
			obj.Spec.InstanceName = "test-failover-notready"

			_, err := validator.ValidateCreate(ctx, obj)
			Expect(err).To(Not(HaveOccurred()))
		})

		It("Should validate instance is ready for Failover architecture", func() {
			obj.Spec.Arch = core.ValkeyFailover
			obj.Spec.InstanceName = "test-failover"

			_, err := validator.ValidateCreate(ctx, obj)
			Expect(err).NotTo(HaveOccurred())
		})

		It("Should validate instance is not ready for Failover architecture", func() {
			obj.Spec.Arch = core.ValkeyFailover
			obj.Spec.InstanceName = "test-failover-notready"

			_, err := validator.ValidateCreate(ctx, obj)
			Expect(err).To(Not(HaveOccurred()))
		})

		It("Should validate instance is not exists for Failover architecture", func() {
			obj.Spec.Arch = core.ValkeyFailover
			obj.Spec.InstanceName = "test-failover-notexists"

			_, err := validator.ValidateCreate(ctx, obj)
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring("not found"))
		})

		It("Should validate instance is ready for Cluster architecture", func() {
			obj.Spec.Arch = core.ValkeyCluster
			obj.Spec.InstanceName = "test-cluster"

			_, err := validator.ValidateCreate(ctx, obj)
			Expect(err).NotTo(HaveOccurred())
		})

		It("Should validate instance is not ready for Cluster architecture", func() {
			obj.Spec.Arch = core.ValkeyCluster
			obj.Spec.InstanceName = "test-cluster-notready"

			_, err := validator.ValidateCreate(ctx, obj)
			Expect(err).To(Not(HaveOccurred()))
		})

		It("Should validate instance is not exists for Cluster architecture", func() {
			obj.Spec.Arch = core.ValkeyCluster
			obj.Spec.InstanceName = "test-cluster-notexists"

			_, err := validator.ValidateCreate(ctx, obj)
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring("not found"))
		})
	})

	Context("When the ACL rules limit the databases", func() {
		const dbRules = "+@all -@dangerous +flushdb ~app:* &* db=2,3"

		createInstanceWithImage := func(obj client.Object) {
			Expect(k8sClient.Create(ctx, obj)).To(Succeed())
			DeferCleanup(func() {
				Expect(client.IgnoreNotFound(k8sClient.Delete(ctx, obj))).To(Succeed())
			})
		}

		It("Should keep the database rules when applying defaults", func() {
			obj.Spec.AclRules = "db=3,2 +@all -@dangerous +flushdb ~app:* &*"

			Expect(defaulter.Default(ctx, obj)).To(Succeed())
			Expect(obj.Spec.AclRules).To(Equal(dbRules))
		})

		It("Should keep resetdbs when applying defaults", func() {
			obj.Spec.AclRules = "+@read ~* resetdbs"

			Expect(defaulter.Default(ctx, obj)).To(Succeed())
			Expect(obj.Spec.AclRules).To(Equal("+@read ~* resetdbs"))
		})

		It("Should reject a malformed database rule", func() {
			for _, rules := range []string{"+@all ~* db=", "+@all ~* db=a", "+@all ~* db=1,,2", "+@all ~* db=-1"} {
				obj.Spec.AclRules = rules
				_, err := validator.ValidateCreate(ctx, obj)
				Expect(err).To(HaveOccurred(), rules)
				Expect(err.Error()).To(ContainSubstring("invalid rule db="), rules)
			}
		})

		It("Should reject database rules for a Failover older than 9.1", func() {
			obj.Spec.AclRules = dbRules

			_, err := validator.ValidateCreate(ctx, obj)
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring("need Valkey 9.1 or later, the instance runs 8.0"))

			obj.Spec.AclRules = "+@all ~* resetdbs"
			_, err = validator.ValidateUpdate(ctx, obj.DeepCopy(), obj)
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring("need Valkey 9.1 or later"))
		})

		It("Should reject database rules for a Cluster older than 9.1", func() {
			obj.Spec.Arch = core.ValkeyCluster
			obj.Spec.InstanceName = "test-cluster"
			obj.Spec.AclRules = dbRules

			_, err := validator.ValidateCreate(ctx, obj)
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring("need Valkey 9.1 or later, the instance runs 8.0"))
		})

		It("Should accept database rules for a Failover on 9.1", func() {
			failover := createFailover("test-failover-91", true)
			failover.Spec.Image = "valkey/valkey:9.1.4"
			createInstanceWithImage(failover)

			obj.Spec.InstanceName = "test-failover-91"
			obj.Spec.AclRules = dbRules

			warns, err := validator.ValidateCreate(ctx, obj)
			Expect(err).NotTo(HaveOccurred())
			Expect(warns).To(BeEmpty())
		})

		It("Should accept database rules for a Cluster on 9.1", func() {
			cluster := createCluster("test-cluster-91", true)
			cluster.Spec.Image = "valkey/valkey:9.1-alpine"
			createInstanceWithImage(cluster)

			obj.Spec.Arch = core.ValkeyCluster
			obj.Spec.InstanceName = "test-cluster-91"
			obj.Spec.AclRules = dbRules

			warns, err := validator.ValidateCreate(ctx, obj)
			Expect(err).NotTo(HaveOccurred())
			Expect(warns).To(BeEmpty())
		})

		It("Should accept database rules for a Failover tagged latest", func() {
			failover := createFailover("test-failover-latest", true)
			failover.Spec.Image = "valkey/valkey:latest"
			createInstanceWithImage(failover)

			obj.Spec.InstanceName = "test-failover-latest"
			obj.Spec.AclRules = dbRules

			warns, err := validator.ValidateCreate(ctx, obj)
			Expect(err).NotTo(HaveOccurred())
			Expect(warns).To(BeEmpty())
		})

		It("Should warn when the version cannot be told from the image", func() {
			failover := createFailover("test-failover-digest", true)
			failover.Spec.Image = "valkey/valkey@sha256:0000000000000000000000000000000000000000000000000000000000000000"
			createInstanceWithImage(failover)

			obj.Spec.InstanceName = "test-failover-digest"
			obj.Spec.AclRules = dbRules

			warns, err := validator.ValidateCreate(ctx, obj)
			Expect(err).NotTo(HaveOccurred())
			Expect(warns).To(HaveLen(1))
			Expect(warns[0]).To(ContainSubstring("these ACL rules need Valkey 9.1 or later"))
		})

		It("Should not check the version without database rules", func() {
			obj.Spec.AclRules = "+@all -acl ~* &* alldbs"

			warns, err := validator.ValidateCreate(ctx, obj)
			Expect(err).NotTo(HaveOccurred())
			Expect(warns).To(BeEmpty())
		})

		It("Should reject database rules for the system account", func() {
			failover := createFailover("test-failover-91-system", true)
			failover.Spec.Image = "valkey/valkey:9.1"
			createInstanceWithImage(failover)

			obj.Spec.AccountType = v1alpha1.SystemAccount
			obj.Spec.Username = user.DefaultOperatorUserName
			obj.Spec.InstanceName = "test-failover-91-system"
			for _, rules := range []string{"+@all ~* &* db=0", "+@all ~* &* resetdbs"} {
				obj.Spec.AclRules = rules
				_, err := validator.ValidateCreate(ctx, obj)
				Expect(err).To(HaveOccurred(), rules)
				Expect(err.Error()).To(ContainSubstring("system account must access every database"), rules)
			}

			obj.Spec.AclRules = "+@all ~* &* alldbs"
			_, err := validator.ValidateCreate(ctx, obj)
			Expect(err).NotTo(HaveOccurred())
		})
	})

	// Valkey 9.2 adds the category of the Path Hash commands; an older Valkey refuses an
	// unknown category in ACL SETUSER and in an ACL file.
	Context("When the ACL rules use the pathhash category", func() {
		createInstanceWithImage := func(obj client.Object) {
			Expect(k8sClient.Create(ctx, obj)).To(Succeed())
			DeferCleanup(func() {
				Expect(client.IgnoreNotFound(k8sClient.Delete(ctx, obj))).To(Succeed())
			})
		}

		It("Should reject the pathhash category for a Failover older than 9.2", func() {
			failover := createFailover("test-failover-91-pathhash", true)
			failover.Spec.Image = "valkey/valkey:9.1"
			createInstanceWithImage(failover)

			obj.Spec.InstanceName = "test-failover-91-pathhash"
			for _, rules := range []string{"+@all -@dangerous -@pathhash ~* &*", "+@read +@pathhash ~*"} {
				obj.Spec.AclRules = rules
				_, err := validator.ValidateCreate(ctx, obj)
				Expect(err).To(HaveOccurred(), rules)
				Expect(err.Error()).To(ContainSubstring("need Valkey 9.2 or later, the instance runs 9.1"), rules)
			}
		})

		It("Should accept the pathhash category for a Cluster on 9.2", func() {
			cluster := createCluster("test-cluster-92", true)
			cluster.Spec.Image = "valkey/valkey:9.2"
			createInstanceWithImage(cluster)

			obj.Spec.Arch = core.ValkeyCluster
			obj.Spec.InstanceName = "test-cluster-92"
			obj.Spec.AclRules = "+@all -@dangerous -@pathhash ~* &*"

			warns, err := validator.ValidateCreate(ctx, obj)
			Expect(err).NotTo(HaveOccurred())
			Expect(warns).To(BeEmpty())
		})

		It("Should warn with the version the rules need when the image tells none", func() {
			failover := createFailover("test-failover-digest-pathhash", true)
			failover.Spec.Image = "valkey/valkey@sha256:0000000000000000000000000000000000000000000000000000000000000000"
			createInstanceWithImage(failover)

			obj.Spec.InstanceName = "test-failover-digest-pathhash"
			obj.Spec.AclRules = "+@all -@dangerous -@pathhash ~* &* db=1"

			warns, err := validator.ValidateCreate(ctx, obj)
			Expect(err).NotTo(HaveOccurred())
			Expect(warns).To(HaveLen(1))
			Expect(warns[0]).To(ContainSubstring("these ACL rules need Valkey 9.2 or later"))
		})
	})

	Context("When validating User updates", func() {
		It("Should validate updates with the same rules as creation", func() {
			obj.Spec.Arch = core.ValkeyCluster
			obj.Spec.InstanceName = "test-cluster"

			_, err := validator.ValidateUpdate(ctx, obj.DeepCopy(), obj)
			Expect(err).NotTo(HaveOccurred())
		})

		It("Should validate updates with nil obj", func() {
			_, err := validator.ValidateUpdate(ctx, nil, nil)
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring("expected User object but got"))
		})
	})

	Context("When validating User deletion", func() {
		It("Should prevent deletion of operator users when failover instance exists", func() {
			{
				obj.Spec.Username = user.DefaultOperatorUserName
				obj.Spec.InstanceName = "test-failover"

				_, err := validator.ValidateDelete(ctx, obj)
				Expect(err).To(HaveOccurred())
				Expect(err.Error()).To(ContainSubstring("user test-user can not be deleted"))
			}

			{
				obj.Spec.Username = user.DefaultOperatorUserName
				obj.Spec.InstanceName = "test-failover-notexists"

				_, err := validator.ValidateDelete(ctx, obj)
				Expect(err).NotTo(HaveOccurred())
			}
		})

		It("Should prevent deletion of non-default users when failover instance exists", func() {
			{
				obj.Spec.Username = "test"
				obj.Spec.InstanceName = "test-failover"

				_, err := validator.ValidateDelete(ctx, obj)
				Expect(err).NotTo(HaveOccurred())
			}

			{
				obj.Spec.Username = "test"
				obj.Spec.InstanceName = "test-failover-notexists"

				_, err := validator.ValidateDelete(ctx, obj)
				Expect(err).NotTo(HaveOccurred())
			}
		})

		It("Should prevent deletion of operator users when cluster instance exists", func() {
			{
				obj.Spec.Username = user.DefaultOperatorUserName
				obj.Spec.InstanceName = "test-cluster"
				obj.Spec.Arch = core.ValkeyCluster

				_, err := validator.ValidateDelete(ctx, obj)
				Expect(err).To(HaveOccurred())
				Expect(err.Error()).To(ContainSubstring("user test-user can not be deleted"))
			}

			{
				obj.Spec.Username = user.DefaultOperatorUserName
				obj.Spec.InstanceName = "test-cluster-notexists"
				obj.Spec.Arch = core.ValkeyCluster

				_, err := validator.ValidateDelete(ctx, obj)
				Expect(err).NotTo(HaveOccurred())
			}
		})

		It("Should prevent deletion of non-default users when cluster instance exists", func() {
			{
				obj.Spec.Username = "test"
				obj.Spec.InstanceName = "test-cluster"
				obj.Spec.Arch = core.ValkeyCluster

				_, err := validator.ValidateDelete(ctx, obj)
				Expect(err).NotTo(HaveOccurred())
			}

			{
				obj.Spec.Username = "test"
				obj.Spec.InstanceName = "test-cluster-notexists"
				obj.Spec.Arch = core.ValkeyCluster

				_, err := validator.ValidateDelete(ctx, obj)
				Expect(err).NotTo(HaveOccurred())
			}
		})

		It("Should prevent deletion of nil", func() {
			_, err := validator.ValidateDelete(ctx, nil)
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring("expected User object but got"))
		})
	})
})
