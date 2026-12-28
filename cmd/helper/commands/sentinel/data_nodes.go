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
	"net"
	"os"
	"path/filepath"
	"time"

	"github.com/chideat/valkey-operator/cmd/helper/commands"
	"github.com/chideat/valkey-operator/pkg/valkey"
	"github.com/go-logr/logr"
	"github.com/urfave/cli/v2"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

// ExitCodeNoPrimary is the exit code of `sentinel failover` for a data node that must not start:
// another data node has the data, and none of them was the primary until the time was up.
// run_failover.sh does not start the server then.
const ExitCodeNoPrimary = 3

// lookupPause is the time between two lookups of a data node that must not start yet.
const lookupPause = 5 * time.Second

const (
	// dataDir is where a data node keeps its data set, under the default file and directory names
	// the server uses. The operator forbids dir, dbfilename, and appendfilename in customConfigs.
	dataDir     = "/data"
	rdbFileName = "dump.rdb"
	aofDirName  = "appendonlydir"

	// AskDataNodesTimeout is the time the data nodes are asked for, after the time the sentinel
	// nodes had. Both have to be over before the startup probe ends the container.
	AskDataNodesTimeout = 10 * time.Second
)

// hasDataSet tells whether the directory holds a data set the server loads when it starts: an
// RDB file, or append-only files. When it cannot tell, it says yes: the node then starts as it
// always did.
func hasDataSet(dir string) bool {
	if _, err := os.Stat(filepath.Join(dir, rdbFileName)); !os.IsNotExist(err) {
		return true
	}
	entries, err := os.ReadDir(filepath.Join(dir, aofDirName))
	return len(entries) > 0 || (err != nil && !os.IsNotExist(err))
}

// dataNode is a running data node of the instance: the address its replicas use, and what the
// node says about itself.
type dataNode struct {
	addr string
	info *valkey.NodeInfo
}

// pickPrimary reads the answers of the running data nodes for a node that has no data set and
// that the sentinel nodes named no primary.
//
// addr is the primary to follow: the one with the most keys. A primary without keys is not
// followed.
//
// wait is set when no primary has keys but another node has. That node is a replica with the
// data, and until it is made the primary this node cannot start: as a primary it would have
// none of the data, and a replica that finds it at the address of its old primary loads that.
//
// With neither, no node that answered has data, and the node starts as a primary as before.
func pickPrimary(nodes []dataNode) (addr string, wait bool) {
	var keys int64
	for _, node := range nodes {
		if node.info == nil || node.info.Dbsize == 0 {
			continue
		}
		if node.info.Role != valkey.MasterRole {
			wait = true
			continue
		}
		if node.info.Dbsize > keys {
			addr, keys = node.addr, node.info.Dbsize
		}
	}
	return addr, addr == "" && wait
}

// findPrimary asks the sentinel nodes for the primary, and when they name none the other data
// nodes. It returns the address of a primary that the data nodes named; the one the sentinel nodes
// name is printed by failover.
//
// A node that must not start asks again until ctx is over: the sentinel nodes or the operator
// will make the node with the data the primary, and the sooner this node sees it, the sooner it
// can start. When the time is up without that, the error has ExitCodeNoPrimary.
func findPrimary(ctx context.Context, pause time.Duration, failover func() error, askDataNodes func() (addr string, wait bool)) (string, error) {
	for {
		err := failover()
		if err == nil {
			return "", nil
		}
		addr, wait := askDataNodes()
		if addr != "" {
			return addr, nil
		}
		if !wait {
			return "", err
		}
		select {
		case <-ctx.Done():
			return "", cli.Exit("a data node has the data and none is the master, not starting as one", ExitCodeNoPrimary)
		case <-time.After(pause):
		}
	}
}

// siblingPodIPs returns the addresses of the other pods of the StatefulSet the pod belongs to.
// A pod that is stopping is one of them: it may still be the one with the data.
func siblingPodIPs(ctx context.Context, client kubernetes.Interface, namespace, podName string) ([]string, error) {
	pod, err := client.CoreV1().Pods(namespace).Get(ctx, podName, metav1.GetOptions{})
	if err != nil {
		return nil, err
	}
	var owner string
	for _, ref := range pod.OwnerReferences {
		if ref.Kind == "StatefulSet" {
			owner = ref.Name
		}
	}
	if owner == "" {
		return nil, nil
	}
	sts, err := client.AppsV1().StatefulSets(namespace).Get(ctx, owner, metav1.GetOptions{})
	if err != nil {
		return nil, err
	}
	selector, err := metav1.LabelSelectorAsSelector(sts.Spec.Selector)
	if err != nil {
		return nil, err
	}
	pods, err := client.CoreV1().Pods(namespace).List(ctx, metav1.ListOptions{LabelSelector: selector.String()})
	if err != nil {
		return nil, err
	}

	var ips []string
	for _, item := range pods.Items {
		if item.GetName() != podName && item.Status.PodIP != "" {
			ips = append(ips, item.Status.PodIP)
		}
	}
	return ips, nil
}

// askDataNode asks the data node at the address of a pod who it is.
func askDataNode(ctx context.Context, ip string, authInfo *valkey.AuthInfo) (*dataNode, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Second*3)
	defer cancel()

	addr := net.JoinHostPort(ip, "6379")
	client := valkey.NewValkeyClient(addr, *authInfo)
	defer client.Close()

	info, err := client.Info(ctx)
	if err != nil {
		return nil, err
	}
	// the address the node announces is the one the sentinel nodes and the operator know it by
	if config, err := client.ConfigGet(ctx, "replica-announce-*"); err == nil {
		if ip, port := config["replica-announce-ip"], config["replica-announce-port"]; ip != "" && port != "" && port != "0" {
			addr = net.JoinHostPort(ip, port)
		}
	}
	return &dataNode{addr: addr, info: info}, nil
}

// askSiblingNodes queries each IP with ask until all are tried or ctx is done, then runs
// pickPrimary on the answers collected so far.
func askSiblingNodes(ctx context.Context, ips []string, ask func(context.Context, string) (*dataNode, error), logger logr.Logger) (addr string, wait bool) {
	var nodes []dataNode
	for _, ip := range ips {
		// A connection attempt has a time of its own and does not end with ctx. When the time is
		// up no further node is asked, or the lookup would grow with the number of replicas.
		if ctx.Err() != nil {
			break
		}
		if node, err := ask(ctx, ip); err != nil {
			logger.Error(err, "ask data node failed", "node", ip)
		} else {
			logger.Info("data node answered", "node", ip, "role", node.info.Role, "keys", node.info.Dbsize)
			nodes = append(nodes, *node)
		}
	}
	return pickPrimary(nodes)
}

// AskDataNodes asks the other data nodes of the instance that are running, for a node that the
// sentinel nodes named no primary, and returns what pickPrimary makes of their answers. A node
// that does not answer says nothing: when none does, or the pods cannot be listed, the node
// starts as a primary as before.
func AskDataNodes(ctx context.Context, c *cli.Context, client kubernetes.Interface, logger logr.Logger) (addr string, wait bool) {
	authInfo, err := commands.LoadAuthInfo(c, ctx)
	if err != nil {
		logger.Error(err, "load valkey operator user info failed")
		return "", false
	}
	ips, err := siblingPodIPs(ctx, client, c.String("namespace"), c.String("pod-name"))
	if err != nil {
		logger.Error(err, "list the other data pods failed")
		return "", false
	}

	return askSiblingNodes(ctx, ips, func(ctx context.Context, ip string) (*dataNode, error) {
		return askDataNode(ctx, ip, authInfo)
	}, logger)
}
