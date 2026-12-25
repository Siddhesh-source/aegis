// Command seki runs one node.
//
//	seki -config FILE           answer until SIGTERM
//	seki -config FILE install   create or upgrade the schema in PostgreSQL
//	seki token                  make a credential for a client
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"go.opentelemetry.io/otel"

	"github.com/Siddhesh-source/seki/internal/node"
	"github.com/Siddhesh-source/seki/internal/service"
	"github.com/Siddhesh-source/seki/internal/storage"
)

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stderr, nil))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, log); err != nil {
		log.Error("stopped", "error", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, log *slog.Logger) error {
	path := flag.String("config", "", "configuration, see docs/OPERATIONS.md")
	flag.Parse()
	if flag.Arg(0) == "token" {
		secret, hash := service.NewToken()
		fmt.Printf("for the client:        %s\nfor the clients file:  {\"sha256\": %q}\n", secret, hash)
		return nil
	}
	if *path == "" {
		return errors.New("needs -config FILE")
	}
	// Trace exporters report through this. The default is plain text on stderr.
	otel.SetErrorHandler(otel.ErrorHandlerFunc(func(err error) { log.Warn("traces", "error", err) }))
	c, err := node.ReadConfig(*path)
	if err != nil {
		return err
	}
	switch flag.Arg(0) {
	case "":
	case "install":
		dsn, err := c.DSN()
		if err != nil {
			return err
		}
		return storage.InstallPostgres(ctx, dsn)
	default:
		return fmt.Errorf("unknown command %q", flag.Arg(0))
	}
	n, err := node.Start(ctx, c, log, nil)
	if err != nil {
		return err
	}
	return errors.Join(n.Wait(ctx), n.Stop())
}
