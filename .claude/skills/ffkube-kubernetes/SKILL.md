---
name: ffkube-kubernetes
description: Rules for the Kubernetes side of the ffkube project - reconcilers in internal/controller, the MediaLibrary, TranscodeProfile and Transcode types and CRDs in api/v1alpha1 and config/crd, the conversion Job and pod, RBAC, Deployment, samples, metrics, alerts, events, the Helm chart in charts/ffkube, and deployment with Flux. Use it before adding or renaming a spec or status field, changing validation, conditions, phases, finalizers, owner references, Job settings, permissions or manifests, or when a library, Transcode or Job of this operator is stuck and the fix is in the operator, even if the request only says "add a setting per library" or "show X in kubectl". Not for unrelated clusters, other charts or other operators.
---

# Controllers, CRDs and manifests in ffkube

controller-runtime v0.25.3, Kubernetes libraries v0.37 (0.38 needs a newer controller-runtime), controller-gen v0.23.
Load `ffkube-go` as well when writing Go, and `ffkube-testing`
for the test that belongs to the change.

## Who does what

| Reconciler | Decides from | Creates or deletes | Writes status of |
|---|---|---|---|
| `LibraryReconciler` | folder content, profile | `Transcode` | `MediaLibrary` |
| `QueueReconciler` | everything, always the same single request | Job | nothing; notes refused Jobs in memory |
| `TranscodeReconciler` | one Transcode, its Job and pod | deletes Job, expired `Transcode` | `Transcode` |
| `FFmpegJobReconciler` | one FFmpegJob, its file, Job and pod | deletes Job, never the `FFmpegJob` | `FFmpegJob` |

An `FFmpegJob` with `args` has two containers, see `commandJob`: `ffmpeg` (init, share read-only, no network) and `convert`
(publishes). Never give the first one write access to the share, and never start ffmpeg before `convert.BlockNetwork`.
Kubernetes calls the pod pending while the first one runs, see `ffmpegRuns`.

Keep one writer per status. Two writers overwrite each other, and because
patches here are merge patches, nothing reports it. If the queue knows
something the user should see, put the check in a plain function and call it
from both, as `heldBack` does: the queue skips the file, the
`TranscodeReconciler` writes the explanation. Other such functions: `mayStart` for the
schedule, `noNodeFor`, `resultOf`.

If the queue learns something that no function can compute, it notes it in a small
store in memory with a mutex, and the `TranscodeReconciler` reads it: `refusals` in
`refused.go`. That is only allowed for things that may be lost in a restart.

## Reconciling

- **Decide from what exists now, not from what happened.** A reconcile can run
  twice, late, or after a crash at any line
  ([FAQ](https://github.com/kubernetes-sigs/controller-runtime/blob/main/FAQ.md)).
  Creating is safe to repeat because names follow from the content
  (`foundFile.name`, Job name = Transcode name) and `AlreadyExists` is accepted.
  Never use `GenerateName` or a counter in memory for something that must exist
  once.
- **Problems of the user go to status, problems of the cluster are returned.**

  ```go
  return "ProfileNotFound", fmt.Sprintf("profile %s does not exist", name), nil // user sees it
  return "", "", err // API error: retried with growing pauses, seen only in the log
  ```

  A returned error for a typo is invisible to the user and repeats forever.
  A new reason to skip a file must appear in some status.
- **One file must not stop the queue.** If the API server refuses a Job (quota, policy,
  webhook), only this file pauses for 5 minutes and the library's next one is tried. If the
  API server is busy or away, the round ends with an error and is repeated. `isRefusal`
  decides which it is; 500 counts as a refusal, because an unreachable webhook answers that.
- Never touch the share directly in a reconcile: a dead NAS would block the only worker
  for ever. Go through `shareScan`, one per claim.
- **Live or cached reads.** `r.Get`/`r.List` read a cache that can be seconds
  old. Use `Live` if a stale answer could start something twice: counting Jobs
  and pods, and the one Transcode about to be started. Use the cache for
  everything else. There can be 10,000 Transcodes, so never list them with
  `Live`, and never ask the API server about each of them regularly; see `idle`
  in `transcode_controller.go`.
- The first cached read of a new kind starts a watch, which needs `get, list,
  watch`. Without `watch` permission the reconcile does not fail, it *hangs*
  waiting for the cache. Pods have only `get, list`, so read them with `Live`.
- Change status with `r.Status().Patch(ctx, obj, client.MergeFrom(before))`,
  where `before` is a `DeepCopy` made before the first change. `Update` is not
  permitted by `rbac.yaml`, on purpose.
- A decision to delete something based on an earlier read needs
  `client.Preconditions{UID, ResourceVersion}`, as in `LibraryReconciler.queue`.
- Come back later with `RequeueAfter`; `Result.Requeue` is deprecated. No
  `time.Sleep`. Each controller has one worker: a slow step blocks all others.
  `LibraryReconciler.files` even relies on this, so do not raise
  `MaxConcurrentReconciles` there.
- Compare status before patching something that is watched, or every patch
  causes the next reconcile.

## Deleting

Owner references clean up by themselves: library → Transcode → Job → pod. Add
them with `controllerutil.SetControllerReference`.

A finalizer blocks deletion while the operator is not running, so it needs a
reason that owner references cannot cover. The one here, `JobFinalizer`, has
such a reason: a Transcode must not be replaced while its pod still writes. For
any other: make the cleanup repeatable, accept that the thing is already gone,
remove the finalizer with a patch, and test deletion. Also keep the uninstall
note in `README.md` true: libraries must go before the operator, or Transcodes
and the namespace stay in `Terminating`.

## Two ways to install

`config/default` (used by the cluster tests) and `charts/ffkube` must install the
same. Change both together; `TestChartInstallsTheSame` compares them. A new flag of the
operator that users need gets a value in `values.yaml`, `values.schema.json` and
`TestChartValues`. `make generate` copies the CRDs into the chart.

## Types and CRDs

After every change in `api/`: `make generate`, then read the diff of
`config/crd`. CI fails if it was forgotten.

- **Numbers are `int32` or `int64`**, not `int`
  ([API conventions](https://github.com/kubernetes/community/blob/master/contributors/devel/sig-architecture/api-conventions.md#primitive-types)).
- Choices are CamelCase string types with an `Enum` marker, not booleans, if a
  third value is thinkable. `suspend` is a convention and fine.
- Use a pointer only if "not set" differs from the zero value, as with
  `maxDurationDrift`.
- **A new field is optional or has a default.** A new required field makes
  stored objects and the user's Git repository invalid at once. `v1alpha1` allows
  breaking changes, but then say so and give the new YAML.
- Tightening a rule affects existing objects. Unchanged old values are
  tolerated on update, but not for `required`, list types and CEL rules that
  use `oldSelf`
  ([ratcheting](https://kubernetes.io/docs/tasks/extend-kubernetes/custom-resources/custom-resource-definitions/#validation-ratcheting)).

**Where to validate**

| The rule needs | Put it in |
|---|---|
| one field | a `+kubebuilder:validation` marker |
| several fields of one object | a CEL rule (`XValidation`) |
| other objects, or the disk | the reconciler; report it in the `Ready` condition |

Then `kubectl apply` and Flux reject a mistake at once, instead of a status
somewhere. `TranscodeProfile` has no status at all, so its rules belong in the
CRD as far as possible. This form works and needs no size limits:

```go
// +kubebuilder:validation:XValidation:rule="self.crf[size(self.crf)-1].minWidth == 0",message="the last crf rule must have minWidth 0"
type X265Spec struct {
```

A CEL rule that loops (`all`, `exists`) also needs `MaxItems` and `MaxLength`,
or the API server may reject the CRD because the rule could cost too much.

Profile rules must exist **twice**: in the markers and in `profile.validate`,
because `ffkube-converter` also reads profiles without an API server. Change both.

**Status**

- `MediaLibrary` has the condition `Ready` with `ObservedGeneration`. A new kind
  of problem is a new CamelCase *reason*, not a new condition.
- `Transcode` has `phase`. Do not add phases for details; use `message`.
- What someone wants to see every day becomes a `printcolumn`; `priority=1`
  shows it only with `-o wide`.

## Job and pod

- Flags, exit codes and the progress port are an agreement between `newJob` and
  `cmd/ffkube-converter` that the compiler cannot check. Change both sides
  together and run the contract test (see `ffkube-testing`). If they
  differ, every conversion fails at once with exit code 64, without retry.
- Exit codes 10 and 64 mean "do not retry", in `PodFailurePolicy`. Kubernetes wants them
  in ascending order and otherwise refuses every Job. The policy
  requires `restartPolicy: Never` and `podReplacementPolicy: Failed`
  ([docs](https://kubernetes.io/docs/concepts/workloads/controllers/job/#pod-failure-policy)).
- A Job's pod template cannot be changed. New settings apply to Jobs created
  later; do not try to update running ones.
- User text in `args` or `env` goes through `escape`, because Kubernetes
  replaces `$(NAME)`.
- Both pods meet the *restricted* pod security level, which the namespace
  enforces: non-root, no privilege escalation, all capabilities dropped,
  `RuntimeDefault` seccomp. Also keep `readOnlyRootFilesystem`, no service
  account token in the conversion pod, and the media share read-only for the
  operator.

## Slots

`places.go` decides how many conversions a node takes. The queue (`places`, `placeFor`) and the scheduler (`assign`)
must count the same way; change both together and run `TestPlaces` and `TestSeveralPerNode`. Every conversion
goes through `QueueReconciler.create`, which calls `assign`. A Job from another path would have no limit. The only
other Jobs are those of `folder.go`: the `LibraryReconciler` creates them, and they need no slot, because they only rename files.

## Claims and schedule

- A library uses the operator's own claim or, with `spec.claim`, one of `--more-claims`
  (`media.moreClaims` in the chart). Ask `Options.share` for claim and folder; never build
  the path yourself. Folders are compared per claim, in `checkOverlap` and `resultOf`.
- `spec.schedule` only decides whether a conversion may *start*. Scans and reports always run,
  and running conversions continue. `maxConversions` works the same way, see `atLimit`. Time zones are IANA names in exact spelling.

## Permissions

`config/default/rbac.yaml` is written by hand; there are no RBAC markers.

- A new API call needs its verb there. The cluster tests run with exactly these
  permissions, so a missing one shows up as a timeout or `forbidden`.
- Nothing notices an *unused* permission. Remove the verb when removing the
  call.
- Namespace `Role` for everything except nodes. No wildcards, no `secrets`:
  creating pods in a namespace already gives access to its secrets
  ([RBAC good practices](https://kubernetes.io/docs/concepts/security/rbac-good-practices/)),
  so that namespace should hold only this operator.

## Flux

Read `references/flux.md` before changing conditions, the uninstall order or
the folder structure in `config/`, or when the user asks how to deploy this.

## Metrics, events, logs

- Names start with `ffkube_`, use base units (`_bytes`, `_seconds`), and counters
  end in `_total` ([naming](https://prometheus.io/docs/practices/naming/)).
- Labels only from small fixed sets: library, phase, action, worker (not `node`, which
  scraping often sets itself). Never a file or Transcode name; each value creates a new time series for good.
- `config/alerts` and `config/dashboard` use these names. `TestAlertsUseExistingMetrics` and
  the test of the dashboard fail after a rename.
- Events only for outcomes someone would act on. Progress belongs in status.
- controller-runtime already counts failed reconciles
  (`controller_runtime_reconcile_errors_total`); do not build that again.

## Do not add without asking

Webhooks, conversion between versions, a CRD for the operator's own settings,
OLM bundle, cluster-wide watching, several replicas. They are
standard advice for operators that others install, and cost more than they give
for one cluster.
