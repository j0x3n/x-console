package ai_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/j0x3n/x-console/backend/internal/agent/conn"
	"github.com/j0x3n/x-console/backend/internal/server/modules/ai/api"
	"github.com/j0x3n/x-console/backend/pkg/protocol"
)

// B272: agents.operate_host runs the machine conversation inside the panel's
// own tool call. Stopping the panel reply has to stop that run too.
func TestStoppingThePanelStopsTheMachineRun(t *testing.T) {
	// "all" runs the tool inside the reply; "write" runs it after approval.
	for _, permission := range []string{"all", "write"} {
		t.Run(permission, func(t *testing.T) { stopMachineRun(t, permission) })
	}
}

func stopMachineRun(t *testing.T, permission string) {
	env, llm, providerID := panelEnv(t)
	started, canceled := make(chan struct{}), make(chan struct{})
	hostID := env.Agent("server", []string{protocol.CapExec}, func(c *conn.Client) {
		c.Handle(protocol.MethodExecRun, func(ctx context.Context, _ json.RawMessage) (any, error) {
			close(started)
			select {
			case <-ctx.Done():
				close(canceled)
			case <-time.After(10 * time.Second):
			}
			return nil, ctx.Err()
		})
	})
	env.MustDo("POST", "/ai-agents", map[string]any{"name": "管家", "kind": "builtin",
		"model": fmt.Sprintf("%d:test-model", providerID), "hostIds": []string{hostID}}, nil)
	var c api.Conversation
	env.MustDo("POST", "/ai/conversations", map[string]any{"permission": permission}, &c)
	llm.push(func(w http.ResponseWriter) {
		streamToolArgs(w, "agents__operate_host", map[string]any{"host": hostID, "request": "看看磁盘"})
	}, func(w http.ResponseWriter) {
		streamHostTool(w, "df -h")
	})
	send(t, env, c.Id, "看看磁盘")
	if permission == "write" {
		detail := await(t, env, c.Id, func(d api.ConversationDetail) bool { return !d.Running && len(d.PendingActions) == 1 })
		// The request lasts as long as the tool does.
		approved := make(chan struct{})
		go func() {
			defer close(approved)
			env.Do("POST", fmt.Sprintf("/ai/actions/%d/approve", detail.PendingActions[0].Id), nil, nil)
		}()
		t.Cleanup(func() { <-approved }) // runs before the server closes
	}
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("command not started")
	}
	// Without "running" the panel shows no stop button.
	var detail api.ConversationDetail
	env.MustDo("GET", fmt.Sprintf("/ai/conversations/%d", c.Id), nil, &detail)
	if !detail.Running {
		t.Fatal("the reply does not count as running while its tool runs")
	}
	env.MustDo("POST", fmt.Sprintf("/ai/conversations/%d/stop", c.Id), map[string]any{}, nil)
	select {
	case <-canceled:
	case <-time.After(3 * time.Second):
		t.Fatal("the machine run went on after the panel was stopped")
	}
}
