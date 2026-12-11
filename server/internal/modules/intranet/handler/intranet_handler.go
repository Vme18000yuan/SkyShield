package handler

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"
	"github.com/yyhuni/lunafox/server/internal/middleware"
	aiapp "github.com/yyhuni/lunafox/server/internal/modules/aiworkbench/application"
	aihandler "github.com/yyhuni/lunafox/server/internal/modules/aiworkbench/handler"
	"github.com/yyhuni/lunafox/server/internal/modules/httpdto"
	app "github.com/yyhuni/lunafox/server/internal/modules/intranet/application"
)

type Handler struct {
	App      *app.Facade
	Deletion *aiapp.ResourceDeletionService
}

func fail(c *gin.Context, e error) {
	switch {
	case errors.Is(e, app.ErrInvalid), errors.Is(e, aiapp.ErrInvalidInput):
		httpdto.BadRequest(c, e.Error())
	case errors.Is(e, app.ErrNotFound):
		httpdto.NotFound(c, e.Error())
	case errors.Is(e, app.ErrForbidden):
		httpdto.Forbidden(c, e.Error())
	case errors.Is(e, app.ErrBusy), errors.Is(e, app.ErrConflict), errors.Is(e, app.ErrUnavailable), errors.Is(e, app.ErrScopeChanged):
		httpdto.Conflict(c, e.Error())
	default:
		_ = c.Error(e)
		httpdto.InternalError(c, "内网工作台操作失败")
	}
}
func user(c *gin.Context) (int, bool) {
	id, ok := middleware.GetUserID(c)
	if !ok || id <= 0 {
		httpdto.Unauthorized(c, "Authentication required")
		return 0, false
	}
	return id, true
}
func project(c *gin.Context) (string, bool) {
	id := c.Param("project")
	if !app.ValidID(id) {
		httpdto.BadRequest(c, "项目 ID 无效")
		return "", false
	}
	return id, true
}
func page(c *gin.Context) (int, int, bool) {
	p, n := 1, 20
	var e error
	if c.Query("page") != "" {
		p, e = strconv.Atoi(c.Query("page"))
		if e != nil || p < 1 || p > 100000 {
			httpdto.BadRequest(c, "页码无效")
			return 0, 0, false
		}
	}
	if c.Query("pageSize") != "" {
		n, e = strconv.Atoi(c.Query("pageSize"))
		if e != nil || n < 1 || n > 100 {
			httpdto.BadRequest(c, "分页大小无效")
			return 0, 0, false
		}
	}
	return p, n, true
}
func organization(c *gin.Context) (int, bool) {
	if c.Query("organizationId") == "" {
		return 0, true
	}
	id, e := strconv.Atoi(c.Query("organizationId"))
	if e != nil || id <= 0 {
		httpdto.BadRequest(c, "组织 ID 无效")
		return 0, false
	}
	return id, true
}
func (h *Handler) Capabilities(c *gin.Context) {
	u, ok := user(c)
	if !ok {
		return
	}
	out, e := h.App.Scanner.Capabilities(c.Request.Context(), u)
	if e != nil {
		fail(c, e)
		return
	}
	httpdto.Success(c, out)
}
func (h *Handler) Overview(c *gin.Context) {
	u, ok := user(c)
	if !ok {
		return
	}
	org, ok := organization(c)
	if !ok {
		return
	}
	id := c.Query("projectId")
	if id != "" && !app.ValidID(id) {
		httpdto.BadRequest(c, "项目 ID 无效")
		return
	}
	out, e := h.App.Store.Overview(c.Request.Context(), u, org, id)
	if e != nil {
		fail(c, e)
		return
	}
	httpdto.Success(c, out)
}
func (h *Handler) Projects(c *gin.Context) {
	u, ok := user(c)
	if !ok {
		return
	}
	ctx := c.Request.Context()
	if c.Request.Method == http.MethodPost {
		var in app.CreateProject
		if !httpdto.BindJSON(c, &in) {
			return
		}
		out, e := h.App.CreateProject(ctx, u, in)
		if e != nil {
			fail(c, e)
			return
		}
		httpdto.Created(c, out)
		return
	}
	p, n, ok := page(c)
	if !ok {
		return
	}
	org, ok := organization(c)
	if !ok {
		return
	}
	out, total, e := h.App.Store.ListProjects(ctx, u, org, p, n)
	if e != nil {
		fail(c, e)
		return
	}
	httpdto.Success(c, gin.H{"projects": out, "totalSize": total})
}
func (h *Handler) Project(c *gin.Context) {
	u, ok := user(c)
	if !ok {
		return
	}
	id, ok := project(c)
	if !ok {
		return
	}
	ctx := c.Request.Context()
	if c.Request.Method == http.MethodDelete {
		if e := h.App.Store.DeleteProject(ctx, u, id); e != nil {
			fail(c, e)
			return
		}
		c.Status(http.StatusNoContent)
		return
	}
	out, e := h.App.Store.GetProject(ctx, u, id, false)
	if e != nil {
		fail(c, e)
		return
	}
	httpdto.Success(c, out)
}
func (h *Handler) UpdateProjectScope(c *gin.Context) {
	u, ok := user(c)
	if !ok {
		return
	}
	id, ok := project(c)
	if !ok {
		return
	}
	var in app.UpdateProjectScope
	if !httpdto.BindJSON(c, &in) {
		return
	}
	out, err := h.App.UpdateProjectScope(c.Request.Context(), u, id, in)
	if err != nil {
		fail(c, err)
		return
	}
	httpdto.Success(c, out)
}

func (h *Handler) Collection(c *gin.Context) {
	u, ok := user(c)
	if !ok {
		return
	}
	id, ok := project(c)
	if !ok {
		return
	}
	p, n, ok := page(c)
	if !ok {
		return
	}
	ctx := c.Request.Context()
	var rows any
	var total int64
	var e error
	kind := c.Param("collection")
	switch kind {
	case "hosts":
		rows, total, e = h.App.Store.Hosts(ctx, u, id, p, n)
	case "services":
		rows, total, e = h.App.Store.Services(ctx, u, id, p, n)
	case "findings":
		rows, total, e = h.App.Store.Findings(ctx, u, id, p, n)
	case "observations":
		scan := c.Query("scanId")
		if scan != "" && !app.ValidID(scan) {
			httpdto.BadRequest(c, "扫描 ID 无效")
			return
		}
		rows, total, e = h.App.Store.Observations(ctx, u, id, scan, p, n)
	default:
		httpdto.NotFound(c, "资源不存在")
		return
	}
	if e != nil {
		fail(c, e)
		return
	}
	httpdto.Success(c, gin.H{kind: rows, "totalSize": total})
}
func (h *Handler) Scans(c *gin.Context) {
	u, ok := user(c)
	if !ok {
		return
	}
	id, ok := project(c)
	if !ok {
		return
	}
	ctx := c.Request.Context()
	if c.Request.Method == http.MethodPost {
		var in app.CreateScan
		if !httpdto.BindJSON(c, &in) {
			return
		}
		out, e := h.App.CreateScan(ctx, u, id, in)
		if e != nil {
			fail(c, e)
			return
		}
		httpdto.Created(c, out)
		return
	}
	p, n, ok := page(c)
	if !ok {
		return
	}
	out, total, e := h.App.Store.Scans(ctx, u, id, p, n)
	if e != nil {
		fail(c, e)
		return
	}
	httpdto.Success(c, gin.H{"scans": out, "totalSize": total})
}
func (h *Handler) CancelScans(c *gin.Context) {
	u, ok := user(c)
	if !ok {
		return
	}
	id, ok := project(c)
	if !ok {
		return
	}
	count, e := h.App.Store.CancelScans(c.Request.Context(), u, id)
	if e != nil {
		fail(c, e)
		return
	}
	httpdto.Success(c, gin.H{"requestedCount": count})
}

func (h *Handler) Scan(c *gin.Context) {
	u, ok := user(c)
	if !ok {
		return
	}
	id, ok := project(c)
	if !ok {
		return
	}
	scan := c.Param("scan")
	if !app.ValidID(scan) {
		httpdto.BadRequest(c, "扫描 ID 无效")
		return
	}
	var out *app.Scan
	var e error
	if c.Request.Method == http.MethodPost {
		out, e = h.App.Store.CancelScan(c.Request.Context(), u, id, scan)
	} else {
		out, e = h.App.Store.GetScan(c.Request.Context(), u, id, scan)
	}
	if e != nil {
		fail(c, e)
		return
	}
	httpdto.Success(c, out)
}
func (h *Handler) Graph(c *gin.Context) {
	u, ok := user(c)
	if !ok {
		return
	}
	id, ok := project(c)
	if !ok {
		return
	}
	out, e := h.App.Topology(c.Request.Context(), u, id)
	if e != nil {
		fail(c, e)
		return
	}
	httpdto.Success(c, out)
}
func (h *Handler) Runs(c *gin.Context) {
	u, ok := user(c)
	if !ok {
		return
	}
	id, ok := project(c)
	if !ok {
		return
	}
	ctx := c.Request.Context()
	if c.Request.Method == http.MethodPost {
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 24<<10)
		var in app.CreateRun
		if !httpdto.BindJSON(c, &in) {
			return
		}
		out, e := h.App.CreateRun(ctx, u, id, in)
		if e != nil {
			fail(c, e)
			return
		}
		httpdto.Created(c, out)
		return
	}
	out, e := h.App.Store.Runs(ctx, u, id)
	if e != nil {
		fail(c, e)
		return
	}
	httpdto.Success(c, gin.H{"runs": out})
}
func (h *Handler) Conversations(c *gin.Context) {
	u, ok := user(c)
	if !ok {
		return
	}
	before := int64(0)
	var e error
	if c.Query("before") != "" {
		before, e = strconv.ParseInt(c.Query("before"), 10, 64)
		if e != nil || before <= 0 {
			httpdto.BadRequest(c, "游标无效")
			return
		}
	}
	rows, e := h.App.Store.Conversations(c.Request.Context(), u, before)
	if e != nil {
		fail(c, e)
		return
	}
	next := ""
	if len(rows) > 50 {
		rows = rows[:50]
		next = strconv.FormatInt(rows[49].ID, 10)
	}
	httpdto.Success(c, gin.H{"conversations": rows, "nextBefore": next})
}
func (h *Handler) Conversation(c *gin.Context) {
	u, ok := user(c)
	if !ok {
		return
	}
	id, e := strconv.ParseInt(c.Param("conversation"), 10, 64)
	if e != nil || id <= 0 {
		httpdto.BadRequest(c, "对话 ID 无效")
		return
	}
	ctx := c.Request.Context()
	if c.Request.Method == http.MethodDelete {
		if h.Deletion != nil {
			aihandler.DeleteAIResource(c, h.Deletion, u, "task_conversation", c.Param("conversation"))
			return
		}
		if e = h.App.Store.DeleteConversation(ctx, u, id); e != nil {
			fail(c, e)
			return
		}
		c.Status(http.StatusNoContent)
		return
	}
	out, e := h.App.Store.Conversation(ctx, u, id)
	if e != nil {
		fail(c, e)
		return
	}
	httpdto.Success(c, out)
}
