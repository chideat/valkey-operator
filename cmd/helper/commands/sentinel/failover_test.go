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
	"context"
	"flag"
	"net"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/alicebob/miniredis/v2/server"
	"github.com/chideat/valkey-operator/pkg/valkey"
	"github.com/go-logr/logr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/urfave/cli/v2"
)

// closingNode listens like a sentinel node, and closes each connection at once. It returns its
// address and the number of connections so far.
func closingNode(t *testing.T) (string, *atomic.Int32) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = listener.Close() })

	var connections atomic.Int32
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			connections.Add(1)
			_ = conn.Close()
		}
	}()
	return listener.Addr().String(), &connections
}

// A sentinel node that does not answer takes five seconds, whatever is left of the time of the
// lookup. With five nodes a lookup of 100 seconds took 120, because a try that had begun asked
// all of them.
func Test_checkReadyToFailoverAsksNoNodeWhenTheTimeIsUp(t *testing.T) {
	addr, connections := closingNode(t)
	nodes := []string{addr, addr, addr}

	healthy, err := checkReadyToFailover(context.Background(), nodes, "mymaster", &valkey.AuthInfo{}, logr.Discard())
	require.NoError(t, err)
	assert.Empty(t, healthy)
	assert.EqualValues(t, 3, connections.Load(), "each node is asked while there is time")

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	healthy, err = checkReadyToFailover(ctx, nodes, "mymaster", &valkey.AuthInfo{}, logr.Discard())
	require.NoError(t, err)
	assert.Empty(t, healthy)
	assert.EqualValues(t, 3, connections.Load(), "no node is asked when the time is up")
}

// The pause after a try that failed was slept to its end when the time of the lookup was up.
func TestFailoverEndsWithItsTime(t *testing.T) {
	addr, _ := closingNode(t)
	set := flag.NewFlagSet("failover", flag.ContinueOnError)
	set.String("monitor-uri", "sentinel://"+addr, "")
	set.String("name", "mymaster", "")

	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	err := Failover(ctx, cli.NewContext(nil, set, nil), nil, logr.Discard())
	assert.ErrorIs(t, err, context.DeadlineExceeded)
	assert.Less(t, time.Since(start), 3*time.Second, "the pause between two tries is five seconds")
}

func Test_isEscaped(t *testing.T) {
	escape := map[string]struct{}{
		"10.0.0.1:6379":     {},
		"[fd00::1]:6379":    {},
		"192.168.1.2:30001": {},
		"30001":             {},
	}
	tests := []struct {
		name string
		addr string
		want bool
	}{
		{name: "exact IPv4 pod address", addr: "10.0.0.1:6379", want: true},
		{name: "exact IPv6 pod address", addr: "[fd00::1]:6379", want: true},
		{name: "exact NodePort address", addr: "192.168.1.2:30001", want: true},
		{name: "same NodePort on a different node IP after reschedule", addr: "192.168.1.9:30001", want: true},
		{name: "different pod on port 6379", addr: "10.0.0.2:6379", want: false},
		{name: "different NodePort", addr: "192.168.1.2:30002", want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, isEscaped(tt.addr, escape))
		})
	}
}

// When sentinel still reports the current pod's own address as master and failover does not switch
// it away, doFailover must stop waiting as soon as ctx expires rather than sleeping up to 30s.
func Test_doFailoverEndsWithItsTime(t *testing.T) {
	s := miniredis.RunT(t)
	s.Server().SetPreHook(func(c *server.Peer, cmd string, args ...string) bool {
		if cmd != "SENTINEL" || len(args) == 0 {
			return false
		}
		switch args[0] {
		case "MASTER":
			c.WriteLen(6)
			for _, v := range []string{"ip", "192.168.1.9", "port", "30001", "flags", "master"} {
				c.WriteBulk(v)
			}
			return true
		case "FAILOVER":
			c.WriteOK()
			return true
		}
		return false
	})

	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	err := doFailover(ctx, []string{s.Addr()}, "mymaster", &valkey.AuthInfo{}, map[string]struct{}{"30001": {}}, logr.Discard())
	assert.ErrorIs(t, err, context.DeadlineExceeded)
	assert.Less(t, time.Since(start), 3*time.Second, "doFailover must not sleep past ctx deadline")
}
