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

package user

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/chideat/valkey-operator/pkg/types"
	"github.com/chideat/valkey-operator/pkg/types/user"
	"github.com/chideat/valkey-operator/pkg/version"
	"github.com/go-logr/logr"
	"k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/client-go/tools/record"
	"k8s.io/client-go/util/retry"

	"github.com/chideat/valkey-operator/api/core"
	"github.com/chideat/valkey-operator/api/v1alpha1"
	"github.com/chideat/valkey-operator/internal/builder/aclbuilder"
	"github.com/chideat/valkey-operator/internal/valkey/cluster"
	"github.com/chideat/valkey-operator/internal/valkey/failover"
	"github.com/chideat/valkey-operator/pkg/kubernetes"
)

type UserHandler struct {
	k8sClient     kubernetes.ClientSet
	eventRecorder record.EventRecorder
	logger        logr.Logger
}

func NewUserHandler(k8sservice kubernetes.ClientSet, eventRecorder record.EventRecorder, logger logr.Logger) *UserHandler {
	return &UserHandler{
		k8sClient:     k8sservice,
		eventRecorder: eventRecorder,
		logger:        logger.WithName("UserHandler"),
	}
}

func (r *UserHandler) Delete(ctx context.Context, inst v1alpha1.User, logger logr.Logger) error {
	logger.V(3).Info("delete user", "user instance name", inst.Name,
		"instance", inst.Spec.InstanceName, "type", inst.Spec.Arch)
	if inst.Spec.Username == user.DefaultUserName || inst.Spec.Username == user.DefaultOperatorUserName {
		return nil
	}

	vkName := inst.Spec.InstanceName
	cmName := aclbuilder.GenerateACLConfigMapName(inst.Spec.Arch, vkName)
	// Read inside the retry: the update carries the version this read returned, so a write
	// racing with it conflicts and the removal is replayed against the newer content instead
	// of one of the two writers silently losing its change.
	if err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		configMap, err := r.k8sClient.GetConfigMap(ctx, inst.Namespace, cmName)
		if err != nil {
			return err
		}
		if _, ok := configMap.Data[inst.Spec.Username]; !ok {
			return nil
		}
		delete(configMap.Data, inst.Spec.Username)
		return r.k8sClient.UpdateConfigMap(ctx, inst.Namespace, configMap)
	}); err != nil && !errors.IsNotFound(err) {
		logger.Error(err, "delete user from configmap failed", "configmap", cmName)
		return err
	}

	switch inst.Spec.Arch {
	case core.ValkeyCluster:
		logger.V(3).Info("cluster", "instance", vkName)
		rc, err := r.k8sClient.GetCluster(ctx, inst.Namespace, vkName)
		if errors.IsNotFound(err) {
			return nil
		} else if err != nil {
			return err
		}

		rcm, err := cluster.NewCluster(ctx, r.k8sClient, r.eventRecorder, rc, logger)
		if err != nil {
			return err
		}
		if !rcm.IsReady() {
			logger.V(3).Info("instance is not ready", "instance", vkName)
			return fmt.Errorf("instance is not ready")
		}

		for _, node := range rcm.Nodes() {
			err := node.Setup(ctx, []any{"ACL", "DELUSER", inst.Spec.Username})
			if err != nil {
				logger.Error(err, "acl del user failed", "node", node.GetName())
				return err
			}
			logger.V(3).Info("acl del user success", "node", node.GetName())
		}
	case core.ValkeyFailover, core.ValkeyReplica:
		logger.V(3).Info("sentinel", "instane", vkName)
		rf, err := r.k8sClient.GetFailover(ctx, inst.Namespace, vkName)
		if errors.IsNotFound(err) {
			return nil
		} else if err != nil {
			return err
		}

		rfm, err := failover.NewFailover(ctx, r.k8sClient, r.eventRecorder, rf, logger)
		if err != nil {
			return err
		}
		if !rfm.IsReady() {
			logger.V(3).Info("instance is not ready", "instance", vkName)
			return fmt.Errorf("instance is not ready")
		}
		for _, node := range rfm.Nodes() {
			err := node.Setup(ctx, []any{"ACL", "DELUSER", inst.Spec.Username})
			if err != nil {
				logger.Error(err, "acl del user failed", "node", node.GetName())
				return err
			}
			logger.V(3).Info("acl del user success", "node", node.GetName())
		}
	}
	return nil
}

// upsertUserInACLConfigMap writes one user's entry into the ACL ConfigMap, re-reading the
// object on every attempt so that entries owned by other writers — the other Users and the
// instance's own default/operator accounts — are carried over from the current object rather
// than from a snapshot that may be several API round-trips old.
func (r *UserHandler) upsertUserInACLConfigMap(ctx context.Context, namespace, name, username, entry string) error {
	return retry.RetryOnConflict(retry.DefaultRetry, func() error {
		configMap, err := r.k8sClient.GetConfigMap(ctx, namespace, name)
		if err != nil {
			return err
		}
		if configMap.Data == nil {
			configMap.Data = map[string]string{}
		}
		configMap.Data[username] = entry
		return r.k8sClient.UpdateConfigMap(ctx, namespace, configMap)
	})
}

// userACLRules parses the ACL rules of a User and returns the text the operator applies
// to the instance's nodes and stores in the ACL configmap: normalised by Encode, plus the
// commands a cluster client needs on a cluster. A rule an older Valkey refuses (database
// rules need 9.1, the pathhash category 9.2) is first checked against the lowest Valkey
// version of the instance.
func userACLRules(aclRules string, arch core.Arch, inst interface{ SafeVersion() version.ValkeyVersion }) (string, error) {
	rule, err := user.NewRule(aclRules)
	if err != nil {
		return "", err
	}
	// SafeVersion asks every node, so it is read only for a rule that needs a version
	if rule.MinVersion() != version.ValkeyVersionUnknown {
		if err := rule.CheckVersion(inst.SafeVersion()); err != nil {
			return "", err
		}
	}
	if arch == core.ValkeyCluster {
		rule = types.PatchClusterClientRequiredRules(rule)
	}
	return rule.Encode(), nil
}

func (r *UserHandler) Do(ctx context.Context, inst v1alpha1.User, logger logr.Logger) error {
	if inst.Annotations == nil {
		inst.Annotations = map[string]string{}
	}

	// The operator username belongs to the system account: an ordinary User with that
	// name would replace the operator's own ACL entry. The webhook and the reconciler
	// reject it first; this guards the live update and the configmap write.
	if err := ValidateReservedUsername(&inst); err != nil {
		return err
	}

	passwords, userPassword, additionalPasswords, err := r.loadPasswords(ctx, inst)
	if err != nil {
		return err
	}

	logger.V(3).Info("reconcile user", "user name", inst.Name, "type", inst.Spec.Arch)
	vkName := inst.Spec.InstanceName
	cmName := aclbuilder.GenerateACLConfigMapName(inst.Spec.Arch, vkName)

	switch inst.Spec.Arch {
	case core.ValkeyCluster:
		logger.V(3).Info("cluster", "instance", vkName)
		rc, err := r.k8sClient.GetCluster(ctx, inst.Namespace, vkName)
		if err != nil {
			return err
		}

		rcm, err := cluster.NewCluster(ctx, r.k8sClient, r.eventRecorder, rc, logger)
		if err != nil {
			return err
		}
		if !rcm.IsReady() {
			logger.V(3).Info("instance is not ready", "instance", vkName)
			return fmt.Errorf("instance is not ready")
		}

		aclRules, err := userACLRules(inst.Spec.AclRules, core.ValkeyCluster, rcm)
		if err != nil {
			logger.V(3).Info("rule check failed", "rule", inst.Spec.AclRules)
			return err
		}

		userObj, err := types.NewUserFromValkeyUser(inst.Spec.Username, aclRules, userPassword)
		if err != nil {
			return err
		}
		userObj.AdditionalPasswords = additionalPasswords
		info, err := json.Marshal(userObj)
		if err != nil {
			return err
		}

		if inst.Spec.AccountType != v1alpha1.SystemAccount {
			for _, node := range rcm.Nodes() {
				_, err := node.SetACLUser(ctx, inst.Spec.Username, passwords, aclRules)
				if err != nil {
					logger.Error(err, "acl set user failed", "node", node.GetName())
					return err
				}
				logger.V(3).Info("acl set user success", "node", node.GetName())
			}
		} else {
			logger.V(3).Info("skip system account online update", "username", inst.Spec.Username)
		}

		if err := r.upsertUserInACLConfigMap(ctx, inst.Namespace, cmName, inst.Spec.Username, string(info)); err != nil {
			logger.Error(err, "update configmap failed", "configmap", cmName)
			return err
		}
	case core.ValkeyFailover, core.ValkeyReplica:
		logger.V(3).Info("sentinel", "instance", vkName)
		rf, err := r.k8sClient.GetFailover(ctx, inst.Namespace, vkName)
		if err != nil {
			return err
		}
		rfm, err := failover.NewFailover(ctx, r.k8sClient, r.eventRecorder, rf, logger)
		if err != nil {
			return err
		}
		if !rfm.IsReady() {
			logger.V(3).Info("instance is not ready", "instance", vkName)
			return fmt.Errorf("instance is not ready")
		}
		aclRules, err := userACLRules(inst.Spec.AclRules, inst.Spec.Arch, rfm)
		if err != nil {
			logger.V(3).Info("rule check failed", "rule", inst.Spec.AclRules)
			return err
		}
		userObj, err := types.NewUserFromValkeyUser(inst.Spec.Username, aclRules, userPassword)
		if err != nil {
			return err
		}
		userObj.AdditionalPasswords = additionalPasswords
		info, err := json.Marshal(userObj)
		if err != nil {
			return err
		}
		if inst.Spec.AccountType != v1alpha1.SystemAccount {
			for _, node := range rfm.Nodes() {
				_, err := node.SetACLUser(ctx, inst.Spec.Username, passwords, aclRules)
				if err != nil {
					logger.Error(err, "acl set user failed", "node", node.GetName())
					return err
				}
				logger.V(3).Info("acl set user success", "node", node.GetName())
			}
		} else {
			logger.V(3).Info("skip system account online update", "username", inst.Spec.Username)
		}

		if err := r.upsertUserInACLConfigMap(ctx, inst.Namespace, cmName, inst.Spec.Username, string(info)); err != nil {
			logger.Error(err, "update configmap failed", "configmap", cmName)
			return err
		}
	}
	return nil
}

// ValidateReservedUsername rejects a User that takes the operator username without
// being the system account. The operator authenticates with that account, and the
// live ACL update and the ACL configmap select an account by username, so another
// User with that name would replace the operator's credentials.
func ValidateReservedUsername(inst *v1alpha1.User) error {
	if inst == nil {
		return nil
	}
	if inst.Spec.Username == user.DefaultOperatorUserName && inst.Spec.AccountType != v1alpha1.SystemAccount {
		return fmt.Errorf("username %s is reserved for the system account", user.DefaultOperatorUserName)
	}
	return nil
}

// loadPasswords reads every secret of inst.Spec.PasswordSecrets. It returns the ACL
// password rules (">plaintext" or "#sha256" for password-sha256 secrets) to apply to
// the running nodes, and a reference to each secret for the ACL configmap: the first
// one as the user's password and the others as its additional passwords, so that all
// of them are still applied when the pods restart, not only the last one.
func (r *UserHandler) loadPasswords(ctx context.Context, inst v1alpha1.User) (rules []string, first *user.Password, others []*user.Password, err error) {
	if len(inst.Spec.PasswordSecrets) == 0 {
		return nil, nil, nil, fmt.Errorf("password secret can not be empty")
	}
	for i, secretName := range inst.Spec.PasswordSecrets {
		if secretName == "" {
			return nil, nil, nil, fmt.Errorf("password secret can not be empty")
		}
		secret, err := r.k8sClient.GetSecret(ctx, inst.Namespace, secretName)
		if err != nil {
			return nil, nil, nil, err
		}
		passwd, err := user.NewPassword(secret)
		if err != nil {
			return nil, nil, nil, err
		}
		if inst.Spec.AccountType == v1alpha1.SystemAccount {
			if err := user.ValidateOperatorPassword(passwd); err != nil {
				return nil, nil, nil, err
			}
		}
		// Never fall back to "nopass": a secret without a usable password fails the User
		// instead of leaving the account open, even if the validation before was skipped.
		rule := passwd.ACLRule()
		if rule == "" {
			return nil, nil, nil, fmt.Errorf("secret %s has no password", secretName)
		}
		rules = append(rules, rule)
		ref := &user.Password{SecretName: secretName}
		if i == 0 {
			first = ref
		} else {
			others = append(others, ref)
		}
	}
	return rules, first, others, nil
}
