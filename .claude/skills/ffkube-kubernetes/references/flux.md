# Running this operator with Flux

Flux decides with [kstatus](https://github.com/kubernetes-sigs/cli-utils/blob/master/pkg/kstatus/README.md)
whether an object is healthy. For custom resources it reads the condition
`Ready` and, if present, `status.observedGeneration` at the top level.

## Health

- `Ready=False` counts as *in progress*, not as failed. A Kustomization with
  `wait: true` that contains a `MediaLibrary` therefore waits until its timeout
  while the library has a wrong path or profile. A suspended one is ready, with
  the reason `Suspended`, because the user asked for that.
- A `Kustomization` with libraries should therefore not use `wait: true`, or
  only for the operator's Deployment through `healthChecks`
  ([docs](https://fluxcd.io/flux/components/kustomize/kustomizations/#health-checks)).
- `MediaLibrary` has `observedGeneration` inside the condition, but not at the
  top level. Right after a change, kstatus can therefore still see the old
  `Ready=True`. Adding `status.observedGeneration` would solve that.
- `Transcode` and `TranscodeProfile` have no `Ready` condition. They count as
  healthy as soon as they exist.

## Order

The usual way is the chart, with an `OCIRepository` and a `HelmRelease`, as in
`docs/install.md`. `config/default` in a Kustomization works too.

CRDs must exist before libraries and profiles. Put the operator
and the media configuration (libraries, profiles) into two
Kustomizations, the second with `dependsOn` the first.

This order also matters for removal. The operator has to be running to release
the finalizer on Transcodes. Remove the libraries first and wait until
`kubectl get transcodes -n ffkube` is empty, then remove the operator.
To repair a stuck one after the operator is gone, make sure that no conversion
pod is left, then:

    kubectl patch transcode NAME -n ffkube --type=merge -p '{"metadata":{"finalizers":null}}'

## Pruning

With `prune: true`, removing a file from Git deletes the object. Deleting a CRD
deletes every library, profile and Transcode in it, and thereby stops running
conversions. Protect the CRDs and the media `PersistentVolume` with the
annotation `kustomize.toolkit.fluxcd.io/prune: disabled`
([docs](https://fluxcd.io/flux/components/kustomize/kustomizations/#prune)).

## Images

Flux may change only the image of the Deployment. The operator reads its own
pod and derives the converter from it (`.../operator:7` gives
`.../converter:7`, with the same pull secrets), so there is nothing
else to update.

Transcodes are created by the operator. Do not put them in Git.
