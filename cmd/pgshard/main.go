package main

import (
	"context"
	"flag"
	"log"
	"os"
	"os/signal"
	"syscall"

	"github.com/faranjit/pgshard/internal/audit"
	"github.com/faranjit/pgshard/internal/config"
	"github.com/faranjit/pgshard/internal/policy"
	"github.com/faranjit/pgshard/internal/proxy"
	"github.com/faranjit/pgshard/internal/router"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/exporters/stdout/stdouttrace"
	"go.opentelemetry.io/otel/sdk/trace"
)

func main() {
	path := flag.String("config", "pgshard.yaml", "path to config file")
	flag.Parse()

	cfg, err := config.Load(*path)
	if err != nil {
		log.Fatalf("config: %v", err)
	}

	policy := policy.New(cfg.Agents)
	if policy.Enabled() {
		log.Printf("governance is ON, %d agents configured", len(cfg.Agents))
	} else {
		log.Printf("governance is OFF, all queries allowed")
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	// stop restores the default SIGINT, which exits. The first Ctrl+C
	// drains. A second one kills the process if the drain is stuck.
	go func() {
		<-ctx.Done()
		stop()
	}()

	records := audit.New()
	done := make(chan struct{})
	go func() {
		records.Run()
		close(done)
	}()

	router := router.New(cfg.ShardKey, len(cfg.Shards))
	proxy := proxy.New(cfg, router, policy, records)

	exp, err := stdouttrace.New(stdouttrace.WithPrettyPrint())
	if err != nil {
		log.Fatalf("Failed to create stdout trace exporter: %v", err)
	}

	tp := trace.NewTracerProvider(trace.WithSyncer(exp))
	defer tp.Shutdown(context.Background())
	otel.SetTracerProvider(tp)

	log.Printf("pgshard is listening on %s with %d shards and %d agents", cfg.ListenAddr, len(cfg.Shards), len(cfg.Agents))

	err = proxy.ListenAndServe(ctx)
	records.Close()
	<-done
	if err != nil {
		log.Fatalf("Failed to start pgshard: %v", err)
	}
}
