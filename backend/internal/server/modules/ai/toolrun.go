package ai

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"

	"github.com/j0x3n/x-console/backend/internal/server/actions"
	"github.com/j0x3n/x-console/backend/internal/server/auth"
	"github.com/j0x3n/x-console/backend/internal/server/contracts"
	"github.com/j0x3n/x-console/backend/internal/server/modules/ai/api"
	"github.com/j0x3n/x-console/backend/internal/server/modules/ai/hostagent"
	"github.com/j0x3n/x-console/backend/internal/server/modules/ai/llm"
)

// B47 built-in agents: a model with the actions the agent's access level
// allows (the B43 filter), run to the end. Dangerous and deleting actions ask
// the Decider unless the agent is allowed everything (B268).

type modelOverrideKey struct{}

// withModel makes resolveLLM use ref instead of the configured model.
func withModel(ctx context.Context, ref api.ModelRef) context.Context {
	return context.WithValue(ctx, modelOverrideKey{}, ref)
}

func modelOverride(ctx context.Context) (api.ModelRef, bool) {
	ref, ok := ctx.Value(modelOverrideKey{}).(api.ModelRef)
	return ref, ok
}

var _ contracts.ToolRunner = (*Module)(nil)

// RunTools implements contracts.ToolRunner.
func (m *Module) RunTools(ctx context.Context, in contracts.ToolRun) (string, error) {
	provider, model, ok := strings.Cut(in.Model, ":")
	pid, err := strconv.ParseInt(provider, 10, 64)
	if !ok || err != nil || model == "" {
		return "", errors.New("模型格式不对，应该是 <供应商 id>:<模型 id>")
	}
	ctx = withModel(ctx, api.ModelRef{ProviderId: pid, Model: model})
	ctx = contracts.WithAIUsage(ctx, in.Source, in.Ref)
	visible := ctx
	ctx = auth.WithoutVault(ctx)
	allowed := map[string]actions.Action{}
	var tools []llm.Tool
	for _, a := range m.d.Actions.List(visible) {
		check := a
		if in.Decider != nil && a.Effect == actions.Dangerous {
			check.Effect = actions.Write
		}
		if !json.Valid(a.Input) || !actions.AllowedFor(check, in.Access, nil) {
			continue
		}
		name := strings.ReplaceAll(a.Name, ".", "__")
		allowed[name] = a
		desc := a.Title
		if a.Description != "" && a.Description != a.Title {
			desc += "。" + a.Description
		}
		tools = append(tools, llm.Tool{Name: name, Description: desc, Parameters: a.Input})
	}
	if in.Decider != nil {
		tools = append(tools, llm.Tool{Name: "ask_user", Description: "缺少只有用户知道的信息，或者要用户在几种做法里选一个时用。任务会停下，等用户回答后继续。title 是问题，detail 写背景，options 是可选的回答。返回用户的回答。", Parameters: json.RawMessage(`{"type":"object","required":["title"],"properties":{"title":{"type":"string"},"detail":{"type":"string"},"options":{"type":"array","items":{"type":"string"}}}}`)})
	}
	turns := in.MaxTurns
	if turns <= 0 {
		if turns, err = m.maxToolTurns(ctx); err != nil {
			return "", err
		}
	}
	guard := &toolGuard{limit: turns}
	system := in.System + "\n\n" + toolRules
	first, err := m.firstMessage(ctx, in)
	if err != nil {
		return "", err
	}
	history := []llm.Message{first}
	for !guard.done() {
		res, err := m.llm.Complete(ctx, llm.Request{Purpose: "agent", CacheKey: cacheKey(ctx, "agent"), System: system, Messages: history, Tools: tools})
		if err != nil {
			return "", err
		}
		if len(res.ToolCalls) == 0 {
			if in.Observer != nil {
				in.Observer.RecordToolEvent(ctx, "text", res.Text, "", true)
			}
			return strings.TrimSpace(res.Text), nil
		}
		guard.turns++
		history = append(history, llm.Message{Role: "assistant", Content: res.Text, ToolCalls: res.ToolCalls})
		for _, call := range res.ToolCalls {
			content, isErr := "", false
			if guard.call(call.Name, call.Arguments) {
				content, isErr = repeatedCall, true
			} else if call.Name == "ask_user" && in.Decider != nil {
				var q contracts.ToolQuestion
				if err := json.Unmarshal(call.Arguments, &q); err != nil {
					content, isErr = "问题格式不对", true
				} else {
					answer, err := in.Decider.AskUser(ctx, q)
					if err != nil {
						return "", err
					}
					content = answer
				}
			} else if a, ok := allowed[call.Name]; !ok {
				content, isErr = "没有这个工具，或者这个 Agent 不能用它", true
			} else if _, visible := m.d.Actions.Get(visible, a.Name); !visible {
				content, isErr = "没有这个工具，或者这个 Agent 不能用它", true
			} else {
				args := call.Arguments
				if len(args) == 0 || string(args) == "null" {
					args = json.RawMessage("{}")
				}
				workCtx := ctx
				approved := true
				if in.Decider != nil && (a.Effect == actions.Dangerous || actions.Deletes(a)) &&
					(!autoApproved(in) || destructiveCommand(a.Name, args)) {
					var err error
					workCtx, approved, err = in.Decider.ConfirmTool(ctx, a.Name, args, a.Effect == actions.Dangerous)
					if err != nil {
						return "", err
					}
				}
				var out any
				var err error
				if approved {
					out, err = a.Run(workCtx, args)
				} else {
					err = errors.New("用户拒绝了这次操作")
				}
				m.d.Audit.Record(ctx, "ai_agent.action", a.Name, map[string]any{"ref": in.Ref}, err)
				if err != nil {
					content, isErr = err.Error(), true
				} else {
					raw, _ := json.Marshal(out)
					content = string(raw)
				}
			}
			if isErr {
				content = "错误：" + content
			}
			if in.Observer != nil {
				in.Observer.RecordToolEvent(ctx, "tool", content, call.Name, !isErr)
			}
			history = append(history, llm.Message{Role: "tool", ToolCallID: call.ID, Content: clipToolResult(content)})
		}
	}
	history = append(history, llm.Message{Role: "user", Content: wrapUpPrompt})
	res, err := m.llm.Complete(ctx, llm.Request{Purpose: "agent", CacheKey: cacheKey(ctx, "agent"), System: system, Messages: history})
	if err != nil {
		return "", err
	}
	text := strings.TrimSpace(res.Text)
	if text == "" {
		text = "工具调用已经停止，任务还没做完。"
	}
	return text, contracts.ErrToolLimit
}

// autoApproved says the job runs dangerous and deleting actions unasked.
func autoApproved(in contracts.ToolRun) bool {
	later, ok := in.Decider.(contracts.ToolAutoApprover)
	return in.AutoApprove || ok && later.AutoApproved()
}

// destructiveCommand says a call runs a command that destroys a machine. It
// is asked about even when everything is allowed (B268).
func destructiveCommand(action string, args json.RawMessage) bool {
	if action != "hosts.exec" {
		return false
	}
	var in struct {
		Command string `json:"command"`
	}
	return json.Unmarshal(args, &in) != nil || hostagent.ClassifyCommand(in.Command) == hostagent.Dangerous
}
