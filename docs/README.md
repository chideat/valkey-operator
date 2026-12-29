# Valkey Operator

**Valkey Operator** is a production-ready Kubernetes operator for [Valkey](https://valkey.io/). From a single declarative `Valkey` custom resource, it deploys and manages **Valkey Cluster**, **Valkey Sentinel (failover)**, and **standalone / primary-replica** instances — automating online slot rebalancing, data-safe rolling upgrades, declarative ACLs, TLS via cert-manager, Prometheus observability, and safe resource customization.

> **Project note:** Valkey Operator ([chideat/valkey-operator](https://github.com/chideat/valkey-operator)) is an independent open-source project under the Apache 2.0 license using the `rds.valkey.buf.red` and `valkey.buf.red` API groups. It is separate from the Valkey project's own operator, [valkey-io/valkey-operator](https://github.com/valkey-io/valkey-operator).

---

## Start Here

Choose the reading path that matches what you want to do:

| Goal | Recommended Path |
|---|---|
| **Evaluate & learn concepts** | [Operator Overview](guides/operator-overview.md) → [FAQ](faq.md) |
| **Install & deploy quickly** | [Quick Installation](#quick-installation) → [User Guide](guides/user-guide.md) |
| **Run Valkey Cluster (sharded)** | [Valkey Cluster on Kubernetes](guides/valkey-cluster-on-kubernetes.md) → [Cluster Examples](examples/README.md) |
| **Run Valkey Sentinel (HA failover)** | [Valkey Sentinel on Kubernetes](guides/valkey-sentinel-on-kubernetes.md) → [Basic](examples/basic/failover.yaml) · [Production](examples/production/failover.yaml) |
| **Harden for production & Day-2 ops** | [Best Practices](guides/best-practices.md) → [Customizing Generated Resources](guides/user-guide.md#customizing-generated-resources) → [Monitoring](guides/user-guide.md#monitoring) |
| **Look up CRD fields & schemas** | [API Overview](api/index.md) → [`Valkey`](api/rds-v1alpha1-valkey.md) · [`Sentinel`](api/v1alpha1-sentinel.md) · [`User`](api/v1alpha1-user.md) · [Core Types](api/core-types.md) |

---

## Why Valkey Operator

- **One Unified CRD Across Every Topology**: Manage `cluster`, `failover`, and `replica` instances through a single `Valkey` (`rds.valkey.buf.red/v1alpha1`) resource, complemented by declarative `User` and standalone `Sentinel` CRDs (`valkey.buf.red/v1alpha1`).
- **Deterministic Rule-Engine & Actor Reconciliation**: A rule engine inspects live topology and pod health and dispatches idempotent actors to handle setup, live config updates, account sync, slot rebalancing, pod healing, and Sentinel monitoring convergence.
- **Zero-Downtime Online Cluster Scaling**: Add or remove shards online while clients stay connected; the operator coordinates slot states while an in-pod `agent` sidecar migrates keys, syncs `nodes.conf` to per-pod ConfigMaps, and resumes cleanly across restarts.
- **Data-Safe Rolling Upgrades & Primary Handover**: Changing `spec.version` rolls pods forward safely with version-compatible config rendering, controlled `preStop` primary handover, data-copy protection before failover, and startup guards that prevent an empty node from displacing a node with data.
- **Hardened Sentinel Lifecycle**: Supports embedded Sentinel (with automatic password generation on `main` / releases after `v2.1.x` and full-quorum calculation) or external Sentinel (`sentinelReference`), split-brain convergence, `auth-pass` log redaction, and zero-downtime Sentinel password rotation.
- **Security by Default**: Runs Valkey pods under Kubernetes `restricted` Pod Security Standards, auto-generates internal `operator` credentials (plus `default` user credentials on `main` / releases after `v2.1.x`), supports declarative `User` ACLs (including SHA-256 secrets and multi-Secret rotation), and automates end-to-end TLS with [cert-manager](https://cert-manager.io/).
- **Safe `spec.overwrites` Escape Hatch**: Apply strategic merge patches to generated `StatefulSet`, `PodDisruptionBudget`, and `Service` objects with strict validation and guardrails protecting operator-managed fields.
- **Flexible Networking & Built-In Observability**: Supports `ClusterIP`, `NodePort` (with explicit port/range assignment and conflict validation), `LoadBalancer`, IPv4/IPv6 family preference, automatic `PodDisruptionBudget`s, and a built-in Prometheus `redis_exporter` sidecar (`:9121/metrics`) on Valkey data pods.

---

## Unified `Valkey` Resource & Architectures

Valkey Operator uses the `Valkey` resource (`rds.valkey.buf.red/v1alpha1`) as the single entry point for all three data architectures:

| `spec.arch` | Topology | When to Use | Guide |
|---|---|---|---|
| `cluster` | 16,384 hash slots split across `3`–`128` shards, `1`–`5` pods per shard | Large datasets, horizontal scaling, per-shard automatic failover | [Valkey Cluster on Kubernetes](guides/valkey-cluster-on-kubernetes.md) |
| `failover` | 1 primary + up to 4 replicas kept available by Valkey Sentinel | Datasets fitting on one primary that require automatic HA failover | [Valkey Sentinel on Kubernetes](guides/valkey-sentinel-on-kubernetes.md) |
| `replica` | 1 primary + optional replicas, no Sentinel | Development, testing, or caches not requiring automatic failover | [User Guide](guides/user-guide.md) |

In addition, `valkey.buf.red/v1alpha1` provides standalone `Sentinel` (to monitor external Valkey instances) and declarative `User` (for Valkey ACL management).

Here is a minimal Valkey Cluster definition (3 shards, 1 primary + 1 replica per shard):

```yaml
apiVersion: rds.valkey.buf.red/v1alpha1
kind: Valkey
metadata:
  name: my-valkey-cluster
spec:
  arch: cluster
  version: "9.1"
  replicas:
    shards: 3
    replicasOfShard: 2
  resources:
    requests:
      cpu: 250m
      memory: 512Mi
    limits:
      cpu: 250m
      memory: 512Mi
```

> `replicasOfShard` counts **all pods in each shard, including the primary** (`2` = 1 primary + 1 replica). Setting equal `requests` and `limits` avoids admission warnings and enables automatic `maxmemory` and `repl-backlog-size` calculation.

---

## Quick Installation

### Prerequisites

- Kubernetes `1.34`–`1.37` and `kubectl`
- Helm `3.8+` (for OCI chart installation)
- [cert-manager](https://cert-manager.io/docs/installation/) installed (required by default for admission webhook TLS)

### Using Helm (Recommended)

```bash
# Install the operator (cert-manager integration is enabled by default)
helm install valkey-operator oci://ghcr.io/chideat/charts/valkey-operator \
  --namespace valkey-system --create-namespace

# Wait for the operator to become ready
kubectl -n valkey-system rollout status deployment/valkey-operator

# Deploy a 3-shard Valkey Cluster (1 primary + 1 replica per shard; requires >= 2 schedulable nodes).
# On a single-node test cluster, try basic/standalone.yaml instead.
kubectl apply -f https://raw.githubusercontent.com/chideat/valkey-operator/main/docs/examples/basic/cluster.yaml

# Watch until STATUS reaches Ready
kubectl get valkey valkey-cluster -w
```

> **Release scope:** The OCI chart installs the latest stable release (`v2.1.2`). To test unreleased `main` features (Valkey `9.2`, auto-generated `default` and embedded Sentinel passwords), install from a local checkout with `helm install valkey-operator ./charts/valkey-operator --namespace valkey-system --create-namespace` (or use Kustomize `config/default` below, which tracks `:latest`).
>
> To manage webhook certificates externally without cert-manager, pass `--set certManager.enabled=false --set webhook.caBundle=<base64-ca-pem>` and supply the webhook TLS Secret. See [Installing the Operator](guides/user-guide.md#installing-the-operator) for offline rendering and custom Helm values.

### Using Kustomize

```bash
# Requires cert-manager to be installed in the cluster
kubectl apply -k https://github.com/chideat/valkey-operator/config/default

# Deploy a Valkey Cluster
kubectl apply -f https://raw.githubusercontent.com/chideat/valkey-operator/main/docs/examples/basic/cluster.yaml

# Watch until STATUS reaches Ready
kubectl get valkey valkey-cluster -w
```

---

## Supported Versions

| Valkey Version | Kubernetes             | Status    |
|----------------|------------------------|-----------|
| 7.2.x          | 1.34, 1.35, 1.36, 1.37 | Supported |
| 8.0.x          | 1.34, 1.35, 1.36, 1.37 | Supported |
| 8.1.x          | 1.34, 1.35, 1.36, 1.37 | Supported |
| 9.0.x          | 1.34, 1.35, 1.36, 1.37 | Supported |
| 9.1.x          | 1.34, 1.35, 1.36, 1.37 | Supported |
| 9.2.x          | 1.34, 1.35, 1.36, 1.37 | Supported |

The `v2.1.2` release candidate passed the end-to-end suite on Kubernetes `v1.37.0` (`kind`, `cert-manager` `v1.22.0`) for Valkey `7.2` to `9.1`, and on Kubernetes `v1.34.11`, `v1.35.8`, and `v1.36.4` for Valkey `9.1`. Valkey `9.2` support and auto-generated `default` / embedded Sentinel passwords are on `main` only (not in `v2.1.2`).

---

## Examples by Use Case

| Use Case | Example | Description |
|----------|---------|-------------|
| **Standalone / Replica** | [Valkey Standalone](examples/basic/standalone.yaml) | Single-node Valkey instance (`arch: replica`) |
| **Cluster** | [Valkey Cluster](examples/basic/cluster.yaml) | 3-shard Valkey Cluster (`arch: cluster`) |
| **High Availability** | [Valkey Failover](examples/basic/failover.yaml) | Sentinel-managed primary-replica HA (`arch: failover`) |
| **Standalone Sentinel** | [Standalone Sentinel](examples/basic/standalone-sentinel.yaml) | Dedicated Sentinel quorum (`kind: Sentinel`) |
| **Production Cluster** | [Production Cluster](examples/production/cluster.yaml) | Persistent storage, TLS, Prometheus exporter, anti-affinity, and tuning |
| **Production Failover** | [Production Failover](examples/production/failover.yaml) | Sentinel HA with persistent storage, RDB+AOF, TLS, and Prometheus exporter |
| **User Management** | [ACL Users](examples/users/acl-users.yaml) | Declarative `User` ACL roles and password Secrets |

Browse the full [Examples index](examples/README.md) for usage instructions.

---

## Documentation Directory

### Guides
- [Operator Overview](guides/operator-overview.md) — Architecture, reconciliation model, and supported versions
- [User Guide](guides/user-guide.md) — Installation, deployment, security, monitoring, `spec.overwrites`, and troubleshooting
- [Valkey Cluster on Kubernetes](guides/valkey-cluster-on-kubernetes.md) — Sharded Valkey Cluster walkthrough
- [Valkey Sentinel on Kubernetes](guides/valkey-sentinel-on-kubernetes.md) — Sentinel failover walkthrough
- [Best Practices](guides/best-practices.md) — Production sizing, persistence, security, HA, and operations
- [FAQ](faq.md) — Concise answers to common questions

### API Reference
- [API Overview](api/index.md) — All CRDs and API groups
- [Valkey API](api/rds-v1alpha1-valkey.md) — Unified `Valkey` resource (`rds.valkey.buf.red/v1alpha1`)
- [Sentinel API](api/v1alpha1-sentinel.md) — Standalone `Sentinel` resource (`valkey.buf.red/v1alpha1`)
- [User API](api/v1alpha1-user.md) — Declarative `User` ACL management (`valkey.buf.red/v1alpha1`)
- [Core Types](api/core-types.md) — Shared types (`Storage`, `InstanceAccess`, `Exporter`, `Overwrite`, etc.)

---

## Getting Help & License

- **Bug Reports & Feature Requests**: [GitHub Issues](https://github.com/chideat/valkey-operator/issues)
- **Contributing**: [CONTRIBUTING.md](https://github.com/chideat/valkey-operator/blob/main/CONTRIBUTING.md)
- **License**: [Apache License 2.0](https://github.com/chideat/valkey-operator/blob/main/LICENSE)
