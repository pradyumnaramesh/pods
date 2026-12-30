package main

import (
	"fmt"
	"log"
	"os"
)

const (
	logDir         = "wal"
	maxSegmentSize = 120 // bytes, tiny so that the demo fills several segments
)

// Usage:
//
//	go run .          write some keys, then show the log
//	go run . recover  only show what was rebuilt from the log
func main() {
	recoverOnly := len(os.Args) == 2 && os.Args[1] == "recover"
	if len(os.Args) > 1 && !recoverOnly {
		log.Fatal("usage: go run . [recover]")
	}

	store, err := NewKVStore(logDir, maxSegmentSize)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println("rebuilt from the log:")
	printKeys(store)
	if recoverOnly {
		return
	}

	for _, city := range []string{"Chennai", "Mumbai", "Delhi", "Pune", "Kochi", "Jaipur", "Surat"} {
		if err := store.Set("city", city); err != nil {
			log.Fatal(err)
		}
	}
	err = store.SetBatch(map[string]string{"title": "Microservices", "author": "Martin"})
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println("after 8 writes:")
	printKeys(store)

	starts, err := listSegments(logDir)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println("segments:")
	for _, start := range starts {
		fmt.Println(" ", segmentName(start))
	}

	// What a second server would ask for if it had everything but the last 3.
	from := store.log.nextIndex - 3
	entries, err := store.log.ReadFrom(from)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Printf("entries from %d:\n", from)
	for _, entry := range entries {
		fmt.Printf("  %d %s %s\n", entry.Index, entry.Type, entry.Data)
	}
}

func printKeys(store *KVStore) {
	for _, key := range []string{"city", "title", "author"} {
		value, found := store.Get(key)
		fmt.Printf("  %s: value=%q found=%t\n", key, value, found)
	}
}
