package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/yyhuni/lunafox/server/internal/auth"
	app "github.com/yyhuni/lunafox/server/internal/modules/toolworkspace/application"
)

type workspaceStoreStub struct {
	calls  int
	user   int
	err    error
	update app.Update
}

func (s *workspaceStoreStub) Get(_ context.Context, user int, kind string) (app.Workspace, error) {
	s.calls++
	s.user = user
	return app.Workspace{Document: json.RawMessage("null")}, s.err
}
func (s *workspaceStoreStub) Save(_ context.Context, user int, kind string, input app.Update) (app.Workspace, error) {
	s.calls++
	s.user = user
	s.update = input
	return app.Workspace{Revision: input.Revision + 1, MutationID: input.MutationID, Document: input.Document}, s.err
}

func TestPersonalWorkspaceHTTPAdmissionAndRoundTrip(t *testing.T) {
	gin.SetMode(gin.TestMode)
	store := &workspaceStoreStub{}
	h := New(app.NewService(store))
	engine := gin.New()
	engine.Use(func(c *gin.Context) {
		if c.GetHeader("X-Test-Authenticated") == "yes" {
			c.Set("userClaims", &auth.Claims{UserID: 7})
		}
	})
	engine.GET("/v1/toolWorkspaces/:workspace", h.Workspace)
	engine.PUT("/v1/toolWorkspaces/:workspace", h.Workspace)
	request := func(method, path, body, owner, authenticated string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("X-Workspace-Owner", owner)
		r.Header.Set("X-Test-Authenticated", authenticated)
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, r)
		return w
	}
	for _, method := range []string{http.MethodGet, http.MethodPut} {
		for _, user := range []struct {
			owner, authenticated string
			status               int
		}{{"7", "", 401}, {"8", "yes", 403}, {"", "yes", 403}} {
			before := store.calls
			w := request(method, "/v1/toolWorkspaces/notebook", "{}", user.owner, user.authenticated)
			if w.Code != user.status || store.calls != before {
				t.Fatalf("account admission: status=%d calls=%d", w.Code, store.calls)
			}
		}
	}
	const input = `{"revision":0,"mutationId":"11111111-1111-4111-8111-111111111111","document":{"version":1,"text":"line\r\n中文\u0000"}}`
	w := request(http.MethodPut, "/v1/toolWorkspaces/notebook", input, "7", "yes")
	if w.Code != 200 || store.user != 7 || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("save: %d %s", w.Code, w.Body.String())
	}
	var saved app.Workspace
	if json.Unmarshal(w.Body.Bytes(), &saved) != nil || saved.Name != "toolWorkspaces/notebook" || saved.Revision != 1 || !strings.Contains(string(saved.Document), `\u0000`) {
		t.Fatalf("round trip: %s", w.Body.String())
	}
	for _, body := range []string{`{}`, input + `{}`, strings.Replace(input, `"revision":0`, `"revision":-1`, 1), strings.Replace(input, `"version":1`, `"version":2`, 1), strings.Replace(input, `"revision":0`, `"ownerUserId":8,"revision":0`, 1)} {
		before := store.calls
		w = request(http.MethodPut, "/v1/toolWorkspaces/repeater", body, "7", "yes")
		if w.Code != 400 || store.calls != before {
			t.Fatalf("invalid body accepted: %d %s", w.Code, w.Body.String())
		}
	}
	w = request(http.MethodGet, "/v1/toolWorkspaces/unknown", "", "7", "yes")
	if w.Code != 400 {
		t.Fatal("unknown scope accepted")
	}
	for _, extra := range []int{100, 8192} {
		before := store.calls
		body := `{"revision":0,"mutationId":"11111111-1111-4111-8111-111111111111","document":{"version":1,"text":"` + strings.Repeat("x", app.MaxDocumentBytes+extra) + `"}}`
		w = request(http.MethodPut, "/v1/toolWorkspaces/notebook", body, "7", "yes")
		if w.Code != http.StatusRequestEntityTooLarge || store.calls != before {
			t.Fatalf("oversize document reached store: status=%d calls=%d", w.Code, store.calls)
		}
	}
	for _, failure := range []struct {
		err  error
		code int
	}{{app.ErrForbidden, 403}, {app.ErrConflict, 409}} {
		store.err = failure.err
		w = request(http.MethodPut, "/v1/toolWorkspaces/notebook", input, "7", "yes")
		if w.Code != failure.code {
			t.Fatalf("error status=%d", w.Code)
		}
	}
}
