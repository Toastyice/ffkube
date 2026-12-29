package convert

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// Folders must all be on one filesystem, because files are published and
// trashed with a rename.
type Folders struct {
	Input, Output, Staging, Trash string
}

func (f Folders) check(source string) error {
	if !filepath.IsLocal(source) {
		return fmt.Errorf("source %q is outside the input folder", source)
	}
	paths := []struct{ name, path string }{
		{"input", f.Input}, {"output", f.Output}, {"staging", f.Staging}, {"trash", f.Trash},
	}
	real := make([]string, len(paths))
	var device uint64
	for i, p := range paths {
		if p.path == "" && p.name == "trash" {
			continue // Convert allows this only if the original stays
		} else if p.path == "" {
			return fmt.Errorf("the %s folder is not set", p.name)
		}
		if i > 0 { // a missing input folder is an error, not something to create
			if err := os.MkdirAll(p.path, 0o777); err != nil {
				return err
			}
		}
		abs, err := filepath.Abs(p.path)
		if err != nil {
			return err
		}
		if real[i], err = filepath.EvalSymlinks(abs); err != nil {
			return err
		}
		st, err := os.Stat(real[i])
		if err != nil {
			return err
		}
		if !st.IsDir() {
			return fmt.Errorf("the %s folder is not a directory", p.name)
		}
		dev := st.Sys().(*syscall.Stat_t).Dev
		if i == 0 {
			device = dev
		} else if dev != device {
			return fmt.Errorf("the input and %s folders are on different filesystems", p.name)
		}
		for j := range i {
			if within(real[i], real[j]) || within(real[j], real[i]) {
				return fmt.Errorf("the %s and %s folders overlap", paths[j].name, p.name)
			}
		}
	}
	return nil
}

func within(path, parent string) bool {
	rel, err := filepath.Rel(parent, path)
	return err == nil && filepath.IsLocal(rel)
}

// state is written next to a staged file once that file is complete.
type state struct {
	Source        string    `json:"source"`
	SourceBytes   int64     `json:"sourceBytes"`
	SourceModTime time.Time `json:"sourceModTime"`
	Output        string    `json:"output"`
	OutputBytes   int64     `json:"outputBytes"`
	Trash         string    `json:"trash,omitempty"` // relative to the trash folder
	Trashed       bool      `json:"trashed,omitempty"`
	Published     bool      `json:"published,omitempty"`
	Links         uint64    `json:"links,omitempty"` // names of the staged file just before publishing
	KeepOriginal  bool      `json:"keepOriginal,omitempty"`
	Move          bool      `json:"move,omitempty"` // the original is the output
	// Held is set while a file with Move waits for PublishFolder. If the original disappears
	// then, somebody else took it. Later, it is a sign of success.
	Held bool `json:"held,omitempty"`
	// Done means that nothing is left to do. The state then only tells another run
	// that the source is missing because of a success, see PruneRecords.
	Done      bool     `json:"done,omitempty"`
	VideoKept bool     `json:"videoKept,omitempty"`
	Dropped   []string `json:"dropped,omitempty"`
	Warnings  []string `json:"warnings,omitempty"`

	SourceVideo string        `json:"sourceVideo,omitempty"`
	OutputVideo string        `json:"outputVideo,omitempty"`
	Frames      int64         `json:"frames,omitempty"`
	AverageFPS  float64       `json:"averageFps,omitempty"`
	CRF         int32         `json:"crf,omitempty"`
	VMAF        *Score        `json:"vmaf,omitempty"`
	Elapsed     time.Duration `json:"elapsed,omitempty"` // until the file was staged
}

func (s *state) isSource(fi fs.FileInfo) bool {
	return fi.Size() == s.SourceBytes && fi.ModTime().Equal(s.SourceModTime)
}

func (s *state) result(action string, took time.Duration) *Result {
	return &Result{
		Action: action, Source: s.Source, Output: s.Output, Trash: s.Trash,
		SourceBytes: s.SourceBytes, OutputBytes: s.OutputBytes,
		SavedPercent: percentSaved(s.SourceBytes, s.OutputBytes),
		VideoKept:    s.VideoKept, Seconds: took.Seconds(), Held: s.waits(),
		SourceVideo: s.SourceVideo, OutputVideo: s.OutputVideo,
		Frames: s.Frames, AverageFPS: s.AverageFPS, CRF: s.CRF, VMAF: s.VMAF,
		Dropped: s.Dropped, Warnings: s.Warnings,
	}
}

// waits reports whether the result is complete, but not published.
func (s *state) waits() bool { return !s.Done && !s.Published }

// job owns the staging folder of one source file.
type job struct {
	folders Folders
	source  string
	id      string // see Request.ID
	key     string
	dir     string
	lock    *os.File
}

// errStaging means that somebody changed the staging folder. It is not Permanent, because
// the files may come back, but no reason to hold up other files.
var errStaging = errors.New("the staging folder was changed")

var errLocked = errors.New("another run is converting this file")

// jobKey is the name of the staging folder.
func jobKey(source, id string) string {
	if id != "" {
		source += "\x00" + id // no path contains this
	}
	sum := sha256.Sum256([]byte(source))
	return hex.EncodeToString(sum[:8])
}

func openJob(f Folders, source, id string) (*job, error) {
	source = filepath.Clean(source)
	key := jobKey(source, id)
	j := &job{folders: f, source: source, id: id, key: key, dir: filepath.Join(f.Staging, key)}
	var err error
	if j.lock, err = lockFile(j.dir + ".lock"); err != nil {
		return nil, fmt.Errorf("lock %s: %w", source, err)
	}
	return j, nil
}

func (j *job) close() {
	_ = os.Remove(j.lock.Name()) // while still holding the lock
	_ = j.lock.Close()
}

func lockFile(path string) (*os.File, error) {
	for {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o666)
		if err != nil {
			return nil, err
		}
		if err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
			f.Close()
			if errors.Is(err, unix.EWOULDBLOCK) {
				return nil, errLocked
			}
			return nil, err
		}
		// The previous owner may have removed the file we just locked.
		mine, err1 := f.Stat()
		current, err2 := os.Stat(path)
		if err1 == nil && err2 == nil && os.SameFile(mine, current) {
			return f, nil
		}
		f.Close()
	}
}

func (j *job) staged() string    { return filepath.Join(j.dir, "output") }
func (j *job) stateFile() string { return filepath.Join(j.dir, "state.json") }

// stage copies the verified file to the share and records the state. Without
// a state file, whatever is in the staging folder is an unfinished copy.
func (j *job) stage(ctx context.Context, encoded string, st *state, mode fs.FileMode) (err error) {
	defer func() {
		// The original is still in its place, so nothing is lost. A share that is full
		// would otherwise stay full because of this copy.
		if err != nil {
			err = errors.Join(err, os.RemoveAll(j.dir))
		}
	}()
	if err := os.RemoveAll(j.dir); err != nil {
		return err
	}
	if err := os.MkdirAll(j.dir, 0o777); err != nil {
		return err
	}
	n, err := copyFile(ctx, encoded, j.staged(), mode)
	if err != nil {
		return fmt.Errorf("stage output: %w", err)
	}
	st.OutputBytes = n
	return j.save(st)
}

// trash moves the original away. Renaming keeps the modification time, so
// the trash is grouped by day to know when a file may be removed. The day is
// chosen here and not when staging, or a late retry would use an old folder
// that is about to be emptied.
func (j *job) trash(src string, st *state) error {
	rel := filepath.Join(time.Now().Format(time.DateOnly), st.Source)
	if _, err := os.Lstat(filepath.Join(j.folders.Trash, rel)); err == nil {
		ext := filepath.Ext(rel)
		rel = fmt.Sprintf("%s.%d%s", strings.TrimSuffix(rel, ext), time.Now().UnixNano(), ext)
	}
	st.Trash = rel
	if err := j.save(st); err != nil {
		return err
	}
	to := filepath.Join(j.folders.Trash, rel)
	if err := os.MkdirAll(filepath.Dir(to), 0o777); err != nil {
		return err
	}
	if err := moveNoReplace(src, to); err != nil {
		return fmt.Errorf("move original to trash: %w", err)
	}
	_ = syncDir(filepath.Dir(to))
	st.Trashed = true
	return j.save(st)
}

func (j *job) isTrashed(st *state) bool {
	if st.Trashed || st.Trash == "" {
		return st.Trashed
	}
	_, err := os.Lstat(filepath.Join(j.folders.Trash, st.Trash))
	return err == nil
}

// move notes that the original itself is to be published. The state only serves to
// tell a retry that a missing source is a success.
func (j *job) move(st *state) error {
	if err := errors.Join(os.RemoveAll(j.dir), os.MkdirAll(j.dir, 0o777)); err != nil {
		return err
	}
	st.Move, st.OutputBytes = true, st.SourceBytes
	return j.save(st)
}

func (j *job) save(st any) error {
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	tmp := j.stateFile() + ".tmp"
	if err := writeSynced(tmp, data); err != nil {
		return err
	}
	if err := os.Rename(tmp, j.stateFile()); err != nil {
		return err
	}
	return syncDir(j.dir)
}

// finish moves the original to the trash and publishes the staged file. It
// can be repeated after an interruption at any point.
func (j *job) finish(st *state) error {
	missing, err := j.prepare(st)
	if err == nil && missing {
		err = j.link(st)
	}
	if err != nil {
		return err
	}
	return j.complete(st)
}

// prepare does everything that comes before the new name in the output folder. It returns
// whether that name is still missing.
func (j *job) prepare(st *state) (missing bool, err error) {
	src := filepath.Join(j.folders.Input, st.Source)
	out := filepath.Join(j.folders.Output, st.Output)

	if st.Move {
		fi, err := os.Lstat(src)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return false, err
		}
		return err == nil && st.isSource(fi), nil
	}
	if st.Published {
		return false, nil // only the cleaning up was missing
	}
	staged, err := os.Lstat(j.staged())
	if errors.Is(err, fs.ErrNotExist) {
		return false, fmt.Errorf("%w: the finished file is missing from staging: %w", errStaging, err)
	} else if err != nil {
		return false, err
	}
	// If out is the staged file itself, a previous run stopped just after
	// publishing it. If the staged file has more names than before, somebody has already
	// taken it from the output folder. A backup tool may add names too, but
	// hardly in the moment between writing the number down and publishing.
	existing, err := os.Lstat(out)
	linked := err == nil && os.SameFile(staged, existing)
	taken := st.Links > 0 && links(staged) > st.Links
	if linked || taken {
		return false, nil
	}
	// Check before touching the original.
	if err := mustNotExist(out); err != nil {
		return false, err
	}
	if !st.KeepOriginal {
		fi, err := os.Lstat(src)
		if err == nil && st.isSource(fi) {
			if err := j.trash(src, st); err != nil {
				return false, err
			}
		} else if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return false, err
		}
		// Otherwise it is already in the trash, and any file now at
		// src is a newer one that this job must not touch.
	}
	if err := os.MkdirAll(filepath.Dir(out), 0o777); err != nil {
		return false, err
	}
	return true, nil
}

// link makes the file appear in the output folder. It notes the number of names just before
// it adds one. Any later, or for several files at once, a backup tool would have time to add
// one too, and the only result would count as published.
func (j *job) link(st *state) error {
	out := filepath.Join(j.folders.Output, st.Output)
	if st.Move {
		if st.Held {
			st.Held = false
			if err := j.save(st); err != nil {
				return err
			}
		}
		if err := publish(filepath.Join(j.folders.Input, st.Source), out); err != nil {
			return errors.Join(err, os.RemoveAll(j.dir))
		}
		return nil
	}
	// Publish with a second name for the staged file. Unlike a rename,
	// this never overwrites, also on NFS, and the staged file stays
	// until the state says that it was published.
	staged, err := os.Lstat(j.staged())
	if err != nil {
		return err
	}
	st.Links = links(staged)
	if err := j.save(st); err != nil {
		return err
	}
	if err := os.Link(j.staged(), out); err != nil {
		if errors.Is(err, fs.ErrExist) {
			err = fmt.Errorf("%w: %s", ErrExists, out)
		} else {
			err = fmt.Errorf("publish: %w", err)
		}
		st.Links = 0 // no name was added, so the next attempt must not look for one
		return errors.Join(err, j.save(st))
	}
	_ = syncDir(filepath.Dir(out))
	return nil
}

// complete notes that the file is published, and cleans up.
func (j *job) complete(st *state) error {
	if !st.Move && !st.Published {
		st.Published = true
		if err := j.save(st); err != nil {
			return err
		}
	}
	return j.cleanUp(st)
}

// links is how many names a file has.
func links(fi fs.FileInfo) uint64 {
	return uint64(fi.Sys().(*syscall.Stat_t).Nlink) //nolint:unconvert // uint32 on arm64
}

// cleanUp leaves only the state. The pod can still be stopped before Kubernetes
// hears of the success, and the next one must not report a missing source.
func (j *job) cleanUp(st *state) error {
	j.removeEmptyFolders()
	// Without an ID, the next run may be a new request for the same file.
	if st.KeepOriginal && j.id == "" {
		return os.RemoveAll(j.dir)
	}
	st.Done = true
	if err := j.save(st); err != nil {
		return err
	}
	if err := os.Remove(j.staged()); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// removeEmptyFolders removes the folders that held the source, from the inside
// out, but never the input folder itself. A folder that stays does no harm, so
// errors only end the loop.
func (j *job) removeEmptyFolders() {
	for dir := filepath.Dir(j.source); dir != "."; dir = filepath.Dir(dir) {
		// Unlike os.Remove, Rmdir can only ever remove an empty folder.
		err := syscall.Rmdir(filepath.Join(j.folders.Input, dir))
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return
		}
	}
}

// resume finishes an earlier run that had already staged its output. It
// returns nil if there is nothing to resume.
func (j *job) resume(req Request) (*state, error) {
	st, err := j.load(req)
	if err != nil || st == nil || st.Done {
		return st, err
	}
	if req.Hold && !st.Published {
		fi, err := os.Lstat(filepath.Join(j.folders.Input, st.Source))
		if err == nil && st.isSource(fi) || errors.Is(err, fs.ErrNotExist) {
			return st, nil
		} else if err != nil {
			return nil, err
		}
		// The original is in the trash and a newer version is here. That one needs the
		// place in staging, so the old result cannot wait there.
	}
	if err := j.finish(st); err != nil {
		return nil, err
	}
	return st, nil
}

// read returns what an earlier run has staged or completed, or nil.
func (j *job) read() (*state, error) {
	data, err := os.ReadFile(j.stateFile())
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	var st state
	if err := json.Unmarshal(data, &st); err != nil {
		return nil, fmt.Errorf("%w: %s: %w", errStaging, j.stateFile(), err)
	}
	if st.Source != j.source || !filepath.IsLocal(st.Output) || (st.Trash != "" && !filepath.IsLocal(st.Trash)) {
		return nil, fmt.Errorf("%w: %s does not belong to this file", errStaging, j.stateFile())
	}
	return &st, nil
}

// load does the same as read, but removes what belongs to another version of the source.
func (j *job) load(req Request) (*state, error) {
	st, err := j.read()
	if err != nil || st == nil {
		return nil, err
	}
	fi, err := os.Lstat(filepath.Join(j.folders.Input, st.Source))
	if st.Done {
		if (errors.Is(err, fs.ErrNotExist) || st.KeepOriginal) && req.expects(st.SourceBytes, st.SourceModTime) {
			return st, nil
		} else if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
		// There is a file again, perhaps the original back from the trash. Or
		// the record is about another version than the one to convert.
		return nil, os.RemoveAll(j.dir)
	}
	if st.Held && errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("%w: %s was to be moved unchanged, but somebody removed it", ErrGone, st.Source)
	}
	if err == nil && !st.isSource(fi) {
		if !j.isTrashed(st) && !st.Published {
			// The source was replaced before it reached the trash, so the
			// staged file belongs to a version that no longer exists.
			return nil, os.RemoveAll(j.dir)
		}
	}
	if fi, err := os.Lstat(j.staged()); err == nil && fi.Size() != st.OutputBytes {
		return nil, fmt.Errorf("%w: staged file has %d bytes, expected %d", errStaging, fi.Size(), st.OutputBytes)
	}
	return st, nil
}

func publish(from, to string) error {
	if err := os.MkdirAll(filepath.Dir(to), 0o777); err != nil {
		return err
	}
	if err := moveNoReplace(from, to); err != nil {
		return fmt.Errorf("publish: %w", err)
	}
	_ = syncDir(filepath.Dir(to))
	return nil
}

func mustNotExist(path string) error {
	if _, err := os.Lstat(path); err == nil {
		return fmt.Errorf("%w: %s", ErrExists, path)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// moveNoReplace never overwrites. NFS does not support that for a rename, so
// there it adds the new name first, which fails if it is taken, and then
// removes the old one.
func moveNoReplace(from, to string) error {
	err := unix.Renameat2(unix.AT_FDCWD, from, unix.AT_FDCWD, to, unix.RENAME_NOREPLACE)
	switch {
	case errors.Is(err, unix.EEXIST):
		return existsOrSame(from, to)
	case errors.Is(err, unix.EINVAL), errors.Is(err, unix.ENOSYS), errors.Is(err, unix.EOPNOTSUPP):
		return linkAndRemove(from, to)
	case err != nil:
		return &os.LinkError{Op: "rename", Old: from, New: to, Err: err}
	}
	return nil
}

func linkAndRemove(from, to string) error {
	if err := os.Link(from, to); errors.Is(err, fs.ErrExist) {
		return existsOrSame(from, to)
	} else if err != nil {
		return err
	}
	return os.Remove(from)
}

// existsOrSame finishes a move that was interrupted between adding the new
// name and removing the old one.
func existsOrSame(from, to string) error {
	a, err1 := os.Lstat(from)
	b, err2 := os.Lstat(to)
	if err1 == nil && err2 == nil && os.SameFile(a, b) {
		return os.Remove(from)
	}
	return fmt.Errorf("%w: %s", ErrExists, to)
}

func copyFile(ctx context.Context, from, to string, mode fs.FileMode) (n int64, err error) {
	in, err := os.Open(from)
	if err != nil {
		return 0, err
	}
	defer in.Close()
	fi, err := in.Stat()
	if err != nil {
		return 0, err
	}
	out, err := os.OpenFile(to, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o666)
	if err != nil {
		return 0, err
	}
	defer func() { err = errors.Join(err, out.Close()) }()
	for {
		if ctx.Err() != nil {
			return n, ctx.Err()
		}
		m, err := io.CopyN(out, in, 64<<20)
		n += m
		if errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			return n, err
		}
	}
	if err := out.Chmod(mode); err != nil {
		return n, err
	}
	if err := out.Sync(); err != nil {
		return n, err
	}
	written, err := os.Stat(to)
	if err != nil {
		return n, err
	}
	if n != fi.Size() || written.Size() != n {
		return n, fmt.Errorf("copied %d bytes, expected %d", written.Size(), fi.Size())
	}
	return n, nil
}

func writeSynced(path string, data []byte) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	return errors.Join(err, f.Sync(), f.Close())
}

func syncDir(path string) error {
	d, err := os.Open(path)
	if err != nil {
		return err
	}
	return errors.Join(d.Sync(), d.Close())
}
