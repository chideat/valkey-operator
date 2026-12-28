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
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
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

// startFailoverScript starts run_failover.sh the way a data pod does, with the files of the
// container in a directory of its own. helper is shell code that stands in for valkey-helper.
// valkey-server does nothing but keep the config it was started with, as started.conf.
func startFailoverScript(t *testing.T, helper string, env ...string) (dir string, cmd *exec.Cmd) {
	t.Helper()
	dir = t.TempDir()
	write := func(name, content string) {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	script, err := os.ReadFile("run_failover.sh")
	if err != nil {
		t.Fatalf("read run_failover.sh: %v", err)
	}
	var paths []string
	for _, name := range []string{"/opt/", "/etc/", "/tmp/", "/data/", "/account/"} {
		paths = append(paths, name, dir+name)
	}
	write("run_failover.sh", strings.NewReplacer(paths...).Replace(string(script)))
	write("opt/valkey-helper", "#!/bin/sh\n"+helper+"\n")
	write("bin/valkey-server", "#!/bin/sh\ncp \"$1\" \""+dir+"/started.conf\"\n")
	write("etc/valkey/valkey.conf", "maxmemory 0\n")
	// /tmp outlives a container that is started again in its pod
	write("tmp/master.addr", "10.0.0.99:6379\n")
	write("output", "")

	output, err := os.OpenFile(filepath.Join(dir, "output"), os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	cmd = exec.Command("sh", filepath.Join(dir, "run_failover.sh"))
	cmd.Env = append(os.Environ(), "PATH="+dir+"/bin:"+os.Getenv("PATH"), "MONITOR_POLICY=sentinel",
		"POD_NAME=rfr-demo-0", "POD_IP=10.0.0.9", "POD_IPS=10.0.0.9", "ACL_CONFIGMAP_NAME=")
	cmd.Env = append(cmd.Env, env...)
	cmd.Stdout, cmd.Stderr = output, output
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatalf("start the script: %v", err)
	}
	t.Cleanup(func() {
		// in a container everything ends with its first process, here a helper may be left
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		_ = output.Close()
		if content, err := os.ReadFile(filepath.Join(dir, "output")); err == nil && t.Failed() {
			t.Logf("output of the script:\n%s", content)
		}
	})
	return dir, cmd
}

// What the script makes of the answer of `sentinel failover`. It takes every failure of the lookup
// but the one of the next test for "no primary, start as one".
func TestFailoverScriptAfterTheLookup(t *testing.T) {
	tests := []struct {
		name        string
		helper      string
		wantReplica string
	}{
		{name: "follows the primary that was found", helper: "echo 10.0.0.1:6379", wantReplica: "slaveof 10.0.0.1 6379"},
		{name: "follows a primary with an IPv6 address", helper: "echo '[fd00::1]:6379'", wantReplica: "slaveof fd00::1 6379"},
		{name: "starts as a primary when none was found", helper: "exit 1"},
		{name: "starts as a primary when the lookup failed after it had named one", helper: "echo 10.0.0.1:6379; exit 1"},
		{name: "starts as a primary when the lookup named none", helper: "exit 0"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir, cmd := startFailoverScript(t, tt.helper)
			if err := cmd.Wait(); err != nil {
				t.Errorf("the script failed: %v", err)
			}

			conf, err := os.ReadFile(filepath.Join(dir, "started.conf"))
			if err != nil {
				t.Fatalf("the server was not started: %v", err)
			}
			var got string
			for _, line := range strings.Split(string(conf), "\n") {
				if strings.HasPrefix(line, "slaveof") {
					got += line
				}
			}
			if got != tt.wantReplica {
				t.Errorf("replication config %q, want %q", got, tt.wantReplica)
			}
		})
	}
}

// A node must not start when another one has the data and none is the primary. The exit code for
// that is agreed between a Go constant and the script: with a different number the pod would start,
// and the data would be lost as it was before.
//
// The script must not end by itself then. The kubelet sets its count of failed startup probes back
// only when the probe has ended a container, so after one that had ended by itself the next was
// ended after 51 to 54 seconds, not 120. Twice that node had just found the primary. It still loaded
// the data, and was started again with a data set of its own, with which it would have become a
// primary if the sentinel nodes had been silent again.
func TestFailoverScriptWaitsToBeEndedWhenItMustNotStart(t *testing.T) {
	dir, cmd := startFailoverScript(t, fmt.Sprintf("exit %d", sentinel.ExitCodeNoPrimary))
	ended := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(ended)
	}()
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if output, _ := os.ReadFile(filepath.Join(dir, "output")); strings.Contains(string(output), "not starting as one") {
			break
		} else if time.Now().After(end) {
			t.Fatal("the script does not say that it does not start")
		}
	}
	select {
	case <-ended:
		t.Fatalf("the script ended by itself, with exit code %d", cmd.ProcessState.ExitCode())
	case <-time.After(time.Second):
	}

	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	select {
	case <-ended:
	case <-time.After(10 * time.Second):
		t.Fatal("the script goes on for 10 seconds after the signal")
	}
	if got := cmd.ProcessState.ExitCode(); got != 143 {
		t.Errorf("exit code %d, want 143: without a handler the script would go on in a container", got)
	}
	if _, err := os.Stat(filepath.Join(dir, "started.conf")); err == nil {
		t.Error("the server was started")
	}
}

// The kernel drops a signal the first process of a container has no handler for. A container that
// was stopped during the lookup went on, started the server, and was killed after the grace period
// of 300 seconds. Here the script is not the first process, and without a handler the signal ends
// it: an exit code of its own tells that it has one.
func TestFailoverScriptEndsWhenItIsStopped(t *testing.T) {
	for _, call := range []string{"sentinel failover", "helper generate acl"} {
		t.Run("during "+call, func(t *testing.T) {
			dir, cmd := startFailoverScript(t,
				`case "$*" in "`+call+`"*) touch "$0.called"; exec sleep 60 ;; esac`, "ACL_CONFIGMAP_NAME=acl")
			called := filepath.Join(dir, "opt/valkey-helper.called")
			for end := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
				if _, err := os.Stat(called); err == nil {
					break
				} else if !errors.Is(err, fs.ErrNotExist) || time.Now().After(end) {
					t.Fatalf("the script did not call the helper: %v", err)
				}
			}

			if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
				t.Fatal(err)
			}
			ended := make(chan struct{})
			go func() {
				_ = cmd.Wait()
				close(ended)
			}()
			select {
			case <-ended:
			case <-time.After(10 * time.Second):
				t.Fatal("the script goes on for 10 seconds after the signal")
			}
			if got := cmd.ProcessState.ExitCode(); got != 143 {
				t.Errorf("exit code %d, want 143: without a handler the script would go on in a container", got)
			}
			if _, err := os.Stat(filepath.Join(dir, "started.conf")); err == nil {
				t.Error("the server was started after the signal")
			}
		})
	}
}

var lookupTimeout = regexp.MustCompile(`(?m)^ */opt/valkey-helper sentinel failover .*--timeout ([0-9]+) `)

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

// startScript starts one of the entrypoint scripts with container paths rewritten into a temp dir.
func startScript(t *testing.T, scriptName, helper, server string, env ...string) (dir string, cmd *exec.Cmd) {
	t.Helper()
	dir = t.TempDir()
	write := func(name, content string) {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	script, err := os.ReadFile(scriptName)
	if err != nil {
		t.Fatalf("read %s: %v", scriptName, err)
	}
	var paths []string
	for _, name := range []string{"/opt/", "/etc/", "/tmp/", "/data/", "/account/"} {
		paths = append(paths, name, dir+name)
	}
	write(scriptName, strings.NewReplacer(paths...).Replace(string(script)))
	write("opt/valkey-helper", "#!/bin/sh\n"+helper+"\n")
	write("bin/valkey-server", "#!/bin/sh\n"+server+"\n")
	write("etc/valkey/valkey.conf", "maxmemory 0\n")
	write("etc/valkey/sentinel.conf", "port 26379\n")
	if err := os.MkdirAll(filepath.Join(dir, "data"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "tmp"), 0o755); err != nil {
		t.Fatal(err)
	}
	write("output", "")

	output, err := os.OpenFile(filepath.Join(dir, "output"), os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	cmd = exec.Command("sh", filepath.Join(dir, scriptName))
	cmd.Env = append(os.Environ(), "PATH="+dir+"/bin:"+os.Getenv("PATH"),
		"POD_NAME=vk-demo-0", "POD_IP=10.0.0.9", "POD_IPS=10.0.0.9", "ACL_CONFIGMAP_NAME=")
	cmd.Env = append(cmd.Env, env...)
	cmd.Stdout, cmd.Stderr = output, output
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatalf("start %s: %v", scriptName, err)
	}
	t.Cleanup(func() {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		_ = output.Close()
		if content, err := os.ReadFile(filepath.Join(dir, "output")); err == nil && t.Failed() {
			t.Logf("output of %s:\n%s", scriptName, content)
		}
	})
	return dir, cmd
}

func waitForFile(t *testing.T, path string) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if _, err := os.Stat(path); err == nil {
			return
		} else if !errors.Is(err, fs.ErrNotExist) || time.Now().After(end) {
			t.Fatalf("file %s did not appear: %v", path, err)
		}
	}
}

// Like run_failover.sh, run_cluster.sh is PID 1 and must end on SIGTERM while waiting on
// valkey-helper rather than continuing to start valkey-server.
func TestClusterScriptEndsWhenItIsStopped(t *testing.T) {
	for _, call := range []string{"cluster heal", "helper generate acl"} {
		t.Run("during "+call, func(t *testing.T) {
			dir, cmd := startScript(t, "run_cluster.sh",
				`case "$*" in "`+call+`"*) touch "$0.called"; exec sleep 60 ;; esac`,
				`touch "`+`$0`+`.started"`,
				"ACL_CONFIGMAP_NAME=acl")
			waitForFile(t, filepath.Join(dir, "opt/valkey-helper.called"))

			if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
				t.Fatal(err)
			}
			ended := make(chan struct{})
			go func() {
				_ = cmd.Wait()
				close(ended)
			}()
			select {
			case <-ended:
			case <-time.After(10 * time.Second):
				t.Fatal("run_cluster.sh goes on for 10 seconds after SIGTERM")
			}
			if got := cmd.ProcessState.ExitCode(); got != 143 {
				t.Errorf("exit code %d, want 143", got)
			}
			if _, err := os.Stat(filepath.Join(dir, "bin/valkey-server.started")); err == nil {
				t.Error("valkey-server was started after SIGTERM")
			}
		})
	}
}

// run_sentinel.sh must end on SIGTERM during sentinel merge-config, and once valkey-server
// starts, valkey-server must replace /bin/sh as the main process so SIGTERM reaches it directly
// while stdout still masks auth-pass.
func TestSentinelScriptSIGTERMAndLogMasking(t *testing.T) {
	t.Run("stops during sentinel merge-config", func(t *testing.T) {
		dir, cmd := startScript(t, "run_sentinel.sh",
			`case "$*" in "sentinel merge-config"*) touch "$0.called"; exec sleep 60 ;; esac`,
			`touch "$0.started"`)
		waitForFile(t, filepath.Join(dir, "opt/valkey-helper.called"))

		if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
			t.Fatal(err)
		}
		ended := make(chan struct{})
		go func() {
			_ = cmd.Wait()
			close(ended)
		}()
		select {
		case <-ended:
		case <-time.After(10 * time.Second):
			t.Fatal("run_sentinel.sh goes on for 10 seconds after SIGTERM")
		}
		if got := cmd.ProcessState.ExitCode(); got != 143 {
			t.Errorf("exit code %d, want 143", got)
		}
		if _, err := os.Stat(filepath.Join(dir, "bin/valkey-server.started")); err == nil {
			t.Error("valkey-server was started after SIGTERM")
		}
	})

	t.Run("valkey-server receives SIGTERM directly and auth-pass is masked", func(t *testing.T) {
		dir, cmd := startScript(t, "run_sentinel.sh",
			`exit 0`,
			`trap 'echo "sentinel shutdown auth-pass shutdown-secret"; exit 0' TERM
echo "sentinel set mymaster auth-pass live-secret"
echo "$$" > "$0.pid"
while :; do sleep 1; done`)
		pidFile := filepath.Join(dir, "bin/valkey-server.pid")
		waitForFile(t, pidFile)

		pidBytes, err := os.ReadFile(pidFile)
		if err != nil {
			t.Fatal(err)
		}
		serverPID, err := strconv.Atoi(strings.TrimSpace(string(pidBytes)))
		if err != nil {
			t.Fatalf("parse server pid %q: %v", string(pidBytes), err)
		}
		if serverPID != cmd.Process.Pid {
			t.Errorf("valkey-server PID = %d, want %d (must replace sh via exec)", serverPID, cmd.Process.Pid)
		}

		// Live output must stream and be masked before valkey-server exits.
		var liveOutput string
		for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
			b, _ := os.ReadFile(filepath.Join(dir, "output"))
			liveOutput = string(b)
			if strings.Contains(liveOutput, "sentinel set mymaster auth-pass ******") {
				break
			}
		}
		if !strings.Contains(liveOutput, "sentinel set mymaster auth-pass ******") {
			t.Errorf("live masked auth-pass not flushed before exit:\n%s", liveOutput)
		}
		if strings.Contains(liveOutput, "live-secret") {
			t.Errorf("plaintext live auth-pass leaked in output:\n%s", liveOutput)
		}

		if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
			t.Fatal(err)
		}
		ended := make(chan struct{})
		go func() {
			_ = cmd.Wait()
			close(ended)
		}()
		select {
		case <-ended:
		case <-time.After(10 * time.Second):
			t.Fatal("valkey-server did not exit within 10 seconds after SIGTERM")
		}
		if got := cmd.ProcessState.ExitCode(); got != 0 {
			t.Errorf("exit code %d, want 0 from trapped server", got)
		}
		// wait briefly for background sed to flush after FIFO EOF
		var output string
		for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
			b, _ := os.ReadFile(filepath.Join(dir, "output"))
			output = string(b)
			if strings.Contains(output, "sentinel shutdown auth-pass ******") {
				break
			}
		}
		if !strings.Contains(output, "sentinel shutdown auth-pass ******") {
			t.Errorf("masked shutdown auth-pass not found in output:\n%s", output)
		}
		if strings.Contains(output, "shutdown-secret") {
			t.Errorf("plaintext shutdown auth-pass leaked in output:\n%s", output)
		}
	})
}
