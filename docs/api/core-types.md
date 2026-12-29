# Core Types API Reference

## Overview

Core types (`github.com/chideat/valkey-operator/api/core`) are shared structures used across `Valkey`, `Cluster`, `Failover`, `Sentinel`, and `User` Custom Resources.

## Architecture Types

### Arch

Defines the architecture type for Valkey instances:

- `cluster` — Valkey Cluster mode (sharded across 16,384 hash slots with per-shard replication and online slot migration).
- `failover` — High-availability primary-replica mode monitored by Valkey Sentinel.
- `replica` — Primary-replica mode without Sentinel; the operator tracks the active primary in a Kubernetes ConfigMap (`rf-ha-repl-<name>`) and handles failover/promotion directly.
- `sentinel` — Internal architecture constant for standalone `Sentinel` resources (not valid in `Valkey.spec.arch` or `User.spec.arch`).

## Storage Configuration

### Storage

| Field | Type | Required | Description |
|-------|------|----------|-------------|
| `annotations` | `map[string]string` | No | Present in the CRD schema, but currently not applied to generated PersistentVolumeClaims by the StatefulSet builders. |
| `storageClassName` | `*string` | No | Name of the `StorageClass` for PVCs. If omitted, the cluster's default `StorageClass` is used. |
| `capacity` | `*resource.Quantity` | No | Storage size per PVC. On `Valkey`, if `storageClassName` is set and `capacity` is omitted, defaults to `2x` `spec.resources.limits.memory`. Set `capacity` explicitly when omitting `storageClassName`. |
| `accessMode` | `corev1.PersistentVolumeAccessMode` | No | Volume access mode (CRD default: `ReadWriteOnce`). Note: generated PVC templates currently always use `ReadWriteOnce`. |
| `retainAfterDeleted` | `bool` | No | Default: `false`. **Current implementation note:** setting `retainAfterDeleted: true` attaches `ownerReferences` (pointing to the `Cluster` or `Failover` CR) onto generated PVC templates, which causes Kubernetes garbage collection to **delete** those PVCs when the owning resource is deleted. Leaving `retainAfterDeleted: false` omits `ownerReferences` so PVCs survive StatefulSet deletion (unless the `Valkey` CR carries the `delete-pvc` finalizer). |

## Access Configuration

### InstanceAccess

| Field | Type | Required | Description |
|-------|------|----------|-------------|
| `serviceType` | `corev1.ServiceType` | No | Kubernetes Service type: `ClusterIP` (CRD default), `NodePort`, or `LoadBalancer`. |
| `annotations` | `map[string]string` | No | Annotations attached to generated Services (per-pod Services on `cluster` when not using explicit `ports`; `readwrite`, `readonly`, `exporter`, and per-pod Services on `failover`/`replica`; `headless` and per-pod Services on `sentinel`). |
| `ipFamilyPrefer` | `corev1.IPFamily` | No | Preferred IP family: `IPv4` or `IPv6`. On `Valkey` create, defaulted from the operator pod's `POD_IPS` if unset; if left unset, Kubernetes assigns the cluster default. |
| `ports` | `string` | No | Explicit NodePort assignment when `serviceType: NodePort`: comma-separated ports and ranges (`1`–`65535`, no duplicates), e.g. `"30000,30001"` or `"30000-30005"`. Must match `^[0-9]+(-[0-9]+)?(,[0-9]+(-[0-9]+)?)*$` and supply exactly one port per node. Validated for overlap with Sentinel ports and cluster-wide Service NodePort conflicts. |
| `enableTLS` | `bool` | No | Default: `false`. Enables TLS-only mode (`--port 0 --tls-port 6379` on Valkey; `--port 0 --tls-port 26379` on Sentinel) for both client connections and internal cluster/replication/sentinel traffic. Uses cert-manager to issue a 10-year `Certificate` (`<name>-cert` -> Secret `<name>-tls`). |
| `certIssuer` | `string` | No | Name of the cert-manager `ClusterIssuer` or `Issuer` used when `enableTLS: true`. |
| `certIssuerType` | `string` | No | Kind of cert-manager issuer: `ClusterIssuer` (CRD default) or `Issuer`. |

## Monitoring Configuration

### Exporter

Configures the Prometheus `redis_exporter` sidecar container (listening on port `9121` at `/metrics`). Supported on `Valkey`, `Cluster`, and `Failover` (currently unused on `Sentinel`).

| Field | Type | Required | Description |
|-------|------|----------|-------------|
| `image` | `string` | No | Exporter container image. Defaults to `oliver006/redis_exporter:v1.99.0-alpine` (configurable via operator env `DEFAULT_EXPORTER_IMAGE_NAME` / `DEFAULT_EXPORTER_VERSION`). |
| `imagePullPolicy` | `corev1.PullPolicy` | No | Image pull policy. Defaults to `IfNotPresent`. |
| `resources` | `*corev1.ResourceRequirements` | No | Resource requirements for the `exporter` container. On `Valkey`, the webhook defaults requests to `50m` CPU / `128Mi` memory and limits to `100m` CPU / `384Mi` memory when limits are unset (builder fallback: `200m` / `512Mi` requests and limits). |
| `securityContext` | `*corev1.SecurityContext` | No | Container security context, merged with Pod Security Standards `restricted` defaults. |

## Node Information

### NodeRole

Defines the observed role of a node in `status.nodes`:

- `none` — Role not yet determined
- `master` — Primary node
- `replica` — Replica node
- `sentinel` — Sentinel node (note: the Sentinel controller currently writes `"Sentinel"` with a capital `S`)

### ValkeyNode

| Field | Type | Required | Description |
|-------|------|----------|-------------|
| `id` | `string` | No | Valkey cluster node ID (not `runid`). |
| `shardId` | `string` | No | Cluster shard ID field in the schema (not currently populated by the controllers). |
| `role` | `NodeRole` | Yes | Node role (`master`, `replica`, `sentinel`, `none`). |
| `ip` | `string` | Yes | Node IP address (or announced external IP when `NodePort`/`LoadBalancer` is used). |
| `port` | `string` | Yes | Node port (or announced external port). |
| `slots` | `string` | No | Assigned hash slot ranges (cluster mode). |
| `masterRef` | `string` | No | Primary node ID (for replicas). |
| `statefulSet` | `string` | Yes | Name of the StatefulSet owning this pod. |
| `podName` | `string` | Yes | Pod name. |
| `nodeName` | `string` | Yes | Kubernetes host node identifier (currently populated with the node IP address, `status.hostIP`). |

## Affinity Policies

### AffinityPolicy

Predefined pod anti-affinity policies (applied on `arch: cluster` / `Cluster`; ignored on `failover` and `replica`, which read `spec.customAffinity` directly):

- `SoftAntiAffinity` — Prefer scheduling pods on different nodes (`preferredDuringSchedulingIgnoredDuringExecution`), allowing same-node scheduling when necessary.
- `AntiAffinityInShard` — Default for `cluster`; requires pods within the same shard to run on different nodes (`requiredDuringSchedulingIgnoredDuringExecution`) with a soft preference.
- `AntiAffinity` — Requires pods to run on different nodes (`requiredDuringSchedulingIgnoredDuringExecution`).
- `CustomAffinity` — CRD enum value for custom affinity rules.

> **Note:** On `arch: cluster`, the internal `core.CustomAffinity` constant is currently `""` rather than `"CustomAffinity"`, so setting `affinityPolicy: CustomAffinity` falls through to default anti-affinity instead of applying `spec.customAffinity`. On `arch: failover` and `arch: replica`, set `spec.customAffinity` directly without `affinityPolicy` (when omitted, hard hostname anti-affinity is applied).

## Module Configuration

### ValkeyModule

| Field | Type | Required | Description |
|-------|------|----------|-------------|
| `path` | `string` | Yes | Full path to the shared library inside the Valkey container (for example `/usr/lib/valkey/modules/libjson.so`). Rendered verbatim as `loadmodule <path> [args...]` into `valkey.conf` (neither `.so` nor a directory prefix is added automatically). |
| `args` | `[]string` | No | Arguments passed after `path` to `loadmodule`. |

## Overwrites

### OverwriteKind

Generated object kinds accepted in `overwrites[].kind`:

- `StatefulSet` — Generated StatefulSets (including pod template).
- `PodDisruptionBudget` — Generated PodDisruptionBudgets (one per StatefulSet).
- `Service` — Generated Services matching `overwrites[].target`.

### OverwriteTarget

Service targets accepted in `overwrites[].target` (required when `kind: Service`, forbidden for other kinds):

- **Cluster nodes:** `headless`, `instance`, `pod`
- **Failover / Replica nodes:** `readwrite`, `readonly`, `exporter`, `pod`
- **Sentinel nodes:** `headless`, `pod`

### Overwrite

Patches the objects of one kind that the operator generates; for Services, those of one target. See [Customizing Generated Resources](../guides/user-guide.md#customizing-generated-resources) for full details and protected field lists.

| Field | Type | Required | Description |
|-------|------|----------|-------------|
| `kind` | `OverwriteKind` | Yes | Kind of generated objects to patch: `StatefulSet`, `PodDisruptionBudget`, or `Service`. Each `kind` (or `kind` + `target`) may appear at most once. |
| `target` | `OverwriteTarget` | Conditional | Required for `kind: Service` and forbidden for other kinds: `headless`, `instance`, `readwrite`, `readonly`, `exporter`, or `pod` (see [Service Targets](../guides/user-guide.md#service-targets)). |
| `patch` | `apiextensionsv1.JSON` (object or string) | Yes | Strategic merge patch applied to `metadata` and `spec` of every generated object of that kind/target, kept as written (an object, or a YAML/JSON string when preserving explicit `null` deletions). Decoded strictly at admission; unknown fields, `$patch` directives, and operator-protected fields are rejected at admission (and protected fields are restored with a `Warning` event at runtime if admission is bypassed). |

## Examples

### Basic Storage Configuration

```yaml
storage:
  storageClassName: fast-ssd
  capacity: 10Gi
  accessMode: ReadWriteOnce
```

### Access Configuration with NodePort

```yaml
access:
  serviceType: NodePort
  ports: "30000-30005"
```

### Access Configuration with LoadBalancer

```yaml
access:
  serviceType: LoadBalancer
  annotations:
    service.beta.kubernetes.io/aws-load-balancer-type: nlb
```

### Exporter Configuration

```yaml
exporter:
  resources:
    requests:
      memory: 64Mi
      cpu: 50m
    limits:
      memory: 128Mi
      cpu: 100m
```

### Module Configuration

```yaml
modules:
  - path: /usr/lib/valkey/modules/libjson.so
  - path: /usr/lib/valkey/modules/libsearch.so
    args: ["MAXSEARCHRESULTS", "10000"]
```

### Overwrites

```yaml
overwrites:
  - kind: StatefulSet
    patch:
      spec:
        template:
          spec:
            priorityClassName: critical
            containers:
              - name: exporter
                args: ["--include-system-metrics=true"]
  - kind: PodDisruptionBudget
    patch:
      spec:
        unhealthyPodEvictionPolicy: AlwaysAllow
  - kind: Service
    target: readwrite
    patch:
      metadata:
        annotations:
          external-dns.alpha.kubernetes.io/hostname: cache.example.com
```
