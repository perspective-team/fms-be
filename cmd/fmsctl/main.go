// Command fmsctl is the operations tool: `fmsctl migrate up|status`.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"time"

	"github.com/perspective-team/fms-be/internal/migrate"
)

const (
	usage          = "pemakaian: fmsctl migrate up|status"
	databaseEnv    = "DATABASE_URL"
	commandTimeout = 5 * time.Minute
)

var errUsage = errors.New(usage)

func main() {
	os.Exit(execute())
}

func execute() int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, commandTimeout)
	defer cancel()
	if err := run(ctx, os.Args[1:], os.Getenv, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "fmsctl:", err)
		return 1
	}
	return 0
}

// run reads only DATABASE_URL, so migrate works without REDIS_URL and the other server settings.
func run(ctx context.Context, args []string, getenv func(string) string, out io.Writer) error {
	if len(args) != 2 || args[0] != "migrate" {
		return errUsage
	}
	if args[1] != "up" && args[1] != "status" {
		return errUsage
	}
	dbURL := getenv(databaseEnv)
	if dbURL == "" {
		return fmt.Errorf("%s belum diisi. Isi di .env (salin dari .env.example) lalu jalankan make migrate", databaseEnv)
	}
	if args[1] == "up" {
		if err := migrate.Up(ctx, dbURL); err != nil {
			return err
		}
		_, _ = fmt.Fprintln(out, "migrasi selesai")
		return nil
	}
	_, err := migrate.Status(ctx, dbURL, out)
	return err
}
