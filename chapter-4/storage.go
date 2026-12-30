package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"strings"
	"sync"
	"unicode/utf8"
)

const (
	entrySet   = "SET"   // data is "<key> <value>"
	entryBatch = "BATCH" // data is a JSON object of keys and values
)

// KVStore is an in-memory key-value store. Every write is saved to a
// write-ahead log on disk before it is applied, and the store is rebuilt from
// that log at startup.
type KVStore struct {
	writeMu sync.Mutex // held for a whole write, so log and memory agree on order
	log     *WriteAheadLog

	mu   sync.RWMutex // guards data, and isn't held during disk writes
	data map[string]string
}

// NewKVStore opens the log in logDir and replays all of its entries.
func NewKVStore(logDir string, maxSegmentSize int64) (*KVStore, error) {
	wal, entries, err := OpenLog(logDir, maxSegmentSize)
	if err != nil {
		return nil, err
	}
	s := &KVStore{log: wal, data: make(map[string]string)}
	for _, entry := range entries {
		pairs, err := decodeEntry(entry)
		if err != nil {
			return nil, fmt.Errorf("%s: entry %d: %w", logDir, entry.Index, err)
		}
		s.apply(pairs)
	}
	return s, nil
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

// write saves the entry to the log, then applies it to memory.
func (s *KVStore) write(entryType, data string, pairs map[string]string) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	s.log.Append(entryType, data)
	s.apply(pairs)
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
