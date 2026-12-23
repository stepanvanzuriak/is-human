// is-human estimates how much of each commit was typed by a person, by
// watching how fast files change. Everything it stores lives inside .git.
package main

import (
	"fmt"
	"os"

	ishuman "github.com/stepanvanzuriak/is-human/src"
)

func main() {
	if err := ishuman.Run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "is-human:", err)
		os.Exit(1)
	}
}
