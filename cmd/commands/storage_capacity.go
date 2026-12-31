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

package command

import (
	"fmt"

	"github.com/rook/kubectl-rook-ceph/pkg/health"
	"github.com/rook/kubectl-rook-ceph/pkg/logging"
	"github.com/spf13/cobra"
)

var storageCapacityOutput string

// StorageCapacityCmd prints storage capacity efficiency metrics.
var StorageCapacityCmd = &cobra.Command{
	Use:     "storage-capacity",
	Short:   "print storage capacity efficiency metrics",
	Long:    `Show how much storage is being saved through thin provisioning and compression. Reports provisioned vs actual usage, compression ratios, and a total efficiency number.`,
	Aliases: []string{"capacity"},
	Args:    cobra.NoArgs,
	Example: "kubectl rook-ceph storage-capacity\nkubectl rook-ceph storage-capacity -o json",
	PreRun: func(cmd *cobra.Command, args []string) {
		verifyOperatorPodIsRunning(cmd.Context(), clientSets)
	},
	Run: func(cmd *cobra.Command, _ []string) {
		eff, err := health.GetStorageEfficiency(cmd.Context(), clientSets, operatorNamespace, cephClusterNamespace)
		if err != nil {
			logging.Fatal(fmt.Errorf("failed to get storage efficiency: %w", err))
		}

		health.PrintStorageEfficiency(eff, storageCapacityOutput)
	},
}

func init() {
	StorageCapacityCmd.Flags().StringVarP(&storageCapacityOutput, "output", "o", "text", "output format: text, json")
}
