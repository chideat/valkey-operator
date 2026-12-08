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

package v1alpha1

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/chideat/valkey-operator/pkg/version"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	"sigs.k8s.io/yaml"
)

// The Valkey versions the operator supports are the enum on ValkeySpec.Version. The
// generated CRD and the chart's copy of it, the e2e suite (whose list also plans the e2e
// workflow's jobs), the version an image tagged latest is read as, and the docs all repeat
// that list. These tests fail when one of them is out of step with the enum: adding a
// version means editing each of them, and the chart's CRD once shipped an enum that
// predated 9.0 and 9.1 support.

// repoRoot is the repository root, three directories above this package.
var repoRoot = filepath.Join("..", "..", "..")

func readRepoFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(repoRoot, path))
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(data)
}

var versionEnumMarker = regexp.MustCompile(`(?m)^\s*// \+kubebuilder:validation:Enum=(.*)\n\s*Version string`)

// apiVersions returns the versions of the enum marker on ValkeySpec.Version, in order.
func apiVersions(t *testing.T) []string {
	t.Helper()
	m := versionEnumMarker.FindStringSubmatch(readRepoFile(t, "api/rds/v1alpha1/valkey_types.go"))
	if m == nil {
		t.Fatal("no enum marker on ValkeySpec.Version in api/rds/v1alpha1/valkey_types.go")
	}
	var versions []string
	for v := range strings.SplitSeq(m[1], ";") {
		versions = append(versions, strings.Trim(v, `"`))
	}
	return versions
}

// englishList joins the versions as the docs write them: "7.2, 8.0 and 8.1".
func englishList(versions []string) string {
	if len(versions) < 2 {
		return strings.Join(versions, "")
	}
	return strings.Join(versions[:len(versions)-1], ", ") + " and " + versions[len(versions)-1]
}

func TestSupportedVersions_StableComment(t *testing.T) {
	want := apiVersions(t)
	src := readRepoFile(t, "api/rds/v1alpha1/valkey_types.go")
	m := regexp.MustCompile(`(?m)^\s*// Stable: (.*)\n\s*// \+kubebuilder:validation:Enum=`).FindStringSubmatch(src)
	if m == nil {
		t.Fatal("no Stable comment above the enum marker")
	}
	if got := strings.Split(m[1], ", "); !slices.Equal(got, want) {
		t.Errorf("the Stable comment lists %v, the enum %v", got, want)
	}
}

func TestSupportedVersions_CRDs(t *testing.T) {
	want := apiVersions(t)
	for _, path := range []string{
		"config/crd/bases/rds.valkey.buf.red_valkeys.yaml",
		// Helm installs CRDs from crds/ and never upgrades them, so this copy is what users get
		"charts/valkey-operator/crds/rds.valkey.buf.red_valkeys.yaml",
	} {
		var crd apiextensionsv1.CustomResourceDefinition
		if err := yaml.Unmarshal([]byte(readRepoFile(t, path)), &crd); err != nil {
			t.Fatalf("parse %s: %v", path, err)
		}
		for _, ver := range crd.Spec.Versions {
			prop := ver.Schema.OpenAPIV3Schema.Properties["spec"].Properties["version"]
			var got []string
			for _, raw := range prop.Enum {
				var v string
				if err := json.Unmarshal(raw.Raw, &v); err != nil {
					t.Fatalf("%s: enum value %s: %v", path, raw.Raw, err)
				}
				got = append(got, v)
			}
			if !slices.Equal(got, want) {
				t.Errorf("%s (%s) enumerates %v, the API %v; run make manifests", path, ver.Name, got, want)
			}
		}
	}
}

func TestSupportedVersions_Default(t *testing.T) {
	want := apiVersions(t)
	if got, newest := version.DefaultValKeyVersion.String(), want[len(want)-1]; got != newest {
		t.Errorf("DefaultValKeyVersion, the version of an image tagged latest, is %s; the newest supported is %s", got, newest)
	}
}

func TestSupportedVersions_E2E(t *testing.T) {
	want := apiVersions(t)
	// the e2e workflow reads this line with sed to plan one job per version
	m := regexp.MustCompile(`(?m)^\s*supportedVersions\s*=\s*\[\]string\{(.*)\}`).
		FindStringSubmatch(readRepoFile(t, "test/e2e/e2e_test.go"))
	if m == nil {
		t.Fatal("no supportedVersions in test/e2e/e2e_test.go")
	}
	var got []string
	for v := range strings.SplitSeq(m[1], ",") {
		got = append(got, strings.Trim(strings.TrimSpace(v), `"`))
	}
	if !slices.Equal(got, want) {
		t.Errorf("the e2e suite tests %v, the API supports %v", got, want)
	}
}

func TestSupportedVersions_Docs(t *testing.T) {
	want := apiVersions(t)
	tableRow := regexp.MustCompile(`(?m)^\|\s*(\d+\.\d+)\.x\s*\|`)
	for _, path := range []string{"README.md", "docs/README.md", "docs/guides/operator-overview.md"} {
		var got []string
		for _, m := range tableRow.FindAllStringSubmatch(readRepoFile(t, path), -1) {
			got = append(got, m[1])
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s: the supported versions table lists %v, the API %v", path, got, want)
		}
	}

	quoted := make([]string, len(want))
	for i, v := range want {
		quoted[i] = fmt.Sprintf("`%q`", v)
	}
	for path, text := range map[string]string{
		"docs/faq.md":   "Valkey " + englishList(want) + ",",
		"docs/llms.txt": "Valkey " + englishList(want) + " on",
		"docs/api/rds-v1alpha1-valkey.md": "Supported (stable): " +
			strings.Join(quoted, ", ") + ".",
		"docs/api/rds-v1alpha1-reference.md": "+kubebuilder:validation:Enum=" +
			versionEnumMarker.FindStringSubmatch(readRepoFile(t, "api/rds/v1alpha1/valkey_types.go"))[1],
	} {
		if !strings.Contains(readRepoFile(t, path), text) {
			t.Errorf("%s does not say %q", path, text)
		}
	}
}
