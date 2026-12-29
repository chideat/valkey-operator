# Valkey Operator User Guide

## Table of Contents

1. [Getting Started](#getting-started)
2. [Installing the Operator](#installing-the-operator)
3. [Basic Usage](#basic-usage)
4. [Architecture Overview](#architecture-overview)
5. [Configuration Examples](#configuration-examples)
6. [Monitoring](#monitoring)
7. [Customizing Generated Resources](#customizing-generated-resources)
8. [Security](#security)
9. [Troubleshooting](#troubleshooting)

## Getting Started

Valkey Operator is a Kubernetes operator that automates the deployment and lifecycle management of Valkey instances. Use the unified `Valkey` custom resource (`rds.valkey.buf.red/v1alpha1`) for all data-plane architectures, and `Sentinel` (`valkey.buf.red/v1alpha1`) when you want standalone Sentinel nodes:

- **Cluster Mode (`arch: cluster`)** - Sharded Valkey Cluster across 16384 hash slots with automatic rebalancing
- **Failover Mode (`arch: failover`)** - High-availability primary with replicas monitored by Valkey Sentinel
- **Replica Mode (`arch: replica`)** - Standalone primary or primary-replica architecture without Sentinel
- **Standalone Sentinel (`kind: Sentinel`)** - Independent Sentinel instances for monitoring external or shared Valkey deployments

> **Note:** When admission webhooks are enabled (the default), creating `Cluster` or `Failover` resources (`valkey.buf.red/v1alpha1`) directly is rejected; create `Valkey` (`rds.valkey.buf.red/v1alpha1`) resources instead and let the operator manage the underlying `Cluster` and `Failover` objects.

## Installing the Operator

### Prerequisites

- Kubernetes 1.34–1.37 (see [Supported Valkey Versions](operator-overview.md#supported-valkey-versions))
- `kubectl` configured to access your cluster
- Cluster administrator permissions (the operator watches Valkey resources cluster-wide)
- [cert-manager](https://cert-manager.io/docs/installation/) installed (required for webhook TLS certificates by default, and required whenever an instance enables `spec.access.enableTLS`)

### Installation Methods

#### Method 1: Using Helm (Recommended)

[Helm](https://helm.sh/) is the recommended way to install Valkey Operator. It provides straightforward configuration, versioned upgrades, and rollbacks.

The chart is published to `oci://ghcr.io/chideat/charts/valkey-operator`. Its versions are the operator's release tags without the `v`: chart `2.1.2` runs operator `v2.1.2`. Without `--version`, Helm installs the latest release.

```bash
# Install with cert-manager managing webhook TLS certificates (default)
# Requires cert-manager: https://cert-manager.io/docs/installation/
helm install valkey-operator oci://ghcr.io/chideat/charts/valkey-operator \
  --namespace valkey-system --create-namespace
```

From a checkout of the repository, `helm install valkey-operator ./charts/valkey-operator --namespace valkey-system --create-namespace` installs the chart of that checkout instead (on `main`, this tracks `:latest` and includes unreleased features such as Valkey `9.2` and auto-generated `default` / embedded Sentinel passwords).

> **Prerequisites:** [cert-manager](https://cert-manager.io/docs/installation/) must be installed. cert-manager integration is enabled by default (`certManager.enabled=true`), and a preflight check aborts `helm install` if the `certificates.cert-manager.io` CRD is missing.

For offline manifest rendering (such as `helm template` in CI or GitOps without a live cluster), disable the preflight check:

```bash
helm template valkey-operator oci://ghcr.io/chideat/charts/valkey-operator \
  --namespace valkey-system \
  --set certManager.preflightCheck.enabled=false
```

To keep admission webhooks enabled without cert-manager, supply your own base64-encoded CA bundle via `--set certManager.enabled=false --set webhook.caBundle=<base64-ca>` and create the TLS Secret `<fullname>-webhook-server-cert` (for example `valkey-operator-webhook-server-cert`) in the operator namespace before the pod starts.

> **Note:** Setting `--set webhook.enabled=false` omits the webhook Kubernetes manifests and cert-manager resources, but the Helm chart does not set `ENABLE_WEBHOOKS=false` on the manager container (so the manager binary still expects webhook TLS certificates unless `ENABLE_WEBHOOKS=false` is configured in the Deployment). Running without admission webhooks also disables defaulting (automatic IP family detection, exporter/sentinel defaults, and automatic Sentinel password generation on `main` / releases after `v2.1.x`) and admission validation.

##### Customizing the Helm installation

All configuration options are documented in the chart's values, which `helm show values oci://ghcr.io/chideat/charts/valkey-operator` prints; in the repository they are in `charts/valkey-operator/values.yaml`. Common overrides:

| Parameter | Description | Default |
|-----------|-------------|---------|
| `image.registry` | Operator image registry | `ghcr.io` |
| `image.repository` | Operator image repository | `chideat/valkey-operator` |
| `image.tag` | Operator image tag | Chart `appVersion` |
| `replicaCount` | Number of operator replicas | `1` |
| `leaderElect.enabled` | Enable leader election for HA | `true` |
| `certManager.enabled` | Enable cert-manager for webhook TLS | `true` |
| `certManager.preflightCheck.enabled` | Verify cert-manager CRDs before installing | `true` |
| `webhook.enabled` | Enable admission webhook resources | `true` |
| `metrics.enabled` | Enable operator HTTPS metrics endpoint (`:8443`) | `true` |
| `serviceMonitor.enabled` | Enable Prometheus `ServiceMonitor` for the operator | `false` |

##### Upgrading

```bash
helm upgrade valkey-operator oci://ghcr.io/chideat/charts/valkey-operator \
  --namespace valkey-system
```

> **Note:** Helm installs CRDs from `crds/` on first install and does not upgrade them on `helm upgrade`. When upgrading to a release that adds CRD fields or new Valkey versions, apply the updated CRDs from the matching release tag before running `helm upgrade`:
> `kubectl apply -k "https://github.com/chideat/valkey-operator/config/crd?ref=v2.1.2"`

##### Uninstalling

```bash
helm uninstall valkey-operator --namespace valkey-system

# CRDs are not removed automatically; remove them manually if needed:
kubectl delete crd clusters.valkey.buf.red failovers.valkey.buf.red \
  sentinels.valkey.buf.red users.valkey.buf.red valkeys.rds.valkey.buf.red
```

#### Method 2: Using Kustomize

`config/default` deploys the CRDs, RBAC, admission webhooks, cert-manager `Issuer`/`Certificate`, metrics service, and the `valkey-operator` Deployment into the `valkey-system` namespace (requires cert-manager):

```bash
# Install CRDs and operator
kubectl apply -k https://github.com/chideat/valkey-operator/config/default
```

> **Note:** `config/default` on `main` tracks the `:latest` operator image; for pinned stable releases, prefer the Helm chart or override the image in your own Kustomize overlay.

### Verify Installation

```bash
# Check if the operator is running
kubectl get pods -n valkey-system

# Verify CRDs are installed
kubectl get crd | grep valkey
```

## Basic Usage

### Deploy a Simple Valkey Cluster

`replicasOfShard` counts the total pods in each shard, primary included (`2` = 1 primary + 1 replica). Setting `requests` equal to `limits` gives Guaranteed QoS and avoids the admission warning emitted when requests and limits differ:

```yaml
apiVersion: rds.valkey.buf.red/v1alpha1
kind: Valkey
metadata:
  name: my-valkey-cluster
  namespace: default
spec:
  arch: cluster
  version: "9.1"
  replicas:
    shards: 3
    replicasOfShard: 2
  resources:
    requests:
      memory: 1Gi
      cpu: 500m
    limits:
      memory: 1Gi
      cpu: 500m
```

```bash
kubectl apply -f valkey-cluster.yaml
kubectl get valkey my-valkey-cluster -w
```

### Deploy a Valkey Failover Instance

```yaml
apiVersion: rds.valkey.buf.red/v1alpha1
kind: Valkey
metadata:
  name: my-valkey-failover
  namespace: default
spec:
  arch: failover
  version: "9.1"
  replicas:
    replicasOfShard: 3
  sentinel:
    replicas: 3
    quorum: 2
  resources:
    requests:
      memory: 512Mi
      cpu: 250m
    limits:
      memory: 512Mi
      cpu: 250m
```

```bash
kubectl apply -f valkey-failover.yaml
kubectl get valkey my-valkey-failover -w
```

### Deploy a Replica or Standalone Instance

Use `arch: replica` for a standalone node (`replicasOfShard: 1`) or primary-replica replication (`replicasOfShard: 2`–`5`) without Sentinel. The operator tracks the current primary in ConfigMap `rf-ha-repl-<name>` and updates the `rfr-<name>-readwrite` and `rfr-<name>-readonly` Services:

```yaml
apiVersion: rds.valkey.buf.red/v1alpha1
kind: Valkey
metadata:
  name: my-valkey-replica
  namespace: default
spec:
  arch: replica
  version: "9.1"
  replicas:
    replicasOfShard: 2
  resources:
    requests:
      memory: 512Mi
      cpu: 250m
    limits:
      memory: 512Mi
      cpu: 250m
```

On `main` and releases after `v2.1.x`, clients connect with the password the operator generates for the `default` user, and for a failover instance also with the one for the embedded sentinel nodes (on `v2.1.x`, instances start without a `default` or Sentinel password unless configured via a `User` CR or `spec.sentinel.access.defaultPasswordSecret`); see [Passwords](#passwords).

## Architecture Overview

### Cluster Architecture

```
┌───────────────────────────────────────────────────────────┐
│                      Valkey Cluster                       │
├──────────────────┬──────────────────┬───────────────────┤
│     Shard 0      │      Shard 1     │      Shard 2      │
│   Primary + 1R   │    Primary + 1R  │    Primary + 1R   │
│ Slots 0-5460     │ Slots 5461-10922 │ Slots 10923-16383 │
└──────────────────┴──────────────────┴───────────────────┘
```

### Failover Architecture

```
┌─────────────────────────────────────────┐
│              Sentinel Cluster           │
│           (3 Sentinel Nodes)            │
└─────────────────┬───────────────────────┘
                  │ Monitors
┌─────────────────▼───────────────────────┐
│              Valkey Failover            │
│         Primary + 2 Replicas            │
└─────────────────────────────────────────┘
```

By default, `arch: failover` runs an embedded `Sentinel` StatefulSet (`rfs-<name>`). To monitor a failover instance with pre-existing or standalone Sentinel nodes instead, set `spec.sentinel.sentinelReference` (listing at least 3 Sentinel nodes and optional auth secrets; note that the admission webhook still requires `spec.sentinel.replicas` to be an odd number `>= 3`).

## Configuration Examples

### Production Valkey Cluster with Storage

```yaml
apiVersion: rds.valkey.buf.red/v1alpha1
kind: Valkey
metadata:
  name: prod-valkey-cluster
  namespace: valkey-production
spec:
  arch: cluster
  version: "9.1"
  replicas:
    shards: 6
    replicasOfShard: 2
  resources:
    requests:
      memory: 4Gi
      cpu: 2000m
    limits:
      memory: 4Gi
      cpu: 2000m
  storage:
    storageClassName: fast-ssd
    capacity: 50Gi
  access:
    serviceType: LoadBalancer
  customConfigs:
    maxmemory-policy: allkeys-lru
    tcp-keepalive: "300"
    save: "900 1 300 10 60 10000"
  affinityPolicy: AntiAffinity
  tolerations:
    - key: valkey
      operator: Equal
      value: "true"
      effect: NoSchedule
```

If `spec.storage` is omitted, pods store data on `emptyDir` volumes. When `spec.storage.storageClassName` is set and `spec.storage.capacity` is omitted, the operator defaults capacity to `2x spec.resources.limits.memory`. PVCs created by the StatefulSet always use `ReadWriteOnce` and are retained by default when the `Valkey` resource is deleted; to have the operator delete the instance's PVCs automatically upon deletion, add the `delete-pvc` finalizer to the `Valkey` resource (note: setting `storage.retainAfterDeleted: true` attaches `ownerReferences` to the PVC templates, which causes Kubernetes garbage collection to delete those PVCs when the underlying resource is removed).

`customConfigs` takes directives of the Valkey config file. The webhook refuses a name that the instance's Valkey version does not know, because the nodes would refuse to start with it, and it refuses `user` and `role`: accounts are `User` resources (see [Passwords](#passwords)). It checks the names in `sentinel.customConfigs` the same way, but allows `user` and `role` there, because the sentinel nodes load no ACL file. Names with a dot belong to modules and are not checked. On an update, only the keys that are added or changed are checked, unless `version` changes too.

Operator-managed directives (such as `requirepass`, `aclfile`, `primaryauth`/`masterauth`, `bind`, `port`, `tls-port`, `dir`, `cluster-enabled`, `protected-mode`, `syslog-enabled`, and `rename-command`) are ignored if supplied in `customConfigs`. When `maxmemory` is omitted and `resources.limits.memory` is set, the operator automatically sets `maxmemory` to 80% of the memory limit for `maxmemory-policy: noeviction` and 70% otherwise, and sets `repl-backlog-size` to 1% of the memory limit (clamped between 1 MiB and 256 MiB).

The operator applies a key that is added or changed to the running nodes with `CONFIG SET`, and restarts the pods instead when Valkey reads the config only at startup. A removed key gets its default value on the running nodes. The pods restart instead when Valkey reads the config only at startup, when the operator's start scripts set it (`tls-cluster`, `tls-replication`, `cluster-announce-*`, `replica-priority`), when its default depends on the host (`maxclients`), or when a node refuses the default. Removing a name the version accepts only as deprecated, such as `dynamic-hz` on 9.2, changes nothing.

### External Access and Dual-Stack Networking

Set `spec.access.serviceType` to `ClusterIP` (default), `NodePort`, or `LoadBalancer`:

- **NodePort with fixed ports**: Set `spec.access.ports` to a comma-separated list of ports or ranges (for example `"30000-30005"` or `"30000,30001,30002"`). The count must equal the total number of data pods (`shards * replicasOfShard` for cluster; `replicasOfShard` for failover/replica). For `arch: failover`, specify non-overlapping Sentinel ports in `spec.sentinel.access.ports` if needed. The admission webhook validates that requested NodePorts do not conflict with existing Services in any namespace.
- **LoadBalancer**: The operator creates per-pod LoadBalancer Services (and `readwrite`/`readonly` Services on failover/replica) so each node announces its external LoadBalancer address. The wait timeout defaults to `2m` (`LOADBALANCER_WAIT_TIMEOUT`).
- **IPv4 / IPv6**: Set `spec.access.ipFamilyPrefer` to `IPv4` or `IPv6`. When left empty on creation, the admission webhook pins it to the cluster's primary IP family derived from the operator's `POD_IPS`, keeping Services, Valkey bind addresses, and `local.inject` consistent.

### Secure Valkey Cluster with TLS and ACL

Enabling TLS (`spec.access.enableTLS: true`) requires cert-manager and an existing `ClusterIssuer` (default) or namespace-scoped `Issuer` (`certIssuerType: Issuer`). The operator requests a cert-manager `Certificate` named `<name>-cert` backed by Secret `<name>-tls` and runs Valkey in TLS-only mode (`--port 0 --tls-port 6379 --tls-replication yes`, plus `--tls-cluster yes` on clusters). On `arch: failover` with embedded Sentinel, the webhook automatically propagates TLS settings to the Sentinel nodes as well.

1. Create the `Valkey` instance:

```yaml
apiVersion: rds.valkey.buf.red/v1alpha1
kind: Valkey
metadata:
  name: secure-valkey-cluster
  namespace: valkey-secure
spec:
  arch: cluster
  version: "9.1"
  replicas:
    shards: 3
    replicasOfShard: 2
  resources:
    requests:
      memory: 1Gi
      cpu: 500m
    limits:
      memory: 1Gi
      cpu: 500m
  access:
    serviceType: ClusterIP
    enableTLS: true
    certIssuer: my-cluster-issuer
    certIssuerType: ClusterIssuer
```

2. Once the `Valkey` resource has been created (so the underlying `Cluster` resource exists), create a password Secret that satisfies the password policy (8–32 characters containing at least one letter, one digit, and one character from `~!@#$%^&*()-_=+?`, or use `password-sha256`; see [Passwords](#passwords)):

```bash
kubectl -n valkey-secure create secret generic app-user-password \
  --from-literal=password='AppPass123!Secure'
```

3. Create the `User` resource:

```yaml
apiVersion: valkey.buf.red/v1alpha1
kind: User
metadata:
  name: app-user
  namespace: valkey-secure
spec:
  accountType: custom
  arch: cluster
  username: myapp
  passwordSecrets:
    - app-user-password
  aclRules: "+@read +@write -@dangerous ~app:* &notifications:*"
  instanceName: secure-valkey-cluster
```

## Monitoring

### Prometheus Integration

The operator runs a built-in Prometheus exporter sidecar (`oliver006/redis_exporter`, listening on port `9121` at `/metrics`) on Valkey data pods **by default** (`spec.exporter.disable: false`). If `spec.exporter.resources` is not set, the admission webhook defaults it to requests `50m` CPU / `128Mi` memory and limits `100m` CPU / `384Mi` memory. To disable the sidecar, set `spec.exporter.disable: true`.

Because the default exporter is `oliver006/redis_exporter`, exported metrics use `redis_*` metric names (such as `redis_up`, `redis_memory_used_bytes`, and `redis_memory_max_bytes`). Note that Sentinel pods do not run an exporter sidecar.

```yaml
spec:
  exporter:
    disable: false
    resources:
      requests:
        memory: 128Mi
        cpu: 50m
      limits:
        memory: 384Mi
        cpu: 100m
```

### Exporter Flags and Environment Variables

The exporter runs with the flags the operator needs. To pass more, such as `--include-system-metrics` or `REDIS_EXPORTER_CHECK_KEYS`, patch the `exporter` container through `spec.overwrites`; see [Customizing Generated Resources](#customizing-generated-resources).

### ServiceMonitor for Prometheus Operator

The metrics port is named `metrics` (`9121`) on the Cluster instance Service (`<name>`, labeled `valkeyarch=cluster`) and on the Failover/Replica headless exporter Service (`rfr-<name>`, labeled `valkeyarch=failover`). Match those labels and port name in your `ServiceMonitor`:

```yaml
apiVersion: monitoring.coreos.com/v1
kind: ServiceMonitor
metadata:
  name: valkey-instances
  namespace: monitoring
spec:
  namespaceSelector:
    any: true
  selector:
    matchLabels:
      app.kubernetes.io/managed-by: valkey-operator
    matchExpressions:
      - key: valkeyarch
        operator: In
        values:
          - cluster
          - failover
  endpoints:
    - port: metrics
      interval: 30s
      path: /metrics
```

To scrape only a single instance, add `app.kubernetes.io/name: my-valkey-cluster` under `selector.matchLabels` and restrict `namespaceSelector` to that instance's namespace.

## Customizing Generated Resources

The operator generates a StatefulSet and a PodDisruptionBudget for the Valkey nodes (one of each per shard on the cluster architecture) and for the sentinel nodes, and the Services that reach them. `spec.overwrites` patches them, for settings the Valkey spec has no field for: a priority class, topology spread constraints, extra volumes, exporter flags, probe timing, a budget's eviction policy, a Service's annotations or traffic policy. Each entry names the `kind` it patches, `StatefulSet`, `PodDisruptionBudget` or `Service`, and holds the patch for every object of that kind. A `Service` entry also names a `target`, the group of Services it patches (see [Service Targets](#service-targets)). A kind, or a kind and target, appears at most once.

```yaml
apiVersion: rds.valkey.buf.red/v1alpha1
kind: Valkey
metadata:
  name: demo
spec:
  arch: failover
  # ...
  overwrites:
    - kind: StatefulSet
      patch:
        metadata:
          labels:
            team: cache
        spec:
          template:
            spec:
              priorityClassName: critical
              containers:
                - name: exporter
                  args: ["--include-system-metrics=true"]
                  env:
                    - name: REDIS_EXPORTER_CHECK_KEYS
                      value: "session:*"
                - name: valkey
                  livenessProbe:
                    periodSeconds: 30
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
  sentinel:
    replicas: 3
    overwrites:
      - kind: StatefulSet
        patch:
          spec:
            template:
              spec:
                priorityClassName: critical
```

Each patch is a [strategic merge patch](https://kubernetes.io/docs/tasks/manage-kubernetes-objects/update-api-object-kubectl-patch/), so it lists only what it adds or changes. Containers, environment variables and volumes merge by name, and volume mounts by `mountPath`; lists without a merge key, such as `args`, are replaced whole. Where a patch sets a field the operator also sets, and the field is not protected, the patch wins.

A `null` in a patch deletes that field. Client-side `kubectl apply` and `kubectl patch --type merge` drop `null` values from a patch written as an object before they reach the operator, while `kubectl apply --server-side`, `kubectl create` and a JSON patch (`kubectl patch --type json`) keep them. A patch can also be written as text, a string that holds it in YAML or JSON, which every client passes through unchanged. On the cluster architecture, this one removes the CPU limit of the `agent` container:

```yaml
spec:
  overwrites:
    - kind: StatefulSet
      patch: |
        spec:
          template:
            spec:
              containers:
                - name: agent
                  resources:
                    limits:
                      cpu: null
```

`spec.sentinel.overwrites` patches the sentinel StatefulSet, PodDisruptionBudget and Services. It applies only on the failover architecture, and only when the operator runs the sentinel nodes, that is, when `spec.sentinel.sentinelReference` is not set; elsewhere it is rejected.

The operator records a checksum of the patches in the `valkey.buf.red/checksum-overwrites` annotation of each object it patches, so a change to the overwrites always updates those objects. Pods roll when a StatefulSet change reaches the pod template; a PodDisruptionBudget or a Service changes in place. The exception is a `pod` Service of the failover and replica architectures or of the sentinel nodes: each pod reads the address it announces from its Service when it starts, so after updating one the operator restarts its pod, and waits until that pod is ready again before it moves on to the next pod of the same StatefulSet, as it does when the access settings change. That does not apply when `access.ports` assigns the node ports.

### What a StatefulSet Patch Cannot Change

The operator relies on parts of the StatefulSets it generates, so these are protected:

- The identity and status of the StatefulSet, the operator's labels, and annotations that start with `valkey.buf.red/checksum`.
- `replicas`, `updateStrategy`, `revisionHistoryLimit`, `ordinals`, `selector`, `serviceName`, `podManagementPolicy`, `volumeClaimTemplates` and `persistentVolumeClaimRetentionPolicy`. The operator scales and rolls the StatefulSets itself.
- In the pod template: the operator's labels and the `kubectl.kubernetes.io/restartedAt` annotation; `affinity`, `tolerations`, `nodeSelector`, `securityContext` and `imagePullSecrets`, which have fields in the Valkey spec; `serviceAccountName`, `serviceAccount`, `automountServiceAccountToken` and `terminationGracePeriodSeconds`; the `local.inject` host alias (`127.0.0.1` or `::1`); and the operator's volumes `conf`, `sentinel-config`, `temp`, `valkey-auth`, `valkey-data`, `valkey-opt` and `valkey-tls`.
- In every container the operator runs: `image`, `imagePullPolicy`, `command`, `ports` and `securityContext`; environment variables with the names the operator uses, such as `POD_IP`, `REDIS_ADDR` or `REDIS_PASSWORD`; and the mount paths `/account`, `/data`, `/etc/valkey`, `/mnt/opt`, `/opt`, `/tmp` and `/tls`, and anything under them.
- In the `valkey` and `sentinel` containers: `args`, `lifecycle`, `resources`, and what a probe runs. A probe's timing can change, but a probe the operator does not set cannot be added.
- In the `exporter` container: `resources` (set `spec.exporter.resources` instead), and the flags that the operator sets or that would point the exporter at another server or credentials: `--redis.addr`, `--redis.user`, `--redis.password`, `--redis.password-file`, `--tls-ca-cert-file`, `--tls-client-cert-file`, `--tls-client-key-file`, `--skip-tls-verification`, `--web.listen-address`, `--web.telemetry-path` and `--version`.
- In the `init` and `agent` containers: `args`.

A patch cannot add containers; it can only change the ones the operator runs:

| StatefulSet | Containers | Init containers |
|-------------|------------|-----------------|
| Valkey nodes, cluster architecture | `valkey`, `exporter`, `agent` | `init` |
| Valkey nodes, failover and replica architectures | `valkey`, `exporter` | `init` |
| Sentinel nodes | `sentinel`, `agent` | `init` |

### What a PodDisruptionBudget Patch Cannot Change

The budget's identity and status, the operator's labels, annotations that start with `valkey.buf.red/checksum`, and `selector`, which picks the pods the budget counts, are protected. Other labels and annotations, `maxUnavailable`, `minAvailable` and `unhealthyPodEvictionPolicy` can change.

The operator sets `maxUnavailable`, and a budget cannot have both `maxUnavailable` and `minAvailable`, so a patch that sets `minAvailable` replaces the operator's `maxUnavailable`:

```yaml
overwrites:
  - kind: PodDisruptionBudget
    patch:
      spec:
        minAvailable: 1
```

### Service Targets

A `Service` entry patches every Service of its target:

| Target | Cluster architecture | Failover and replica architectures | Sentinel nodes |
|--------|----------------------|------------------------------------|----------------|
| `headless` | the headless Service of each shard, `<name>-<shard>` | | the headless Service, `rfs-<name>` |
| `instance` | the Service of all the nodes, `<name>` | | |
| `readwrite` | | the Service of the primary, `rfr-<name>-readwrite` | |
| `readonly` | | the Service of the replicas, `rfr-<name>-readonly` | |
| `exporter` | | the headless Service of the nodes, which serves the exporter port, `rfr-<name>` | |
| `pod` | the Service of each node, `drc-<name>-<shard>-<index>` | the Service of each node, `rfr-<name>-<index>` | the Service of each sentinel, `rfs-<name>-<index>` |

`spec.overwrites` takes the targets of the architecture, and `spec.sentinel.overwrites` those of the sentinel nodes.

### What a Service Patch Cannot Change

The Service's identity and status, the operator's labels, and annotations that start with `valkey.buf.red/checksum` are protected, and so are these fields:

- `selector`, `ports` and `type`, through which the operator reaches its pods and each pod announces its address;
- `ipFamilies` and `ipFamilyPolicy`, which follow `access.ipFamilyPrefer`;
- `clusterIP`, `clusterIPs`, `healthCheckNodePort` and `loadBalancerClass`, which the API server assigns or keeps once set;
- `externalIPs`, which would take over traffic to any address, and `externalName`.

Other labels and annotations can change, and so can `externalTrafficPolicy`, `internalTrafficPolicy`, `trafficDistribution`, `sessionAffinity`, `sessionAffinityConfig`, `publishNotReadyAddresses`, `loadBalancerIP`, `loadBalancerSourceRanges` and `allocateLoadBalancerNodePorts`. `sessionAffinityConfig` needs `sessionAffinity: ClientIP` in the same patch.

Some fields apply only to some Service types. `loadBalancerSourceRanges`, the `service.beta.kubernetes.io/load-balancer-source-ranges` annotation and `allocateLoadBalancerNodePorts` apply to `LoadBalancer` Services, and `externalTrafficPolicy` to `NodePort` and `LoadBalancer` Services. The `readwrite`, `readonly` and `pod` Services take their type from `access.serviceType` (`spec.sentinel.access.serviceType` for the sentinel nodes), and the others are `ClusterIP`. The operator leaves these fields out of a Service whose type does not take them, so a patch keeps working when `access.serviceType` changes.

### Rejected and Restored Patches

The admission webhook of the Valkey resource rejects a patch that is neither an object nor text that holds one, changes a protected field, adds a container, sets both `minAvailable` and `maxUnavailable`, sets `sessionAffinityConfig` without `sessionAffinity: ClientIP`, uses a patch directive (a key starting with `$`), deletes a protected field with `null`, names a field the object does not have, or gives a field a value of the wrong type. It also rejects a `Service` entry without a target or with a target the architecture does not have, and a target on any other kind.

The operator checks again when it applies the patches, because some reach it unchecked: webhooks can be disabled, a Sentinel resource created on its own has no webhook, and admission accepts what the current settings do not use, such as a patch for the `exporter` container with the exporter disabled, or `loadBalancerSourceRanges` for a `ClusterIP` Service. The operator skips a patch that is neither an object nor text that holds one, uses a patch directive, or gives a field a value of the wrong type. From the other patches it keeps protected fields as generated; drops containers it does not run, a `minAvailable` set together with `maxUnavailable`, and fields the Service type does not take; and applies the rest. It reports each of these in a `Warning` event with reason `Overwrites` on the Cluster, Failover or Sentinel resource.

## Security

### Passwords

On `main` and releases after `v2.1.x`, the operator generates a password for the `default` user of every instance it creates and, on the failover architecture, for its embedded sentinel nodes. On `v2.1.x` (and for instances created by an earlier version of the operator), no `default` or Sentinel password is generated automatically — instances connect without a password unless configured via a `User` CR or `spec.sentinel.access.defaultPasswordSecret`, and upgrading the operator never adds a password to a running instance on its own, because every client that connects without one would be locked out.

#### The default user

A client that connects without a username is the `default` user. On `main` and releases after `v2.1.x`, for every new instance the operator generates a password for it and creates a `User` resource that holds it:

| Architecture | User | Secret with the password |
|---|---|---|
| `cluster` | `cluster-acl-<name>-default` | `cluster-acl-<name>-default-secret` |
| `failover`, `replica` | `failover-acl-<name>-default` | `failover-acl-<name>-default-secret` |

```bash
kubectl get secret failover-acl-my-valkey-failover-default-secret \
  -o jsonpath='{.data.password}' | base64 -d
```

The operator applies the `User` once the instance is ready, so the `default` user requires the password from the moment the `User` reaches the `Ready` phase, not from the first start of the instance:

```bash
kubectl get users.valkey.buf.red failover-acl-my-valkey-failover-default -o jsonpath='{.status.phase}'
```

The password is managed in that `User` and nowhere else. To change it, write a new `password` into the Secret, or replace it with a `password-sha256` as described in [Storing only a hash of the password](#storing-only-a-hash-of-the-password): the operator applies it to every node. A password is 8 to 32 characters long, made only of letters, digits and the characters `~!@#$%^&*()-_=+?`, with at least one of each. The ACL rules, `+@all -acl ~* &*` by default, are the `User`'s `aclRules`. Deleting the `default` `User` resource does not remove the `default` account from Valkey, so manage its password by updating its Secret rather than deleting the `User`.

To require a password on an instance created by an earlier version, create the password Secret first and then create the `User` yourself, under the name in the table, once its clients have the password:

```yaml
apiVersion: valkey.buf.red/v1alpha1
kind: User
metadata:
  name: failover-acl-my-valkey-failover-default
  namespace: default
spec:
  accountType: custom
  arch: failover
  instanceName: my-valkey-failover
  username: default
  passwordSecrets:
    - my-valkey-failover-default-password
  aclRules: "+@all -acl ~* &*"
```

#### Storing only a hash of the password

The Secret of a `User` can hold the SHA-256 of the password under the key `password-sha256` instead of the password under `password`, the same way `/etc/shadow` holds only hashes. The operator applies it with the ACL form `#<hash>`, so the password itself is never stored in the cluster, and everything else works as with a plain password: the user is set on every node, it survives restarts and failovers, and you change it by writing a new hash into the Secret.

Compute the hash without the password ever being shown or saved:

```bash
read -rs P; H=$(printf '%s' "$P" | sha256sum | cut -d' ' -f1); unset P
kubectl -n NAMESPACE create secret generic NAME --from-literal=password-sha256=$H
```

Use `printf '%s'`, not `echo`: a trailing newline would become part of the hashed password.

- The value must be the 64 hex characters of the SHA-256 digest; surrounding whitespace and upper-case letters are accepted.
- A Secret sets either `password` or `password-sha256`, never both: a Secret that has both keys is rejected even when one of them is empty. To move an existing Secret, such as the `default` user's, to a hash, remove `password` in the same change rather than recreating the Secret, which would drop the finalizer and owner reference the operator set on it:

  ```bash
  kubectl -n NAMESPACE patch secret NAME --type=json -p "[
    {\"op\":\"remove\",\"path\":\"/data/password\"},
    {\"op\":\"add\",\"path\":\"/data/password-sha256\",\"value\":\"$(printf '%s' "$H" | base64 | tr -d '\n')\"}]"
  ```

- It cannot be used where the operator itself has to log in with the password: the operator's own `User` (account type `system`) is rejected, and the sentinel password in `spec.sentinel.access.defaultPasswordSecret` still needs `password`.
- To rotate a password without downtime, list a second Secret in `spec.passwordSecrets`: every Secret listed is a valid password, also after the pods restart. Remove the old Secret from the list once the clients use the new password.
- The username `operator` is reserved for the operator's own `User`: a `User` of account type `custom` with that name is rejected.

> **Warning:** with only the hash, the operator cannot check the password: the length and character rules that apply to `password` are skipped, and a hash of a weak password is accepted. Choosing a strong password is up to whoever creates it. SHA-256 is a fast, unsalted hash, so a short or common password can be recovered from the hash by anyone who can read the Secret: use a long random password, and keep the same access control on the Secret as for a plain password.

#### The sentinel nodes

On `main` and releases after `v2.1.x`, when a failover instance is created with `spec.sentinel.access.defaultPasswordSecret` left empty, it is set to `sentinel-acl-<name>-default-secret`, and the operator generates that Secret before it starts the sentinel nodes. On `v2.1.x`, leaving `defaultPasswordSecret` empty starts embedded Sentinel without a password unless you supply your own Secret. A client that asks the sentinel nodes for the primary needs this password, as well as the default user's for the primary itself. To use a password of your own, name your Secret in `defaultPasswordSecret` when you create the instance. No password is generated when `spec.sentinel.sentinelReference` points to sentinel nodes the operator does not run, or when the admission webhooks are disabled.

To change the password of a running instance, name another Secret in `defaultPasswordSecret`. An instance without a password gets its first one the same way, and clearing the field takes the password away. Releases up to v2.1.1 do not apply a first password to a running instance.

The operator restarts the sentinel nodes and the data nodes with it, one of each at a time, and the primary hands over to a replica before it restarts. The change is over when every pod has restarted and the instance is `Ready` again. Until then:

- Some sentinel nodes take only the new password and the others only the previous one, so a client is refused by some of them whichever of the two it has. Give the clients the new password by the time the change is over: no sentinel node takes the previous one then.
- Clients cannot write for some seconds each time the primary hands over, and in rare cases for a couple of minutes. As with any failover, the writes of the last seconds before it can be lost.
- Do not change the password again. The operator and the data nodes know the current password and the one before it, and no older one.

> **Note:** the change restarts every pod of the instance, the sentinel nodes and the data nodes at the same time. On releases up to v2.1.1, a data node that started while most of the sentinel nodes could not answer became a primary with no data, and an instance without storage could come back empty if another data pod stopped during the change. Later releases keep the data by asking the other data pods and waiting for a primary with data, though writes still pause until the sentinel nodes and pods settle. Leave the pods alone until the change is over, and back up the data beforehand if the instance runs without storage.

Two things break a change:

- Writing the new password into the Secret in use, instead of naming another one. The running sentinel nodes then fail their liveness probes, and several of them restart at the same time.
- Deleting the Secret of the previous password. The operator reads it until the password changes again, and cannot manage the instance without it.

### Limiting a User to Some Databases

With Valkey 9.1 or later, `aclRules` can limit a user to some databases with `db=<id>[,<id>...]`, or to none with `resetdbs`. This user can select, read, write and flush databases 2 and 3 only:

```yaml
spec:
  aclRules: "+@all -@dangerous +flushdb ~app:* &* db=2,3"
```

The operator refuses database rules for an instance older than 9.1: the admission webhook rejects the `User`, and the operator does not apply it to an instance whose image or running nodes are older, or whose version it cannot tell. See [Database Rules](../api/v1alpha1-user.md#database-rules). On Valkey 9.2 or later, `aclRules` also supports the `pathhash` category (`+@pathhash`, `-@pathhash`); see [The Path Hash Category](../api/v1alpha1-user.md#the-path-hash-category).

### Network Policies

Valkey Operator does not create `NetworkPolicy` objects for instances automatically, but you can apply your own using the operator's standard pod labels (`app.kubernetes.io/managed-by: valkey-operator` and `app.kubernetes.io/name: <instance-name>`). Be sure to allow inter-pod traffic (ports `6379` and `16379` for Cluster, `6379` and `26379` for Failover + Sentinel), metrics scraping on port `9121`, operator access from `valkey-system`, and egress for DNS and the Kubernetes API (used by the `init` and `agent` helper containers):

```yaml
apiVersion: networking.k8s.io/v1
kind: NetworkPolicy
metadata:
  name: my-valkey-cluster-netpol
  namespace: default
spec:
  podSelector:
    matchLabels:
      app.kubernetes.io/managed-by: valkey-operator
      app.kubernetes.io/name: my-valkey-cluster
  policyTypes:
    - Ingress
  ingress:
    - from:
        - namespaceSelector:
            matchLabels:
              name: application
      ports:
        - protocol: TCP
          port: 6379
    - from:
        - podSelector:
            matchLabels:
              app.kubernetes.io/managed-by: valkey-operator
              app.kubernetes.io/name: my-valkey-cluster
      ports:
        - protocol: TCP
          port: 6379
        - protocol: TCP
          port: 16379
    - from:
        - namespaceSelector:
            matchLabels:
              kubernetes.io/metadata.name: valkey-system
      ports:
        - protocol: TCP
          port: 6379
    - from:
        - namespaceSelector:
            matchLabels:
              name: monitoring
      ports:
        - protocol: TCP
          port: 9121
```

### Pod Security Context

By default, the operator already configures every pod and container to satisfy the Kubernetes Pod Security Standards `restricted` profile (`runAsUser: 999`, `runAsGroup: 1000`, `fsGroup: 1000`, `runAsNonRoot: true`, `readOnlyRootFilesystem: true`, `allowPrivilegeEscalation: false`, `capabilities.drop: ["ALL"]`, `seccompProfile.type: RuntimeDefault`). Set `spec.securityContext` when you need to override the pod's UID, GID, `fsGroup`, or `seLinuxOptions`:

```yaml
spec:
  securityContext:
    runAsNonRoot: true
    runAsUser: 999
    runAsGroup: 1000
    fsGroup: 1000
    seccompProfile:
      type: RuntimeDefault
```

## Troubleshooting

### Common Issues

#### Instance Not Ready

```bash
# Check Valkey status and underlying Cluster/Failover events
kubectl describe valkey my-valkey-cluster
kubectl describe cluster my-valkey-cluster   # or: kubectl describe failover my-valkey-failover

# Check Valkey pod logs
kubectl logs -l app.kubernetes.io/name=my-valkey-cluster -c valkey

# Check operator logs
kubectl logs -n valkey-system deployment/valkey-operator
```

#### Storage Issues

```bash
# Check PVC status
kubectl get pvc -l app.kubernetes.io/name=my-valkey-cluster

# Check storage class
kubectl get storageclass

# Check node storage capacity
kubectl describe nodes
```

#### Network Connectivity

```bash
# Retrieve the default user password (auto-generated on main / releases after v2.1.x;
# on v2.1.x this Secret does not exist unless configured via a User CR)
PASSWORD=$(kubectl get secret cluster-acl-my-valkey-cluster-default-secret \
  -o jsonpath='{.data.password}' --ignore-not-found | base64 -d)

# Test cluster topology from a pod (for failover/replica pods use rfr-<name>-0;
# omit -a "$PASSWORD" --no-auth-warning if PASSWORD is empty)
kubectl exec -it drc-my-valkey-cluster-0-0 -c valkey -- \
  valkey-cli -a "$PASSWORD" --no-auth-warning cluster nodes
# If TLS is enabled, add: --tls --cert /tls/tls.crt --key /tls/tls.key --cacert /tls/ca.crt

# Check Service endpoints
kubectl get endpoints -l app.kubernetes.io/name=my-valkey-cluster

# Port-forward locally (cluster: service/<name>; failover/replica: service/rfr-<name>-readwrite)
kubectl port-forward service/my-valkey-cluster 6379:6379
```

### Debug Mode

Enable debug logging by adding `--zap-log-level=debug` to the `manager` container args on `deployment/valkey-operator` in `valkey-system`:

```yaml
spec:
  template:
    spec:
      containers:
        - name: manager
          args:
            - --leader-elect
            - --health-probe-bind-address=:8081
            - --metrics-bind-address=:8443
            - --zap-log-level=debug
```

### Performance Tuning

#### Memory Settings

If `maxmemory` is omitted and `spec.resources.limits.memory` is set, the operator computes `maxmemory` automatically (80% for `noeviction`, 70% for all other eviction policies). Specify `maxmemory` in `customConfigs` only to override that default:

```yaml
customConfigs:
  maxmemory: "1gb"
  maxmemory-policy: "allkeys-lru"
  maxmemory-samples: "10"
```

#### Network Settings

Note that `tcp-backlog` is a startup-only setting and triggers a rolling pod restart when changed:

```yaml
customConfigs:
  tcp-keepalive: "300"
  tcp-backlog: "511"
  timeout: "300"
```

#### Persistence Settings

```yaml
customConfigs:
  save: "900 1 300 10 60 10000"
  stop-writes-on-bgsave-error: "yes"
  rdbcompression: "yes"
```
