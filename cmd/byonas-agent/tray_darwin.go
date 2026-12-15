package main

import (
	"context"
	"errors"
	"log/slog"

	"github.com/gsid-nl/byonas/internal/agent"
)

// On macOS there is no tray icon yet: fyne.io/systray needs cgo there.

func tray(context.Context, agent.Dirs) error {
	return errors.New("the tray icon is not there yet on macOS: byonas-agent status says how it goes")
}

func ensureTray(*slog.Logger) {}

func removeTray() {}
