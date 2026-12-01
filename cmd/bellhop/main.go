// Command bellhop запускает сервер панели управления и его подкоманды.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"

	"bellhop/internal/version"
)

var (
	// errUnexpectedArgs — команда получила лишние аргументы.
	errUnexpectedArgs = errors.New("unexpected arguments")
	// errUnknownCommand — подкоманда не входит в известный набор.
	errUnknownCommand = errors.New("unknown command")
)

func main() {
	if err := run(context.Background(), os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "bellhop:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, out io.Writer) error {
	cmd := "serve"
	if len(args) > 0 {
		cmd = args[0]
	}

	switch cmd {
	case "version":
		if len(args) > 1 {
			return fmt.Errorf("version: %w %q", errUnexpectedArgs, args[1:])
		}
		if _, err := fmt.Fprintln(out, version.Info()); err != nil {
			return fmt.Errorf("write version: %w", err)
		}
		return nil
	case "serve":
		if len(args) > 1 {
			return fmt.Errorf("serve: %w %q", errUnexpectedArgs, args[1:])
		}
		return runServe(ctx)
	case "pair":
		if len(args) > 1 {
			return fmt.Errorf("pair: %w %q", errUnexpectedArgs, args[1:])
		}
		return runPair(ctx, out)
	default:
		return fmt.Errorf("%w %q (want version, serve, pair)", errUnknownCommand, cmd)
	}
}
