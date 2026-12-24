// Command burntop shows how much is left on AI subscriptions and how much
// pay-as-you-go APIs are costing.
package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/RaulSeganfreddo/burntop/internal/collect"
	"github.com/RaulSeganfreddo/burntop/internal/config"
	"github.com/RaulSeganfreddo/burntop/internal/doctor"
	"github.com/RaulSeganfreddo/burntop/internal/status"
	"github.com/RaulSeganfreddo/burntop/internal/store"
)

const usage = `Usage: burntop <command>

Commands:
  collect  Read every provider that is on and save the values
  status   Show the saved values, without reading them again
  doctor   Try every source and report the outcome, without keys or values
`

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) != 1 {
		fmt.Fprint(stderr, usage)
		return 2
	}
	switch args[0] {
	case "collect", "status", "doctor":
		ok, err := command(context.Background(), args[0], stdout)
		if err != nil {
			fmt.Fprintf(stderr, "burntop: %v\n", err)
		}
		if err != nil || !ok {
			return 1
		}
		return 0
	case "help", "-h", "--help":
		fmt.Fprint(stdout, usage)
		return 0
	default:
		fmt.Fprintf(stderr, "burntop: unknown command %q\n\n%s", args[0], usage)
		return 2
	}
}

// command runs a command that needs the configuration. It returns false if a
// provider could not be read, which the command has already explained.
func command(ctx context.Context, name string, stdout io.Writer) (bool, error) {
	path, err := config.DefaultPath()
	if err != nil {
		return false, err
	}
	cfg, err := config.Load(path)
	if err != nil {
		return false, fmt.Errorf("%s: %w", path, err)
	}
	if name == "doctor" {
		return doctor.Run(ctx, stdout, cfg, doctor.Options{}), nil
	}

	path, err = store.DefaultPath()
	if err != nil {
		return false, err
	}
	st, err := store.Open(ctx, path)
	if err != nil {
		return false, fmt.Errorf("%s: %w", path, err)
	}
	defer st.Close()
	if name == "collect" {
		return collect.Run(ctx, stdout, cfg, st, collect.Options{})
	}
	now := time.Now()
	providers, err := status.Load(ctx, cfg, st, now)
	if err != nil {
		return false, err
	}
	return true, status.Write(stdout, providers, now)
}
