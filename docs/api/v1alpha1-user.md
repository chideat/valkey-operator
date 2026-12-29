# User API Reference

## Overview

The `User` resource (`valkey.buf.red/v1alpha1`, plural `users`, short name `vku`, namespace-scoped) declaratively manages Valkey Access Control List (ACL) accounts and synchronizes them to both running Valkey nodes (`ACL SETUSER` / `ACL DELUSER`) and the instance's ACL ConfigMap.

For every Valkey instance, the operator automatically creates the built-in `operator` `User` resource (`accountType: system`) for internal management, and on `main` / releases after `v2.1.x` also auto-creates a `default` `User` resource (`accountType: custom`) with a generated password for client access (on `v2.1.x`, create a `default` `User` yourself if you want password authentication for `default`).

`kubectl get vku` displays the columns: `Instance`, `username`, `phase`, and `Age`.

## Resource Definition

```yaml
apiVersion: valkey.buf.red/v1alpha1
kind: User
metadata:
  name: my-user
  namespace: default
spec:
  # User specification
status:
  # User status
```

## UserSpec

| Field | Type | Required | Description |
|-------|------|----------|-------------|
| `accountType` | `AccountType` | No | Account type: `system` or `custom`. If omitted, treated as `custom`. |
| `arch` | [`core.Arch`](./core-types.md#arch) | No (required in practice) | Target instance architecture: `failover`, `cluster`, or `replica`. Must match the target instance's architecture. |
| `username` | `string` | Yes | Valkey ACL username (use `[0-9a-zA-Z-]` up to 31 characters). `"operator"` is reserved exclusively for `accountType: system`. |
| `passwordSecrets` | `[]string` | Yes (enforced by webhook and controller) | Non-empty list of Secret names in the same namespace. Each Secret must set **exactly one** of `password` (plaintext: 8–32 characters using `[a-zA-Z0-9~!@#$%^&*()-_=+?]`, containing at least one letter, one digit, and one special character) or `password-sha256` (64-character hex SHA-256 digest applied as `#<hash>`; not allowed for `system` accounts). Multiple Secrets may be listed simultaneously for zero-downtime password rotation, and in-place Secret updates sync automatically. See [Storing only a hash of the password](../guides/user-guide.md#storing-only-a-hash-of-the-password). |
| `aclRules` | `string` | Conditional | Space-separated Valkey ACL rule string. Normalized by the mutating webhook. For `custom` accounts, the validator requires at least one enabled command/category and at least one key or channel pattern. |
| `instanceName` | `string` | Yes | Name of the target Valkey instance in the same namespace (`1`–`63` characters). When webhooks are enabled, the target `Cluster` or `Failover` resource must already exist on create. |

## AccountType Values

- `system` — Operator-managed internal account. Must use `username: operator`, must keep `acl` commands enabled, cannot use database rules (`db=`, `resetdbs`), and cannot use `password-sha256` Secrets. Protected from deletion by the `buf.red/user-finalizer` finalizer while the owning instance exists.
- `custom` — Application or user account. The mutating webhook automatically strips `+acl` and appends `-acl` if `acl` is enabled, and the validator rejects `acl` and `acl|*` commands.

## UserStatus

| Field | Type | Description |
|-------|------|-------------|
| `phase` | `UserPhase` | Canonical current phase of the `User` resource (`Ready`, `Pending`, or `Fail`). |
| `Phase` | `UserPhase` | Deprecated legacy mirror of `phase` (Go field `OldPhase`), written in lockstep for backward compatibility with older tooling. New clients should read `phase`. |
| `message` | `string` | Status or error details (cleared when `phase` becomes `Ready`). |
| `aclRules` | `string` | Present in the CRD schema (not currently populated by the `User` controller; check `spec.aclRules` for the webhook-normalized rules). |

## UserPhase Values

- `Ready` — User credentials and ACL rules have been applied to all nodes and persisted to the ACL ConfigMap.
- `Pending` — Target Valkey instance or nodes are not yet ready; the controller requeues and retries automatically.
- `Fail` — Validation, Secret loading, version-gate check, or ACL reconciliation failed (see `status.message`).

## Lifecycle and Ownership

- On create/update, the mutating webhook stamps `app.kubernetes.io/managed-by: valkey-operator`, `buf.red/name: <instanceName>`, and `ownerReferences` pointing to the parent `Cluster`/`Failover` (and its `Valkey` owner), so deleting the Valkey instance garbage-collects its `User` resources.
- Once a `User` reaches `Ready`, the controller attaches the `buf.red/user-finalizer` finalizer to the `User` and to its referenced password Secrets (also setting `ownerReferences` on those Secrets). Deleting a custom `User` runs `ACL DELUSER` on every node, removes the entry from the ACL ConfigMap, and removes the finalizers.
- On `arch: cluster`, the controller automatically adds the commands cluster clients require (`+cluster|slots`, `+cluster|nodes`, `+cluster|info`, `+cluster|keyslot`, `+cluster|getkeysinslot`, `+cluster|countkeysinslot`) when applying ACLs.

## ACL Rules

`spec.aclRules` accepts space-separated tokens following Valkey ACL syntax:

- **Commands and categories:** `allcommands`, `nocommands`, `+@<category>`, `-@<category>`, `+<command>`, `-<command>` (supports subcommands like `+config|get`).
- **Supported categories:** `keyspace`, `read`, `write`, `set`, `sortedset`, `list`, `hash`, `string`, `bitmap`, `hyperloglog`, `geo`, `stream`, `pubsub`, `admin`, `fast`, `slow`, `blocking`, `dangerous`, `connection`, `transaction`, `scripting`, `pathhash` (Valkey 9.2+), `all`.
- **Keys:** `allkeys`, `~<pattern>` (read+write), `%R~<pattern>` (read-only), `%W~<pattern>` (write-only).
- **Pub/Sub channels:** `allchannels`, `&<pattern>`.
- **Databases (Valkey 9.1+):** `db=<id>[,<id>...]`, `alldbs`, `resetdbs`.

Examples:

- `+@all` — Allow all commands (the mutating webhook appends `-acl` for `custom` users)
- `-@dangerous` — Deny dangerous commands
- `~*` — Allow access to all keys
- `&*` — Allow access to all channels
- `+@read -@write` — Read-only access
- `db=0,2` — Allow access to databases 0 and 2 only (Valkey 9.1 or later)
- `-@pathhash` — Deny the `PH*` commands of the Path Hash type (Valkey 9.2 or later)

### Database Rules

From Valkey 9.1, a user can be limited to some of the instance's databases:

| Rule | Meaning |
|------|---------|
| `db=<id>[,<id>...]` | Allow only the listed databases, for example `db=2,3`. Ids are integers from 0 to 2147483647. A later `db=` replaces an earlier one |
| `alldbs` | Allow every database. This is the default, so the operator leaves it out of the rules it writes |
| `resetdbs` | Allow no database |

The last of these rules in `aclRules` wins, as in `ACL SETUSER`. The operator writes the list sorted and without duplicates: `db=3,2,3` becomes `db=2,3`.

Database rules (`db=` and `resetdbs`) need Valkey 9.1 or later, which the operator checks, because an older Valkey refuses them:

- The admission webhook rejects a `User` with database rules whose instance's image is an older Valkey. An image tagged `latest` is taken as 9.2. When the version cannot be read from the image tag (an image by digest, a custom tag), the `User` is admitted with a warning.
- Before it applies a `User`, the operator checks the lowest version among the instance's image and its running nodes, so a user with database rules is not applied while an upgrade to 9.1 is in progress or when the version is unknown. The `User` is then `Fail`, its `message` says why, and the operator retries until the instance runs 9.1.

A malformed rule, such as `db=`, `db=a`, `db=1,,2` or `db=-1`, is rejected.

The system account (`operator`) cannot have database rules, because the operator works on keys in every database. Like any user without a database rule, it has `alldbs`.

Valkey checks a command that names a database, such as `SELECT`, `SWAPDB` or `MOVE`, against these rules, and a command on keys against the current database. `FLUSHDB` empties only the selected database, so `+flushdb` with `db=` lets a user empty only its own databases, while `FLUSHALL`, which empties every database, needs access to all of them. See the [Valkey ACL documentation](https://valkey.io/topics/acl/) for the details.

### The Path Hash Category

Valkey 9.2 adds the category `pathhash`, which holds the `PH*` commands of the Path Hash type. Rules on it (`+@pathhash`, `-@pathhash`) need Valkey 9.2 or later, and the operator checks them as it checks the database rules: the admission webhook rejects them for an instance whose image is older, and the operator applies them only once every node runs 9.2.

## Example

```yaml
apiVersion: v1
kind: Secret
metadata:
  name: app-user-password
  namespace: valkey-system
type: Opaque
stringData:
  # Must be 8-32 chars with at least one letter, digit, and special char (~!@#$%^&*()-_=+?)
  password: "AppUserPass1!"
---
apiVersion: valkey.buf.red/v1alpha1
kind: User
metadata:
  name: app-user
  namespace: valkey-system
spec:
  accountType: custom
  arch: cluster
  username: myapp
  passwordSecrets:
    - app-user-password
  aclRules: "+@read ~app:* &notification:*"
  instanceName: my-cluster
```

To keep only a hash of the password in the cluster, the Secret holds `password-sha256` instead of `password`. Password strength is not checked in that case, so use a long random password:

```bash
read -rs P; H=$(printf '%s' "$P" | sha256sum | cut -d' ' -f1); unset P
kubectl -n valkey-system create secret generic app-user-password --from-literal=password-sha256=$H
```

## Common ACL Patterns

### Read-Only User

```yaml
spec:
  aclRules: "+@read -@write ~*"
```

### Application User with Limited Access

```yaml
spec:
  aclRules: "+@all -@dangerous ~app:* &notifications:*"
```

### Application User Limited to Its Databases (Valkey 9.1 or later)

```yaml
spec:
  aclRules: "+@all -@dangerous +flushdb ~app:* &* db=2,3"
```

### Admin User

For `custom` accounts, the mutating webhook automatically appends `-acl` so custom users cannot modify ACL definitions:

```yaml
spec:
  aclRules: "+@all ~* &*"
```

### Monitoring User

```yaml
spec:
  aclRules: "+info +ping +client +config|get ~*"
```
