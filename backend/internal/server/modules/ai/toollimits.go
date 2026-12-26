package ai

import (
	"context"
	"encoding/json"
	"fmt"
	"unicode/utf8"

	"github.com/j0x3n/x-console/backend/internal/server/modules/ai/llm"
)

// B269: the limits of a tool loop, shared by the conversations and the
// built-in agents.

const (
	maxToolTurnsSetting = "ai.max_tool_turns"
	defaultToolTurns    = 100
	minToolTurns        = 10
	maxToolTurnsLimit   = 300

	repeatRefused = 3 // from this identical call in a row on, it is not run
	repeatStops   = 6 // this one ends the loop

	maxToolResult = 32 << 10 // bytes of one tool result the model is sent
)

// progressTools are meant to be asked again with the same arguments.
var progressTools = map[string]bool{"drive__task_status": true}

// toolRules goes into every system prompt. It must stay a fixed text.
const toolRules = "能一次并行调用的工具放在同一轮。列表用筛选和分页。不要重复查已经有的结果。"

const repeatedCall = "这个调用和前面几次完全相同，没有执行。换一种做法，或者直接用已经拿到的结果。"

const wrapUpPrompt = "工具调用已经停止，现在不能再用工具。用简短中文说明已经做完了什么、还剩什么没做。没做的事不要说成做完了。"

func (m *Module) maxToolTurns(ctx context.Context) (int, error) {
	n := defaultToolTurns
	err := optionalSetting(ctx, m, maxToolTurnsSetting, &n)
	return min(max(n, minToolTurns), maxToolTurnsLimit), err
}

// toolGuard counts the tool turns and the identical calls in a row.
type toolGuard struct {
	limit, turns, streak int
	last                 string
}

// call records one call and says whether to refuse it as a repeat.
func (g *toolGuard) call(name string, args json.RawMessage) bool {
	if progressTools[name] {
		g.last, g.streak = "", 0
		return false
	}
	// The same arguments in another key order are the same call.
	var value any
	if json.Unmarshal(args, &value) == nil {
		args, _ = json.Marshal(value)
	}
	if string(args) == "null" || len(args) == 0 {
		args = []byte("{}")
	}
	if key := name + " " + string(args); key != g.last {
		g.last, g.streak = key, 0
	}
	g.streak++
	return g.streak >= repeatRefused
}

// done says the loop has to stop and sum up.
func (g *toolGuard) done() bool { return g.turns >= g.limit || g.streak >= repeatStops }

// replay counts what already ran since the user's last message, so a reply
// that stopped to ask for a confirmation goes on with the same counts.
func (g *toolGuard) replay(history []llm.Message) {
	from := 0
	for i, msg := range history {
		if msg.Role == "user" {
			from = i + 1
		}
	}
	for _, msg := range history[from:] {
		if len(msg.ToolCalls) > 0 {
			g.turns++
		}
		for _, call := range msg.ToolCalls {
			g.call(call.Name, call.Arguments)
		}
	}
}

// clipToolResult keeps the start and the end of a long tool result. It gives
// the same text every time, so the prompt cache keeps working.
func clipToolResult(s string) string {
	if len(s) <= maxToolResult {
		return s
	}
	head, tail := maxToolResult*3/4, len(s)-(maxToolResult/4-512)
	for head > 0 && !utf8.RuneStart(s[head]) {
		head--
	}
	for tail < len(s) && !utf8.RuneStart(s[tail]) {
		tail++
	}
	return s[:head] + fmt.Sprintf("\n\n（中间省略了 %d 字节。需要这部分时，用分页或更小的范围再查。）\n\n", tail-head) + s[tail:]
}
