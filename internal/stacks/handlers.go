package stacks

import (
	"context"
	"encoding/json"

	"github.com/gsid-nl/byonas/internal/rpc"
)

// StackArgs names a stack.
type StackArgs struct {
	Stack string `json:"stack"`
}

// ActionArgs are the arguments of stacks.action.
type ActionArgs struct {
	Stack  string `json:"stack"`
	Action string `json:"action"` // up, stop, restart, down, update
}

// LogsArgs are the arguments of stacks.logs.
type LogsArgs struct {
	Stack string `json:"stack"`
	Lines int    `json:"lines"`
}

// ComposeArgs are the arguments of stacks.save and stacks.create.
type ComposeArgs struct {
	Stack   string `json:"stack"`
	Content string `json:"content"`
}

// ComposeFile is what stacks.compose returns.
type ComposeFile struct {
	File    string `json:"file"`
	Content string `json:"content"`
}

// Logs is what stacks.logs returns.
type Logs struct {
	Output string `json:"output"`
}

func decode[T any](raw json.RawMessage) (T, error) {
	var v T
	err := rpc.DecodeArgs(raw, &v)
	return v, err
}

// HandleList is stacks.list.
func (m *Manager) HandleList(ctx context.Context, raw json.RawMessage) (any, error) {
	if _, err := decode[struct{}](raw); err != nil {
		return nil, err
	}
	return m.List(ctx)
}

// HandleCheck is stacks.check: it asks the registries about every image in
// use and returns when they answered.
func (m *Manager) HandleCheck(ctx context.Context, raw json.RawMessage) (any, error) {
	if _, err := decode[struct{}](raw); err != nil {
		return nil, err
	}
	return struct{}{}, m.CheckUpdates(ctx)
}

// HandleAction is stacks.action: it starts the job and returns at once.
func (m *Manager) HandleAction(ctx context.Context, raw json.RawMessage) (any, error) {
	a, err := decode[ActionArgs](raw)
	if err != nil {
		return nil, err
	}
	return struct{}{}, m.Start(a.Stack, a.Action)
}

// HandleLogs is stacks.logs.
func (m *Manager) HandleLogs(ctx context.Context, raw json.RawMessage) (any, error) {
	a, err := decode[LogsArgs](raw)
	if err != nil {
		return nil, err
	}
	out, err := m.Logs(ctx, a.Stack, a.Lines)
	return Logs{Output: out}, err
}

// HandleCompose is stacks.compose.
func (m *Manager) HandleCompose(ctx context.Context, raw json.RawMessage) (any, error) {
	a, err := decode[StackArgs](raw)
	if err != nil {
		return nil, err
	}
	file, content, err := m.Compose(a.Stack)
	return ComposeFile{File: file, Content: content}, err
}

// HandleSave is stacks.save.
func (m *Manager) HandleSave(ctx context.Context, raw json.RawMessage) (any, error) {
	a, err := decode[ComposeArgs](raw)
	if err != nil {
		return nil, err
	}
	return struct{}{}, m.Save(ctx, a.Stack, a.Content)
}

// HandleCreate is stacks.create.
func (m *Manager) HandleCreate(ctx context.Context, raw json.RawMessage) (any, error) {
	a, err := decode[ComposeArgs](raw)
	if err != nil {
		return nil, err
	}
	return struct{}{}, m.Create(ctx, a.Stack, a.Content)
}
