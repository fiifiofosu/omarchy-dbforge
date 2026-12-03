package cli

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/fiifiofosu/dbforge/internal/daemon"
	"github.com/fiifiofosu/dbforge/internal/model"
	"github.com/fiifiofosu/dbforge/internal/runtime"
	"github.com/fiifiofosu/dbforge/internal/store"
)

func TestPresetRoundTripAndMismatchPreflight(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	fake := runtime.NewFake()
	mgr := daemon.NewManager(fake, store.New(filepath.Join(dir, "instances.toml")), daemon.Config{
		DataRoot: filepath.Join(dir, "data"),
		Probe:    func(int) error { return nil },
	})
	server := httptest.NewServer(daemon.NewServer(mgr, nil).Handler())
	defer server.Close()
	transport := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", server.Listener.Addr().String())
	}}
	defer transport.CloseIdleConnections()
	client := &Client{http: &http.Client{Transport: transport}}
	path := filepath.Join(dir, "dbforge.toml")
	write := func(content string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	const original = `project = "testapp"
[databases.cache]
engine = "redis:7"
idle_sleep = "15m"
`
	run := func(command string) error {
		t.Helper()
		return cmdProject(ctx, client, command, []string{"--file", path})
	}
	write(original)
	for _, command := range []string{"up", "up", "project-status", "down"} {
		if err := run(command); err != nil {
			t.Fatalf("%s: %v", command, err)
		}
	}
	first, err := mgr.Get("testapp-cache")
	if err != nil || first.Status != model.StatusStopped || first.IdleAfter != 15*time.Minute {
		t.Fatalf("unexpected instance: %+v, %v", first, err)
	}
	write(strings.Replace(original, "redis:7", "redis:8", 1) + "\n[databases.aardvark]\nengine = \"redis:7\"\n")
	if err := run("up"); err == nil || !strings.Contains(err.Error(), "preset requests redis:8") {
		t.Fatalf("expected version mismatch, got %v", err)
	}
	if len(fake.Containers) != 1 {
		t.Fatal("up created a service before detecting a version mismatch")
	}
	write(original)
	if err := run("up"); err != nil {
		t.Fatal(err)
	}
	reused, err := mgr.Get(first.ID)
	if err != nil || reused.Status != model.StatusRunning ||
		reused.ContainerID != first.ContainerID || reused.Port != first.Port || reused.DataDir != first.DataDir {
		t.Fatalf("up failed to reuse the original instance: %+v, %v", reused, err)
	}
	if _, err := client.Create(ctx, daemon.CreateOptions{ID: "other-cache", Ref: "redis:7", Start: true}); err != nil {
		t.Fatal(err)
	}
	write(strings.Replace(original, "testapp", "other", 1))
	if err := run("down"); err == nil || !strings.Contains(err.Error(), "outside project") {
		t.Fatalf("expected a project ownership conflict, got %v", err)
	}
	other, err := mgr.Get("other-cache")
	if err != nil || other.Status != model.StatusRunning {
		t.Fatalf("down affected an unrelated instance: %+v, %v", other, err)
	}
}
