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

package command

import (
	"fmt"

	rbd "github.com/rook/kubectl-rook-ceph/pkg/rbd"

	"github.com/rook/kubectl-rook-ceph/pkg/exec"
	"github.com/rook/kubectl-rook-ceph/pkg/logging"
	"github.com/spf13/cobra"
)

// RbdCmd represents the rbd command
var RbdCmd = &cobra.Command{
	Use:                "rbd",
	Short:              "call a 'rbd' CLI command with arbitrary args",
	DisableFlagParsing: true,
	Args:               cobra.MinimumNArgs(1),
	PreRun: func(cmd *cobra.Command, args []string) {
		verifyOperatorPodIsRunning(cmd.Context(), clientSets)
	},
	Run: func(cmd *cobra.Command, args []string) {
		_, err := exec.RunCommandInOperatorPod(cmd.Context(), clientSets, cmd.Use, args, operatorNamespace, cephClusterNamespace, false)
		if err != nil {
			logging.Fatal(err)
		}
	},
}

var listCmdRbd = &cobra.Command{
	Use:   "ls",
	Short: "Print the list of rbd images.",
	Run: func(cmd *cobra.Command, args []string) {
		ctx := cmd.Context()
		rbd.ListImages(ctx, clientSets, operatorNamespace, cephClusterNamespace)
	},
}

var fastDiffCmd = &cobra.Command{
	Use:   "fast-diff",
	Short: "Check and enable the exclusive-lock, object-map and fast-diff features of rbd images",
}

var fastDiffStatusCmd = &cobra.Command{
	Use:   "status",
	Short: "List rbd images that miss a fast-diff feature or have an invalid object map",
	Args:  cobra.NoArgs,
	Run: func(cmd *cobra.Command, args []string) {
		pool, _ := cmd.Flags().GetString("pool")
		radosNamespace, _ := cmd.Flags().GetString("rados-namespace")
		if err := rbd.FastDiffStatus(cmd.Context(), clientSets, operatorNamespace, cephClusterNamespace, pool, radosNamespace); err != nil {
			logging.Fatal(err)
		}
	},
}

var fastDiffEnableCmd = &cobra.Command{
	Use:   "enable (--all | <image>...)",
	Short: "Enable the missing fast-diff features and rebuild invalid object maps",
	Long: `Enable the missing exclusive-lock, object-map and fast-diff features and rebuild
invalid object maps. Images that are mirrored secondaries or mapped (have
watchers) are skipped. Images are given as pool/[rados-namespace/]image, or as
a bare image name together with --pool.`,
	Args: func(cmd *cobra.Command, args []string) error {
		all, _ := cmd.Flags().GetBool("all")
		switch {
		case all && len(args) > 0:
			return fmt.Errorf("--all cannot be combined with image names")
		case !all && len(args) == 0:
			return fmt.Errorf("specify --all or at least one image")
		}
		return nil
	},
	Run: func(cmd *cobra.Command, args []string) {
		opts := rbd.FastDiffEnableOptions{Images: args}
		opts.All, _ = cmd.Flags().GetBool("all")
		opts.DryRun, _ = cmd.Flags().GetBool("dry-run")
		opts.Pool, _ = cmd.Flags().GetString("pool")
		opts.RadosNamespace, _ = cmd.Flags().GetString("rados-namespace")
		if err := rbd.FastDiffEnable(cmd.Context(), clientSets, operatorNamespace, cephClusterNamespace, opts); err != nil {
			logging.Fatal(err)
		}
	},
}

func init() {
	fastDiffCmd.PersistentFlags().String("pool", "", "Limit to this block pool (default: all block pools)")
	fastDiffCmd.PersistentFlags().String("rados-namespace", "", "Limit to this rados namespace")
	fastDiffEnableCmd.Flags().Bool("all", false, "Enable on all images that need it")
	fastDiffEnableCmd.Flags().Bool("dry-run", false, "Only print what would be done")
	fastDiffCmd.AddCommand(fastDiffStatusCmd, fastDiffEnableCmd)
	RbdCmd.AddCommand(listCmdRbd, fastDiffCmd)
}
