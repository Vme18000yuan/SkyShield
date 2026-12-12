package application

import (
	"context"
	"errors"
	"io"
	"path"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

var ErrWorkspaceFileNotFound = errors.New("workspace file not found")
var ErrWorkspaceFileChanged = errors.New("workspace entry type changed")

type WorkspaceFile struct {
	DisplayName string    `json:"displayName"`
	Path        string    `json:"path"`
	Kind        string    `json:"kind"`
	Size        int64     `json:"size"`
	ModifiedAt  time.Time `json:"modifiedAt"`
}

type WorkspaceFilePage struct {
	Items      []WorkspaceFile `json:"items"`
	NextCursor *int            `json:"nextCursor,omitempty"`
}

type WorkspaceDownload struct {
	File   WorkspaceFile
	Reader io.ReadSeekCloser
}

type WorkspaceFileAccess interface {
	AuthorizeAttachmentScope(context.Context, int, string, string) error
	DeleteWorkspaceAttachments(ctx context.Context, user int, scope, id, relative string, remove func() error) error
}

type WorkspaceFileStorage interface {
	ListWorkspaceFiles(context.Context, int, string, string, string, int, int) (WorkspaceFilePage, error)
	OpenWorkspaceFile(context.Context, int, string, string, string) (*WorkspaceDownload, error)
	DeleteWorkspaceFile(ctx context.Context, user int, scope, id, relative, kind string) error
}

type WorkspaceFilesFacade struct {
	access WorkspaceFileAccess
	files  WorkspaceFileStorage
}

func NewWorkspaceFilesFacade(access WorkspaceFileAccess, files WorkspaceFileStorage) *WorkspaceFilesFacade {
	return &WorkspaceFilesFacade{access: access, files: files}
}

// ValidWorkspacePath accepts only canonical paths relative to the selected scope.
func ValidWorkspacePath(value string, directory bool) bool {
	if value == "" {
		return directory
	}
	return len(value) <= 4096 && utf8.ValidString(value) && !strings.ContainsAny(value, "\\\x00\r\n") &&
		!path.IsAbs(value) && path.Clean(value) == value && value != "." && value != ".." && !strings.HasPrefix(value, "../")
}

func (f *WorkspaceFilesFacade) authorize(ctx context.Context, user int, scope, id string) error {
	if user <= 0 || f == nil || f.access == nil || f.files == nil {
		return ErrInvalidInput
	}
	switch scope {
	case "session":
		if !validConversationID(id) {
			return ErrInvalidInput
		}
	case "task":
		value, err := strconv.ParseInt(id, 10, 64)
		if err != nil || value <= 0 || strconv.FormatInt(value, 10) != id {
			return ErrInvalidInput
		}
	default:
		return ErrInvalidInput
	}
	return f.access.AuthorizeAttachmentScope(ctx, user, scope, id)
}

func (f *WorkspaceFilesFacade) List(ctx context.Context, user int, scope, id, directory string, cursor, pageSize int) (WorkspaceFilePage, error) {
	if !ValidWorkspacePath(directory, true) || cursor < 0 || pageSize < 1 || pageSize > 100 {
		return WorkspaceFilePage{}, ErrInvalidInput
	}
	if err := f.authorize(ctx, user, scope, id); err != nil {
		return WorkspaceFilePage{}, err
	}
	return f.files.ListWorkspaceFiles(ctx, user, scope, id, directory, cursor, pageSize)
}

func (f *WorkspaceFilesFacade) Download(ctx context.Context, user int, scope, id, relative string) (*WorkspaceDownload, error) {
	if !ValidWorkspacePath(relative, false) {
		return nil, ErrInvalidInput
	}
	if err := f.authorize(ctx, user, scope, id); err != nil {
		return nil, err
	}
	return f.files.OpenWorkspaceFile(ctx, user, scope, id, relative)
}

func (f *WorkspaceFilesFacade) Delete(ctx context.Context, user int, scope, id, relative, kind string) error {
	if !ValidWorkspacePath(relative, false) || (kind != "file" && kind != "directory") {
		return ErrInvalidInput
	}
	if err := f.authorize(ctx, user, scope, id); err != nil {
		return err
	}
	remove := func() error {
		return f.files.DeleteWorkspaceFile(ctx, user, scope, id, relative, kind)
	}
	if relative == "uploads" || strings.HasPrefix(relative, "uploads/") {
		return f.access.DeleteWorkspaceAttachments(ctx, user, scope, id, relative, remove)
	}
	return remove()
}
