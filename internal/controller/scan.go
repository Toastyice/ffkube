package controller

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Toastyice/ffkube/api/v1alpha1"
)

type foundFile struct {
	Source  string // relative to the input folder
	Size    int64
	ModTime time.Time
}

// name identifies this version of the file, so scanning twice cannot queue
// it twice, and a replaced file counts as new.
func (f foundFile) name(library string) string {
	sum := sha256.Sum256(fmt.Appendf(nil, "%s\x00%s\x00%d\x00%d", library, f.Source, f.Size, f.ModTime.UnixNano()))
	return library + "-" + hex.EncodeToString(sum[:8])
}

// scanned is what a scan found, and how much it left out and why.
type scanned struct {
	files []foundFile
	// excluded counts a folder as one, because nothing looks inside.
	excluded, empty, small, young, badName int
	// arriving has the folders with files that will be taken later, see topFolder.
	arriving map[string]bool
}

// message lists what was left out, so that nobody has to guess where a file is.
func (s *scanned) message() string {
	var out strings.Builder
	for _, m := range []struct {
		n    int
		text string
	}{
		{s.excluded, "files or folders excluded"},
		{s.empty, "empty files"},
		{s.small, "files smaller than minSize"},
		{s.young, "files not as old as minAge yet"},
		{s.badName, "files ignored because their names are not valid UTF-8"},
	} {
		if m.n > 0 {
			fmt.Fprintf(&out, "; %d %s", m.n, m.text)
		}
	}
	return out.String()
}

// scan lists candidate files. Hidden files and folders are skipped, since
// download tools use them for unfinished data. It calls step for every entry.
func scan(ctx context.Context, root string, spec *v1alpha1.MediaLibrarySpec, exclude excluder, now time.Time, step func()) (*scanned, error) {
	s := scanned{arriving: map[string]bool{}}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		step()
		if err != nil {
			if p != root && isNotExist(err) {
				return nil // vanished while scanning
			}
			return err
		}
		if p != root && strings.HasPrefix(d.Name(), ".") {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		if d.IsDir() {
			if p != root && exclude.matches(rel) {
				s.excluded++
				return fs.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() || !hasExtension(d.Name(), spec.Extensions) {
			return nil
		}
		if exclude.matches(rel) {
			s.excluded++
			return nil
		}
		info, err := d.Info()
		if isNotExist(err) {
			return nil
		} else if err != nil {
			return err
		}
		if !utf8.ValidString(rel) {
			s.badName++ // cannot be stored in the Kubernetes API
			return nil
		}
		switch {
		case info.Size() == 0:
			s.empty++
			s.arriving[topFolder(rel)] = true // many programs create a file before they fill it
		case spec.MinSize != nil && info.Size() < spec.MinSize.Value():
			s.small++
		case spec.MinAge != nil && now.Sub(info.ModTime()) < spec.MinAge.Duration:
			s.young++
			s.arriving[topFolder(rel)] = true
		default:
			s.files = append(s.files, foundFile{Source: rel, Size: info.Size(), ModTime: info.ModTime()})
		}
		return nil
	})
	return &s, err
}

func hasExtension(name string, extensions []string) bool {
	ext := strings.TrimPrefix(filepath.Ext(name), ".")
	return ext != "" && slices.ContainsFunc(extensions, func(e string) bool {
		return strings.EqualFold(strings.TrimPrefix(e, "."), ext)
	})
}

// settler remembers since when each file has been unchanged. It starts over
// when the operator restarts, which only costs one settle time.
type settler map[string]seen

type seen struct {
	size    int64
	modTime time.Time
	since   time.Time
}

// settled returns the files that have not changed for the given time and
// forgets files that are gone.
func (s settler) settled(found []foundFile, wait time.Duration, now time.Time) []foundFile {
	var out []foundFile
	current := make(map[string]bool, len(found))
	for _, f := range found {
		current[f.Source] = true
		old, ok := s[f.Source]
		if !ok || old.size != f.Size || !old.modTime.Equal(f.ModTime) {
			old = seen{size: f.Size, modTime: f.ModTime, since: now}
			s[f.Source] = old
		}
		if now.Sub(old.since) >= wait {
			out = append(out, f)
		}
	}
	for name := range s {
		if !current[name] {
			delete(s, name)
		}
	}
	return out
}

// checkOverlap rejects libraries that share folders other than the output. They would convert the
// same files or mix up each other's staging and trash.
func checkOverlap(lib *v1alpha1.MediaLibrary, all []v1alpha1.MediaLibrary) error {
	for i := range all {
		other := &all[i]
		if other.Name == lib.Name || other.Spec.Claim != lib.Spec.Claim || !other.DeletionTimestamp.IsZero() {
			continue
		}
		for _, p := range folders(&lib.Spec) {
			for _, q := range folders(&other.Spec) {
				if p.field == "outputPath" && q.field == "outputPath" && path.Clean(p.path) == path.Clean(q.path) {
					continue // publishing never overwrites a file
				}
				if overlap(p.path, q.path) {
					return fmt.Errorf("%s overlaps with %s of library %s", p.field, q.field, other.Name)
				}
			}
		}
	}
	return nil
}

type folder struct{ field, path string }

func folders(s *v1alpha1.MediaLibrarySpec) []folder {
	return []folder{{"inputPath", s.InputPath}, {"outputPath", s.OutputPath}, {"stagingPath", s.StagingPath}, {"trash.path", s.Trash.Path}}
}

func overlap(a, b string) bool { return within(a, b) || within(b, a) }

// within reports whether a is b or below it.
func within(a, b string) bool {
	return strings.HasPrefix(path.Clean(a)+"/", path.Clean(b)+"/")
}

// checkPaths rejects folders outside the share and folders inside each other.
func checkPaths(s *v1alpha1.MediaLibrarySpec) error {
	paths := folders(s)
	for i, p := range paths {
		if !filepath.IsLocal(p.path) || path.Clean(p.path) == "." {
			return fmt.Errorf("%s must be a folder below the media share", p.field)
		}
		for _, q := range paths[:i] {
			if overlap(p.path, q.path) {
				return fmt.Errorf("%s and %s overlap", q.field, p.field)
			}
		}
	}
	return nil
}
