---
title: Deploy Valkey Sentinel on Kubernetes
description: Run a Valkey primary with replicas and Valkey Sentinel on Kubernetes with Valkey Operator, connect through Sentinel and test a failover.
---

# Deploy Valkey Sentinel on Kubernetes

Valkey Sentinel keeps a Valkey primary available. The Sentinel nodes watch the primary and its replicas. When the primary stops answering and enough of them agree on it, they promote a replica and give clients the new primary's address.

Valkey Operator runs the whole setup from one `Valkey` resource with `arch: failover`: the data pods, the Sentinel pods and the Services that clients use.

## Before you start

- A Kubernetes cluster, version 1.34 or later, with at least three schedulable nodes. By default the operator puts each data pod on a different node, and each Sentinel pod as well.
- Valkey Operator installed; see [Installing the Operator](user-guide.md#installing-the-operator).

## Create the instance

Save the manifest below as `valkey-sentinel.yaml`:

```yaml
apiVersion: rds.valkey.buf.red/v1alpha1
kind: Valkey
metadata:
  name: my-valkey
  namespace: default
spec:
  arch: failover
  version: "9.1"
  replicas:
    # Data pods, the primary included: one primary and two replicas.
    replicasOfShard: 3
  sentinel:
    # Must be an odd number >= 3.
    replicas: 3
    # Sentinel nodes that must agree the primary is down before a failover starts.
    # Defaults to the majority of Sentinel nodes (1 + replicas/2) when omitted.
    quorum: 2
  resources:
    requests:
      cpu: 500m
      memory: 512Mi
    limits:
      cpu: 500m
      memory: 512Mi
```

```bash
kubectl apply -f valkey-sentinel.yaml
kubectl get valkey my-valkey -w
```

The instance is ready when its `STATUS` is `Ready`.

## What the operator creates

| Resource | Name | Purpose |
|---|---|---|
| StatefulSet | `rfr-my-valkey` | The data pods: the primary and its replicas |
| StatefulSet | `rfs-my-valkey` | The Sentinel pods |
| PodDisruptionBudget | `rfr-my-valkey`, `rfs-my-valkey` | Disruption budgets for data and Sentinel pods |
| Service | `rfr-my-valkey-readwrite` | Port `6379` on the current primary |
| Service | `rfr-my-valkey-readonly` | Port `6379` on the replicas |
| Service | `rfr-my-valkey` | Headless Service exposing port `9121` (`metrics`) for Prometheus scraping |
| Service | `rfs-my-valkey` | Headless Service of the Sentinel pods, port `26379` |

The operator also creates per-pod Services (`rfr-my-valkey-<index>` and `rfs-my-valkey-<index>`) and ConfigMaps for Valkey, Sentinel, and ACLs.

The operator labels the current primary with `valkey.buf.red/role=master` and the replicas with `valkey.buf.red/role=replica`, and moves the labels after a failover, so the `readwrite` and `readonly` Services keep pointing at the right pods.

## Get the passwords

On `main` and releases after `v2.1.x`, the operator generates two passwords for a new instance and keeps them in Secrets:

| Password | Secret |
|---|---|
| The `default` user, for the data pods | `failover-acl-my-valkey-default-secret` |
| The Sentinel nodes | `sentinel-acl-my-valkey-default-secret` |

```bash
# On v2.1.x, these Secrets are not created automatically (empty values below).
PASSWORD=$(kubectl get secret failover-acl-my-valkey-default-secret \
  -o jsonpath='{.data.password}' --ignore-not-found | base64 -d)
SENTINEL_PASSWORD=$(kubectl get secret sentinel-acl-my-valkey-default-secret \
  -o jsonpath='{.data.password}' --ignore-not-found | base64 -d)
```

> **Note:** Auto-generated `default` and embedded Sentinel passwords are available on `main` and releases after `v2.1.x`. On `v2.1.x`, these Secrets are not created automatically and both Valkey and Sentinel connect without a password unless configured via a `User` CR or `spec.sentinel.access.defaultPasswordSecret`. See [Passwords](user-guide.md#passwords) for when the `default` user starts to require its password, how to change it, and how to use a Secret of your own. The password of the Sentinel nodes is changed in another way, by naming another Secret: see [The sentinel nodes](user-guide.md#the-sentinel-nodes) before you do.

## Connect

A client that supports Sentinel, such as valkey-go, redis-py or Jedis, is given the Sentinel addresses, the name of the monitored primary, `mymaster`, and both passwords. It asks Sentinel where the primary is and connects there, and asks again after a failover.

To try it from inside the cluster:

```bash
kubectl run valkey-client --rm -it --restart=Never --image valkey/valkey:9.1 \
  --env PASSWORD="$PASSWORD" --env SENTINEL_PASSWORD="$SENTINEL_PASSWORD" -- sh

# In the client pod: ask Sentinel for the primary, then write to it.
# On v2.1.x (empty PASSWORD / SENTINEL_PASSWORD), omit -a ... --no-auth-warning.
valkey-cli -h rfs-my-valkey -p 26379 -a "$SENTINEL_PASSWORD" --no-auth-warning \
  SENTINEL get-master-addr-by-name mymaster
valkey-cli -h rfr-my-valkey-readwrite -a "$PASSWORD" --no-auth-warning SET greeting hello
```

To reach the instance from outside the cluster, set `spec.access.serviceType` to `NodePort` (optionally with explicit ports in `spec.access.ports` and `spec.sentinel.access.ports`) or `LoadBalancer`. The webhook automatically propagates `serviceType`, `ipFamilyPrefer`, and `enableTLS` from `spec.access` to the embedded Sentinel nodes.

## Test a failover

Delete the primary pod and watch Sentinel promote a replica:

```bash
kubectl delete pod -l app.kubernetes.io/name=my-valkey,valkey.buf.red/role=master
kubectl get pods -l app.kubernetes.io/name=my-valkey,valkey.buf.red/role=master -w
```

Ask Sentinel for the primary again from the client pod: it now names the promoted replica. The StatefulSet recreates the deleted pod, and it rejoins as a replica.

## Scale and upgrade

- To add or remove data replicas, change `spec.replicas.replicasOfShard` (`1` to `5`).
- To scale embedded Sentinel nodes, change `spec.sentinel.replicas` to another odd number `>= 3` (and adjust `spec.sentinel.quorum` if set explicitly).
- To upgrade Valkey, change `spec.version` to a newer supported version, and the operator rolls both data and Sentinel pods over to it. Version downgrades are rejected by the admission webhook. The supported versions are listed in the [Operator Overview](operator-overview.md#supported-valkey-versions).
- To monitor an instance with standalone or external Sentinel nodes instead of embedded ones, deploy a [`Sentinel`](../api/v1alpha1-sentinel.md) resource and reference it via `spec.sentinel.sentinelReference`.

## Next steps

- [User Guide](user-guide.md) for storage, monitoring, TLS, and customizing generated resources
- [Best Practices](best-practices.md) for production sizing, security, and operational procedures
- [Valkey Cluster on Kubernetes](valkey-cluster-on-kubernetes.md) when one primary is not enough and the data has to be sharded
- [FAQ](../faq.md)
