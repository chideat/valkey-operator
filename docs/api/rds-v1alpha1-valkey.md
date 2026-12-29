# Valkey API Reference

## Overview

The `Valkey` resource (`rds.valkey.buf.red/v1alpha1`, plural `valkeys`, short name `vk`, namespace-scoped) is the recommended unified API for deploying and managing Valkey instances across all three supported architectures: `cluster`, `failover`, and `replica`.

Reconciling a `Valkey` resource creates and manages an owned `Cluster` (`arch: cluster`) or `Failover` (`arch: failover` or `arch: replica`) resource of the same name in the same namespace.

`kubectl get vk` displays the columns: `Arch`, `Version`, `Access`, `Storage Class`, `Status`, `Message`, and `Age`.

## Resource Definition

```yaml
apiVersion: rds.valkey.buf.red/v1alpha1
kind: Valkey
metadata:
  name: my-valkey
  namespace: default
spec:
  # Valkey specification
status:
  # Valkey status
```

## ValkeySpec

| Field | Type | Required | Description |
|-------|------|----------|-------------|
| `version` | `string` | Yes | Valkey version to deploy. Supported (stable): `"7.2"`, `"8.0"`, `"8.1"`, `"9.0"`, `"9.1"`, `"9.2"`. Changing to a newer version triggers a rolling upgrade; downgrading is rejected by the validating webhook (delete and recreate to downgrade). |
| `arch` | [`core.Arch`](./core-types.md#arch) | Yes | Instance architecture: `cluster`, `failover`, or `replica`. |
| `replicas` | `*ValkeyReplicas` | Yes | Shard and replica counts (see [ValkeyReplicas](#valkeyreplicas)). |
| `resources` | `corev1.ResourceRequirements` | Yes | CPU and memory requests/limits for the `valkey` container. Both CPU and memory must be non-zero in limits or requests; the webhook warns if `limits` and `requests` differ. Automatic `maxmemory`, `repl-backlog-size`, and default PVC sizing require `limits.memory`. |
| `customConfigs` | `map[string]string` | No | Valkey configuration directives rendered into `valkey.conf`. Validated against known directives for `spec.version` (`user` and `role` are rejected; dotted module keys pass through). Operator-managed directives (such as `requirepass`, `port`, `bind`, `dir`, `aclfile`, `cluster-enabled`) are dropped by config renderers. Startup-only directives trigger a rolling restart when changed. |
| `modules` | `[]`[`core.ValkeyModule`](./core-types.md#valkeymodule) | No | Valkey modules loaded at startup via `loadmodule <path> [args...]`. |
| `storage` | `*`[`core.Storage`](./core-types.md#storage) | No | Persistent volume configuration. If omitted, data is stored on `emptyDir`. If `storageClassName` is set and `capacity` is omitted, `capacity` defaults to `2x` `spec.resources.limits.memory`. |
| `access` | [`core.InstanceAccess`](./core-types.md#instanceaccess) | No | Service exposure (`ClusterIP` default, `NodePort`, `LoadBalancer`), Service annotations, IP family preference, NodePort assignments, and TLS settings. |
| `podAnnotations` | `map[string]string` | No | Annotations added to generated Valkey pods (also merged into embedded Sentinel pod annotations on `failover`). Setting `buf.red/pause-timestamp` to a non-empty value pauses the instance. |
| `affinityPolicy` | `*`[`core.AffinityPolicy`](./core-types.md#affinitypolicy) | No | Pod anti-affinity preset for `arch: cluster` (`SoftAntiAffinity`, `AntiAffinityInShard`, `AntiAffinity`, `CustomAffinity`; defaults to `AntiAffinityInShard`). Ignored on `failover` and `replica`; see [AffinityPolicy](./core-types.md#affinitypolicy) for implementation notes. |
| `customAffinity` | `*corev1.Affinity` | No | Custom pod affinity rules. Passed directly to `Failover.spec.affinity` on `failover` and `replica` (when omitted, hard node anti-affinity is applied). |
| `nodeSelector` | `map[string]string` | No | Pod node selector. Also inherited by embedded Sentinel pods on `failover` when `sentinel.nodeSelector` is empty. |
| `tolerations` | `[]corev1.Toleration` | No | Pod tolerations. Also inherited by embedded Sentinel pods on `failover` when `sentinel.tolerations` is unset. |
| `securityContext` | `*corev1.PodSecurityContext` | No | Pod security context, merged with Pod Security Standards `restricted` defaults (`fsGroup: 1000`, `runAsUser: 999`, `runAsGroup: 1000`, `runAsNonRoot: true`, `readOnlyRootFilesystem: true`, `allowPrivilegeEscalation: false`, `capabilities.drop: ["ALL"]`, `seccompProfile: RuntimeDefault`). Also inherited by embedded Sentinel pods when `sentinel.securityContext` is unset. |
| `exporter` | `*ValkeyExporter` | No | Prometheus `redis_exporter` sidecar configuration (see [ValkeyExporter](#valkeyexporter)). Enabled by default unless `exporter.disable: true`. |
| `sentinel` | `*v1alpha1.SentinelSettings` | No | Sentinel configuration for `arch: failover` (see [SentinelSettings](#sentinelsettings)). Defaulted automatically on `failover` and cleared to `nil` on `replica`. |
| `overwrites` | `[]`[`core.Overwrite`](./core-types.md#overwrite) | No | Strategic merge patches for the `StatefulSet`, `PodDisruptionBudget`, and `Service` objects generated for the Valkey nodes. Use `spec.sentinel.overwrites` for embedded Sentinel nodes. |

## ValkeyReplicas

| Field | Type | Required | Description |
|-------|------|----------|-------------|
| `shards` | `int32` | Conditional | Number of shards (CRD minimum `0`). For `arch: cluster`, **must be set explicitly** to `>= 3` (the webhook does not default it, and the child `Cluster` CRD enforces `3`–`128`). For `failover` and `replica`, the webhook sets and enforces `1`. |
| `shardsConfig` | `[]*v1alpha1.ShardConfig` | No | Optional per-shard slot assignment for `arch: cluster` (CRD `minItems: 3`; cleared on `replica`). On create, length must equal `shards`, and slots must cover all 16,384 hash slots (`0`–`16383`) without gaps or duplicates. |
| `replicasOfShard` | `int32` | Yes | Total number of pods in each shard, **including the primary** (`1`–`5`): `1` runs the primary alone, `2` runs 1 primary + 1 replica, `3` runs 1 primary + 2 replicas. |

## ShardConfig

| Field | Type | Required | Description |
|-------|------|----------|-------------|
| `slots` | `string` | No | Hash slot ranges for the shard, e.g. `"0-5460"` or `"0-1000,1002,1005-1100"`. Must match <code>^(\d{1,5}&#124;(\d{1,5}-\d{1,5}))(,(\d{1,5}&#124;(\d{1,5}-\d{1,5})))*$</code>. |

## ValkeyExporter

`ValkeyExporter` embeds [`core.Exporter`](./core-types.md#exporter) (`image`, `imagePullPolicy`, `resources`, `securityContext`) and adds:

| Field | Type | Required | Description |
|-------|------|----------|-------------|
| `disable` | `bool` | No | When `true`, disables the `redis_exporter` sidecar container. Defaults to `false` (exporter enabled). When enabled and `exporter.resources.limits` CPU or memory is unset, the webhook defaults exporter requests to `50m` CPU / `128Mi` memory and limits to `100m` CPU / `384Mi` memory. |

## SentinelSettings

Used by `spec.sentinel` when `arch: failover`. `SentinelSettings` embeds [`SentinelSpec`](./v1alpha1-sentinel.md#sentinelspec) (`image`, `imagePullPolicy`, `imagePullSecrets`, `replicas`, `resources`, `customConfigs`, `exporter` [unused], `access`, `affinity`, `securityContext`, `tolerations`, `nodeSelector`, `podAnnotations`, `overwrites`) and adds:

| Field | Type | Required | Description |
|-------|------|----------|-------------|
| `sentinelReference` | `*v1alpha1.SentinelReference` | No | Connects to an existing external Sentinel cluster instead of deploying embedded Sentinel pods (see [SentinelReference](#sentinelreference)). |
| `monitorConfig` | `map[string]string` | No | Sentinel monitoring parameters for this replication group. Defaults to `down-after-milliseconds: "30000"`, `failover-timeout: "180000"`, `parallel-syncs: "1"`. |
| `quorum` | `*int32` | No | Number of Sentinels that must agree the primary is unreachable before triggering failover. Defaults to a strict majority (`1 + sentinelCount/2`). |

**Embedded Sentinel behavior (`sentinelReference` unset):**

- `sentinel.replicas` defaults to `3` and must be an odd integer `>= 3`.
- `sentinel.image` is set automatically from `spec.version`.
- `sentinel.resources` defaults to `200m` CPU / `256Mi` memory (both requests and limits) when limits are unset.
- `sentinel.access.serviceType`, `ipFamilyPrefer`, `enableTLS`, `certIssuer`, and `certIssuerType` are propagated from `spec.access` on every create/update so Valkey and Sentinel stay aligned.
- On `main` and releases after `v2.1.x`, if `sentinel.access.defaultPasswordSecret` is empty on create, the webhook sets it to `sentinel-acl-<name>-default-secret` and the controller automatically generates that Secret with a random 32-character password (on `v2.1.x`, leaving it empty starts embedded Sentinel without a password). If you specify a custom Secret name, it must already exist with a plaintext `password` key meeting password policy (`password-sha256` is not accepted).
- `sentinel.customConfigs` is validated against known directives for `spec.version` (`user` and `role` are permitted on Sentinel because Sentinel does not load an ACL file).
- `sentinel.overwrites` is allowed only on `arch: failover` with embedded Sentinel (rejected on `cluster`, `replica`, or when `sentinelReference` is set).

**External Sentinel (`sentinelReference` set) notes:**

- The `Valkey` validating webhook still requires `spec.sentinel.replicas` to be an odd number `>= 3` (and does not default it when `sentinelReference` is set), so include `sentinel.replicas: 3` (or the external sentinel count, odd `>= 3`) in the manifest.
- The failover monitor uses the Sentinel monitor group name `mymaster`.

## SentinelReference

| Field | Type | Required | Description |
|-------|------|----------|-------------|
| `nodes` | `[]v1alpha1.SentinelMonitorNode` | No | External Sentinel endpoints (CRD `minItems: 3`). Each entry has `ip` (`string`), `port` (`int32`), and optional `flags` (`string`). |
| `auth` | `v1alpha1.Authorization` | No | Authentication and TLS settings for connecting to external Sentinels: `username` (`string`), `passwordSecret` (`string`, Secret key `password`), and `tlsSecret` (`string`). |

## ValkeyStatus

| Field | Type | Description |
|-------|------|-------------|
| `phase` | `ValkeyPhase` | Current lifecycle phase of the Valkey instance (see [ValkeyPhase Values](#valkeyphase-values)). |
| `message` | `string` | Human-readable status or error details. |
| `matchLabels` | `map[string]string` | Label selector matching the instance's pods and PVCs. |
| `nodes` | `[]`[`core.ValkeyNode`](./core-types.md#valkeynode) | Observed status of each Valkey node. |
| `lastShardCount` | `int32` | Last reconciled shard count (`1` for `failover` and `replica`). |
| `lastVersion` | `string` | Last reconciled Valkey version string. |

## ValkeyPhase Values

- `Initializing` — Instance is being created, upgraded, or reconciled toward a healthy state.
- `Rebalancing` — Valkey Cluster instance is migrating hash slots across shards.
- `Ready` — All resources and Valkey nodes are healthy and serving traffic (`InService` for Cluster).
- `Failed` — Reconciliation encountered an error (inspect `status.message`).
- `Paused` — Workload StatefulSets (and embedded Sentinel StatefulSet, if any) are scaled to `0` via `spec.podAnnotations["buf.red/pause-timestamp"]`.

## Admission Defaults and Validation Rules

When webhooks are enabled (the default), creating or updating a `Valkey` enforces:

- **Version upgrades only:** `spec.version` cannot be downgraded on update.
- **IP family pinning:** On create, empty `spec.access.ipFamilyPrefer` is defaulted from the operator pod's `POD_IPS` so Services, `local.inject`, and announced addresses agree on one IP family.
- **NodePort validation:** When `spec.access.serviceType: NodePort` and `ports` is specified, the port count must equal total Valkey nodes (`shards * replicasOfShard` for `cluster`; `replicasOfShard` for `failover`/`replica`), Sentinel `ports` must match `sentinel.replicas` and not overlap Valkey ports, and no requested NodePort may already be allocated by another Service in the cluster.
- **Config validation:** `spec.customConfigs` (and embedded `spec.sentinel.customConfigs`) are checked against the directive table for `spec.version`.
- **Overwrite validation:** `spec.overwrites` and `spec.sentinel.overwrites` are decoded strictly and checked against protected fields and valid Service targets.

## Example: Cluster Mode

```yaml
apiVersion: rds.valkey.buf.red/v1alpha1
kind: Valkey
metadata:
  name: example-valkey-cluster
  namespace: valkey-system
spec:
  arch: cluster
  version: "8.0"
  replicas:
    shards: 3
    replicasOfShard: 2
  resources:
    requests:
      memory: "1Gi"
      cpu: "500m"
    limits:
      memory: "1Gi"
      cpu: "500m"
```

## Example: Failover Mode

```yaml
apiVersion: rds.valkey.buf.red/v1alpha1
kind: Valkey
metadata:
  name: example-valkey-failover
  namespace: valkey-system
spec:
  arch: failover
  version: "8.0"
  replicas:
    replicasOfShard: 3
  sentinel:
    replicas: 3
    quorum: 2
  resources:
    requests:
      memory: "512Mi"
      cpu: "250m"
    limits:
      memory: "512Mi"
      cpu: "250m"
```

## Example: Replica Mode

```yaml
apiVersion: rds.valkey.buf.red/v1alpha1
kind: Valkey
metadata:
  name: example-valkey-replica
  namespace: valkey-system
spec:
  arch: replica
  version: "8.0"
  replicas:
    replicasOfShard: 2
  resources:
    requests:
      memory: "512Mi"
      cpu: "250m"
    limits:
      memory: "512Mi"
      cpu: "250m"
```
