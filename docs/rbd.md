# RBD

This used to run any rbd cli command with with arbitrary args.

## Example

```bash
kubectl rook-ceph rbd ls replicapool

# csi-vol-427774b4-340b-11ed-8d66-0242ac110004
```

## fast-diff

ceph-csi needs the `exclusive-lock`, `object-map` and `fast-diff` image features for
block-usage metrics and changed-block tracking. Images created by older versions or
StorageClasses may lack them.

### Status

List the images that miss one of the features or have an invalid object map. Healthy
images are only counted. Use `--pool` and `--rados-namespace` to limit the scan.

```bash
kubectl rook-ceph rbd fast-diff status

# POOL         NAMESPACE  IMAGE          PVC              STATUS
# replicapool  ---        csi-vol-4277…  default/db-data  MISSING: exclusive-lock,object-map,fast-diff
# replicapool  ns-a       csi-vol-91ac…  app/logs         MISSING: fast-diff (in use)
# replicapool  ---        csi-vol-0b3e…  default/cache    INVALID: object-map
#
# Summary: 120 images, 117 OK, 2 missing features, 1 invalid map (1 in use, 0 secondary)
```

The PVC is read from the ceph-csi image metadata and shows `---` when it is not set.
`(in use)` means a client watches the image and `(secondary)` that it is a mirrored
secondary; `enable` skips both.

Missing features and invalid maps (on the image or its snapshots) are only reported. The command exits non-zero if an
image could not be inspected, so a failure is never mistaken for a healthy cluster.

### Enable

Enable the missing features and rebuild the invalid object maps (of the image and of
its user snapshots). Pass `--all` or images as `pool/[rados-namespace/]image` (a bare
image name works together with `--pool`).

```bash
kubectl rook-ceph rbd fast-diff enable --all --dry-run
kubectl rook-ceph rbd fast-diff enable replicapool/csi-vol-4277…
```

Mirrored secondary images are skipped. Images that are mapped by a client (have
watchers) are skipped as well, so scale down the workload using the PVC first. The
watchers are checked again before every change, and the result is verified at the end.
The command exits non-zero if any image failed and can safely be run again.
