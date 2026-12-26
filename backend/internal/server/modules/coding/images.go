package coding

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/j0x3n/x-console/backend/internal/server/contracts"
	"github.com/j0x3n/x-console/backend/internal/server/module"
	"github.com/j0x3n/x-console/backend/pkg/protocol"
)

// B270: Claude Code and Codex run on a machine and cannot open an address of
// the panel. The pictures a prompt links to are copied into a temporary
// directory there, and the links point at the copies.

const (
	imageCopyTimeout   = 2 * time.Minute
	imageRemoveTimeout = 10 * time.Second
)

var imageExtensions = map[string]string{"image/png": "png", "image/jpeg": "jpg", "image/gif": "gif", "image/webp": "webp"}

// placeImages returns the prompt to send for this run of a task and a function
// that removes the copies. A machine that cannot take files gets the prompt as
// it is, with a note saying the pictures are missing.
func (m *Module) placeImages(ctx context.Context, r taskRow, prompt string) (string, func()) {
	nothing := func() {}
	public := m.d.Config.PublicURL
	files, ok := module.Lookup[contracts.Files](m.d.Registry, contracts.FilesKey)
	linked := len(contracts.UploadLinks(prompt, public))
	if !ok || linked == 0 {
		return prompt, nothing
	}
	missing := func(count int, reason string) string {
		return prompt + fmt.Sprintf("\n\n（提示词里有 %d 张图片没有传到这台机器：%s。）", count, reason)
	}
	// The whole prompt is being sent now; the task and its card own the rest.
	query := contracts.MarkdownImageQuery{Draft: prompt, Owners: []contracts.FileOwner{{Kind: "coding", ID: r.ID}}}
	if work, ok := module.Lookup[contracts.IssueWork](m.d.Registry, contracts.IssueWorkKey); ok && r.IssueKey != "" {
		if brief, err := work.Brief(ctx, r.IssueKey); err == nil {
			query.Owners = append(query.Owners, brief.ImageOwners...)
		} else {
			slog.Warn("coding: card images", "task", r.ID, "err", err)
		}
	}
	images, skipped, err := files.Images(ctx, query)
	if err != nil {
		slog.Warn("coding: read images", "task", r.ID, "err", err)
		return missing(linked, "读取失败"), nothing
	}
	if len(images) == 0 {
		return missing(skipped, "超过大小限制，或者不属于这个任务"), nothing
	}
	ctx, cancel := context.WithTimeout(ctx, imageCopyTimeout)
	defer cancel()
	paths, cleanup, err := m.copyImages(ctx, r.AgentID, r.ID, images)
	if err != nil {
		slog.Warn("coding: copy images", "task", r.ID, "err", err)
		return missing(linked, err.Error()), nothing
	}
	out := contracts.ReplaceUploadLinks(prompt, public, func(id int64, _ string) (string, bool) {
		path, ok := paths[id]
		if !ok {
			return "", false
		}
		// Claude Code attaches an @ file to the prompt. Its Read tool is not
		// allowed outside the worktree unless the agent has full permission.
		if r.Executor == protocol.ExecutorClaude {
			if strings.Contains(path, " ") {
				path = `"` + path + `"`
			}
			path = "@" + path
		}
		return "（图片 " + path + " ）", true
	})
	out += "\n\n（上面的图片是这台机器上的临时文件，需要时打开查看。）"
	if skipped > 0 {
		out += fmt.Sprintf("（另有 %d 张超过限制或不属于这个任务，没有传。）", skipped)
	}
	return out, cleanup
}

// copyImages writes the pictures into a new temporary directory of the machine
// and returns their paths by upload id.
func (m *Module) copyImages(ctx context.Context, agentID string, taskID int64, images []contracts.MarkdownImage) (map[int64]string, func(), error) {
	agent, err := m.d.Agents.Get(ctx, agentID)
	if err != nil {
		return nil, nil, err
	}
	if !agent.Has(protocol.CapFiles) {
		return nil, nil, errors.New("代理不支持写入文件")
	}
	base := "/tmp"
	windows := agent.Os == "windows"
	if windows {
		var temp protocol.ExecResult
		if err := m.d.Agents.Call(ctx, agentID, protocol.MethodExecRun, protocol.ExecParams{Command: "Write-Output $env:TEMP"}, &temp); err != nil {
			return nil, nil, fmt.Errorf("取不到临时目录: %w", err)
		}
		if base = strings.TrimSpace(temp.Stdout); temp.ExitCode != 0 || base == "" {
			return nil, nil, errors.New("取不到临时目录")
		}
	}
	// A random name: others can create things in /tmp first.
	suffix := make([]byte, 8)
	if _, err := rand.Read(suffix); err != nil {
		return nil, nil, err
	}
	var dir protocol.FileEntry
	name := fmt.Sprintf("%s/xc-task-%d-%s", strings.TrimRight(base, `/\`), taskID, hex.EncodeToString(suffix))
	if err := m.d.Agents.Call(ctx, agentID, protocol.MethodFilesMkdir, protocol.FilesPathParams{Path: name}, &dir); err != nil {
		return nil, nil, fmt.Errorf("建不了临时目录: %w", err)
	}
	cleanup := func() {
		ctx, cancel := context.WithTimeout(context.Background(), imageRemoveTimeout)
		defer cancel()
		if err := m.d.Agents.Call(ctx, agentID, protocol.MethodFilesRemove, protocol.FilesRemoveParams{Path: dir.Path, Recursive: true}, nil); err != nil {
			slog.Warn("coding: remove copied images", "task", taskID, "path", dir.Path, "err", err)
		}
	}
	root := dir.Path
	if windows {
		root = strings.ReplaceAll(root, `\`, "/")
	}
	paths := map[int64]string{}
	for i, image := range images {
		path := fmt.Sprintf("%s/%d.%s", root, i+1, imageExtensions[image.MIME])
		if err := m.writeAgentFile(ctx, agentID, path, image.Data); err != nil {
			cleanup()
			return nil, nil, fmt.Errorf("写不进临时目录: %w", err)
		}
		paths[image.ID] = path
	}
	return paths, cleanup, nil
}

// writeAgentFile sends a small file with files.write, readable by its owner.
func (m *Module) writeAgentFile(ctx context.Context, agentID, path string, data []byte) error {
	stream, err := m.d.Agents.Open(ctx, agentID, protocol.MethodFilesWrite, protocol.FilesWriteParams{Path: path, Size: int64(len(data)), Private: true})
	if err != nil {
		return err
	}
	defer stream.Close(nil)
	for len(data) > 0 {
		n := min(len(data), protocol.FileChunkSize)
		if err := stream.Send(ctx, data[:n]); err != nil {
			return err
		}
		data = data[n:]
	}
	ack, err := stream.Recv(ctx)
	if err != nil {
		return err
	}
	var entry protocol.FileEntry
	return json.Unmarshal(ack, &entry)
}
