package convert

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

// PruneTrash removes day folders that ended longer than retention ago.
// Anything that is not named like a day is left alone.
func PruneTrash(trash string, retention time.Duration, now time.Time) ([]string, error) {
	entries, err := os.ReadDir(trash)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	var removed []string
	for _, e := range entries {
		day, err := time.ParseInLocation(time.DateOnly, e.Name(), now.Location())
		if err != nil || !e.IsDir() {
			continue
		}
		if endOfDay := day.AddDate(0, 0, 1); now.Sub(endOfDay) < retention {
			continue
		}
		if err := os.RemoveAll(filepath.Join(trash, e.Name())); err != nil {
			return removed, err
		}
		removed = append(removed, e.Name())
	}
	return removed, nil
}

// PruneRecords removes the records of successes that ended longer than keep ago,
// see state.Done. Files that wait to be published are never touched.
func PruneRecords(staging string, keep time.Duration, now time.Time) error {
	entries, err := os.ReadDir(staging)
	if err != nil {
		return err
	}
	for _, e := range entries {
		fi, err := e.Info()
		if err != nil || !e.IsDir() || now.Sub(fi.ModTime()) < keep {
			continue
		}
		if err := pruneRecord(filepath.Join(staging, e.Name())); err != nil {
			return err
		}
	}
	return nil
}

func pruneRecord(dir string) error {
	lock, err := lockFile(dir + ".lock")
	if err != nil {
		return nil // in use, so it is not old
	}
	defer func() {
		_ = os.Remove(lock.Name()) // while still holding the lock
		_ = lock.Close()
	}()
	var st state
	data, err := os.ReadFile(filepath.Join(dir, "state.json"))
	if err != nil || json.Unmarshal(data, &st) != nil || !st.Done {
		return nil
	}
	return os.RemoveAll(dir)
}
