package main

import (
	"log/slog"
	"os"

	"github.com/turfaa/apotek-mcp/cmd"
)

func main() {
	if err := cmd.Execute(); err != nil {
		slog.Error("Command failed", "error", err)
		os.Exit(1)
	}
}
