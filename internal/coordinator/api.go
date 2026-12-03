package coordinator

import (
	"encoding/base64"
	"encoding/json"
	"fmt"

	"github.com/swarm-project/swarm/internal/events"
	"github.com/swarm-project/swarm/internal/jobs"
	"github.com/swarm-project/swarm/internal/session"
	"github.com/swarm-project/swarm/internal/tasks"
)

func (c *Coordinator) SessionByCode(code string) (*session.Session, error) {
	return c.sessions.ByCode(code)
}

func (c *Coordinator) SessionByInviteKey(key string) (*session.Session, error) {
	return c.sessions.ByInviteKey(key)
}

func (c *Coordinator) AuthorizeHostByCode(code, token string) (*session.Session, error) {
	s, err := c.sessions.ByCode(code)
	if err != nil {
		return nil, err
	}
	if !s.ValidHostToken(token) {
		return nil, fmt.Errorf("invalid host credential")
	}
	return s, nil
}

func (c *Coordinator) Snapshot(sessionID string) Snapshot { return c.snapshot(sessionID) }

func (c *Coordinator) JobByID(id string) (*jobs.Job, bool) { return c.jobs.Get(id) }

func (c *Coordinator) JobCounts(id string) map[tasks.State]int { return c.tasks.Counts(id) }

func (c *Coordinator) SessionByID(id string) (*session.Session, error) { return c.sessions.ByID(id) }

func (c *Coordinator) JobReport(id string) (json.RawMessage, bool) { return c.metrics.Report(id) }

func (c *Coordinator) JobResults(id string) map[string]json.RawMessage {
	j, ok := c.jobs.Get(id)
	if !ok {
		return nil
	}
	out := make(map[string]json.RawMessage, len(j.Results))
	for taskID, data := range j.Results {
		t, _ := c.tasks.Get(taskID)
		meta := json.RawMessage(`{}`)
		if t != nil {
			b, _ := json.Marshal(map[string]any{
				"specId": t.SpecID, "kind": t.Kind, "workerId": t.WorkerID,
				"checksum": func() uint64 {
					if t.Result != nil {
						return t.Result.Checksum
					}
					return 0
				}(),
				"computeMs": func() float64 {
					if t.Result != nil {
						return t.Result.ComputeMs
					}
					return 0
				}(),
				"params": json.RawMessage(t.Params),
				"bytes":  len(data),
			})
			meta = b
		}
		out[taskID] = mustRaw(map[string]any{
			"data": base64.StdEncoding.EncodeToString(data), "metadata": meta,
		})
	}
	return out
}

func (c *Coordinator) RecentEvents(since uint64, limit int) []events.Event {
	return SortedEvents(c.events.Since(since, limit))
}
