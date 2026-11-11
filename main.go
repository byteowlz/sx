package main

import "github.com/byteowlz/sx/internal/cli"

// version remains at the module root for -ldflags "-X main.version=...".
var version = "dev"

func main() {
	cli.Run(version)
}
