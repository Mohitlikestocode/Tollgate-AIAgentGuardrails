// Command tg is the Tollgate command line tool.
package main

import (
	"os"

	tg "github.com/tollgate/tollgate/cli"
)

func main() { os.Exit(tg.Run(os.Args[1:], tg.DefaultEnv())) }
