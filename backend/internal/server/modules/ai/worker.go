package ai

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/j0x3n/x-console/backend/internal/server/actions"
	"github.com/j0x3n/x-console/backend/internal/server/audit"
	"github.com/j0x3n/x-console/backend/internal/server/auth"
	"github.com/j0x3n/x-console/backend/internal/server/contracts"
	"github.com/j0x3n/x-console/backend/internal/server/httpx"
	"github.com/j0x3n/x-console/backend/internal/server/modules/ai/api"
	"github.com/j0x3n/x-console/backend/internal/server/modules/ai/hostagent"
	"github.com/j0x3n/x-console/backend/internal/server/modules/ai/llm"
	"github.com/j0x3n/x-console/backend/pkg/protocol"
)

const systemPrompt = `你是 X Console 助手。用户是这个面板的唯一主人。可用工具由面板提供。
先读现有数据再改，避免重复创建。可直接执行读取、新建和修改。删除和高危操作按面板确认流程处理。
排期按用户时区从今天开始，跳过周末，除非用户另有要求。完成后用简短中文列出改动，并附面板内路径。
` + toolRules

func (m *Module) tools(ctx context.Context) []llm.Tool {
	all := m.d.Actions.List(ctx)
	out := make([]llm.Tool, 0, len(all))
	for _, a := range all {
		if !json.Valid(a.Input) || panelHostActions[a.Name] {
			continue
		}
		out = append(out, llm.Tool{Name: strings.ReplaceAll(a.Name, ".", "__"), Description: a.Description, Parameters: a.Input})
	}
	return out
}
func (m *Module) history(ctx context.Context, id int64) ([]llm.Message, error) {
	rows, err := m.d.DB.QueryContext(ctx, "SELECT role,content FROM ai_messages WHERE conversation_id=? ORDER BY seq", id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []llm.Message{}
	for rows.Next() {
		var role, content string
		if err = rows.Scan(&role, &content); err != nil {
			return nil, err
		}
		var blocks []map[string]any
		if err = json.Unmarshal([]byte(content), &blocks); err != nil {
			return nil, err
		}
		msg := llm.Message{Role: role}
		for _, block := range blocks {
			switch block["type"] {
			case "image", "file":
				m.addAttachment(ctx, &msg, block)
			case "text":
				if value, ok := block["text"].(string); ok {
					msg.Content += value + "\n"
				}
			case "tool_use":
				input, _ := json.Marshal(block["input"])
				msg.ToolCalls = append(msg.ToolCalls, llm.ToolCall{ID: stringValue(block["id"]), Name: stringValue(block["name"]), Arguments: input})
			case "tool_calls":
				for _, value := range listValue(block["calls"]) {
					call := mapValue(value)
					input, _ := json.Marshal(call["arguments"])
					msg.ToolCalls = append(msg.ToolCalls, llm.ToolCall{ID: stringValue(call["id"]), Name: stringValue(call["name"]), Arguments: input})
				}
			case "tool_result":
				value := block["content"]
				content := stringValue(value)
				if content == "" {
					raw, _ := json.Marshal(value)
					content = string(raw)
				}
				out = append(out, llm.Message{Role: "tool", ToolCallID: stringValue(block["tool_use_id"]), Content: clipToolResult(content)})
			}
		}
		if msg.Content != "" || len(msg.ToolCalls) > 0 {
			out = append(out, msg)
		}
	}
	return out, rows.Err()
}
func stringValue(v any) string      { value, _ := v.(string); return value }
func listValue(v any) []any         { value, _ := v.([]any); return value }
func mapValue(v any) map[string]any { value, _ := v.(map[string]any); return value }

// system is the fixed system prompt. It must stay the same from call to
// call: providers cache the longest unchanged prefix (tools, system prompt,
// history), and anything that changes here makes every later token uncached.
// Changing facts such as the time go into turnContext instead.
func (m *Module) system(context.Context) string {
	return systemPrompt + "\n" + fmt.Sprintf("时区：%s。每条用户消息后面附有发送时的时间等情况。", m.d.Config.Location)
}

// panelSystem 把记忆放在固定规则末尾，避免每轮历史重复保存。
func (m *Module) panelSystem(ctx context.Context) string {
	out := m.system(ctx)
	if !m.memoryEnabled(ctx) {
		return out
	}
	out += "\n\n" + memoryRules
	if mem := m.Prompt(ctx); mem != "" {
		out += "\n\n" + mem
	}
	return out
}

// turnContext is saved with each user message as a hidden block, so the
// history never changes afterwards and stays cacheable.
func (m *Module) turnContext(ctx context.Context, hostID *string) string {
	devices, _ := m.d.Agents.List(ctx)
	text := fmt.Sprintf("当前时间：%s。已连接设备：%d。", time.Now().In(m.d.Config.Location).Format(time.RFC3339), len(devices))
	if hostID != nil {
		text += m.hostState(ctx, *hostID)
	}
	return text
}
func (m *Module) run(ctx context.Context, id int64, session *auth.Session, state *generation) {
	defer func() {
		m.mu.Lock()
		if m.running[id] == state {
			delete(m.running, id)
		}
		m.mu.Unlock()
		m.d.Bus.Publish("ai.message_done", map[string]any{"conversationId": id})
	}()
	if session != nil {
		ctx = auth.WithSession(ctx, session)
	}
	visible := ctx
	ctx = auth.WithoutVault(ctx)
	err := m.generate(ctx, visible, id)
	if err != nil && !errors.Is(err, context.Canceled) {
		m.d.Log.Error("ai generation failed", "conversation", id, "err", err)
		m.d.Bus.Publish("ai.error", map[string]any{"conversationId": id, "message": err.Error()})
	}
}
func (m *Module) generate(ctx, visible context.Context, id int64) error {
	row, err := m.q.GetConversation(ctx, id)
	if err != nil {
		return err
	}
	hostID := row.HostID
	// B60: the conversation's own model and effort.
	ctx, visible = convContext(ctx, row), convContext(visible, row)
	perm := panelPermission(row)
	prompt, tools := m.panelSystem(ctx), m.tools(visible)
	ctx = contracts.WithAIUsage(ctx, "assistant", strconv.FormatInt(id, 10))
	if hostID != nil {
		prompt, tools = m.hostSystem(ctx, *hostID), hostagent.Tools()
		ctx = contracts.WithAIUsage(ctx, "host_agent", strconv.FormatInt(id, 10))
	}
	limit, err := m.maxToolTurns(ctx)
	if err != nil {
		return err
	}
	past, err := m.history(ctx, id)
	if err != nil {
		return err
	}
	guard := &toolGuard{limit: limit}
	guard.replay(past)
	for {
		history, err := m.history(ctx, id)
		if err != nil {
			return err
		}
		if guard.done() {
			return m.wrapUp(ctx, id, prompt, history)
		}
		message, err := m.streamReply(ctx, id, llm.Request{Purpose: "agent", CacheKey: cacheKey(ctx, "agent"), System: prompt, Messages: history, Tools: tools})
		if err != nil {
			return err
		}
		blocks := []map[string]any{}
		if message.Text != "" {
			blocks = append(blocks, map[string]any{"type": "text", "text": message.Text})
		}
		if message.Truncated {
			// The arguments of a cut-off tool call are incomplete; running it
			// could do the wrong thing. Keep the text and stop here.
			note := "（回复达到长度上限，后面被截断了）"
			if len(message.ToolCalls) > 0 {
				note = "（回复达到长度上限被截断，里面的动作没有执行。可以让助手分几步做。）"
			}
			blocks = append(blocks, map[string]any{"type": "text", "text": note})
			return m.saveMessage(ctx, id, "assistant", blocks)
		}
		for _, call := range message.ToolCalls {
			var input any
			if json.Unmarshal(call.Arguments, &input) != nil {
				input = map[string]any{}
			}
			blocks = append(blocks, map[string]any{"type": "tool_use", "id": call.ID, "name": call.Name, "input": input})
		}
		if err = m.saveMessage(ctx, id, "assistant", blocks); err != nil {
			return err
		}
		if len(message.ToolCalls) > 0 {
			guard.turns++
		}
		results := []map[string]any{}
		pending := false
		// refuse answers a call without running it. It is recorded like any
		// result: a turn that also waits for a confirmation is resumed from
		// these rows, and would wait for ever if one were missing.
		refuse := func(use llm.ToolCall, reason string) error {
			var effects []hostagent.Effect
			if hostID != nil {
				effects = []hostagent.Effect{hostagent.Classify(use.Name, use.Arguments)}
			}
			_, err := m.recordAction(ctx, id, use.ID, strings.ReplaceAll(use.Name, "__", "."), use.Arguments, "failed", reason, effects...)
			results = append(results, toolResult(use.ID, reason, true))
			return err
		}
		for _, use := range message.ToolCalls {
			if guard.call(use.Name, use.Arguments) {
				if err := refuse(use, repeatedCall); err != nil {
					return err
				}
				continue
			}
			if hostID != nil {
				input := use.Arguments
				if len(input) == 0 {
					input = []byte("{}")
				}
				if !strings.HasPrefix(use.Name, "host__") {
					if err := refuse(use, "机器会话只能使用机器工具"); err != nil {
						return err
					}
					continue
				}
				effect := hostagent.Classify(use.Name, input)
				mode, err := m.permission(ctx, id)
				if err != nil {
					return err
				}
				confirm := effect == hostagent.Dangerous || mode == api.Confirm || mode == api.ReadAuto && effect != hostagent.Read
				name := strings.ReplaceAll(use.Name, "__", ".")
				if confirm {
					p, err := m.recordAction(ctx, id, use.ID, name, input, "pending", nil, effect)
					if err != nil {
						return err
					}
					m.d.Bus.Publish("ai.action_pending", map[string]any{"conversationId": id, "action": p})
					pending = true
					continue
				}
				result, runErr := m.runHostAction(ctx, *hostID, use.Name, input)
				if ctx.Err() != nil {
					stopped := "用户已停止生成"
					_, _ = m.recordAction(context.WithoutCancel(ctx), id, use.ID, name, input, "rejected", stopped, effect)
					_ = m.saveMessage(context.WithoutCancel(ctx), id, "user", []map[string]any{toolResult(use.ID, stopped, true)})
					return ctx.Err()
				}
				state := "done"
				if runErr != nil {
					state, result = "failed", runErr.Error()
				}
				if _, err := m.recordAction(ctx, id, use.ID, name, input, state, result, effect); err != nil {
					return err
				}
				results = append(results, toolResult(use.ID, result, runErr != nil))
				continue
			}
			name := strings.ReplaceAll(use.Name, "__", ".")
			action, found := m.d.Actions.Get(visible, name)
			input := use.Arguments
			if len(input) == 0 {
				input = []byte("{}")
			}
			if !found {
				if err := refuse(use, "未知动作"); err != nil {
					return err
				}
				continue
			}
			if panelHostActions[name] {
				// B60: machines only through a bound agent.
				if err := refuse(use, "面板 AI 不能直接操作机器，用 agents__operate_host 交给绑定了这台机器的 Agent"); err != nil {
					return err
				}
				continue
			}
			confirm := panelConfirm(perm, action, name)
			if confirm {
				p, err := m.recordAction(ctx, id, use.ID, name, input, "pending", nil)
				if err != nil {
					return err
				}
				m.d.Bus.Publish("ai.action_pending", map[string]any{"conversationId": id, "action": p})
				pending = true
				continue
			}
			result, err := m.runAction(withPanel(ctx, id, perm), action, input)
			state := "done"
			if err != nil {
				state = "failed"
				result = err.Error()
			}
			if _, e := m.recordAction(ctx, id, use.ID, name, input, state, result); e != nil {
				return e
			}
			results = append(results, toolResult(use.ID, result, err != nil))
		}
		if pending {
			return nil
		}
		if len(results) == 0 {
			return nil
		}
		if err = m.saveMessage(ctx, id, "user", results); err != nil {
			return err
		}
	}
}

// streamReply makes one model request and sends the text on as it arrives.
func (m *Module) streamReply(ctx context.Context, id int64, req llm.Request) (llm.Result, error) {
	stream, err := m.llm.Stream(ctx, req)
	if err != nil {
		return llm.Result{}, err
	}
	defer stream.Close()
	for stream.Next() {
		if delta := stream.Current().Text; delta != "" {
			m.d.Bus.Publish("ai.delta", map[string]any{"conversationId": id, "text": delta})
		}
	}
	if err := stream.Err(); err != nil {
		return llm.Result{}, err
	}
	return stream.Result(), ctx.Err()
}

// wrapUp ends a reply that reached the tool limit (B269): one more request
// without tools, saying what is done and what is left.
func (m *Module) wrapUp(ctx context.Context, id int64, system string, history []llm.Message) error {
	history = append(history, llm.Message{Role: "user", Content: wrapUpPrompt + "最后告诉用户发“继续”可以接着做。"})
	message, err := m.streamReply(ctx, id, llm.Request{Purpose: "agent", CacheKey: cacheKey(ctx, "agent"), System: system, Messages: history})
	if err != nil {
		return err
	}
	text := strings.TrimSpace(message.Text)
	if text == "" {
		text = "工具调用已经停止，任务还没做完。发“继续”可以接着做。"
	}
	return m.saveMessage(ctx, id, "assistant", []map[string]any{{"type": "text", "text": text}})
}
func toolResult(id string, result any, isError bool) map[string]any {
	content := result
	if _, ok := result.(string); !ok {
		raw, _ := json.Marshal(result)
		content = string(raw)
	}
	return map[string]any{"type": "tool_result", "tool_use_id": id, "content": content, "is_error": isError}
}
func (m *Module) runAction(ctx context.Context, a actions.Action, input json.RawMessage) (any, error) {
	return a.Run(auth.WithoutVault(ctx), input)
}
func (m *Module) recordAction(ctx context.Context, conversationID int64, toolID, name string, input json.RawMessage, status string, result any, effects ...hostagent.Effect) (api.PendingAction, error) {
	if len(input) == 0 {
		input = []byte("{}")
	}
	raw, _ := json.Marshal(result)
	var effect any
	if len(effects) > 0 {
		effect = string(effects[0])
	}
	var id int64
	err := m.d.DB.QueryRowContext(ctx, "INSERT INTO ai_pending_actions(conversation_id,tool_use_id,action,input,status,result,effect) VALUES(?,?,?,?,?,?,?) RETURNING id", conversationID, toolID, name, string(input), status, string(raw), effect).Scan(&id)
	if err != nil {
		return api.PendingAction{}, err
	}
	if status == "pending" {
		m.d.Bus.Publish("ai_agent.decision", map[string]any{"id": fmt.Sprintf("action:%d", id)})
	}
	var in map[string]any
	_ = json.Unmarshal(input, &in)
	p := api.PendingAction{Id: id, ConversationId: conversationID, ToolUseId: toolID, Action: name, Input: in, Status: api.PendingActionStatus(status), Result: result}
	if len(effects) > 0 {
		value := api.PendingActionEffect(effects[0])
		p.Effect = &value
	}
	return p, nil
}

func (m *Module) runHostAction(ctx context.Context, hostID, name string, input json.RawMessage) (any, error) {
	start := time.Now()
	result, err := (hostagent.Runner{Deps: m.d, HostID: hostID}).Run(ctx, name, input)
	var args map[string]any
	_ = json.Unmarshal(input, &args)
	detail := map[string]any{"tool": name, "durationMs": time.Since(start).Milliseconds()}
	for _, key := range []string{"command", "path", "name", "id", "action", "hostPath", "driveFolder", "drivePath"} {
		if value, ok := args[key].(string); ok {
			detail[key] = value
		}
	}
	switch out := result.(type) {
	case protocol.ExecResult:
		detail["exitCode"] = out.ExitCode
		detail["durationMs"] = out.DurationMs
	case contracts.ExecResult:
		detail["exitCode"] = out.ExitCode
	}
	m.d.Audit.Record(audit.WithActor(ctx, "ai:host-agent"), "ai.host_agent.exec", hostID, detail, err)
	return result, err
}
func (m *Module) decide(w http.ResponseWriter, r *http.Request, actionID int64, approve bool) {
	if m.fail(w, r, m.AnswerAssistantDecision(r.Context(), actionID, approve)) {
		return
	}
	httpx.NoContent(w)
}

// AnswerAssistantDecision shares the authenticated confirmation flow with
// the Today page, including host locks and conversation continuation.
func (m *Module) AnswerAssistantDecision(ctx context.Context, actionID int64, approve bool) error {
	var conversationID int64
	var toolID, name, input, status string
	var hostID, effect sql.NullString
	err := m.d.DB.QueryRowContext(ctx, "SELECT p.conversation_id,p.tool_use_id,p.action,p.input,p.status,c.host_id,p.effect FROM ai_pending_actions p JOIN ai_conversations c ON c.id=p.conversation_id WHERE p.id=?", actionID).Scan(&conversationID, &toolID, &name, &input, &status, &hostID, &effect)
	if err = notFound(err); err != nil {
		return err
	}
	if status != "pending" {
		return httpx.ErrConflict
	}
	hostAction := hostID.Valid && strings.HasPrefix(name, "host.")
	a, found := m.d.Actions.Get(ctx, name)
	if !hostAction && !found {
		return httpx.ErrNotFound
	}
	if approve && (hostAction && effect.String == string(hostagent.Dangerous) || !hostAction && a.Effect == actions.Dangerous) {
		if err := auth.RequireElevated(ctx); err != nil {
			return err
		}
	}
	workCtx := context.WithoutCancel(ctx)
	state := "rejected"
	if approve {
		state = "approved"
	}
	updated, e := m.d.DB.ExecContext(workCtx, "UPDATE ai_pending_actions SET status=? WHERE id=? AND status='pending'", state, actionID)
	if e != nil {
		return e
	}
	n, _ := updated.RowsAffected()
	if n == 0 {
		return httpx.ErrConflict
	}
	// Approved actions of one conversation run one at a time. Otherwise a
	// second host command replaces the first in m.running and the first one
	// cancels it when it finishes.
	unlock := m.lockActions(conversationID)
	defer unlock()
	if approve {
		var current string
		if err := m.d.DB.QueryRowContext(workCtx, "SELECT status FROM ai_pending_actions WHERE id=?", actionID).Scan(&current); err != nil {
			return err
		}
		if current != state { // the reply was stopped while this one waited
			return nil
		}
	}
	result := any("用户拒绝了")
	next := "rejected"
	release := func() {}
	if approve {
		// A tool that can take long counts as running, so it can be stopped (B272).
		if hostAction || longActions[name] {
			var cancel context.CancelFunc
			workCtx, cancel = context.WithCancel(workCtx)
			own := &generation{cancel: cancel}
			m.mu.Lock()
			m.running[conversationID] = own
			m.mu.Unlock()
			release = func() {
				m.mu.Lock()
				if m.running[conversationID] == own {
					delete(m.running, conversationID)
				}
				m.mu.Unlock()
				own.cancel()
			}
			defer release()
			m.d.Bus.Publish("ai.message_started", map[string]any{"conversationId": conversationID})
		}
		if hostAction {
			result, err = m.runHostAction(workCtx, hostID.String, strings.ReplaceAll(name, ".", "__"), json.RawMessage(input))
		} else {
			perm := permManual
			if row, err := m.q.GetConversation(workCtx, conversationID); err == nil {
				perm = panelPermission(row)
			}
			result, err = m.runAction(withPanel(workCtx, conversationID, perm), a, json.RawMessage(input))
		}
		if workCtx.Err() != nil {
			return nil // stopped; StopAiReply records it
		}
		next = "done"
		if err != nil {
			result = err.Error()
			next = "failed"
		}
	}
	raw, _ := json.Marshal(result)
	_, e = m.d.DB.ExecContext(context.WithoutCancel(ctx), "UPDATE ai_pending_actions SET status=?,result=? WHERE id=? AND status=?", next, string(raw), actionID, state)
	if e != nil {
		return e
	}
	release() // before resuming, which needs the conversation to be idle
	m.d.Bus.Publish("ai.message_saved", map[string]any{"conversationId": conversationID})
	m.d.Audit.Record(workCtx, "ai.action."+next, strconv.FormatInt(actionID, 10), map[string]any{"action": name}, err)
	m.d.Bus.Publish("ai_agent.decision", map[string]any{"id": fmt.Sprintf("action:%d", actionID)})
	return m.resumeAfterDecisions(context.WithoutCancel(ctx), conversationID)
}
func (m *Module) ApproveAiAction(w http.ResponseWriter, r *http.Request, id api.ActionId) {
	m.decide(w, r, id, true)
}
func (m *Module) RejectAiAction(w http.ResponseWriter, r *http.Request, id api.ActionId) {
	m.decide(w, r, id, false)
}

func (m *Module) resumeAfterDecisions(ctx context.Context, id int64) error {
	return m.completeAfterDecisions(ctx, id, true)
}
func (m *Module) completeAfterDecisions(ctx context.Context, id int64, resume bool) error {
	// An approved action is still running; its own decide call resumes.
	var waiting int
	if err := m.d.DB.QueryRowContext(ctx, "SELECT count(*) FROM ai_pending_actions WHERE conversation_id=? AND status IN ('pending','approved')", id).Scan(&waiting); err != nil {
		return err
	}
	if waiting > 0 {
		return nil
	}
	var content string
	var seq int
	if err := m.d.DB.QueryRowContext(ctx, "SELECT seq,content FROM ai_messages WHERE conversation_id=? AND role='assistant' ORDER BY seq DESC LIMIT 1", id).Scan(&seq, &content); errors.Is(err, sql.ErrNoRows) {
		return nil
	} else if err != nil {
		return err
	}
	var later int
	if err := m.d.DB.QueryRowContext(ctx, "SELECT count(*) FROM ai_messages WHERE conversation_id=? AND seq>?", id, seq).Scan(&later); err != nil {
		return err
	}
	if later > 0 {
		return nil
	}
	var blocks []struct{ Type, ID string }
	if err := json.Unmarshal([]byte(content), &blocks); err != nil {
		return err
	}
	results := []map[string]any{}
	for _, block := range blocks {
		if block.Type != "tool_use" {
			continue
		}
		var status, result string
		err := m.d.DB.QueryRowContext(ctx, "SELECT status,result FROM ai_pending_actions WHERE conversation_id=? AND tool_use_id=?", id, block.ID).Scan(&status, &result)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		var value any
		_ = json.Unmarshal([]byte(result), &value)
		results = append(results, toolResult(block.ID, value, status == "failed" || status == "rejected"))
	}
	if len(results) == 0 {
		return nil
	}
	if err := m.saveMessage(ctx, id, "user", results); err != nil {
		return err
	}
	if !resume {
		return nil
	}
	if _, err := m.resolveLLM(ctx, "agent"); err != nil {
		return err
	}
	m.mu.Lock()
	if _, running := m.running[id]; running {
		m.mu.Unlock()
		return nil
	}
	worker, cancel := context.WithCancel(context.Background())
	state := &generation{cancel: cancel}
	m.running[id] = state
	m.mu.Unlock()
	m.d.Bus.Publish("ai.message_started", map[string]any{"conversationId": id})
	go m.run(worker, id, auth.FromContext(ctx), state)
	return nil
}

// lockActions serializes approved actions of one conversation.
func (m *Module) lockActions(id int64) func() {
	m.mu.Lock()
	lock := m.actionLocks[id]
	if lock == nil {
		lock = &sync.Mutex{}
		m.actionLocks[id] = lock
	}
	m.mu.Unlock()
	lock.Lock()
	return lock.Unlock
}
