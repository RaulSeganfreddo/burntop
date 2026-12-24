// Command burntop shows how much is left on AI subscriptions and how much
// pay-as-you-go APIs are costing.
package main

import (
	"context"
	"fmt"
	"io"
	"os"

	"github.com/RaulSeganfreddo/burntop/internal/config"
	"github.com/RaulSeganfreddo/burntop/internal/doctor"
)

const usage = `Usage: burntop <command>

Commands:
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
	case "doctor":
		return runDoctor(stdout, stderr)
	case "help", "-h", "--help":
		fmt.Fprint(stdout, usage)
		return 0
	default:
		fmt.Fprintf(stderr, "burntop: unknown command %q\n\n%s", args[0], usage)
		return 2
	}
}

func runDoctor(stdout, stderr io.Writer) int {
	path, err := config.DefaultPath()
	if err != nil {
		fmt.Fprintf(stderr, "burntop: %v\n", err)
		return 1
	}
	cfg, err := config.Load(path)
	if err != nil {
		fmt.Fprintf(stderr, "burntop: %s: %v\n", path, err)
		return 1
	}
	if !doctor.Run(context.Background(), stdout, cfg, doctor.Options{}) {
		return 1
	}
	return 0
}
