package controller

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"

	"github.com/Toastyice/ffkube/api/v1alpha1"
)

// ffmpegJobPrefix keeps the Jobs of FFmpegJobs apart from those of Transcodes, which
// have the name of the Transcode.
const ffmpegJobPrefix = "ffmpegjob-"

// newFFmpegJob builds the Job for an FFmpegJob whose file was found.
func newFFmpegJob(o *Options, j *v1alpha1.FFmpegJob, prof *v1alpha1.TranscodeProfile) (*batchv1.Job, error) {
	claim, _, err := o.share(j.Spec.Claim)
	if err != nil {
		return nil, err
	}
	// The input has a mount of its own, which cannot be written to.
	file := path.Join(inputMount, j.Spec.Inputs.File)
	return o.conversionJob(conversion{
		name: ffmpegJobPrefix + j.Name, namespace: j.Namespace, labels: encoderLabels(), claim: claim, profile: prof,
		args: []string{
			"--keep-original",
			"--id=" + string(j.UID),
			"--input=" + path.Dir(file),
			"--output=" + path.Join(mediaMount, j.Spec.OutputPath),
			"--staging=" + path.Join(mediaMount, j.Spec.StagingPath),
		},
		source: file, sourceBytes: j.Status.SourceBytes, sourceModTime: j.Status.SourceModTime.Time,
		mounts: []corev1.VolumeMount{{Name: "media", MountPath: mediaMount}, {Name: "media", MountPath: inputMount, ReadOnly: true}},
	})
}

// checkFFmpegJob finds paths that can never work or would harm a library.
func checkFFmpegJob(j *v1alpha1.FFmpegJob, libs []v1alpha1.MediaLibrary) error {
	s := &j.Spec
	for _, p := range []folder{{"inputs.file", s.Inputs.File}, {"outputPath", s.OutputPath}, {"stagingPath", s.StagingPath}} {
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
