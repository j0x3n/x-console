package contracts

import (
	"context"
	"errors"
	"io"
	"time"
)

// DriveFilesKey is where the drive module registers DriveFiles (B146).
const DriveFilesKey = "drive.files"

// ErrDriveNotFound is returned when a file or folder does not exist, is in the
// trash or is hidden. Callers treat all three the same.
var ErrDriveNotFound = errors.New("drive: not found")

// ErrDriveChanged is returned by ReplaceContent when the file changed after it was read.
var ErrDriveChanged = errors.New("drive: file changed")

// DriveFile is one file in the drive.
type DriveFile struct {
	ID         int64
	ParentID   int64 // 0 for the drive root
	ParentName string
	Name       string
	Size       int64
	Mime       string
	SHA256     string
	UpdatedAt  time.Time
}

// DriveFolder is one folder in the drive.
type DriveFolder struct {
	ID   int64
	Name string
	Path string // "/音乐/周杰伦"
}

// DriveFiles lets other modules read the drive without knowing how it stores
// content. Hidden (vault) and trashed items are never visible through it,
// whatever the vault lock state is.
type DriveFiles interface {
	// File returns a file. Folders return ErrDriveNotFound.
	File(ctx context.Context, id int64) (DriveFile, error)
	// Folder returns a folder.
	Folder(ctx context.Context, id int64) (DriveFolder, error)
	// Open opens a file's content.
	Open(ctx context.Context, id int64) (io.ReadSeekCloser, DriveFile, error)
	// ListFiles returns every file under the given folders, at any depth.
	// exts are lower-case extensions with the dot (".mp3"); empty means all.
	ListFiles(ctx context.Context, folderIDs []int64, exts []string) ([]DriveFile, error)
	// ReplaceContent swaps a file's content for the file at path. The name and
	// place stay, no old version is kept (B148 writes tags back this way). It
	// fails with ErrDriveChanged when the file is no longer the one with hash
	// expectSHA256, so a write based on a stale read cannot overwrite a newer upload.
	ReplaceContent(ctx context.Context, id int64, path, expectSHA256 string) (DriveFile, error)
}

// ---- B272: files between a machine and the drive ----

// DriveTransfersKey is where the drive module registers DriveTransfers.
const DriveTransfersKey = "drive.transfers"

// MaxHostFile is the largest file moved between the panel and a machine.
const MaxHostFile = 1 << 30

// DriveEntry is one item of a drive folder.
type DriveEntry struct {
	ID        int64     `json:"id"`
	Name      string    `json:"name"`
	IsDir     bool      `json:"isDir"`
	Size      int64     `json:"size"`
	UpdatedAt time.Time `json:"updatedAt"`
}

// DriveListing is the content of one drive folder.
type DriveListing struct {
	Path      string       `json:"path"`
	Entries   []DriveEntry `json:"entries"`
	Truncated bool         `json:"truncated,omitempty"`
}

// HostUpload stores a file of a machine in the drive.
type HostUpload struct {
	HostID     string
	HostPath   string
	Folder     string // "/照片"; "/" is the root. Missing folders are created.
	Name       string // empty keeps the file's name
	OnConflict string // "fail" (default) or "rename"
}

// HostDownload writes a drive file to a machine. Set ID or DrivePath.
type HostDownload struct {
	ID        int64
	DrivePath string
	HostID    string
	HostPath  string // a path ending in a separator keeps the file's name
	Overwrite bool   // replace a file that is already at HostPath
}

// HostTransfer is a finished transfer.
type HostTransfer struct {
	ID        int64  `json:"driveId"`
	DrivePath string `json:"drivePath"`
	HostPath  string `json:"hostPath"`
	Size      int64  `json:"size"`
}

// DriveTransfers streams files between machines and the drive. The content is
// never held in memory as a whole. Hidden and trashed items are never visible
// through it. Errors are written for the user.
type DriveTransfers interface {
	ListFolder(ctx context.Context, path string) (DriveListing, error)
	FromHost(ctx context.Context, in HostUpload) (HostTransfer, error)
	ToHost(ctx context.Context, in HostDownload) (HostTransfer, error)
}
