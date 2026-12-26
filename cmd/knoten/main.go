// Command knoten keeps notes in one local database. Everything it does is in internal/cli.
package main

import (
	"os"

	"github.com/vcoeur/knoten/internal/cli"
)

func main() { os.Exit(cli.Main()) }
