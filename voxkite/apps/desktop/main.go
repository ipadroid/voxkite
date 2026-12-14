package main

import (
	"context"
	"embed"
	"log"
	"os"
	"os/signal"
	"syscall"

	"github.com/ipadroid/voxkite/apps/desktop/app"
	"github.com/ipadroid/voxkite/apps/desktop/services"
)

//go:embed all:frontend/dist
var frontendAssets embed.FS

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	rt := services.NewRuntimeService(services.RuntimeConfig{})
	desktop, err := app.NewDesktopApp(frontendAssets, rt)
	if err != nil {
		log.Fatalf("init desktop app: %v", err)
	}
	if err := desktop.Run(ctx); err != nil {
		log.Fatalf("run desktop app: %v", err)
	}
}
