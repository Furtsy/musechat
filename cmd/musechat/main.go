package main

import (
	"os"

	"github.com/Furtsy/musechat/internal/cli"
)

func main() {
	os.Exit(cli.Run(os.Args[1:]))
}
