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

package validation

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/chideat/valkey-operator/api/core"
	"github.com/chideat/valkey-operator/api/v1alpha1"
	"github.com/chideat/valkey-operator/internal/builder"
	"github.com/chideat/valkey-operator/internal/builder/configtable"
	"github.com/chideat/valkey-operator/internal/builder/overwrite"
	security "github.com/chideat/valkey-operator/pkg/security/password"
	"github.com/chideat/valkey-operator/pkg/types/user"
	"github.com/chideat/valkey-operator/pkg/version"

	"github.com/samber/lo"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/validation/field"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"
)

var (
	MinMemoryLimits        = resource.NewQuantity(1<<25, resource.BinarySI)
	WarningMinMemoryLimits = resource.NewQuantity(1<<27, resource.BinarySI)
	WarningMaxMemoryLimits = resource.NewQuantity(1<<35, resource.BinarySI)
)

const (
	MinMaxMemoryPercentage = 0.8
)

// ValidateClusterScaling validates the scaling of a cluster
func ValidateClusterScalingResource(shards int32, resReq *corev1.ResourceRequirements, datasets []int64, warns *admission.Warnings) (err error) {
	if resReq == nil || resReq.Limits.Memory().Value() == 0 {
		return nil
	}

	memoryLimit := resReq.Limits.Memory()
	if memoryLimit.Cmp(*MinMemoryLimits) < 0 {
		return fmt.Errorf("memory limit is too low, must be at least %s", MinMemoryLimits.String())
	}
	if memoryLimit.Cmp(*WarningMinMemoryLimits) < 0 {
		*warns = append(*warns, fmt.Sprintf("memory limit it's recommended to be at least %s", WarningMinMemoryLimits.String()))
	}
	if memoryLimit.Cmp(*WarningMaxMemoryLimits) > 0 {
		*warns = append(*warns, fmt.Sprintf("memory limit it's recommended to be at most %s", WarningMaxMemoryLimits.String()))
	}

	if len(datasets) >= 3 {
		maxdatasets := float64(lo.Max(datasets))
		memoryLimitVal := float64(memoryLimit.Value())

		if int(shards) >= len(datasets) {
			if wanted := maxdatasets / MinMaxMemoryPercentage; memoryLimitVal < wanted {
				res := resource.NewQuantity(int64(wanted), resource.BinarySI)
				return fmt.Errorf("memory limit may can't serve current dataset, should be at least %s", res.String())
			}
		} else {
			// NOTE: every shard should be able to hold all the deleting shards
			mergedDataSize := float64(lo.Sum(datasets[shards:]))
			maxdatasets = float64(lo.Max(datasets[0:shards])) + mergedDataSize
			if wanted := maxdatasets / MinMaxMemoryPercentage; memoryLimitVal < wanted {
				res := resource.NewQuantity(int64(wanted), resource.BinarySI)
				return fmt.Errorf("memory limit may can't serve current dataset, shoud be at least %s", res.String())
			}
		}
	}
	return
}

// ValidateReplicationScaling validates the scaling of a single replication
func ValidateReplicationScalingResource(resReq *corev1.ResourceRequirements, datasets int64, warns *admission.Warnings) (err error) {
	if resReq == nil || resReq.Limits.Memory().Value() == 0 {
		return nil
	}

	memoryLimit := resReq.Limits.Memory()
	if memoryLimit.Cmp(*MinMemoryLimits) < 0 {
		return fmt.Errorf("memory limit is too low, must be at least %s", MinMemoryLimits.String())
	}
	if memoryLimit.Cmp(*WarningMinMemoryLimits) < 0 {
		*warns = append(*warns, fmt.Sprintf("memory limit it's recommended to be at least %s", WarningMinMemoryLimits.String()))
	}
	if memoryLimit.Cmp(*WarningMaxMemoryLimits) > 0 {
		*warns = append(*warns, fmt.Sprintf("memory limit it's recommended to be at most %s", WarningMaxMemoryLimits.String()))
	}

	if datasets > 0 {
		maxdatasets := float64(datasets)
		memoryLimitVal := float64(memoryLimit.Value())
		if wanted := maxdatasets / MinMaxMemoryPercentage; memoryLimitVal < wanted {
			res := resource.NewQuantity(int64(wanted), resource.BinarySI)
			return fmt.Errorf("memory limit may can't serve current dataset, should be at least %s", res.String())
		}
	}
	return
}

// ValidatePasswordSecret checks the referenced password secret exists and its
// password meets the policy. The reader should be UNCACHED (the manager's API
// reader): admission races the informer cache when a client creates the
// secret and the Valkey CR back to back — a cached read returns a false
// NotFound and rejects a perfectly valid create.
func ValidatePasswordSecret(namespace, secretName string, mgrClient client.Reader, warns *admission.Warnings) error {
	if mgrClient == nil {
		return nil
	}
	if secretName != "" {
		secret := &corev1.Secret{}
		if err := mgrClient.Get(context.Background(), types.NamespacedName{
			Namespace: namespace,
			Name:      secretName,
		}, secret); err != nil {
			return err
		}
		if _, hashed := secret.Data[user.PasswordSHA256SecretKey]; hashed {
			return fmt.Errorf("secret %s can not use %s", secretName, user.PasswordSHA256SecretKey)
		}
		passwd, err := user.NewPassword(secret)
		if err != nil {
			return err
		}
		if err := user.RequirePlaintextPassword("sentinel", passwd); err != nil {
			return err
		}
		return security.PasswordValidate(passwd.String(), 8, 32)
	}
	return nil
}

// ValidateOverwrites checks spec.overwrites against what the operator
// generates for arch, and spec.sentinel.overwrites against the sentinel nodes.
// The sentinel patches only reach a Sentinel resource on the failover
// architecture when the operator runs the sentinel, so they are refused
// anywhere else rather than silently ignored.
func ValidateOverwrites(arch core.Arch, overwrites []core.Overwrite, sentinel *v1alpha1.SentinelSettings) error {
	component := overwrite.FailoverNodes
	if arch == core.ValkeyCluster {
		component = overwrite.ClusterNodes
	}
	errs := overwrite.Validate(overwrites, component, field.NewPath("spec", "overwrites"))

	if sentinel != nil && len(sentinel.Overwrites) > 0 {
		fldPath := field.NewPath("spec", "sentinel", "overwrites")
		switch {
		case arch != core.ValkeyFailover:
			errs = append(errs, field.Forbidden(fldPath, fmt.Sprintf("the %s architecture runs no sentinel nodes", arch)))
		case sentinel.SentinelReference != nil:
			errs = append(errs, field.Forbidden(fldPath, "spec.sentinel.sentinelReference points to sentinel nodes the operator does not run"))
		default:
			errs = append(errs, overwrite.Validate(sentinel.Overwrites, overwrite.SentinelNodes, fldPath)...)
		}
	}
	return errs.ToAggregate()
}

// ValidateCustomConfigs checks the names in spec.customConfigs, which the cluster and
// failover nodes read from their config file at startup. A name the server does not know
// stops it there ("Bad directive or wrong number of arguments"), and so do user and role:
// the nodes load accounts from an ACL file, and Valkey refuses a config file that defines
// them too; accounts come from User resources.
//
// A key is checked when it is new or its value changed, and every key is checked when the
// version changes, so a key that was accepted before never blocks an unrelated update and
// removing one is always allowed. Pass no old configs and no old version on create.
//
// Forbidden keys are skipped because the renderers drop them, and names with a dot because
// they belong to modules, which are loaded at startup and define their own. A version the
// name table does not cover is not checked for names.
func ValidateCustomConfigs(ver string, configs map[string]string, oldVer string, oldConfigs map[string]string) error {
	return validateConfigNames(field.NewPath("spec", "customConfigs"), ver, configs, oldVer, oldConfigs, true)
}

// ValidateSentinelCustomConfigs checks the names in spec.sentinel.customConfigs the same
// way, for the sentinel nodes the operator runs with the image of the instance's version.
// Those nodes load no ACL file, so user and role are allowed there.
func ValidateSentinelCustomConfigs(ver string, configs map[string]string, oldVer string, oldConfigs map[string]string) error {
	return validateConfigNames(field.NewPath("spec", "sentinel", "customConfigs"), ver, configs, oldVer, oldConfigs, false)
}

func validateConfigNames(fldPath *field.Path, ver string, configs map[string]string,
	oldVer string, oldConfigs map[string]string, aclFile bool) error {
	keys := make([]string, 0, len(configs))
	for key, val := range configs {
		if old, ok := oldConfigs[key]; ok && old == val && ver == oldVer {
			continue
		}
		keys = append(keys, key)
	}
	sort.Strings(keys)

	var errs field.ErrorList
	for _, key := range keys {
		switch {
		case builder.IsForbiddenValkeyConfig(key):
		case aclFile && builder.IsACLConfig(key):
			errs = append(errs, field.Forbidden(fldPath.Key(key),
				"define users and roles with User resources: the nodes load accounts from an ACL file and refuse to start when the config file defines them too"))
		case strings.Contains(key, "."):
		default:
			if accepted, known := configtable.Accepts(version.ValkeyVersion(ver), key); known && !accepted {
				errs = append(errs, field.Invalid(fldPath.Key(key), key,
					fmt.Sprintf("Valkey %s has no config of this name, and its nodes would refuse to start with it", ver)))
			}
		}
	}
	return errs.ToAggregate()
}
