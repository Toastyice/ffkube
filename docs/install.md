# Installation

What you need:

- Kubernetes 1.34 or newer with amd64 or arm64 nodes, also mixed. Versions up to 0.1.0-rc.3 have
  images for **amd64** only; if your cluster has both, name the amd64 nodes, see
  [below](#nodes-cpu-and-memory).
- A network share that all converting nodes can write to, such as NFS, as a
  `ReadWriteMany` PersistentVolumeClaim in the namespace of ffkube.
  [media-volume.yaml](../config/samples/media-volume.yaml) is an example.
- All folders of a library on one share: input, output, staging and trash. Different libraries
  can use [different shares](usage.md#folders).
- Free local disk on the nodes: more than the size of the largest file. ProRes and FFV1
  need [much more](profiles.md#local-disk).
- If you use network policies: the operator must reach port 8080 of the conversion pods, or no progress is shown.
  Everything in the cluster can read it there. It has only the stage, percent and speed, no file names.
  With `conversion.allowArgs`, the chart adds one that blocks all outgoing connections of pods with
  [your own arguments](usage.md#your-own-ffmpeg-arguments).

To try ffkube on your own computer first, without a share, see
[config/local](../config/local/README.md).

## Helm

The chart is an OCI image, so there is no repository to add. It works with Helm 3 and 4:

```sh
helm install ffkube oci://ghcr.io/toastyice/ffkube/charts/ffkube --version 0.2.0 \
  --namespace ffkube --create-namespace --set media.claim=media
```

[values.yaml](../charts/ffkube/values.yaml) describes all settings, or:

```sh
helm show values oci://ghcr.io/toastyice/ffkube/charts/ffkube --version 0.2.0
```

The version of the chart is also the version of both images: chart `0.2.0`
installs `v0.2.0`. The [changelog](../CHANGELOG.md) says what changed, and before 1.0 also what to
adjust.

The chart updates the CRDs with every upgrade, and leaves them in the cluster when it
is uninstalled, because deleting them would delete all libraries and profiles.

### With Flux

```yaml
apiVersion: source.toolkit.fluxcd.io/v1
kind: OCIRepository
metadata:
  name: ffkube
  namespace: ffkube
spec:
  interval: 12h
  url: oci://ghcr.io/toastyice/ffkube/charts/ffkube
  ref: { tag: 0.2.0 }
  layerSelector:
    mediaType: application/vnd.cncf.helm.chart.content.v1.tar+gzip
    operation: copy
---
apiVersion: helm.toolkit.fluxcd.io/v2
kind: HelmRelease
metadata:
  name: ffkube
  namespace: ffkube
spec:
  interval: 1h
  chartRef: { kind: OCIRepository, name: ffkube }
  values:
    media: { claim: media }
```

## Kustomize

For your own images or changes, `config/default` installs the same as the chart:

1. Push both images to your registry with the same tag, and set the name and tag
   of `ffkube/operator` in Flux or Kustomize (`images:`). It finds the converter
   by itself: `.../operator:7` starts `.../converter:7`. For other names, set
   `--converter-image`.
2. If the registry is private, add `imagePullSecrets` to the pod in
   `config/default/deployment.yaml`. Conversions use the same ones.
3. Fill in `config/samples/media-volume.yaml` with your NFS share.
4. Set `--run-as-user` and `--run-as-group` in `config/default/deployment.yaml`
   to an account that may write to the share. If the NAS maps all users to
   one account, any value works.
5. Apply `config/default` and the volume, then `config/samples`, which adds the
   profiles and libraries.

## Nodes, CPU and memory

Every node that accepts normal pods converts, one file at a time. Control planes
are normally tainted and stay free. To use only some nodes, name them with
`conversion.nodes` in the chart, or `--nodes=worker-1,worker-3` in
`config/default/deployment.yaml`.

A conversion uses all idle CPU cores and gives way when other pods need them. To
reserve cores for it, set `--cpu`, or `conversion.cpu` in the chart.

These settings are for all conversions. A profile can have [its own](profiles.md#cpu-and-memory).

## Permissions

The operator mounts the share read-only and may create Jobs in its own namespace. The pods
that convert can write to the share, but have no access to Kubernetes, because they open
files from unknown sources. Both run without root and meet the *restricted* pod security level.

Set the account that writes to the share with `conversion.runAsUser` and
`conversion.runAsGroup`. If the NAS maps all users to one account, any value works.

## Uninstall

Delete the libraries while the operator still runs, because it cleans up their queue:

```sh
kubectl -n ffkube delete medialibraries --all
helm -n ffkube uninstall ffkube
```

Your files stay where they are, also those in the trash. The CRDs stay too; deleting them
deletes all profiles.
