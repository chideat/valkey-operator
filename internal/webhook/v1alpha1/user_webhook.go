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
	"fmt"
	"slices"
	"strings"

	v1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	logf "sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"

	"github.com/chideat/valkey-operator/api/core"
	"github.com/chideat/valkey-operator/api/v1alpha1"
	valkeybufredv1alpha1 "github.com/chideat/valkey-operator/api/v1alpha1"
	"github.com/chideat/valkey-operator/internal/builder"
	"github.com/chideat/valkey-operator/internal/config"
	"github.com/chideat/valkey-operator/internal/util"
	"github.com/chideat/valkey-operator/pkg/types/user"
	"github.com/chideat/valkey-operator/pkg/version"
)

// nolint:unused
// log is for logging in this package.
var logger = logf.Log.WithName("user-webhook")

// SetupUserWebhookWithManager registers the webhook for User in the manager.
func SetupUserWebhookWithManager(mgr ctrl.Manager) error {
	return ctrl.NewWebhookManagedBy(mgr, &valkeybufredv1alpha1.User{}).
		WithValidator(&UserCustomValidator{mgrClient: mgr.GetClient(), apiReader: mgr.GetAPIReader()}).
		WithDefaulter(&UserCustomDefaulter{mgrClient: mgr.GetClient()}).
		Complete()
}

const (
	actionKey = "action"
)

// +kubebuilder:webhook:path=/mutate-valkey-buf-red-v1alpha1-user,mutating=true,failurePolicy=fail,sideEffects=None,groups=valkey.buf.red,resources=users,verbs=create;update;delete,versions=v1alpha1,name=muser-v1alpha1.kb.io,admissionReviewVersions=v1

// UserCustomDefaulter struct is responsible for setting default values on the custom resource of the
// Kind User when those are created or updated.
//
// NOTE: The +kubebuilder:object:generate=false marker prevents controller-gen from generating DeepCopy methods,
// as it is used only for temporary operations and does not need to be deeply copied.
type UserCustomDefaulter struct {
	mgrClient client.Client
}

var _ admission.Defaulter[*valkeybufredv1alpha1.User] = &UserCustomDefaulter{}

func (d *UserCustomDefaulter) Default(ctx context.Context, inst *valkeybufredv1alpha1.User) (err error) {
	if inst == nil {
		return fmt.Errorf("expected User object but got nil")
	}
	{
		var oldInst valkeybufredv1alpha1.User
		if err := d.mgrClient.Get(ctx, client.ObjectKeyFromObject(inst), &oldInst); err != nil && !errors.IsNotFound(err) {
			return err
		}
		if oldInst.GetDeletionTimestamp() != nil {
			return nil
		}
	}

	logger.V(3).Info("setup defaults", "user.name", inst.Name)

	if inst.Labels == nil {
		inst.Labels = make(map[string]string)
	}
	inst.Labels[builder.ManagedByLabelKey] = config.AppName
	inst.Labels[builder.InstanceNameLabelKey] = inst.Spec.InstanceName

	if inst.GetDeletionTimestamp() != nil {
		return
	}
	rule, err := user.NewRule(inst.Spec.AclRules)
	if err != nil {
		return
	}

	switch inst.Spec.Arch {
	case core.ValkeyFailover, core.ValkeyReplica:
		vf := &v1alpha1.Failover{}
		if err := d.mgrClient.Get(context.TODO(), types.NamespacedName{
			Namespace: inst.Namespace,
			Name:      inst.Spec.InstanceName,
		}, vf); err != nil {
			logger.Error(err, "get valkey failover failed", "name", inst.Name)
		} else {
			inst.OwnerReferences = util.BuildOwnerReferencesWithParents(vf)
		}
	case core.ValkeyCluster:
		cluster := &v1alpha1.Cluster{}
		if err := d.mgrClient.Get(context.TODO(), types.NamespacedName{
			Namespace: inst.Namespace,
			Name:      inst.Spec.InstanceName,
		}, cluster); err != nil {
			logger.Error(err, "get valkey cluster failed", "name", inst.Name)
		} else {
			inst.OwnerReferences = util.BuildOwnerReferencesWithParents(cluster)
		}
	}

	if inst.Spec.AccountType != v1alpha1.SystemAccount && inst.Spec.Username != user.DefaultOperatorUserName {
		if rule.IsACLCommandEnabled() {
			if slices.Contains(rule.AllowedCommands, "acl") {
				cmds := rule.AllowedCommands[:0]
				for _, cmd := range rule.AllowedCommands {
					if cmd != "acl" {
						cmds = append(cmds, cmd)
					}
				}
				rule.AllowedCommands = cmds
			}
			rule.DisallowedCommands = append(rule.DisallowedCommands, "acl")
		}
	}
	inst.Spec.AclRules = rule.Encode()

	return nil
}

// +kubebuilder:webhook:path=/validate-valkey-buf-red-v1alpha1-user,mutating=false,failurePolicy=fail,sideEffects=None,groups=valkey.buf.red,resources=users,verbs=create;update,versions=v1alpha1,name=vuser-v1alpha1.kb.io,admissionReviewVersions=v1

// UserCustomValidator struct is responsible for validating the User resource
// when it is created, updated, or deleted.
//
// NOTE: The +kubebuilder:object:generate=false marker prevents controller-gen from generating DeepCopy methods,
// as this struct is used only for temporary operations and does not need to be deeply copied.
type UserCustomValidator struct {
	mgrClient client.Client

	// apiReader is an uncached reader used for password-secret validation. Clients
	// routinely create the password secret and the User CR back to back; a read
	// through the manager's cached client races the informer sync and rejects a
	// perfectly valid create with a false "Secret not found".
	apiReader client.Reader
}

var _ admission.Validator[*valkeybufredv1alpha1.User] = &UserCustomValidator{}

func (v *UserCustomValidator) validate(ctx context.Context, oldInst, inst *valkeybufredv1alpha1.User) (warns admission.Warnings, err error) {
	if inst == nil {
		return nil, fmt.Errorf("expected User object but got nil")
	}
	logger.V(3).Info("Validation for User upon creation", "name", inst.GetName())

	rule, err := user.NewRule(strings.ToLower(inst.Spec.AclRules))
	if err != nil {
		return nil, err
	}
	if rule.MinVersion() != version.ValkeyVersionUnknown {
		if warn, err := v.checkRuleVersion(ctx, inst, rule); err != nil {
			return nil, err
		} else if warn != "" {
			warns = append(warns, warn)
		}
	}

	// The operator username belongs to the system account. The live ACL update and the
	// ACL configmap select an account by username, so an ordinary User named operator
	// would replace the operator's credentials, past the system account checks below.
	if inst.Spec.Username == user.DefaultOperatorUserName && inst.Spec.AccountType != v1alpha1.SystemAccount {
		return nil, fmt.Errorf("username %s is reserved for the system account", user.DefaultOperatorUserName)
	}

	if inst.Spec.AccountType == v1alpha1.SystemAccount {
		if inst.Spec.Username != user.DefaultOperatorUserName {
			return nil, fmt.Errorf("system account username must be operator")
		}
		if rule.IsACLCommandsDisabled() {
			return nil, fmt.Errorf("system account must enable acl command")
		}
		// The operator works on keys in every database, so its account keeps alldbs, which
		// a Valkey user has whenever it has no database rule.
		if rule.HasDatabaseRules() {
			return nil, fmt.Errorf("system account must access every database, remove db= and resetdbs")
		}
		if len(inst.Spec.PasswordSecrets) == 0 {
			return nil, fmt.Errorf("password secret can not be empty")
		}
		// The operator authenticates with the system account, so it needs a non-empty
		// plaintext password. Reject unusable secrets here instead of failing later in
		// the controller. A secret that does not exist yet is left to the controller, as before.
		for _, passwordSecret := range inst.Spec.PasswordSecrets {
			if passwordSecret == "" {
				return nil, fmt.Errorf("password secret can not be empty")
			}
			secret := &v1.Secret{}
			if err := v.apiReader.Get(ctx, types.NamespacedName{
				Namespace: inst.Namespace,
				Name:      passwordSecret,
			}, secret); err != nil {
				if errors.IsNotFound(err) {
					continue
				}
				return nil, err
			}
			if _, hashed := secret.Data[user.PasswordSHA256SecretKey]; hashed {
				return nil, fmt.Errorf("system account secret %s can not use %s", passwordSecret, user.PasswordSHA256SecretKey)
			}
			passwd, err := user.NewPassword(secret)
			if err != nil {
				return nil, err
			}
			if err := user.RequirePlaintextPassword("system account", passwd); err != nil {
				return nil, err
			}
		}
		return warns, nil
	}

	// check custom instance
	if len(inst.Spec.PasswordSecrets) == 0 {
		return nil, fmt.Errorf("password secret can not be empty")
	}
	if err := rule.Validate(true); err != nil {
		return nil, err
	}
	for _, passwordSecret := range inst.Spec.PasswordSecrets {
		if passwordSecret == "" {
			return nil, fmt.Errorf("password secret can not be empty")
		}
		secret := &v1.Secret{}
		if err := v.apiReader.Get(context.Background(), types.NamespacedName{
			Namespace: inst.Namespace,
			Name:      passwordSecret,
		}, secret); err != nil {
			return nil, err
		} else if err := user.ValidatePasswordSecret(secret); err != nil {
			return nil, err
		}
	}

	if oldInst == nil {
		switch inst.Spec.Arch {
		case core.ValkeyFailover, core.ValkeyReplica:
			vf := &v1alpha1.Failover{}
			if err := v.mgrClient.Get(context.Background(), types.NamespacedName{
				Namespace: inst.Namespace,
				Name:      inst.Spec.InstanceName,
			}, vf); err != nil {
				return nil, err
			}
		case core.ValkeyCluster:
			cluster := v1alpha1.Cluster{}
			if err := v.mgrClient.Get(context.TODO(), types.NamespacedName{
				Namespace: inst.Namespace,
				Name:      inst.Spec.InstanceName,
			}, &cluster); err != nil {
				return nil, err
			}
		}
	}
	return
}

// checkRuleVersion rejects a rule an older Valkey refuses, database rules (db=, resetdbs)
// before 9.1 and the pathhash category before 9.2, for an instance whose image is such a
// Valkey. When the version cannot be told from the image (a digest, a custom tag), the
// user is admitted with a warning and the User controller checks the version of the
// running nodes before it applies the rule.
func (v *UserCustomValidator) checkRuleVersion(ctx context.Context, inst *valkeybufredv1alpha1.User, rule *user.Rule) (string, error) {
	key := types.NamespacedName{Namespace: inst.Namespace, Name: inst.Spec.InstanceName}
	var image string
	switch inst.Spec.Arch {
	case core.ValkeyFailover, core.ValkeyReplica:
		vf := &v1alpha1.Failover{}
		if err := v.mgrClient.Get(ctx, key, vf); err != nil {
			return "", client.IgnoreNotFound(err)
		}
		image = vf.Spec.Image
	case core.ValkeyCluster:
		cluster := &v1alpha1.Cluster{}
		if err := v.mgrClient.Get(ctx, key, cluster); err != nil {
			return "", client.IgnoreNotFound(err)
		}
		image = cluster.Spec.Image
	default:
		return "", nil
	}

	ver, err := version.ParseValkeyVersionFromImage(image)
	if err != nil || ver == version.ValkeyVersionUnknown {
		return fmt.Sprintf("the Valkey version of image %q is unknown; these ACL rules need Valkey %s or later and are checked against the running nodes before they are applied",
			image, rule.MinVersion()), nil
	}
	if err := rule.CheckVersion(ver); err != nil {
		return "", fmt.Errorf("instance %s: %w", inst.Spec.InstanceName, err)
	}
	return "", nil
}

// ValidateCreate implements admission.Validator so a webhook will be registered for the type User.
func (v *UserCustomValidator) ValidateCreate(ctx context.Context, inst *valkeybufredv1alpha1.User) (warns admission.Warnings, err error) {
	ctx = context.WithValue(ctx, actionKey, "create")
	return v.validate(ctx, nil, inst)
}

// ValidateUpdate implements admission.Validator so a webhook will be registered for the type User.
func (v *UserCustomValidator) ValidateUpdate(ctx context.Context, oldInst, newInst *valkeybufredv1alpha1.User) (warns admission.Warnings, err error) {
	// Objects being deleted only receive metadata updates (finalizer
	// removal). Re-validating the spec here can deadlock deletion: once the
	// referenced password secret is gone, the finalizer-removing update is
	// rejected and the User (and its namespace) can never terminate.
	if newInst != nil && newInst.GetDeletionTimestamp() != nil {
		return nil, nil
	}
	ctx = context.WithValue(ctx, actionKey, "update")
	return v.validate(ctx, oldInst, newInst)
}

// ValidateDelete implements admission.Validator so a webhook will be registered for the type User.
func (v *UserCustomValidator) ValidateDelete(ctx context.Context, inst *valkeybufredv1alpha1.User) (warns admission.Warnings, err error) {
	if inst == nil {
		return nil, fmt.Errorf("expected User object but got nil")
	}
	logger.V(3).Info("Validation for User upon deletion", "name", inst.GetName())

	// TODO: added support of safely deleting default user
	if inst.Spec.Username == user.DefaultOperatorUserName || inst.Spec.Username == user.DefaultUserName {
		switch inst.Spec.Arch {
		case core.ValkeyFailover, core.ValkeyReplica:
			rf := v1alpha1.Failover{}
			if err := v.mgrClient.Get(context.TODO(), types.NamespacedName{
				Namespace: inst.Namespace,
				Name:      inst.Spec.InstanceName,
			}, &rf); errors.IsNotFound(err) {
				return nil, nil
			} else if err != nil {
				return nil, err
			} else if rf.GetDeletionTimestamp() != nil {
				return nil, nil
			}
		case core.ValkeyCluster:
			cluster := v1alpha1.Cluster{}
			if err := v.mgrClient.Get(context.Background(), types.NamespacedName{
				Namespace: inst.Namespace,
				Name:      inst.Spec.InstanceName,
			}, &cluster); errors.IsNotFound(err) {
				return nil, nil
			} else if err != nil {
				return nil, err
			} else if cluster.GetDeletionTimestamp() != nil {
				return nil, nil
			}
		}
		return nil, fmt.Errorf("user %s can not be deleted", inst.GetName())
	}
	return
}
