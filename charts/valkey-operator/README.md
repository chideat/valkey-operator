# Valkey Operator Helm Chart

**Valkey Operator** is a production-ready Kubernetes operator for [Valkey](https://valkey.io/). From a single declarative `Valkey` custom resource (`rds.valkey.buf.red/v1alpha1`), it deploys and manages **Valkey Cluster**, **Valkey Sentinel (failover)**, and **standalone / primary-replica** instances — automating online slot rebalancing, data-safe rolling upgrades, declarative ACLs, TLS via cert-manager, Prometheus observability, and safe resource customization.

**Documentation:** <https://chideat.github.io/valkey-operator/> · **Source:** <https://github.com/chideat/valkey-operator> · **Issues:** <https://github.com/chideat/valkey-operator/issues>

> **Project note:** Valkey Operator (`chideat/valkey-operator`) is an independent open-source project under the Apache 2.0 license using the `rds.valkey.buf.red` and `valkey.buf.red` API groups. It is separate from [valkey-io/valkey-operator](https://github.com/valkey-io/valkey-operator).

---

## Key Features

- **Unified CRD Across Topologies**: Manage sharded **Cluster** (`arch: cluster`, 3–128 shards), **Sentinel Failover** (`arch: failover`, embedded or external Sentinel), and **Standalone / Replica** (`arch: replica`) through one `Valkey` CRD, plus standalone `Sentinel` and declarative `User` ACL CRDs (`valkey.buf.red/v1alpha1`).
- **Online Cluster Scaling & Slot Rebalancing**: Add or remove shards online while clients stay connected, with automated slot migration (`IMPORTING`/`MIGRATING`), `nodes.conf` persistence, and partition-safe guardrails.
- **Data-Safe Rolling Upgrades**: Upgrade across Valkey `7.2`–`9.2` by updating `spec.version`, with lowest-version-compatible config rendering, controlled `preStop` primary handover, and recovery guards against empty-node promotion.
- **Live Config Reload & Admission Validation**: Per-version Valkey config validation (`7.2`–`9.2`); mutable settings apply live via `CONFIG SET` and rolling restarts trigger only for startup-only directives.
- **Security by Default**: Runs Valkey pods under Kubernetes `restricted` Pod Security Standards (`runAsNonRoot`, `readOnlyRootFilesystem`, dropped `ALL` capabilities, `RuntimeDefault` seccomp), supports declarative `User` ACLs (including SHA-256 secrets and multi-Secret zero-downtime password rotation), and automates end-to-end TLS via [cert-manager](https://cert-manager.io/).
- **Observability & Flexible Networking**: Built-in Prometheus `redis_exporter` sidecar (`:9121/metrics`) on Valkey pods, optional operator `ServiceMonitor`, automatic `PodDisruptionBudget`s, `ClusterIP` / `NodePort` / `LoadBalancer` access, IPv4/IPv6 support, and safe `spec.overwrites` strategic merge patches.

---

## Prerequisites

- **Kubernetes**: `1.34`–`1.37` (tested end-to-end on `kind` across Kubernetes `1.34`–`1.37`)
- **Helm**: `3.8+` (for OCI chart support)
- **cert-manager**: Installed in the cluster by default for admission webhook TLS certificates ([installation guide](https://cert-manager.io/docs/installation/))

---

## Installing the Chart

Install the latest release from the OCI registry:

```bash
helm install valkey-operator oci://ghcr.io/chideat/charts/valkey-operator \
  --namespace valkey-system \
  --create-namespace
```

Wait for the operator Deployment to become ready and confirm CRDs are registered:

```bash
kubectl -n valkey-system rollout status deployment/valkey-operator
kubectl get crd | grep valkey
```

To pin a specific release (chart versions match operator release tags without the `v` prefix, e.g., chart `2.1.2` deploys operator `v2.1.2`):

```bash
helm install valkey-operator oci://ghcr.io/chideat/charts/valkey-operator \
  --version 2.1.2 \
  --namespace valkey-system \
  --create-namespace
```

### Offline Rendering (CI / GitOps)

By default, `certManager.preflightCheck.enabled=true` checks the cluster for the `certificates.cert-manager.io` CRD and aborts installation if it is missing. When running `helm template` without a live cluster connection, disable the preflight check:

```bash
helm template valkey-operator oci://ghcr.io/chideat/charts/valkey-operator \
  --namespace valkey-system \
  --set certManager.preflightCheck.enabled=false
```

### Running Without cert-manager

To keep admission webhooks enabled while managing webhook TLS certificates externally:

1. Create the TLS Secret `<fullname>-webhook-server-cert` (default: `valkey-operator-webhook-server-cert`) in the operator namespace.
2. Pass your base64-encoded CA bundle at install time:

```bash
helm install valkey-operator oci://ghcr.io/chideat/charts/valkey-operator \
  --namespace valkey-system \
  --create-namespace \
  --set certManager.enabled=false \
  --set webhook.caBundle="<base64-encoded-ca-pem>"
```

### Private Registry / Air-Gapped Environments

Override both the operator image and the default images used for managed Valkey instances and exporters:

```bash
helm install valkey-operator oci://ghcr.io/chideat/charts/valkey-operator \
  --namespace valkey-system \
  --create-namespace \
  --set image.registry=registry.example.com \
  --set image.repository=platform/valkey-operator \
  --set operatorConfig.defaultRegistry=registry.example.com \
  --set operatorConfig.valkeyImageName=platform/valkey \
  --set operatorConfig.defaultExporterImageName=platform/redis_exporter \
  --set-string 'operatorConfig.valkeyVersionMap={"9.1":"9.1-alpine"}'
```

---

## Quickstart: Deploy a Valkey Instance

Create a 3-shard Valkey Cluster (1 primary + 1 replica per shard; requires at least 2 schedulable nodes under the default `AntiAffinityInShard` policy):

```yaml
apiVersion: rds.valkey.buf.red/v1alpha1
kind: Valkey
metadata:
  name: valkey-cluster
  namespace: default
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

> **Note:** `spec.replicas.replicasOfShard` counts **total pods per shard, including the primary** (`1` = primary only; `2` = 1 primary + 1 replica). For a single-node test cluster, use [standalone.yaml](https://raw.githubusercontent.com/chideat/valkey-operator/main/docs/examples/basic/standalone.yaml) or set `replicasOfShard: 1`.

Watch until `STATUS` reaches `Ready`, then verify connectivity:

```bash
kubectl get valkey valkey-cluster -w

# On releases after v2.1.x, the operator auto-generates a password for the default user.
# On v2.1.x, this Secret does not exist and default connects without a password.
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

Looking for **Valkey Sentinel (failover)** or **production examples** with persistence, TLS, and ACLs? See:

- [Valkey Cluster on Kubernetes](https://chideat.github.io/valkey-operator/guides/valkey-cluster-on-kubernetes/)
- [Valkey Sentinel on Kubernetes](https://chideat.github.io/valkey-operator/guides/valkey-sentinel-on-kubernetes/)
- [Examples Library](https://chideat.github.io/valkey-operator/examples/)

---

## Upgrading the Chart

> **Important:** Helm installs CRDs from `crds/` on initial install and **does not** upgrade them during `helm upgrade`. Before upgrading to a release that updates CRD schemas or adds new Valkey versions, apply the CRDs from the matching release tag:

```bash
# Replace vX.Y.Z with the target release tag
kubectl apply -k "https://github.com/chideat/valkey-operator/config/crd?ref=vX.Y.Z"

helm upgrade valkey-operator oci://ghcr.io/chideat/charts/valkey-operator \
  --namespace valkey-system
```

---

## Uninstalling the Chart

```bash
helm uninstall valkey-operator --namespace valkey-system
```

CRDs are retained by Helm on uninstall to protect running Valkey workloads. To remove them manually after deleting all Valkey custom resources:

```bash
kubectl delete crd \
  clusters.valkey.buf.red \
  failovers.valkey.buf.red \
  sentinels.valkey.buf.red \
  users.valkey.buf.red \
  valkeys.rds.valkey.buf.red
```

---

## Configuration

Inspect all defaults directly from the OCI chart with:

```bash
helm show values oci://ghcr.io/chideat/charts/valkey-operator
```

### Global Parameters

| Parameter | Description | Default |
|---|---|---|
| `nameOverride` | Override the chart name | `""` |
| `fullnameOverride` | Override the full release name | `""` |

### Operator Image Parameters

| Parameter | Description | Default |
|---|---|---|
| `image.registry` | Operator image registry | `"ghcr.io"` |
| `image.repository` | Operator image repository | `"chideat/valkey-operator"` |
| `image.tag` | Operator image tag (defaults to chart `appVersion`) | `""` |
| `image.pullPolicy` | Operator image pull policy (`Always`, `IfNotPresent`, `Never`) | `"IfNotPresent"` |
| `imagePullSecrets` | Secrets used to pull private operator images | `[]` |

### Service Account & RBAC Parameters

| Parameter | Description | Default |
|---|---|---|
| `serviceAccount.create` | Whether to create a ServiceAccount | `true` |
| `serviceAccount.name` | ServiceAccount name (auto-generated if empty) | `""` |
| `serviceAccount.annotations` | Additional annotations on the ServiceAccount | `{}` |
| `rbac.create` | Whether to create ClusterRole/Role and bindings | `true` |

### Deployment Parameters

| Parameter | Description | Default |
|---|---|---|
| `replicaCount` | Number of operator controller replicas | `1` |
| `resources.limits.cpu` | CPU limit for the operator container | `"500m"` |
| `resources.limits.memory` | Memory limit for the operator container | `"256Mi"` |
| `resources.requests.cpu` | CPU request for the operator container | `"100m"` |
| `resources.requests.memory` | Memory request for the operator container | `"64Mi"` |
| `nodeSelector` | Node selector for the operator pod | `{}` |
| `tolerations` | Tolerations for the operator pod | `[]` |
| `affinity` | Affinity rules for the operator pod | `{}` |
| `podAnnotations` | Extra annotations for the operator pod | `{}` |
| `podLabels` | Extra labels for the operator pod | `{}` |
| `podSecurityContext` | Pod-level security context | `{"seccompProfile":{"type":"RuntimeDefault"}}` |
| `securityContext` | Container-level security context | `{"allowPrivilegeEscalation":false,"capabilities":{"drop":["ALL"]}}` |
| `terminationGracePeriodSeconds` | Termination grace period (seconds) | `10` |
| `leaderElect.enabled` | Enable leader election (recommended for HA) | `true` |

### Webhook & cert-manager Parameters

| Parameter | Description | Default |
|---|---|---|
| `webhook.enabled` | Enable admission webhook manifests and TLS mount | `true` |
| `webhook.port` | Webhook server listening port | `9443` |
| `webhook.certPath` | Path to the mounted webhook TLS certificate directory | `"/tmp/k8s-webhook-server/serving-certs"` |
| `webhook.caBundle` | Base64-encoded CA bundle (required when `webhook.enabled=true` and `certManager.enabled=false`) | `""` |
| `certManager.enabled` | Enable cert-manager `Issuer` and `Certificate` for webhook TLS | `true` |
| `certManager.preflightCheck.enabled` | Verify `certificates.cert-manager.io` CRD exists before installing (set `false` for `helm template`) | `true` |

### Metrics, Health Probe & Prometheus ServiceMonitor Parameters

| Parameter | Description | Default |
|---|---|---|
| `metrics.enabled` | Enable the operator HTTPS metrics endpoint | `true` |
| `metrics.bindAddress` | Metrics endpoint bind address | `":8443"` |
| `metrics.service.port` | Metrics Service port | `8443` |
| `healthProbe.bindAddress` | Health/readiness probe bind address | `":8081"` |
| `serviceMonitor.enabled` | Create a Prometheus Operator `ServiceMonitor` for the operator | `false` |
| `serviceMonitor.interval` | Prometheus scrape interval | `"30s"` |
| `serviceMonitor.scrapeTimeout` | Prometheus scrape timeout | `"10s"` |
| `serviceMonitor.labels` | Additional labels on the `ServiceMonitor` | `{}` |

### Operator Default Image Settings

These values configure the default images used by the operator when reconciling managed Valkey instances.

| Parameter | Description | Default |
|---|---|---|
| `operatorConfig.defaultRegistry` | Default registry prefix for managed Valkey and exporter images | `""` |
| `operatorConfig.valkeyImageName` | Default Valkey image name | `"valkey/valkey"` |
| `operatorConfig.valkeyVersionMap` | JSON map overriding Valkey version-to-tag mappings (e.g. `'{"9.1":"9.1-alpine"}'`) | `"{}"` |
| `operatorConfig.defaultExporterImageName` | Default Prometheus exporter image name | `"oliver006/redis_exporter"` |
| `operatorConfig.defaultExporterVersion` | Default Prometheus exporter image tag | `"v1.99.0-alpine"` |

---

## Supported Versions

| Valkey Version | Kubernetes Versions | Status |
|---|---|---|
| `7.2.x` | `1.34`, `1.35`, `1.36`, `1.37` | Stable |
| `8.0.x` | `1.34`, `1.35`, `1.36`, `1.37` | Stable |
| `8.1.x` | `1.34`, `1.35`, `1.36`, `1.37` | Stable |
| `9.0.x` | `1.34`, `1.35`, `1.36`, `1.37` | Stable |
| `9.1.x` | `1.34`, `1.35`, `1.36`, `1.37` | Stable |
| `9.2.x` | `1.34`, `1.35`, `1.36`, `1.37` | Stable (`main` / post-`v2.1.x`) |

---

## Documentation & Community

- **Full Documentation**: <https://chideat.github.io/valkey-operator/>
- **User Guide**: <https://chideat.github.io/valkey-operator/guides/user-guide/>
- **Best Practices**: <https://chideat.github.io/valkey-operator/guides/best-practices/>
- **API Reference**: <https://chideat.github.io/valkey-operator/api/>
- **FAQ**: <https://chideat.github.io/valkey-operator/faq/>
- **GitHub Repository**: <https://github.com/chideat/valkey-operator>
- **Bug Reports & Feature Requests**: <https://github.com/chideat/valkey-operator/issues>
- **License**: [Apache License 2.0](https://github.com/chideat/valkey-operator/blob/main/LICENSE)
