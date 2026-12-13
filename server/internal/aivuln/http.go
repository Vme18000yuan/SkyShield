package aivuln

import (
	"errors"
	"strconv"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/yyhuni/lunafox/server/internal/middleware"
	"github.com/yyhuni/lunafox/server/internal/modules/httpdto"
)

func (s *Service) RegisterRoutes(routes *gin.RouterGroup) {
	routes.GET("/aiConversations/:conversation/runs/:run/receipts/:receipt/evidence", func(c *gin.Context) {
		user, ok := middleware.GetUserID(c)
		if !ok {
			httpdto.Unauthorized(c, "Not authenticated")
			return
		}
		receipt, err := strconv.ParseInt(c.Param("receipt"), 10, 64)
		conversation, conversationErr := uuid.Parse(c.Param("conversation"))
		run, runErr := uuid.Parse(c.Param("run"))
		if err != nil || receipt <= 0 || conversationErr != nil || runErr != nil {
			httpdto.BadRequest(c, "登记记录参数无效")
			return
		}
		items, err := s.EvidenceForReceipt(c.Request.Context(), user, conversation.String(), run.String(), receipt)
		respondEvidence(c, items, err)
	})
	routes.GET("/aiVulnerabilityEvidence/:vulnerability", func(c *gin.Context) {
		user, ok := middleware.GetUserID(c)
		if !ok {
			httpdto.Unauthorized(c, "Not authenticated")
			return
		}
		id, err := strconv.Atoi(c.Param("vulnerability"))
		if err != nil || id <= 0 {
			httpdto.BadRequest(c, "漏洞 ID 无效")
			return
		}
		items, err := s.EvidenceForVulnerability(c.Request.Context(), user, id)
		respondEvidence(c, items, err)
	})
}

func respondEvidence(c *gin.Context, items []Evidence, err error) {
	if errors.Is(err, ErrNotFound) {
		httpdto.NotFound(c, "证据不存在或无权访问")
		return
	}
	if err != nil {
		httpdto.InternalError(c, "读取证据失败")
		return
	}
	c.Header("Cache-Control", "no-store")
	httpdto.Success(c, gin.H{"items": items})
}
