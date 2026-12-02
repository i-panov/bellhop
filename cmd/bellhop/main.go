// Command bellhop запускает сервер панели управления и его подкоманды.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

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
	command := "serve"
	rest := args
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		command = args[0]
		rest = args[1:]
	}

	switch command {
	case "version":
		if len(rest) == 1 && (rest[0] == "-h" || rest[0] == "--help") {
			return usage(out)
		}
		if len(rest) > 0 {
			return fmt.Errorf("version: %w %q", errUnexpectedArgs, rest)
		}
		if _, err := fmt.Fprintln(out, version.Info()); err != nil {
			return fmt.Errorf("write version: %w", err)
		}
		return nil
	case "serve", "pair":
		envFile, err := parseOptions(command, rest)
		if errors.Is(err, flag.ErrHelp) {
			return usage(out)
		}
		if err != nil {
			return err
		}

		loaded, err := resolveEnvFile(envFile)
		if err != nil {
			return fmt.Errorf("%s: env file: %w", command, err)
		}
		if command == "pair" {
			if envFile == "" && loaded != "" {
				if _, err := fmt.Fprintf(os.Stderr, "bellhop: env file %s\n", loaded); err != nil {
					return fmt.Errorf("write env file notice: %w", err)
				}
			}
			return runPair(ctx, out)
		}
		return runServe(ctx, loaded)
	default:
		return fmt.Errorf("%w %q (want version, serve, pair)", errUnknownCommand, command)
	}
}

// parseOptions разбирает флаги подкоманды и возвращает путь к env-файлу.
func parseOptions(command string, args []string) (string, error) {
	flags := flag.NewFlagSet(command, flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	envFile := flags.String("env-file", "", "read configuration from this file")

	if err := flags.Parse(args); err != nil {
		return "", fmt.Errorf("%s: %w", command, err)
	}

	explicit := false
	flags.Visit(func(option *flag.Flag) {
		if option.Name == "env-file" {
			explicit = true
		}
	})
	if explicit && *envFile == "" {
		return "", fmt.Errorf("%s: %w", command, errEnvFileEmpty)
	}
	if flags.NArg() > 0 {
		return "", fmt.Errorf("%s: %w %q", command, errUnexpectedArgs, flags.Args())
	}

	return *envFile, nil
}

// usage печатает краткую справку по командам и флагам.
func usage(out io.Writer) error {
	const text = `Использование: bellhop [serve|pair] [--env-file PATH]
               bellhop version

Команды:
  serve    запустить панель (по умолчанию)
  pair     напечатать одноразовый QR и ссылку пейринга
  version  напечатать версию

Флаги (serve, pair):
  --env-file PATH  прочитать конфигурацию из PATH; без флага ищется
                   .env рядом с бинарником, затем
                   /etc/bellhop/bellhop.env (первый найденный)
`
	if _, err := fmt.Fprint(out, text); err != nil {
		return fmt.Errorf("write usage: %w", err)
	}
	return nil
}
