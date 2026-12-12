package infrastructure

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"

	aiapp "github.com/yyhuni/lunafox/server/internal/modules/aiworkbench/application"
	assets "github.com/yyhuni/lunafox/server/internal/modules/assetregistry/application"
	"golang.org/x/sys/unix"
)

const fileTestConversation = "11111111-1111-4111-8111-111111111111"

func fileTestWorkspace(t *testing.T, root, scope, id string) string {
	t.Helper()
	base, err := scopePath(scope, id)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, assets.DefaultTenantID, "user-1", "work", base)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	return dir
}

func writeWorkspaceFixture(t *testing.T, filename string, data []byte) {
	t.Helper()
	if err := os.WriteFile(filename, data, 0600); err != nil {
		t.Fatal(err)
	}
}

func TestWorkspaceFilesBrowseAndDownloadOriginal(t *testing.T) {
	for _, scope := range []string{"session", "task"} {
		t.Run(scope, func(t *testing.T) {
			root := t.TempDir()
			id := fileTestConversation
			if scope == "task" {
				id = "42"
			}
			dir := fileTestWorkspace(t, root, scope, id)
			if err := os.Mkdir(filepath.Join(dir, "reports"), 0700); err != nil {
				t.Fatal(err)
			}
			data := bytes.Repeat([]byte{0, 255, 128, '\n', 'A'}, 60000)
			writeWorkspaceFixture(t, filepath.Join(dir, "reports", "测试 report.bin"), data)
			store := NewChatFileStorage(root)
			page, err := store.ListWorkspaceFiles(context.Background(), 1, scope, id, "", 0, 50)
			if err != nil || len(page.Items) != 1 || page.Items[0].Kind != "directory" || page.Items[0].Path != "reports" {
				t.Fatalf("root: %+v, %v", page, err)
			}
			page, err = store.ListWorkspaceFiles(context.Background(), 1, scope, id, "reports", 0, 50)
			if err != nil || len(page.Items) != 1 || page.Items[0].Size != int64(len(data)) {
				t.Fatalf("reports: %+v, %v", page, err)
			}
			file, err := store.OpenWorkspaceFile(context.Background(), 1, scope, id, page.Items[0].Path)
			if err != nil {
				t.Fatal(err)
			}
			defer file.Reader.Close()
			got, err := io.ReadAll(file.Reader)
			if err != nil || !bytes.Equal(got, data) {
				t.Fatalf("download changed or truncated binary: size=%d, err=%v", len(got), err)
			}
		})
	}
}

func TestWorkspaceFilesPaginationAndMissingDirectory(t *testing.T) {
	root := t.TempDir()
	store := NewChatFileStorage(root)
	page, err := store.ListWorkspaceFiles(context.Background(), 1, "session", fileTestConversation, "", 0, 10)
	if err != nil || page.Items == nil || len(page.Items) != 0 {
		t.Fatalf("new workspace: %+v, %v", page, err)
	}
	if _, err := os.Stat(filepath.Join(root, assets.DefaultTenantID)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("listing must not create a workspace")
	}
	dir := fileTestWorkspace(t, root, "session", fileTestConversation)
	for i := 0; i < 103; i++ {
		writeWorkspaceFixture(t, filepath.Join(dir, fmt.Sprintf("report-%03d.md", i)), []byte("report"))
	}
	seen := map[string]bool{}
	cursor := 0
	for pages := 0; ; pages++ {
		if pages > 11 {
			t.Fatal("pagination did not finish")
		}
		page, err = store.ListWorkspaceFiles(context.Background(), 1, "session", fileTestConversation, "", cursor, 10)
		if err != nil || len(page.Items) > 10 {
			t.Fatalf("page: %+v, %v", page, err)
		}
		for _, item := range page.Items {
			if seen[item.Path] {
				t.Fatalf("duplicate %s", item.Path)
			}
			seen[item.Path] = true
		}
		if page.NextCursor == nil {
			break
		}
		if *page.NextCursor <= cursor {
			t.Fatal("cursor failed to advance")
		}
		cursor = *page.NextCursor
	}
	if len(seen) != 103 {
		t.Fatalf("got %d files", len(seen))
	}
	_, err = store.ListWorkspaceFiles(context.Background(), 1, "session", fileTestConversation, "removed", 0, 10)
	if !errors.Is(err, aiapp.ErrWorkspaceFileNotFound) {
		t.Fatalf("missing subdirectory: %v", err)
	}
}

func TestWorkspaceFilesRejectTraversalLinksAndSpecialFiles(t *testing.T) {
	root := t.TempDir()
	dir := fileTestWorkspace(t, root, "session", fileTestConversation)
	outside := t.TempDir()
	writeWorkspaceFixture(t, filepath.Join(outside, "private.txt"), []byte("private"))
	if err := os.Symlink(outside, filepath.Join(dir, "linked-directory")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "private.txt"), filepath.Join(dir, "linked-file")); err != nil {
		t.Fatal(err)
	}
	if err := unix.Mkfifo(filepath.Join(dir, "pipe"), 0600); err != nil {
		t.Fatal(err)
	}
	store := NewChatFileStorage(root)
	for _, relative := range []string{"../private.txt", "/etc/passwd", "a/../../private.txt", "a\\b", "a\x00b", "a\nb", "", "./private.txt"} {
		if err := store.DeleteWorkspaceFile(t.Context(), 1, "session", fileTestConversation, relative, "directory"); !errors.Is(err, aiapp.ErrInvalidInput) {
			t.Errorf("delete path %q: %v", relative, err)
		}
		_, err := store.OpenWorkspaceFile(context.Background(), 1, "session", fileTestConversation, relative)
		if !errors.Is(err, aiapp.ErrInvalidInput) {
			t.Errorf("path %q: %v", relative, err)
		}
	}
	for _, relative := range []string{"linked-file", "linked-directory/private.txt", "pipe", "missing.txt"} {
		if err := store.DeleteWorkspaceFile(t.Context(), 1, "session", fileTestConversation, relative, "file"); !errors.Is(err, aiapp.ErrWorkspaceFileNotFound) {
			t.Errorf("delete path %q: %v", relative, err)
		}
		_, err := store.OpenWorkspaceFile(context.Background(), 1, "session", fileTestConversation, relative)
		if !errors.Is(err, aiapp.ErrWorkspaceFileNotFound) {
			t.Errorf("path %q: %v", relative, err)
		}
	}
	page, err := store.ListWorkspaceFiles(context.Background(), 1, "session", fileTestConversation, "", 0, 50)
	if err != nil || len(page.Items) != 0 {
		t.Fatalf("links/special files listed: %+v, %v", page, err)
	}
	// Replacing the scope itself with a link must also fail, including links to
	// another conversation owned by the same user.
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, dir); err != nil {
		t.Fatal(err)
	}
	_, err = store.OpenWorkspaceFile(context.Background(), 1, "session", fileTestConversation, "private.txt")
	if !errors.Is(err, aiapp.ErrWorkspaceFileNotFound) {
		t.Fatalf("scope symlink: %v", err)
	}
	if err := store.DeleteWorkspaceFile(t.Context(), 1, "session", fileTestConversation, "private.txt", "file"); !errors.Is(err, aiapp.ErrWorkspaceFileNotFound) {
		t.Fatalf("delete through scope symlink: %v", err)
	}
}

func TestDeleteWorkspaceDirectoryKeepsSiblingsAndLinkTargets(t *testing.T) {
	root := t.TempDir()
	task := fileTestWorkspace(t, root, "task", "42")
	other := fileTestWorkspace(t, root, "session", fileTestConversation)
	store := NewChatFileStorage(root)
	subdir := filepath.Join(task, "reports", "第一期", "nested")
	if err := os.MkdirAll(subdir, 0700); err != nil {
		t.Fatal(err)
	}
	for i := range 300 {
		writeWorkspaceFixture(t, filepath.Join(subdir, fmt.Sprintf("%d.txt", i)), []byte("generated"))
	}
	writeWorkspaceFixture(t, filepath.Join(task, "reports", "keep"), []byte("sibling"))
	writeWorkspaceFixture(t, filepath.Join(other, "private"), []byte("other"))
	if err := os.Symlink(other, filepath.Join(subdir, "link")); err != nil {
		t.Fatal(err)
	}
	if err := store.DeleteWorkspaceFile(t.Context(), 1, "task", "42", "reports/第一期", "directory"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Dir(subdir)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("selected subtree remains: %v", err)
	}
	for _, name := range []string{filepath.Join(task, "reports", "keep"), filepath.Join(other, "private")} {
		if _, err := os.Stat(name); err != nil {
			t.Fatalf("unrelated file removed: %v", err)
		}
	}
}
