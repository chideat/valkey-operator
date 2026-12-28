# Valkey Operator

Valkey Operator is a Kubernetes operator for [Valkey](https://valkey.io/). It deploys and manages Valkey Cluster, Valkey Sentinel (failover) and replica instances from a single `Valkey` custom resource, and keeps them running: ACL users, TLS, online scaling and graceful version upgrades.

It is an independent open source project under the Apache 2.0 license, separate from the Valkey project's own operator, [valkey-io/valkey-operator](https://github.com/valkey-io/valkey-operator).

## Quick Start

1. **[Operator Overview](./guides/operator-overview.md)** - Understanding Valkey Operator architecture and capabilities
2. **[User Guide](./guides/user-guide.md)** - Complete installation and usage guide
3. **[Examples](./examples/README.md)** - Ready-to-use configuration examples
4. **[FAQ](./faq.md)** - Short answers to common questions

## How-to Guides

- **[Valkey Sentinel on Kubernetes](./guides/valkey-sentinel-on-kubernetes.md)** - A primary with replicas, kept available by Valkey Sentinel
- **[Valkey Cluster on Kubernetes](./guides/valkey-cluster-on-kubernetes.md)** - A sharded Valkey Cluster, scaled online

## API Reference

- **[API Overview](./api/index.md)** - Complete API reference overview
- **[Sentinel API](./api/v1alpha1-sentinel.md)** - Standalone sentinel configuration
- **[User API](./api/v1alpha1-user.md)** - User and ACL management
- **[Core Types](./api/core-types.md)** - Shared types and structures

## Unified Valkey Resource

Valkey Operator uses a unified `Valkey` resource to manage all deployment architectures. You can specify the desired architecture using the `arch` field.

- `arch: replica` - Standalone Valkey instance.
- `arch: cluster` - Valkey cluster with automatic sharding.
- `arch: failover` - High-availability setup with Sentinel.

Here is an example of a Valkey cluster:
```yaml
apiVersion: rds.valkey.buf.red/v1alpha1
kind: Valkey
metadata:
  name: my-valkey-cluster
spec:
  arch: cluster
  version: "8.0"
  replicas:
    shards: 3
    replicasOfShard: 1
```

## Features

- ✅ **Unified API** - Manage all Valkey architectures with a single CRD.
- ✅ **Multi-Architecture Support** - `replica`, `cluster`, and `failover` modes.
- ✅ **High Availability** - Automatic failover and recovery.
- ✅ **Horizontal Scaling** - Online scale up/down operations.
- ✅ **Version Upgrades** - Graceful rolling updates.
- ✅ **Persistent Storage** - Configurable storage with retention.
- ✅ **Security** - TLS encryption and ACL support.
- ✅ **Monitoring** - Built-in Prometheus exporter.
- ✅ **IPv4/IPv6** - Dual-stack networking support.
- ✅ **Node Scheduling** - Affinity, tolerations, node selectors.

## Supported Versions

| Valkey Version | Kubernetes             | Status      |
|----------------|------------------------|-------------|
| 7.2.x          | 1.34, 1.35, 1.36, 1.37 | ✅ Supported |
| 8.0.x          | 1.34, 1.35, 1.36, 1.37 | ✅ Supported |
| 8.1.x          | 1.34, 1.35, 1.36, 1.37 | ✅ Supported |
| 9.0.x          | 1.34, 1.35, 1.36, 1.37 | ✅ Supported |
| 9.1.x          | 1.34, 1.35, 1.36, 1.37 | ✅ Supported |
| 9.2.x          | 1.34, 1.35, 1.36, 1.37 | ✅ Supported |

The v2.1.2 release candidate passed the end-to-end suite on Kubernetes v1.37.0 (kind, cert-manager v1.22.0) for Valkey 7.2 to 9.1, and on Kubernetes v1.34.11, v1.35.8 and v1.36.4 for Valkey 9.1. Valkey 9.2 support is on main only (not in v2.1.2).

## Examples by Use Case

| Use Case | Example | Description |
|----------|---------|-------------|
| **Standalone** | [Valkey Standalone](./examples/basic/standalone.yaml) | Basic standalone Valkey instance |
| **Cluster** | [Valkey Cluster](./examples/basic/cluster.yaml) | Valkey cluster with sharding |
| **High Availability** | [Valkey Failover](./examples/basic/failover.yaml) | Sentinel-based failover |
| **User Management** | [ACL Users](./examples/users/acl-users.yaml) | User and ACL configuration |
| **Monitoring** | [Production Cluster](./examples/production/cluster.yaml) | Prometheus exporter, storage and anti-affinity |

## Quick Installation

### Using Helm (Recommended)

```bash
# Install the operator (cert-manager integration is enabled by default)
# Requires cert-manager: https://cert-manager.io/docs/installation/
helm install valkey-operator oci://ghcr.io/chideat/charts/valkey-operator \
  --namespace valkey-system --create-namespace

# Deploy a standalone Valkey instance
kubectl apply -f docs/examples/basic/standalone.yaml

# Check status
kubectl get valkey valkey-standalone -w
```

> Requires [cert-manager](https://cert-manager.io/docs/installation/) (enabled by default). Alternatively, disable webhooks: `--set webhook.enabled=false`

### Using Kustomize

```bash
# Install the operator
kubectl apply -k https://github.com/chideat/valkey-operator/config/default

# Deploy a standalone Valkey instance
kubectl apply -f docs/examples/basic/standalone.yaml

# Check status
kubectl get valkey valkey-standalone -w
```

## Getting Help

- 📖 **Documentation**: You're reading it!
- 🐛 **Bug Reports**: [GitHub Issues](https://github.com/chideat/valkey-operator/issues)
- 💡 **Feature Requests**: [GitHub Issues](https://github.com/chideat/valkey-operator/issues)
- 🤝 **Contributing**: [CONTRIBUTING.md](https://github.com/chideat/valkey-operator/blob/main/CONTRIBUTING.md)

## License

Valkey Operator is licensed under the [Apache 2.0 License](https://github.com/chideat/valkey-operator/blob/main/LICENSE).