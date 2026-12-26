// Command updates builds, signs and verifies the releases of this repository.
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"time"

	"github.com/tim-riep/invoice-checker-updates/internal/cli"
	"github.com/tim-riep/invoice-checker-updates/internal/fetch"
	"github.com/tim-riep/invoice-checker-updates/internal/github"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	app := &cli.App{
		Now: time.Now, Getenv: os.Getenv, Out: os.Stdout, Err: os.Stderr,
		Fetch: fetch.New(), GitHub: github.New,
	}
	if err := app.Run(ctx, os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "updates:", err)
		os.Exit(1)
	}
}
