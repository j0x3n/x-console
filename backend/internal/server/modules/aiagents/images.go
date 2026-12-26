package aiagents

import (
	"context"
	"fmt"

	"github.com/j0x3n/x-console/backend/internal/server/contracts"
	"github.com/j0x3n/x-console/backend/internal/server/module"
)

// cardImages collects the pictures of a card, its recent comments and the note
// being sent, and marks their places in the prompt (B270).
func (m *Module) cardImages(ctx context.Context, brief contracts.IssueBrief, note, prompt string) (string, []contracts.ChatImage) {
	files, ok := module.Lookup[contracts.Files](m.d.Registry, contracts.FilesKey)
	if !ok {
		return prompt, nil
	}
	images, skipped, err := files.Images(ctx, contracts.MarkdownImageQuery{
		Markdown: brief.Description + "\n" + briefText(brief), Draft: note, Owners: brief.ImageOwners})
	if err != nil {
		// The card can still be worked on from its text.
		m.d.Log.Warn("aiagents: card images", "issue", brief.Key, "err", err)
		return prompt + "\n\n（卡片里的图片读取失败，没有发送。）", nil
	}
	out := make([]contracts.ChatImage, len(images))
	number := map[int64]int{}
	for i, image := range images {
		out[i] = contracts.ChatImage{MIME: image.MIME, Data: image.Data}
		number[image.ID] = i + 1
	}
	prompt = contracts.ReplaceUploadLinks(prompt, m.d.Config.PublicURL, func(id int64, _ string) (string, bool) {
		n, ok := number[id]
		return fmt.Sprintf("[图片 %d]", n), ok
	})
	if skipped > 0 {
		prompt += fmt.Sprintf("\n\n（有 %d 张图片没有发送：超过 %d 张或 %d MB，或者不属于这张卡片。）", skipped, contracts.MaxMarkdownImages, contracts.MaxMarkdownImageBytes>>20)
	}
	return prompt, out
}
