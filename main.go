package main

import (
	"os"

	dblensmcp "github.com/guosgbin/dblens-mcp/cmd/dblens-mcp"
)

// Version is set at build time by GoReleaser via -ldflags.
var Version = "v0.4.0"

func main() {
	os.Exit(dblensmcp.Run(os.Args[1:], Version))
}
