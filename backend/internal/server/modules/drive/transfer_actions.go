package drive

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/j0x3n/x-console/backend/internal/server/actions"
	"github.com/j0x3n/x-console/backend/internal/server/contracts"
	"github.com/j0x3n/x-console/backend/internal/server/httpx"
	"github.com/j0x3n/x-console/backend/internal/server/module"
)

// B272: the panel assistant moves files without going through an agent bound
// to the machine. Both read or write any path there, hence Dangerous.

const hostSchema = `"host":{"type":"string","description":"Machine id or name."}`

func (m *Module) registerTransferActions() {
	m.d.Actions.Register(actions.Action{Name: "drive.transfer_from_host", Title: "从机器传文件到云盘", Effect: actions.Dangerous,
		Description: "Stream one file (up to 1 GB) from a machine into the cloud drive. hostPath is the full path on the machine, " +
			"driveFolder the drive folder such as /Photos (/ is the root, missing folders are created). Does not overwrite: see onConflict. " +
			"Ask the user when the source path or the destination is unknown.",
		Input: actions.Schema(`{"type":"object","properties":{` + hostSchema + `,"hostPath":{"type":"string"},"driveFolder":{"type":"string"},"name":{"type":"string","description":"New file name. Default: keep the name."},` + conflictSchema + `},"required":["host","hostPath","driveFolder"],"additionalProperties":false}`),
		Run:   m.actionFromHost})
	m.d.Actions.Register(actions.Action{Name: "drive.transfer_to_host", Title: "从云盘传文件到机器", Effect: actions.Dangerous,
		Description: "Stream one drive file onto a machine. Name the file with driveId or drivePath. hostPath is the full target path on the machine; " +
			"end it with a slash to keep the file name. An existing file is only replaced when overwrite is true.",
		Input: actions.Schema(`{"type":"object","properties":{` + hostSchema + `,"driveId":{"type":"integer"},"drivePath":{"type":"string"},"hostPath":{"type":"string"},"overwrite":{"type":"boolean"}},"required":["host","hostPath"],"additionalProperties":false}`),
		Run:   m.actionToHost})
}

// hostID resolves a machine id or name.
func (m *Module) hostID(ctx context.Context, ref string) (string, error) {
	hosts, ok := module.Lookup[contracts.Hosts](m.d.Registry, contracts.HostsKey)
	if !ok {
		return "", httpx.ErrNotLive
	}
	list, err := hosts.Summaries(ctx)
	if err != nil {
		return "", err
	}
	ref = strings.TrimSpace(ref)
	for _, h := range list {
		if h.ID == ref {
			return h.ID, nil
		}
	}
	for _, h := range list {
		if strings.EqualFold(h.Name, ref) {
			return h.ID, nil
		}
	}
	return "", httpx.Invalid("没有这台机器: " + ref)
}

func (m *Module) actionFromHost(ctx context.Context, raw json.RawMessage) (any, error) {
	var in struct {
		Host        string `json:"host"`
		HostPath    string `json:"hostPath"`
		DriveFolder string `json:"driveFolder"`
		Name        string `json:"name"`
		OnConflict  string `json:"onConflict"`
	}
	if err := actionInput(raw, &in); err != nil {
		return nil, err
	}
	id, err := m.hostID(ctx, in.Host)
	if err != nil {
		return nil, err
	}
	return hostTransfers{m}.FromHost(ctx, contracts.HostUpload{HostID: id, HostPath: in.HostPath, Folder: in.DriveFolder, Name: in.Name, OnConflict: in.OnConflict})
}

func (m *Module) actionToHost(ctx context.Context, raw json.RawMessage) (any, error) {
	var in struct {
		Host      string `json:"host"`
		DriveID   int64  `json:"driveId"`
		DrivePath string `json:"drivePath"`
		HostPath  string `json:"hostPath"`
		Overwrite bool   `json:"overwrite"`
	}
	if err := actionInput(raw, &in); err != nil {
		return nil, err
	}
	id, err := m.hostID(ctx, in.Host)
	if err != nil {
		return nil, err
	}
	return hostTransfers{m}.ToHost(ctx, contracts.HostDownload{HostID: id, ID: in.DriveID, DrivePath: in.DrivePath, HostPath: in.HostPath, Overwrite: in.Overwrite})
}
