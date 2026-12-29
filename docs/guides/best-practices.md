# Valkey Operator Best Practices

This guide provides best practices for deploying and operating Valkey Operator workloads in production environments.

## Table of Contents

1. [Production Deployment](#production-deployment)
2. [Resource Planning](#resource-planning)
3. [Security Configuration](#security-configuration)
4. [High Availability](#high-availability)
5. [Monitoring and Observability](#monitoring-and-observability)
6. [Backup and Recovery](#backup-and-recovery)
7. [Performance Optimization](#performance-optimization)
8. [Operational Procedures](#operational-procedures)

## Production Deployment

### Namespace Isolation

Deploy production workloads in dedicated namespaces:

```yaml
apiVersion: v1
kind: Namespace
metadata:
  name: valkey-production
  labels:
    tier: production
    team: platform
```

### Resource Quotas

Set resource quotas sized for your shards, replicas, Sentinel pods, and sidecar containers (`exporter` and `agent`):

```yaml
apiVersion: v1
kind: ResourceQuota
metadata:
  name: valkey-quota
  namespace: valkey-production
spec:
  hard:
    requests.cpu: "20"
    requests.memory: 80Gi
    limits.cpu: "40"
    limits.memory: 160Gi
    persistentvolumeclaims: "20"
```

### Network Policies

Valkey Operator does not create `NetworkPolicy` resources automatically. When restricting traffic to Valkey pods, select pods with the operator's standard labels (`app.kubernetes.io/managed-by: valkey-operator`, and optionally `app.kubernetes.io/name: <instance-name>`). Always allow peer traffic on `6379` and `16379` (Cluster bus) or `26379` (Sentinel), operator traffic from `valkey-system`, and metrics scraping on `9121`. If you also add `Egress` to `policyTypes`, explicitly allow peer Valkey/Sentinel ports, DNS (`53`), and Kubernetes API access for the `init` and `agent` helper containers:

```yaml
apiVersion: networking.k8s.io/v1
kind: NetworkPolicy
metadata:
  name: valkey-netpol
  namespace: valkey-production
spec:
  podSelector:
    matchLabels:
      app.kubernetes.io/managed-by: valkey-operator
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
        - protocol: TCP
          port: 26379
    - from:
        - podSelector:
            matchLabels:
              app.kubernetes.io/managed-by: valkey-operator
      ports:
        - protocol: TCP
          port: 6379
        - protocol: TCP
          port: 16379
        - protocol: TCP
          port: 26379
    - from:
        - namespaceSelector:
            matchLabels:
              kubernetes.io/metadata.name: valkey-system
      ports:
        - protocol: TCP
          port: 6379
        - protocol: TCP
          port: 26379
    - from:
        - namespaceSelector:
            matchLabels:
              name: monitoring
      ports:
        - protocol: TCP
          port: 9121
```

## Resource Planning

### CPU Allocation

- **Development**: `250m`–`500m` CPU per Valkey pod
- **Testing**: `500m`–`1000m` CPU per Valkey pod
- **Production**: `2000m`–`4000m` CPU per Valkey pod (Valkey command execution is primarily single-threaded; add capacity by adding shards or tuning `io-threads` where appropriate)

### Memory Allocation

- **Set `requests` equal to `limits`** (Guaranteed QoS). The admission webhook warns when CPU or memory requests and limits differ, and Guaranteed QoS protects Valkey pods from eviction under node memory pressure.
- **Account for automatic `maxmemory` overhead**: When `maxmemory` is omitted from `spec.customConfigs` and `spec.resources.limits.memory` is set, the operator automatically sets `maxmemory` to **70%** of the memory limit (or **80%** when `maxmemory-policy` is `noeviction`), reserving the remaining 20–30% inside the container for RDB/AOF copy-on-write forks, replication buffers, and Valkey overhead. It also computes `repl-backlog-size` as 1% of the memory limit (clamped between 1 MiB and 256 MiB).
- Use memory-optimized nodes for large datasets.

```yaml
resources:
  requests:
    memory: "4Gi"
    cpu: "2000m"
  limits:
    memory: "4Gi"
    cpu: "2000m"
```

### Storage Planning

- Use SSD-backed StorageClasses for production workloads.
- Size PVC `capacity` at 2–3x the container memory limit to accommodate RDB snapshots and AOF rewrites (if `storageClassName` is set and `capacity` is omitted, the operator defaults capacity to `2x resources.limits.memory`).
- PVCs created by the operator always use `ReadWriteOnce`.
- **PVC retention behavior**: By default (`retainAfterDeleted` omitted or `false`), StatefulSet PVCs carry no `ownerReferences` and are retained after deleting the `Valkey` resource, protecting against accidental data loss. To delete PVCs automatically when deleting an instance, add the `delete-pvc` finalizer to the `Valkey` resource. Note that setting `retainAfterDeleted: true` attaches `ownerReferences` to the PVC templates, causing Kubernetes garbage collection to remove those PVCs when the underlying `Cluster` or `Failover` resource is deleted.

```yaml
storage:
  storageClassName: fast-ssd
  capacity: 12Gi               # 3x container memory for snapshots / AOF rewrites
```

## Security Configuration

### TLS Encryption

Enable TLS for production instances using cert-manager. The operator issues a `Certificate` (`<name>-cert`) stored in Secret `<name>-tls` and runs Valkey in TLS-only mode. On `arch: failover` with embedded Sentinel, TLS settings are propagated automatically to Sentinel pods as well:

```yaml
access:
  enableTLS: true
  certIssuer: my-cluster-issuer
  certIssuerType: ClusterIssuer
```

### ACL Configuration

Define accounts with `User` resources (`valkey.buf.red/v1alpha1`). The operator writes the ACL file loaded by the nodes and drops `requirepass`, `aclfile`, `masterauth`/`primaryauth`, and `masteruser`/`primaryuser` from `customConfigs`.

- On `main` and releases after `v2.1.x`, new instances automatically receive a generated password for the `default` user and, on `arch: failover`, for embedded Sentinel nodes; on `v2.1.x`, configure a `User` CR for `default` and `spec.sentinel.access.defaultPasswordSecret` explicitly (see [Passwords](user-guide.md#passwords)).
- Create the password Secret (using a strong `password` or a `password-sha256` hash; see [Storing only a hash of the password](user-guide.md#storing-only-a-hash-of-the-password)) and deploy the `Valkey` instance before creating custom `User` resources.
- On Valkey 9.1+, scope application accounts to specific databases with `db=<id>` (see [Database Rules](../api/v1alpha1-user.md#database-rules)). On Valkey 9.2+, you can also control the `pathhash` category.

```yaml
apiVersion: valkey.buf.red/v1alpha1
kind: User
metadata:
  name: app-user
  namespace: valkey-production
spec:
  accountType: custom
  arch: cluster
  username: myapp
  passwordSecrets:
    - app-user-password
  aclRules: "+@read +@write -@dangerous ~app:* &notifications:*"
  instanceName: prod-valkey
```

### Pod Security Context

By default, the operator already configures every pod and container to satisfy the Kubernetes Pod Security Standards `restricted` profile (`runAsUser: 999`, `runAsGroup: 1000`, `fsGroup: 1000`, `runAsNonRoot: true`, `readOnlyRootFilesystem: true`, `allowPrivilegeEscalation: false`, `capabilities.drop: ["ALL"]`, `seccompProfile.type: RuntimeDefault`). Specify `spec.securityContext` only when you need custom UID, GID, or `fsGroup` values:

```yaml
securityContext:
  runAsNonRoot: true
  runAsUser: 999
  runAsGroup: 1000
  fsGroup: 1000
  seccompProfile:
    type: RuntimeDefault
```

## High Availability

### Cluster Configuration

For production clusters, run at least 3 shards (up to 128) and at least 2 pods per shard (primary + 1 or more replicas, up to 5):

```yaml
replicas:
  shards: 6
  replicasOfShard: 2           # 1 primary + 1 replica per shard
```

### Anti-Affinity Rules

- **Cluster (`arch: cluster`)**: Both `AntiAffinityInShard` (default) and `AntiAffinity` enforce shard-scoped required pod anti-affinity on `kubernetes.io/hostname` (requiring at least `replicasOfShard` schedulable nodes so pods in the same shard run on different nodes; `AntiAffinityInShard` also adds a preferred anti-affinity term). Use `SoftAntiAffinity` for preferred-only anti-affinity that does not block scheduling on smaller clusters. For cross-shard or zone-level spreading across the whole instance, add `topologySpreadConstraints` via `spec.overwrites` (see [Multi-Zone Deployment](#multi-zone-deployment) below):

```yaml
affinityPolicy: AntiAffinity   # Shard-scoped required node anti-affinity (>= replicasOfShard nodes)
```

- **Failover and Replica (`arch: failover`, `arch: replica`)**: Always apply strict node-level pod anti-affinity by default. To replace that default, set `spec.customAffinity` directly (`affinityPolicy` applies only to `cluster`).

### Failover Configuration

For Sentinel-based setups, run an odd number of Sentinel replicas (`>= 3`) with majority quorum (`1 + replicas/2`, which is also the default when `quorum` is omitted):

```yaml
sentinel:
  replicas: 3                  # Always an odd number >= 3
  quorum: 2                    # Majority quorum
  monitorConfig:
    down-after-milliseconds: "30000"
    failover-timeout: "180000"
    parallel-syncs: "1"
```

### Multi-Zone Deployment

Use `topologySpreadConstraints` through `spec.overwrites` to spread pods evenly across availability zones on any architecture (`cluster`, `failover`, `replica`, and embedded Sentinel via `spec.sentinel.overwrites`):

```yaml
overwrites:
  - kind: StatefulSet
    patch:
      spec:
        template:
          spec:
            topologySpreadConstraints:
              - maxSkew: 1
                topologyKey: topology.kubernetes.io/zone
                whenUnsatisfiable: ScheduleAnyway
                labelSelector:
                  matchLabels:
                    app.kubernetes.io/managed-by: valkey-operator
                    app.kubernetes.io/name: prod-valkey
```

### Pod Disruption Budgets

The operator automatically creates a `PodDisruptionBudget` for every StatefulSet (`maxUnavailable: 1` per Cluster shard, `replicas - 1` for Failover/Replica, and `replicas / 2` for Sentinel). Adjust them with `spec.overwrites` (for example, setting `minAvailable` or `unhealthyPodEvictionPolicy`; see [Customizing Generated Resources](user-guide.md#customizing-generated-resources)).

## Monitoring and Observability

### Prometheus Integration

The operator runs the `oliver006/redis_exporter` sidecar on Valkey data pods by default (webhook defaults: `50m`/`128Mi` requests, `100m`/`384Mi` limits; Sentinel pods do not run an exporter). Tune exporter resources as needed:

```yaml
exporter:
  resources:
    requests:
      memory: "128Mi"
      cpu: "50m"
    limits:
      memory: "384Mi"
      cpu: "100m"
```

### ServiceMonitor Configuration

Scrape the `metrics` Service port (`9121`) using the operator's `valkeyarch` and `app.kubernetes.io/managed-by` labels:

```yaml
apiVersion: monitoring.coreos.com/v1
kind: ServiceMonitor
metadata:
  name: valkey-monitoring
  namespace: monitoring
spec:
  namespaceSelector:
    matchNames:
      - valkey-production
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
      path: /metrics
      interval: 30s
      scrapeTimeout: 10s
```

### Key Metrics to Monitor

- Memory usage vs `maxmemory` (`redis_memory_used_bytes` / `redis_memory_max_bytes`)
- Instance reachability (`redis_up`)
- CPU utilization and evicted keys (`redis_evicted_keys_total`)
- Connected clients (`redis_connected_clients`)
- Commands per second (`rate(redis_commands_processed_total[5m])`)
- Replication offset / link status (`redis_connected_slaves`, `redis_master_link_up`)
- Cluster state and slot coverage (`redis_cluster_state`, `redis_cluster_slots_ok`)

### Alerting Rules

Because the built-in exporter is `oliver006/redis_exporter`, alert expressions query `redis_*` metrics:

```yaml
groups:
  - name: valkey.rules
    rules:
      - alert: ValkeyHighMemoryUsage
        expr: redis_memory_max_bytes > 0 and (redis_memory_used_bytes / redis_memory_max_bytes) > 0.8
        for: 5m
        labels:
          severity: warning
        annotations:
          summary: "Valkey memory usage exceeds 80% of maxmemory"

      - alert: ValkeyDown
        expr: redis_up == 0
        for: 1m
        labels:
          severity: critical
        annotations:
          summary: "Valkey exporter cannot reach Valkey instance"
```

## Backup and Recovery

Valkey Operator does not provide a built-in backup or restore CRD. Configure Valkey's native RDB/AOF persistence on persistent volumes and pair it with Kubernetes CSI `VolumeSnapshot`s or off-cluster RDB exports.

### RDB Configuration

If `save` is omitted and neither `appendonly: "yes"` nor `repl-diskless-sync: "yes"` is set, the operator defaults `save` to `"60 10000 300 100 600 1"`. Note that changing `rdbchecksum` triggers a rolling pod restart:

```yaml
customConfigs:
  save: "900 1 300 10 60 10000"     # Multiple save points
  stop-writes-on-bgsave-error: "yes"
  rdbcompression: "yes"
  rdbchecksum: "yes"
```

### External Backup Strategy

Stream RDB snapshots directly out of a replica pod (or take CSI `VolumeSnapshot`s of the underlying PVCs). Avoid writing dump files to `/tmp` inside the Valkey container: `/tmp` is backed by a `1Mi` in-memory `emptyDir` volume.

```bash
# Example: stream an RDB dump from a cluster pod (or rfr-<name>-0 for failover/replica).
# The default password Secret is auto-generated on main / releases after v2.1.x;
# omit -a "$PASSWORD" --no-auth-warning if your v2.1.x instance has no default password.
PASSWORD=$(kubectl -n valkey-production get secret cluster-acl-prod-valkey-default-secret \
  -o jsonpath='{.data.password}' --ignore-not-found | base64 -d)

kubectl -n valkey-production exec drc-prod-valkey-0-0 -c valkey -- \
  valkey-cli -a "$PASSWORD" --no-auth-warning --rdb - > "backup-$(date +%Y%m%d).rdb"
```

For Cluster mode, back up one pod per shard (preferring replicas to minimize primary load). If TLS is enabled, pass `--tls --cert /tls/tls.crt --key /tls/tls.key --cacert /tls/ca.crt` to `valkey-cli`.

### RDB + AOF Persistence

Combine RDB snapshots with AOF for stronger crash durability:

```yaml
customConfigs:
  appendonly: "yes"
  appendfsync: "everysec"
  auto-aof-rewrite-percentage: "100"
  auto-aof-rewrite-min-size: "64mb"
```

## Performance Optimization

### Memory Configuration

Use Valkey's canonical `listpack` thresholds rather than legacy `ziplist` aliases:

```yaml
customConfigs:
  maxmemory-policy: "allkeys-lru"
  maxmemory-samples: "10"
  hash-max-listpack-entries: "512"
  hash-max-listpack-value: "64"
  list-max-listpack-size: "-2"
  set-max-intset-entries: "512"
  zset-max-listpack-entries: "128"
  zset-max-listpack-value: "64"
```

### Network Optimization

Note that `tcp-backlog` is read only at startup and triggers a rolling pod restart when changed:

```yaml
customConfigs:
  tcp-keepalive: "300"
  tcp-backlog: "511"
  timeout: "300"
  hz: "10"
```

### Node Selection

Pin production Valkey pods to dedicated memory-optimized nodes:

```yaml
nodeSelector:
  node-type: "memory-optimized"
  storage-type: "nvme-ssd"
```

## Operational Procedures

### Scaling Operations

Scale gradually and monitor cluster rebalancing (when scaling down shards, the operator migrates all slots off removed shards before deleting them):

```bash
# Scale cluster shards online
kubectl -n valkey-production patch valkey prod-valkey --type='merge' \
  -p='{"spec":{"replicas":{"shards":9}}}'

# Monitor rebalancing progress until STATUS returns to Ready
kubectl -n valkey-production get valkey prod-valkey -w
```

### Version Upgrades

Change `spec.version` to a newer supported version. Note that version downgrades are rejected by the admission webhook:

```bash
# Upgrade Valkey version
kubectl -n valkey-production patch valkey prod-valkey --type='merge' \
  -p='{"spec":{"version":"9.1"}}'

# Monitor rolling upgrade progress
kubectl -n valkey-production get valkey prod-valkey -w
```

### Troubleshooting Commands

```bash
# Check Valkey CR and underlying Cluster/Failover status and events
kubectl -n valkey-production describe valkey prod-valkey
kubectl -n valkey-production describe cluster prod-valkey

# View Valkey container logs
kubectl -n valkey-production logs -l app.kubernetes.io/name=prod-valkey -c valkey --tail=100

# Connect with valkey-cli (for failover/replica pods, use rfr-<name>-0;
# omit -a "$PASSWORD" --no-auth-warning if your v2.1.x instance has no default password)
PASSWORD=$(kubectl -n valkey-production get secret cluster-acl-prod-valkey-default-secret \
  -o jsonpath='{.data.password}' --ignore-not-found | base64 -d)

kubectl -n valkey-production exec -it drc-prod-valkey-0-0 -c valkey -- \
  valkey-cli -a "$PASSWORD" --no-auth-warning cluster nodes

kubectl -n valkey-production exec -it drc-prod-valkey-0-0 -c valkey -- \
  valkey-cli -a "$PASSWORD" --no-auth-warning --stat
```

### Maintenance Windows

Schedule disruptive maintenance during low-traffic periods:

1. Verify all shards/replicas and PodDisruptionBudgets are healthy before starting.
2. For offline maintenance, you can pause an instance by adding the `buf.red/pause-timestamp` annotation under `spec.podAnnotations` (this scales StatefulSet and embedded Sentinel replicas to `0` and sets `.status.phase` to `Paused`; remove the annotation to resume).
3. For online upgrades, scaling, or Sentinel password rotation, apply one change at a time and wait until `STATUS` returns to `Ready`.
4. Verify cluster health, replication links, and client connectivity after each change.

### Disaster Recovery

Maintain tested runbooks for common scenarios:

1. Node failure recovery (verify anti-affinity and replica promotion)
2. Zone outage recovery (verify multi-zone spread and Sentinel quorum)
3. Complete cluster rebuild from CSI `VolumeSnapshot` or off-cluster RDB backups
4. Credential rotation for `default`, custom `User` accounts, and Sentinel nodes

## Configuration Validation

Validate manifests against the CRD schema and the operator's admission webhooks (`--dry-run=server` runs full validation for `customConfigs`, `overwrites`, NodePort conflicts, and version upgrades without persisting changes):

```bash
# Validate YAML syntax locally
kubectl apply --dry-run=client -f cluster.yaml

# Validate with the API server and operator webhooks
kubectl apply --dry-run=server -f cluster.yaml
```
