package router

import (
	"github.com/gin-gonic/gin"
	"github.com/yyhuni/lunafox/server/internal/modules/intranet/handler"
)

func RegisterIntranetRoutes(r *gin.RouterGroup, h *handler.Handler) {
	r.GET("/intranetCapabilities", h.Capabilities)
	r.GET("/intranetOverview", h.Overview)
	r.GET("/intranetProjects", h.Projects)
	r.POST("/intranetProjects", h.Projects)
	r.GET("/intranetProjects/:project", h.Project)
	r.PUT("/intranetProjects/:project/scope", h.UpdateProjectScope)
	r.DELETE("/intranetProjects/:project", h.Project)
	r.GET("/intranetProjects/:project/scans", h.Scans)
	r.POST("/intranetProjects/:project/scans", h.Scans)
	r.POST("/intranetProjects/:project/scans/cancel", h.CancelScans)
	r.GET("/intranetProjects/:project/scans/:scan", h.Scan)
	r.POST("/intranetProjects/:project/scans/:scan/cancel", h.Scan)
	r.GET("/intranetProjects/:project/runs", h.Runs)
	r.POST("/intranetProjects/:project/runs", h.Runs)
	// Explicit paths keep unsupported collection names out of the public API.
	for _, kind := range []string{"hosts", "services", "findings", "observations"} {
		value := kind
		r.GET("/intranetProjects/:project/"+value, func(c *gin.Context) {
			c.Params = append(c.Params, gin.Param{Key: "collection", Value: value})
			h.Collection(c)
		})
	}
	r.GET("/intranetProjects/:project/topology", h.Graph)
	r.GET("/intranetConversations", h.Conversations)
	r.GET("/intranetConversations/:conversation", h.Conversation)
	r.DELETE("/intranetConversations/:conversation", h.Conversation)
}
