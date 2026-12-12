package infrastructure

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	aiapp "github.com/yyhuni/lunafox/server/internal/modules/aiworkbench/application"
	assets "github.com/yyhuni/lunafox/server/internal/modules/assetregistry/application"
	"golang.org/x/sys/unix"
)

var _ aiapp.WorkspaceFileStorage = (*ChatFileStorage)(nil)

func workspaceFileError(err error) error {
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, fs.ErrPermission) || errors.Is(err, unix.ELOOP) || errors.Is(err, unix.ENOTDIR) {
		return aiapp.ErrWorkspaceFileNotFound
	}
	return err
}

func openWorkspaceDirectoryAt(parent *os.File, name string) (*os.File, error) {
	fd, err := unix.Openat(int(parent.Fd()), name, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), name), nil
}

// Walk open directory descriptors without following symlinks, including the
// tenant/user/scope ancestors. Renames cannot redirect an already opened parent.
func (s *ChatFileStorage) workspaceDirectory(ctx context.Context, user int, scope, id, directory string) (*os.File, error) {
	if _, err := s.workspace(user); err != nil {
		return nil, err
	}
	base, err := scopePath(scope, id)
	if err != nil || (scope != "session" && scope != "task") || !aiapp.ValidWorkspacePath(directory, true) {
		return nil, aiapp.ErrInvalidInput
	}
	current, err := os.Open(s.root)
	if err != nil {
		return nil, workspaceFileError(err)
	}
	parts := []string{assets.DefaultTenantID, fmt.Sprintf("user-%d", user), "work"}
	parts = append(parts, strings.Split(filepath.ToSlash(base), "/")...)
	if directory != "" {
		parts = append(parts, strings.Split(directory, "/")...)
	}
	for _, part := range parts {
		if err := ctx.Err(); err != nil {
			current.Close()
			return nil, err
		}
		next, err := openWorkspaceDirectoryAt(current, part)
		current.Close()
		if err != nil {
			return nil, workspaceFileError(err)
		}
		current = next
	}
	return current, nil
}

func (s *ChatFileStorage) ListWorkspaceFiles(ctx context.Context, user int, scope, id, directory string, cursor, pageSize int) (aiapp.WorkspaceFilePage, error) {
	out := aiapp.WorkspaceFilePage{Items: []aiapp.WorkspaceFile{}}
	dir, err := s.workspaceDirectory(ctx, user, scope, id, directory)
	if err != nil {
		if directory == "" && errors.Is(err, aiapp.ErrWorkspaceFileNotFound) {
			return out, nil // a new conversation may not have a workspace yet
		}
		return out, err
	}
	defer dir.Close()
	for remaining := cursor; remaining > 0; {
		if err := ctx.Err(); err != nil {
			return out, err
		}
		names, err := dir.Readdirnames(min(remaining, 100))
		remaining -= len(names)
		if err == io.EOF {
			return out, nil
		}
		if err != nil {
			return out, err
		}
	}
	names, err := dir.Readdirnames(pageSize + 1)
	if err != nil && err != io.EOF {
		return out, err
	}
	if len(names) > pageSize {
		next := cursor + pageSize
		out.NextCursor = &next
		names = names[:pageSize]
	}
	for _, name := range names {
		if err := ctx.Err(); err != nil {
			return out, err
		}
		relative := path.Join(directory, name)
		if !aiapp.ValidWorkspacePath(relative, false) {
			continue
		}
		var stat unix.Stat_t
		if err := unix.Fstatat(int(dir.Fd()), name, &stat, unix.AT_SYMLINK_NOFOLLOW); err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				continue // a running agent may remove or rename an artifact
			}
			return out, workspaceFileError(err)
		}
		kind := "file"
		switch stat.Mode & unix.S_IFMT {
		case unix.S_IFDIR:
			kind = "directory"
		case unix.S_IFREG:
		default:
			continue
		}
		out.Items = append(out.Items, aiapp.WorkspaceFile{DisplayName: name, Path: relative, Kind: kind, Size: stat.Size, ModifiedAt: time.Unix(stat.Mtim.Sec, stat.Mtim.Nsec).UTC()})
	}
	sort.Slice(out.Items, func(i, j int) bool {
		if out.Items[i].Kind != out.Items[j].Kind {
			return out.Items[i].Kind == "directory"
		}
		return out.Items[i].DisplayName < out.Items[j].DisplayName
	})
	return out, nil
}

func (s *ChatFileStorage) workspaceParent(ctx context.Context, user int, scope, id, relative string) (*os.File, error) {
	if !aiapp.ValidWorkspacePath(relative, false) {
		return nil, aiapp.ErrInvalidInput
	}
	directory, _ := path.Split(relative)
	return s.workspaceDirectory(ctx, user, scope, id, strings.TrimSuffix(directory, "/"))
}

func (s *ChatFileStorage) OpenWorkspaceFile(ctx context.Context, user int, scope, id, relative string) (*aiapp.WorkspaceDownload, error) {
	dir, err := s.workspaceParent(ctx, user, scope, id, relative)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	name := path.Base(relative)
	fd, err := unix.Openat(int(dir.Fd()), name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, workspaceFileError(err)
	}
	file := os.NewFile(uintptr(fd), name)
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		file.Close()
		return nil, aiapp.ErrWorkspaceFileNotFound
	}
	return &aiapp.WorkspaceDownload{File: aiapp.WorkspaceFile{DisplayName: name, Path: relative, Kind: "file", Size: info.Size(), ModifiedAt: info.ModTime().UTC()}, Reader: file}, nil
}

func (s *ChatFileStorage) DeleteWorkspaceFile(ctx context.Context, user int, scope, id, relative, kind string) error {
	parent, err := s.workspaceParent(ctx, user, scope, id, relative)
	if err != nil {
		return err
	}
	defer parent.Close()
	name := path.Base(relative)
	var stat unix.Stat_t
	if err := unix.Fstatat(int(parent.Fd()), name, &stat, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return workspaceFileError(err)
	}
	// A stale file selection must never turn into a recursive deletion.
	switch stat.Mode & unix.S_IFMT {
	case unix.S_IFREG:
		if kind != "file" {
			return aiapp.ErrWorkspaceFileChanged
		}
		return workspaceFileError(unix.Unlinkat(int(parent.Fd()), name, 0))
	case unix.S_IFDIR:
		if kind != "directory" {
			return aiapp.ErrWorkspaceFileChanged
		}
		return workspaceFileError(removeWorkspaceDirectory(ctx, parent, name))
	default:
		return aiapp.ErrWorkspaceFileNotFound
	}
}

// Walk only pinned directory descriptors. Unlink nested symlinks themselves
// without entering their targets, even when a writer replaces an entry.
func removeWorkspaceDirectory(ctx context.Context, parent *os.File, name string) error {
	dir, err := openWorkspaceDirectoryAt(parent, name)
	if err != nil {
		return err
	}
	defer dir.Close()
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		names, err := dir.Readdirnames(128)
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		for _, child := range names {
			err := unix.Unlinkat(int(dir.Fd()), child, 0)
			if errors.Is(err, unix.EISDIR) {
				err = removeWorkspaceDirectory(ctx, dir, child)
			}
			if err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
		}
	}
	return unix.Unlinkat(int(parent.Fd()), name, unix.AT_REMOVEDIR)
}
