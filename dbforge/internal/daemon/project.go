package daemon

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/fiifiofosu/dbforge/internal/model"
)

func ValidateProjectID(project, id string) error {
	if err := validateID(project); err != nil {
		return fmt.Errorf("invalid project name: %w", err)
	}
	service, ok := strings.CutPrefix(id, project+"-")
	if !ok || service == "" {
		return fmt.Errorf("instance ID must be %s-<service>", project)
	}
	return validateID(id)
}

type ProjectAction struct {
	Project   string
	Engine    string
	Version   string
	Start     bool
	IdleAfter *time.Duration // nil preserves an existing instance's policy
}

// SetProjectState verifies ownership under the instance lock. A stale CLI
// preflight must never start or stop an unrelated replacement instance.
func (m *Manager) SetProjectState(ctx context.Context, id string, action ProjectAction) error {
	if err := ValidateProjectID(action.Project, id); err != nil {
		return err
	}
	if action.IdleAfter != nil {
		if err := ValidateIdleAfter(*action.IdleAfter); err != nil {
			return err
		}
	}
	return m.transition(ctx, id, func(inst *model.Instance) error {
		if inst.Project != action.Project {
			return fmt.Errorf("%s is not owned by project %s", id, action.Project)
		}
		if !action.Start {
			if inst.Status != model.StatusMissing {
				return m.stop(ctx, inst, 0)
			}
			inst.Desired = model.DesiredStopped
			inst.Suspended = false
			return nil
		}
		if inst.Engine != action.Engine || inst.Version != action.Version {
			return fmt.Errorf("%s already uses %s:%s, preset requests %s:%s", id,
				inst.Engine, inst.Version, action.Engine, action.Version)
		}
		if inst.Status != model.StatusRunning || inst.Desired != model.DesiredRunning {
			if err := m.start(ctx, inst); err != nil {
				return err
			}
		}
		if action.IdleAfter != nil {
			m.setIdleAfter(inst, *action.IdleAfter)
		}
		return nil
	})
}
