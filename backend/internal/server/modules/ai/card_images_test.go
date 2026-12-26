package ai_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"mime/multipart"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/j0x3n/x-console/backend/internal/server/contracts"
	"github.com/j0x3n/x-console/backend/internal/server/module"
	"github.com/j0x3n/x-console/backend/internal/server/testutil"
)

// B270: the built-in agent sees the pictures of the card it works on.

// uploadPicture stores a PNG of the given width and returns its address.
func uploadPicture(t *testing.T, env *testutil.Env, width int) string {
	t.Helper()
	var picture, body bytes.Buffer
	if err := png.Encode(&picture, image.NewRGBA(image.Rect(0, 0, width, 2))); err != nil {
		t.Fatal(err)
	}
	form := multipart.NewWriter(&body)
	part, err := form.CreateFormFile("file", "shot.png")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = part.Write(picture.Bytes())
	_ = form.Close()
	req, err := http.NewRequest(http.MethodPost, env.URL("/files?scope=projects"), &body)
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
	return out.URL
}

// userMessage splits the first user message of a model request into its text
// and pictures.
func userMessage(t *testing.T, body map[string]any) (text string, images []string) {
	t.Helper()
	for _, raw := range body["messages"].([]any) {
		msg := raw.(map[string]any)
		if msg["role"] != "user" {
			continue
		}
		if s, ok := msg["content"].(string); ok {
			return s, nil
		}
		for _, raw := range msg["content"].([]any) {
			part := raw.(map[string]any)
			if s, ok := part["text"].(string); ok {
				text += s
			}
			if img, ok := part["image_url"].(map[string]any); ok {
				images = append(images, img["url"].(string))
			}
		}
		return text, images
	}
	t.Fatal("no user message")
	return "", nil
}

func TestBuiltinAgentSeesCardImages(t *testing.T) {
	env, llm, providerID := panelEnv(t)
	inText := uploadPicture(t, env, 3)
	inComment := uploadPicture(t, env, 4)
	inNote := uploadPicture(t, env, 5)
	ofAnotherCard := uploadPicture(t, env, 6)

	var project struct{ ID int64 }
	env.MustDo(http.MethodPost, "/projects", map[string]any{"key": "IM", "name": "图片"}, &project)
	issues := fmt.Sprintf("/projects/%d/issues", project.ID)
	var other, card struct{ Key string }
	env.MustDo(http.MethodPost, issues, map[string]any{"title": "别的卡片", "description": "![别的](" + ofAnotherCard + ")"}, &other)
	env.MustDo(http.MethodPost, issues, map[string]any{"title": "改界面",
		"description": "现在的样子 ![现状](" + inText + ")\n不属于这里 ![别的](" + ofAnotherCard + ")\n外链 ![外](https://example.com/a.png)"}, &card)
	env.MustDo(http.MethodPost, "/issues/"+card.Key+"/comments", map[string]any{"body": "目标 ![目标](" + inComment + ")"}, nil)
	var agent struct{ ID int64 }
	env.MustDo(http.MethodPost, "/ai-agents", map[string]any{"name": "界面", "kind": "builtin", "access": "read",
		"model": fmt.Sprintf("%d:other-model", providerID)}, &agent)
	assign := func() map[string]any {
		t.Helper()
		before := llm.count()
		env.MustDo(http.MethodPost, fmt.Sprintf("/ai-agents/%d/assign", agent.ID),
			map[string]any{"issueKey": card.Key, "note": "补充 ![说明](" + inNote + ")"}, nil)
		for deadline := time.Now().Add(5 * time.Second); llm.count() == before; time.Sleep(10 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatal("the model was not called")
			}
		}
		return llm.body(before)
	}

	text, images := userMessage(t, assign())
	if len(images) != 3 || !strings.HasPrefix(images[0], "data:image/png;base64,") {
		t.Fatalf("pictures: %d\n%s", len(images), text)
	}
	for _, want := range []string{"[图片 1]", "[图片 2]", "[图片 3]", "有 1 张图片没有发送", ofAnotherCard, "https://example.com/a.png"} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing %q in:\n%s", want, text)
		}
	}

	// The agent's model, not the default one, decides.
	catalog := map[string]any{"openai": map[string]any{"other-model": map[string]any{"modalities": map[string]any{"input": []string{"text"}}}}}
	if err := env.App.Deps.Settings.Set(context.Background(), "ai.modelsdev", catalog); err != nil {
		t.Fatal(err)
	}
	var got struct{ RunningTasks int }
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		env.MustDo(http.MethodGet, fmt.Sprintf("/ai-agents/%d", agent.ID), nil, &got)
		if got.RunningTasks == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("first run did not finish")
		}
	}
	text, images = userMessage(t, assign())
	if len(images) != 0 || !strings.Contains(text, "有 3 张图片没有发送：当前模型不支持图片") {
		t.Fatalf("model without images: %d pictures\n%s", len(images), text)
	}
}

func TestImagesKeepToTheRecordAndItsLimits(t *testing.T) {
	env := testutil.New(t)
	files, ok := module.Lookup[contracts.Files](env.App.Deps.Registry, contracts.FilesKey)
	if !ok {
		t.Fatal("files service missing")
	}
	ctx := context.Background()
	var all strings.Builder
	for i := range 12 {
		fmt.Fprintf(&all, "![%d](%s)\n", i, uploadPicture(t, env, i+1))
	}
	// Nothing owns them yet: only text being sent may use them.
	images, skipped, err := files.Images(ctx, contracts.MarkdownImageQuery{Markdown: all.String()})
	if err != nil || len(images) != 0 || skipped != 12 {
		t.Fatalf("unclaimed through a record: %d %d %v", len(images), skipped, err)
	}
	images, skipped, err = files.Images(ctx, contracts.MarkdownImageQuery{Draft: all.String()})
	if err != nil || len(images) != 10 || skipped != 2 {
		t.Fatalf("limit: %d %d %v", len(images), skipped, err)
	}
	if _, err := env.App.Deps.DB.Exec("UPDATE uploaded_files SET owner_kind='issue', owner_id=1, size=? WHERE id=?", 11<<20, images[0].ID); err != nil {
		t.Fatal(err)
	}
	owner := []contracts.FileOwner{{Kind: "issue", ID: 1}}
	images, skipped, err = files.Images(ctx, contracts.MarkdownImageQuery{Markdown: fmt.Sprintf("![big](/api/v1/files/%d) ![gone](/api/v1/files/999)", images[0].ID), Owners: owner})
	if err != nil || len(images) != 0 || skipped != 2 {
		t.Fatalf("too large or gone: %d %d %v", len(images), skipped, err)
	}
}
