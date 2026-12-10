// Command pocketcontext-sites runs the PocketContext Sites single-binary server and CLI.
package main

import (
	"os"

	"github.com/pocketcontext-labs/pocketcontext-sites/internal/client"
)

func main() {
	if handled, code := runDrop(os.Args[1:]); handled {
		os.Exit(code)
	}
	os.Exit(client.Run(os.Args[1:]))
}
