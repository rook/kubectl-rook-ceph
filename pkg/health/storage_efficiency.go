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

package health

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"text/tabwriter"

	"github.com/rook/kubectl-rook-ceph/pkg/exec"
	"github.com/rook/kubectl-rook-ceph/pkg/k8sutil"
	"github.com/rook/kubectl-rook-ceph/pkg/logging"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

type cephDfDetail struct {
	Stats cephDfDetailStats  `json:"stats"`
	Pools []cephDfDetailPool `json:"pools"`
}

type cephDfDetailStats struct {
	TotalBytes        int64   `json:"total_bytes"`
	TotalUsedRawBytes int64   `json:"total_used_raw_bytes"`
	TotalAvailBytes   int64   `json:"total_avail_bytes"`
	TotalUsedRawRatio float64 `json:"total_used_raw_ratio"`
}

type cephDfDetailPool struct {
	Name  string              `json:"name"`
	ID    int                 `json:"id"`
	Stats cephDfDetailPoolSts `json:"stats"`
}

type cephDfDetailPoolSts struct {
	Stored             int64   `json:"stored"`
	StoredRaw          int64   `json:"stored_raw"`
	MaxAvail           int64   `json:"max_avail"`
	PercentUsed        float64 `json:"percent_used"`
	CompressBytesUsed  int64   `json:"compress_bytes_used"`
	CompressUnderBytes int64   `json:"compress_under_bytes"`
}

// StorageEfficiency holds the computed storage capacity efficiency metrics.
type StorageEfficiency struct {
	RawCapacity          int64            `json:"raw_capacity"`
	RawUsed              int64            `json:"raw_used"`
	RawAvailable         int64            `json:"raw_available"`
	UsedRatio            float64          `json:"used_ratio"`
	TotalStored          int64            `json:"total_stored"`
	TotalProvisioned     int64            `json:"total_provisioned"`
	ThinProvisionSavings int64            `json:"thin_provision_savings"`
	CompressSavings      int64            `json:"compress_savings"`
	CompressOriginal     int64            `json:"compress_original"`
	CompressActual       int64            `json:"compress_actual"`
	EfficiencyRatio      float64          `json:"efficiency_ratio"`
	Pools                []PoolEfficiency `json:"pools"`
}

// PoolEfficiency holds per-pool storage efficiency details.
type PoolEfficiency struct {
	Name               string  `json:"name"`
	Stored             int64   `json:"stored"`
	StoredRaw          int64   `json:"stored_raw"`
	MaxAvail           int64   `json:"max_avail"`
	PercentUsed        float64 `json:"percent_used"`
	CompressBytesUsed  int64   `json:"compress_bytes_used"`
	CompressUnderBytes int64   `json:"compress_under_bytes"`
	CompressRatio      float64 `json:"compress_ratio"`
}

// GetStorageEfficiency gathers Ceph and PVC data to compute storage capacity efficiency.
func GetStorageEfficiency(ctx context.Context, clientsets *k8sutil.Clientsets, operatorNamespace, clusterNamespace string) (*StorageEfficiency, error) {
	dfOut, err := exec.RunCommandInOperatorPod(ctx, clientsets, "ceph", []string{"df", "detail", "--format", "json"}, operatorNamespace, clusterNamespace, true)
	if err != nil {
		return nil, fmt.Errorf("failed to get ceph df detail: %w", err)
	}

	var df cephDfDetail
	if err := json.Unmarshal([]byte(dfOut), &df); err != nil {
		return nil, fmt.Errorf("failed to parse ceph df detail: %w", err)
	}

	eff := &StorageEfficiency{
		RawCapacity:  df.Stats.TotalBytes,
		RawUsed:      df.Stats.TotalUsedRawBytes,
		RawAvailable: df.Stats.TotalAvailBytes,
		UsedRatio:    df.Stats.TotalUsedRawRatio,
	}

	for _, pool := range df.Pools {
		pe := PoolEfficiency{
			Name:               pool.Name,
			Stored:             pool.Stats.Stored,
			StoredRaw:          pool.Stats.StoredRaw,
			MaxAvail:           pool.Stats.MaxAvail,
			PercentUsed:        pool.Stats.PercentUsed,
			CompressBytesUsed:  pool.Stats.CompressBytesUsed,
			CompressUnderBytes: pool.Stats.CompressUnderBytes,
		}
		if pool.Stats.CompressBytesUsed > 0 {
			pe.CompressRatio = float64(pool.Stats.CompressUnderBytes) / float64(pool.Stats.CompressBytesUsed)
		}
		eff.Pools = append(eff.Pools, pe)

		eff.TotalStored += pool.Stats.Stored
		eff.CompressOriginal += pool.Stats.CompressUnderBytes
		eff.CompressActual += pool.Stats.CompressBytesUsed
	}

	eff.CompressSavings = eff.CompressOriginal - eff.CompressActual

	totalProvisioned, err := getTotalProvisionedBytes(ctx, clientsets)
	if err != nil {
		logging.Warning("could not compute provisioned PVC sizes: %v", err)
	} else {
		eff.TotalProvisioned = totalProvisioned
		if totalProvisioned > eff.TotalStored {
			eff.ThinProvisionSavings = totalProvisioned - eff.TotalStored
		}
	}

	if eff.RawUsed > 0 {
		totalSavings := eff.ThinProvisionSavings + eff.CompressSavings
		eff.EfficiencyRatio = float64(totalSavings+eff.RawUsed) / float64(eff.RawUsed)
	}

	return eff, nil
}

func getTotalProvisionedBytes(ctx context.Context, clientsets *k8sutil.Clientsets) (int64, error) {
	pvcs, err := clientsets.Kube.CoreV1().PersistentVolumeClaims("").List(ctx, metav1.ListOptions{})
	if err != nil {
		return 0, fmt.Errorf("failed to list PVCs: %w", err)
	}

	scs, err := clientsets.Kube.StorageV1().StorageClasses().List(ctx, metav1.ListOptions{})
	if err != nil {
		return 0, fmt.Errorf("failed to list StorageClasses: %w", err)
	}

	cephSCNames := make(map[string]bool)
	for _, sc := range scs.Items {
		if isCephCSIProvisioner(sc.Provisioner) {
			cephSCNames[sc.Name] = true
		}
	}

	var total int64
	for _, pvc := range pvcs.Items {
		scName := ""
		if pvc.Spec.StorageClassName != nil {
			scName = *pvc.Spec.StorageClassName
		}
		if !cephSCNames[scName] {
			continue
		}
		if qty, ok := pvc.Spec.Resources.Requests["storage"]; ok {
			total += qty.Value()
		}
	}
	return total, nil
}

func isCephCSIProvisioner(provisioner string) bool {
	return strings.Contains(provisioner, "rbd.csi.ceph.com") ||
		strings.Contains(provisioner, "cephfs.csi.ceph.com")
}

// PrintStorageEfficiency outputs the efficiency report in the given format.
func PrintStorageEfficiency(eff *StorageEfficiency, format string) {
	switch format {
	case "json":
		data, err := json.MarshalIndent(eff, "", "  ")
		if err != nil {
			logging.Fatal(fmt.Errorf("failed to marshal JSON: %v", err))
		}
		fmt.Fprintln(os.Stdout, string(data))
	default:
		printStorageEfficiencyText(eff)
	}
}

func printStorageEfficiencyText(eff *StorageEfficiency) {
	sep := strings.Repeat("=", 72)

	logging.Plain("%s", sep)
	logging.Plain("STORAGE CAPACITY EFFICIENCY")
	logging.Plain("%s", sep)

	logging.Plain("")
	logging.Plain("Cluster Capacity:")
	logging.Plain("  Raw Capacity:    %s", humanizeBytes(eff.RawCapacity))
	logging.Plain("  Raw Used:        %s (%.1f%%)", humanizeBytes(eff.RawUsed), eff.UsedRatio*100)
	logging.Plain("  Raw Available:   %s", humanizeBytes(eff.RawAvailable))
	logging.Plain("  Stored (logical): %s", humanizeBytes(eff.TotalStored))

	logging.Plain("")
	logging.Plain("Thin Provisioning:")
	if eff.TotalProvisioned > 0 {
		logging.Plain("  PVC Provisioned: %s", humanizeBytes(eff.TotalProvisioned))
		logging.Plain("  Actually Stored: %s", humanizeBytes(eff.TotalStored))
		logging.Plain("  Savings:         %s", humanizeBytes(eff.ThinProvisionSavings))
	} else {
		logging.Plain("  (no Ceph CSI PVCs found)")
	}

	logging.Plain("")
	logging.Plain("Compression:")
	if eff.CompressOriginal > 0 {
		ratio := float64(eff.CompressOriginal) / float64(eff.CompressActual)
		logging.Plain("  Original Size:   %s", humanizeBytes(eff.CompressOriginal))
		logging.Plain("  Compressed Size: %s", humanizeBytes(eff.CompressActual))
		logging.Plain("  Savings:         %s (%.1fx ratio)", humanizeBytes(eff.CompressSavings), ratio)
	} else {
		logging.Plain("  (no compression data available)")
	}

	logging.Plain("")
	logging.Plain("%s", sep)
	logging.Plain("EFFICIENCY SUMMARY")
	logging.Plain("%s", sep)

	totalSavings := eff.ThinProvisionSavings + eff.CompressSavings
	logging.Plain("  Total Savings:        %s", humanizeBytes(totalSavings))
	logging.Plain("  Efficiency Ratio:     %.2fx", eff.EfficiencyRatio)

	if len(eff.Pools) > 0 {
		logging.Plain("")
		logging.Plain("%s", sep)
		logging.Plain("PER-POOL DETAILS")
		logging.Plain("%s", sep)
		logging.Plain("")

		tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(tw, "POOL\tSTORED\tRAW USED\tAVAIL\tUSED%\tCOMPRESS RATIO")
		for _, p := range eff.Pools {
			compRatio := "-"
			if p.CompressRatio > 0 {
				compRatio = fmt.Sprintf("%.1fx", p.CompressRatio)
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%.1f%%\t%s\n",
				p.Name,
				humanizeBytes(p.Stored),
				humanizeBytes(p.StoredRaw),
				humanizeBytes(p.MaxAvail),
				p.PercentUsed*100,
				compRatio,
			)
		}
		tw.Flush()
	}
}
