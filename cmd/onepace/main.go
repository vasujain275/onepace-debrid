package main

import (
	"errors"
	"fmt"
	"os"

	"github.com/joho/godotenv"
)

var version = "dev"

const usage = "usage: onepace <serve|scrape|version>"

func main() {
	if err := godotenv.Load(); err != nil && !errors.Is(err, os.ErrNotExist) {
		fmt.Fprintf(os.Stderr, "onepace: failed to load .env: %v\n", err)
		os.Exit(1)
	}

	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, usage)
		os.Exit(1)
	}

	// ponytail: serve and scrape stubs are replaced in Slices 2.3 and 4.1.
	switch os.Args[1] {
	case "version":
		fmt.Printf("onepace %s\n", version)
	case "serve":
		fmt.Fprintln(os.Stderr, "onepace serve: not yet implemented (pending Slice 4.1)")
		os.Exit(1)
	case "scrape":
		fmt.Fprintln(os.Stderr, "onepace scrape: not yet implemented (pending Slice 2.3)")
		os.Exit(1)
	default:
		fmt.Fprintf(os.Stderr, "onepace: unknown command %q\n%s\n", os.Args[1], usage)
		os.Exit(1)
	}
}
