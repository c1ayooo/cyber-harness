package sessionexec

// 4z fork: the control-plane ops face over the live registry. The model's own
// list/kill actions serve the session that spawned the work; this projection
// serves the operator console, so it adds two things the text actions do not
// have — parent-session scoping (a kill must name the session that owns the
// target) and a structured snapshot with start times.

import (
	"fmt"
	"sort"
	"time"

	"github.com/chainreactors/cyber/agent/subagent"
)

// InstanceStatusRunning marks every entry Instances returns: the registry only
// holds live work, and ended instances leave it instead of lingering.
const InstanceStatusRunning = "running"

// InstanceSnapshot is one live subagent as the ops namespace reports it.
type InstanceSnapshot struct {
	SessionID string
	Label     string
	Type      string
	Mode      subagent.Mode
	StartedAt time.Time
	Status    string
}

// Instances lists the live subagents, oldest first. With parent set, only the
// children of that session; an empty parent lists every live instance on the
// node.
func (t *Tool) Instances(parent string) []InstanceSnapshot {
	t.mu.Lock()
	defer t.mu.Unlock()
	instances := make([]InstanceSnapshot, 0, len(t.runs))
	for id, run := range t.runs {
		if parent != "" && run.Config.SessionID != parent {
			continue
		}
		instances = append(instances, InstanceSnapshot{
			SessionID: id,
			Label:     run.Detail.AgentName,
			Type:      run.Detail.AgentType,
			Mode:      run.Mode,
			StartedAt: t.started[id],
			Status:    InstanceStatusRunning,
		})
	}
	sort.Slice(instances, func(i, j int) bool {
		return instances[i].StartedAt.Before(instances[j].StartedAt)
	})
	return instances
}

// StopForSession cancels one live subagent. Parent must name the session that
// spawned the target — an empty parent keeps the model's own uns scoped kill —
// so an operator action on one run cannot end another run's helper.
func (t *Tool) StopForSession(parent, id string) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	run := t.runs[id]
	if run == nil {
		return fmt.Errorf("no running subagent session %q", id)
	}
	if parent != "" && run.Config.SessionID != parent {
		return fmt.Errorf("subagent session %q does not belong to session %q", id, parent)
	}
	run.Cancel()
	return nil
}
