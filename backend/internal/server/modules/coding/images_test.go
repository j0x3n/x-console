package coding_test

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/png"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	agentcoding "github.com/j0x3n/x-console/backend/internal/agent/coding"
	"github.com/j0x3n/x-console/backend/internal/agent/conn"
	agentfiles "github.com/j0x3n/x-console/backend/internal/agent/files"
	"github.com/j0x3n/x-console/backend/internal/server/modules/coding/api"
	"github.com/j0x3n/x-console/backend/internal/server/testutil"
	"github.com/j0x3n/x-console/backend/pkg/protocol"
)

// B270: the pictures of a task reach the machine that runs the CLI agent.

// uploadImage stores a small PNG and returns its address and content.
func uploadImage(t *testing.T, env *testutil.Env) (string, []byte) {
	t.Helper()
	var picture, body bytes.Buffer
	if err := png.Encode(&picture, image.NewRGBA(image.Rect(0, 0, 4, 4))); err != nil {
		t.Fatal(err)
	}
	form := multipart.NewWriter(&body)
	part, err := form.CreateFormFile("file", "shot.png")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = part.Write(picture.Bytes())
	_ = form.Close()
	req, err := http.NewRequest(http.MethodPost, env.URL("/files?scope=coding"), &body)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", form.FormDataContentType())
	req.Header.Set("X-Requested-With", "x-console")
	res, err := env.Client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var out struct{ URL string }
	if err := json.NewDecoder(res.Body).Decode(&out); err != nil || out.URL == "" {
		t.Fatalf("upload: %d %v", res.StatusCode, err)
	}
	return out.URL, picture.Bytes()
}

var copiedPath = regexp.MustCompile(`（图片 @?(\S+) ）`)

func TestPlaceImagesOnAMachine(t *testing.T) {
	env, m := setup(t)
	link, content := uploadImage(t, env)
	temp := t.TempDir()
	// A Windows machine: its temporary directory is asked for.
	machine := env.Agent("desktop", []string{protocol.CapFiles, protocol.CapExec}, func(c *conn.Client) {
		agentfiles.Register(c)
		c.Handle(protocol.MethodExecRun, func(context.Context, json.RawMessage) (any, error) {
			return protocol.ExecResult{Stdout: temp + "\r\n"}, nil
		})
	})
	prompt := "照着改\n\n![界面](" + link + ")\n外部 ![x](https://example.com/api/v1/files/1) 保持原样"
	for _, executor := range []string{"claude", "codex"} {
		got, cleanup := m.PlaceImagesForTest(context.Background(), 7, machine, executor, prompt)
		match := copiedPath.FindStringSubmatch(got)
		if match == nil || strings.Contains(got, "]("+link) || !strings.Contains(got, "https://example.com/api/v1/files/1") {
			t.Fatalf("%s prompt: %s", executor, got)
		}
		if at := strings.Contains(got, "@"+match[1]); at != (executor == "claude") {
			t.Fatalf("%s reference: %s", executor, got)
		}
		copied, err := os.ReadFile(match[1])
		if err != nil || !bytes.Equal(copied, content) {
			t.Fatalf("copy: %v", err)
		}
		cleanup()
		if _, err := os.Stat(filepath.Dir(match[1])); !os.IsNotExist(err) {
			t.Fatalf("temporary directory left: %v", err)
		}
	}

	// A machine whose agent cannot write files keeps the text and says so.
	old := env.Agent("server", []string{protocol.CapExec}, nil)
	got, cleanup := m.PlaceImagesForTest(context.Background(), 7, old, "claude", prompt)
	cleanup()
	if !strings.HasPrefix(got, prompt) || !strings.Contains(got, "有 1 张图片没有传到这台机器") || !strings.Contains(got, "不支持写入文件") {
		t.Fatalf("no file support: %s", got)
	}
}

// The whole path: the executor gets local paths and the copies go away when it
// ends.
func TestTaskRunGetsImagesAndCleansUp(t *testing.T) {
	needGit(t)
	env, _ := setup(t)
	link, _ := uploadImage(t, env)
	root, repoPath, _ := newRepo(t)
	env.Elevate()
	var pc struct{ Code string }
	env.MustDo(http.MethodPost, "/agents/pairing-codes", map[string]string{"name": "box", "kind": "server"}, &pc)
	hello := protocol.Hello{AgentVersion: "test", OS: "linux", Arch: "amd64", Hostname: "box",
		Capabilities: []string{protocol.CapSystemInfo, protocol.CapCoding, protocol.CapFiles}}
	machine, token, err := conn.Pair(context.Background(), env.Server.URL, pc.Code, hello)
	if err != nil {
		t.Fatal(err)
	}
	client := conn.New(env.Server.URL, token, hello)
	agentcoding.New(agentcoding.Config{Roots: []string{root}, Executors: map[string]agentcoding.ExecutorConfig{"claude": {Path: fakeExecutor(t)}}}).Register(client)
	agentfiles.Register(client)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go client.Run(ctx)
	waitFor(t, "agent online", func() bool { return env.App.Deps.Agents.Online(machine) })

	repo := register(t, env, machine, repoPath)
	executor, prompt := api.ExecutorName("claude"), "按图修改 ![图]("+link+")"
	task := createTask(t, env, api.CreateTask{RepoId: repo.Id, Executor: &executor, Prompt: &prompt})
	waitStatus(t, env, task.Id, "review", "failed")
	var diff api.TaskDiff
	env.MustDo(http.MethodGet, "/coding/tasks/"+itoa(task.Id)+"/diff", nil, &diff)
	// The fake executor writes its prompt to hello.txt.
	match := regexp.MustCompile(`（图片 @(\S+/1\.png) ）`).FindStringSubmatch(diff.Diff)
	if match == nil {
		t.Fatalf("prompt given to the executor:\n%s", diff.Diff)
	}
	waitFor(t, "copies removed", func() bool { return !exists(filepath.Dir(match[1])) })
}
