package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"

	"simulsys/plugins/oi_coding"
	"simulsys/sdk/go/pluginsdk"
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stderr, nil))

	cfg, err := pluginsdk.ParseConfig(os.Args[1:])
	if err != nil {
		fmt.Fprintf(os.Stderr, "simulsys-plugin-oi-coding: %v\n", err)
		os.Exit(2)
	}
	cfg.Logger = logger

	langs, err := oi_coding.LoadLanguageRegistryFromEnv()
	if err != nil {
		fmt.Fprintf(os.Stderr, "simulsys-plugin-oi-coding: load languages: %v\n", err)
		os.Exit(1)
	}

	var hostClient pluginsdk.HostClient
	if cfg.HostAddr != "" {
		hc, err := pluginsdk.DialHostService(cfg.HostAddr)
		if err != nil {
			fmt.Fprintf(os.Stderr, "simulsys-plugin-oi-coding: dial host service: %v\n", err)
			os.Exit(1)
		}
		defer hc.Close()
		hostClient = hc
	}

	plugin := oi_coding.New(hostClient, oi_coding.WithLanguageRegistry(langs))
	if err := pluginsdk.Run(context.Background(), cfg, plugin); err != nil {
		fmt.Fprintf(os.Stderr, "simulsys-plugin-oi-coding: serve failed: %v\n", err)
		os.Exit(1)
	}
}
