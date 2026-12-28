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

package commands

import (
	"context"
	"encoding/json"
	"flag"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/chideat/valkey-operator/api/v1alpha1"
	"github.com/chideat/valkey-operator/internal/builder/aclbuilder"
	"github.com/chideat/valkey-operator/internal/testutil"
	"github.com/chideat/valkey-operator/pkg/types"
	"github.com/chideat/valkey-operator/pkg/types/user"
	"github.com/chideat/valkey-operator/pkg/valkey"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/urfave/cli/v2"
	corev1 "k8s.io/api/core/v1"
	kerrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
)

// TestLoadMonitorAuthInfo: next to the password it was started with, a data pod finds the ones
// the sentinel nodes may have by now in their ACL ConfigMap.
func TestLoadMonitorAuthInfo(t *testing.T) {
	named := func(name string) *user.Password { return &user.Password{SecretName: name} }
	for _, tc := range []struct {
		name         string
		secret       string // the one the pod was started with
		aclConfigMap string
		defaultUser  *user.User
		want         *valkey.AuthInfo // nil for an error
	}{
		{"another password", "old", "rfs-acl-demo",
			&user.User{Password: named("new"), AdditionalPasswords: []*user.Password{named("old")}},
			&valkey.AuthInfo{Password: "old-pw", FallbackPasswords: []string{"new-pw", "old-pw", ""}}},
		{"first password", "", "rfs-acl-demo",
			&user.User{Password: named("new")},
			&valkey.AuthInfo{FallbackPasswords: []string{"new-pw", ""}}},
		{"password removed", "", "rfs-acl-demo",
			&user.User{AdditionalPasswords: []*user.Password{named("old")}},
			&valkey.AuthInfo{FallbackPasswords: []string{"old-pw", ""}}},
		{"old secret deleted", "new", "rfs-acl-demo",
			&user.User{Password: named("new"), AdditionalPasswords: []*user.Password{named("gone")}},
			&valkey.AuthInfo{Password: "new-pw", FallbackPasswords: []string{"new-pw", ""}}},
		{"no ConfigMap yet", "new", "rfs-acl-other", nil, &valkey.AuthInfo{Password: "new-pw"}},
		{"sentinel nodes of others", "new", "", nil, &valkey.AuthInfo{Password: "new-pw"}},
		{"its secret is missing", "gone", "", nil, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			objects := map[string]any{
				"/api/v1/namespaces/default/secrets/new": &corev1.Secret{Data: map[string][]byte{"password": []byte("new-pw")}},
				"/api/v1/namespaces/default/secrets/old": &corev1.Secret{Data: map[string][]byte{"password": []byte("old-pw")}},
			}
			if tc.defaultUser != nil {
				tc.defaultUser.Name = user.DefaultUserName
				inst := testutil.NewFakeSentinelInstance(&v1alpha1.Sentinel{ObjectMeta: metav1.ObjectMeta{Name: "demo", Namespace: "default"}})
				objects["/api/v1/namespaces/default/configmaps/rfs-acl-demo"] = aclbuilder.GenerateACLConfigMap(inst, types.Users{tc.defaultUser}.Encode(false))
			}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				obj, ok := objects[r.URL.Path]
				if !ok {
					w.WriteHeader(http.StatusNotFound)
					obj = kerrors.NewNotFound(schema.GroupResource{}, r.URL.Path).Status()
				}
				assert.NoError(t, json.NewEncoder(w).Encode(obj))
			}))
			defer srv.Close()
			client, err := kubernetes.NewForConfig(&rest.Config{Host: srv.URL})
			require.NoError(t, err)

			flags := flag.NewFlagSet("", flag.ContinueOnError)
			flags.String("namespace", "default", "")
			flags.String("monitor-operator-secret-name", tc.secret, "")
			flags.String("monitor-acl-config", tc.aclConfigMap, "")
			got, err := LoadMonitorAuthInfo(cli.NewContext(nil, flags, nil), context.Background(), client)
			assert.Equal(t, tc.want == nil, err != nil, "%v", err)
			assert.Equal(t, tc.want, got)
		})
	}
}
