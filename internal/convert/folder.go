package convert

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"time"
)

// FolderResult says what PublishFolder could not publish.
type FolderResult struct {
	// Failed has the reason by FileKey, because paths could be too long for a report.
	Failed map[string]string `json:"failed,omitempty"`
}

// shorten halves the reasons, but keeps the keys: without one, the file would count as
// published. It returns false if there is nothing left to cut.
func (f *FolderResult) shorten() bool {
	cut := false
	for key, reason := range f.Failed {
		if reason != "" {
			f.Failed[key], cut = reason[:len(reason)/2], true
		}
	}
	return cut
}

// FileKey stands for a source in a FolderResult.
func FileKey(source string) string { return jobKey(filepath.Clean(source), "") }

// PublishFolder publishes results that wait because of Request.Hold. Other programs look
// at the output folder at any time and should see all of them or none. So everything slow
// comes first, and the names then appear within moments.
//
// A file that can never be published does not hold up the others. After an error, the
// same call goes on where this one stopped.
func (c *Converter) PublishFolder(ctx context.Context, folders Folders, sources []string) (*FolderResult, error) {
	type file struct {
		job *job
		st  *state
	}
	res := &FolderResult{Failed: map[string]string{}}
	// skip returns the error if another attempt may help.
	skip := func(source string, err error) error {
		if !errors.Is(err, ErrExists) && !errors.Is(err, ErrGone) && !errors.Is(err, errStaging) {
			return fmt.Errorf("%s: %w", source, err)
		}
		c.Log.Error("not published", "file", source, "error", err)
		res.Failed[FileKey(source)] = err.Error()
		return nil
	}

	var files []file
	outputs := map[string]bool{}
	for _, source := range slices.Compact(slices.Sorted(slices.Values(sources))) {
		if err := folders.check(source); err != nil {
			return nil, err
		}
		j, err := openJob(folders, source, "")
		if err != nil {
			return nil, err
		}
		defer j.close() // all stay locked until the end
		st, err := j.load(Request{})
		if err == nil && st == nil {
			err = fmt.Errorf("%w: no finished file waits for %s", ErrGone, source)
		} else if err == nil && !st.Done && outputs[st.Output] {
			err = fmt.Errorf("%w: another file of the folder becomes %s too", ErrExists, st.Output)
		}
		if err != nil {
			if err := skip(source, err); err != nil {
				return nil, err
			}
			continue
		}
		outputs[st.Output] = true
		if !st.Done { // else an earlier attempt completed it
			files = append(files, file{j, st})
		}
	}

	var missing, ready []file
	for _, f := range files {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if m, err := f.job.prepare(f.st); err != nil {
			if err := skip(f.st.Source, err); err != nil {
				return nil, err
			}
		} else if m {
			missing = append(missing, f)
		} else {
			ready = append(ready, f)
		}
	}
	// From here on, nothing slow and no way out until all names are there.
	began := time.Now()
	for _, f := range missing {
		if err := f.job.link(f.st); err != nil {
			if err := skip(f.st.Source, err); err != nil {
				return nil, err
			}
			continue
		}
		ready = append(ready, f)
	}
	c.Log.Info("published", "files", len(missing), "took", time.Since(began))
	for _, f := range ready {
		if err := f.job.complete(f.st); err != nil {
			return nil, fmt.Errorf("%s: %w", f.st.Source, err)
		}
	}
	return res, nil
}
