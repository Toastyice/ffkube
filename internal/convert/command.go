package convert

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/Toastyice/ffkube/internal/media"
)

// ErrCommand means that the arguments of a user do not work. Another try would end the same way.
var ErrCommand = errors.New("these arguments do not work")

// Command is one run of ffmpeg with the arguments of a user. It has two steps, for two
// containers: Run cannot write to the share, and Publish does not start ffmpeg. So the
// arguments cannot damage a file, whatever they are.
type Command struct {
	Args []string
	// Inputs are the files by the name that ffmpeg sees in InputDir.
	Inputs map[string]string
	// Scratch is a local folder that both steps share.
	Scratch         string
	Output, Staging string
	// ID is like that of a Request.
	ID string
}

// InputDir is where Run puts links to the inputs, with names that are safe inside a filter.
func InputDir(scratch string) string { return filepath.Join(scratch, "in") }

// ffmpeg runs in this folder. All files in it are the result.
func (c *Command) dir() string { return filepath.Join(c.Scratch, "out") }

func (c *Command) noteFile() string { return filepath.Join(c.Scratch, "run.json") }

// note is what Publish needs to know about the run.
type note struct {
	Started  time.Time `json:"started"`
	Warnings []string  `json:"warnings,omitempty"`
}

// commandState is in the staging folder once all files are complete there.
type commandState struct {
	Files      []stagedFile  `json:"files"`
	Warnings   []string      `json:"warnings,omitempty"`
	Elapsed    time.Duration `json:"elapsed"`
	Publishing bool          `json:"publishing,omitempty"`
	Done       bool          `json:"done,omitempty"` // see state.Done
}

type stagedFile struct {
	Name  string `json:"name"`
	Bytes int64  `json:"bytes"`
	// Links is how many names the file had before publishing. Backup tools may add some.
	Links uint64 `json:"links,omitempty"`
}

// Run starts ffmpeg, unless an earlier attempt has already got to the end of it.
func (c *Converter) Run(ctx context.Context, cmd Command) error {
	if _, err := os.Lstat(filepath.Join(cmd.Staging, jobKey(".", cmd.ID), "state.json")); err == nil {
		c.Log.Info("ffmpeg was done in an earlier attempt")
		return nil
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	// Most names of results are among the arguments. Hours of work would be a high price
	// for noticing at the end that one is taken.
	for _, a := range cmd.Args {
		if strings.Contains(a, ".") && filepath.IsLocal(a) {
			if err := mustNotExist(filepath.Join(cmd.Output, a)); errors.Is(err, ErrExists) {
				return err
			}
		}
	}
	in, started := InputDir(cmd.Scratch), time.Now()
	for _, dir := range []string{in, cmd.dir()} {
		if err := errors.Join(os.RemoveAll(dir), os.Mkdir(dir, 0o777)); err != nil {
			return err
		}
	}
	for _, name := range slices.Sorted(maps.Keys(cmd.Inputs)) {
		file := cmd.Inputs[name]
		if fi, err := os.Stat(file); errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("%w: %s", ErrGone, file)
		} else if err != nil {
			return err
		} else if !fi.Mode().IsRegular() {
			return fmt.Errorf("%w: %s is not a regular file", ErrBadInput, file)
		}
		if err := os.Symlink(file, filepath.Join(in, name)); err != nil {
			return err
		}
	}
	warnings, err := c.runCommand(ctx, cmd)
	if err != nil {
		return err
	}
	data, err := json.Marshal(note{Started: started, Warnings: warnings})
	if err != nil {
		return err
	}
	return os.WriteFile(cmd.noteFile(), data, 0o666)
}

func (c *Converter) runCommand(ctx context.Context, cmd Command) ([]string, error) {
	limit, err := c.room(cmd.Scratch)
	if err != nil {
		return nil, err
	}
	// ffmpeg reports the size of its first file only, and not at all for pictures.
	watched, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	go func() {
		for tick := time.NewTicker(diskInterval); ; {
			select {
			case <-watched.Done():
				tick.Stop()
				return
			case <-tick.C:
				if sizeOf(cmd.dir()) > limit {
					stop(ErrTooLarge)
				}
			}
		}
	}()
	in := *c
	in.dir = cmd.dir()
	args := append([]string{"-hide_banner", "-nostdin", "-y", "-v", "warning", "-nostats", "-progress", "pipe:1"}, cmd.Args...)
	warnings, err := in.runFFmpeg(watched, StageEncoding, args, media.Track{}, limit)
	if err == nil && sizeOf(cmd.dir()) > limit { // it was faster than the timer
		err = ErrTooLarge
	}
	var exit *exec.ExitError
	switch {
	case ctx.Err() != nil:
		return nil, ctx.Err()
	case errors.Is(err, ErrTooLarge), errors.Is(context.Cause(watched), ErrTooLarge):
		return nil, fmt.Errorf("%w: it needs more than %.2f GiB; if the workers have more, raise resources.scratch",
			ErrTooLarge, float64(c.ScratchLimit)/(1<<30))
	case errors.As(err, &exit) && exit.Sys().(syscall.WaitStatus).Signal() == syscall.SIGKILL:
		return nil, fmt.Errorf("%w; it may need a higher resources.limits.memory", err)
	case errors.As(err, &exit):
		return nil, fmt.Errorf("%w: %w%s", ErrCommand, err, aboutNetwork(err.Error()))
	case err != nil:
		return nil, err
	}
	for _, w := range warnings {
		if strings.Contains(w, unread) { // a result that is too short
			return nil, errors.New(w)
		}
	}
	return warnings, nil
}

const diskInterval = time.Second

// sizeOf ignores files that disappear while it looks.
func sizeOf(dir string) (sum int64) {
	_ = filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			if fi, err := d.Info(); err == nil {
				sum += fi.Size()
			}
		}
		return nil
	})
	return sum
}

func aboutNetwork(message string) string {
	if strings.Contains(message, "Operation not permitted") || strings.Contains(message, "resolve hostname") {
		return " (it has no access to the network)"
	}
	return ""
}

// Publish copies the files of a Run to the share, and gives them their names in the output
// folder once all are complete. It can be repeated after an interruption at any point.
func (c *Converter) Publish(ctx context.Context, cmd Command) (*Result, error) {
	c.show(Progress{Stage: StagePublishing, Percent: 100})
	started := time.Now()
	if err := sameDisk(cmd.Output, cmd.Staging); err != nil {
		return nil, err
	}
	j, err := openJob(Folders{Output: cmd.Output, Staging: cmd.Staging}, ".", cmd.ID)
	if err != nil {
		return nil, err
	}
	defer j.close()
	var st commandState
	data, err := os.ReadFile(j.stateFile())
	resumed := err == nil
	if resumed {
		err = json.Unmarshal(data, &st)
	} else if errors.Is(err, fs.ErrNotExist) {
		err = j.stageCommand(ctx, cmd, &st)
	}
	if err != nil {
		return nil, err
	}
	if !st.Done {
		if err := j.publishCommand(&st); err != nil {
			return nil, err
		}
	}
	res := &Result{Action: "created", Output: st.Files[0].Name, Warnings: st.Warnings, Seconds: (st.Elapsed + time.Since(started)).Seconds()}
	if resumed {
		res.Action = "resumed"
	}
	if more := len(st.Files) - 1; more > 0 {
		res.Output += fmt.Sprintf(" and %d more", more)
	}
	for _, f := range st.Files {
		res.OutputBytes += f.Bytes
	}
	return res, nil
}

func sameDisk(output, staging string) error {
	var real [2]string
	var device [2]uint64
	for i, dir := range []string{output, staging} {
		if err := os.MkdirAll(dir, 0o777); err != nil {
			return err
		}
		var err error
		if real[i], err = filepath.EvalSymlinks(dir); err != nil {
			return err
		}
		fi, err := os.Stat(real[i])
		if err != nil {
			return err
		}
		device[i] = fi.Sys().(*syscall.Stat_t).Dev
	}
	if device[0] != device[1] {
		return errors.New("the output and staging folders are on different filesystems")
	}
	if within(real[0], real[1]) || within(real[1], real[0]) {
		return errors.New("the output and staging folders overlap")
	}
	return nil
}

// results lists the files that ffmpeg left. A link could lead to any file.
func (c *Command) results() ([]stagedFile, error) {
	var out []stagedFile
	err := filepath.WalkDir(c.dir(), func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		name, err := filepath.Rel(c.dir(), path)
		if err != nil {
			return err
		}
		fi, err := d.Info()
		switch {
		case err != nil:
			return err
		case !fi.Mode().IsRegular():
			return fmt.Errorf("%w: %s is not a regular file", ErrCommand, name)
		case fi.Size() == 0:
			return fmt.Errorf("%w: %s is empty", ErrCommand, name)
		}
		out = append(out, stagedFile{Name: name, Bytes: fi.Size()})
		return nil
	})
	if err == nil && len(out) == 0 {
		err = fmt.Errorf("%w: ffmpeg wrote no file; the name of a result must not start with a slash", ErrCommand)
	}
	return out, err
}

func (j *job) stagedFile(name string) string { return filepath.Join(j.dir, "files", name) }

func (j *job) stageCommand(ctx context.Context, cmd Command, st *commandState) (err error) {
	var n note
	if data, err := os.ReadFile(cmd.noteFile()); err != nil {
		return err
	} else if err := json.Unmarshal(data, &n); err != nil {
		return err
	}
	if st.Files, err = cmd.results(); err != nil {
		return err
	}
	if err := j.namesFree(st); err != nil {
		return err
	}
	if err := os.RemoveAll(j.dir); err != nil { // an unfinished copy
		return err
	}
	defer func() {
		if err != nil { // a full share must not stay full
			err = errors.Join(err, os.RemoveAll(j.dir))
		}
	}()
	for _, f := range st.Files {
		to := j.stagedFile(f.Name)
		if err := os.MkdirAll(filepath.Dir(to), 0o777); err != nil {
			return err
		}
		fi, err := os.Lstat(filepath.Join(cmd.dir(), f.Name))
		if err != nil {
			return err
		}
		if _, err := copyFile(ctx, filepath.Join(cmd.dir(), f.Name), to, fi.Mode().Perm()); err != nil {
			return err
		}
	}
	st.Warnings, st.Elapsed = n.Warnings, time.Since(n.Started)
	return j.save(st)
}

func (j *job) namesFree(st *commandState) error {
	for _, f := range st.Files {
		if err := mustNotExist(filepath.Join(j.folders.Output, f.Name)); err != nil {
			return err
		}
	}
	return nil
}

// publishCommand gives each staged file a second name, like job.finish.
func (j *job) publishCommand(st *commandState) error {
	resumed := st.Publishing
	if !resumed {
		if err := j.namesFree(st); err != nil { // all or none
			return err
		}
		for i, f := range st.Files {
			staged, err := os.Lstat(j.stagedFile(f.Name))
			if err != nil {
				return fmt.Errorf("a finished file is missing from staging: %w", err)
			}
			st.Files[i].Links = links(staged)
		}
		st.Publishing = true
		if err := j.save(st); err != nil {
			return err
		}
	}
	for _, f := range st.Files {
		if !filepath.IsLocal(f.Name) {
			return fmt.Errorf("%s has a wrong name", j.stateFile())
		}
		staged, err := os.Lstat(j.stagedFile(f.Name))
		if err != nil {
			return fmt.Errorf("a finished file is missing from staging: %w", err)
		}
		out := filepath.Join(j.folders.Output, f.Name)
		existing, err := os.Lstat(out)
		if err == nil && os.SameFile(staged, existing) {
			continue // an earlier attempt published it
		}
		// With one more name than before, it was published and then moved. In the attempt
		// that wrote the number down, only another program can have added a name.
		if resumed && links(staged) > f.Links {
			continue
		}
		if err := os.MkdirAll(filepath.Dir(out), 0o777); err != nil {
			return err
		}
		if err := os.Link(j.stagedFile(f.Name), out); errors.Is(err, fs.ErrExist) {
			return fmt.Errorf("%w: %s", ErrExists, out)
		} else if err != nil {
			return fmt.Errorf("publish: %w", err)
		}
		_ = syncDir(filepath.Dir(out))
	}
	st.Done = true
	if err := j.save(st); err != nil {
		return err
	}
	return os.RemoveAll(filepath.Join(j.dir, "files"))
}
