# Valkey Operator

[![Coverage Status](https://coveralls.io/repos/github/chideat/valkey-operator/badge.svg?branch=main)](https://coveralls.io/repos/github/chideat/valkey-operator?branch=main)
[![Go Report Card](https://goreportcard.com/badge/github.com/chideat/valkey-operator)](https://goreportcard.com/report/github.com/chideat/valkey-operator)
[![Artifact Hub](https://img.shields.io/endpoint?url=https://artifacthub.io/badge/repository/chideat)](https://artifacthub.io/packages/helm/chideat/valkey-operator)

**Valkey Operator** is a production-ready Kubernetes operator for [Valkey](https://valkey.io/). From a single declarative `Valkey` custom resource, it deploys and manages **Valkey Cluster**, **Valkey Sentinel (failover)**, and **standalone / primary-replica** instances — automating online slot rebalancing, data-safe rolling upgrades, declarative ACLs, TLS via cert-manager, Prometheus observability, and safe resource customization.

> **Project note:** Valkey Operator (`chideat/valkey-operator`) is an independent open-source project under the Apache 2.0 license using the `rds.valkey.buf.red` and `valkey.buf.red` API groups. It is separate from the Valkey project's own operator, [valkey-io/valkey-operator](https://github.com/valkey-io/valkey-operator).

**Documentation:** <https://chideat.github.io/valkey-operator/> · [Why Valkey Operator](#why-valkey-operator) · [Choosing an Architecture](#choosing-an-architecture) · [Quickstart](#quickstart) · [Documentation and Navigation](#documentation-and-navigation)

---

## Why Valkey Operator

- **One Unified CRD for Every Topology**: Manage `cluster` (sharded), `failover` (Sentinel HA), and `replica` (standalone / primary-replica) through a single `Valkey` (`rds.valkey.buf.red/v1alpha1`) custom resource, paired with declarative `User` and standalone `Sentinel` CRDs (`valkey.buf.red/v1alpha1`).
- **Deterministic Rule-Engine & Actor Reconciliation**: A rule engine inspects live cluster, Sentinel, and pod state and dispatches idempotent operational actors (`EnsureResource`, `UpdateConfig`, `UpdateAccount`, `JoinNode`, `EnsureSlots`, `Rebalance`, `HealPod`, `HealMonitor`, `PatchLabels`) to converge reliably from partial failures and wedged rollouts.
- **Zero-Downtime Online Cluster Scaling & Slot Rebalancing**: Add or remove shards online while clients stay connected. The operator coordinates `IMPORTING`/`MIGRATING` slot states while an in-pod `agent` sidecar migrates keys (`MIGRATE ... REPLACE AUTH2`), broadcasts slot ownership, syncs `nodes.conf` to per-pod ConfigMaps, resumes cleanly across pod restarts, and refuses to rebalance a partitioned cluster.
- **Data-Safe Rolling Upgrades & Primary Handover**: Updating `spec.version` rolls pods forward while rendering configuration compatible with the lowest running version during the rollout. `preStop` hooks execute controlled primary handover (`CLUSTER FAILOVER` / `SENTINEL FAILOVER`), wait for an online replica before handing over a primary that holds the only copy of data, and use `SHUTDOWN NOSAVE` when a node is empty to avoid overwriting `dump.rdb`. Startup and recovery guards prevent an empty node from being promoted over a peer with data.
- **Hardened Sentinel Lifecycle**: Supports both embedded Sentinel (with automatic password generation on `main` / releases after `v2.1.x` and quorum calculated over all configured sentinels) and external Sentinel via `sentinelReference`. Handles Sentinel split-brain convergence, redacts `auth-pass` from logs, and supports zero-downtime Sentinel password rotation via dual-password fallback.
- **Per-Version Config Validation & Smart Live Reload**: Admission webhooks validate `customConfigs` against per-version Valkey configuration tables (`7.2`–`9.2`) and reject unsupported version downgrades. Mutable parameters apply live via `CONFIG SET` (and reset to exact per-version defaults when removed), triggering rolling restarts only for startup-only directives.
- **Security by Default**: Runs Valkey pods under Kubernetes `restricted` Pod Security Standards (`runAsNonRoot`, `readOnlyRootFilesystem`, dropped `ALL` capabilities, `RuntimeDefault` seccomp). Automatically generates strong passwords for internal `operator` accounts (plus `default` user accounts on `main` / releases after `v2.1.x`), supports declarative `User` ACLs (including SHA-256 hashed secrets and multi-Secret zero-downtime password rotation), and automates end-to-end TLS via [cert-manager](https://cert-manager.io/).
- **Safe `spec.overwrites` Escape Hatch**: Customize generated `StatefulSet`, `PodDisruptionBudget`, and `Service` objects via strategic merge patches without forking the operator. Strict decoding plus admission and runtime guardrails prevent modifying operator-managed fields.
- **Flexible External Access & Built-In Observability**: Supports `ClusterIP`, `NodePort` (including deterministic explicit port/range assignment with cluster-wide conflict validation), and `LoadBalancer` access with automatic node address announcement, IPv4/IPv6 family selection, a built-in Prometheus `redis_exporter` sidecar (`:9121/metrics`) on Valkey pods, and automatic `PodDisruptionBudget`s.
- **Verified E2E Matrix**: Continuously tested end-to-end across Valkey `7.2`–`9.2` and Kubernetes `1.34`–`1.37` over both `ClusterIP` and `NodePort` access modes.

---

## Core Features

### Architecture & High Availability
- Unified `Valkey` CRD supporting `cluster` (`3`–`128` shards, `1`–`5` pods per shard), `failover` (Sentinel HA, embedded or external via `sentinelReference`), and `replica` (primary with optional replicas, no Sentinel).
- Standalone `Sentinel` CRD for monitoring external Valkey deployments.
- Dynamic pod role labels (`valkey.buf.red/role=master|replica`) backing dedicated `readwrite` and `readonly` Services in `failover` and `replica` modes.
- Automatic per-StatefulSet `PodDisruptionBudget`s and pod anti-affinity (`AntiAffinityInShard`, `AntiAffinity`, `SoftAntiAffinity` for clusters; hard hostname anti-affinity or `customAffinity` for failover/replica).

### Day-2 Operations
- Online Cluster shard scaling (add/remove shards with live 16,384-slot migration) and replica count scaling (`replicasOfShard`).
- Graceful Valkey version upgrades by updating `spec.version` (downgrades blocked at admission).
- Live `customConfigs` updates via `CONFIG SET` with per-version directive validation and automatic restart only for startup-only settings.
- Automatic `maxmemory`, `repl-backlog-size`, and default persistence settings derived from container memory limits.
- Instance pause and resume via pod annotation (`buf.red/pause-timestamp`).
- Custom Valkey module loading (`spec.modules`).

### Security & Access Control
- Automatic credential generation for the internal `operator` user, plus auto-generated `default` user and embedded Sentinel credentials on new instances (`main` / releases after `v2.1.x`).
- Declarative `User` CRD for Valkey ACLs (including database-scoped `db=` rules on Valkey `9.1+` and `@pathhash` on `9.2+`), `password-sha256` secrets (no plaintext in etcd), and multi-Secret zero-downtime password rotation.
- End-to-end TLS via cert-manager (`ClusterIssuer` or `Issuer`) covering client traffic, replication, cluster bus, embedded Sentinel, and exporter.
- Non-root, read-only root filesystem container defaults aligned with Kubernetes `restricted` Pod Security Standards.

### Networking & Observability
- `ClusterIP`, `NodePort` (with optional explicit `ports` allocation and cluster-wide conflict checking), and `LoadBalancer` service types with automatic client-reachable address announcement.
- IPv4 and IPv6 networking (`ipFamilyPrefer`) with automatic cluster IP-family detection.
- Built-in Prometheus `redis_exporter` sidecar (`:9121/metrics`, enabled by default on Valkey data pods; opt out with `spec.exporter.disable: true`), plus optional operator `ServiceMonitor` in the Helm chart.

### Storage & Production Controls
- Persistent storage via PVCs (`spec.storage`) with automatic capacity defaulting to `2x` memory limit when `storageClassName` is set, or ephemeral `emptyDir` when omitted.
- Full scheduling and pod controls: `nodeSelector`, `tolerations`, `podAnnotations`, `securityContext`, and per-container resource requests/limits.
- `spec.overwrites` (and `spec.sentinel.overwrites`) for patching generated `StatefulSet`, `PodDisruptionBudget`, and `Service` objects safely.
- Private registry and air-gapped image customization (`operatorConfig.defaultRegistry`, `valkeyImageName`, `valkeyVersionMap`, `defaultExporterImageName`).

---

## Choosing an Architecture

Use the table below to pick the right deployment topology:

| Architecture | Resource & `spec.arch` | When to Choose | Topology & HA | Guide & Examples |
|---|---|---|---|---|
| **Valkey Cluster** | `Valkey` (`arch: cluster`) | Dataset exceeds a single node's memory, or workload needs horizontal write scaling across shards | 16,384 hash slots across `3`–`128` shards; `1`–`5` pods per shard; online slot rebalancing & per-shard automatic failover | [Cluster Guide](./docs/guides/valkey-cluster-on-kubernetes.md) · [Basic](./docs/examples/basic/cluster.yaml) · [Production](./docs/examples/production/cluster.yaml) |
| **Valkey Sentinel (Failover)** | `Valkey` (`arch: failover`) | Dataset fits on one primary, and you need automatic HA failover without cluster key-hashing constraints | 1 primary + up to 4 replicas (`replicasOfShard: 1–5`); embedded or external Sentinel quorum; `readwrite` & `readonly` Services | [Sentinel Guide](./docs/guides/valkey-sentinel-on-kubernetes.md) · [Basic](./docs/examples/basic/failover.yaml) · [Production](./docs/examples/production/failover.yaml) |
| **Standalone / Replica** | `Valkey` (`arch: replica`) | Development, testing, ephemeral caches, or workloads that do not require automatic failover | 1 primary + optional replicas (`replicasOfShard: 1–5`); no Sentinel pods | [User Guide](./docs/guides/user-guide.md) · [Basic](./docs/examples/basic/standalone.yaml) |
| **Standalone Sentinel** | `Sentinel` (`valkey.buf.red/v1alpha1`) | Shared or dedicated Sentinel quorum monitoring external Valkey instances | Odd number of Sentinel pods (`replicas >= 3`) | [Sentinel API](./docs/api/v1alpha1-sentinel.md) · [Basic](./docs/examples/basic/standalone-sentinel.yaml) |

> **Note:** `spec.replicas.replicasOfShard` counts **total pods per shard, including the primary** (`1` = primary only; `2` = 1 primary + 1 replica; `3` = 1 primary + 2 replicas). Create `Valkey` resources for all three data architectures — when admission webhooks are enabled, direct creation of low-level `Cluster` and `Failover` resources is blocked.

---

## Quickstart

### Prerequisites

- Kubernetes `1.34`–`1.37` with `kubectl` configured
- Helm `3.8+` (for OCI chart installation)
- [cert-manager](https://cert-manager.io/docs/installation/) installed (used by default to issue admission webhook TLS certificates)

### 1. Install the Operator

#### Using Helm (Recommended)

```bash
# Install Valkey Operator (verifies cert-manager CRDs before installing)
helm install valkey-operator oci://ghcr.io/chideat/charts/valkey-operator \
  --namespace valkey-system --create-namespace

# Wait for the operator Deployment to be ready
kubectl -n valkey-system rollout status deployment/valkey-operator
```

> **Release scope:** The OCI chart installs the latest stable release (`v2.1.2`). To test unreleased `main` features (Valkey `9.2`, auto-generated `default` and embedded Sentinel passwords), install from a local checkout with `helm install valkey-operator ./charts/valkey-operator --namespace valkey-system --create-namespace` (or use Kustomize `config/default` below, which tracks `:latest`).
>
> **Customizing TLS or offline rendering:** To manage webhook certificates without cert-manager, pass `--set certManager.enabled=false --set webhook.caBundle=<base64-ca-pem>` and supply the webhook TLS Secret. For `helm template` without a live cluster, pass `--set certManager.preflightCheck.enabled=false`. See [Installing the Operator](./docs/guides/user-guide.md#installing-the-operator) for all Helm values and upgrade notes.

#### Using Kustomize

```bash
# Requires cert-manager to be installed in the cluster
kubectl apply -k https://github.com/chideat/valkey-operator/config/default
```

> For pinned release versions and configurable defaults, Helm is recommended.

### 2. Deploy a Valkey Cluster

```bash
# Deploy a 3-shard Valkey Cluster (1 primary + 1 replica per shard; requires >= 2 schedulable nodes).
# On a single-node test cluster, try basic/standalone.yaml instead.
kubectl apply -f https://raw.githubusercontent.com/chideat/valkey-operator/main/docs/examples/basic/cluster.yaml

# Wait until STATUS reaches Ready
kubectl get valkey valkey-cluster -w
```

### 3. Connect and Verify

Connect from an ephemeral client pod and verify cluster health (works on both `v2.1.x` and `main` / releases after `v2.1.x`):

```bash
# On main and releases after v2.1.x, the operator auto-generates a password for the
# default user. On v2.1.x, this Secret does not exist and default connects without a password.
PASSWORD=$(kubectl get secret cluster-acl-valkey-cluster-default-secret \
  -o jsonpath='{.data.password}' --ignore-not-found | base64 -d)

kubectl run valkey-client --rm -i --restart=Never --image=valkey/valkey:9.1 \
  --env PASSWORD="$PASSWORD" -- sh -c '
  if [ -n "$PASSWORD" ]; then
    valkey-cli -c -h valkey-cluster -a "$PASSWORD" --no-auth-warning CLUSTER INFO
  else
    valkey-cli -c -h valkey-cluster CLUSTER INFO
  fi'
```

### Next Steps

- **Deploy Sentinel HA instead?** Follow [Valkey Sentinel on Kubernetes](./docs/guides/valkey-sentinel-on-kubernetes.md).
- **Add ACL users & rotate passwords:** See the [User API](./docs/api/v1alpha1-user.md) and [ACL Users Example](./docs/examples/users/acl-users.yaml).
- **Enable TLS encryption:** Follow [Secure Valkey Cluster with TLS and ACL](./docs/guides/user-guide.md#secure-valkey-cluster-with-tls-and-acl).
- **Prepare for production:** Review [Best Practices](./docs/guides/best-practices.md) and the [Production Cluster](./docs/examples/production/cluster.yaml) or [Production Failover](./docs/examples/production/failover.yaml) examples.

---

## Supported Versions

| Valkey Version | Kubernetes Versions    | Status |
|----------------|------------------------|--------|
| 7.2.x          | 1.34, 1.35, 1.36, 1.37 | Stable |
| 8.0.x          | 1.34, 1.35, 1.36, 1.37 | Stable |
| 8.1.x          | 1.34, 1.35, 1.36, 1.37 | Stable |
| 9.0.x          | 1.34, 1.35, 1.36, 1.37 | Stable |
| 9.1.x          | 1.34, 1.35, 1.36, 1.37 | Stable |
| 9.2.x          | 1.34, 1.35, 1.36, 1.37 | Stable |

The `v2.1.2` release candidate passed the end-to-end suite on Kubernetes `v1.37.0` (`kind`, `cert-manager` `v1.22.0`) for Valkey `7.2` to `9.1`, and on Kubernetes `v1.34.11`, `v1.35.8`, and `v1.36.4` for Valkey `9.1`. Valkey `9.2` support and auto-generated `default` / embedded Sentinel passwords are on `main` only (not in `v2.1.2`).

---

## Documentation and Navigation

Full documentation is published at <https://chideat.github.io/valkey-operator/> from the [`./docs/`](./docs/) directory. Pick the path that matches your goal:

### New to Valkey Operator
- **[Operator Overview](./docs/guides/operator-overview.md)** — Core concepts, controller architecture, and supported versions
- **[User Guide](./docs/guides/user-guide.md)** — Complete installation, deployment, passwords, monitoring, and troubleshooting guide
- **[FAQ](./docs/faq.md)** — Quick answers on architectures, `replicasOfShard`, passwords, TLS, scaling, and client compatibility

### Deploying by Architecture
- **[Valkey Cluster on Kubernetes](./docs/guides/valkey-cluster-on-kubernetes.md)** — Sharded Valkey Cluster setup, cluster-aware clients, online shard scaling, and upgrades
- **[Valkey Sentinel on Kubernetes](./docs/guides/valkey-sentinel-on-kubernetes.md)** — Primary-replica HA with Valkey Sentinel, Service routing, and failover testing

### Production & Day-2 Operations
- **[Best Practices](./docs/guides/best-practices.md)** — Sizing, persistence, security hardening, HA placement, alerting, and operational runbooks
- **[Customizing Generated Resources](./docs/guides/user-guide.md#customizing-generated-resources)** — Patching StatefulSets, PodDisruptionBudgets, and Services with `spec.overwrites`
- **[Security & Passwords](./docs/guides/user-guide.md#security)** — Auto-generated credentials, SHA-256 hashed secrets, Sentinel password rotation, and database-scoped ACLs
- **[Monitoring](./docs/guides/user-guide.md#monitoring)** — Built-in `redis_exporter` metrics and Prometheus `ServiceMonitor` setup

### API Reference & Examples
- **[API Reference Overview](./docs/api/index.md)** — All CRDs and API groups (`rds.valkey.buf.red/v1alpha1` and `valkey.buf.red/v1alpha1`)
  - [`Valkey` API](./docs/api/rds-v1alpha1-valkey.md) · [`Sentinel` API](./docs/api/v1alpha1-sentinel.md) · [`User` API](./docs/api/v1alpha1-user.md) · [Core Types](./docs/api/core-types.md)
- **[Examples](./docs/examples/README.md)** — Ready-to-use YAML manifests (`basic/`, `production/`, `users/`), plus raw CRD samples in [`config/samples/`](./config/samples/)

---

## Contributing

Contributions are welcome via GitHub pull requests. Before starting work, please comment on an [existing issue](https://github.com/chideat/valkey-operator/issues) or open a new one. See [CONTRIBUTING.md](./CONTRIBUTING.md) for local build, test, and PR guidelines.

## Releasing

Pushing a semantic version tag (`vX.Y.Z`) runs [`.github/workflows/release-pipeline.yaml`](./.github/workflows/release-pipeline.yaml), which builds and pushes multi-architecture (`linux/amd64`, `linux/arm64`) operator images to Docker Hub and GHCR, updates `Chart.yaml` on the corresponding `release-X.Y` branch, publishes the Helm chart and Artifact Hub metadata to `oci://ghcr.io/chideat/charts/valkey-operator` via [`.github/workflows/chart-release.yaml`](./.github/workflows/chart-release.yaml), and creates a GitHub Release with generated release notes.

## License

Valkey Operator is licensed under the [Apache License 2.0](./LICENSE).
