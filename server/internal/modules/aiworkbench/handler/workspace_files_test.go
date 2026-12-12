package handler_test

import (
	"bytes"
	"context"
	"encoding/json"
	"mime"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/yyhuni/lunafox/server/internal/auth"
	aiapp "github.com/yyhuni/lunafox/server/internal/modules/aiworkbench/application"
	"github.com/yyhuni/lunafox/server/internal/modules/aiworkbench/handler"
	"github.com/yyhuni/lunafox/server/internal/modules/aiworkbench/infrastructure"
	"github.com/yyhuni/lunafox/server/internal/modules/aiworkbench/router"
	assets "github.com/yyhuni/lunafox/server/internal/modules/assetregistry/application"
)

const testFileConversation = "11111111-1111-4111-8111-111111111111"

type fileScopeAccess struct{ calls int }

type workspaceRecorder struct {
	*httptest.ResponseRecorder
	writeDeadline *time.Time
}

func (w *workspaceRecorder) SetWriteDeadline(deadline time.Time) error {
	w.writeDeadline = &deadline
	return nil
}

func (a *fileScopeAccess) AuthorizeAttachmentScope(_ context.Context, user int, scope, id string) error {
	a.calls++
	if user == 1 && (scope == "session" && id == testFileConversation || scope == "task" && id == "42") {
		return nil
	}
	return aiapp.ErrConversationNotFound
}

func (a *fileScopeAccess) DeleteWorkspaceAttachments(_ context.Context, _ int, _, _, _ string, remove func() error) error {
	return remove()
}

func TestWorkspaceFileHTTPContract(t *testing.T) {
	gin.SetMode(gin.TestMode)
	root := t.TempDir()
	filename := "测试 report.bin"
	data := bytes.Repeat([]byte{0, 255, 127, 'a'}, 70000)
	for _, scope := range []string{"sessions/" + testFileConversation, "tasks/42"} {
		dir := filepath.Join(root, assets.DefaultTenantID, "user-1", "work", scope, "reports")
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, filename), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	// Denied resources also have real files; a missing file must not mask a
	// missing ownership check in download tests.
	for _, scope := range []string{"user-2/work/sessions/" + testFileConversation, "user-2/work/tasks/42", "user-1/work/tasks/43"} {
		dir := filepath.Join(root, assets.DefaultTenantID, scope, "reports")
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, filename), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	access := &fileScopeAccess{}
	h := handler.NewConversationHandler(nil)
	h.SetWorkspaceFiles(aiapp.NewWorkspaceFilesFacade(access, infrastructure.NewChatFileStorage(root)))
	engine := gin.New()
	engine.Use(func(c *gin.Context) {
		switch c.GetHeader("X-Test-User") {
		case "owner":
			c.Set("userClaims", &auth.Claims{UserID: 1})
		case "other":
			c.Set("userClaims", &auth.Claims{UserID: 2})
		}
		c.Next()
	})
	group := engine.Group("/v1")
	router.RegisterAIWorkbenchRoutes(group, h)
	// Exercise registration alongside the existing task routes (Gin wildcard
	// conflicts otherwise only show up when the full server starts).
	router.RegisterAITaskRoutes(group, &handler.TaskHandler{})
	do := func(method, target, user, byteRange string) *workspaceRecorder {
		req := httptest.NewRequest(method, target, nil)
		req.Header.Set("X-Test-User", user)
		if byteRange != "" {
			req.Header.Set("Range", byteRange)
		}
		res := &workspaceRecorder{ResponseRecorder: httptest.NewRecorder()}
		engine.ServeHTTP(res, req)
		return res
	}
	request := func(target, user, byteRange string) *workspaceRecorder {
		return do(http.MethodGet, target, user, byteRange)
	}
	for _, base := range []string{"/v1/aiConversations/" + testFileConversation, "/v1/aiTasks/42"} {
		t.Run(base, func(t *testing.T) {
			res := request(base+"/files?path=reports", "owner", "")
			var page aiapp.WorkspaceFilePage
			if res.Code != 200 || json.Unmarshal(res.Body.Bytes(), &page) != nil || len(page.Items) != 1 || page.Items[0].Path != "reports/"+filename {
				t.Fatalf("list: %d %s", res.Code, res.Body.String())
			}
			download := base + "/files/download?path=" + url.QueryEscape(page.Items[0].Path)
			res = request(download, "owner", "")
			if res.Code != 200 || !bytes.Equal(res.Body.Bytes(), data) {
				t.Fatalf("download: code=%d bytes=%d", res.Code, res.Body.Len())
			}
			if res.writeDeadline == nil || !res.writeDeadline.IsZero() {
				t.Fatal("download retained the server's short write deadline")
			}
			media, params, err := mime.ParseMediaType(res.Header().Get("Content-Disposition"))
			if err != nil || media != "attachment" || params["filename"] != filename {
				t.Fatalf("filename header: %s", res.Header())
			}
			if res.Header().Get("Content-Type") != "application/octet-stream" || res.Header().Get("X-Content-Type-Options") != "nosniff" || res.Header().Get("Cache-Control") != "no-store" {
				t.Fatalf("download headers: %s", res.Header())
			}
			res = request(download, "owner", "bytes=10-19")
			if res.Code != 206 || !bytes.Equal(res.Body.Bytes(), data[10:20]) {
				t.Fatalf("range: %d %s", res.Code, res.Body.String())
			}
			for _, suffix := range []string{"/files", "/files/download?path=reports/" + url.QueryEscape(filename)} {
				if res := request(base+suffix, "other", ""); res.Code != 404 {
					t.Fatalf("other owner: %d", res.Code)
				}
				before := access.calls
				if res := request(base+suffix, "", ""); res.Code != 401 {
					t.Fatalf("anonymous: %d", res.Code)
				}
				if access.calls != before {
					t.Fatal("anonymous request reached workspace access")
				}
			}
		})
	}
	for _, target := range []string{
		"/v1/aiTasks/42/files?pageSize=101", "/v1/aiTasks/42/files?cursor=-1", "/v1/aiTasks/42/files?path=..",
		"/v1/aiTasks/42/files/download?path=%2Fetc%2Fpasswd", "/v1/aiTasks/42/files/download?path=..%2Fsecret", "/v1/aiTasks/42/files/download",
		"/v1/aiTasks/042/files", "/v1/aiConversations/not-a-uuid/files",
	} {
		before := access.calls
		if res := request(target, "owner", ""); res.Code != 400 {
			t.Errorf("invalid request %s: %d %s", target, res.Code, res.Body.String())
		}
		if access.calls != before {
			t.Error("invalid request reached workspace access")
		}
	}
	for _, target := range []string{"/v1/aiTasks/43/files", "/v1/aiTasks/43/files/download?path=reports/" + url.QueryEscape(filename), "/v1/aiTasks/42/files/download?path=missing", "/v1/aiTasks/42/files/download?path=reports"} {
		if res := request(target, "owner", ""); res.Code != 404 {
			t.Errorf("missing resource %s: %d", target, res.Code)
		}
	}
	for _, base := range []string{"/v1/aiConversations/" + testFileConversation, "/v1/aiTasks/42"} {
		remove := func(query, user string, want int) {
			t.Helper()
			res := do(http.MethodDelete, base+"/files?"+query, user, "")
			if res.Code != want {
				t.Fatalf("delete %s/%s as %q: %d %s", base, query, user, res.Code, res.Body.String())
			}
		}
		before := access.calls
		for _, query := range []string{"kind=directory", "kind=directory&path=.", "path=../outside&kind=file", "path=reports", "path=reports&kind=unknown"} {
			remove(query, "owner", http.StatusBadRequest)
		}
		remove("path=reports&kind=directory", "", http.StatusUnauthorized)
		if access.calls != before {
			t.Fatal("invalid or anonymous delete reached workspace access")
		}
		remove("path=reports&kind=directory", "other", http.StatusNotFound)
		remove("path=reports&kind=file", "owner", http.StatusConflict)
		filePath := "path=" + url.QueryEscape("reports/"+filename)
		remove(filePath+"&kind=directory", "owner", http.StatusConflict)
		remove(filePath+"&kind=file", "owner", http.StatusOK)
		if res := request(base+"/files/download?"+filePath, "owner", ""); res.Code != http.StatusNotFound {
			t.Fatalf("deleted file remains downloadable: %d", res.Code)
		}
		remove("path=reports&kind=directory", "owner", http.StatusOK)
		remove("path=reports&kind=directory", "owner", http.StatusNotFound)
	}
}
