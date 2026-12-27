package controller

import (
	"encoding/json"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"

	"github.com/Toastyice/ffkube/api/v1alpha1"
	"github.com/Toastyice/ffkube/internal/convert"
)

const gib = 1 << 30

// newJob builds the Job for one file of a library.
func newJob(o *Options, t *v1alpha1.Transcode, lib *v1alpha1.MediaLibrary, prof *v1alpha1.TranscodeProfile) (*batchv1.Job, error) {
	labels := encoderLabels()
	labels[labelLibrary] = lib.Name
	report := lib.Spec.Mode == v1alpha1.ModeReport
	if report {
		labels[labelMode] = string(v1alpha1.ModeReport)
	}
	claim, _, err := o.share(lib.Spec.Claim)
	if err != nil {
		return nil, err
	}
	media := func(p string) string { return path.Join(mediaMount, p) }
	args := []string{
		"--input=" + media(lib.Spec.InputPath),
		"--output=" + media(lib.Spec.OutputPath),
		"--staging=" + media(lib.Spec.StagingPath),
		"--trash=" + media(lib.Spec.Trash.Path),
		"--trash-retention=" + lib.Spec.Trash.Retention.Duration.String(),
	}
	if report {
		args = append(args, "--dry-run")
	}
	return o.conversionJob(conversion{
		name: t.Name, namespace: t.Namespace, labels: labels, claim: claim, profile: prof, args: args,
		source: media(path.Join(lib.Spec.InputPath, t.Spec.Source)), sourceBytes: t.Spec.SourceBytes, sourceModTime: t.Spec.SourceModTime.Time,
		mounts: []corev1.VolumeMount{{Name: "media", MountPath: mediaMount, ReadOnly: report}},
	})
}

// conversion is what differs between the Jobs of libraries and of FFmpegJobs.
type conversion struct {
	name, namespace string
	labels          map[string]string
	claim           string
	profile         *v1alpha1.TranscodeProfile
	args            []string // folders and what to do with the original
	source          string   // in the pod
	sourceBytes     int64
	sourceModTime   time.Time
	mounts          []corev1.VolumeMount // of the volume "media"
}

// conversionJob copies the profile into the Job, so later edits do not affect a
// conversion that has started.
func (o *Options) conversionJob(c conversion) (*batchv1.Job, error) {
	prof := c.profile
	profileJSON, err := json.Marshal(&v1alpha1.TranscodeProfile{
		TypeMeta:   metav1.TypeMeta{APIVersion: v1alpha1.GroupVersion.String(), Kind: v1alpha1.KindTranscodeProfile},
		ObjectMeta: metav1.ObjectMeta{Name: prof.Name},
		Spec:       prof.Spec,
	})
	if err != nil {
		return nil, err
	}
	_, volume := scratchFor(&prof.Spec.Resources, c.sourceBytes)
	args := slices.Concat(c.args, []string{
		"--profile=env:" + profileEnv,
		"--scratch=" + scratchMount,
		"--scratch-limit=" + strconv.FormatInt(convert.ScratchGuard(volume), 10),
		"--progress-addr=:" + strconv.Itoa(convert.ProgressPort),
		"--report-file=/dev/termination-log",
		"--expect-bytes=" + strconv.FormatInt(c.sourceBytes, 10),
		"--expect-mtime=" + strconv.FormatInt(c.sourceModTime.Unix(), 10),
		"--",
		c.source,
	})
	for i := range args {
		args[i] = escape(args[i])
	}

	pod := corev1.PodSpec{
		RestartPolicy:                corev1.RestartPolicyNever,
		PriorityClassName:            o.PriorityClass,
		ImagePullSecrets:             o.PullSecrets,
		AutomountServiceAccountToken: ptr.To(false), // it parses untrusted files
		EnableServiceLinks:           ptr.To(false),
		// The hard guarantee for one conversion per node.
		Affinity: &corev1.Affinity{NodeAffinity: o.nodeAffinity(), PodAntiAffinity: &corev1.PodAntiAffinity{
			RequiredDuringSchedulingIgnoredDuringExecution: []corev1.PodAffinityTerm{{
				LabelSelector: &metav1.LabelSelector{MatchLabels: encoderLabels()},
				TopologyKey:   corev1.LabelHostname,
			}},
		}},
		SecurityContext: &corev1.PodSecurityContext{
			RunAsNonRoot:   ptr.To(true),
			RunAsUser:      ptr.To(o.RunAsUser),
			RunAsGroup:     ptr.To(o.RunAsGroup),
			FSGroup:        nil, // would rewrite ownership on the share
			SeccompProfile: &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault},
		},
		Containers: []corev1.Container{{
			Name:    containerName,
			Image:   o.Image,
			Command: []string{"ffkube-converter"},
			Args:    args,
			Env: []corev1.EnvVar{
				{Name: profileEnv, Value: escape(string(profileJSON))},
				{Name: "TMPDIR", Value: scratchMount},
			},
			Ports:     []corev1.ContainerPort{{Name: "progress", ContainerPort: convert.ProgressPort}},
			Resources: o.defaultsFor(&prof.Spec.Video).resourcesFor(&prof.Spec.Resources, c.sourceBytes),
			SecurityContext: &corev1.SecurityContext{
				AllowPrivilegeEscalation: ptr.To(false),
				ReadOnlyRootFilesystem:   ptr.To(true),
				Capabilities:             &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}},
			},
			VolumeMounts: append(c.mounts, corev1.VolumeMount{Name: "scratch", MountPath: scratchMount}),
		}},
		Volumes: []corev1.Volume{
			{Name: "media", VolumeSource: corev1.VolumeSource{
				PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: c.claim}}},
			{Name: "scratch", VolumeSource: corev1.VolumeSource{
				EmptyDir: &corev1.EmptyDirVolumeSource{SizeLimit: resource.NewQuantity(volume, resource.BinarySI)}}},
		},
	}

	return &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: c.name, Namespace: c.namespace, Labels: c.labels},
		Spec: batchv1.JobSpec{
			BackoffLimit:          ptr.To(o.Retries),
			ActiveDeadlineSeconds: ptr.To(int64(o.JobDeadline.Seconds())),
			PodReplacementPolicy:  ptr.To(batchv1.Failed), // never two pods for one file
			PodFailurePolicy: &batchv1.PodFailurePolicy{Rules: []batchv1.PodFailurePolicyRule{
				{
					Action: batchv1.PodFailurePolicyActionFailJob,
					OnExitCodes: &batchv1.PodFailurePolicyOnExitCodesRequirement{
						ContainerName: ptr.To(containerName),
						Operator:      batchv1.PodFailurePolicyOnExitCodesOpIn,
						Values:        []int32{convert.ExitPermanent, convert.ExitUsage}, // Kubernetes wants them in order
					},
				},
				{ // a drained node says nothing about the file
					Action: batchv1.PodFailurePolicyActionIgnore,
					OnPodConditions: []batchv1.PodFailurePolicyOnPodConditionsPattern{{
						Type: corev1.DisruptionTarget, Status: corev1.ConditionTrue,
					}},
				},
			}},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: c.labels},
				Spec:       pod,
			},
		},
	}, nil
}

// escape stops Kubernetes from expanding $(NAME) inside file names.
func escape(s string) string { return strings.ReplaceAll(s, "$", "$$") }

// jobFinished returns the condition that ended the Job, or nil.
func jobFinished(j *batchv1.Job) *batchv1.JobCondition {
	for i, c := range j.Status.Conditions {
		if (c.Type == batchv1.JobComplete || c.Type == batchv1.JobFailed) && c.Status == corev1.ConditionTrue {
			return &j.Status.Conditions[i]
		}
	}
	return nil
}
