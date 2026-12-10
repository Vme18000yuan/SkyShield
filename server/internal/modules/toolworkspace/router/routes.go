package router

import (
	"github.com/gin-gonic/gin"
	"github.com/yyhuni/lunafox/server/internal/modules/toolworkspace/handler"
)

func Register(group *gin.RouterGroup, h *handler.Handler) {
	group.GET("/toolWorkspaces/:workspace", h.Workspace)
	group.PUT("/toolWorkspaces/:workspace", h.Workspace)
}
