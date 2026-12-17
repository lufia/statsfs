package main

import (
	"context"
	"flag"
	"fmt"
	"log"

	"github.com/lufia/statsfs/internal/fusefs"
	"github.com/lufia/statsfs/internal/telemetry"
	"github.com/lufia/statsfs/state"
)

func run() error {
	mountpoint := flag.String("m", "", "mount point")
	flag.Parse()
	if *mountpoint == "" {
		return fmt.Errorf("usage: statsfs -m MOUNTPOINT")
	}

	manager := state.NewManager(telemetry.NewProvider)
	server, err := fusefs.Mount(*mountpoint, fusefs.NewRoot(manager))
	if err != nil {
		return err
	}
	server.Wait()
	return manager.CloseAll(context.Background())
}

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}
