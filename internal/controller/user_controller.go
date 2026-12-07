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
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/chideat/valkey-operator/api/core"
	"github.com/chideat/valkey-operator/api/v1alpha1"
	"github.com/chideat/valkey-operator/internal/builder"
	"github.com/chideat/valkey-operator/internal/config"
	"github.com/chideat/valkey-operator/internal/controller/user"
	tuser "github.com/chideat/valkey-operator/pkg/types/user"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/record"
	"k8s.io/client-go/util/retry"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/apiutil"
	"sigs.k8s.io/controller-runtime/pkg/controller"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

const (
	UserFinalizer = "buf.red/user-finalizer"
)

// UserReconciler reconciles a User object
type UserReconciler struct {
	client.Client
	Scheme *runtime.Scheme

	EventRecorder record.EventRecorder
	Handler       *user.UserHandler
}

// +kubebuilder:rbac:groups=valkey.buf.red,resources=users,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=valkey.buf.red,resources=users/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=valkey.buf.red,resources=users/finalizers,verbs=update

// Reconcile is part of the main kubernetes reconciliation loop which aims to
// move the current state of the cluster closer to the desired state.
func (r *UserReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	logger := log.FromContext(ctx).WithName("User").WithValues("target", req.String())

	instance := v1alpha1.User{}
	if err := r.Client.Get(ctx, req.NamespacedName, &instance); err != nil {
		logger.Error(err, "get valkey user failed")
		return reconcile.Result{}, client.IgnoreNotFound(err)
	} else if instance.GetDeletionTimestamp() != nil {
		if slices.Contains([]string{tuser.DefaultOperatorUserName}, instance.Spec.Username) {
			switch instance.Spec.Arch {
			case core.ValkeyReplica, core.ValkeyFailover:
				rf := &v1alpha1.Failover{}
				if err := r.Get(ctx, types.NamespacedName{Namespace: instance.Namespace, Name: instance.Spec.InstanceName}, rf); err != nil {
					if !errors.IsNotFound(err) {
						logger.Error(err, "get instance failed", "name", instance.Name)
						return ctrl.Result{}, err
					}
				} else {
					if rf.GetDeletionTimestamp() != nil {
						logger.Info("failover is deleting, skip remove finalizer", "name", instance.Spec.InstanceName)
						return ctrl.Result{RequeueAfter: time.Second * 10}, nil
					}
					// this should not happen, but we still return a requeue result
					return ctrl.Result{RequeueAfter: time.Minute}, nil
				}
			case core.ValkeyCluster:
				cluster := &v1alpha1.Cluster{}
				if err := r.Get(ctx, types.NamespacedName{Namespace: instance.Namespace, Name: instance.Spec.InstanceName}, cluster); err != nil {
					if !errors.IsNotFound(err) {
						logger.Error(err, "get instance failed", "name", instance.Name)
						return ctrl.Result{}, err
					}
				} else {
					if cluster.GetDeletionTimestamp() != nil {
						logger.Info("instance is deleting, skip remove finalizer", "name", instance.Spec.InstanceName)
						return ctrl.Result{RequeueAfter: time.Second * 10}, nil
					}
					// this should not happen, but we still return a requeue result
					return ctrl.Result{RequeueAfter: time.Minute}, nil
				}
			}
		}

		if err := r.Handler.Delete(ctx, instance, logger); err != nil {
			if instance.Status.Message != err.Error() {
				instance.Status.SetPhase(v1alpha1.UserFail)
				instance.Status.Message = fmt.Sprintf("clean user failed with error %s", err.Error())
				if err := r.Client.Status().Update(ctx, &instance); err != nil {
					logger.Error(err, "update user status failed", "instance", req.NamespacedName)
					return ctrl.Result{}, err
				}
			}
			return ctrl.Result{RequeueAfter: time.Second * 10}, err
		}

		for _, name := range instance.Spec.PasswordSecrets {
			if name == "" {
				continue
			}
			secret := &corev1.Secret{}
			if err := r.Get(ctx, types.NamespacedName{Namespace: instance.Namespace, Name: name}, secret); err != nil {
				if errors.IsNotFound(err) {
					logger.Info("secret not found, skip remove finalizer", "name", name)
					continue
				}
				logger.Error(err, "get secret failed", "secret name", name)
				return ctrl.Result{}, err
			}

			if slices.Contains(secret.GetFinalizers(), UserFinalizer) {
				controllerutil.RemoveFinalizer(secret, UserFinalizer)
				if err := r.Update(ctx, secret); err != nil {
					logger.Error(err, "remove finalizer from secret failed", "secret name", name)
					return ctrl.Result{}, err
				}
			}
		}

		logger.Info("RemoveFinalizer", "instance", req.NamespacedName)
		controllerutil.RemoveFinalizer(&instance, UserFinalizer)
		if err := r.Update(ctx, &instance); err != nil {
			logger.Error(err, "remove finalizer failed", "instance", req.NamespacedName)
			return ctrl.Result{RequeueAfter: time.Second * 10}, nil
		}
		return ctrl.Result{}, nil
	}

	vkName := instance.Spec.InstanceName
	switch instance.Spec.Arch {
	case core.ValkeySentinel, core.ValkeyReplica:
		rf := &v1alpha1.Failover{}
		if err := r.Get(ctx, types.NamespacedName{Namespace: instance.Namespace, Name: vkName}, rf); err != nil {
			if errors.IsNotFound(err) {
				logger.Error(err, "instance not found", "name", vkName)
				return ctrl.Result{Requeue: true}, r.Delete(ctx, &instance)
			}
			logger.Error(err, "get failover failed", "name", instance.Name)
			return ctrl.Result{}, err
		}
	case core.ValkeyCluster:
		cluster := &v1alpha1.Cluster{}
		if err := r.Get(ctx, types.NamespacedName{Namespace: instance.Namespace, Name: vkName}, cluster); err != nil {
			if errors.IsNotFound(err) {
				logger.Error(err, "instance not found", "name", vkName)
				return ctrl.Result{Requeue: true}, r.Delete(ctx, &instance)
			}
			logger.Error(err, "get cluster instance failed", "name", instance.Name)
			return ctrl.Result{}, err
		}
	}

	// the operator username is reserved for the system account; admission rejects it
	// too, but a User created while the webhook was off must not reach the handler
	if err := user.ValidateReservedUsername(&instance); err != nil {
		logger.Error(err, "invalid username", "username", instance.Spec.Username)
		instance.Status.Message = err.Error()
		instance.Status.SetPhase(v1alpha1.UserFail)
		if e := r.updateUserStatus(ctx, &instance); e != nil {
			logger.Error(e, "update User status to Fail failed")
			return ctrl.Result{}, e
		}
		return ctrl.Result{}, nil
	}

	// the User's kind for the secrets' owner references; objects read through the
	// client don't always carry their TypeMeta
	userGVK, err := apiutil.GVKForObject(&instance, r.Scheme)
	if err != nil {
		return ctrl.Result{}, err
	}

	// verify user password
	for _, name := range instance.Spec.PasswordSecrets {
		if name == "" {
			continue
		}
		secret := &corev1.Secret{}
		if err := r.Get(ctx, types.NamespacedName{Namespace: instance.Namespace, Name: name}, secret); err != nil {
			logger.Error(err, "get secret failed", "secret name", name)
			instance.Status.Message = err.Error()
			instance.Status.SetPhase(v1alpha1.UserFail)
			if e := r.updateUserStatus(ctx, &instance); e != nil {
				logger.Error(e, "update User status to Fail failed")
			}
			return ctrl.Result{}, err
		} else if instance.Spec.AccountType == v1alpha1.SystemAccount {
			// The operator authenticates with the system account, so it needs a non-empty plaintext password.
			var sysErr error
			if _, hashed := secret.Data[tuser.PasswordSHA256SecretKey]; hashed {
				sysErr = fmt.Errorf("system account secret %s can not use %s", name, tuser.PasswordSHA256SecretKey)
			} else if passwd, err := tuser.NewPassword(secret); err != nil {
				sysErr = err
			} else if err := tuser.RequirePlaintextPassword("system account", passwd); err != nil {
				sysErr = err
			}
			if sysErr != nil {
				instance.Status.Message = sysErr.Error()
				instance.Status.SetPhase(v1alpha1.UserFail)
				if e := r.updateUserStatus(ctx, &instance); e != nil {
					logger.Error(e, "update User status to Fail failed")
				}
				return ctrl.Result{}, sysErr
			}
		} else if err := tuser.ValidatePasswordSecret(secret); err != nil {
			instance.Status.Message = err.Error()
			instance.Status.SetPhase(v1alpha1.UserFail)
			if e := r.updateUserStatus(ctx, &instance); e != nil {
				logger.Error(e, "update User status to Fail failed")
			}
			return ctrl.Result{}, err
		}

		if secret.GetLabels() == nil {
			secret.SetLabels(map[string]string{})
		}
		// NOTE: the finalizer is deliberately not added here. It is added only
		// once the user exists on the instance, see below.
		ownerRefs, ownerChanged := userOwnerReferences(secret.GetOwnerReferences(), &instance, userGVK)
		if secret.Labels[builder.InstanceNameLabelKey] != vkName || ownerChanged {
			secret.Labels[builder.ManagedByLabelKey] = config.AppName
			secret.Labels[builder.InstanceNameLabelKey] = vkName
			secret.OwnerReferences = ownerRefs
			if err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
				return r.Update(ctx, secret)
			}); err != nil {
				logger.Error(err, "update secret owner failed", "secret", secret.Name)
				instance.Status.Message = err.Error()
				instance.Status.SetPhase(v1alpha1.UserFail)
				return ctrl.Result{RequeueAfter: time.Second * 5}, r.Client.Status().Update(ctx, &instance)
			}
		}
	}

	if err := r.Handler.Do(ctx, instance, logger); err != nil {
		if strings.Contains(err.Error(), "instance is not ready") ||
			strings.Contains(err.Error(), "node not ready") ||
			strings.Contains(err.Error(), "user not operator") ||
			strings.Contains(err.Error(), "ERR unknown command `ACL`") {
			logger.V(3).Info("instance is not ready", "instance", vkName)
			instance.Status.Message = err.Error()
			instance.Status.SetPhase(v1alpha1.UserPending)
			if err := r.updateUserStatus(ctx, &instance); err != nil {
				logger.Error(err, "update User status to Pending failed")
			}
			return ctrl.Result{RequeueAfter: time.Second * 15}, nil
		}

		instance.Status.Message = err.Error()
		instance.Status.SetPhase(v1alpha1.UserFail)
		logger.Error(err, "user reconcile failed")
		if err := r.updateUserStatus(ctx, &instance); err != nil {
			logger.Error(err, "update User status to Fail failed")
		}
		return reconcile.Result{RequeueAfter: time.Second * 10}, nil
	}
	instance.Status.SetPhase(v1alpha1.UserReady)
	instance.Status.Message = ""
	logger.V(3).Info("user reconcile success")
	if err := r.updateUserStatus(ctx, &instance); err != nil {
		logger.Error(err, "update User status to Success failed")
		return reconcile.Result{RequeueAfter: time.Second * 10}, err
	}
	if !controllerutil.ContainsFinalizer(&instance, UserFinalizer) {
		controllerutil.AddFinalizer(&instance, UserFinalizer)
		if err := r.updateUser(ctx, &instance); err != nil {
			logger.Error(err, "update finalizer user failed")
			return ctrl.Result{}, err
		}
	}

	// The secret finalizer holds the password until the user has been dropped from
	// the instance, so it is only required once that user exists, and only after the
	// User above carries its own finalizer. A secret finalizer that is set while the
	// User has none is never reclaimed: the User is deleted without ever running the
	// cleanup path above, stranding the secret and blocking namespace deletion.
	for _, name := range instance.Spec.PasswordSecrets {
		if name == "" {
			continue
		}
		if err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
			secret := &corev1.Secret{}
			if err := r.Get(ctx, types.NamespacedName{Namespace: instance.Namespace, Name: name}, secret); err != nil {
				return err
			}
			if !controllerutil.AddFinalizer(secret, UserFinalizer) {
				return nil
			}
			return r.Update(ctx, secret)
		}); err != nil {
			if errors.IsNotFound(err) {
				logger.Info("secret not found, skip add finalizer", "name", name)
				continue
			}
			logger.Error(err, "add finalizer to secret failed", "secret name", name)
			return ctrl.Result{RequeueAfter: time.Second * 5}, nil
		}
	}

	return ctrl.Result{}, nil
}

func (r *UserReconciler) updateUserStatus(ctx context.Context, inst *v1alpha1.User) error {
	return retry.RetryOnConflict(retry.DefaultRetry, func() error {
		var oldUser v1alpha1.User
		if err := r.Get(ctx, types.NamespacedName{Namespace: inst.Namespace, Name: inst.Name}, &oldUser); err != nil {
			return err
		}
		inst.ResourceVersion = oldUser.ResourceVersion
		return r.Status().Update(ctx, inst)
	})
}

func (r *UserReconciler) updateUser(ctx context.Context, inst *v1alpha1.User) error {
	return retry.RetryOnConflict(retry.DefaultRetry, func() error {
		var oldUser v1alpha1.User
		if err := r.Get(ctx, types.NamespacedName{Namespace: inst.Namespace, Name: inst.Name}, &oldUser); err != nil {
			return err
		}
		inst.ResourceVersion = oldUser.ResourceVersion
		return r.Update(ctx, inst)
	})
}

// userOwnerReferences returns the owner references a password secret should have:
// the existing ones, without references to other User objects (a User that was
// recreated, or another User that listed the secret before), plus one to inst.
// The User is the secret's controller only when nothing else controls it. A
// secret made by another controller, such as a secret sync controller that keeps
// it in step with an external secret store, keeps that controller, so it can
// still update the secret when the password is rotated.
func userOwnerReferences(refs []metav1.OwnerReference, inst *v1alpha1.User, gvk schema.GroupVersionKind) ([]metav1.OwnerReference, bool) {
	userRef := metav1.OwnerReference{
		APIVersion:         gvk.GroupVersion().String(),
		Kind:               gvk.Kind,
		Name:               inst.GetName(),
		UID:                inst.GetUID(),
		Controller:         ptr.To(true),
		BlockOwnerDeletion: ptr.To(true),
	}

	var (
		kept          []metav1.OwnerReference
		hasController bool
		found         bool
	)
	for _, ref := range refs {
		if ref.Kind == userRef.Kind && ref.APIVersion == userRef.APIVersion {
			if ref.UID == userRef.UID {
				found = true
				kept = append(kept, ref)
			}
			continue
		}
		if ref.Controller != nil && *ref.Controller {
			hasController = true
		}
		kept = append(kept, ref)
	}
	if found {
		return kept, len(kept) != len(refs)
	}
	if hasController {
		userRef.Controller = ptr.To(false)
	}
	return append(kept, userRef), true
}

// usersForSecret maps a secret to the Users that list it in spec.passwordSecrets.
// Users are found by name rather than through the secret's controller reference,
// which a User only holds when nothing else controls the secret.
func (r *UserReconciler) usersForSecret(ctx context.Context, obj client.Object) []reconcile.Request {
	var users v1alpha1.UserList
	if err := r.List(ctx, &users, client.InNamespace(obj.GetNamespace())); err != nil {
		log.FromContext(ctx).Error(err, "list users for secret failed", "secret", obj.GetName())
		return nil
	}
	var reqs []reconcile.Request
	for _, u := range users.Items {
		if slices.Contains(u.Spec.PasswordSecrets, obj.GetName()) {
			reqs = append(reqs, reconcile.Request{NamespacedName: types.NamespacedName{Namespace: u.Namespace, Name: u.Name}})
		}
	}
	return reqs
}

// SetupWithManager sets up the controller with the Manager.
func (r *UserReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&v1alpha1.User{}).
		Watches(&corev1.Secret{}, handler.EnqueueRequestsFromMapFunc(r.usersForSecret)).
		WithEventFilter(generationChangedFilter()).
		WithOptions(controller.Options{MaxConcurrentReconciles: 8}).
		Complete(r)
}

func generationChangedFilter() predicate.Predicate {
	return predicate.Funcs{
		UpdateFunc: func(e event.UpdateEvent) bool {
			if e.ObjectOld == nil {
				return false
			}
			if e.ObjectNew == nil {
				return false
			}
			if reflect.TypeOf(e.ObjectNew).String() == reflect.TypeOf(&corev1.Secret{}).String() {
				return true
			}
			// Ignore updates to CR status in which case metadata.Generation does not change
			return e.ObjectOld.GetGeneration() != e.ObjectNew.GetGeneration()
		},
	}
}
