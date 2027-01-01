package main

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func openStore(t *testing.T, dir string, maxSize int64) *KVStore {
	t.Helper()
	s, err := NewKVStore(dir, maxSize)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		s.waitForSnapshot()
		s.log.file.Close()
	})
	return s
}

func set(t *testing.T, s *KVStore, key, value string) {
	t.Helper()
	if err := s.Set(key, value); err != nil {
		t.Fatal(err)
	}
}

func checkData(t *testing.T, s *KVStore, want map[string]string) {
	t.Helper()
	if !maps.Equal(s.data, want) {
		t.Errorf("data is %v, want %v", s.data, want)
	}
}

func saveTestSnapshot(t *testing.T, dir string, index int) {
	t.Helper()
	snapshot := Snapshot{Index: index, Data: map[string]string{"key": fmt.Sprint(index), "old": "kept"}}
	if err := saveSnapshot(filepath.Join(dir, "snapshot.json"), snapshot); err != nil {
		t.Fatal(err)
	}
}

func TestSnapshotReplacesFilledSegments(t *testing.T) {
	dir := t.TempDir()
	s := openStore(t, dir, 60) // every segment fills up after two entries
	for i := range 21 {
		set(t, s, fmt.Sprintf("key%d", i), "value")
		s.waitForSnapshot()
	}
	checkSegments(t, dir, 21)

	snapshot, err := loadSnapshot(s.snapshotPath)
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.Index != 20 || len(snapshot.Data) != 20 {
		t.Errorf("snapshot has index %d and %d keys, want 20 and 20", snapshot.Index, len(snapshot.Data))
	}
	checkData(t, openStore(t, dir, 60), s.data)
}

func TestWritesContinueWhileSaving(t *testing.T) {
	dir := t.TempDir()
	s := openStore(t, dir, 60)
	started, finish := make(chan struct{}), make(chan struct{})
	s.saveSnapshot = func(path string, snapshot Snapshot) error {
		close(started)
		<-finish
		return saveSnapshot(path, snapshot)
	}

	set(t, s, "city", "Chennai")
	set(t, s, "city", "Mumbai") // fills the segment
	<-started
	for range 5 { // would hang if writes waited for the snapshot
		set(t, s, "city", "Delhi")
	}
	close(finish)
	s.waitForSnapshot()

	snapshot, err := loadSnapshot(s.snapshotPath)
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.Index != 2 || snapshot.Data["city"] != "Mumbai" {
		t.Errorf("snapshot is %v, want city Mumbai at index 2", snapshot)
	}
	checkData(t, openStore(t, dir, 60), map[string]string{"city": "Delhi"})
}

func TestFailedSnapshotKeepsTheLog(t *testing.T) {
	dir := t.TempDir()
	s := openStore(t, dir, 60)
	s.saveSnapshot = func(string, Snapshot) error { return errors.New("disk full") }
	for i := range 4 {
		set(t, s, "key", fmt.Sprint(i))
		s.waitForSnapshot()
	}
	checkSegments(t, dir, 1, 3, 5)

	// The next full segment tries again.
	s.saveSnapshot = saveSnapshot
	set(t, s, "key", "4")
	set(t, s, "key", "5")
	s.waitForSnapshot()
	checkSegments(t, dir, 7)
}

// Each case is what a crash can leave behind while the snapshot at entry 53
// replaces the one at entry 3.
func TestRecoveryAfterCrash(t *testing.T) {
	want := map[string]string{"key": "60", "old": "kept"}

	t.Run("writing the temporary file", func(t *testing.T) {
		dir := t.TempDir()
		saveTestSnapshot(t, dir, 3)
		writeSegment(t, dir, 4, 53)
		writeSegment(t, dir, 54, 60)
		tmp := filepath.Join(dir, "snapshot.json.tmp")
		if err := os.WriteFile(tmp, []byte(`{"index":53,"da`), 0o644); err != nil {
			t.Fatal(err)
		}
		checkData(t, openStore(t, dir, 1<<20), want)
		checkSegments(t, dir, 4, 54)
	})
	t.Run("before deleting segments", func(t *testing.T) {
		dir := unevenLog(t)
		saveTestSnapshot(t, dir, 53)
		checkData(t, openStore(t, dir, 1<<20), want)
		checkSegments(t, dir, 54)
	})
	t.Run("while deleting segments", func(t *testing.T) {
		dir := t.TempDir()
		saveTestSnapshot(t, dir, 53)
		writeSegment(t, dir, 4, 53)
		writeSegment(t, dir, 54, 60)
		checkData(t, openStore(t, dir, 1<<20), want)
		checkSegments(t, dir, 54)
	})
}

func TestMissingDataIsDetected(t *testing.T) {
	tests := map[string]func(t *testing.T, dir string){
		"hole between snapshot and log": func(t *testing.T, dir string) {
			saveTestSnapshot(t, dir, 90)
			writeSegment(t, dir, 121, 150)
		},
		"log ends before snapshot": func(t *testing.T, dir string) {
			saveTestSnapshot(t, dir, 90)
			writeSegment(t, dir, 1, 50)
		},
		"snapshot without log": func(t *testing.T, dir string) {
			saveTestSnapshot(t, dir, 90)
		},
		"missing snapshot": func(t *testing.T, dir string) {
			writeSegment(t, dir, 91, 120)
		},
		"damaged snapshot": func(t *testing.T, dir string) {
			writeSegment(t, dir, 1, 50)
			path := filepath.Join(dir, "snapshot.json")
			if err := os.WriteFile(path, []byte(`{"index":`), 0o644); err != nil {
				t.Fatal(err)
			}
		},
	}
	for name, prepare := range tests {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			prepare(t, dir)
			if s, err := NewKVStore(dir, 1<<20); err == nil {
				s.log.file.Close()
				t.Error("opened a store with missing data")
			}
		})
	}
}

func TestConcurrentWritesAndSnapshots(t *testing.T) {
	dir := t.TempDir()
	s := openStore(t, dir, 100)
	var wg sync.WaitGroup
	for writer := range 4 {
		wg.Go(func() {
			own := fmt.Sprintf("own%d", writer)
			for i := range 50 {
				value := fmt.Sprintf("%d-%d", writer, i)
				if err := s.SetBatch(map[string]string{"shared": value, own: value}); err != nil {
					t.Error(err)
				}
				if got, _ := s.Get(own); got != value {
					t.Errorf("read %q after writing %q", got, value)
				}
			}
		})
	}
	wg.Wait()
	s.waitForSnapshot()
	checkData(t, openStore(t, dir, 100), s.data)
}
