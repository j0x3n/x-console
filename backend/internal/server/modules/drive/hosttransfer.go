package drive

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"syscall"
	"time"

	"github.com/j0x3n/x-console/backend/internal/server/agenthub"
	"github.com/j0x3n/x-console/backend/internal/server/auth"
	"github.com/j0x3n/x-console/backend/internal/server/contracts"
	"github.com/j0x3n/x-console/backend/internal/server/files"
	"github.com/j0x3n/x-console/backend/internal/server/httpx"
	"github.com/j0x3n/x-console/backend/internal/server/modules/drive/db"
	"github.com/j0x3n/x-console/backend/pkg/protocol"
	"github.com/j0x3n/x-console/backend/pkg/rpc"
)

// B272: files between a machine and the drive. The bytes go straight from
// the agent stream to the drive (or back) in protocol.FileChunkSize pieces.

const (
	// transferIdle ends a transfer that moves no data for this long, and
	// transferTotal one that takes too long altogether.
	transferIdle  = 60 * time.Second
	transferTotal = 30 * time.Minute
	maxListItems  = 500
)

var (
	errTransferIdle  = errors.New("transfer stalled")
	errTransferTotal = errors.New("transfer took too long")
)

type hostTransfers struct{ m *Module }

var _ contracts.DriveTransfers = hostTransfers{}

func (h hostTransfers) ListFolder(ctx context.Context, p string) (contracts.DriveListing, error) {
	ctx = auth.WithoutVault(ctx)
	m := h.m
	var out contracts.DriveListing
	item, root, found, err := m.pathItem(ctx, p)
	if err != nil {
		return out, err
	}
	if !found {
		return out, httpx.NewError(http.StatusNotFound, "not_found", "云盘里没有这个文件夹: "+p)
	}
	var parent *int64
	out.Path = "/"
	if !root {
		if item.IsDir == 0 {
			return out, httpx.Invalid("这是文件，不是文件夹: " + p)
		}
		parent, out.Path = &item.ID, m.pathString(ctx, item)
	}
	rows, err := m.d.DB.QueryContext(ctx, "SELECT "+itemColumns+" FROM drive_items WHERE parent_id IS ? AND hidden=0 AND trashed_at IS NULL ORDER BY is_dir DESC, name LIMIT ?", parent, maxListItems+1)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	out.Entries = []contracts.DriveEntry{}
	for rows.Next() {
		it, err := scanItem(rows)
		if err != nil {
			return out, err
		}
		if len(out.Entries) == maxListItems {
			out.Truncated = true
			break
		}
		out.Entries = append(out.Entries, contracts.DriveEntry{ID: it.ID, Name: it.Name, IsDir: it.IsDir != 0, Size: it.Size, UpdatedAt: it.UpdatedAt})
	}
	return out, rows.Err()
}

// transfer is the context of one transfer: it ends when the user stops, when
// it takes too long, or when touch is not called for a while.
type transfer struct {
	ctx   context.Context
	idle  *time.Timer
	after time.Duration
	stop  func()
}

func (m *Module) newTransfer(ctx context.Context) *transfer {
	limited, stopTotal := context.WithTimeoutCause(ctx, m.transferTotal, errTransferTotal)
	run, cancel := context.WithCancelCause(limited)
	t := &transfer{ctx: run, after: m.transferIdle}
	t.idle = time.AfterFunc(t.after, func() { cancel(errTransferIdle) })
	t.stop = func() { t.idle.Stop(); cancel(nil); stopTotal() }
	return t
}

func (t *transfer) touch() { t.idle.Reset(t.after) }

// fail says why a transfer broke, in words the user understands. A stop by
// the user stays context.Canceled.
func (t *transfer) fail(err error) error {
	switch cause := context.Cause(t.ctx); {
	case errors.Is(cause, errTransferIdle):
		return httpx.NewError(http.StatusGatewayTimeout, "transfer_timeout", fmt.Sprintf("传输超时：%d 秒没有收到新数据", int(t.after.Seconds())))
	case errors.Is(cause, errTransferTotal):
		return httpx.NewError(http.StatusGatewayTimeout, "transfer_timeout", "传输超时：用时超过上限")
	case cause != nil:
		return cause
	}
	return transferError(err)
}

func transferError(err error) error {
	if err == nil {
		return nil
	}
	var pe *protocol.Error
	var he *httpx.Error
	code, message := "", err.Error()
	switch {
	case errors.Is(err, rpc.ErrClosed), errors.Is(err, httpx.ErrAgentOffline):
		return httpx.NewError(http.StatusServiceUnavailable, "agent_offline", "机器离线，传输中断")
	case errors.As(err, &pe):
		code, message = pe.Code, pe.Message
	case errors.As(err, &he):
		if !strings.HasPrefix(he.Code, "agent_") {
			return err
		}
		code, message = strings.TrimPrefix(he.Code, "agent_"), he.Message
	}
	switch {
	case code == protocol.CodeNotFound:
		return httpx.NewError(http.StatusNotFound, "not_found", "机器上没有这个文件或文件夹: "+message)
	case code == protocol.CodePermission:
		return httpx.NewError(http.StatusForbidden, "permission_denied", "没有权限读写机器上的文件: "+message)
	case noSpace(err, message):
		return httpx.NewError(http.StatusInsufficientStorage, "no_space", "磁盘空间不足: "+message)
	case code != "":
		return httpx.NewError(http.StatusBadGateway, "agent_"+code, "机器返回错误: "+message)
	}
	return err
}

func noSpace(err error, message string) bool {
	message = strings.ToLower(message)
	return errors.Is(err, syscall.ENOSPC) || strings.Contains(message, "no space left") ||
		strings.Contains(message, "not enough space") || strings.Contains(message, "quota exceeded")
}

// fileAgent returns the machine when it can stream files now.
func (m *Module) fileAgent(ctx context.Context, hostID string) (agenthub.Agent, error) {
	if strings.HasPrefix(hostID, "ssh:") {
		return agenthub.Agent{}, httpx.Invalid("SSH 连接的机器不支持文件传输")
	}
	a, err := m.d.Agents.Get(ctx, hostID)
	if errors.Is(err, httpx.ErrNotFound) {
		return a, httpx.NewError(http.StatusNotFound, "not_found", "没有这台机器")
	}
	if err != nil {
		return a, err
	}
	if !a.Online {
		return a, httpx.NewError(http.StatusServiceUnavailable, "agent_offline", "机器离线")
	}
	if !a.Has(protocol.CapFiles) {
		return a, httpx.Invalid("这台机器的代理不支持文件传输")
	}
	return a, nil
}

// baseName is the last part of a path of either system.
func baseName(p string) string { return p[strings.LastIndexAny(p, `/\`)+1:] }

// hostReader reads the chunks of a files.read stream as exactly size bytes.
type hostReader struct {
	t    *transfer
	s    *rpc.Stream
	left int64
	buf  []byte
}

func (r *hostReader) Read(p []byte) (int, error) {
	if r.left == 0 {
		r.t.idle.Stop() // storing the content may take longer than the limit
		return 0, io.EOF
	}
	for len(r.buf) == 0 {
		if err := r.t.ctx.Err(); err != nil {
			return 0, err
		}
		chunk, err := r.s.Recv(r.t.ctx)
		if errors.Is(err, io.EOF) {
			return 0, httpx.NewError(http.StatusBadGateway, "agent_failed", "传输不完整，文件可能在读取时被改动")
		}
		if err != nil {
			return 0, err
		}
		r.t.touch()
		r.buf = chunk
	}
	n := copy(p[:min(int64(len(p)), r.left)], r.buf)
	r.buf, r.left = r.buf[n:], r.left-int64(n)
	return n, nil
}

func (h hostTransfers) FromHost(ctx context.Context, in contracts.HostUpload) (out contracts.HostTransfer, err error) {
	ctx = auth.WithoutVault(ctx)
	m := h.m
	defer func() {
		m.d.Audit.Record(context.WithoutCancel(ctx), "drive.transfer_from_host", in.HostID, map[string]any{"path": in.HostPath, "driveId": out.ID, "size": out.Size}, err)
	}()
	if strings.TrimSpace(in.HostPath) == "" || strings.TrimSpace(in.Folder) == "" {
		return out, httpx.Invalid("要给出机器上的文件路径和云盘文件夹")
	}
	name := in.Name
	if name == "" {
		name = baseName(in.HostPath)
	}
	if !validName(name) {
		return out, httpx.Invalid("文件名不正确: " + name)
	}
	policy, err := conflictOf(in.OnConflict)
	if err != nil {
		return out, err
	}
	a, err := m.fileAgent(ctx, in.HostID)
	if err != nil {
		return out, err
	}
	t := m.newTransfer(ctx)
	defer t.stop()
	s, err := m.d.Agents.Open(t.ctx, a.ID, protocol.MethodFilesRead, protocol.FilesReadParams{Path: in.HostPath})
	if err != nil {
		return out, t.fail(err)
	}
	defer s.Close(nil)
	first, err := s.Recv(t.ctx)
	if err != nil {
		return out, t.fail(err)
	}
	t.touch()
	var head protocol.FileHeader
	if err = json.Unmarshal(first, &head); err != nil || head.Size < 0 {
		return out, httpx.NewError(http.StatusBadGateway, "agent_failed", "代理返回的数据格式不对")
	}
	if head.Size > contracts.MaxHostFile {
		return out, httpx.NewError(http.StatusRequestEntityTooLarge, "too_large", "文件不能超过 1 GB")
	}
	// Only now: a missing source file must not leave new folders behind.
	parent, err := m.folderAt(ctx, where{ParentPath: in.Folder})
	if err != nil {
		return out, err
	}
	if policy == "fail" {
		if _, taken, err := m.child(ctx, parent, name); err != nil {
			return out, err
		} else if taken {
			return out, httpx.NewError(http.StatusConflict, "name_conflict", "云盘的这个文件夹里已有同名文件: "+name)
		}
	}
	item, err := m.storeStream(t.ctx, &hostReader{t: t, s: s, left: head.Size}, parent, name, policy)
	if err != nil {
		if noSpace(err, err.Error()) {
			return out, httpx.NewError(http.StatusInsufficientStorage, "no_space", "云盘空间不足")
		}
		return out, t.fail(err)
	}
	return contracts.HostTransfer{ID: item.ID, DrivePath: m.pathString(ctx, item), HostPath: in.HostPath, Size: item.Size}, nil
}

// transferSource is the visible drive file a download names.
func (m *Module) transferSource(ctx context.Context, in contracts.HostDownload) (db.DriveItem, error) {
	missing := httpx.NewError(http.StatusNotFound, "not_found", "云盘里没有这个文件")
	if (in.ID > 0) == (in.DrivePath != "") {
		return db.DriveItem{}, httpx.Invalid("云盘文件的 id 和路径只能给一个")
	}
	var item db.DriveItem
	if in.ID > 0 {
		row, err := m.row(ctx, in.ID)
		if errors.Is(err, httpx.ErrNotFound) {
			return item, missing
		}
		if err != nil {
			return item, err
		}
		item = row
	} else {
		row, root, found, err := m.pathItem(ctx, in.DrivePath)
		if err != nil {
			return item, err
		}
		if !found || root {
			return item, missing
		}
		item = row
	}
	if item.Hidden != 0 || item.TrashedAt != nil {
		return item, missing
	}
	if item.IsDir != 0 {
		return item, httpx.Invalid("这是文件夹，只能传文件")
	}
	if item.Size > contracts.MaxHostFile {
		return item, httpx.NewError(http.StatusRequestEntityTooLarge, "too_large", "文件不能超过 1 GB")
	}
	return item, nil
}

func (h hostTransfers) ToHost(ctx context.Context, in contracts.HostDownload) (out contracts.HostTransfer, err error) {
	ctx = auth.WithoutVault(ctx)
	m := h.m
	target := in.HostPath
	defer func() {
		m.d.Audit.Record(context.WithoutCancel(ctx), "drive.transfer_to_host", in.HostID, map[string]any{"path": target, "driveId": out.ID, "size": out.Size}, err)
	}()
	if strings.TrimSpace(target) == "" {
		return out, httpx.Invalid("要给出机器上的目标路径")
	}
	item, err := m.transferSource(ctx, in)
	if err != nil {
		return out, err
	}
	if strings.HasSuffix(target, "/") || strings.HasSuffix(target, `\`) {
		target += item.Name
	}
	a, err := m.fileAgent(ctx, in.HostID)
	if err != nil {
		return out, err
	}
	t := m.newTransfer(ctx)
	defer t.stop()
	var existing protocol.FileEntry
	switch err = m.d.Agents.Call(t.ctx, a.ID, protocol.MethodFilesStat, protocol.FilesPathParams{Path: target}, &existing); {
	case err == nil && !in.Overwrite:
		return out, httpx.NewError(http.StatusConflict, "name_conflict", "机器上已有同名文件: "+target+"。确认要覆盖时设置 overwrite")
	case err != nil:
		var failed *httpx.Error
		if !errors.As(err, &failed) || failed.Code != "agent_"+protocol.CodeNotFound {
			return out, t.fail(err)
		}
	}
	// Remote storage may fetch the whole file before it answers, with nothing
	// to show for it. Only the total limit applies until then.
	t.idle.Stop()
	src, _, err := files.OpenSeeker(t.ctx, m.store, blobKey(item.Sha256))
	if err != nil {
		return out, t.fail(err)
	}
	defer src.Close()
	t.touch()
	if err = m.sendToHost(t, a.ID, target, src, item.Size); err != nil {
		return out, t.fail(err)
	}
	return contracts.HostTransfer{ID: item.ID, DrivePath: m.pathString(ctx, item), HostPath: target, Size: item.Size}, nil
}

// sendToHost writes size bytes to a file on the machine. The agent writes a
// temporary file and removes it when the stream ends early.
func (m *Module) sendToHost(t *transfer, agentID, path string, src io.Reader, size int64) error {
	s, err := m.d.Agents.Open(t.ctx, agentID, protocol.MethodFilesWrite, protocol.FilesWriteParams{Path: path, Size: size})
	if err != nil {
		return err
	}
	defer s.Close(nil)
	for left := size; left > 0; {
		if err := t.ctx.Err(); err != nil {
			return err
		}
		if s.Context().Err() != nil {
			break // the agent gave up; its answer says why
		}
		chunk := make([]byte, min(left, protocol.FileChunkSize))
		if _, err := io.ReadFull(src, chunk); err != nil {
			return fmt.Errorf("read drive content: %w", err)
		}
		if err := s.Send(t.ctx, chunk); err != nil {
			if s.Context().Err() != nil {
				break
			}
			return err
		}
		left -= int64(len(chunk))
		t.touch()
	}
	ack, err := s.Recv(t.ctx)
	if errors.Is(err, io.EOF) {
		return httpx.NewError(http.StatusBadGateway, "agent_failed", "代理没有确认写入")
	}
	if err != nil {
		return err
	}
	var entry protocol.FileEntry
	if err := json.Unmarshal(ack, &entry); err != nil || entry.Size != size {
		return httpx.NewError(http.StatusBadGateway, "agent_failed", "代理写入的文件大小不对")
	}
	return nil
}
