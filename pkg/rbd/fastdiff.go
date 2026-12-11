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
	"sort"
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

// FastDiffEnableOptions controls FastDiffEnable.
type FastDiffEnableOptions struct {
	// Images are "pool/[rados-namespace/]image" entries, or just "image" when
	// Pool is set. Ignored when All is set.
	Images []string
	All    bool
	DryRun bool
	// Pool and RadosNamespace limit --all and complete bare image names.
	Pool           string
	RadosNamespace string
}

// FastDiffStatus prints the RBD images that miss a fast-diff feature or have an
// invalid object map, followed by a summary.
func FastDiffStatus(ctx context.Context, clientsets *k8sutil.Clientsets, operatorNamespace, clusterNamespace, pool, radosNamespace string) error {
	refs, err := listImageRefs(ctx, clientsets, operatorNamespace, clusterNamespace, pool, radosNamespace)
	if err != nil {
		return err
	}
	return fastDiffStatus(ctx, clientsets, operatorNamespace, clusterNamespace, refs)
}

// FastDiffEnable enables the missing features on the requested images and
// rebuilds invalid object maps. It returns an error when any image failed.
func FastDiffEnable(ctx context.Context, clientsets *k8sutil.Clientsets, operatorNamespace, clusterNamespace string, opts FastDiffEnableOptions) error {
	var refs []imageRef
	var err error
	switch {
	case opts.All && len(opts.Images) > 0:
		return fmt.Errorf("--all cannot be combined with image names")
	case opts.All:
		refs, err = listImageRefs(ctx, clientsets, operatorNamespace, clusterNamespace, opts.Pool, opts.RadosNamespace)
	case len(opts.Images) > 0:
		refs, err = parseImageArgs(opts.Images, opts.Pool, opts.RadosNamespace)
	default:
		return fmt.Errorf("specify --all or at least one image")
	}
	if err != nil {
		return err
	}
	return fastDiffEnable(ctx, clientsets, operatorNamespace, clusterNamespace, refs, opts.DryRun)
}

// parseImageArgs turns "pool/[rados-namespace/]image" or "image" (with a pool)
// arguments into image references.
func parseImageArgs(args []string, pool, radosNamespace string) ([]imageRef, error) {
	var refs []imageRef
	seen := map[string]bool{}
	for _, arg := range args {
		parts := strings.Split(arg, "/")
		var ref imageRef
		switch {
		case len(parts) == 1 && pool != "":
			ref = imageRef{Pool: pool, RadosNamespace: radosNamespace, Name: arg}
		case len(parts) == 1:
			return nil, fmt.Errorf("image %q needs --pool or the pool/image form", arg)
		case len(parts) == 2:
			ref = imageRef{Pool: parts[0], Name: parts[1]}
		case len(parts) == 3:
			ref = imageRef{Pool: parts[0], RadosNamespace: parts[1], Name: parts[2]}
		default:
			return nil, fmt.Errorf("invalid image %q, expected pool/[rados-namespace/]image", arg)
		}
		if ref.Pool == "" || ref.Name == "" || (len(parts) == 3 && ref.RadosNamespace == "") {
			return nil, fmt.Errorf("invalid image %q, expected pool/[rados-namespace/]image", arg)
		}
		if !seen[ref.spec()] {
			seen[ref.spec()] = true
			refs = append(refs, ref)
		}
	}
	return refs, nil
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
			// HEAD is clean; snapshots can still have stale maps that `enable`
			// would rebuild, so they must not count as healthy.
			_, invalidSnaps, err := snapshotStates(ctx, clientsets, operatorNamespace, clusterNamespace, spec)
			if err != nil {
				errored++
				rows++
				fmt.Fprintf(writer, "%s\t%s\t%s\t%s\tERROR: %v\n", ref.Pool, nsColumn(ref), ref.Name, noValue, err)
				continue
			}
			if len(invalidSnaps) == 0 {
				continue
			}
			invalid++
			status = "INVALID: snapshot " + strings.Join(invalidSnaps, ",")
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

type enableState string

const (
	stateOK      enableState = "OK"
	stateEnabled enableState = "ENABLED"
	stateWould   enableState = "WOULD ENABLE"
	stateSkip    enableState = "SKIP"
	stateFailed  enableState = "FAILED"
)

type enableResult struct {
	state  enableState
	detail string
}

func fastDiffEnable(ctx context.Context, clientsets *k8sutil.Clientsets, operatorNamespace, clusterNamespace string, refs []imageRef, dryRun bool) error {
	counts := map[enableState]int{}
	for _, ref := range refs {
		res, err := enableImage(ctx, clientsets, operatorNamespace, clusterNamespace, ref, dryRun)
		if err != nil {
			res = enableResult{state: stateFailed, detail: err.Error()}
		}
		counts[res.state]++
		line := fmt.Sprintf("%s: %s", ref.spec(), res.state)
		if res.detail != "" {
			line += " " + res.detail
		}
		fmt.Println(line)
	}

	done := stateEnabled
	if dryRun {
		done = stateWould
	}
	fmt.Printf("Summary: %d images, %d %s, %d ok, %d skipped, %d failed\n",
		len(refs), counts[done], strings.ToLower(string(done)), counts[stateOK], counts[stateSkip], counts[stateFailed])
	if counts[stateFailed] > 0 {
		return fmt.Errorf("%d image(s) failed", counts[stateFailed])
	}
	return nil
}

// skipInUse builds the skip result for an image with watchers.
func skipInUse(ctx context.Context, clientsets *k8sutil.Clientsets, operatorNamespace, clusterNamespace string, spec string) enableResult {
	if pvc := pvcFromMeta(ctx, clientsets, operatorNamespace, clusterNamespace, spec); pvc != noValue {
		return enableResult{state: stateSkip, detail: fmt.Sprintf("in use (PVC %s)", pvc)}
	}
	return enableResult{state: stateSkip, detail: "in use"}
}

func enableImage(ctx context.Context, clientsets *k8sutil.Clientsets, operatorNamespace, clusterNamespace string, ref imageRef, dryRun bool) (enableResult, error) {
	spec := ref.spec()
	info, err := getInfo(ctx, clientsets, operatorNamespace, clusterNamespace, spec)
	if err != nil {
		return enableResult{}, err
	}
	if info.isSecondary() {
		return enableResult{state: stateSkip, detail: "secondary"}, nil
	}
	if mapped, err := isMapped(ctx, clientsets, operatorNamespace, clusterNamespace, spec); err != nil {
		return enableResult{}, err
	} else if mapped {
		return skipInUse(ctx, clientsets, operatorNamespace, clusterNamespace, spec), nil
	}

	missing := info.missingFeatures(FastDiffFeatures)
	snaps, invalidSnaps, err := snapshotStates(ctx, clientsets, operatorNamespace, clusterNamespace, spec)
	if err != nil {
		return enableResult{}, err
	}
	rebuildHead := info.hasInvalidFlags()
	if len(missing) == 0 && !rebuildHead && len(invalidSnaps) == 0 {
		return enableResult{state: stateOK}, nil
	}

	if dryRun {
		if len(missing) > 0 {
			// Freshly enabled maps are flagged invalid and need a rebuild.
			rebuildHead, invalidSnaps = true, snaps
		}
		var plan []string
		if len(missing) > 0 {
			plan = append(plan, "enable "+strings.Join(missing, ","))
		}
		plan = append(plan, "rebuild object-map ("+describeRebuild(rebuildHead, len(invalidSnaps))+")")
		return enableResult{state: stateWould, detail: strings.Join(plan, "; ")}, nil
	}

	// guard repeats the in-use check right before every change.
	guard := func() (*enableResult, error) {
		mapped, err := isMapped(ctx, clientsets, operatorNamespace, clusterNamespace, spec)
		if err != nil {
			return nil, err
		}
		if mapped {
			res := skipInUse(ctx, clientsets, operatorNamespace, clusterNamespace, spec)
			return &res, nil
		}
		return nil, nil
	}

	if len(missing) > 0 {
		if res, err := guard(); res != nil || err != nil {
			return derefResult(res), err
		}
		args := append([]string{"feature", "enable", spec}, missing...)
		if _, err := runRBD(ctx, clientsets, operatorNamespace, clusterNamespace, args...); err != nil {
			return enableResult{}, fmt.Errorf("enable %s: %w", strings.Join(missing, ","), err)
		}
		fmt.Printf("%s: enabled %s\n", spec, strings.Join(missing, ","))

		// Enabling object-map flags the maps of HEAD and the snapshots invalid.
		if info, err = getInfo(ctx, clientsets, operatorNamespace, clusterNamespace, spec); err != nil {
			return enableResult{}, err
		}
		rebuildHead = info.hasInvalidFlags()
		if _, invalidSnaps, err = snapshotStates(ctx, clientsets, operatorNamespace, clusterNamespace, spec); err != nil {
			return enableResult{}, err
		}
	}

	if rebuildHead {
		if res, err := guard(); res != nil || err != nil {
			return derefResult(res), err
		}
		if _, err := runRBD(ctx, clientsets, operatorNamespace, clusterNamespace, "object-map", "rebuild", spec); err != nil {
			return enableResult{}, fmt.Errorf("rebuild object-map: %w", err)
		}
	}
	for _, snap := range invalidSnaps {
		if res, err := guard(); res != nil || err != nil {
			return derefResult(res), err
		}
		if _, err := runRBD(ctx, clientsets, operatorNamespace, clusterNamespace, "object-map", "rebuild", spec+"@"+snap); err != nil {
			return enableResult{}, fmt.Errorf("rebuild object-map of snapshot %s: %w", snap, err)
		}
	}
	if rebuildHead || len(invalidSnaps) > 0 {
		fmt.Printf("%s: rebuilt object-map (%s)\n", spec, describeRebuild(rebuildHead, len(invalidSnaps)))
	}

	if err := verify(ctx, clientsets, operatorNamespace, clusterNamespace, spec); err != nil {
		return enableResult{}, err
	}
	return enableResult{state: stateEnabled}, nil
}

func derefResult(res *enableResult) enableResult {
	if res == nil {
		return enableResult{}
	}
	return *res
}

// describeRebuild renders what a rebuild covers, e.g. "HEAD + 2 snapshots".
func describeRebuild(head bool, snaps int) string {
	switch {
	case head && snaps == 0:
		return "HEAD"
	case head:
		return fmt.Sprintf("HEAD + %d snapshots", snaps)
	default:
		return fmt.Sprintf("%d snapshots", snaps)
	}
}

// snapshotStates returns the user snapshots of the image and those among them
// whose object-map or fast-diff is flagged invalid.
func snapshotStates(ctx context.Context, clientsets *k8sutil.Clientsets, operatorNamespace, clusterNamespace string, spec string) (all, invalid []string, err error) {
	all, err = userSnapshots(ctx, clientsets, operatorNamespace, clusterNamespace, spec)
	if err != nil {
		return nil, nil, err
	}
	for _, snap := range all {
		info, err := getInfo(ctx, clientsets, operatorNamespace, clusterNamespace, spec+"@"+snap)
		if err != nil {
			return nil, nil, err
		}
		if info.hasInvalidFlags() {
			invalid = append(invalid, snap)
		}
	}
	return all, invalid, nil
}

// verify checks that all features are present and no map is flagged invalid.
func verify(ctx context.Context, clientsets *k8sutil.Clientsets, operatorNamespace, clusterNamespace string, spec string) error {
	info, err := getInfo(ctx, clientsets, operatorNamespace, clusterNamespace, spec)
	if err != nil {
		return fmt.Errorf("verify: %w", err)
	}
	if missing := info.missingFeatures(FastDiffFeatures); len(missing) > 0 {
		return fmt.Errorf("verify: features still missing: %s", strings.Join(missing, ","))
	}
	if info.hasInvalidFlags() {
		return fmt.Errorf("verify: image still has invalid flags: %s", strings.Join(info.Flags, ","))
	}
	_, invalid, err := snapshotStates(ctx, clientsets, operatorNamespace, clusterNamespace, spec)
	if err != nil {
		return fmt.Errorf("verify: %w", err)
	}
	if len(invalid) > 0 {
		sort.Strings(invalid)
		return fmt.Errorf("verify: snapshots still have invalid flags: %s", strings.Join(invalid, ","))
	}
	return nil
}
