package files

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"slices"

	"github.com/j0x3n/x-console/backend/internal/server/contracts"
	filestore "github.com/j0x3n/x-console/backend/internal/server/files"
)

// Images implements contracts.Files (B270).
func (m *Module) Images(ctx context.Context, q contracts.MarkdownImageQuery) ([]contracts.MarkdownImage, int, error) {
	public := m.d.Config.PublicURL
	draft := contracts.UploadLinks(q.Draft, public)
	var out []contracts.MarkdownImage
	skipped := 0
	seen := map[int64]bool{}
	for _, id := range append(contracts.UploadLinks(q.Markdown, public), draft...) {
		if seen[id] {
			continue
		}
		seen[id] = true
		if len(out) == contracts.MaxMarkdownImages {
			skipped++
			continue
		}
		image, ok, err := m.image(ctx, id, q.Owners, slices.Contains(draft, id))
		if err != nil {
			return nil, 0, err
		}
		if !ok {
			skipped++
			continue
		}
		out = append(out, image)
	}
	return out, skipped, nil
}

// image reads one upload when the caller may see it: it belongs to one of
// owners, or nobody has claimed it and it is part of the text being sent.
func (m *Module) image(ctx context.Context, id int64, owners []contracts.FileOwner, sending bool) (contracts.MarkdownImage, bool, error) {
	out := contracts.MarkdownImage{ID: id}
	var scope string
	var size int64
	var kind sql.NullString
	var owner sql.NullInt64
	err := m.d.DB.QueryRowContext(ctx, "SELECT scope,mime,size,owner_kind,owner_id FROM uploaded_files WHERE id=?", id).Scan(&scope, &out.MIME, &size, &kind, &owner)
	if errors.Is(err, sql.ErrNoRows) {
		return out, false, nil
	}
	if err != nil {
		return out, false, err
	}
	allowed := sending && !kind.Valid || kind.Valid && slices.Contains(owners, contracts.FileOwner{Kind: kind.String, ID: owner.Int64})
	if !allowed || size > contracts.MaxMarkdownImageBytes {
		return out, false, nil
	}
	reader, _, err := m.store(scope).Get(ctx, key(id))
	if errors.Is(err, filestore.ErrNotFound) {
		return out, false, nil
	}
	if err != nil {
		return out, false, err
	}
	defer reader.Close()
	out.Data, err = io.ReadAll(io.LimitReader(reader, contracts.MaxMarkdownImageBytes+1))
	if err != nil {
		return out, false, err
	}
	// Trust the content, not the row: only pictures go to a model.
	out.MIME = imageMime(out.Data)
	return out, out.MIME != "" && len(out.Data) <= contracts.MaxMarkdownImageBytes, nil
}
