package main

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func openLog(t *testing.T, dir string, maxSize int64) (*WriteAheadLog, []Entry) {
	t.Helper()
	l, err := OpenLog(dir, maxSize)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.file.Close() })
	entries, err := l.ReadFrom(l.starts[0])
	if err != nil {
		t.Fatal(err)
	}
	return l, entries
}

// checkUnreadable checks that the log can't be opened and read in full.
func checkUnreadable(t *testing.T, dir string) {
	t.Helper()
	l, err := OpenLog(dir, 1<<20)
	if err != nil {
		return
	}
	defer l.file.Close()
	if _, err := l.ReadFrom(1); err == nil {
		t.Error("read a log with missing entries")
	}
}

// writeSegment creates a segment holding the entries first to last.
func writeSegment(t *testing.T, dir string, first, last int) {
	t.Helper()
	var content strings.Builder
	for i := first; i <= last; i++ {
		fmt.Fprintf(&content, "%d 2026-12-30T10:00:00Z SET key %d\n", i, i)
	}
	path := filepath.Join(dir, segmentName(first))
	if err := os.WriteFile(path, []byte(content.String()), 0o644); err != nil {
		t.Fatal(err)
	}
}

// unevenLog holds entries 1 to 3, 4 to 53 and 54 to 60.
func unevenLog(t *testing.T) string {
	dir := t.TempDir()
	writeSegment(t, dir, 1, 3)
	writeSegment(t, dir, 4, 53)
	writeSegment(t, dir, 54, 60)
	return dir
}

func checkIndexes(t *testing.T, entries []Entry, first, last int) {
	t.Helper()
	if len(entries) != last-first+1 {
		t.Fatalf("got %d entries, want %d to %d", len(entries), first, last)
	}
	for i, entry := range entries {
		if entry.Index != first+i {
			t.Fatalf("entry %d has index %d, want %d", i, entry.Index, first+i)
		}
	}
}

func checkSegments(t *testing.T, dir string, want ...int) {
	t.Helper()
	got, err := listSegments(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got, want) {
		t.Fatalf("segments start at %v, want %v", got, want)
	}
}

func TestSegmentsAreFilledAndReplayedInOrder(t *testing.T) {
	dir := t.TempDir()
	l, _ := openLog(t, dir, 60) // every segment fills up after two entries
	for i := range 25 {
		l.Append("SET", fmt.Sprintf("key %d", i))
	}
	checkSegments(t, dir, 1, 3, 5, 7, 9, 11, 13, 15, 17, 19, 21, 23, 25)

	reopened, entries := openLog(t, dir, 60)
	checkIndexes(t, entries, 1, 25)
	reopened.Append("SET", "key 25")
	reopened.Append("SET", "key 26")
	checkSegments(t, dir, 1, 3, 5, 7, 9, 11, 13, 15, 17, 19, 21, 23, 25, 27)
}

func TestDeleteUpTo(t *testing.T) {
	tests := []struct {
		index int
		want  []int
	}{
		{0, []int{1, 4, 54}},
		{2, []int{1, 4, 54}},
		{3, []int{4, 54}},
		{40, []int{4, 54}},
		{52, []int{4, 54}},
		{53, []int{54}},
		{1000, []int{54}}, // the newest segment always stays
	}
	for _, test := range tests {
		t.Run(fmt.Sprint(test.index), func(t *testing.T) {
			dir := unevenLog(t)
			l, _ := openLog(t, dir, 1<<20)
			if err := l.DeleteUpTo(test.index); err != nil {
				t.Fatal(err)
			}
			checkSegments(t, dir, test.want...)

			l.Append("SET", "key 61")
			_, entries := openLog(t, dir, 1<<20)
			checkIndexes(t, entries, test.want[0], 61)
		})
	}
}

func TestDeleteOlderThan(t *testing.T) {
	const day = 24 * time.Hour
	tests := []struct {
		name string
		days [][]int // age of each entry, by segment
		want []int
	}{
		{"all recent", [][]int{{3, 2}, {1, 1}, {0}}, []int{1, 3, 5}},
		{"oldest segment expired", [][]int{{10, 9}, {6, 5}, {0}}, []int{3, 5}},
		{"last entry decides", [][]int{{10, 9}, {9, 5}, {0}}, []int{3, 5}},
		{"newest segment always stays", [][]int{{10, 9}, {9, 8}, {8}}, []int{5}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			dir := t.TempDir()
			index := 1
			for _, segment := range test.days {
				start := index
				var content strings.Builder
				for _, days := range segment {
					written := time.Now().Add(-time.Duration(days) * day).UTC()
					fmt.Fprintf(&content, "%d %s SET key value\n", index, written.Format(time.RFC3339Nano))
					index++
				}
				path := filepath.Join(dir, segmentName(start))
				if err := os.WriteFile(path, []byte(content.String()), 0o644); err != nil {
					t.Fatal(err)
				}
			}

			l, _ := openLog(t, dir, 1<<20)
			if err := l.DeleteOlderThan(7 * day); err != nil {
				t.Fatal(err)
			}
			checkSegments(t, dir, test.want...)
			_, entries := openLog(t, dir, 1<<20)
			checkIndexes(t, entries, test.want[0], index-1)
		})
	}
}

func TestReadFrom(t *testing.T) {
	l, _ := openLog(t, unevenLog(t), 1<<20)
	for _, index := range []int{1, 3, 4, 41, 53, 54, 60, 61} {
		entries, err := l.ReadFrom(index)
		if err != nil {
			t.Fatal(err)
		}
		checkIndexes(t, entries, index, 60)
	}
	for _, index := range []int{-1, 0, 62} {
		if _, err := l.ReadFrom(index); err == nil {
			t.Errorf("no error reading from %d", index)
		}
	}

	if err := l.DeleteUpTo(3); err != nil {
		t.Fatal(err)
	}
	if _, err := l.ReadFrom(3); err == nil {
		t.Error("no error reading a deleted entry")
	}
}

func TestReadFromOpensOnlyNeededSegments(t *testing.T) {
	dir := unevenLog(t)
	l, _ := openLog(t, dir, 1<<20)
	// Reading would fail if it opened this segment.
	if err := os.WriteFile(filepath.Join(dir, segmentName(1)), []byte("broken"), 0o644); err != nil {
		t.Fatal(err)
	}
	entries, err := l.ReadFrom(41)
	if err != nil {
		t.Fatal(err)
	}
	checkIndexes(t, entries, 41, 60)
}

func TestMissingEntriesAreDetected(t *testing.T) {
	t.Run("missing segment", func(t *testing.T) {
		dir := unevenLog(t)
		if err := os.Remove(filepath.Join(dir, segmentName(4))); err != nil {
			t.Fatal(err)
		}
		checkUnreadable(t, dir)
	})
	t.Run("older segment cut off", func(t *testing.T) {
		dir := unevenLog(t)
		path := filepath.Join(dir, segmentName(4))
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Truncate(path, info.Size()-1); err != nil {
			t.Fatal(err)
		}
		checkUnreadable(t, dir)
	})
}

// A crash can cut the newest segment off anywhere, including at 0 bytes, just
// after it was created.
func TestNewestSegmentCutOffAnywhere(t *testing.T) {
	source := t.TempDir()
	writeSegment(t, source, 4, 6)
	full, err := os.ReadFile(filepath.Join(source, segmentName(4)))
	if err != nil {
		t.Fatal(err)
	}
	for size := range len(full) + 1 {
		dir := t.TempDir()
		writeSegment(t, dir, 1, 3)
		if err := os.WriteFile(filepath.Join(dir, segmentName(4)), full[:size], 0o644); err != nil {
			t.Fatal(err)
		}
		last := 3 + strings.Count(string(full[:size]), "\n")

		l, entries := openLog(t, dir, 1<<20)
		checkIndexes(t, entries, 1, last)
		l.Append("SET", "key new")
		_, entries = openLog(t, dir, 1<<20)
		checkIndexes(t, entries, 1, last+1)
	}
}
