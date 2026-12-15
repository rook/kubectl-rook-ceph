/*
Copyright 2023 The Rook Authors. All rights reserved.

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

package exec

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/url"
	"os"

	"github.com/rook/kubectl-rook-ceph/pkg/k8sutil"
	"golang.org/x/term"

	v1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/remotecommand"
	"k8s.io/streaming/pkg/httpstream"
)

var (
	OperatorNamespace    string // operator namespae
	CephClusterNamespace string // Cephcluster namespace
)

func RunCommandInOperatorPod(ctx context.Context, clientsets *k8sutil.Clientsets, cmd string, args []string, operatorNamespace, clusterNamespace string, returnOutput bool) (string, error) {
	var pod v1.Pod
	var err error

	pod, err = k8sutil.WaitForPodToRun(ctx, clientsets.Kube, operatorNamespace, "app=rook-ceph-operator")
	if err != nil {
		return "", fmt.Errorf("failed to wait for operator pod to run. %w", err)
	}

	var stdout, stderr bytes.Buffer

	err = execCmdInPod(ctx, clientsets, cmd, pod.Name, "rook-ceph-operator", pod.Namespace, clusterNamespace, args, &stdout, &stderr, returnOutput, false)
	if err != nil {
		err = fmt.Errorf("%s. %w", stderr.String(), err)
	}
	var out string
	if returnOutput {
		out = stdout.String()
	}
	return out, err
}

func RunCommandInToolboxPod(ctx context.Context, clientsets *k8sutil.Clientsets, cmd string, args []string, clusterNamespace string, returnOutput bool) (string, error) {
	var pod v1.Pod
	var err error

	pod, err = k8sutil.WaitForPodToRun(ctx, clientsets.Kube, clusterNamespace, "app=rook-ceph-tools")
	if err != nil {
		return "", fmt.Errorf("failed to wait for operator pod to run. %w", err)
	}

	var stdout, stderr bytes.Buffer

	err = execCmdInPod(ctx, clientsets, cmd, pod.Name, "rook-ceph-tools", pod.Namespace, clusterNamespace, args, &stdout, &stderr, returnOutput, false)
	if err != nil {
		err := fmt.Errorf("failed to run command. %w", err)
		if !returnOutput {
			return "", err
		}
		return stdout.String(), err
	}
	if !returnOutput {
		return "", nil
	}

	fmt.Println(stderr.String())
	return stdout.String(), nil
}

type terminalSizeQueue struct {
	size *remotecommand.TerminalSize
}

func (q *terminalSizeQueue) Next() *remotecommand.TerminalSize {
	size := q.size
	q.size = nil
	return size
}

func RunShellInLabeledPod(ctx context.Context, clientsets *k8sutil.Clientsets, clusterNamespace, labelSelector, container string) error {
	pod, err := k8sutil.WaitForPodToRun(ctx, clientsets.Kube, clusterNamespace, labelSelector)
	if err != nil {
		return fmt.Errorf("failed to wait for pod with labels %q to run. %w", labelSelector, err)
	}

	stdin := int(os.Stdin.Fd())
	if !term.IsTerminal(stdin) {
		return fmt.Errorf("stdin is not a terminal")
	}

	terminalState, err := term.MakeRaw(stdin)
	if err != nil {
		return fmt.Errorf("failed to configure terminal. %w", err)
	}
	defer func() {
		_ = term.Restore(stdin, terminalState)
	}()

	width, height, err := term.GetSize(stdin)
	if err != nil {
		return fmt.Errorf("failed to get terminal size. %w", err)
	}

	req := clientsets.Kube.CoreV1().RESTClient().
		Post().
		Namespace(pod.Namespace).
		Resource("pods").
		Name(pod.Name).
		SubResource("exec").
		VersionedParams(&v1.PodExecOptions{
			Container: container,
			Command:   []string{"/bin/bash"},
			Stdin:     true,
			Stdout:    true,
			TTY:       true,
		}, scheme.ParameterCodec)

	executor, err := createExecutor(req.URL(), clientsets.KubeConfig)
	if err != nil {
		return fmt.Errorf("failed to create remote command executor. %w", err)
	}

	err = executor.StreamWithContext(ctx, remotecommand.StreamOptions{
		Stdin:  os.Stdin,
		Stdout: os.Stdout,
		Tty:    true,
		TerminalSizeQueue: &terminalSizeQueue{size: &remotecommand.TerminalSize{
			Width:  uint16(width),  //nolint:gosec // term.GetSize derives this from a 16-bit OS field, so it always fits
			Height: uint16(height), //nolint:gosec // term.GetSize derives this from a 16-bit OS field, so it always fits
		}},
	})
	if err != nil {
		return fmt.Errorf("failed to open shell in pod %q. %w", pod.Name, err)
	}
	return nil
}

func RunCommandInLabeledPod(ctx context.Context, clientsets *k8sutil.Clientsets, label, container, cmd string, args []string, clusterNamespace string, returnOutput bool) (string, error) {
	var list *v1.PodList
	var err error

	opts := metav1.ListOptions{LabelSelector: label}
	list, err = clientsets.Kube.CoreV1().Pods(clusterNamespace).List(ctx, opts)
	if err != nil || len(list.Items) == 0 {
		return "", fmt.Errorf("failed to get rook mon pod where the command could be executed. %w", err)
	}
	var stdout, stderr bytes.Buffer
	err = execCmdInPod(ctx, clientsets, cmd, list.Items[0].Name, container, list.Items[0].Namespace, clusterNamespace, args, &stdout, &stderr, returnOutput, false)
	if err != nil {
		err := fmt.Errorf("failed to run command. %w", err)
		if !returnOutput {
			return "", err
		}
		return stdout.String(), err
	}
	if !returnOutput {
		return "", nil
	}

	fmt.Println(stderr.String())
	return stdout.String(), nil
}

// RunCommandInPod executes a command in a specific named pod. Skips --conf injection since the target pod may not
// have rook config files.
func RunCommandInPod(ctx context.Context, clientsets *k8sutil.Clientsets, cmd string, args []string, podName, containerName, podNamespace string, returnOutput bool) (string, error) {
	var stdout, stderr bytes.Buffer
	err := execCmdInPod(ctx, clientsets, cmd, podName, containerName, podNamespace, "", args, &stdout, &stderr, returnOutput, true)
	if err != nil {
		err = fmt.Errorf("%s. %w", stderr.String(), err)
	}
	var out string
	if returnOutput {
		out = stdout.String()
	}
	return out, err
}

// Function taken from the official kubernetes/kubectl repository:
// https://github.com/kubernetes/kubectl/blob/9c3ad25b9bb3fd8dd67b5a53640e513264efd660/pkg/cmd/exec/exec.go#L164-L179
// createExecutor returns the Executor or an error if one occurred.
func createExecutor(url *url.URL, config *rest.Config) (remotecommand.Executor, error) {
	// WebSockets is always attempted first, falling back to SPDY.
	// WebSocketExecutor must be "GET" method as described in RFC 6455 Sec. 4.1 (page 17).
	websocketExec, err := remotecommand.NewWebSocketExecutor(config, "GET", url.String())
	if err != nil {
		return nil, err
	}
	spdyExec, err := remotecommand.NewSPDYExecutor(config, "POST", url)
	if err != nil {
		return nil, err
	}
	return remotecommand.NewFallbackExecutor(websocketExec, spdyExec, func(err error) bool {
		return httpstream.IsUpgradeFailure(err) || httpstream.IsHTTPSProxyError(err)
	})
}

// execCmdInPod exec command on specific pod and wait the command's output.
func execCmdInPod(ctx context.Context, clientsets *k8sutil.Clientsets,
	command, podName, containerName, podNamespace, clusterNamespace string,
	args []string, stdout, stderr io.Writer, returnOutput, skipConf bool,
) error {
	if len(args) < 1 {
		return fmt.Errorf("no arg passed to exec with %q command", command)
	}

	cmd := []string{}
	cmd = append(cmd, command)
	cmd = append(cmd, args...)

	if !skipConf {
		if containerName == "rook-ceph-tools" {
			cmd = append(cmd, "--connect-timeout=10")
		} else if cmd[0] == "ceph" {
			if len(cmd) > 1 && cmd[1] == "daemon" {
				cmd = append(cmd, "--connect-timeout=10")
			} else {
				cmd = append(cmd, "--connect-timeout=10", fmt.Sprintf("--conf=/var/lib/rook/%s/%s.config", clusterNamespace, clusterNamespace))
			}
		} else if cmd[0] == "rbd" {
			cmd = append(cmd, fmt.Sprintf("--conf=/var/lib/rook/%s/%s.config", clusterNamespace, clusterNamespace))
		} else if cmd[0] == "rados" {
			cmd = append(cmd, fmt.Sprintf("--conf=/var/lib/rook/%s/%s.config", clusterNamespace, clusterNamespace))
		} else if cmd[0] == "radosgw-admin" {
			cmd = append(cmd, fmt.Sprintf("--conf=/var/lib/rook/%s/%s.config", clusterNamespace, clusterNamespace))
		}
	} else if cmd[0] == "ceph" {
		cmd = append(cmd, "--connect-timeout=10")
	}

	// Prepare the API URL used to execute another process within the Pod.  In
	// this case, we'll run a remote shell.
	req := clientsets.Kube.CoreV1().RESTClient().
		Post().
		Namespace(podNamespace).
		Resource("pods").
		Name(podName).
		SubResource("exec").
		VersionedParams(&v1.PodExecOptions{
			Container: containerName,
			Command:   cmd,
			Stdout:    true,
			Stderr:    true,
			TTY:       false,
		}, scheme.ParameterCodec)

	exec, err := createExecutor(req.URL(), clientsets.KubeConfig)
	if err != nil {
		return fmt.Errorf("failed to create remote command executor. %w", err)
	}

	// returnOutput is true, the command's output will be print on shell directly with os.Stdout or os.Stderr
	if !returnOutput {
		// Connect this process' std{in,out,err} to the remote shell process.
		err = exec.StreamWithContext(ctx, remotecommand.StreamOptions{
			Stdout: os.Stdout,
			Stderr: os.Stderr,
			Tty:    false,
		})
	} else {
		// Connect this process' std{in,out,err} to the remote shell process.
		err = exec.StreamWithContext(ctx, remotecommand.StreamOptions{
			Stdout: stdout,
			Stderr: stderr,
			Tty:    false,
		})
	}
	if err != nil {
		return fmt.Errorf("failed to run command. %w", err)
	}
	return nil
}
