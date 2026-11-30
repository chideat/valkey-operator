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

package failover

import (
	"context"
	"strings"
	"testing"

	"github.com/chideat/valkey-operator/api/v1alpha1"
	"github.com/chideat/valkey-operator/internal/builder/aclbuilder"
	"github.com/chideat/valkey-operator/internal/testutil"
	"github.com/chideat/valkey-operator/pkg/kubernetes/clientset/mocks"
	"github.com/go-logr/logr"
	"github.com/stretchr/testify/mock"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/tools/record"
)

func TestRuleEngine_isPasswordChanged_surfacesACLLoadError(t *testing.T) {
	ctx := context.Background()
	inst := testutil.NewFakeFailoverInstance(&v1alpha1.Failover{
		ObjectMeta: metav1.ObjectMeta{Name: "demo", Namespace: "ns"},
	})
	cmName := aclbuilder.GenerateACLConfigMapName(inst.Arch(), inst.GetName())

	cli := mocks.NewClientSet(t)
	cli.On("GetConfigMap", mock.Anything, "ns", cmName).Return(&corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: cmName, Namespace: "ns"},
		Data: map[string]string{
			"operator": `{"name":"operator","role":"Operator","password":{"secretName":"op-pw"},"rules":[{"categories":["all"],"keyPatterns":["*"]}]}`,
			"default":  `{"name":"default","role":"Developer","password":{"secretName":"def-pw"},"rules":[{"categories":["all"],"keyPatterns":["*"]}]}`,
		},
	}, nil).Once()
	cli.On("GetSecret", mock.Anything, "ns", "op-pw").Return(&corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "op-pw", Namespace: "ns"},
		Data:       map[string][]byte{"password": []byte("operator-password")},
	}, nil).Maybe()
	cli.On("GetSecret", mock.Anything, "ns", "def-pw").Return(&corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "def-pw", Namespace: "ns"},
		Data:       map[string][]byte{"password-sha256": []byte("not-a-hash")},
	}, nil).Once()

	engine, err := NewRuleEngine(cli, record.NewFakeRecorder(10), logr.Discard())
	if err != nil {
		t.Fatalf("NewRuleEngine() error = %v", err)
	}

	res := engine.isPasswordChanged(ctx, inst, logr.Discard())
	if res == nil {
		t.Fatal("expected non-nil ActorResult")
	}
	if res.NextCommand() != CommandRequeue {
		t.Errorf("NextCommand() = %s, want %s", res.NextCommand(), CommandRequeue)
	}
	if res.Err() == nil || !strings.Contains(res.Err().Error(), "load default user password failed") {
		t.Errorf("Err() = %v, want load default user password error", res.Err())
	}
}
