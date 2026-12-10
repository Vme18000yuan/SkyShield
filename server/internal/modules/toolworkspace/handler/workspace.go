package handler

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"
	"github.com/yyhuni/lunafox/server/internal/middleware"
	"github.com/yyhuni/lunafox/server/internal/modules/httpdto"
	app "github.com/yyhuni/lunafox/server/internal/modules/toolworkspace/application"
)

type Application interface {
	Get(context.Context, int, string) (app.Workspace, error)
	Save(context.Context, int, string, app.Update) (app.Workspace, error)
}
type Handler struct{ app Application }

func New(app Application) *Handler { return &Handler{app: app} }

// GET /v1/toolWorkspaces/:workspace
// PUT /v1/toolWorkspaces/:workspace
func (h *Handler) Workspace(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	user, ok := middleware.GetUserID(c)
	if !ok {
		httpdto.Unauthorized(c, "Not authenticated")
		return
	}
	// Bind delayed browser autosaves to the account that edited the document.
	// A token refresh/account switch must never save it under a different user.
	if c.GetHeader("X-Workspace-Owner") != strconv.Itoa(user) {
		httpdto.Forbidden(c, "Workspace account changed")
		return
	}
	var out app.Workspace
	var err error
	if c.Request.Method == http.MethodGet {
		out, err = h.app.Get(c.Request.Context(), user, c.Param("workspace"))
	} else {
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, app.MaxDocumentBytes+4096)
		var input app.Update
		decoder := json.NewDecoder(c.Request.Body)
		decoder.DisallowUnknownFields()
		decodeErr := decoder.Decode(&input)
		if decodeErr == nil {
			decodeErr = decoder.Decode(new(any))
			if decodeErr == io.EOF {
				decodeErr = nil
			} else if decodeErr == nil {
				decodeErr = app.ErrInvalid
			}
		}
		if decodeErr != nil {
			var limit *http.MaxBytesError
			if errors.As(decodeErr, &limit) {
				httpdto.ErrorWithStatus(c, 413, "WORKSPACE_TOO_LARGE", "RESOURCE_EXHAUSTED", "Workspace exceeds 32 MiB")
				return
			}
			httpdto.BadRequest(c, "Invalid workspace document")
			return
		}
		out, err = h.app.Save(c.Request.Context(), user, c.Param("workspace"), input)
	}
	switch {
	case errors.Is(err, app.ErrTooLarge):
		httpdto.ErrorWithStatus(c, 413, "WORKSPACE_TOO_LARGE", "RESOURCE_EXHAUSTED", "Workspace exceeds 32 MiB")
	case errors.Is(err, app.ErrInvalid):
		httpdto.BadRequest(c, "Invalid workspace document")
	case errors.Is(err, app.ErrForbidden):
		httpdto.Forbidden(c, "Workspace access denied")
	case errors.Is(err, app.ErrConflict):
		httpdto.Conflict(c, "Workspace changed in another window; reload before saving")
	case err != nil:
		httpdto.InternalError(c, "Workspace could not be saved or loaded")
	default:
		out.Name = httpdto.ToolWorkspaceName(c.Param("workspace"))
		httpdto.Success(c, out)
	}
}
