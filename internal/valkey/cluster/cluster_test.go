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

package cluster

import (
	"context"
	"fmt"
	"testing"

	"github.com/chideat/valkey-operator/pkg/types"
	"github.com/stretchr/testify/assert"
	"k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

// restartRecordingShard is a shard whose Restart records the call and returns err.
type restartRecordingShard struct {
	types.ClusterShard

	name     string
	err      error
	restarts *[]string
	args     *[][]string
}

func (s *restartRecordingShard) Restart(ctx context.Context, annotationKeyVal ...string) error {
	*s.restarts = append(*s.restarts, s.name)
	*s.args = append(*s.args, annotationKeyVal)
	return s.err
}

// A config Valkey reads only at startup is applied by restarting the cluster, so every
// shard must roll: a shard left out keeps the old value.
func TestValkeyCluster_Restart(t *testing.T) {
	notFound := errors.NewNotFound(schema.GroupResource{Group: "apps", Resource: "statefulsets"}, "drc-c-1")
	failed := fmt.Errorf("patch failed")

	tests := []struct {
		name         string
		errs         []error
		wantRestarts []string
		wantErr      error
	}{
		{
			name:         "every shard rolls",
			errs:         []error{nil, nil, nil},
			wantRestarts: []string{"shard-0", "shard-1", "shard-2"},
		},
		{
			name:         "a shard whose StatefulSet is gone is skipped",
			errs:         []error{nil, notFound, nil},
			wantRestarts: []string{"shard-0", "shard-1", "shard-2"},
		},
		{
			name:         "an error stops the restart and is returned",
			errs:         []error{nil, failed, nil},
			wantRestarts: []string{"shard-0", "shard-1"},
			wantErr:      failed,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var (
				restarts []string
				args     [][]string
				c        = &ValkeyCluster{}
			)
			for i, err := range tt.errs {
				c.shards = append(c.shards, &restartRecordingShard{
					name: fmt.Sprintf("shard-%d", i), err: err, restarts: &restarts, args: &args,
				})
			}

			err := c.Restart(context.Background(), "key", "value")
			assert.Equal(t, tt.wantErr, err)
			assert.Equal(t, tt.wantRestarts, restarts)
			for _, a := range args {
				assert.Equal(t, []string{"key", "value"}, a, "the annotations reach every shard")
			}
		})
	}
}
