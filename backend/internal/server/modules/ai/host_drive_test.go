package ai_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/j0x3n/x-console/backend/internal/agent/conn"
	agentfiles "github.com/j0x3n/x-console/backend/internal/agent/files"
	"github.com/j0x3n/x-console/backend/internal/server/modules/ai/api"
	"github.com/j0x3n/x-console/backend/pkg/protocol"
)

// B272: the machine agent has tools for the drive, and they follow the
// permission rules of the machine conversation.
func TestHostAgentSavesAFileToTheDrive(t *testing.T) {
	env, llm, _ := panelEnv(t)
	hostID := env.Agent("server", []string{protocol.CapFiles}, func(c *conn.Client) { agentfiles.Register(c) })
	source := filepath.Join(t.TempDir(), "report.txt")
	if err := os.WriteFile(source, []byte("季度报表"), 0o644); err != nil {
		t.Fatal(err)
	}
	var c api.Conversation
	env.MustDo("POST", "/ai/host-agent/"+hostID+"/conversations", map[string]any{}, &c)
	env.MustDo("PUT", fmt.Sprintf("/ai/conversations/%d/permission", c.Id), map[string]any{"mode": "read_auto"}, nil)
	llm.push(func(w http.ResponseWriter) {
		streamToolArgs(w, "host__list_drive", map[string]any{"path": "/", "reason": "看看云盘"})
	}, func(w http.ResponseWriter) {
		streamToolArgs(w, "host__upload_to_drive", map[string]any{"hostPath": source, "driveFolder": "/报表", "reason": "存到云盘"})
	})
	send(t, env, c.Id, "把报表存到云盘的报表文件夹")
	detail := await(t, env, c.Id, func(d api.ConversationDetail) bool { return !d.Running && len(d.PendingActions) == 2 })

	tools := toolNamesOf(llm.body(0))
	for _, name := range []string{"host__list_drive", "host__upload_to_drive", "host__download_from_drive"} {
		if !tools[name] {
			t.Fatalf("%s missing: %v", name, tools)
		}
	}
	if system, _ := json.Marshal(llm.body(0)["messages"]); !strings.Contains(string(system), "两个分开的地方能放文件") {
		t.Fatalf("system prompt: %s", system)
	}
	list, upload := detail.PendingActions[0], detail.PendingActions[1]
	if list.Status != "done" || list.Effect == nil || *list.Effect != "read" {
		t.Fatalf("listing runs by itself: %+v", list)
	}
	if upload.Status != "pending" || upload.Effect == nil || *upload.Effect != "write" {
		t.Fatalf("uploading is a write: %+v", upload)
	}

	env.MustDo("POST", fmt.Sprintf("/ai/actions/%d/approve", upload.Id), map[string]any{}, nil)
	detail = await(t, env, c.Id, func(d api.ConversationDetail) bool { return !d.Running && llm.count() == 3 })
	result, _ := json.Marshal(detail.PendingActions[1].Result)
	if detail.PendingActions[1].Status != "done" || !strings.Contains(string(result), "/报表/report.txt") {
		t.Fatalf("upload: %s %s", detail.PendingActions[1].Status, result)
	}
}
