package overview

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"
)

// TestGatherAtOnce: the parts are asked side by side. disks.list answers
// only once stacks.list has been asked, which never happens when the parts
// go one after the other.
func TestGatherAtOnce(t *testing.T) {
	stacksAsked := make(chan struct{})
	call := func(ctx context.Context, action string, args, result any) error {
		switch action {
		case "stacks.list":
			close(stacksAsked)
		case "disks.list":
			select {
			case <-stacksAsked:
			case <-time.After(2 * time.Second):
				return errors.New("stacks.list was not asked meanwhile")
			}
		case "pools.list":
			return json.Unmarshal([]byte(`[{"name":"tank"}]`), result)
		case "datasets.list":
			return json.Unmarshal([]byte(`[{"name":"tank","schedule":{"value":"hourly=24","source":"local"}}]`), result)
		case "snapshots.list":
			return json.Unmarshal([]byte(`[{"name":"tank@auto-1","dataset":"tank","snapshot":"auto-1"}]`), result)
		case "system.info":
			return json.Unmarshal([]byte(`{"hostname":"nas"}`), result)
		case "nextcloud.status":
			return json.Unmarshal([]byte(`{"set":false}`), result)
		}
		return nil
	}
	in, err := Gather(context.Background(), call)
	if err != nil || in.DisksErr != nil {
		t.Fatalf("err %v, disks %v", err, in.DisksErr)
	}
	if in.System.Hostname != "nas" || len(in.Pools) != 1 || len(in.Snapshots) != 1 || in.SnapshotStatus == nil || in.Nextcloud != nil {
		t.Errorf("input %+v", in)
	}

	failing := func(ctx context.Context, action string, args, result any) error {
		if action == "system.info" {
			return errors.New("no byonasd")
		}
		return nil
	}
	if _, err := Gather(context.Background(), failing); err == nil {
		t.Error("system.info failing is not an error")
	}
}

// TestGatherSlowPart: a part that does not answer in time counts as
// unknown, and the overview comes without it.
func TestGatherSlowPart(t *testing.T) {
	old := PartTimeout
	PartTimeout = 50 * time.Millisecond
	defer func() { PartTimeout = old }()
	call := func(ctx context.Context, action string, args, result any) error {
		if action == "backup.status" {
			<-ctx.Done()
			return ctx.Err()
		}
		return nil
	}
	start := time.Now()
	in, err := Gather(context.Background(), call)
	if err != nil || in.Backups != nil {
		t.Fatalf("err %v, backups %+v", err, in.Backups)
	}
	if d := time.Since(start); d > time.Second {
		t.Errorf("took %v", d)
	}
}
