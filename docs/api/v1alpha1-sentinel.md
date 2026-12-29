# Sentinel API Reference

## Overview

The `Sentinel` resource (`valkey.buf.red/v1alpha1`, plural `sentinels`, short name `vks`, namespace-scoped) deploys and manages a Valkey Sentinel cluster. It can be created directly as a standalone Sentinel cluster or created automatically by a `Failover` (via `Valkey` with `arch: failover`).

`kubectl get vks` displays the columns: `Replicas`, `Access`, `Status`, `Message`, and `Age`.

> **Note:** No admission webhook is registered for standalone `Sentinel` resources. When creating a `Sentinel` directly, set `spec.image` and `spec.replicas` explicitly.

## Resource Definition

```yaml
apiVersion: valkey.buf.red/v1alpha1
kind: Sentinel
metadata:
  name: my-sentinel
  namespace: default
spec:
  # Sentinel specification
status:
  # Sentinel status
```

## SentinelSpec

| Field | Type | Required | Description |
|-------|------|----------|-------------|
| `image` | `string` | No (required in practice for standalone `Sentinel`) | Valkey image used to run Sentinel (for example `valkey/valkey:8.0`). Populated automatically from `Failover.spec.image` when owned by a `Failover`/`Valkey` resource; must be set explicitly on standalone `Sentinel` resources. |
| `imagePullPolicy` | `corev1.PullPolicy` | No | Image pull policy. Defaults to `IfNotPresent`. |
| `imagePullSecrets` | `[]corev1.LocalObjectReference` | No | Image pull secrets for private registries. |
| `replicas` | `int32` | No | Number of Sentinel pods (CRD `minimum: 3`). Use an odd number `>= 3` for quorum. |
| `resources` | `corev1.ResourceRequirements` | No | CPU and memory requests/limits for the `sentinel` container. |
| `customConfigs` | `map[string]string` | No | Directives for `sentinel.conf`, merged onto defaults (`loglevel: notice`, `maxclients: 10000`, `tcp-keepalive: 300`, `tcp-backlog: 511`; `dir: /data` is fixed). Forbidden keys (such as `requirepass`, `port`, `bind`, `dir`) are filtered out. Per-instance monitoring timeouts belong in `spec.sentinel.monitorConfig` on `Valkey`. |
| `exporter` | `*`[`core.Exporter`](./core-types.md#exporter) | No | Present in the CRD schema, but currently **unused** by the Sentinel controller — Sentinel pods run only `init`, `sentinel`, and `agent` containers (no exporter sidecar). |
| `access` | `SentinelInstanceAccess` | No | Service, IP family, NodePort, authentication, and TLS configuration (see [SentinelInstanceAccess](#sentinelinstanceaccess)). |
| `affinity` | `*corev1.Affinity` | No | Pod affinity rules. Defaults to required pod anti-affinity across nodes (`kubernetes.io/hostname`) when unset. |
| `securityContext` | `*corev1.PodSecurityContext` | No | Pod security context, merged with Pod Security Standards `restricted` defaults (`fsGroup: 1000`, `runAsUser: 999`, `runAsGroup: 1000`, `runAsNonRoot: true`, `readOnlyRootFilesystem: true`, `allowPrivilegeEscalation: false`, `capabilities.drop: ["ALL"]`, `seccompProfile: RuntimeDefault`). |
| `tolerations` | `[]corev1.Toleration` | No | Pod tolerations. |
| `nodeSelector` | `map[string]string` | No | Pod node selector. |
| `podAnnotations` | `map[string]string` | No | Annotations added to Sentinel pods. Setting `buf.red/pause-timestamp` to a non-empty value scales the Sentinel StatefulSet to `0` (`Paused`). |
| `overwrites` | `[]`[`core.Overwrite`](./core-types.md#overwrite) | No | Strategic merge patches for the generated Sentinel `StatefulSet`, `PodDisruptionBudget`, and `Service` (`headless` or `pod` targets) objects. |

## SentinelInstanceAccess

`SentinelInstanceAccess` embeds [`core.InstanceAccess`](./core-types.md#instanceaccess) (`serviceType`, `annotations`, `ipFamilyPrefer`, `ports`, `enableTLS`, `certIssuer`, `certIssuerType`) and adds:

| Field | Type | Required | Description |
|-------|------|----------|-------------|
| `defaultPasswordSecret` | `string` | No | Name of a Secret in the same namespace containing the Sentinel password under key `password` (`password-sha256` is not supported for Sentinel). When validated via `Valkey`, the password must be 8–32 characters with at least one letter, one digit, and one special character from ``~!@#$%^&*()-_=+?``. To rotate the password without downtime, point to a new Secret; see [The sentinel nodes](../guides/user-guide.md#the-sentinel-nodes). |
| `externalTLSSecret` | `string` | No | Existing TLS Secret name (`tls.crt`, `tls.key`, `ca.crt`). When set with `enableTLS: true`, the operator verifies the Secret exists and skips creating a cert-manager `Certificate`. Note that the Sentinel StatefulSet currently mounts Secret `<name>-tls` (which matches the Secret shared by a parent `Failover`). |

## SentinelStatus

| Field | Type | Description |
|-------|------|-------------|
| `phase` | `SentinelPhase` | Current phase of the Sentinel cluster (see [SentinelPhase Values](#sentinelphase-values)). |
| `message` | `string` | Status or error message (for example pending pods or unapplied NodePorts). |
| `nodes` | `[]`[`core.ValkeyNode`](./core-types.md#valkeynode) | Observed Sentinel node entries. Note that the Sentinel controller currently writes `role` as `"Sentinel"` and populates `nodeName` with the node IP. |
| `tlsSecret` | `string` | TLS Secret name field in the schema (optional; not currently populated by the Sentinel status updater). |

## SentinelPhase Values

- `Creating` — Sentinel resources or pods are being created, updated, or waiting for readiness.
- `Paused` — Sentinel StatefulSet is paused (scaled to `0` via `spec.podAnnotations["buf.red/pause-timestamp"]`).
- `Ready` — All Sentinel pods are ready and on the latest StatefulSet revision.
- `Failed` — Sentinel reconciliation encountered a failure.

## Example

```yaml
apiVersion: valkey.buf.red/v1alpha1
kind: Sentinel
metadata:
  name: example-sentinel
  namespace: valkey-system
spec:
  image: "valkey/valkey:8.0"
  replicas: 3
  resources:
    requests:
      memory: "256Mi"
      cpu: "200m"
    limits:
      memory: "256Mi"
      cpu: "200m"
  access:
    serviceType: ClusterIP
    defaultPasswordSecret: sentinel-password
  # Directives for sentinel.conf; timeouts for a monitored instance belong in
  # spec.sentinel.monitorConfig on the Valkey resource instead.
  customConfigs:
    loglevel: "notice"
```
