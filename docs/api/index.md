# Valkey Operator API Reference

This section documents the Custom Resource Definitions (CRDs) provided by Valkey Operator. All resources are namespace-scoped.

## Overview

Valkey Operator defines five Custom Resource Definitions across two API groups:

- **[Valkey](./rds-v1alpha1-valkey.md)** (`rds.valkey.buf.red/v1alpha1`, short name `vk`) — Recommended unified resource for deploying `cluster`, `failover`, and `replica` instances.
- **[Sentinel](./v1alpha1-sentinel.md)** (`valkey.buf.red/v1alpha1`, short name `vks`) — Standalone Valkey Sentinel cluster.
- **[User](./v1alpha1-user.md)** (`valkey.buf.red/v1alpha1`, short name `vku`) — Declarative Valkey ACL user and password Secret management.
- **[Cluster](./v1alpha1-reference.md)** (`valkey.buf.red/v1alpha1`, short name `vkc`) — Operator-managed child resource for `Valkey` instances with `arch: cluster`.
- **[Failover](./v1alpha1-reference.md)** (`valkey.buf.red/v1alpha1`, short name `vkf`) — Operator-managed child resource for `Valkey` instances with `arch: failover` or `arch: replica`.

> **Note:** When admission webhooks are enabled (the default), `Cluster` and `Failover` resources cannot be created directly — the validating webhooks reject any `Cluster` or `Failover` without an `ownerReferences` entry of kind `Valkey`. Create a `Valkey` resource instead, and inspect the generated child `Cluster` or `Failover` with `kubectl get vkc` or `kubectl get vkf`.

## API Groups

### rds.valkey.buf.red/v1alpha1

High-level unified API (recommended entry point):

- `Valkey` — Unified resource supporting `cluster`, `failover`, and `replica` architectures, with admission defaulting and validation.

### valkey.buf.red/v1alpha1

Lower-level and supporting APIs:

- `Sentinel` — Standalone Sentinel cluster (can be created directly, or owned by `Failover`).
- `User` — Valkey ACL user management (can be created directly for an existing instance; the operator also auto-creates the internal `operator` user, and on `main` / releases after `v2.1.x` the `default` user).
- `Cluster` — Managed child resource created by `Valkey` (`arch: cluster`).
- `Failover` — Managed child resource created by `Valkey` (`arch: failover` or `arch: replica`).

## Core Types

See [Core Types API Reference](./core-types.md) for shared structures (`Arch`, `Storage`, `InstanceAccess`, `Exporter`, `ValkeyNode`, `AffinityPolicy`, `ValkeyModule`, and `Overwrite`) used across all CRDs.

## Quick Reference

| Kind | Plural | Short Name | API Version | Scope | Direct Creation | Description |
|------|--------|------------|-------------|-------|-----------------|-------------|
| [`Valkey`](./rds-v1alpha1-valkey.md) | `valkeys` | `vk` | `rds.valkey.buf.red/v1alpha1` | Namespaced | Yes (recommended) | Unified Valkey instance (`cluster`, `failover`, `replica`) |
| [`Sentinel`](./v1alpha1-sentinel.md) | `sentinels` | `vks` | `valkey.buf.red/v1alpha1` | Namespaced | Yes | Standalone Valkey Sentinel cluster |
| [`User`](./v1alpha1-user.md) | `users` | `vku` | `valkey.buf.red/v1alpha1` | Namespaced | Yes | Valkey ACL user and Secret management |
| [`Cluster`](./v1alpha1-reference.md) | `clusters` | `vkc` | `valkey.buf.red/v1alpha1` | Namespaced | No (owned by `Valkey`) | Operator-managed Valkey Cluster child resource |
| [`Failover`](./v1alpha1-reference.md) | `failovers` | `vkf` | `valkey.buf.red/v1alpha1` | Namespaced | No (owned by `Valkey`) | Operator-managed Failover/Replica child resource |

## Raw Go Package References

Generated directly from `go doc -all` for complete struct and marker definitions:

- [`api/rds/v1alpha1` (`rds.valkey.buf.red/v1alpha1`)](./rds-v1alpha1-reference.md)
- [`api/v1alpha1` (`valkey.buf.red/v1alpha1`)](./v1alpha1-reference.md)
- [`api/core`](./core-reference.md)
