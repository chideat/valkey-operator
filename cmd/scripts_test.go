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
	"path/filepath"
	"regexp"
	"strconv"
	"testing"
	"time"

	"github.com/chideat/valkey-operator/api/v1alpha1"
	"github.com/chideat/valkey-operator/cmd/helper/commands/sentinel"
	"github.com/chideat/valkey-operator/internal/builder"
	"github.com/chideat/valkey-operator/internal/builder/failoverbuilder"
	"github.com/chideat/valkey-operator/internal/testutil"
	"github.com/chideat/valkey-operator/pkg/types"
	"github.com/chideat/valkey-operator/pkg/types/user"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

var tlsDirAssignment = regexp.MustCompile(`(?m)^TLS_DIR="([^"]*)"`)

// The entrypoint scripts read the certificates out of the volume the builders
// mount, so the path is agreed between a Go constant and three shell scripts
// with nothing connecting them. run_failover.sh had drifted to "/tmp" -- the
// value its neighbouring config-file variables use -- and every TLS failover
// and replication instance died on startup with
//
//	# Failed to load certificate: /tmp/tls.crt: No such file or directory
//	# Failed to configure TLS. Check logs for more info.
//
// leaving the node unable to serve and the instance stuck in Initializing.
// Nothing failed at build time, and a non-TLS instance never reads the value.
func TestEntrypointScriptsReadCertificatesFromTheMountedVolume(t *testing.T) {
	scripts, err := filepath.Glob("run_*.sh")
	if err != nil {
		t.Fatalf("glob entrypoint scripts: %v", err)
	}
	if len(scripts) == 0 {
		t.Fatal("no entrypoint scripts found; this test is looking in the wrong place")
	}

	for _, script := range scripts {
		t.Run(filepath.Base(script), func(t *testing.T) {
			content, err := os.ReadFile(script)
			if err != nil {
				t.Fatalf("read %s: %v", script, err)
			}

			match := tlsDirAssignment.FindSubmatch(content)
			if match == nil {
				// A script that never configures TLS has nothing to agree with.
				if !regexp.MustCompile(`TLS_DIR`).Match(content) {
					t.Skipf("%s does not configure TLS", script)
				}
				t.Fatalf("%s uses TLS_DIR but never assigns it", script)
			}

			if got := string(match[1]); got != builder.ValkeyTLSVolumeDefaultMountPath {
				t.Errorf("TLS_DIR = %q, want %q: the certificates are mounted at %q, "+
					"so the server cannot load them from anywhere else",
					got, builder.ValkeyTLSVolumeDefaultMountPath,
					builder.ValkeyTLSVolumeDefaultMountPath)
			}
		})
	}
}

var noPrimaryExit = regexp.MustCompile(`(?m)^ *code=\$\?\n(?: *#.*\n)* *if \[ \$code -eq ([0-9]+) \]; then\n(?:.*\n)*? *exit 1\n *fi\n`)

// A data pod that finds no primary starts as one. `sentinel failover` tells run_failover.sh
// with an exit code of its own when that must not happen, because another data node has the
// data and the pod has none of it. The number is agreed between a Go constant and the script
// with nothing connecting them, and the script treats every other failure of the lookup as
// "no primary, start as one": with a different number the pod starts, and the data is lost
// as it was before.
func TestFailoverScriptEndsWhenAnotherNodeHasTheData(t *testing.T) {
	content, err := os.ReadFile("run_failover.sh")
	if err != nil {
		t.Fatalf("read run_failover.sh: %v", err)
	}

	match := noPrimaryExit.FindSubmatch(content)
	if match == nil {
		t.Fatal("run_failover.sh does not end on an exit code of `sentinel failover` before it starts the server")
	}
	if got, want := string(match[1]), strconv.Itoa(sentinel.ExitCodeNoPrimary); got != want {
		t.Errorf("run_failover.sh ends on exit code %s, want %s: that is the code `sentinel failover` "+
			"gives when another data node has the data and none is the primary", got, want)
	}
}

var lookupTimeout = regexp.MustCompile(`(?m)^ *addr=\$\(/opt/valkey-helper sentinel failover .*--timeout ([0-9]+)\)$`)

// sentinelMonitor is a failover monitor that reports the sentinel policy.
type sentinelMonitor struct{ types.FailoverMonitor }

func (sentinelMonitor) Policy() v1alpha1.FailoverPolicy { return v1alpha1.SentinelFailoverPolicy }

// A data pod looks for the primary before it starts the server, and with sentinel nodes that do
// not answer the lookup uses all of its time. The startup probe ends a container whose server
// is not up in time. With a lookup of 120 seconds the server was up 5 to 9 seconds before that,
// and a container that is ended after it has loaded the data starts as a primary with that copy.
// The time of the lookup is in the script and the probe in the StatefulSet, with nothing
// connecting them, so the longest a start can take is added up here and held to the probe.
func TestFailoverScriptLookupEndsBeforeTheStartupProbe(t *testing.T) {
	content, err := os.ReadFile("run_failover.sh")
	if err != nil {
		t.Fatalf("read run_failover.sh: %v", err)
	}
	match := lookupTimeout.FindSubmatch(content)
	if match == nil {
		t.Fatal("run_failover.sh does not give `sentinel failover` a timeout")
	}
	seconds, err := strconv.Atoi(string(match[1]))
	if err != nil {
		t.Fatalf("timeout of `sentinel failover`: %v", err)
	}
	// a connection attempt that is under way when the time is up runs to its end
	const attempt = 5 * time.Second
	longest := time.Duration(seconds)*time.Second + attempt + sentinel.AskDataNodesTimeout

	inst := testutil.NewFakeFailoverInstance(&v1alpha1.Failover{
		ObjectMeta: metav1.ObjectMeta{Name: "demo", Namespace: "default"},
		Spec:       v1alpha1.FailoverSpec{Image: "valkey/valkey:8.1", Replicas: 2},
	}).WithMonitor(sentinelMonitor{}).WithUsers(&user.User{
		Name:     user.DefaultOperatorUserName,
		Role:     user.RoleOperator,
		Password: &user.Password{SecretName: "failover-acl-demo-operator-secret"},
	})
	sts, err := failoverbuilder.GenerateStatefulSet(inst)
	if err != nil {
		t.Fatalf("generate the StatefulSet: %v", err)
	}
	var probe *corev1.Probe
	for _, container := range sts.Spec.Template.Spec.Containers {
		if container.Name == builder.ServerContainerName {
			probe = container.StartupProbe
		}
	}
	if probe == nil {
		t.Fatal("the server container has no startup probe")
	}
	period := probe.PeriodSeconds
	if period == 0 {
		period = 10 // the default of the API
	}
	// the first probe comes after the initial delay, and the last failure ends the container
	ends := time.Duration(probe.InitialDelaySeconds+(probe.FailureThreshold-1)*period) * time.Second

	if longest >= ends {
		t.Errorf("a start can take %s until the server is started, and the startup probe can end the container after %s",
			longest, ends)
	}
}
