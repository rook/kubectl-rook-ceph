/*
Copyright 2026 The Rook Authors. All rights reserved.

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

package rbd

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/rook/kubectl-rook-ceph/pkg/exec"
	"github.com/rook/kubectl-rook-ceph/pkg/k8sutil"
)

const (
	flagObjectMapInvalid = "object map invalid"
	flagFastDiffInvalid  = "fast diff invalid"
)

// rbdJSON runs an rbd command with --format json and decodes its output into out.
// runRBD runs an rbd command in the operator pod and returns its output.
func runRBD(ctx context.Context, clientsets *k8sutil.Clientsets, operatorNamespace, clusterNamespace string, args ...string) (string, error) {
	return exec.RunCommandInOperatorPod(ctx, clientsets, "rbd", args, operatorNamespace, clusterNamespace, true)
}

func rbdJSON(ctx context.Context, clientsets *k8sutil.Clientsets, operatorNamespace, clusterNamespace string, out any, args ...string) error {
	args = append(args, "--format", "json")
	stdout, err := runRBD(ctx, clientsets, operatorNamespace, clusterNamespace, args...)
	if err != nil {
		return fmt.Errorf("rbd %s: %w", strings.Join(args, " "), err)
	}
	if err := json.Unmarshal([]byte(stdout), out); err != nil {
		return fmt.Errorf("parse output of rbd %s: %w", strings.Join(args, " "), err)
	}
	return nil
}

// rbdInfo is the subset of `rbd info` output the plugin cares about.
type rbdInfo struct {
	Features  []string `json:"features"`
	Flags     []string `json:"flags"`
	Mirroring *struct {
		State   string `json:"state"`
		Primary bool   `json:"primary"`
	} `json:"mirroring"`
}

// getInfo runs `rbd info` on an image spec, which may carry an @snapshot suffix.
func getInfo(ctx context.Context, clientsets *k8sutil.Clientsets, operatorNamespace, clusterNamespace string, spec string) (rbdInfo, error) {
	var info rbdInfo
	err := rbdJSON(ctx, clientsets, operatorNamespace, clusterNamespace, &info, "info", spec)
	return info, err
}

// missingFeatures returns the features from want that the image lacks, in the
// order given.
func (info rbdInfo) missingFeatures(want []string) []string {
	have := map[string]bool{}
	for _, f := range info.Features {
		have[f] = true
	}
	var missing []string
	for _, f := range want {
		if !have[f] {
			missing = append(missing, f)
		}
	}
	return missing
}

// hasInvalidFlags reports whether the object-map or fast-diff is flagged invalid.
func (info rbdInfo) hasInvalidFlags() bool {
	for _, f := range info.Flags {
		if f == flagObjectMapInvalid || f == flagFastDiffInvalid {
			return true
		}
	}
	return false
}

// isSecondary reports whether the image is a non-primary mirrored image.
func (info rbdInfo) isSecondary() bool {
	return info.Mirroring != nil && info.Mirroring.State == "enabled" && !info.Mirroring.Primary
}

// watcherCount returns the number of clients watching the image.
func watcherCount(ctx context.Context, clientsets *k8sutil.Clientsets, operatorNamespace, clusterNamespace string, spec string) (int, error) {
	var st struct {
		Watchers []struct {
			Address string `json:"address"`
		} `json:"watchers"`
	}
	if err := rbdJSON(ctx, clientsets, operatorNamespace, clusterNamespace, &st, "status", spec); err != nil {
		return 0, err
	}
	return len(st.Watchers), nil
}

// userSnapshots returns the names of the user snapshots of the image,
// skipping trash and other internal snapshot namespaces.
func userSnapshots(ctx context.Context, clientsets *k8sutil.Clientsets, operatorNamespace, clusterNamespace string, spec string) ([]string, error) {
	var snaps []struct {
		Name      string `json:"name"`
		Namespace *struct {
			Type string `json:"type"`
		} `json:"namespace"`
	}
	if err := rbdJSON(ctx, clientsets, operatorNamespace, clusterNamespace, &snaps, "snap", "ls", spec); err != nil {
		return nil, err
	}
	var names []string
	for _, s := range snaps {
		if s.Namespace != nil && s.Namespace.Type != "" && s.Namespace.Type != "user" {
			continue
		}
		names = append(names, s.Name)
	}
	return names, nil
}
