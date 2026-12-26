package ai_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/j0x3n/x-console/backend/internal/server/actions"
	"github.com/j0x3n/x-console/backend/internal/server/auth"
	"github.com/j0x3n/x-console/backend/internal/server/contracts"
	"github.com/j0x3n/x-console/backend/internal/server/module"
	"github.com/j0x3n/x-console/backend/internal/server/modules/ai"
	"github.com/j0x3n/x-console/backend/internal/server/modules/ai/api"
	"github.com/j0x3n/x-console/backend/internal/server/modules/ai/llm"
	"github.com/j0x3n/x-console/backend/internal/server/testutil"
)

// countingDecider refuses everything it is asked and counts the asks. With
// always set it reports that the user has allowed everything since.
type countingDecider struct {
	asked  []string
	always bool
}

func (d *countingDecider) ConfirmTool(ctx context.Context, name string, _ json.RawMessage, _ bool) (context.Context, bool, error) {
	d.asked = append(d.asked, name)
	return ctx, false, nil
}
func (d *countingDecider) AskUser(context.Context, contracts.ToolQuestion) (string, error) {
	return "", nil
}
func (d *countingDecider) AutoApproved() bool { return d.always }

func builtinRunner(t *testing.T) (*testutil.Env, contracts.ToolRunner, *llm.Fake, context.Context) {
	t.Helper()
	env := testutil.New(t)
	runner, ok := module.Lookup[contracts.ToolRunner](env.App.Deps.Registry, contracts.ToolRunnerKey)
	if !ok {
		t.Fatal("contracts.ToolRunner not provided")
	}
	fake := llm.NewFake()
	runner.(*ai.Module).SetLLMForTest(fake)
	session := &auth.Session{ID: "ai_agent:1", Username: "agent:1", ViaToken: true, Token: &auth.TokenInfo{Name: "a", Access: "write_delete"}}
	return env, runner, fake, auth.WithSession(context.Background(), session)
}

func toolCall(name, args string) llm.Result {
	return llm.Result{ToolCalls: []llm.ToolCall{{ID: "c", Name: name, Arguments: json.RawMessage(args)}}}
}

// lastTool is the tool result the model got with its latest request.
func lastTool(t *testing.T, fake *llm.Fake) string {
	t.Helper()
	messages := fake.Calls[len(fake.Calls)-1].Messages
	for i := len(messages) - 1; i >= 0; i-- {
		if messages[i].Role == "tool" {
			return messages[i].Content
		}
	}
	t.Fatal("no tool result")
	return ""
}

func TestRunToolsAutoApprove(t *testing.T) {
	env, runner, fake, ctx := builtinRunner(t)
	var ran atomic.Int32
	env.App.Deps.Actions.Register(actions.Action{Name: "test.danger", Title: "危险", Effect: actions.Dangerous,
		Input: actions.Schema(`{"type":"object"}`), Run: func(context.Context, json.RawMessage) (any, error) {
			ran.Add(1)
			return "ok", nil
		}})
	run := func(decider *countingDecider, auto bool, name, args string) {
		t.Helper()
		fake.Queue(toolCall(name, args), nil)
		fake.Queue(llm.Result{Text: "好"}, nil)
		if _, err := runner.RunTools(ctx, contracts.ToolRun{Model: "1:m", Access: "write", Decider: decider, AutoApprove: auto}); err != nil {
			t.Fatal(err)
		}
	}

	d := &countingDecider{}
	run(d, false, "test__danger", `{}`)
	if len(d.asked) != 1 || ran.Load() != 0 {
		t.Fatalf("asks by default: %v ran=%d", d.asked, ran.Load())
	}
	d = &countingDecider{}
	run(d, true, "test__danger", `{}`)
	run(&countingDecider{always: true}, false, "test__danger", `{}`)
	if len(d.asked) != 0 || ran.Load() != 2 {
		t.Fatalf("auto approve: %v ran=%d", d.asked, ran.Load())
	}

	// A command that destroys a machine is still asked about.
	d = &countingDecider{}
	run(d, true, "hosts__exec", `{"host":"nowhere","command":"rm -rf /"}`)
	if len(d.asked) != 1 || d.asked[0] != "hosts.exec" {
		t.Fatalf("destructive command: %v", d.asked)
	}
	d = &countingDecider{}
	run(d, true, "hosts__exec", `{"host":"nowhere","command":"uptime"}`)
	if len(d.asked) != 0 {
		t.Fatalf("ordinary command: %v", d.asked)
	}

	// The access level still filters: a read only agent only reads.
	fake.Queue(toolCall("test__danger", `{}`), nil)
	fake.Queue(llm.Result{Text: "好"}, nil)
	if _, err := runner.RunTools(ctx, contracts.ToolRun{Model: "1:m", Access: "read", Decider: &countingDecider{}, AutoApprove: true}); err != nil {
		t.Fatal(err)
	}
	if ran.Load() != 2 || !strings.Contains(lastTool(t, fake), "不能用") {
		t.Fatalf("read only: ran=%d %s", ran.Load(), lastTool(t, fake))
	}
}

func TestRunToolsRepeatsAndLongResults(t *testing.T) {
	env, runner, fake, ctx := builtinRunner(t)
	var ran atomic.Int32
	long := strings.Repeat("开头", 20000) + "结尾标记"
	env.App.Deps.Actions.Register(actions.Action{Name: "test.long", Title: "长结果", Effect: actions.Read,
		Input: actions.Schema(`{"type":"object"}`), Run: func(context.Context, json.RawMessage) (any, error) {
			ran.Add(1)
			return long, nil
		}})
	for i := 0; i < 6; i++ {
		// The key order does not make it another call.
		args := `{"a":1,"b":2}`
		if i%2 == 1 {
			args = `{"b":2,"a":1}`
		}
		fake.Queue(toolCall("test__long", args), nil)
	}
	fake.Queue(llm.Result{Text: "一直在查同一份数据。"}, nil)
	text, err := runner.RunTools(ctx, contracts.ToolRun{Model: "1:m", Access: "read", System: "系统"})
	if !errors.Is(err, contracts.ErrToolLimit) || text != "一直在查同一份数据。" {
		t.Fatalf("repeats: %q %v", text, err)
	}
	if ran.Load() != 2 || len(fake.Calls) != 7 || len(fake.Calls[6].Tools) != 0 {
		t.Fatalf("ran=%d requests=%d", ran.Load(), len(fake.Calls))
	}
	first := fake.Calls[1].Messages[2].Content
	if len(first) > 32<<10 || !strings.Contains(first, "字节") || !strings.HasSuffix(first, `结尾标记"`) || !strings.HasPrefix(first, `"开头`) {
		t.Fatalf("clipped result: %d bytes", len(first))
	}
	if third := fake.Calls[3].Messages[6].Content; !strings.Contains(third, "没有执行") {
		t.Fatalf("third call: %.200s", third)
	}
}

func TestPanelToolLimitAndRepeats(t *testing.T) {
	env, scripted, providerID := panelEnv(t, withActions)
	agent := map[string]any{"providerId": providerID, "model": "test-model"}
	if status, _ := env.Do("PUT", "/ai/model-settings", map[string]any{"agent": agent, "maxToolTurns": 301}, nil); status != http.StatusBadRequest {
		t.Fatalf("limit too high: %d", status)
	}
	var settings api.AiModelSettings
	env.MustDo("GET", "/ai/model-settings", nil, &settings)
	if *settings.MaxToolTurns != 100 {
		t.Fatalf("default limit: %d", *settings.MaxToolTurns)
	}
	env.MustDo("PUT", "/ai/model-settings", map[string]any{"agent": agent, "maxToolTurns": 10, "defaultPermission": "write"}, &settings)
	if *settings.MaxToolTurns != 10 {
		t.Fatalf("limit: %d", *settings.MaxToolTurns)
	}

	var c api.Conversation
	env.MustDo("POST", "/ai/conversations", map[string]any{}, &c)
	for i := 0; i < 10; i++ {
		scripted.push(func(w http.ResponseWriter) { streamToolArgs(w, "test__read", map[string]any{"page": i}) })
	}
	scripted.push(func(w http.ResponseWriter) { streamText(w, "读了十页，还有剩下的。发继续接着做。") })
	send(t, env, c.Id, "读完所有页")
	detail := await(t, env, c.Id, func(d api.ConversationDetail) bool { return !d.Running && scripted.count() == 11 })
	if _, has := scripted.body(10)["tools"]; has {
		t.Fatal("summary request carries tools")
	}
	raw, _ := json.Marshal(detail.Messages[len(detail.Messages)-1])
	if !strings.Contains(string(raw), "读了十页") {
		t.Fatalf("summary: %s", raw)
	}
	// "继续" starts with a fresh count.
	scripted.push(func(w http.ResponseWriter) { streamToolArgs(w, "test__read", map[string]any{"page": 10}) })
	send(t, env, c.Id, "继续")
	await(t, env, c.Id, func(d api.ConversationDetail) bool { return !d.Running && scripted.count() == 13 })
	if _, has := scripted.body(11)["tools"]; !has {
		t.Fatal("no tools after continue")
	}

	// The same call is not run a third time, also across confirmations.
	env.MustDo("PATCH", fmt.Sprintf("/ai/conversations/%d/settings", c.Id), map[string]any{"permission": "manual"}, nil)
	writes.Store(0)
	for range 3 {
		scripted.push(func(w http.ResponseWriter) { streamToolArgs(w, "test__write", map[string]any{}) })
	}
	send(t, env, c.Id, "写一下")
	for range 2 {
		detail = await(t, env, c.Id, func(d api.ConversationDetail) bool {
			return !d.Running && len(d.PendingActions) > 0 && d.PendingActions[len(d.PendingActions)-1].Status == "pending"
		})
		env.MustDo("POST", fmt.Sprintf("/ai/actions/%d/approve", detail.PendingActions[len(detail.PendingActions)-1].Id), nil, nil)
	}
	detail = await(t, env, c.Id, func(d api.ConversationDetail) bool { return !d.Running && scripted.count() == 17 })
	last := detail.PendingActions[len(detail.PendingActions)-1]
	if writes.Load() != 2 || last.Status != "failed" || !strings.Contains(fmt.Sprint(last.Result), "没有执行") {
		t.Fatalf("third identical write: writes=%d %+v", writes.Load(), last)
	}
}

// A turn with a refused call and one that waits must go on after the approval.
func TestPanelResumesAfterRefusedCallInSameTurn(t *testing.T) {
	env, scripted, _ := panelEnv(t, withActions)
	var c api.Conversation
	env.MustDo("POST", "/ai/conversations", map[string]any{"permission": "manual"}, &c)
	writes.Store(0)
	scripted.push(func(w http.ResponseWriter) {
		w.Header().Set("Content-Type", "text/event-stream")
		calls := []any{}
		for i, name := range []string{"no__such_action", "hosts__exec", "test__write"} {
			calls = append(calls, map[string]any{"index": i, "id": fmt.Sprintf("mixed-%d", i), "type": "function", "function": map[string]any{"name": name, "arguments": "{}"}})
		}
		sendEvent(w, map[string]any{"id": "mixed", "object": "chat.completion.chunk", "created": 1, "model": "test-model",
			"choices": []any{map[string]any{"index": 0, "delta": map[string]any{"tool_calls": calls}}}})
		fmt.Fprint(w, "data: [DONE]\n\n")
	})
	scripted.push(func(w http.ResponseWriter) { streamText(w, "写好了") })
	send(t, env, c.Id, "写一下")
	detail := await(t, env, c.Id, func(d api.ConversationDetail) bool { return !d.Running && len(d.PendingActions) == 3 })
	for _, a := range detail.PendingActions {
		if a.Status == "pending" {
			env.MustDo("POST", fmt.Sprintf("/ai/actions/%d/approve", a.Id), nil, nil)
		}
	}
	await(t, env, c.Id, func(d api.ConversationDetail) bool { return !d.Running && scripted.count() == 2 })
	if writes.Load() != 1 {
		t.Fatalf("writes: %d", writes.Load())
	}
}
