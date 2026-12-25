package kv_test

import (
	"fmt"
	"log"
	"os"
	"path/filepath"

	"bnema.dev/libnefer/mux/kv"
)

// The directory of the store is created private, or must already be so. Each
// save rewrites the whole file, so keep a store small.
func Example() {
	dir, err := os.MkdirTemp("", "kv")
	if err != nil {
		log.Fatal(err)
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "settings.kv")

	// Open fails with kv.ErrLocked while another Store has this path open, and
	// with kv.ErrCorrupt on a file it cannot decode, which it leaves as it is.
	store, err := kv.Open(path)
	if err != nil {
		log.Fatal(err)
	}
	if err := store.Set([]byte("theme"), []byte("dark")); err != nil {
		log.Fatal(err)
	}
	// Set and Delete are durable only after Sync or Close.
	// CloseWithoutSync drops the changes made since the last Sync.
	if err := store.Close(); err != nil {
		log.Fatal(err)
	}

	store, err = kv.Open(path)
	if err != nil {
		log.Fatal(err)
	}
	defer store.Close()
	value, ok := store.Get([]byte("theme"))
	fmt.Println(string(value), ok)
	// Output: dark true
}
