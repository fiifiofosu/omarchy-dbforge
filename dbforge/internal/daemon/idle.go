package daemon

import (
	"context"
	"fmt"
	"time"

	"github.com/fiifiofosu/dbforge/internal/engines"
	"github.com/fiifiofosu/dbforge/internal/model"
	"github.com/fiifiofosu/dbforge/internal/runtime"
)

const minIdleAfter = time.Minute

func ValidateIdleAfter(after time.Duration) error {
	if after != 0 && after < minIdleAfter {
		return fmt.Errorf("idle sleep timeout must be at least %s, or off", minIdleAfter)
	}
	return nil
}

func (m *Manager) SetIdleAfter(ctx context.Context, id string, after time.Duration) error {
	if err := ValidateIdleAfter(after); err != nil {
		return err
	}
	return m.transition(ctx, id, func(inst *model.Instance) error {
		m.setIdleAfter(inst, after)
		return nil
	})
}

func (m *Manager) setIdleAfter(inst *model.Instance, after time.Duration) {
	if inst.IdleAfter != after {
		inst.IdleAfter = after
		m.resetIdle(inst.ID)
	}
}

type idleObservation struct {
	containerID string
	startedAt   time.Time
	after       time.Duration
	since       time.Time
	segments    uint64
}

func (o idleObservation) matches(i model.Instance) bool {
	return i.Status == model.StatusRunning && i.IdleAfter > 0 &&
		o.containerID == i.ContainerID && o.startedAt.Equal(i.StartedAt) && o.after == i.IdleAfter
}

func (m *Manager) resetIdle(id string) {
	m.mu.Lock()
	delete(m.idle, id)
	m.mu.Unlock()
}

type tcpSampler interface {
	TCPActivity(context.Context, string, int) (runtime.TCPActivity, error)
}

func (m *Manager) sleepIdle(ctx context.Context) {
	sampler, ok := m.rt.(tcpSampler)
	if !ok {
		return
	}
	m.mu.Lock()
	var ids []string
	for id, sample := range m.idle {
		if inst := m.instances[id]; inst == nil || !sample.matches(*inst) {
			delete(m.idle, id)
		}
	}
	for id, inst := range m.instances {
		if inst.Status == model.StatusRunning && inst.IdleAfter >= minIdleAfter {
			ids = append(ids, id)
		}
	}
	m.mu.Unlock()
	for _, id := range ids {
		if ctx.Err() != nil {
			return
		}
		m.checkIdle(ctx, sampler, id)
	}
}

func (m *Manager) checkIdle(ctx context.Context, sampler tcpSampler, id string) {
	lock := m.lockFor(id)
	lock.Lock()
	defer lock.Unlock()

	inst, err := m.Get(id)
	if err != nil || inst.Status != model.StatusRunning || inst.IdleAfter < minIdleAfter ||
		inst.ContainerID == "" || !inst.StartedAt.After(time.Unix(0, 0)) {
		return
	}
	engine, err := engines.Get(inst.Engine)
	if err != nil {
		return
	}

	activity, err := sampler.TCPActivity(ctx, inst.ContainerID, engine.ContainerPort)
	if err != nil || activity.Connected || ctx.Err() != nil {
		m.resetIdle(id)
		if err != nil && ctx.Err() == nil {
			m.log.Debug("idle sleep activity unavailable", "id", id, "error", err)
		}
		return
	}

	now := m.clock()
	m.mu.Lock()
	sample := m.idle[id]
	if !sample.matches(inst) || sample.segments != activity.Segments {
		sample = idleObservation{inst.ContainerID, inst.StartedAt, inst.IdleAfter, now, activity.Segments}
		m.idle[id] = sample
	}
	m.mu.Unlock()
	if now.Sub(sample.since) < inst.IdleAfter {
		return
	}

	defer m.mutating()()
	current, err := m.Get(id)
	if err != nil || !sample.matches(current) || ctx.Err() != nil {
		return
	}
	if err := m.stop(ctx, &current, 0); err != nil {
		m.resetIdle(id)
		m.log.Warn("idle sleep failed", "id", id, "error", err)
		return
	}
	current.IdleSleeping = true
	m.mu.Lock()
	m.instances[id] = &current
	m.mu.Unlock()
	if err := m.save(false); err != nil {
		m.log.Warn("idle sleep state could not be saved", "id", id, "error", err)
		return
	}
	m.log.Info("stopped idle instance", "id", id, "idle_after", current.IdleAfter)
}
