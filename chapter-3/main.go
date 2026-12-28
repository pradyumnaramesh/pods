package main

import (
	"fmt"
	"log"
	"os"
	"time"
)

// Usage:
//
//	go run .          write a few keys, then read them back
//	go run . recover  only read the keys rebuilt from the log
func main() {
	recoverOnly := len(os.Args) == 2 && os.Args[1] == "recover"
	if len(os.Args) > 1 && !recoverOnly {
		log.Fatal("usage: go run . [recover]")
	}

	store, err := NewKVStore("log.txt")
	if err != nil {
		log.Fatal(err)
	}

	fmt.Println("rebuilt from the log:")
	printKeys(store)
	if recoverOnly {
		return
	}

	timed("SET city", func() error { return store.Set("city", "Chennai") })
	timed("SET city", func() error { return store.Set("city", "Mumbai") })
	timed("BATCH title, author", func() error {
		return store.SetBatch(map[string]string{
			"title":  "Microservices",
			"author": "Martin",
		})
	})

	fmt.Println("after writing:")
	printKeys(store)
}

func timed(name string, write func() error) {
	start := time.Now()
	if err := write(); err != nil {
		log.Fatal(err)
	}
	fmt.Printf("%s acknowledged in %s\n", name, time.Since(start))
}

func printKeys(store *KVStore) {
	for _, key := range []string{"city", "title", "author"} {
		value, found := store.Get(key)
		fmt.Printf("  %s: value=%q found=%t\n", key, value, found)
	}
}
