package controller

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/utils/ptr"

	"github.com/Toastyice/ffkube/api/v1alpha1"
	"github.com/Toastyice/ffkube/internal/convert"
)

// ffmpegJobPrefix keeps the Jobs of FFmpegJobs apart from those of Transcodes, which
// have the name of the Transcode.
const ffmpegJobPrefix = "ffmpegjob-"

// newFFmpegJob builds the Job for an FFmpegJob whose files were found. The profile is nil
// if it has args.
func newFFmpegJob(o *Options, j *v1alpha1.FFmpegJob, prof *v1alpha1.TranscodeProfile) (*batchv1.Job, error) {
	claim, _, err := o.share(j.Spec.Claim)
	if err != nil {
		return nil, err
	}
	c := conversion{
		name: ffmpegJobPrefix + j.Name, namespace: j.Namespace, labels: encoderLabels(), claim: claim, profile: prof,
		sourceBytes: j.Status.SourceBytes, sourceModTime: j.Status.SourceModTime.Time,
	}
	if prof == nil {
		return o.commandJob(c, j)
	}
	// The input has a mount of its own, which cannot be written to.
	c.source = path.Join(inputMount, mainInput(&j.Spec))
	c.args = []string{
		"--keep-original",
		"--id=" + string(j.UID),
		"--input=" + path.Dir(c.source),
		"--output=" + path.Join(mediaMount, j.Spec.OutputPath),
		"--staging=" + path.Join(mediaMount, j.Spec.StagingPath),
	}
	c.mounts = []corev1.VolumeMount{writable, readOnly}
	return o.conversionJob(c)
}

var (
	writable = corev1.VolumeMount{Name: "media", MountPath: mediaMount}
	readOnly = corev1.VolumeMount{Name: "media", MountPath: inputMount, ReadOnly: true}
)

// commandJob has two containers, see convert.Command. The one with ffmpeg can only read
// the share, and gives up the network before it starts ffmpeg.
func (o *Options) commandJob(c conversion, j *v1alpha1.FFmpegJob) (*batchv1.Job, error) {
	if !o.AllowArgs {
		return nil, errNoArgs
	}
	ffmpegArgs, err := fillIn(j.Spec.Args, j.Spec.Inputs)
	if err != nil {
		return nil, err
	}
	resources := o.needs(j, nil, c.sourceBytes)
	_, volume := scratchFor(new(ptr.Deref(j.Spec.Resources, v1alpha1.ResourcesSpec{})), c.sourceBytes)
	step := func(name, root string, more ...string) []string {
		args := append([]string{
			name,
			"--id=" + string(j.UID),
			"--output=" + path.Join(root, j.Spec.OutputPath),
			"--staging=" + path.Join(root, j.Spec.StagingPath),
			"--scratch=" + scratchMount,
			"--progress-addr=:" + strconv.Itoa(convert.ProgressPort),
			"--report-file=/dev/termination-log",
		}, more...)
		for i := range args {
			args[i] = escape(args[i])
		}
		return args
	}
	run := []string{"--scratch-limit=" + strconv.FormatInt(convert.ScratchGuard(volume), 10)}
	for _, name := range slices.Sorted(maps.Keys(j.Spec.Inputs)) {
		file := string(j.Spec.Inputs[name])
		run = append(run, "--input="+linkName(name, file)+"="+path.Join(inputMount, file))
	}
	run = append(append(run, "--"), ffmpegArgs...)
	c.labels[labelArgs] = "true"
	return o.job(c, volume,
		[]corev1.Container{container(ffmpegName, o.Image, step("run", inputMount, run...), resources, []corev1.VolumeMount{readOnly})},
		container(containerName, o.Image, step("publish", mediaMount), resources, []corev1.VolumeMount{writable})), nil
}

var errNoArgs = errors.New("the operator does not allow args; set conversion.allowArgs in the chart, or see --allow-args")

// needs returns the resources for an FFmpegJob. The profile is nil if it has args.
func (o *Options) needs(j *v1alpha1.FFmpegJob, prof *v1alpha1.TranscodeProfile, bytes int64) corev1.ResourceRequirements {
	if prof == nil {
		return o.resourcesFor(new(ptr.Deref(j.Spec.Resources, v1alpha1.ResourcesSpec{})), bytes)
	}
	return o.defaultsFor(&prof.Spec.Video).resourcesFor(&prof.Spec.Resources, bytes)
}

// mainInput is the file that stands for the whole FFmpegJob in lists and messages.
func mainInput(s *v1alpha1.FFmpegJobSpec) string {
	if file, ok := s.Inputs["file"]; ok || len(s.Inputs) == 0 {
		return string(file)
	}
	return string(s.Inputs[slices.Min(slices.Collect(maps.Keys(s.Inputs)))])
}

// linkName keeps the extension, because ffmpeg sometimes goes by it. The rest of the name
// could contain characters that mean something in a filter.
func linkName(name, file string) string {
	if ext := path.Ext(file); plainExt.MatchString(ext) {
		return name + ext
	}
	return name
}

var (
	plainExt    = regexp.MustCompile(`^\.[A-Za-z0-9]+$`)
	placeholder = regexp.MustCompile(`\$\(inputs\.([^)]*)\)`)
)

// fillIn replaces $(inputs.NAME) by the path of the input in the pod.
func fillIn(args []string, inputs map[string]v1alpha1.SharePath) ([]string, error) {
	var unknown []string
	used := map[string]bool{}
	out := make([]string, len(args))
	for i, a := range args {
		out[i] = placeholder.ReplaceAllStringFunc(a, func(p string) string {
			name := placeholder.FindStringSubmatch(p)[1]
			file, ok := inputs[name]
			if !ok {
				unknown = append(unknown, p)
			}
			used[name] = true
			return path.Join(convert.InputDir(scratchMount), linkName(name, string(file)))
		})
	}
	if len(unknown) > 0 {
		return nil, fmt.Errorf("args has %s, but inputs has no such name", unknown[0])
	}
	for _, name := range slices.Sorted(maps.Keys(inputs)) {
		if !used[name] {
			return nil, fmt.Errorf("args does not use the input %s; write $(inputs.%s) in place of its path", name, name)
		}
	}
	return out, nil
}

// checkFFmpegJob finds paths that can never work or would harm a library.
func checkFFmpegJob(j *v1alpha1.FFmpegJob, libs []v1alpha1.MediaLibrary) error {
	s := &j.Spec
	paths := []folder{{"outputPath", s.OutputPath}, {"stagingPath", s.StagingPath}}
	for _, name := range slices.Sorted(maps.Keys(s.Inputs)) {
		paths = append(paths, folder{"inputs." + name, string(s.Inputs[name])})
	}
	for _, p := range paths {
		if !filepath.IsLocal(p.path) || path.Clean(p.path) == "." {
			return fmt.Errorf("%s must be below the media share", p.field)
		}
	}
	if overlap(s.OutputPath, s.StagingPath) {
		return errors.New("outputPath and stagingPath overlap")
	}
	for i := range libs {
		lib := &libs[i]
		if lib.Spec.Claim != s.Claim || !lib.DeletionTimestamp.IsZero() {
			continue
		}
		// The library would empty its trash, and nothing may be in the way of its staging.
		for _, q := range []folder{{"stagingPath", lib.Spec.StagingPath}, {"trash.path", lib.Spec.Trash.Path}} {
			if within(s.OutputPath, q.path) {
				return fmt.Errorf("outputPath is in %s of library %s", q.field, lib.Name)
			}
		}
		if path.Clean(s.StagingPath) == path.Clean(lib.Spec.StagingPath) {
			continue // made for several
		}
		for _, q := range folders(&lib.Spec) {
			if overlap(s.StagingPath, q.path) {
				return fmt.Errorf("stagingPath overlaps with %s of library %s", q.field, lib.Name)
			}
		}
	}
	return nil
}

// findFile looks at one file on the share. The problem is for the user.
func findFile(ctx context.Context, share *shareScan, root, name string) (file foundFile, problem string, err error) {
	found, err := share.run(ctx, func(context.Context, func()) (*scanned, error) {
		// Does not follow a link that leads out of the share.
		dir, err := os.OpenRoot(root)
		if err != nil {
			return nil, err
		}
		defer dir.Close()
		fi, err := dir.Lstat(filepath.Clean(name))
		if err != nil {
			return nil, err
		}
		if !fi.Mode().IsRegular() {
			return &scanned{}, nil
		}
		return &scanned{files: []foundFile{{Source: name, Size: fi.Size(), ModTime: fi.ModTime()}}}, nil
	})
	switch {
	case ctx.Err() != nil:
		return file, "", ctx.Err()
	case errors.Is(err, fs.ErrNotExist):
		return file, name + " does not exist", nil
	case err != nil:
		return file, err.Error(), nil
	case len(found.files) == 0:
		return file, name + " is not a regular file", nil
	case found.files[0].Size == 0:
		return file, name + " is empty", nil
	}
	return found.files[0], "", nil
}

// readyFFmpegJobs returns what may start, oldest first.
func readyFFmpegJobs(all []v1alpha1.FFmpegJob, jobs []batchv1.Job) []*v1alpha1.FFmpegJob {
	hasJob := make(map[string]bool, len(jobs))
	for i := range jobs {
		hasJob[jobs[i].Name] = true
	}
	var out []*v1alpha1.FFmpegJob
	for i := range all {
		if j := &all[i]; mayStartFFmpegJob(j) && !hasJob[ffmpegJobPrefix+j.Name] {
			out = append(out, j)
		}
	}
	slices.SortStableFunc(out, func(a, b *v1alpha1.FFmpegJob) int {
		return cmp.Or(a.CreationTimestamp.Compare(b.CreationTimestamp.Time), cmp.Compare(a.Name, b.Name))
	})
	return out
}

func mayStartFFmpegJob(j *v1alpha1.FFmpegJob) bool {
	return j.Status.Phase == v1alpha1.PhasePending && j.Status.SourceModTime != nil && !j.Spec.Suspend && j.DeletionTimestamp.IsZero()
}
