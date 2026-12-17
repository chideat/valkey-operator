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

	"github.com/chideat/valkey-operator/api/core"
	corehelper "github.com/chideat/valkey-operator/api/core/helper"
	coreVal "github.com/chideat/valkey-operator/api/core/validation"
	rdsv1alpha1 "github.com/chideat/valkey-operator/api/rds/v1alpha1"
	"github.com/chideat/valkey-operator/api/v1alpha1"
	"github.com/chideat/valkey-operator/internal/builder"
	"github.com/chideat/valkey-operator/internal/builder/aclbuilder"
	"github.com/chideat/valkey-operator/internal/config"
	"github.com/chideat/valkey-operator/internal/webhook/rds/v1alpha1/helper"
	"github.com/chideat/valkey-operator/internal/webhook/rds/v1alpha1/validation"
	"github.com/chideat/valkey-operator/pkg/slot"
	"github.com/chideat/valkey-operator/pkg/version"
	"sigs.k8s.io/controller-runtime/pkg/client"

	admissionv1 "k8s.io/api/admission/v1"
	corev1 "k8s.io/api/core/v1"
	v1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	ctrl "sigs.k8s.io/controller-runtime"
	logf "sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"
)

// nolint:unused
// log is for logging in this package.
var logger = logf.Log.WithName("inst-resource")

const actionKey = "action"

// SetupValkeyWebhookWithManager registers the webhook for inst in the manager.
func SetupValkeyWebhookWithManager(mgr ctrl.Manager) error {
	return ctrl.NewWebhookManagedBy(mgr, &rdsv1alpha1.Valkey{}).
		WithValidator(&ValkeyCustomValidator{mgrClient: mgr.GetClient(), apiReader: mgr.GetAPIReader()}).
		WithDefaulter(&ValkeyCustomDefaulter{}).
		Complete()
}

// +kubebuilder:webhook:path=/mutate-rds-valkey-buf-red-v1alpha1-valkey,mutating=true,failurePolicy=fail,sideEffects=None,groups=rds.valkey.buf.red,resources=valkeys,verbs=create;update,versions=v1alpha1,name=mvalkey-v1alpha1.kb.io,admissionReviewVersions=v1

// ValkeyCustomDefaulter struct is responsible for setting default values on the custom resource of the
// Kind inst when those are created or updated.
//
// NOTE: The +kubebuilder:object:generate=false marker prevents controller-gen from generating DeepCopy methods,
// as it is used only for temporary operations and does not need to be deeply copied.
type ValkeyCustomDefaulter struct{}

var _ admission.Defaulter[*rdsv1alpha1.Valkey] = &ValkeyCustomDefaulter{}

// Default implements admission.Defaulter so a webhook will be registered for the Kind inst.
func (d *ValkeyCustomDefaulter) Default(ctx context.Context, inst *rdsv1alpha1.Valkey) error {
	defaultIPFamily(ctx, inst)

	if inst.Annotations == nil {
		inst.Annotations = make(map[string]string)
	}
	if inst.Spec.CustomConfigs == nil {
		inst.Spec.CustomConfigs = make(map[string]string)
	}
	if inst.Spec.PodAnnotations == nil {
		inst.Spec.PodAnnotations = make(map[string]string)
	}

	// init exporter settings
	if inst.Spec.Exporter == nil {
		inst.Spec.Exporter = &rdsv1alpha1.ValkeyExporter{}
	}
	if !inst.Spec.Exporter.Disable &&
		(inst.Spec.Exporter.Resources == nil ||
			inst.Spec.Exporter.Resources.Limits == nil ||
			inst.Spec.Exporter.Resources.Limits.Cpu().IsZero() ||
			inst.Spec.Exporter.Resources.Limits.Memory().IsZero()) {
		inst.Spec.Exporter.Resources = &corev1.ResourceRequirements{
			Requests: map[corev1.ResourceName]resource.Quantity{
				corev1.ResourceCPU:    resource.MustParse("50m"),
				corev1.ResourceMemory: resource.MustParse("128Mi"),
			},
			Limits: map[corev1.ResourceName]resource.Quantity{
				corev1.ResourceCPU:    resource.MustParse("100m"),
				corev1.ResourceMemory: resource.MustParse("384Mi"),
			},
		}
	}

	if inst.Spec.Storage != nil {
		if inst.Spec.Storage.StorageClassName != nil && inst.Spec.Storage.Capacity == nil {
			size := resource.NewQuantity(inst.Spec.Resources.Limits.Memory().Value()*2, resource.BinarySI)
			inst.Spec.Storage.Capacity = size
		}
	}

	switch inst.Spec.Arch {
	case core.ValkeyFailover:
		if inst.Spec.Replicas == nil {
			inst.Spec.Replicas = &rdsv1alpha1.ValkeyReplicas{
				Shards:          1,
				ReplicasOfShard: 2,
			}
		}
		inst.Spec.Replicas.Shards = 1
		if inst.Spec.Sentinel == nil {
			inst.Spec.Sentinel = &v1alpha1.SentinelSettings{}
		}
		if len(inst.Spec.Sentinel.MonitorConfig) == 0 {
			inst.Spec.Sentinel.MonitorConfig = builder.SentinelMonitorDefaultConfigs
		}

		if inst.Spec.Sentinel.SentinelReference == nil {
			if inst.Spec.Sentinel.Replicas <= 0 {
				inst.Spec.Sentinel.Replicas = 3
			}
			inst.Spec.Sentinel.Access.ServiceType = inst.Spec.Access.ServiceType
			inst.Spec.Sentinel.Access.IPFamilyPrefer = inst.Spec.Access.IPFamilyPrefer
			// The sentinel has to match the failover on TLS, not merely be
			// allowed to differ. The valkey pods dial the sentinel using the
			// failover's own TLS setting, and the operator picks its sentinel
			// client up from Spec.Sentinel.Access.EnableTLS, so a mismatch is
			// not a weaker configuration -- it is one side speaking TLS to a
			// plaintext listener. Left unpropagated, access.enableTLS on a
			// failover instance produced exactly that: TLS valkey pods, a
			// plaintext sentinel, and every node stuck in Initializing behind a
			// "TLS handshake timeout".
			inst.Spec.Sentinel.Access.EnableTLS = inst.Spec.Access.EnableTLS
			inst.Spec.Sentinel.Access.CertIssuer = inst.Spec.Access.CertIssuer
			inst.Spec.Sentinel.Access.CertIssuerType = inst.Spec.Access.CertIssuerType

			sentinel := inst.Spec.Sentinel
			if sentinel.Resources.Limits.Cpu().IsZero() && sentinel.Resources.Limits.Memory().IsZero() {
				sentinel.Resources = corev1.ResourceRequirements{
					Requests: map[corev1.ResourceName]resource.Quantity{
						corev1.ResourceCPU:    resource.MustParse("200m"),
						corev1.ResourceMemory: resource.MustParse("256Mi"),
					},
					Limits: map[corev1.ResourceName]resource.Quantity{
						corev1.ResourceCPU:    resource.MustParse("200m"),
						corev1.ResourceMemory: resource.MustParse("256Mi"),
					},
				}
			}
			defaultSentinelPasswordSecret(ctx, inst)
		}
	case core.ValkeyReplica:
		inst.Spec.Sentinel = nil
		if inst.Spec.Replicas == nil {
			inst.Spec.Replicas = &rdsv1alpha1.ValkeyReplicas{
				Shards: 1,
			}
		}
		inst.Spec.Replicas.Shards = 1
		inst.Spec.Replicas.ShardsConfig = nil
	}
	return nil
}

// +kubebuilder:webhook:path=/validate-rds-valkey-buf-red-v1alpha1-valkey,mutating=false,failurePolicy=fail,sideEffects=None,groups=rds.valkey.buf.red,resources=valkeys,verbs=create;update,versions=v1alpha1,name=vvalkey-v1alpha1.kb.io,admissionReviewVersions=v1

// ValkeyCustomValidator struct is responsible for validating the inst resource
// when it is created, updated, or deleted.
//
// NOTE: The +kubebuilder:object:generate=false marker prevents controller-gen from generating DeepCopy methods,
// as this struct is used only for temporary operations and does not need to be deeply copied.
type ValkeyCustomValidator struct {
	mgrClient client.Client

	// apiReader is an uncached, cluster-wide reader. The NodePort-conflict check needs it
	// because NodePorts are cluster-scoped — it must see Services in every namespace
	// regardless of the manager's cache scope. Password-secret validation needs it for
	// freshness: clients create the secret and the Valkey CR back to back, and a cached
	// read races the informer sync into a false NotFound.
	apiReader client.Reader
}

var _ admission.Validator[*rdsv1alpha1.Valkey] = &ValkeyCustomValidator{}

// ValidateCreate implements admission.Validator so a webhook will be registered for the type inst.
func (v *ValkeyCustomValidator) ValidateCreate(ctx context.Context, inst *rdsv1alpha1.Valkey) (warns admission.Warnings, err error) {
	logger.Info("Validation for inst upon creation", "name", inst.GetName())

	if inst.Spec.Replicas == nil {
		return warns, fmt.Errorf("spec.replicas not specified")
	}

	if inst.Spec.Resources.Limits == nil && inst.Spec.Resources.Requests == nil {
		return warns, fmt.Errorf("spec.resources is required")
	}
	if inst.Spec.Resources.Limits.Memory().IsZero() && inst.Spec.Resources.Requests.Memory().IsZero() {
		return warns, fmt.Errorf("spec.resources.limits.memory is required")
	}
	if inst.Spec.Resources.Limits.Cpu().IsZero() && inst.Spec.Resources.Requests.Cpu().IsZero() {
		return warns, fmt.Errorf("spec.resources.limits.cpu is required")
	}
	if inst.Spec.Resources.Limits.Memory().Cmp(*inst.Spec.Resources.Requests.Memory()) != 0 ||
		inst.Spec.Resources.Limits.Cpu().Cmp(*inst.Spec.Resources.Requests.Cpu()) != 0 {
		warns = append(warns, "spec.resources.limits.memory and spec.resources.requests.memory should be the same")
	}

	// if err := validation.ValidatePasswordSecret(inst.Namespace, inst.Spec.Access.DefaultPasswordSecret, v.apiReader, &warns); err != nil {
	// 	return warns, err
	// }

	if err := coreVal.ValidateInstanceAccess(&inst.Spec.Access,
		helper.CalculateNodeCount(inst.Spec.Arch, inst.Spec.Replicas.Shards, inst.Spec.Replicas.ReplicasOfShard),
		&warns); err != nil {
		return warns, err
	}

	if err := v.validateNodePortConflicts(ctx, inst); err != nil {
		return warns, err
	}

	if err := validation.ValidateOverwrites(inst.Spec.Arch, inst.Spec.Overwrites, inst.Spec.Sentinel); err != nil {
		return warns, err
	}

	// ValidateUpdate checks the custom configs against the old ones before it calls this
	if ctx.Value(actionKey) == nil {
		if err := validation.ValidateCustomConfigs(inst.Spec.Version, inst.Spec.CustomConfigs, "", nil); err != nil {
			return warns, err
		}
		if configs, ok := sentinelCustomConfigs(inst); ok {
			if err := validation.ValidateSentinelCustomConfigs(inst.Spec.Version, configs, "", nil); err != nil {
				return warns, err
			}
		}
	}

	switch inst.Spec.Arch {
	case core.ValkeyCluster:
		if inst.Spec.Replicas.Shards < 3 {
			return warns, fmt.Errorf("spec.replicas.shards must >= 3")
		}

		// validate shard configs
		shards := int32(len(inst.Spec.Replicas.ShardsConfig))

		if ctx.Value(actionKey) == nil && shards > 0 {
			if shards != inst.Spec.Replicas.Shards {
				return warns, fmt.Errorf("specified shard configs not not match shards count")
			}

			var (
				fullSlots *slot.Slots
				total     int
			)
			for _, shard := range inst.Spec.Replicas.ShardsConfig {
				if shardSlots, err := slot.LoadSlots(shard.Slots); err != nil {
					return warns, fmt.Errorf("failed to load shard slots: %v", err)
				} else {
					fullSlots = fullSlots.Union(shardSlots)
					total += shardSlots.Count(slot.SlotAssigned)
				}
			}
			if !fullSlots.IsFullfilled() {
				return warns, fmt.Errorf("specified shard slots not fullfilled")
			}
			if total > slot.ValkeyMaxSlots {
				return warns, fmt.Errorf("specified shard slots duplicated")
			}
		}
	case core.ValkeyFailover:
		if inst.Spec.Replicas.Shards != 1 {
			return warns, fmt.Errorf("spec.replicas.shards must be 1")
		}
		if inst.Spec.Sentinel == nil {
			return warns, fmt.Errorf("spec.sentinel not specified")
		}

		if inst.Spec.Sentinel.Replicas%2 == 0 || inst.Spec.Sentinel.Replicas < 3 {
			return warns, fmt.Errorf("sentinel replicas must be odd and greater >= 3")
		}
		if secretName := inst.Spec.Sentinel.Access.DefaultPasswordSecret; secretName != "" {
			err := validation.ValidatePasswordSecret(inst.Namespace, secretName, v.apiReader, &warns)
			// The secret named by defaultSentinelPasswordSecret is generated by the operator
			// just before it creates the failover, so until the failover exists it is
			// missing. Once the failover exists the operator generates nothing, and the
			// secret has to be there like any other.
			if apierrors.IsNotFound(err) && secretName == aclbuilder.GenerateACLDefaultSecretName(core.ValkeySentinel, inst.Name) {
				ferr := v.apiReader.Get(ctx, client.ObjectKey{Namespace: inst.Namespace, Name: inst.Name}, &v1alpha1.Failover{})
				if apierrors.IsNotFound(ferr) {
					err = nil
				} else if ferr != nil {
					err = ferr
				}
			}
			if err != nil {
				return warns, fmt.Errorf("sentinel password secret: %v", err)
			}
		}

		if err := coreVal.ValidateInstanceAccess(&inst.Spec.Sentinel.Access.InstanceAccess, int(inst.Spec.Sentinel.Replicas), &warns); err != nil {
			return warns, err
		}

		if inst.Spec.Access.ServiceType == v1.ServiceTypeNodePort {
			portMap := map[int32]struct{}{}
			ports, _ := corehelper.ParsePorts(inst.Spec.Access.Ports)
			for _, port := range ports {
				portMap[port] = struct{}{}
			}
			ports, _ = corehelper.ParsePorts(inst.Spec.Sentinel.Access.Ports)
			for _, port := range ports {
				if _, ok := portMap[port]; ok {
					return warns, fmt.Errorf("port %d has been assigned", port)
				}
			}
		}
	case core.ValkeyReplica:
		if inst.Spec.Replicas.Shards != 1 {
			return warns, fmt.Errorf("spec.replicas.shards must be 1")
		}
	}
	return
}

// collectRequestedNodePorts returns the explicit NodePorts a Valkey instance asks for across its
// data-plane and (for sentinel/failover) sentinel Services. Only meaningful when the corresponding
// ServiceType is NodePort.
func collectRequestedNodePorts(inst *rdsv1alpha1.Valkey) map[int32]struct{} {
	ports := map[int32]struct{}{}
	add := func(ps []int32) {
		for _, p := range ps {
			if p != 0 {
				ports[p] = struct{}{}
			}
		}
	}
	if inst.Spec.Access.ServiceType == corev1.ServiceTypeNodePort {
		seq, _ := corehelper.ParsePorts(inst.Spec.Access.Ports)
		add(seq)
	}
	if inst.Spec.Sentinel != nil && inst.Spec.Sentinel.Access.ServiceType == corev1.ServiceTypeNodePort {
		seq, _ := corehelper.ParsePorts(inst.Spec.Sentinel.Access.Ports)
		add(seq)
	}
	return ports
}

// validateNodePortConflicts rejects a Valkey whose requested NodePort(s) are already allocated by a
// different instance's Service. NodePorts are cluster-scoped, so without this the conflicting
// instance silently fails to reconcile (the API server rejects the duplicate NodePort Service)
// instead of surfacing a clear admission error. Services belonging to this same instance (same
// namespace + instance-name label) are excluded so updating an existing NodePort instance is not
// rejected by its own Services.
func (v *ValkeyCustomValidator) validateNodePortConflicts(ctx context.Context, inst *rdsv1alpha1.Valkey) error {
	// apiReader is wired in SetupValkeyWebhookWithManager and is always non-nil in a running
	// manager; it is only nil in unit tests exercising unrelated validations, where the
	// cross-instance NodePort check is not under test.
	if v.apiReader == nil {
		return nil
	}
	requested := collectRequestedNodePorts(inst)
	if len(requested) == 0 {
		return nil
	}
	var svcs corev1.ServiceList
	if err := v.apiReader.List(ctx, &svcs); err != nil {
		return fmt.Errorf("failed to list services for nodeport conflict check: %w", err)
	}
	for i := range svcs.Items {
		svc := &svcs.Items[i]
		if svc.Spec.Type != corev1.ServiceTypeNodePort {
			continue
		}
		if svc.Namespace == inst.Namespace && svc.Labels[builder.InstanceNameLabelKey] == inst.Name {
			continue
		}
		for _, p := range svc.Spec.Ports {
			if p.NodePort == 0 {
				continue
			}
			if _, ok := requested[p.NodePort]; ok {
				return fmt.Errorf("nodePort %d is already allocated by service %s/%s; choose a different spec.access.ports value",
					p.NodePort, svc.Namespace, svc.Name)
			}
		}
	}
	return nil
}

// ValidateUpdate implements admission.Validator so a webhook will be registered for the type inst.
func (v *ValkeyCustomValidator) ValidateUpdate(ctx context.Context, oldInst, newInst *rdsv1alpha1.Valkey) (warns admission.Warnings, err error) {
	var oldVersion string
	if oldInst != nil {
		oldVersion = oldInst.Spec.Version
	}
	logger.Info("Validation for inst upon update", "name", newInst.GetName(),
		"oldVersion", oldVersion, "newVersion", newInst.Spec.Version)

	oldVer, oldErr := version.ParseValkeyVersion(oldVersion)
	newVer, newErr := version.ParseValkeyVersion(newInst.Spec.Version)
	if oldErr == nil && newErr == nil && newVer.Compare(oldVer) < 0 {
		return warns, fmt.Errorf(
			"version downgrade from %s to %s is not allowed; "+
				"delete and recreate the instance to downgrade",
			oldVersion, newInst.Spec.Version)
	}

	var oldConfigs, oldSentinelConfigs map[string]string
	if oldInst != nil {
		oldConfigs = oldInst.Spec.CustomConfigs
		oldSentinelConfigs, _ = sentinelCustomConfigs(oldInst)
	}
	if err := validation.ValidateCustomConfigs(newInst.Spec.Version, newInst.Spec.CustomConfigs, oldVersion, oldConfigs); err != nil {
		return warns, err
	}
	if configs, ok := sentinelCustomConfigs(newInst); ok {
		if err := validation.ValidateSentinelCustomConfigs(newInst.Spec.Version, configs, oldVersion, oldSentinelConfigs); err != nil {
			return warns, err
		}
	}

	ctx = context.WithValue(ctx, actionKey, "update")
	return v.ValidateCreate(ctx, newInst)
}

// sentinelCustomConfigs returns the custom configs of the sentinel nodes the operator runs
// for inst, and false when it runs none: the architecture is not failover, or
// spec.sentinel.sentinelReference points to sentinel nodes run elsewhere.
func sentinelCustomConfigs(inst *rdsv1alpha1.Valkey) (map[string]string, bool) {
	if inst.Spec.Arch != core.ValkeyFailover || inst.Spec.Sentinel == nil || inst.Spec.Sentinel.SentinelReference != nil {
		return nil, false
	}
	return inst.Spec.Sentinel.CustomConfigs, true
}

// ValidateDelete implements admission.Validator so a webhook will be registered for the type inst.
func (v *ValkeyCustomValidator) ValidateDelete(ctx context.Context, inst *rdsv1alpha1.Valkey) (warns admission.Warnings, err error) {
	return
}

// defaultIPFamily pins Access.IPFamilyPrefer to the family this cluster
// allocates, so that every consumer of the instance agrees on one.
//
// That agreement is the point. A Valkey cluster registers exactly one address
// per node on the cluster bus, and a sentinel one address per monitored node,
// so the family reaching Service.spec.ipFamilies, the IP_FAMILY_PREFER env the
// entrypoints select LISTEN with, and builder.LocalhostAlias must be the same
// one. Left unset, each of those decides independently — they happen to agree
// on most clusters, and when they do not the result is a split cluster bus
// rather than an error.
//
// Create only, and only when the field is empty:
//
//   - an explicit preference is the user's, never overwritten;
//   - on update the field feeds cluster-announce-ip, so writing it into a
//     running instance would re-register every node, and it reaches the pod
//     spec as an env var, so it would roll every pod to do it. Existing
//     resources keep their empty value and are served by the unset path in
//     builder.IPFamilySpec.
//
// A cluster whose family cannot be resolved (POD_IPS unset, as under
// `make run`) is left unset for the same floor to handle.
func defaultIPFamily(ctx context.Context, inst *rdsv1alpha1.Valkey) {
	if inst.Spec.Access.IPFamilyPrefer != "" {
		return
	}
	// A decode failure here means the request context is not an admission one,
	// which no real webhook call is; treat it as "not a create" and leave the
	// field alone rather than guessing.
	req, err := admission.RequestFromContext(ctx)
	if err != nil || req.Operation != admissionv1.Create {
		return
	}
	inst.Spec.Access.IPFamilyPrefer = config.DefaultIPFamily()
}

// defaultSentinelPasswordSecret gives the sentinel nodes of a new failover instance a
// password. Left empty, spec.sentinel.access.defaultPasswordSecret names the secret the
// operator generates when it creates the failover; the password is managed in that
// secret from then on.
//
// Only on create: the sentinel nodes require the password as soon as the field is set,
// so setting it on a running instance would lock out every client that reaches them
// without one. An instance whose name the API server has yet to generate has nothing
// to name the secret after, and is left without a password as before.
func defaultSentinelPasswordSecret(ctx context.Context, inst *rdsv1alpha1.Valkey) {
	access := &inst.Spec.Sentinel.Access
	if access.DefaultPasswordSecret != "" || inst.GetName() == "" {
		return
	}
	req, err := admission.RequestFromContext(ctx)
	if err != nil || req.Operation != admissionv1.Create {
		return
	}
	access.DefaultPasswordSecret = aclbuilder.GenerateACLDefaultSecretName(core.ValkeySentinel, inst.GetName())
}
