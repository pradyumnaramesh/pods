package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// Snapshot is a copy of the store's data after applying every log entry up to
// and including Index.
type Snapshot struct {
	Index int               `json:"index"`
	Data  map[string]string `json:"data"`
}

// loadSnapshot reads the snapshot at path. If there is none, it returns an
// empty one at index 0, before the first entry.
func loadSnapshot(path string) (Snapshot, error) {
	content, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return Snapshot{Data: make(map[string]string)}, nil
	}
	if err != nil {
		return Snapshot{}, err
	}
	var snapshot Snapshot
	if err := json.Unmarshal(content, &snapshot); err != nil {
		return Snapshot{}, fmt.Errorf("%s: %w", path, err)
	}
	if snapshot.Index < 1 || snapshot.Data == nil {
		return Snapshot{}, fmt.Errorf("%s: index or data is missing", path)
	}
	return snapshot, nil
}

// saveSnapshot replaces the snapshot at path and returns once the new one is
// on disk. After a crash, the file holds either the complete old snapshot or
// the complete new one.
func saveSnapshot(path string, snapshot Snapshot) error {
	content, err := json.Marshal(snapshot)
	if err != nil {
		return err
	}
	tmpPath := path + ".tmp"
	if err := writeAndSync(tmpPath, content); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return err
	}
	// The rename is a change to the folder, so sync that too.
	return syncDir(filepath.Dir(path))
}

func writeAndSync(path string, content []byte) error {
	file, err := os.Create(path)
	if err != nil {
		return err
	}
	defer file.Close()

	if _, err := file.Write(content); err != nil {
		return err
	}
	return file.Sync()
}
