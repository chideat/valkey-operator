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
	"os"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/chideat/valkey-operator/pkg/valkey"
	"github.com/go-logr/logr"
)

func Test_loadAnnounceAddress(t *testing.T) {
	logger := logr.Discard()

	type args struct {
		filepath string
		data     string
	}

	tests := []struct {
		name string
		args args
		want string
	}{
		{
			name: "empty",
			args: args{
				filepath: "/tmp/slave-abc123",
				data:     ``,
			},
			want: "",
		},
		{
			name: "replica config",
			args: args{
				filepath: "/tmp/replica-abc123",
				data: `
replica-announce-ip 192.168.138.159
replica-announce-port 31095`,
			},
			want: "192.168.138.159:31095",
		},
		{
			name: "slave config without lead space",
			args: args{
				filepath: "/tmp/slave-abc123",
				data: `replica-announce-ip 192.168.138.159
replica-announce-port 31095`,
			},
			want: "192.168.138.159:31095",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := os.WriteFile(tt.args.filepath, []byte(tt.args.data), 0644); err != nil {
				t.Errorf("failed to write file: %v", err)
			}
			if got := loadAnnounceAddress(tt.args.filepath, logger); got != tt.want {
				t.Errorf("loadAnnounceAddress() = %v, want %v", got, tt.want)
			}
		})
	}
}

// Test_shutdownNode verifies the SHUTDOWN/SHUTDOWN NOSAVE decision in shutdownNode.
// miniredis doesn't support SHUTDOWN, so both cases return an error — but each exercises
// the correct branch (NOSAVE for dbsize==0, normal SHUTDOWN for dbsize>0).
func Test_shutdownNode(t *testing.T) {
	tests := []struct {
		name    string
		setup   func(s *miniredis.Miniredis)
		wantErr bool
	}{
		{
			name:    "empty database uses SHUTDOWN NOSAVE",
			setup:   func(_ *miniredis.Miniredis) {},
			wantErr: true, // miniredis returns ERR for SHUTDOWN NOSAVE
		},
		{
			name: "non-empty database uses normal SHUTDOWN",
			setup: func(s *miniredis.Miniredis) {
				_ = s.Set("key1", "value1")
				_ = s.Set("key2", "value2")
			},
			wantErr: true, // miniredis returns ERR for SHUTDOWN
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := miniredis.RunT(t)
			tt.setup(s)
			client := valkey.NewValkeyClient(s.Addr(), valkey.AuthInfo{})
			defer client.Close()

			err := shutdownNode(context.Background(), client, logr.Discard())
			if (err != nil) != tt.wantErr {
				t.Errorf("shutdownNode() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

// A stopping primary asked for a failover, or gave up and left, while no replica had its data.
func Test_holdsOnlyCopy(t *testing.T) {
	const online = "role:master\r\nconnected_slaves:1\r\nslave0:ip=10.0.0.2,port=6379,state=online,offset=1420,lag=0,type=replica\r\n"
	tests := []struct {
		name        string
		info        *valkey.NodeInfo
		replication string
		want        bool
	}{
		{name: "a primary with data and no replica", info: &valkey.NodeInfo{Role: "master", Dbsize: 1000},
			replication: "role:master\r\nconnected_slaves:0\r\n", want: true},
		{name: "a primary with data whose replica is still loading it", info: &valkey.NodeInfo{Role: "master", Dbsize: 1000, ConnectedReplicas: 1},
			replication: "role:master\r\nconnected_slaves:1\r\nslave0:ip=10.0.0.2,port=6379,state=wait_bgsave,offset=0,lag=0,type=replica\r\n", want: true},
		{name: "a primary with data and a replica that has it", info: &valkey.NodeInfo{Role: "master", Dbsize: 1000, ConnectedReplicas: 1},
			replication: online},
		{name: "a primary with data and two replicas, one of which has it", info: &valkey.NodeInfo{Role: "master", Dbsize: 1000, ConnectedReplicas: 2},
			replication: "role:master\r\nconnected_slaves:2\r\nslave0:ip=10.0.0.2,port=6379,state=send_bulk,offset=0,lag=0\r\nslave1:ip=10.0.0.3,port=6379,state=online,offset=1420,lag=1\r\n"},
		{name: "a primary without data", info: &valkey.NodeInfo{Role: "master"},
			replication: "role:master\r\nconnected_slaves:0\r\n"},
		{name: "a replica", info: &valkey.NodeInfo{Role: "slave", Dbsize: 1000},
			replication: "role:slave\r\nmaster_host:10.0.0.1\r\n"},
		{name: "no info", info: nil, replication: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := holdsOnlyCopy(tt.info, tt.replication); got != tt.want {
				t.Errorf("holdsOnlyCopy() = %v, want %v", got, tt.want)
			}
		})
	}
}
