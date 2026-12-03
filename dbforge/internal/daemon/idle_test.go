package daemon

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/fiifiofosu/dbforge/internal/model"
	"github.com/fiifiofosu/dbforge/internal/runtime"
)

type activityRuntime struct {
	*runtime.Fake
	sample runtime.TCPActivity
	err    error
}

func (r *activityRuntime) TCPActivity(context.Context, string, int) (runtime.TCPActivity, error) {
	return r.sample, r.err
}

func TestIdleSleepRequiresQuietSamplesAndPersistsStop(t *testing.T) {
	ctx := context.Background()
	m, fake := newTestManager(t)
	rt := &activityRuntime{Fake: fake, sample: runtime.TCPActivity{Segments: 100}}
	m.rt = rt
	now := time.Unix(1000, 0)
	m.clock = func() time.Time { return now }
	inst := mustCreate(t, m, "redis:7", "cache")
	fake.Containers[inst.ContainerName()].StartedAt = now
	if err := m.SetIdleAfter(ctx, inst.ID, time.Minute); err != nil {
		t.Fatal(err)
	}
	run := func(elapsed time.Duration, want model.Status) model.Instance {
		t.Helper()
		now = now.Add(elapsed)
		if _, err := m.Reconcile(ctx); err != nil {
			t.Fatal(err)
		}
		m.sleepIdle(ctx)
		inst, err := m.Get("cache")
		if err != nil || inst.Status != want {
			t.Fatalf("got status %s, err %v, want %s", inst.Status, err, want)
		}
		return inst
	}

	run(0, model.StatusRunning) // initial sample
	rt.sample.Connected = true
	run(time.Minute, model.StatusRunning)
	rt.sample.Connected = false
	run(0, model.StatusRunning)
	rt.sample.Segments++ // short client connection between polls
	run(time.Minute, model.StatusRunning)
	rt.err = errors.New("sample unavailable")
	run(time.Minute, model.StatusRunning)
	rt.err = nil
	run(0, model.StatusRunning)
	run(time.Minute-time.Second, model.StatusRunning)
	inst = run(time.Second, model.StatusStopped)
	if !inst.IdleSleeping || inst.Desired != model.DesiredStopped {
		t.Fatalf("idle stop was not recorded: %+v", inst)
	}

	reloaded := NewManager(rt, m.st, m.cfg)
	if _, err := reloaded.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	report, err := reloaded.Restore(ctx)
	if err != nil || len(report.Started) != 0 {
		t.Fatalf("restore woke a sleeping instance: %+v, %v", report, err)
	}
	if err := reloaded.Start(ctx, inst.ID); err != nil {
		t.Fatal(err)
	}
	inst, err = reloaded.Get(inst.ID)
	if err != nil || inst.IdleSleeping || inst.Status != model.StatusRunning || inst.IdleAfter != time.Minute {
		t.Fatalf("manual start did not wake the instance with its policy intact: %+v, %v", inst, err)
	}
	if err := reloaded.SetIdleAfter(ctx, inst.ID, 0); err != nil {
		t.Fatal(err)
	}
	inst, err = reloaded.Get(inst.ID)
	if err != nil || inst.IdleAfter != 0 {
		t.Fatalf("could not disable idle sleep: %+v, %v", inst, err)
	}
}
