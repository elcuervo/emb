package main

import (
	"log"
	"os"
)

// main is the process entrypoint and the sole coverage exclusion: everything
// else lives in run and is exercised by tests.
func main() {
	if err := run(os.Args[1:]); err != nil {
		log.Fatal(err)
	}
}
