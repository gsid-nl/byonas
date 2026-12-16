package main

import (
	"context"
	"errors"
	"log/slog"

	"github.com/gsid-nl/byonas/internal/agent"
)

// On macOS the agent does not install itself as a service yet: pair it,
// and run byonas-agent run.

func install(ctx context.Context, dirs agent.Dirs, args []string) error {
	return errors.New("installing as a service is not there yet on macOS: run byonas-agent pair, then byonas-agent run")
}

func stopAgent(context.Context) error { return nil }

func uninstall(ctx context.Context) error {
	return errors.New("on macOS there is no service to remove yet")
}

func runService(*slog.Logger, agent.Dirs) (bool, error) { return false, nil }

const startHint = "start it with byonas-agent run"
