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

package main

import (
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	rbacv1 "k8s.io/api/rbac/v1"
	"sigs.k8s.io/yaml"
)

// grants reports whether a rule among rules allows verb on resource in group.
func grants(rules []rbacv1.PolicyRule, group, resource, verb string) bool {
	for _, r := range rules {
		if (slices.Contains(r.APIGroups, group) || slices.Contains(r.APIGroups, "*")) &&
			(slices.Contains(r.Resources, resource) || slices.Contains(r.Resources, "*")) &&
			(slices.Contains(r.Verbs, verb) || slices.Contains(r.Verbs, "*")) {
			return true
		}
	}
	return false
}

// chartManagerRole reads the manager ClusterRole of the Helm chart, a template: lines that
// are only template actions are dropped, and the actions inside a line are blanked.
func chartManagerRole(t *testing.T) rbacv1.ClusterRole {
	t.Helper()
	data, err := os.ReadFile("../charts/valkey-operator/templates/clusterrole.yaml")
	if err != nil {
		t.Fatal(err)
	}
	action := regexp.MustCompile(`\{\{.*?\}\}`)
	var lines []string
	for line := range strings.SplitSeq(string(data), "\n") {
		if trimmed := strings.TrimSpace(line); strings.HasPrefix(trimmed, "{{") && strings.HasSuffix(trimmed, "}}") {
			continue
		}
		lines = append(lines, action.ReplaceAllString(line, "x"))
	}
	for doc := range strings.SplitSeq(strings.Join(lines, "\n"), "\n---\n") {
		var role rbacv1.ClusterRole
		if err := yaml.Unmarshal([]byte(doc), &role); err != nil {
			t.Fatalf("parse the chart's ClusterRole: %v", err)
		}
		if strings.HasSuffix(role.Name, "-manager-role") {
			return role
		}
	}
	t.Fatal("no manager ClusterRole in the chart")
	return rbacv1.ClusterRole{}
}

// The chart carries its own copy of the ClusterRole that make manifests generates from the
// kubebuilder markers. Everything the operator asks for must be in it, or the operator
// installed by Helm is refused that call: the restarts that patch a StatefulSet were.
func TestChartClusterRoleGrantsTheGeneratedRole(t *testing.T) {
	data, err := os.ReadFile("../config/rbac/role.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var generated rbacv1.ClusterRole
	if err := yaml.Unmarshal(data, &generated); err != nil {
		t.Fatal(err)
	}
	chart := chartManagerRole(t)

	for _, rule := range generated.Rules {
		for _, group := range rule.APIGroups {
			for _, resource := range rule.Resources {
				for _, verb := range rule.Verbs {
					if !grants(chart.Rules, group, resource, verb) {
						t.Errorf("the chart's ClusterRole does not grant %s on %s in group %q", verb, resource, group)
					}
				}
			}
		}
	}
}

// Restart patches the pod template of a StatefulSet (cluster shards, failover and sentinel
// replications), so the operator must be allowed to patch StatefulSets.
func TestOperatorMayPatchStatefulSets(t *testing.T) {
	data, err := os.ReadFile("../config/rbac/role.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var generated rbacv1.ClusterRole
	if err := yaml.Unmarshal(data, &generated); err != nil {
		t.Fatal(err)
	}
	if !grants(generated.Rules, "apps", "statefulsets", "patch") {
		t.Error("the generated ClusterRole does not grant patch on statefulsets")
	}
	if !grants(chartManagerRole(t).Rules, "apps", "statefulsets", "patch") {
		t.Error("the chart's ClusterRole does not grant patch on statefulsets")
	}
}
