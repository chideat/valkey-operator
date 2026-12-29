---
title: Valkey Operator FAQ
description: Answers about Valkey Operator, the Kubernetes operator for Valkey Cluster and Valkey Sentinel - architectures, versions, installation, passwords, TLS, scaling and upgrades.
---

# Frequently Asked Questions

## What is Valkey Operator?

Valkey Operator is a Kubernetes operator for [Valkey](https://valkey.io/), the open source key-value data store forked from Redis OSS 7.2. You describe an instance in one `Valkey` custom resource, and the operator creates the pods, Services and configuration, forms the cluster or the Sentinel group, and keeps the instance in the state you asked for: it scales, upgrades and recovers it. It is written in Go and licensed under Apache 2.0.

## Is it the same project as valkey-io/valkey-operator?

No. Valkey Operator ([chideat/valkey-operator](https://github.com/chideat/valkey-operator)) is an independent project with its own API groups, `rds.valkey.buf.red` and `valkey.buf.red`. The Valkey project has a separate operator, [valkey-io/valkey-operator](https://github.com/valkey-io/valkey-operator), whose custom resources are in the `valkey.io` domain. The two are developed separately, and an instance of one cannot be managed by the other.

## Which Valkey architectures does it support?

| `spec.arch` | What runs |
|---|---|
| `cluster` | Valkey Cluster: the 16384 hash slots split over shards, each shard a primary with replicas. See [Valkey Cluster on Kubernetes](guides/valkey-cluster-on-kubernetes.md). |
| `failover` | A primary with replicas, kept available by embedded or external (`sentinelReference`) Valkey Sentinel. See [Valkey Sentinel on Kubernetes](guides/valkey-sentinel-on-kubernetes.md). |
| `replica` | A primary with optional replicas and no Sentinel (the operator tracks the primary in a ConfigMap). |

The [`Sentinel`](api/v1alpha1-sentinel.md) resource also runs Sentinel nodes on their own, to watch Valkey instances outside the operator or share Sentinel nodes across failover instances.

## Should I create `Cluster` or `Failover` resources directly?

No. Use [`Valkey`](api/rds-v1alpha1-valkey.md) (`rds.valkey.buf.red/v1alpha1`) for cluster, failover, and replica deployments. When admission webhooks are enabled, direct creation of `Cluster` and `Failover` resources (`valkey.buf.red/v1alpha1`) without a `Valkey` owner reference is rejected. Create `Sentinel` and `User` resources directly when you need standalone Sentinel nodes or custom ACL users.

## Which Valkey and Kubernetes versions are supported?

Valkey 7.2, 8.0, 8.1, 9.0, 9.1 and 9.2, on Kubernetes 1.34, 1.35, 1.36 and 1.37. The table, and what each release was tested on, is in the [Operator Overview](guides/operator-overview.md#supported-valkey-versions).

## How do I install it?

With Helm, from the chart at `oci://ghcr.io/chideat/charts/valkey-operator`, or with Kustomize; see [Installing the Operator](guides/user-guide.md#installing-the-operator).

```bash
helm install valkey-operator oci://ghcr.io/chideat/charts/valkey-operator \
  --namespace valkey-system --create-namespace
```

The admission webhooks need [cert-manager](https://cert-manager.io/) for their certificates by default; without cert-manager, supply your own CA bundle (`webhook.caBundle`) and TLS secret with `--set certManager.enabled=false`.

## What does `replicasOfShard` count?

The pods in each shard, the primary included (valid range: `1` to `5`). `replicasOfShard: 2` is one primary and one replica; `replicasOfShard: 1` is a primary alone.

## Does it set a password?

On `main` and releases after `v2.1.x`, yes, for new instances: the operator generates a password for the `default` user and, for `arch: failover` with embedded Sentinel, one for the Sentinel nodes, and keeps them in Secrets. On `v2.1.x`, new instances do not generate `default` or Sentinel passwords automatically and connect without a password unless configured via a `User` CR or `spec.sentinel.access.defaultPasswordSecret`. See [Passwords](guides/user-guide.md#passwords).

## How do I change a password?

The two kinds are changed in different ways. For the `default` user and any other `User`, write the new `password` (or `password-sha256` hash) into its Secret, or list a second Secret in the `User` to rotate it without downtime. For the Sentinel nodes, name another Secret in `spec.sentinel.access.defaultPasswordSecret`, and do not write into the Secret in use: the operator then restarts the pods of the instance one at a time. See [Passwords](guides/user-guide.md#passwords), and [The sentinel nodes](guides/user-guide.md#the-sentinel-nodes) for what to look out for during that restart.

## Does it support ACL users and TLS?

Yes. Each Valkey ACL user is a `User` resource, with its password (plaintext `password` or hashed `password-sha256`) in a Secret and its ACL rules in the resource — including database-scoped rules (`db=`, `resetdbs`) on Valkey 9.1+ and the `pathhash` category on Valkey 9.2+; see the [User API](api/v1alpha1-user.md). TLS is turned on with `spec.access.enableTLS`, with certificates from a cert-manager issuer named in `spec.access.certIssuer`; see the [TLS and ACL example](guides/user-guide.md#secure-valkey-cluster-with-tls-and-acl).

## Can I scale and upgrade without downtime?

Shards and replicas are added and removed online: in a Valkey Cluster the operator moves the hash slots while clients keep working. A version upgrade is a change of `spec.version`, and the operator rolls the pods over to it with graceful primary handover. Version downgrades are not supported and are rejected by the admission webhook; recreate the instance to downgrade.

## How do clients outside Kubernetes connect?

Set `spec.access.serviceType` to `NodePort` (optionally with explicit ports in `spec.access.ports`) or `LoadBalancer`. The nodes then announce addresses that clients outside the cluster can reach, which Valkey Cluster and Sentinel clients need, since they connect to each node directly. For dual-stack clusters, `spec.access.ipFamilyPrefer` selects `IPv4` or `IPv6`.

## Can I change what the operator generates?

Yes. The StatefulSets, PodDisruptionBudgets and Services it generates can be patched through `spec.overwrites` (and `spec.sentinel.overwrites` for embedded Sentinel); see [Customizing Generated Resources](guides/user-guide.md#customizing-generated-resources).

## Does it work with Redis clients?

Valkey speaks the same protocol as Redis OSS 7.2, so Redis clients and tools connect to it unchanged, including clients for Valkey Cluster and Sentinel.

## How do I monitor it?

By default, each Valkey data pod runs a Prometheus exporter sidecar (`oliver006/redis_exporter` on port `9121` at `/metrics`, emitting `redis_*` metrics), exposed on the `metrics` Service port for Prometheus or a `ServiceMonitor` to scrape. Set `spec.exporter.disable: true` to turn it off; see [Monitoring](guides/user-guide.md#monitoring).

## Does Valkey Operator include built-in backup and restore?

No. Valkey Operator does not provide a dedicated backup or restore CRD. Configure Valkey's RDB and AOF persistence through `spec.customConfigs` with persistent `spec.storage`, and handle off-cluster backups with Kubernetes `VolumeSnapshot`s or external tools; see [Backup and Recovery](guides/best-practices.md#backup-and-recovery).
