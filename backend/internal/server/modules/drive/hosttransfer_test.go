package drive_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"math/rand"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/j0x3n/x-console/backend/internal/agent/conn"
	agentfiles "github.com/j0x3n/x-console/backend/internal/agent/files"
	"github.com/j0x3n/x-console/backend/internal/server/contracts"
	"github.com/j0x3n/x-console/backend/internal/server/module"
	"github.com/j0x3n/x-console/backend/internal/server/modules/drive"
	"github.com/j0x3n/x-console/backend/internal/server/testutil"
	"github.com/j0x3n/x-console/backend/pkg/protocol"
	"github.com/j0x3n/x-console/backend/pkg/rpc"
)

// B272: files between a machine and the drive.

func transferEnv(t *testing.T) (*testutil.Env, *drive.Module, contracts.DriveTransfers) {
	t.Helper()
	env, m := setupMCP(t)
	transfers, ok := module.Lookup[contracts.DriveTransfers](env.App.Deps.Registry, contracts.DriveTransfersKey)
	if !ok {
		t.Fatal("transfers not provided")
	}
	return env, m, transfers
}

func fileHost(env *testutil.Env) string {
	return env.Agent("server", []string{protocol.CapFiles}, func(c *conn.Client) { agentfiles.Register(c) })
}

func randomBytes(n int) []byte {
	out := make([]byte, n)
	rand.New(rand.NewSource(int64(n))).Read(out)
	return out
}

// driveContent downloads a drive item through the API.
func driveContent(t *testing.T, env *testutil.Env, id int64) []byte {
	t.Helper()
	res, err := env.Client.Get(env.URL("/drive/items/" + jsonNumber(id) + "/content"))
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	data, _ := io.ReadAll(res.Body)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("content: %d %s", res.StatusCode, data)
	}
	return data
}

func jsonNumber(n int64) string {
	raw, _ := json.Marshal(n)
	return string(raw)
}

func driveFiles(t *testing.T, env *testutil.Env) int {
	t.Helper()
	var n int
	if err := env.App.Deps.DB.QueryRow("SELECT count(*) FROM drive_items WHERE is_dir=0").Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func wantError(t *testing.T, err error, part string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), part) {
		t.Fatalf("want error containing %q, got %v", part, err)
	}
}

func TestTransferBothWaysInChunks(t *testing.T) {
	env, _, transfers := transferEnv(t)
	hostID := fileHost(env)
	dir := t.TempDir()
	content := randomBytes(5*protocol.FileChunkSize + 123)
	source := filepath.Join(dir, "照片.bin")
	if err := os.WriteFile(source, content, 0o644); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	up, err := transfers.FromHost(ctx, contracts.HostUpload{HostID: hostID, HostPath: source, Folder: "/备份/照片"})
	if err != nil {
		t.Fatal(err)
	}
	if up.DrivePath != "/备份/照片/照片.bin" || up.Size != int64(len(content)) || !bytes.Equal(driveContent(t, env, up.ID), content) {
		t.Fatalf("upload: %+v", up)
	}
	list, err := transfers.ListFolder(ctx, "/备份/照片")
	if err != nil || len(list.Entries) != 1 || list.Entries[0].ID != up.ID || list.Entries[0].Size != up.Size {
		t.Fatalf("list: %+v %v", list, err)
	}

	// By id, to a directory: the file keeps its name.
	target := t.TempDir()
	down, err := transfers.ToHost(ctx, contracts.HostDownload{HostID: hostID, ID: up.ID, HostPath: target + "/"})
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(down.HostPath)
	if err != nil || !bytes.Equal(got, content) || filepath.Base(down.HostPath) != "照片.bin" {
		t.Fatalf("download: %+v %v", down, err)
	}

	// The same name again: refused unless asked for.
	_, err = transfers.FromHost(ctx, contracts.HostUpload{HostID: hostID, HostPath: source, Folder: "/备份/照片"})
	wantError(t, err, "已有同名文件")
	renamed, err := transfers.FromHost(ctx, contracts.HostUpload{HostID: hostID, HostPath: source, Folder: "/备份/照片", OnConflict: "rename"})
	if err != nil || renamed.DrivePath != "/备份/照片/照片 (1).bin" {
		t.Fatalf("rename: %+v %v", renamed, err)
	}
	other := filepath.Join(target, "other.bin")
	if err := os.WriteFile(other, []byte("keep me"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err = transfers.ToHost(ctx, contracts.HostDownload{HostID: hostID, DrivePath: up.DrivePath, HostPath: other})
	wantError(t, err, "机器上已有同名文件")
	if got, _ := os.ReadFile(other); string(got) != "keep me" {
		t.Fatal("overwrote without being asked")
	}
	if _, err = transfers.ToHost(ctx, contracts.HostDownload{HostID: hostID, DrivePath: up.DrivePath, HostPath: other, Overwrite: true}); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(other); !bytes.Equal(got, content) {
		t.Fatal("overwrite did not happen")
	}

	var audits int
	_ = env.App.Deps.DB.QueryRow("SELECT count(*) FROM audit_log WHERE action IN ('drive.transfer_from_host','drive.transfer_to_host')").Scan(&audits)
	if audits != 6 {
		t.Fatalf("every transfer is audited, also the refused ones: %d", audits)
	}
}

func TestTransferActions(t *testing.T) {
	env, _, _ := transferEnv(t)
	hostID := fileHost(env)
	source := filepath.Join(t.TempDir(), "a.txt")
	if err := os.WriteFile(source, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	up := mustAct(t, env, "drive.transfer_from_host", map[string]any{"host": "test-server", "hostPath": source, "driveFolder": "/"})
	target := filepath.Join(t.TempDir(), "b.txt")
	mustAct(t, env, "drive.transfer_to_host", map[string]any{"host": hostID, "driveId": up["driveId"], "hostPath": target})
	if got, _ := os.ReadFile(target); string(got) != "hello" {
		t.Fatalf("round trip: %q", got)
	}
	for _, name := range []string{"drive.transfer_from_host", "drive.transfer_to_host"} {
		a, ok := env.App.Deps.Actions.Get(context.Background(), name)
		if !ok || a.Effect != "dangerous" {
			t.Fatalf("%s must be dangerous: %+v", name, a)
		}
	}
	_, err := act(env, "drive.transfer_from_host", map[string]any{"host": "nowhere", "hostPath": source, "driveFolder": "/"})
	wantError(t, err, "没有这台机器")
}

func TestTransferRefusals(t *testing.T) {
	env, _, transfers := transferEnv(t)
	hostID := fileHost(env)
	ctx := context.Background()
	dir := t.TempDir()

	_, err := transfers.FromHost(ctx, contracts.HostUpload{HostID: hostID, HostPath: filepath.Join(dir, "gone"), Folder: "/新文件夹"})
	wantError(t, err, "机器上没有这个文件")
	var folders int
	_ = env.App.Deps.DB.QueryRow("SELECT count(*) FROM drive_items").Scan(&folders)
	if folders != 0 {
		t.Fatal("a missing file left folders behind")
	}

	// Hidden and trashed items do not exist here.
	up := mustAct(t, env, "drive.upload_base64", map[string]any{"name": "secret.txt", "parentPath": "/私密", "dataBase64": base64.StdEncoding.EncodeToString([]byte("secret"))})
	secret := id(up, "id")
	for _, change := range []string{"hidden=1", "hidden=0,trashed_at=CURRENT_TIMESTAMP"} {
		if _, err := env.App.Deps.DB.Exec("UPDATE drive_items SET " + change); err != nil {
			t.Fatal(err)
		}
		target := filepath.Join(dir, "leak.txt")
		_, err = transfers.ToHost(ctx, contracts.HostDownload{HostID: hostID, ID: secret, HostPath: target})
		wantError(t, err, "云盘里没有这个文件")
		_, err = transfers.ToHost(ctx, contracts.HostDownload{HostID: hostID, DrivePath: "/私密/secret.txt", HostPath: target})
		wantError(t, err, "云盘里没有这个文件")
		if _, err = os.Stat(target); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("hidden content reached the machine")
		}
		root, err := transfers.ListFolder(ctx, "/")
		if err != nil || len(root.Entries) != 0 {
			t.Fatalf("listed %+v %v", root, err)
		}
		_, err = transfers.ListFolder(ctx, "/私密")
		wantError(t, err, "云盘里没有这个文件夹")
	}

	_, err = transfers.FromHost(ctx, contracts.HostUpload{HostID: hostID, HostPath: "/x", Folder: "/", Name: "a/b"})
	wantError(t, err, "文件名不正确")
	_, err = transfers.FromHost(ctx, contracts.HostUpload{HostID: "ssh:1", HostPath: "/x", Folder: "/"})
	wantError(t, err, "SSH")

	// Paired but not connected.
	env.Elevate()
	var pc struct{ Code string }
	env.MustDo(http.MethodPost, "/agents/pairing-codes", map[string]string{"name": "away", "kind": "server"}, &pc)
	offline, _, err := conn.Pair(ctx, env.Server.URL, pc.Code, protocol.Hello{OS: "linux", Arch: "amd64", Hostname: "away", Capabilities: []string{protocol.CapFiles}})
	if err != nil {
		t.Fatal(err)
	}
	_, err = transfers.FromHost(ctx, contracts.HostUpload{HostID: offline, HostPath: "/x", Folder: "/"})
	wantError(t, err, "机器离线")
	_, err = transfers.ToHost(ctx, contracts.HostDownload{HostID: offline, ID: secret, HostPath: "/x"})
	wantError(t, err, "云盘里没有这个文件") // the drive is checked first
}

// brokenHost answers every file stream with the same agent error, or goes
// silent after the header when fail is nil. ended reports how each silent
// stream was closed by the server.
func brokenHost(env *testutil.Env, fail error) (string, chan int) {
	ended := make(chan int, 4)
	id := env.Agent("server", []string{protocol.CapFiles}, func(c *conn.Client) {
		c.Handle(protocol.MethodFilesStat, func(context.Context, json.RawMessage) (any, error) {
			return nil, &protocol.Error{Code: protocol.CodeNotFound, Message: "no such file"}
		})
		c.HandleStream(protocol.MethodFilesRead, func(ctx context.Context, _ json.RawMessage, s *rpc.Stream) error {
			if fail != nil {
				return fail
			}
			_ = s.Send(ctx, []byte(`{"name":"big.bin","size":1000000}`))
			_ = s.Send(ctx, []byte("first piece"))
			<-ctx.Done()
			ended <- 0
			return nil
		})
		c.HandleStream(protocol.MethodFilesWrite, func(ctx context.Context, _ json.RawMessage, s *rpc.Stream) error {
			if fail != nil {
				return fail
			}
			// Take everything, never acknowledge.
			received := 0
			for {
				chunk, err := s.Recv(ctx)
				if err != nil {
					ended <- received
					return nil
				}
				received += len(chunk)
			}
		})
	})
	return id, ended
}

func TestTransferStallsCancelsAndErrors(t *testing.T) {
	env, m, transfers := transferEnv(t)
	up := mustAct(t, env, "drive.upload_base64", map[string]any{"name": "f.bin", "dataBase64": base64.StdEncoding.EncodeToString(randomBytes(200_000))})
	fileID := id(up, "id")
	before := driveFiles(t, env)
	hostID, ended := brokenHost(env, nil)
	ctx := context.Background()
	upload := contracts.HostUpload{HostID: hostID, HostPath: "/big.bin", Folder: "/"}
	download := contracts.HostDownload{HostID: hostID, ID: fileID, HostPath: "/tmp/f.bin"}
	closed := func() {
		t.Helper()
		select {
		case <-ended:
		case <-time.After(3 * time.Second):
			t.Fatal("the stream on the machine was not closed")
		}
	}
	leftovers := func() {
		t.Helper()
		if n := driveFiles(t, env); n != before {
			t.Fatalf("half a file stored: %d", n)
		}
		if entries, _ := os.ReadDir(env.App.Deps.Config.TmpDir()); len(entries) != 0 {
			t.Fatalf("temporary files left: %v", entries)
		}
	}

	// Silence.
	m.SetTransferTimingForTest(200*time.Millisecond, time.Minute)
	_, err := transfers.FromHost(ctx, upload)
	wantError(t, err, "传输超时")
	closed()
	leftovers()
	_, err = transfers.ToHost(ctx, download)
	wantError(t, err, "传输超时")
	closed()

	// The total limit, while each gap is still short.
	m.SetTransferTimingForTest(time.Minute, 300*time.Millisecond)
	_, err = transfers.FromHost(ctx, upload)
	wantError(t, err, "传输超时")
	closed()

	// The user stops.
	m.SetTransferTimingForTest(time.Minute, time.Minute)
	for _, run := range []func(context.Context) error{
		func(ctx context.Context) error { _, err := transfers.FromHost(ctx, upload); return err },
		func(ctx context.Context) error { _, err := transfers.ToHost(ctx, download); return err },
	} {
		stopped, cancel := context.WithCancel(ctx)
		time.AfterFunc(300*time.Millisecond, cancel)
		if err := run(stopped); !errors.Is(err, context.Canceled) {
			t.Fatalf("cancel: %v", err)
		}
		closed()
		leftovers()
	}

	for code, want := range map[string]string{
		"permission_denied": "没有权限",
		"not_found":         "机器上没有这个文件",
		"failed":            "磁盘空间不足",
	} {
		broken, _ := brokenHost(env, &protocol.Error{Code: code, Message: "write /x: no space left on device"})
		if code == "failed" {
			_, err = transfers.ToHost(ctx, contracts.HostDownload{HostID: broken, ID: fileID, HostPath: "/x"})
			wantError(t, err, want)
		}
		_, err = transfers.FromHost(ctx, contracts.HostUpload{HostID: broken, HostPath: "/x", Folder: "/"})
		wantError(t, err, want)
	}
}
