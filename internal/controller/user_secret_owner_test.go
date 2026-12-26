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

package controller

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"github.com/chideat/valkey-operator/api/core"
	"github.com/chideat/valkey-operator/api/v1alpha1"
	userHandler "github.com/chideat/valkey-operator/internal/controller/user"
)

var userGVK = v1alpha1.GroupVersion.WithKind("User")

func ownerUser(name string, uid types.UID) *v1alpha1.User {
	return &v1alpha1.User{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default", UID: uid}}
}

func userRef(name string, uid types.UID, controller bool) metav1.OwnerReference {
	return metav1.OwnerReference{
		APIVersion:         v1alpha1.GroupVersion.String(),
		Kind:               "User",
		Name:               name,
		UID:                uid,
		Controller:         ptr.To(controller),
		BlockOwnerDeletion: ptr.To(true),
	}
}

var syncRef = metav1.OwnerReference{
	APIVersion: "secret-sync.gke.io/v1",
	Kind:       "SecretSync",
	Name:       "app-password",
	UID:        "sync-uid",
	Controller: ptr.To(true),
}

var _ = Describe("userOwnerReferences", func() {
	u := ownerUser("app", "user-uid")

	It("makes the User the controller of a secret nothing controls", func() {
		refs, changed := userOwnerReferences(nil, u, userGVK)
		Expect(changed).To(BeTrue())
		Expect(refs).To(Equal([]metav1.OwnerReference{userRef("app", "user-uid", true)}))
	})

	It("keeps another controller and adds the User as a plain owner", func() {
		refs, changed := userOwnerReferences([]metav1.OwnerReference{syncRef}, u, userGVK)
		Expect(changed).To(BeTrue())
		Expect(refs).To(Equal([]metav1.OwnerReference{syncRef, userRef("app", "user-uid", false)}))
	})

	It("keeps owners that don't control the secret", func() {
		plain := metav1.OwnerReference{APIVersion: "v1", Kind: "ConfigMap", Name: "c", UID: "c-uid"}
		refs, changed := userOwnerReferences([]metav1.OwnerReference{plain}, u, userGVK)
		Expect(changed).To(BeTrue())
		Expect(refs).To(Equal([]metav1.OwnerReference{plain, userRef("app", "user-uid", true)}))
	})

	It("changes nothing when the User already owns the secret", func() {
		for _, existing := range [][]metav1.OwnerReference{
			{userRef("app", "user-uid", true)},
			{syncRef, userRef("app", "user-uid", false)},
		} {
			refs, changed := userOwnerReferences(existing, u, userGVK)
			Expect(changed).To(BeFalse())
			Expect(refs).To(Equal(existing))
		}
	})

	It("replaces a reference to an older User with the same name", func() {
		refs, changed := userOwnerReferences([]metav1.OwnerReference{userRef("app", "old-uid", true)}, u, userGVK)
		Expect(changed).To(BeTrue())
		Expect(refs).To(Equal([]metav1.OwnerReference{userRef("app", "user-uid", true)}))
	})

	It("drops a reference to another User next to a foreign controller", func() {
		refs, changed := userOwnerReferences([]metav1.OwnerReference{syncRef, userRef("other", "other-uid", false)}, u, userGVK)
		Expect(changed).To(BeTrue())
		Expect(refs).To(Equal([]metav1.OwnerReference{syncRef, userRef("app", "user-uid", false)}))
	})

	It("drops a stale User reference that is already next to the current one", func() {
		refs, changed := userOwnerReferences([]metav1.OwnerReference{userRef("app", "old-uid", false), userRef("app", "user-uid", true)}, u, userGVK)
		Expect(changed).To(BeTrue())
		Expect(refs).To(Equal([]metav1.OwnerReference{userRef("app", "user-uid", true)}))
	})
})

var _ = Describe("User password secrets owned by another controller", func() {
	const (
		ns       = "default"
		vkName   = "vk-owner-test"
		userName = "vk-owner-user"
		secName  = "vk-owner-user-password"
	)
	ctx := context.Background()

	var owner *corev1.ConfigMap

	BeforeEach(func() {
		Expect(k8sClient.Create(ctx, &v1alpha1.Cluster{
			ObjectMeta: metav1.ObjectMeta{Name: vkName, Namespace: ns},
			Spec: v1alpha1.ClusterSpec{
				Image:    "valkey/valkey:8.0",
				Replicas: v1alpha1.ClusterReplicas{Shards: 3, ReplicasOfShard: 1},
				Resources: corev1.ResourceRequirements{
					Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("100m"), corev1.ResourceMemory: resource.MustParse("128Mi")},
					Limits:   corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("100m"), corev1.ResourceMemory: resource.MustParse("128Mi")},
				},
				Access:   core.InstanceAccess{},
				Exporter: &core.Exporter{},
			},
		})).To(Succeed())

		// stands in for the object that synced the secret (a SecretSync on GKE)
		owner = &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "vk-owner-sync", Namespace: ns}}
		Expect(k8sClient.Create(ctx, owner)).To(Succeed())

		Expect(k8sClient.Create(ctx, &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{
				Name:      secName,
				Namespace: ns,
				OwnerReferences: []metav1.OwnerReference{{
					APIVersion: "v1", Kind: "ConfigMap", Name: owner.Name, UID: owner.UID, Controller: ptr.To(true),
				}},
			},
			Data: map[string][]byte{"password": []byte("Secret-Pass-1234")},
		})).To(Succeed())

		Expect(k8sClient.Create(ctx, &v1alpha1.User{
			ObjectMeta: metav1.ObjectMeta{Name: userName, Namespace: ns},
			Spec: v1alpha1.UserSpec{
				AccountType:     v1alpha1.CustomAccount,
				Arch:            core.ValkeyCluster,
				Username:        "app",
				AclRules:        "+@all ~app:* &*",
				InstanceName:    vkName,
				PasswordSecrets: []string{secName},
			},
		})).To(Succeed())
	})

	AfterEach(func() {
		u := &v1alpha1.User{}
		if err := k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: userName}, u); err == nil {
			u.Finalizers = nil
			Expect(k8sClient.Update(ctx, u)).To(Succeed())
			Expect(k8sClient.Delete(ctx, u)).To(Succeed())
		}
		sec := &corev1.Secret{}
		if err := k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: secName}, sec); err == nil {
			sec.Finalizers = nil
			Expect(k8sClient.Update(ctx, sec)).To(Succeed())
			Expect(k8sClient.Delete(ctx, sec)).To(Succeed())
		}
		Expect(ignoreNotFound(k8sClient.Delete(ctx, owner))).To(Succeed())
		Expect(ignoreNotFound(k8sClient.Delete(ctx, &v1alpha1.Cluster{ObjectMeta: metav1.ObjectMeta{Name: vkName, Namespace: ns}}))).To(Succeed())
	})

	It("keeps the other controller and adds the User as a plain owner", func() {
		r := &UserReconciler{
			Client:        k8sClient,
			Scheme:        k8sClient.Scheme(),
			EventRecorder: eventRecorder,
			Handler:       userHandler.NewUserHandler(k8sClientSet, eventRecorder, ctrl.Log.WithName("UserHandler")),
		}
		// the instance isn't running, so the handler fails after the secrets are checked
		_, _ = r.Reconcile(ctx, reconcile.Request{NamespacedName: types.NamespacedName{Namespace: ns, Name: userName}})

		u := &v1alpha1.User{}
		Expect(k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: userName}, u)).To(Succeed())
		sec := &corev1.Secret{}
		Expect(k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: secName}, sec)).To(Succeed())

		Expect(sec.OwnerReferences).To(HaveLen(2))
		Expect(sec.OwnerReferences[0].UID).To(Equal(owner.UID))
		Expect(*sec.OwnerReferences[0].Controller).To(BeTrue())
		Expect(sec.OwnerReferences[1].UID).To(Equal(u.UID))
		Expect(*sec.OwnerReferences[1].Controller).To(BeFalse())
		Expect(metav1.GetControllerOf(sec).UID).To(Equal(owner.UID))
	})

	It("maps the secret to the Users that list it", func() {
		r := &UserReconciler{Client: k8sClient}
		reqs := r.usersForSecret(ctx, &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: secName, Namespace: ns}})
		Expect(reqs).To(ConsistOf(reconcile.Request{NamespacedName: types.NamespacedName{Namespace: ns, Name: userName}}))

		Expect(r.usersForSecret(ctx, &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "unrelated", Namespace: ns}})).To(BeEmpty())
		Expect(r.usersForSecret(ctx, &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: secName, Namespace: "kube-system"}})).To(BeEmpty())
	})
})

func ignoreNotFound(err error) error {
	if errors.IsNotFound(err) {
		return nil
	}
	return err
}
