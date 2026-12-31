// Command server runs the whole application from one binary.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"
	_ "time/tzdata"

	"github.com/imranbru99/dorothy-ai-alternative-source-code/internal/app"
	"github.com/imranbru99/dorothy-ai-alternative-source-code/internal/cli"
	"github.com/imranbru99/dorothy-ai-alternative-source-code/internal/platform"
	"github.com/imranbru99/dorothy-ai-alternative-source-code/web"
)

func main() {
	// "server gantry ..." is the runner, so that one file is enough to try everything
	if len(os.Args) > 1 && os.Args[1] == "gantry" {
		self, err := os.Executable()
		if err != nil {
			log.Fatal(err)
		}
		os.Exit(cli.Main(os.Args[2:], []string{self, "gantry", "hold"}, os.Stdout))
	}
	demo := flag.Bool("demo", false, "load demo accounts and sample data into an empty database, and start two practice machines")
	flag.Usage = func() {
		fmt.Fprintf(flag.CommandLine.Output(), "Usage: server [-demo]\n       server gantry help\n\nWithout words after it, the control room starts. Its settings come from the environment; see .env.example.\n\n")
		flag.PrintDefaults()
	}
	flag.Parse()
	if flag.NArg() > 0 {
		fmt.Fprintf(os.Stderr, "server: %q is not understood.\n\n", flag.Arg(0))
		flag.Usage()
		os.Exit(2)
	}
	cfg, err := platform.LoadConfig()
	if err != nil {
		log.Fatal(err)
	}
	cfg.Demo = *demo
	a, err := platform.New(cfg, app.Brand, web.FS)
	if err != nil {
		log.Fatal(err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := app.Setup(ctx, a); err != nil {
		log.Fatal(err)
	}
	if err := a.EnsureAdmin(os.Getenv("ADMIN_EMAIL"), os.Getenv("ADMIN_PASSWORD")); err != nil {
		log.Fatal(err)
	}
	if *demo {
		if err := a.SeedDemo(app.Seed); err != nil {
			log.Fatal(err)
		}
	}
	if *demo {
		done, err := app.StartDemo(a)
		if err != nil {
			log.Fatal(err)
		}
		defer done()
	}
	srv := &http.Server{Addr: cfg.Addr, Handler: a.Handler(), ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute}
	go func() {
		<-ctx.Done()
		c, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if srv.Shutdown(c) != nil {
			_ = srv.Close()
		}
	}()
	slog.Info("listening", "url", cfg.BaseURL)
	if err := srv.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		log.Fatal(err)
	}
	_ = a.DB.Close()
}
