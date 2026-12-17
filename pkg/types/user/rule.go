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

package user

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/chideat/valkey-operator/pkg/version"
)

var (
	allowedCategories = []string{
		"keyspace", "read", "write", "set", "sortedset", "list", "hash", "string",
		"bitmap", "hyperloglog", "geo", "stream", "pubsub", "admin", "fast", "slow",
		"blocking", "dangerous", "connection", "transaction", "scripting", "pathhash", "all",
	}
)

// Rule acl rules
type Rule struct {
	// Categories
	Categories []string `json:"categories,omitempty"`
	// DisallowedCategories
	DisallowedCategories []string `json:"disallowedCategories,omitempty"`
	// AllowedCommands supports <command> and <command>|<subcommand>
	AllowedCommands []string `json:"allowedCommands,omitempty"`
	// DisallowedCommands supports <command> and <command>|<subcommand>
	DisallowedCommands []string `json:"disallowedCommands,omitempty"`
	// KeyPatterns support multi patterns
	KeyPatterns []string `json:"keyPatterns,omitempty"`
	// KeyReadPatterns >= 7.0 support key read patterns
	KeyReadPatterns []string `json:"keyReadPatterns,omitempty"`
	// KeyWritePatterns >= 7.0 support key write patterns
	KeyWritePatterns []string `json:"keyWritePatterns,omitempty"`
	// Channels >= 7.0 support channel patterns
	Channels []string `json:"channels,omitempty"`
	// Databases >= 9.1 limits the user to these database ids (db=<id>[,<id>...]),
	// sorted and without duplicates. Empty means every database (alldbs), unless
	// NoDatabases is set.
	Databases []int `json:"databases,omitempty"`
	// NoDatabases >= 9.1 removes the access to every database (resetdbs).
	NoDatabases bool `json:"noDatabases,omitempty"`
}

// NewRule
func NewRule(val string) (*Rule, error) {
	if val == "" {
		return &Rule{}, nil
	}

	r := Rule{}
	for _, v := range strings.Fields(val) {
		if strings.ToLower(v) == "allcommands" {
			if !slices.Contains(r.Categories, "all") {
				r.Categories = append([]string{"all"}, r.Categories...)
			}
		} else if strings.ToLower(v) == "nocommands" {
			if !slices.Contains(r.DisallowedCategories, "all") {
				r.DisallowedCategories = append([]string{"all"}, r.DisallowedCategories...)
			}
		} else if strings.HasPrefix(v, "+@") {
			v = strings.TrimPrefix(v, "+@")
			if !slices.Contains(r.Categories, v) {
				r.Categories = append(r.Categories, v)
			}
		} else if strings.HasPrefix(v, "-@") {
			v = strings.TrimPrefix(v, "-@")
			if !slices.Contains(r.DisallowedCategories, v) {
				r.DisallowedCategories = append(r.DisallowedCategories, v)
			}
		} else if strings.HasPrefix(v, "-") {
			v = strings.TrimPrefix(v, "-")
			if !slices.Contains(r.DisallowedCommands, v) {
				r.DisallowedCommands = append(r.DisallowedCommands, v)
			}
		} else if strings.HasPrefix(v, "+") {
			v = strings.TrimPrefix(v, "+")
			if !slices.Contains(r.AllowedCommands, v) {
				r.AllowedCommands = append(r.AllowedCommands, v)
			}
		} else if strings.ToLower(v) == "allkeys" {
			if !slices.Contains(r.KeyPatterns, "*") {
				r.KeyPatterns = append([]string{"*"}, r.KeyPatterns...)
			}
		} else if strings.HasPrefix(v, "~") {
			v = strings.TrimPrefix(v, "~")
			if !slices.Contains(r.KeyPatterns, v) {
				r.KeyPatterns = append(r.KeyPatterns, v)
			}
		} else if strings.HasPrefix(v, "%R~") {
			v = strings.TrimPrefix(v, "%R~")
			if !slices.Contains(r.KeyReadPatterns, v) {
				r.KeyReadPatterns = append(r.KeyReadPatterns, v)
			}
		} else if strings.HasPrefix(v, "%W~") {
			v = strings.TrimPrefix(v, "%W~")
			if !slices.Contains(r.KeyWritePatterns, v) {
				r.KeyWritePatterns = append(r.KeyWritePatterns, v)
			}
		} else if strings.ToLower(v) == "allchannels" {
			if !slices.Contains(r.Channels, "*") {
				r.Channels = append([]string{"*"}, r.Channels...)
			}
		} else if strings.HasPrefix(v, "&") {
			v = strings.TrimPrefix(v, "&")
			if !slices.Contains(r.Channels, v) {
				r.Channels = append(r.Channels, v)
			}
		} else if strings.ToLower(v) == "alldbs" {
			// alldbs is the default of every user, so it is kept as the absence of a
			// database rule, as Valkey itself omits it from ACL LIST and ACL SAVE.
			r.Databases, r.NoDatabases = nil, false
		} else if strings.ToLower(v) == "resetdbs" {
			r.Databases, r.NoDatabases = nil, true
		} else if len(v) >= 3 && strings.ToLower(v[:3]) == "db=" {
			dbs, err := parseDatabases(v[3:])
			if err != nil {
				return nil, fmt.Errorf("invalid rule %s: %w", v, err)
			}
			// like Valkey, a db= rule replaces the databases allowed before it
			r.Databases, r.NoDatabases = dbs, false
		} else {
			return nil, fmt.Errorf("unsupported rule %s", v)
		}
	}

	for _, cate := range slices.Concat(r.Categories, r.DisallowedCategories) {
		if !slices.Contains(allowedCategories, cate) {
			return nil, fmt.Errorf("unsupported category %s", cate)
		}
	}
	return &r, nil
}

func (rule *Rule) Encode() string {
	var (
		args           []string
		enabledAllCmd  bool
		disabledAllCmd bool
	)
	for _, cate := range rule.Categories {
		if cate == "all" {
			enabledAllCmd = true
			continue
		}
		args = append(args, fmt.Sprintf("+@%s", cate))
	}
	for _, cate := range rule.DisallowedCategories {
		if cate == "all" {
			disabledAllCmd = true
			continue
		}
		args = append(args, fmt.Sprintf("-@%s", cate))
	}
	var subCmds []string
	for _, cmd := range rule.AllowedCommands {
		if strings.Contains(cmd, "|") {
			subCmds = append(subCmds, fmt.Sprintf("+%s", cmd))
		} else {
			args = append(args, fmt.Sprintf("+%s", cmd))
		}
	}
	for _, cmd := range rule.DisallowedCommands {
		args = append(args, fmt.Sprintf("-%s", cmd))
	}
	args = append(args, subCmds...)

	if disabledAllCmd {
		args = append([]string{"-@all"}, args...)
	}
	if enabledAllCmd {
		args = append([]string{"+@all"}, args...)
	}
	for _, pattern := range rule.KeyPatterns {
		args = append(args, fmt.Sprintf("~%s", pattern))
	}
	for _, pattern := range rule.KeyReadPatterns {
		args = append(args, fmt.Sprintf("%%R~%s", pattern))
	}
	for _, pattern := range rule.KeyWritePatterns {
		args = append(args, fmt.Sprintf("%%W~%s", pattern))
	}
	for _, pattern := range rule.Channels {
		args = append(args, fmt.Sprintf("&%s", pattern))
	}
	if rule.NoDatabases {
		args = append(args, "resetdbs")
	} else if len(rule.Databases) > 0 {
		ids := make([]string, 0, len(rule.Databases))
		for _, db := range rule.Databases {
			ids = append(ids, strconv.Itoa(db))
		}
		args = append(args, "db="+strings.Join(ids, ","))
	}
	return strings.Join(args, " ")
}

// parseDatabases parses the value of a db= rule, a comma separated list of database
// ids, and returns the ids sorted and without duplicates. It accepts plain decimal ids
// from 0 to 2147483647 and no empty item. Valkey reads an id with strtoll, so it also
// takes a sign or leading spaces, as in +1 or -0; those are refused here, so that each
// database has one spelling.
func parseDatabases(val string) ([]int, error) {
	if val == "" {
		return nil, fmt.Errorf("no database id")
	}
	var dbs []int
	for item := range strings.SplitSeq(val, ",") {
		if item == "" {
			return nil, fmt.Errorf("empty database id")
		}
		if strings.TrimLeft(item, "0123456789") != "" {
			return nil, fmt.Errorf("database id %q is not a non-negative integer", item)
		}
		db, err := strconv.ParseInt(item, 10, 64)
		if err != nil || db > math.MaxInt32 {
			return nil, fmt.Errorf("database id %q is out of range", item)
		}
		if !slices.Contains(dbs, int(db)) {
			dbs = append(dbs, int(db))
		}
	}
	slices.Sort(dbs)
	return dbs, nil
}

// HasDatabaseRules reports whether the rule limits the databases the user can access,
// which only Valkey 9.1 and later understand.
func (r *Rule) HasDatabaseRules() bool {
	return r != nil && (r.NoDatabases || len(r.Databases) > 0)
}

// versionGate is a part of a rule that a Valkey older than minVersion refuses, in ACL
// SETUSER and in an ACL file alike.
type versionGate struct {
	what       string
	minVersion version.ValkeyVersion
}

// versionGates returns the parts of the rule that an older Valkey refuses.
func (r *Rule) versionGates() []versionGate {
	if r == nil {
		return nil
	}
	var gates []versionGate
	if r.HasDatabaseRules() {
		gates = append(gates, versionGate{what: "database rules (db=, resetdbs)", minVersion: version.MinACLDatabaseVersion})
	}
	if slices.Contains(r.Categories, "pathhash") || slices.Contains(r.DisallowedCategories, "pathhash") {
		gates = append(gates, versionGate{what: "rules on the ACL category pathhash (+@pathhash, -@pathhash)", minVersion: version.MinACLPathHashVersion})
	}
	return gates
}

// MinVersion returns the lowest Valkey version that accepts every part of the rule, or
// ValkeyVersionUnknown when the rule has no part an older Valkey refuses, so that the
// version of the instance needs no check.
func (r *Rule) MinVersion() version.ValkeyVersion {
	minVersion := version.ValkeyVersionUnknown
	for _, gate := range r.versionGates() {
		if gate.minVersion.Compare(minVersion) > 0 {
			minVersion = gate.minVersion
		}
	}
	return minVersion
}

// CheckVersion returns an error if the rule needs a newer Valkey than ver. An unknown
// version fails a rule that needs one: a database rule is a security boundary, and a
// category rule may deny commands, so neither is applied, or dropped, on a guess.
func (r *Rule) CheckVersion(ver version.ValkeyVersion) error {
	var errs []string
	for _, gate := range r.versionGates() {
		if ver == version.ValkeyVersionUnknown {
			errs = append(errs, fmt.Sprintf("%s need Valkey %s or later, and the Valkey version is unknown", gate.what, gate.minVersion))
		} else if !ver.IsAtLeast(gate.minVersion) {
			errs = append(errs, fmt.Sprintf("%s need Valkey %s or later, the instance runs %s", gate.what, gate.minVersion, ver))
		}
	}
	if len(errs) > 0 {
		return errors.New(strings.Join(errs, "; "))
	}
	return nil
}

func (r *Rule) IsCommandEnabled(cmd string, cates []string) bool {
	if slices.Contains(r.DisallowedCommands, cmd) {
		return false
	}
	if slices.Contains(r.AllowedCommands, cmd) {
		return true
	}
	for _, cate := range cates {
		if slices.Contains(r.DisallowedCategories, cate) {
			return false
		}
	}
	for _, cate := range cates {
		if slices.Contains(r.Categories, cate) {
			return true
		}
	}
	return false
}

func (r *Rule) IsACLCommandEnabled() bool {
	return r.IsCommandEnabled("acl", []string{"all", "admin", "slow", "dangerous"})
}

func (r *Rule) IsACLCommandsDisabled() bool {
	return !r.IsACLCommandEnabled() || slices.ContainsFunc(r.DisallowedCommands, func(cmd string) bool {
		return strings.HasPrefix(cmd, "acl|")
	})
}

func (r *Rule) Validate(disableACL bool) error {
	for _, cate := range slices.Concat(r.Categories, r.DisallowedCategories) {
		if !slices.Contains(allowedCategories, cate) {
			return fmt.Errorf("unsupported category %s", cate)
		}
	}
	if len(r.Categories) == 0 && len(r.AllowedCommands) == 0 {
		return fmt.Errorf("at least one category or command should be enabled")
	}
	if len(r.KeyPatterns) == 0 && len(r.KeyReadPatterns) == 0 && len(r.KeyWritePatterns) == 0 && len(r.Channels) == 0 {
		return fmt.Errorf("at least one key pattern or channel pattern should be enabled")
	}
	if disableACL {
		if r.IsACLCommandEnabled() {
			return fmt.Errorf("`acl` and it's sub commands are enabled")
		}
		for _, cmd := range r.AllowedCommands {
			if strings.HasPrefix(cmd, "acl|") {
				return fmt.Errorf("`acl` and it's sub commands are enabled")
			}
		}
	}
	return nil
}
