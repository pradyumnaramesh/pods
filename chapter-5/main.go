package main

import (
	"fmt"
	"log"
	"os"
)

const (
	dataDir        = "data"
	maxSegmentSize = 120 // bytes, tiny so that the demo fills several segments
)

// Usage:
//
//	go run .          write some keys, then show what is on disk
//	go run . recover  only show what was rebuilt from disk
func main() {
	recoverOnly := len(os.Args) == 2 && os.Args[1] == "recover"
	if len(os.Args) > 1 && !recoverOnly {
		log.Fatal("usage: go run . [recover]")
	}

	store, err := NewKVStore(dataDir, maxSegmentSize)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println("rebuilt from disk:")
	printKeys(store)
	if recoverOnly {
		return
	}

	err = store.SetBatch(map[string]string{"title": "Microservices", "author": "Martin"})
	if err != nil {
		log.Fatal(err)
	}
	for _, city := range []string{"Chennai", "Mumbai", "Delhi", "Pune", "Kochi", "Jaipur", "Surat"} {
		if err := store.Set("city", city); err != nil {
			log.Fatal(err)
		}
	}
	store.waitForSnapshot()

	fmt.Println("after 8 writes:")
	printKeys(store)
	fmt.Println("on disk:")
	files, err := os.ReadDir(dataDir)
	if err != nil {
		log.Fatal(err)
	}
	for _, file := range files {
		fmt.Println(" ", file.Name())
	}
}

func printKeys(store *KVStore) {
	for _, key := range []string{"city", "title", "author"} {
		value, found := store.Get(key)
		fmt.Printf("  %s: value=%q found=%t\n", key, value, found)
	}
}
