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

package sentinel

import (
	"testing"

	"github.com/chideat/valkey-operator/internal/builder/sentinelbuilder"
	vkcli "github.com/chideat/valkey-operator/pkg/valkey"
	"github.com/chideat/valkey-operator/pkg/version"
	corev1 "k8s.io/api/core/v1"
)

// A sentinel node's INFO is loaded only once its container is ready. Until then, a node
// whose image tag tells no version has an unknown version, not a nil dereference:
// SafeVersion asks every node, including one that is still starting.
func TestValkeySentinelNode_CurrentVersion(t *testing.T) {
	const digest = "valkey/valkey@sha256:0000000000000000000000000000000000000000000000000000000000000000"
	tests := []struct {
		name  string
		image string
		info  *vkcli.NodeInfo
		want  version.ValkeyVersion
	}{
		{name: "from the image tag", image: "valkey/valkey:9.1", want: "9.1"},
		{name: "from INFO", image: digest, info: &vkcli.NodeInfo{Version: "9.1.4"}, want: "9.1"},
		{name: "INFO not loaded yet", image: digest, want: version.ValkeyVersionUnknown},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			n := &ValkeySentinelNode{
				Pod: corev1.Pod{Spec: corev1.PodSpec{Containers: []corev1.Container{
					{Name: sentinelbuilder.SentinelContainerName, Image: tt.image},
				}}},
				info: tt.info,
			}
			if got := n.CurrentVersion(); got != tt.want {
				t.Errorf("CurrentVersion() = %q, want %q", got, tt.want)
			}
		})
	}
}
