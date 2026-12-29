# Valkey Operator Examples

Ready-to-use YAML manifests for deploying Valkey instances (`rds.valkey.buf.red/v1alpha1`), standalone Sentinels (`valkey.buf.red/v1alpha1`), and ACL users (`valkey.buf.red/v1alpha1`).

All `Valkey` examples default to Valkey `9.1`. Supported `spec.version` values are `7.2`, `8.0`, `8.1`, `9.0`, `9.1`, and `9.2` (`9.2` is supported on `main`).

## Prerequisites

- **Kubernetes 1.34–1.37** with Valkey Operator installed (see [Installing the Operator](../guides/user-guide.md#installing-the-operator)).
- **Node count for anti-affinity**:
  - `basic/standalone.yaml` runs 1 pod and works on a single-node cluster.
  - `basic/cluster.yaml` (`replicasOfShard: 2`, default `AntiAffinityInShard`) requires at least **2 schedulable nodes**. For single-node local testing, set `replicasOfShard: 1` or `affinityPolicy: SoftAntiAffinity`.
  - `production/cluster.yaml` (`replicasOfShard: 2`, `AntiAffinity`) requires at least **2 schedulable nodes** matching its `nodeSelector` and `tolerations` (customize or remove those selectors for your cluster).
  - `basic/failover.yaml`, `basic/standalone-sentinel.yaml`, and `production/failover.yaml` run 3 Sentinel pods with hard hostname anti-affinity by default and require at least **3 schedulable nodes**.
- **StorageClass** (for `production/*.yaml`): update `spec.storage.storageClassName` to a StorageClass that exists in your cluster (`kubectl get storageclass`).
- **cert-manager** (for TLS in `production/*.yaml`): install cert-manager and create a `ClusterIssuer` (or `Issuer`) matching `spec.access.certIssuer` and `spec.access.certIssuerType`.
- **Target instance & password Secrets** (for `users/acl-users.yaml`):
  - The referenced `Valkey` instance (`valkey-cluster` in namespace `default` by default) must exist before creating `User` resources.
  - Referenced password Secrets must exist before the `User` admission webhook runs; `users/acl-users.yaml` defines all `Secret` objects ahead of the `User` objects so single-file `kubectl apply -f` succeeds.
  - Plaintext `password` Secret values must be 8–32 characters containing letters, digits, and at least one special character from `~!@#$%^&*()-_=+?`. You can alternatively store a 64-character hex SHA-256 hash under `password-sha256` (see [Passwords](../guides/user-guide.md#passwords)). Replace all example passwords before production use.

## Basic Examples

### [Valkey Standalone](./basic/standalone.yaml)

A single-node Valkey instance using `arch: replica` (`shards: 1`, `replicasOfShard: 1`). Suitable for local development and testing.

### [Valkey Cluster](./basic/cluster.yaml)

A 3-shard Valkey Cluster (`arch: cluster`) with 2 pods per shard (1 primary and 1 replica per shard, 6 pods total) and `ClusterIP` access.

### [Valkey Failover](./basic/failover.yaml)

A Sentinel-managed HA deployment (`arch: failover`) with 1 primary, 1 replica (`replicasOfShard: 2`), and 3 embedded Sentinel pods (`quorum: 2`). On `main` and releases after `v2.1.x`, the operator automatically generates Secrets for both the `default` Valkey user and Sentinel authentication (on `v2.1.x`, both connect without a password unless configured via a `User` CR or `spec.sentinel.access.defaultPasswordSecret`).

### [Standalone Sentinel](./basic/standalone-sentinel.yaml)

A 3-node standalone `Sentinel` deployment (`valkey.buf.red/v1alpha1`) with password authentication (`Secret` defined before `Sentinel`) for monitoring external Valkey deployments or sharing across failover instances via `spec.sentinel.sentinelReference`.

## Production Examples

### [Production Cluster](./production/cluster.yaml)

A 6-shard HA Valkey Cluster (`replicasOfShard: 2`, 12 pods total) with persistent storage, TLS via cert-manager, `LoadBalancer` access, Guaranteed QoS resources, RDB persistence tuning, Prometheus exporter resource limits, Pod SecurityContext, `AntiAffinity`, `nodeSelector`, and `tolerations`. Customize `storageClassName`, `certIssuer`, `serviceType`, `nodeSelector`, and `tolerations` for your environment before applying.

### [Production Failover](./production/failover.yaml)

A production Sentinel Failover deployment (`replicasOfShard: 3`, 1 primary + 2 replicas, 3 embedded Sentinels with `quorum: 2`) with persistent storage, RDB + AOF persistence, TLS via cert-manager (propagated automatically to embedded Sentinel nodes), Guaranteed QoS resources, Prometheus exporter resource limits, and Pod SecurityContext. Customize `storageClassName` and `certIssuer` for your environment before applying.

## User Management Examples

### [ACL Users](./users/acl-users.yaml)

Four custom `User` resources (`readonly`, `myapp`, `cache`, `monitor`) with scoped ACL rules and compliant password Secrets targeting the `valkey-cluster` instance from `basic/cluster.yaml`.

## Quick Usage

Apply a basic Valkey Cluster and wait for it to become `Ready`:

```bash
kubectl apply -f docs/examples/basic/cluster.yaml
kubectl get valkey valkey-cluster -w
```

On `main` and releases after `v2.1.x`, retrieve the operator-generated password for the `default` user (on `v2.1.x`, these Secrets are not created automatically and instances connect without a password unless configured via a `User` CR or `spec.sentinel.access.defaultPasswordSecret`):

```bash
# Cluster instances use cluster-acl-<name>-default-secret
kubectl get secret cluster-acl-valkey-cluster-default-secret \
  -o jsonpath='{.data.password}' --ignore-not-found | base64 -d && echo
```

For `failover` (and `replica`) instances on `main` / releases after `v2.1.x`, retrieve the Valkey `default` user password from `failover-acl-<name>-default-secret` and, for `failover`, the embedded Sentinel password from `sentinel-acl-<name>-default-secret`.

Apply custom ACL users once `valkey-cluster` exists:

```bash
kubectl apply -f docs/examples/users/acl-users.yaml
kubectl get users.valkey.buf.red -l buf.red/name=valkey-cluster
```

For standalone Sentinel, watch the `Sentinel` resource directly:

```bash
kubectl apply -f docs/examples/basic/standalone-sentinel.yaml
kubectl get sentinel standalone-sentinel -w
```

## Directory Structure

```text
examples/
├── basic/
│   ├── cluster.yaml             # 3-shard Cluster (1 primary + 1 replica per shard)
│   ├── failover.yaml            # Sentinel Failover (1 primary + 1 replica, 3 Sentinels)
│   ├── standalone-sentinel.yaml # 3-node standalone Sentinel with password Secret
│   └── standalone.yaml          # Single-node Valkey (arch: replica)
├── production/
│   ├── cluster.yaml             # Production 6-shard Cluster (storage, TLS, exporter, scheduling)
│   └── failover.yaml            # Production Sentinel Failover (storage, AOF+RDB, TLS, exporter)
├── users/
│   └── acl-users.yaml           # Custom ACL Users with password Secrets
└── README.md                    # This file
```

## Related Documentation

- [Operator Overview](../guides/operator-overview.md)
- [User Guide](../guides/user-guide.md) — installation, [passwords](../guides/user-guide.md#passwords), and [customizing generated resources](../guides/user-guide.md#customizing-generated-resources)
- [Deploy Valkey Cluster on Kubernetes](../guides/valkey-cluster-on-kubernetes.md)
- [Deploy Valkey Sentinel on Kubernetes](../guides/valkey-sentinel-on-kubernetes.md)
- [Best Practices](../guides/best-practices.md)
- [API Reference](../api/index.md) — [Valkey](../api/rds-v1alpha1-valkey.md), [Sentinel](../api/v1alpha1-sentinel.md), [User](../api/v1alpha1-user.md), and [Core Types](../api/core-types.md)
