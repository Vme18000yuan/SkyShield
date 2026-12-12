package handler

import (
	"errors"
	"mime"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	aiapp "github.com/yyhuni/lunafox/server/internal/modules/aiworkbench/application"
	"github.com/yyhuni/lunafox/server/internal/modules/httpdto"
)

func (h *ConversationHandler) SetWorkspaceFiles(files *aiapp.WorkspaceFilesFacade) { h.files = files }

func workspaceScope(c *gin.Context) (string, string) {
	if id := c.Param("conversation"); id != "" {
		return "session", id
	}
	return "task", c.Param("task")
}

func workspaceFileResponseError(c *gin.Context, err error) {
	if errors.Is(err, aiapp.ErrWorkspaceFileChanged) {
		httpdto.Conflict(c, "File or directory changed. Refresh and try again.")
		return
	}
	if errors.Is(err, aiapp.ErrWorkspaceFileNotFound) {
		httpdto.NotFound(c, "File or directory not found")
		return
	}
	conversationError(c, err)
}

// WorkspaceFiles lists one directory in an authorized conversation or task.
// GET /v1/aiConversations/:conversation/files
// GET /v1/aiTasks/:task/files
func (h *ConversationHandler) WorkspaceFiles(c *gin.Context) {
	user, ok := conversationUser(c)
	if !ok {
		return
	}
	cursor, cursorErr := strconv.Atoi(c.DefaultQuery("cursor", "0"))
	size, sizeErr := strconv.Atoi(c.DefaultQuery("pageSize", "50"))
	if cursorErr != nil || sizeErr != nil || h.files == nil {
		conversationError(c, aiapp.ErrInvalidInput)
		return
	}
	scope, id := workspaceScope(c)
	page, err := h.files.List(c.Request.Context(), user, scope, id, c.Query("path"), cursor, size)
	if err != nil {
		workspaceFileResponseError(c, err)
		return
	}
	c.Header("Cache-Control", "no-store")
	httpdto.Success(c, page)
}

// DeleteWorkspaceFile removes one file or a confirmed directory tree.
// DELETE /v1/aiConversations/:conversation/files
// DELETE /v1/aiTasks/:task/files
func (h *ConversationHandler) DeleteWorkspaceFile(c *gin.Context) {
	user, ok := conversationUser(c)
	if !ok {
		return
	}
	scope, id := workspaceScope(c)
	if err := h.files.Delete(c.Request.Context(), user, scope, id, c.Query("path"), c.Query("kind")); err != nil {
		workspaceFileResponseError(c, err)
		return
	}
	c.Header("Cache-Control", "no-store")
	httpdto.Success(c, gin.H{"deleted": true})
}

// DownloadWorkspaceFile streams the original bytes as an attachment.
// GET /v1/aiConversations/:conversation/files/download
// GET /v1/aiTasks/:task/files/download
func (h *ConversationHandler) DownloadWorkspaceFile(c *gin.Context) {
	user, ok := conversationUser(c)
	if !ok {
		return
	}
	if h.files == nil {
		conversationError(c, aiapp.ErrInvalidInput)
		return
	}
	scope, id := workspaceScope(c)
	file, err := h.files.Download(c.Request.Context(), user, scope, id, c.Query("path"))
	if err != nil {
		workspaceFileResponseError(c, err)
		return
	}
	defer file.Reader.Close()
	// The server's normal 30-second write deadline must not truncate a large
	// authenticated download. Client disconnects still cancel the request.
	if err := http.NewResponseController(c.Writer).SetWriteDeadline(time.Time{}); err != nil && !errors.Is(err, http.ErrNotSupported) {
		httpdto.InternalError(c, "Streaming response is unavailable")
		return
	}
	c.Header("Content-Type", "application/octet-stream")
	c.Header("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": file.File.DisplayName}))
	c.Header("X-Content-Type-Options", "nosniff")
	c.Header("Cache-Control", "no-store")
	c.Header("X-Accel-Buffering", "no")
	http.ServeContent(c.Writer, c.Request, file.File.DisplayName, file.File.ModifiedAt, file.Reader)
}
