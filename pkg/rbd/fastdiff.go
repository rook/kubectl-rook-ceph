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
	"fmt"
	"os"
	"strings"
	"text/tabwriter"

	"github.com/rook/kubectl-rook-ceph/pkg/k8sutil"
)

// FastDiffFeatures lists the features in the order they must be enabled; each
// feature depends on the previous one.
var FastDiffFeatures = []string{"exclusive-lock", "object-map", "fast-diff"}

// Image metadata keys ceph-csi sets on the images it provisions.
const (
	metaPVCName      = "csi.storage.k8s.io/pvc/name"
	metaPVCNamespace = "csi.storage.k8s.io/pvc/namespace"
)

// noValue is printed for empty columns, as in `rbd ls`.
const noValue = "---"

// FastDiffStatus prints the RBD images that miss a fast-diff feature or have an
// invalid object map, followed by a summary.
func FastDiffStatus(ctx context.Context, clientsets *k8sutil.Clientsets, operatorNamespace, clusterNamespace, pool, radosNamespace string) error {
	refs, err := listImageRefs(ctx, clientsets, operatorNamespace, clusterNamespace, pool, radosNamespace)
	if err != nil {
		return err
	}
	return fastDiffStatus(ctx, clientsets, operatorNamespace, clusterNamespace, refs)
}

// pvcFromMeta returns "<namespace>/<name>" of the PVC from the ceph-csi image
// metadata, or "---" when it is not available.
func pvcFromMeta(ctx context.Context, clientsets *k8sutil.Clientsets, operatorNamespace, clusterNamespace string, spec string) string {
	meta := map[string]string{}
	if err := rbdJSON(ctx, clientsets, operatorNamespace, clusterNamespace, &meta, "image-meta", "list", spec); err != nil {
		return noValue
	}
	if meta[metaPVCNamespace] == "" || meta[metaPVCName] == "" {
		return noValue
	}
	return meta[metaPVCNamespace] + "/" + meta[metaPVCName]
}

// isMapped reports whether any client watches the image.
func isMapped(ctx context.Context, clientsets *k8sutil.Clientsets, operatorNamespace, clusterNamespace string, spec string) (bool, error) {
	n, err := watcherCount(ctx, clientsets, operatorNamespace, clusterNamespace, spec)
	return n > 0, err
}

// invalidFlags returns the names of the invalid maps flagged on the image.
func (info rbdInfo) invalidFlags() []string {
	var invalid []string
	for _, f := range info.Flags {
		switch f {
		case flagObjectMapInvalid:
			invalid = append(invalid, "object-map")
		case flagFastDiffInvalid:
			invalid = append(invalid, "fast-diff")
		}
	}
	return invalid
}

func fastDiffStatus(ctx context.Context, clientsets *k8sutil.Clientsets, operatorNamespace, clusterNamespace string, refs []imageRef) error {
	writer := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	var missing, invalid, inUse, secondary, errored int
	rows := 0
	fmt.Fprintln(writer, "POOL\tNAMESPACE\tIMAGE\tPVC\tSTATUS")
	for _, ref := range refs {
		spec := ref.spec()
		info, err := getInfo(ctx, clientsets, operatorNamespace, clusterNamespace, spec)
		if err != nil {
			errored++
			rows++
			fmt.Fprintf(writer, "%s\t%s\t%s\t%s\tERROR: %v\n", ref.Pool, nsColumn(ref), ref.Name, noValue, err)
			continue
		}

		var status string
		if m := info.missingFeatures(FastDiffFeatures); len(m) > 0 {
			missing++
			status = "MISSING: " + strings.Join(m, ",")
		} else if bad := info.invalidFlags(); len(bad) > 0 {
			invalid++
			status = "INVALID: " + strings.Join(bad, ",")
		} else {
			continue
		}

		if info.isSecondary() {
			secondary++
			status += " (secondary)"
		}
		mapped, err := isMapped(ctx, clientsets, operatorNamespace, clusterNamespace, spec)
		if err != nil {
			errored++
			status += fmt.Sprintf(" (ERROR: %v)", err)
		} else if mapped {
			inUse++
			status += " (in use)"
		}
		rows++
		fmt.Fprintf(writer, "%s\t%s\t%s\t%s\t%s\n", ref.Pool, nsColumn(ref), ref.Name, pvcFromMeta(ctx, clientsets, operatorNamespace, clusterNamespace, spec), status)
	}
	if rows > 0 {
		if err := writer.Flush(); err != nil {
			return err
		}
		fmt.Println()
	}

	// rows counts every image that is not OK exactly once, including images
	// that are both unhealthy and failed a later lookup.
	if rows == 0 {
		fmt.Printf("All %d images have fast-diff enabled.\n", len(refs))
		return nil
	}
	fmt.Printf("Summary: %d images, %d OK, %d missing features, %d invalid map (%d in use, %d secondary)",
		len(refs), len(refs)-rows, missing, invalid, inUse, secondary)
	if errored > 0 {
		fmt.Printf(", %d errors", errored)
	}
	fmt.Println()

	// Missing features and invalid maps are informational, but images that
	// could not be inspected must not look healthy to scripts and CI.
	if errored > 0 {
		return fmt.Errorf("failed to inspect %d image(s)", errored)
	}
	return nil
}

func nsColumn(ref imageRef) string {
	if ref.RadosNamespace == "" {
		return noValue
	}
	return ref.RadosNamespace
}
