# Operator Overview

## What is Valkey Operator?

Valkey Operator is a production-grade Kubernetes operator that automates the deployment, management, and operation of [Valkey](https://valkey.io/) instances in Kubernetes clusters. Valkey is an open source, high-performance key-value data store forked from Redis OSS 7.2.

## Key Features

### Multi-Architecture Support

A single `Valkey` custom resource (`rds.valkey.buf.red/v1alpha1`) deploys and manages all three data-plane architectures, while the `Sentinel` resource (`valkey.buf.red/v1alpha1`) runs standalone Sentinel deployments:

- **Cluster Mode (`arch: cluster`)**: Sharded Valkey Cluster across 16384 hash slots with automatic slot allocation, online rebalancing, and primary-replica failover per shard
- **Failover Mode (`arch: failover`)**: High-availability primary-replica topology monitored by embedded or external (`sentinelReference`) Valkey Sentinel nodes
- **Replica Mode (`arch: replica`)**: Standalone primary or primary-replica topology without Sentinel, with primary tracking managed by the operator
- **Standalone Sentinel (`kind: Sentinel`)**: Independent Sentinel instances for monitoring external or shared Valkey deployments

### Production-Ready Features

- **High Availability**: Automated failover, quorum management, primary handover on shutdown, and per-StatefulSet PodDisruptionBudgets
- **Online Scaling**: Online shard scale up/down with live slot migration in Cluster mode, and online replica scaling across all architectures
- **Version Upgrades**: Graceful rolling updates across supported Valkey releases with version-aware configuration rendering (downgrades are blocked by admission validation)
- **Persistent Storage**: Configurable PersistentVolumeClaims with automatic capacity sizing (2x memory limit when omitted) and optional `delete-pvc` cleanup finalizer
- **Security**: Built-in TLS via cert-manager, declarative ACL management (`User` CRD) with `password-sha256` support (and auto-generated `default` / embedded Sentinel passwords on `main` / releases after `v2.1.x`), and Pod Security Standards (`restricted`) container defaults
- **Networking**: `ClusterIP`, `NodePort` (with deterministic port assignment and conflict checks), and `LoadBalancer` services with IPv4/IPv6 support
- **Monitoring**: Built-in Prometheus exporter sidecar (`oliver006/redis_exporter`, enabled by default on port `9121`)
- **Customization**: Safe strategic merge patching of generated StatefulSets, PodDisruptionBudgets, and Services via `spec.overwrites`

### Kubernetes Native

- **Custom Resource Definitions (CRDs)**: Native Kubernetes APIs (`Valkey`, `Cluster`, `Failover`, `Sentinel`, `User`)
- **Controller & Actor Engine**: Declarative reconciliation driven by a rule-based operations engine and idempotent actors
- **RBAC Integration**: Automatic per-namespace ServiceAccount and RBAC wiring for pod helper containers
- **Service Discovery**: Automatic creation and lifecycle management of client, headless, readwrite/readonly, metrics, and per-pod Services
- **Resource Management**: Guaranteed QoS guidance, automatic `maxmemory` and `repl-backlog-size` calculation from container limits, plus `nodeSelector`, `tolerations`, and pod anti-affinity

## Architecture

### Operator Components

```
┌─────────────────────────────────────────────────────────────┐
│                    Kubernetes Cluster                      │
├─────────────────────────────────────────────────────────────┤
│  ┌─────────────────┐    ┌─────────────────┐                │
│  │  Valkey         │    │   Valkey        │                │
│  │  Operator       │    │   Resources     │                │
│  │  Controller     │    │                 │                │
│  │                 │    │ ┌─────────────┐ │                │
│  │ ┌─────────────┐ │    │ │   Valkey    │ │                │
│  │ │ Reconciler  │ │    │ │  (Cluster / │ │                │
│  │ │  & OpEngine │ │◄──►│ │  Failover)  │ │                │
│  │ └─────────────┘ │    │ │  Sentinel   │ │                │
│  │                 │    │ │    User     │ │                │
│  │                 │    │ └─────────────┘ │                │
│  └─────────────────┘    └─────────────────┘                │
└─────────────────────────────────────────────────────────────┘
```

### Controller Responsibilities

1. **Resource Management**: Creates and reconciles StatefulSets, Services, ConfigMaps, Secrets, PodDisruptionBudgets, and cert-manager Certificates
2. **Configuration Synchronization**: Validates `customConfigs` against the target Valkey version, applies mutable directives live via `CONFIG SET`, and rolls pods only for startup-only settings
3. **Health Monitoring**: Continuously checks cluster topology, slot health, replication links, and Sentinel quorum, triggering automated recovery when needed
4. **Scaling Operations**: Orchestrates horizontal scaling of cluster shards (including online slot migration) and shard replicas
5. **Version Management**: Orchestrates rolling upgrades across supported Valkey versions while keeping configuration compatible with the lowest running node version

## Supported Valkey Versions

| Valkey Version | Kubernetes Versions    | Status    |
|----------------|------------------------|-----------|
| 7.2.x          | 1.34, 1.35, 1.36, 1.37 | ✅ Stable  |
| 8.0.x          | 1.34, 1.35, 1.36, 1.37 | ✅ Stable  |
| 8.1.x          | 1.34, 1.35, 1.36, 1.37 | ✅ Stable  |
| 9.0.x          | 1.34, 1.35, 1.36, 1.37 | ✅ Stable  |
| 9.1.x          | 1.34, 1.35, 1.36, 1.37 | ✅ Stable  |
| 9.2.x          | 1.34, 1.35, 1.36, 1.37 | ✅ Stable  |

The v2.1.2 release candidate passed the end-to-end suite on Kubernetes v1.37.0 (kind, cert-manager v1.22.0) for Valkey 7.2 to 9.1, and on Kubernetes v1.34.11, v1.35.8 and v1.36.4 for Valkey 9.1. Valkey 9.2 support and auto-generated `default` / embedded Sentinel passwords are on `main` only (not in `v2.1.2`).

## Use Cases

### Development and Testing
- Quick setup of Valkey instances for application development
- Ephemeral instances backed by `emptyDir` when `spec.storage` is omitted
- Multiple isolated instances across namespaces

### Production Workloads
- High-availability data stores with Sentinel failover or Cluster sharding
- Distributed caching layers with consistent hash-slot partitioning
- Session stores for web applications
- Message queues and pub/sub systems

### Multi-tenant Environments
- Dedicated Valkey instances per tenant or namespace
- Per-instance ResourceQuotas, ACL `User` isolation, and TLS encryption
- Network isolation when paired with Kubernetes NetworkPolicies

## Comparison with Alternatives

### vs. Helm Charts
- **Operator**: Continuous reconciliation, automated failover/rebalancing, self-healing, live config updates
- **Helm**: One-time templating and deployment, manual day-2 operations

### vs. Managed Services
- **Operator**: Full control over configuration and topology, Kubernetes-native, no cloud vendor lock-in
- **Managed**: Less control, vendor lock-in, typically higher ongoing cost

### vs. Manual Deployment
- **Operator**: Automated, repeatable, built-in operational safeguards (handover, quorum checks, config validation)
- **Manual**: Error-prone, time-consuming, requires deep operational maintenance

## Getting Started

### Quick Installation

Install the operator with Helm (requires [cert-manager](https://cert-manager.io/docs/installation/) for admission webhook TLS; see the [User Guide](user-guide.md#installing-the-operator) for Kustomize and custom Helm options):

```bash
# Install the operator via Helm
helm install valkey-operator oci://ghcr.io/chideat/charts/valkey-operator \
  --namespace valkey-system --create-namespace

# Deploy a 3-shard Valkey Cluster (1 primary + 1 replica per shard)
# Requires at least 2 schedulable nodes; set replicasOfShard: 1 on a single-node cluster.
cat <<EOF | kubectl apply -f -
apiVersion: rds.valkey.buf.red/v1alpha1
kind: Valkey
metadata:
  name: quickstart
  namespace: default
spec:
  arch: cluster
  version: "9.1"
  replicas:
    shards: 3
    replicasOfShard: 2
  resources:
    requests:
      memory: "512Mi"
      cpu: "500m"
    limits:
      memory: "512Mi"
      cpu: "500m"
EOF

# Check status
kubectl get valkey quickstart -w
```

### Next Steps

1. Read the [User Guide](user-guide.md) for installation, configuration, monitoring, security, and `spec.overwrites`
2. Follow [Deploy Valkey Cluster on Kubernetes](valkey-cluster-on-kubernetes.md) or [Deploy Valkey Sentinel on Kubernetes](valkey-sentinel-on-kubernetes.md)
3. Review [Best Practices](best-practices.md) for production deployments
4. Explore the [API Reference](../api/index.md), [Examples](../examples/README.md), and [FAQ](../faq.md)

## Community and Support

- **GitHub Repository**: [chideat/valkey-operator](https://github.com/chideat/valkey-operator)
- **Issues and Bug Reports**: [GitHub Issues](https://github.com/chideat/valkey-operator/issues)
- **Contributing**: See [CONTRIBUTING.md](https://github.com/chideat/valkey-operator/blob/main/CONTRIBUTING.md)
- **License**: [Apache 2.0](https://github.com/chideat/valkey-operator/blob/main/LICENSE)
