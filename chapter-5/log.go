package main

import (
	"bytes"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Entry is one line of the log: "<index> <timestamp> <type> <data>".
type Entry struct {
	Index int // counts up from 1, across all segments
	Time  time.Time
	Type  string
	Data  string // must not contain line breaks
}

// WriteAheadLog is an append-only log split into files called segments. Each
// one is named after the index of its first entry, such as log_54.log. Only
// the newest segment is written to.
type WriteAheadLog struct {
	dir            string
	maxSegmentSize int64

	mu        sync.Mutex
	starts    []int    // first index of each segment, oldest first
	file      *os.File // the newest segment
	size      int64    // size of the newest segment
	nextIndex int
}

// OpenLog opens the log in dir, creating it if needed. A new segment is started
// once the newest one reaches maxSegmentSize bytes.
func OpenLog(dir string, maxSegmentSize int64) (*WriteAheadLog, error) {
	if maxSegmentSize <= 0 {
		return nil, errors.New("maximum segment size must be positive")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	starts, err := listSegments(dir)
	if err != nil {
		return nil, err
	}
	if len(starts) == 0 {
		starts = []int{1}
	}

	l := &WriteAheadLog{dir: dir, maxSegmentSize: maxSegmentSize, starts: starts}
	newest := l.segmentPath(starts[len(starts)-1])
	l.file, err = os.OpenFile(newest, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return nil, err
	}
	if err := l.recoverNewest(); err != nil {
		l.file.Close()
		return nil, err
	}
	return l, nil
}

// recoverNewest repairs the newest segment and finds where the log ends.
func (l *WriteAheadLog) recoverNewest() error {
	size, err := removePartialLine(l.file.Name())
	if err != nil {
		return err
	}
	l.size = size

	// Changes from a run that crashed before syncing may not be on disk yet,
	// and neither may the folders' records of new and renamed files.
	err = errors.Join(l.file.Sync(), syncDir(l.dir), syncDir(filepath.Dir(l.dir)))
	if err != nil {
		return err
	}

	entries, err := l.readSegments(len(l.starts) - 1)
	if err != nil {
		return err
	}
	l.nextIndex = l.starts[len(l.starts)-1] + len(entries)
	return nil
}

// Append adds an entry to the end of the log and returns its index once it is
// on disk. If the entry fills its segment, a new one is started and filled is
// true. On failure, the state of the log is unknown, so the program stops.
func (l *WriteAheadLog) Append(entryType, data string) (index int, filled bool) {
	l.mu.Lock()
	defer l.mu.Unlock()

	index = l.nextIndex
	timestamp := time.Now().UTC().Format(time.RFC3339Nano)
	n, err := fmt.Fprintf(l.file, "%d %s %s %s\n", index, timestamp, entryType, data)
	if err != nil {
		log.Fatalf("appending to the log: %v", err)
	}
	if err := l.file.Sync(); err != nil {
		log.Fatalf("syncing the log: %v", err)
	}
	l.size += int64(n)
	l.nextIndex++

	if l.size < l.maxSegmentSize {
		return index, false
	}
	if err := l.startSegment(); err != nil {
		log.Fatalf("starting a new log segment: %v", err)
	}
	return index, true
}

// startSegment creates an empty segment for the next entry and switches to it.
func (l *WriteAheadLog) startSegment() error {
	file, err := os.OpenFile(l.segmentPath(l.nextIndex), os.O_APPEND|os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	if err := errors.Join(syncDir(l.dir), l.file.Close()); err != nil {
		return err
	}
	l.file = file
	l.size = 0
	l.starts = append(l.starts, l.nextIndex)
	return nil
}

// ReadFrom returns the entries from index onwards. It opens only the segments
// that can contain them. The result is empty if index is the next entry to be
// written, and it's an error if some of the entries aren't in the log.
func (l *WriteAheadLog) ReadFrom(index int) ([]Entry, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if index < l.starts[0] {
		return nil, fmt.Errorf("entry %d is not in the log, which starts at %d", index, l.starts[0])
	}
	if index > l.nextIndex {
		return nil, fmt.Errorf("entry %d is past the end of the log, whose next entry is %d", index, l.nextIndex)
	}

	// Begin with the last segment that starts at or before index.
	first := len(l.starts) - 1
	for l.starts[first] > index {
		first--
	}
	entries, err := l.readSegments(first)
	if err != nil {
		return nil, err
	}
	return entries[index-l.starts[first]:], nil
}

// DeleteUpTo deletes the segments that hold only entries up to index. Entries
// that share a segment with a later one are kept, and so is the newest segment.
func (l *WriteAheadLog) DeleteUpTo(index int) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	// A segment ends just before the next one starts.
	for len(l.starts) > 1 && l.starts[1]-1 <= index {
		if err := l.deleteOldest(); err != nil {
			return err
		}
	}
	return nil
}

// DeleteOlderThan deletes the segments whose entries are all older than age.
// The newest segment is always kept.
//
// It suits logs whose entries are the data, such as a news feed. KVStore must
// not use it: an old entry may hold the only saved copy of a key.
func (l *WriteAheadLog) DeleteOlderThan(age time.Duration) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	cutoff := time.Now().Add(-age)
	for len(l.starts) > 1 {
		entries, err := l.readSegment(l.starts[0])
		if err != nil {
			return err
		}
		// The last entry is the newest, so it decides for the whole segment.
		if len(entries) > 0 && !entries[len(entries)-1].Time.Before(cutoff) {
			return nil
		}
		if err := l.deleteOldest(); err != nil {
			return err
		}
	}
	return nil
}

func (l *WriteAheadLog) deleteOldest() error {
	if err := os.Remove(l.segmentPath(l.starts[0])); err != nil {
		return err
	}
	l.starts = l.starts[1:]
	// Sync each time, so a crash can't undo an earlier deletion but keep a
	// later one, which would leave a hole in the log.
	return syncDir(l.dir)
}

// readSegments reads all entries from the segment at position first in
// l.starts to the newest, checking that none are missing.
func (l *WriteAheadLog) readSegments(first int) ([]Entry, error) {
	var entries []Entry
	next := l.starts[first]
	for _, start := range l.starts[first:] {
		if start != next {
			return nil, fmt.Errorf("%s: want a segment starting at entry %d, entries are missing", l.segmentPath(start), next)
		}
		segment, err := l.readSegment(start)
		if err != nil {
			return nil, err
		}
		entries = append(entries, segment...)
		next += len(segment)
	}
	return entries, nil
}

func (l *WriteAheadLog) readSegment(start int) ([]Entry, error) {
	path := l.segmentPath(start)
	content, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	entries, err := parseEntries(string(content), start)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return entries, nil
}

func (l *WriteAheadLog) segmentPath(start int) string {
	return filepath.Join(l.dir, segmentName(start))
}

func segmentName(start int) string {
	return fmt.Sprintf("log_%d.log", start)
}

// listSegments returns the first index of each segment in dir, oldest first.
// Other files are ignored.
func listSegments(dir string) ([]int, error) {
	files, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var starts []int
	for _, file := range files {
		number := strings.TrimSuffix(strings.TrimPrefix(file.Name(), "log_"), ".log")
		start, err := strconv.Atoi(number)
		if err == nil && start > 0 && file.Name() == segmentName(start) {
			starts = append(starts, start)
		}
	}
	// Sort by number: by name, log_10 would come before log_4.
	slices.Sort(starts)
	return starts, nil
}

// removePartialLine removes a last line that has no line break, and returns
// the size of what is left. Such a line was cut off by a crash and never
// acknowledged.
func removePartialLine(path string) (int64, error) {
	content, err := os.ReadFile(path)
	if err != nil {
		return 0, err
	}
	size := bytes.LastIndexByte(content, '\n') + 1
	if size < len(content) {
		if err := os.Truncate(path, int64(size)); err != nil {
			return 0, err
		}
	}
	return int64(size), nil
}

// parseEntries parses the contents of a segment whose first index is start.
func parseEntries(content string, start int) ([]Entry, error) {
	var entries []Entry
	for line := range strings.Lines(content) {
		number := len(entries) + 1
		line, complete := strings.CutSuffix(line, "\n")
		fields := strings.SplitN(line, " ", 4)
		if !complete || len(fields) != 4 {
			return nil, fmt.Errorf("line %d: invalid entry %q", number, line)
		}
		want := start + len(entries)
		index, err := strconv.Atoi(fields[0])
		if err != nil || index != want {
			return nil, fmt.Errorf("line %d: index is %q, want %d", number, fields[0], want)
		}
		timestamp, err := time.Parse(time.RFC3339Nano, fields[1])
		if err != nil {
			return nil, fmt.Errorf("line %d: %w", number, err)
		}
		entries = append(entries, Entry{Index: index, Time: timestamp, Type: fields[2], Data: fields[3]})
	}
	return entries, nil
}

func syncDir(path string) error {
	dir, err := os.Open(path)
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}
