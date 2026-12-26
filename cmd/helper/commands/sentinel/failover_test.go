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
