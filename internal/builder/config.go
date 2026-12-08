/*
Copyright 2024 chideat.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package builder

import (
	"reflect"
	"sort"
	"strings"

	"github.com/chideat/valkey-operator/internal/builder/configtable"
	"github.com/chideat/valkey-operator/internal/util"
	"github.com/chideat/valkey-operator/pkg/version"
)

var MustQuoteValkeyConfig = map[string]struct{}{
	"tls-protocols": {},
}

var MustUpperValkeyConfig = map[string]struct{}{
	"tls-ciphers":      {},
	"tls-ciphersuites": {},
	"tls-protocols":    {},
}

var SentinelMonitorDefaultConfigs = map[string]string{
	"down-after-milliseconds": "30000",
	"failover-timeout":        "180000",
	"parallel-syncs":          "1",
}

const (
	ValkeyConfig_MaxMemory               = "maxmemory"
	ValkeyConfig_MaxMemoryPolicy         = "maxmemory-policy"
	ValkeyConfig_ReplBacklogSize         = "repl-backlog-size"
	ValkeyConfig_ClientOutputBufferLimit = "client-output-buffer-limit"
	ValkeyConfig_Save                    = "save"
	ValkeyConfig_RenameCommand           = "rename-command"
	ValkeyConfig_Appendonly              = "appendonly"
	ValkeyConfig_ReplDisklessSync        = "repl-diskless-sync"
)

type ValkeyConfigSettingRule string

const (
	OK             ValkeyConfigSettingRule = "OK"
	RequireRestart ValkeyConfigSettingRule = "Restart"
	Forbid         ValkeyConfigSettingRule = "Forbid"
)

var ValkeyConfigRestartPolicy = map[string]ValkeyConfigSettingRule{
	// forbid
	"include":          Forbid,
	"bind":             Forbid,
	"protected-mode":   Forbid,
	"port":             Forbid,
	"tls-port":         Forbid,
	"tls-cert-file":    Forbid,
	"tls-key-file":     Forbid,
	"tls-ca-cert-file": Forbid,
	"tls-ca-cert-dir":  Forbid,
	"unixsocket":       Forbid,
	"unixsocketperm":   Forbid,
	"unixsocketgroup":  Forbid,
	"daemonize":        Forbid,
	"supervised":       Forbid,
	"pidfile":          Forbid,
	"logfile":          Forbid,
	"syslog-enabled":   Forbid,
	"syslog-ident":     Forbid,
	"syslog-facility":  Forbid,
	"always-show-logo": Forbid,
	"dbfilename":       Forbid,
	"appendfilename":   Forbid,
	"appenddirname":    Forbid,
	"dir":              Forbid,
	"slaveof":          Forbid,
	"replicaof":        Forbid,
	"gopher-enabled":   Forbid,
	// "ignore-warnings":       Forbid,
	"aclfile":     Forbid,
	"requirepass": Forbid,
	// masterauth/masteruser are the 7.2 spellings; 8.0 renamed them to primaryauth/primaryuser
	// and kept the old names as aliases. Both spellings must be forbidden, or a custom config
	// could reintroduce a plaintext password through the alias the filter does not know about.
	"masterauth":               Forbid,
	"masteruser":               Forbid,
	"primaryauth":              Forbid,
	"primaryuser":              Forbid,
	"tls-key-file-pass":        Forbid,
	"tls-client-key-file-pass": Forbid,
	"tls-alt-cert-file":        Forbid, // Valkey 9.2 second certificate, no file mounted for it
	"tls-alt-key-file":         Forbid,
	"tls-alt-key-file-pass":    Forbid,
	"slave-announce-ip":        Forbid,
	"replica-announce-ip":      Forbid,
	"slave-announce-port":      Forbid,
	"replica-announce-port":    Forbid,
	"cluster-enabled":          Forbid,
	"cluster-config-file":      Forbid,
	"cluster-port":             Forbid, // the pods expose and announce the default bus port

	// RequireRestart
	"tcp-backlog":         RequireRestart,
	"databases":           RequireRestart,
	"rename-command":      RequireRestart,
	"rdbchecksum":         RequireRestart,
	"io-threads":          RequireRestart,
	"io-threads-do-reads": RequireRestart,
	"loadmodule":          RequireRestart,
	// Valkey 9.2 reads it only at startup and refuses CONFIG SET
	"forkless-infrastructure-enabled": RequireRestart,
	// The other configs Valkey 7.2 to 9.2 read only at startup (IMMUTABLE_CONFIG)
	"aof-rewrite-cpulist":      RequireRestart,
	"aof_rewrite_cpulist":      RequireRestart,
	"bgsave-cpulist":           RequireRestart,
	"bgsave_cpulist":           RequireRestart,
	"bio-cpulist":              RequireRestart,
	"bio_cpulist":              RequireRestart,
	"server-cpulist":           RequireRestart,
	"server_cpulist":           RequireRestart,
	"cluster-databases":        RequireRestart,
	"disable-thp":              RequireRestart,
	"enable-debug-assert":      RequireRestart,
	"enable-debug-command":     RequireRestart,
	"enable-module-command":    RequireRestart,
	"enable-protected-configs": RequireRestart,
	"hash-seed":                RequireRestart,
	"mptcp":                    RequireRestart,
	"repl-mptcp":               RequireRestart,
	"rdma-completion-vector":   RequireRestart,
	"rdma-rx-size":             RequireRestart,
	"set-proc-title":           RequireRestart,
	"socket-mark-id":           RequireRestart,
}

// IsForbiddenValkeyConfig reports whether a config directive may never be rendered into a
// config file from user-supplied input.
//
// The lookup is deliberately case- and space-insensitive. Valkey parses directive names
// case-insensitively, so "RequirePass" and "requirepass" configure the same thing; matching
// only the exact lowercase spelling would let a differently-cased key carry a plaintext
// password straight into a ConfigMap.
func IsForbiddenValkeyConfig(key string) bool {
	return ValkeyConfigRestartPolicy[strings.ToLower(strings.TrimSpace(key))] == Forbid
}

// IsACLConfig reports whether a config directive defines ACL users or roles ("role" exists
// from Valkey 9.2). The cluster and failover nodes always start with --aclfile, where the
// operator writes the accounts of the User resources, and Valkey refuses to start when the
// config file defines users or roles as well, so their renderers must drop these. Sentinel
// nodes run without an ACL file and accept them, which is why they are not Forbid.
func IsACLConfig(key string) bool {
	switch strings.ToLower(strings.TrimSpace(key)) {
	case "user", "role":
		return true
	}
	return false
}

// startupValkeyConfigs are the configs the start scripts of the cluster and failover nodes
// (cmd/run_cluster.sh, cmd/run_failover.sh) set themselves: tls-cluster and tls-replication
// on the command line of a TLS instance, the cluster-announce ones from announce.conf, and
// replica-priority per pod of a failover instance, whose custom value the script drops.
// After a restart such a config has the script's value, not its default.
var startupValkeyConfigs = map[string]struct{}{
	"tls-cluster":               {},
	"tls-replication":           {},
	"cluster-announce-ip":       {},
	"cluster-announce-port":     {},
	"cluster-announce-bus-port": {},
	"cluster-announce-tls-port": {},
	"replica-priority":          {},
	"slave-priority":            {},
}

// ResetRemovedValkeyConfigs works out how the running nodes of Valkey ver get back, for each
// config removed from their config file, the value a restart would give them. It returns the
// value to CONFIG SET for each removed config that has a default, and restart when some
// removed config can only be reset by a restart: Valkey reads it only at startup, a start
// script sets it, or its default for ver is not known.
//
// Two kinds of removed config need neither: a name ver accepts only as deprecated, which
// never had an effect, and a config whose name, or an alias of it, is still set in kept, the
// new config, because the kept value applies.
func ResetRemovedValkeyConfigs(ver version.ValkeyVersion, removed, kept ValkeyConfig) (resets map[string]string, restart bool) {
	keptNames := make(map[string]struct{}, len(kept))
	for key := range kept {
		keptNames[configtable.Canonical(ver, key)] = struct{}{}
	}
	for key := range removed {
		key = strings.ToLower(strings.TrimSpace(key))
		canonical := configtable.Canonical(ver, key)
		if _, ok := keptNames[canonical]; ok || configtable.IsDeprecated(ver, key) {
			continue
		}
		_, startup := startupValkeyConfigs[canonical]
		value, ok := configtable.Default(ver, key)
		if startup || !ok || ValkeyConfigRestartPolicy[key] == RequireRestart {
			restart = true
			continue
		}
		if resets == nil {
			resets = map[string]string{}
		}
		resets[key] = value
	}
	return resets, restart
}

type ValkeyConfigValues []string

func (v *ValkeyConfigValues) String() string {
	if v == nil {
		return ""
	}
	sort.Strings(*v)
	return strings.Join(*v, " ")
}

// ValkeyConfig
type ValkeyConfig map[string]ValkeyConfigValues

// LoadValkeyConfig
func LoadValkeyConfig(data string) (ValkeyConfig, error) {
	conf := ValkeyConfig{}
	for line := range strings.SplitSeq(data, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}

		fields := strings.SplitN(line, " ", 2)
		if len(fields) != 2 {
			continue
		}
		key := fields[0]
		// filter unsupported config
		if IsForbiddenValkeyConfig(key) {
			continue
		}
		val := strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(fields[1]), `"`), `"`)
		conf[key] = append(conf[key], val)
	}
	return conf, nil
}

// Diff return diff two n ValkeyConfig
func (o ValkeyConfig) Diff(n ValkeyConfig) (added, changed, deleted map[string]ValkeyConfigValues) {
	if len(n) == 0 {
		return nil, nil, o
	}
	if len(o) == 0 {
		return n, nil, nil
	}

	if reflect.DeepEqual(o, n) {
		return nil, nil, nil
	}

	added, changed, deleted = map[string]ValkeyConfigValues{}, map[string]ValkeyConfigValues{}, map[string]ValkeyConfigValues{}
	for key, vals := range n {
		val := util.UnifyValueUnit(vals.String())
		if oldVals, ok := o[key]; ok {
			if util.UnifyValueUnit(oldVals.String()) != val {
				changed[key] = vals
			}
		} else {
			added[key] = vals
		}
	}
	for key, vals := range o {
		if _, ok := n[key]; !ok {
			deleted[key] = vals
		}
	}
	return
}
