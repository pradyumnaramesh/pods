package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"maps"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"unicode/utf8"
)

const (
	entrySet   = "SET"   // data is "<key> <value>"
	entryBatch = "BATCH" // data is a JSON object of keys and values
)

// KVStore is an in-memory key-value store. Every write is saved to a
// write-ahead log on disk before it is applied. Whenever a log segment fills
// up, the data is saved as a snapshot in the background, and the segments it
// covers are deleted. At startup, the store is rebuilt from the snapshot and
// the entries logged after it.
type KVStore struct {
	writeMu sync.Mutex // held for a whole write, so log and memory agree on order
	log     *WriteAheadLog

	mu   sync.RWMutex // guards data, and isn't held during disk writes
	data map[string]string

	snapshotPath string
	saveSnapshot func(path string, snapshot Snapshot) error // replaced in tests
	saving       atomic.Bool                                // allows one snapshot at a time
	background   sync.WaitGroup
}

// NewKVStore opens the store in dir, which holds its snapshot and its log.
func NewKVStore(dir string, maxSegmentSize int64) (*KVStore, error) {
	snapshotPath := filepath.Join(dir, "snapshot.json")
	snapshot, err := loadSnapshot(snapshotPath)
	if err != nil {
		return nil, err
	}
	// This also syncs dir, so the snapshot's rename is on disk before any of
	// the segments it covers are deleted below.
	wal, err := OpenLog(dir, maxSegmentSize)
	if err != nil {
		return nil, err
	}
	s := &KVStore{
		log:          wal,
		data:         snapshot.Data,
		snapshotPath: snapshotPath,
		saveSnapshot: saveSnapshot,
	}
	if err := s.replayAfter(snapshot.Index); err != nil {
		wal.file.Close()
		return nil, fmt.Errorf("replaying %s after entry %d: %w", dir, snapshot.Index, err)
	}
	return s, nil
}

// replayAfter applies the entries logged after the snapshot at index, then
// deletes segments that a crash kept from being deleted. It fails if any
// entries are missing between the snapshot and the log.
func (s *KVStore) replayAfter(index int) error {
	entries, err := s.log.ReadFrom(index + 1)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		pairs, err := decodeEntry(entry)
		if err != nil {
			return fmt.Errorf("entry %d: %w", entry.Index, err)
		}
		s.apply(pairs)
	}
	return s.log.DeleteUpTo(index)
}

// Set stores one key. Once it returns nil, the write survives a crash and is
// visible to every reader.
func (s *KVStore) Set(key, value string) error {
	if err := validate(key, value); err != nil {
		return err
	}
	s.write(entrySet, key+" "+value, map[string]string{key: value})
	return nil
}

// SetBatch stores all the pairs atomically: after a crash, either all of them
// are there or none. They also become visible to readers at the same moment.
func (s *KVStore) SetBatch(pairs map[string]string) error {
	if len(pairs) == 0 {
		return errors.New("batch must not be empty")
	}
	for key, value := range pairs {
		if err := validate(key, value); err != nil {
			return err
		}
	}
	data, err := json.Marshal(pairs)
	if err != nil {
		return err
	}
	// The whole batch is a single log entry, which is what makes it atomic.
	s.write(entryBatch, string(data), pairs)
	return nil
}

// Get returns the value for key, and whether it was found.
func (s *KVStore) Get(key string) (string, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	value, ok := s.data[key]
	return value, ok
}

// write saves the entry to the log, then applies it to memory. If that fills a
// log segment, it also starts a snapshot.
func (s *KVStore) write(entryType, data string, pairs map[string]string) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	index, filled := s.log.Append(entryType, data)
	s.apply(pairs)
	if filled {
		s.startSnapshot(index)
	}
}

// startSnapshot copies the data, whose last applied entry is index, and saves
// the copy in the background. It does nothing if a snapshot is still being
// saved, since a later one will cover the same entries.
// The caller must hold s.writeMu, which keeps the data at index while copying.
func (s *KVStore) startSnapshot(index int) {
	if !s.saving.CompareAndSwap(false, true) {
		return
	}
	snapshot := Snapshot{Index: index, Data: maps.Clone(s.data)}
	s.background.Go(func() {
		defer s.saving.Store(false)

		// The log still has every entry if this fails, so carry on. The next
		// full segment starts another attempt.
		if err := s.saveSnapshot(s.snapshotPath, snapshot); err != nil {
			log.Printf("saving the snapshot at entry %d: %v", index, err)
			return
		}
		if err := s.log.DeleteUpTo(index); err != nil {
			log.Printf("deleting log segments up to entry %d: %v", index, err)
		}
	})
}

// waitForSnapshot blocks until no snapshot is being saved.
func (s *KVStore) waitForSnapshot() {
	s.writeMu.Lock() // so that no new one starts
	defer s.writeMu.Unlock()
	s.background.Wait()
}

func (s *KVStore) apply(pairs map[string]string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	maps.Copy(s.data, pairs)
}

func validate(key, value string) error {
	if key == "" || strings.ContainsAny(key, " \r\n") {
		return errors.New("key must not be empty or contain spaces or line breaks")
	}
	if strings.ContainsAny(value, "\r\n") {
		return errors.New("value must not contain line breaks")
	}
	// JSON would silently replace invalid text in a batch.
	if !utf8.ValidString(key) || !utf8.ValidString(value) {
		return errors.New("key and value must be valid UTF-8")
	}
	return nil
}

func decodeEntry(entry Entry) (map[string]string, error) {
	switch entry.Type {
	case entrySet:
		key, value, ok := strings.Cut(entry.Data, " ")
		if !ok {
			return nil, fmt.Errorf("invalid SET %q", entry.Data)
		}
		return map[string]string{key: value}, nil
	case entryBatch:
		var pairs map[string]string
		if err := json.Unmarshal([]byte(entry.Data), &pairs); err != nil {
			return nil, fmt.Errorf("invalid BATCH: %w", err)
		}
		return pairs, nil
	default:
		return nil, fmt.Errorf("unknown entry type %q", entry.Type)
	}
}
