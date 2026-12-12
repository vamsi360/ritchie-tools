package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/vamsi360/ritchie-tools/ritchie-ls/internal/server"
)

func main() {
	var (
		showVersion = flag.Bool("version", false, "print ritchie-ls version and exit")
		ritchieBin  = flag.String("ritchie-bin", "ritchie", "path to the ritchie compiler binary")
		debugMode   = flag.Bool("debug", false, "pass --debug to ritchie compiler checks")
		inlayHints  = flag.Bool("inlay-hints", true, "enable Ritchie concurrency inlay hints")
		logFile     = flag.String("log", "", "optional path to write debug logs")
		_           = flag.Bool("stdio", true, "communicate over stdio (default)")
	)
	flag.Parse()

	if *showVersion {
		fmt.Printf("ritchie-ls %s\n", server.ServerVersion)
		return
	}

	var logWriter io.Writer = io.Discard
	if *logFile != "" {
		f, err := os.OpenFile(*logFile, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		if err != nil {
			fmt.Fprintf(os.Stderr, "ritchie-ls: failed to open log file: %v\n", err)
			os.Exit(1)
		}
		defer f.Close()
		logWriter = f
	}

	srv := server.New(os.Stdin, os.Stdout, server.Options{
		RitchieBin: *ritchieBin,
		Debug:      *debugMode,
		InlayHints: *inlayHints,
		LogWriter:  logWriter,
	})

	if err := srv.Serve(context.Background()); err != nil {
		fmt.Fprintf(os.Stderr, "ritchie-ls: %v\n", err)
		os.Exit(1)
	}
}
