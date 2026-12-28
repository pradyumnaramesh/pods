package main

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Entry is one line of the log: "<index> <timestamp> <type> <data>".
type Entry struct {
	Index int // counts up from 1
	Time  time.Time
	Type  string
	Data  string // must not contain line breaks
}

// WriteAheadLog is an append-only file of entries.
// It isn't safe for concurrent use.
type WriteAheadLog struct {
	file      *os.File
	nextIndex int
}

// OpenLog opens the log at path, creating it if needed, and returns it along
// with the entries already saved in it.
func OpenLog(path string) (*WriteAheadLog, []Entry, error) {
	content, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, nil, err
	}

	// A last line without a line break was cut off by a crash. It was never
	// acknowledged, so remove it before anything is appended after it.
	complete := content[:bytes.LastIndexByte(content, '\n')+1]
	if len(complete) < len(content) {
		if err := os.Truncate(path, int64(len(complete))); err != nil {
			return nil, nil, err
		}
	}

	entries, err := parseEntries(string(complete))
	if err != nil {
		return nil, nil, fmt.Errorf("%s: %w", path, err)
	}

	file, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return nil, nil, err
	}
	// Entries from a run that crashed before syncing may not be on disk yet,
	// and neither may the folder's record of a new file.
	if err := errors.Join(file.Sync(), syncDir(filepath.Dir(path))); err != nil {
		file.Close()
		return nil, nil, err
	}
	return &WriteAheadLog{file: file, nextIndex: len(entries) + 1}, entries, nil
}

func parseEntries(content string) ([]Entry, error) {
	var entries []Entry
	for line := range strings.Lines(content) {
		want := len(entries) + 1
		fields := strings.SplitN(strings.TrimSuffix(line, "\n"), " ", 4)
		if len(fields) != 4 {
			return nil, fmt.Errorf("line %d: invalid entry %q", want, line)
		}
		index, err := strconv.Atoi(fields[0])
		if err != nil || index != want {
			return nil, fmt.Errorf("line %d: index is %q, want %d", want, fields[0], want)
		}
		timestamp, err := time.Parse(time.RFC3339Nano, fields[1])
		if err != nil {
			return nil, fmt.Errorf("line %d: %w", want, err)
		}
		entries = append(entries, Entry{Index: index, Time: timestamp, Type: fields[2], Data: fields[3]})
	}
	return entries, nil
}

// Append adds an entry to the end of the log and returns once it is on disk.
// If that fails, the state of the log is unknown, so the program stops.
func (l *WriteAheadLog) Append(entryType, data string) {
	timestamp := time.Now().UTC().Format(time.RFC3339Nano)
	if _, err := fmt.Fprintf(l.file, "%d %s %s %s\n", l.nextIndex, timestamp, entryType, data); err != nil {
		log.Fatalf("appending to the log: %v", err)
	}
	if err := l.file.Sync(); err != nil {
		log.Fatalf("syncing the log: %v", err)
	}
	l.nextIndex++
}

func syncDir(path string) error {
	dir, err := os.Open(path)
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}
