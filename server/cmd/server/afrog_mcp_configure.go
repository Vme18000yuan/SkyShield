package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/Autumn-27/artex/mcphttp"
	"github.com/yyhuni/lunafox/server/internal/airuntime"
	"github.com/yyhuni/lunafox/server/internal/config"
	"github.com/yyhuni/lunafox/server/internal/database"
	settings "github.com/yyhuni/lunafox/server/internal/modules/aisettings/application"
	repository "github.com/yyhuni/lunafox/server/internal/modules/aisettings/repository"
	assets "github.com/yyhuni/lunafox/server/internal/modules/assetregistry/application"
	"github.com/yyhuni/lunafox/server/internal/modules/httpdto"
	"gorm.io/gorm"
)

type afrogConnection struct {
	DisplayName string            `json:"displayName"`
	Transport   string            `json:"transport"`
	Endpoint    string            `json:"endpoint"`
	Enabled     bool              `json:"enabled"`
	Insecure    bool              `json:"insecure"`
	Env         map[string]string `json:"env"`
	Agents      []string          `json:"agents"`
}

func readAfrogConnection(input io.Reader) (afrogConnection, error) {
	var connection afrogConnection
	body, err := io.ReadAll(io.LimitReader(input, 65537))
	if err != nil || len(body) > 65536 {
		return connection, errors.New("afrog connection document is too large")
	}
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&connection); err != nil {
		return connection, errors.New("invalid afrog connection document")
	}
	if decoder.Decode(new(any)) != io.EOF {
		return connection, errors.New("invalid trailing input")
	}
	endpoint, err := url.Parse(connection.Endpoint)
	if err != nil || endpoint.Scheme != "http" || (endpoint.Hostname() != "127.0.0.1" && endpoint.Hostname() != "afrog-observe") || endpoint.Port() == "" || endpoint.Path != "/mcp" || endpoint.RawQuery != "" || endpoint.User != nil || endpoint.Fragment != "" || endpoint.RawPath != "" {
		return connection, errors.New("afrog endpoint must be the local managed MCP service")
	}
	port, err := strconv.Atoi(endpoint.Port())
	if err != nil || port < 1024 || port > 65535 {
		return connection, errors.New("invalid afrog service port")
	}
	if connection.DisplayName != "afrog_readonly" || connection.Transport != "http" || connection.Enabled || connection.Insecure || len(connection.Agents) != 0 || len(connection.Env) != 1 || !regexp.MustCompile(`^Bearer [0-9a-f]{64}$`).MatchString(connection.Env["Authorization"]) {
		return connection, errors.New("invalid afrog connection settings")
	}
	return connection, nil
}

func configureAfrog(ctx context.Context, db *gorm.DB, connection afrogConnection) (map[string]any, error) {
	// Verify the actual service and the exact public catalog before saving secrets.
	client, err := mcphttp.New(ctx, "afrog_readonly", connection.Endpoint, connection.Env, false)
	if err != nil {
		return nil, errors.New("afrog MCP connection failed")
	}
	defer client.Close()
	tools, err := client.Tools(ctx)
	if err != nil {
		return nil, errors.New("afrog tool discovery failed")
	}
	expected := map[string]bool{"server_status": true, "observe_findings": true, "observe_evidence": true, "observe_observations": true}
	if len(tools) != len(expected) {
		return nil, errors.New("afrog exposes an unexpected tool catalog")
	}
	cached := make([]settings.MCPTool, 0, len(tools))
	for _, tool := range tools {
		name := tool.Name()
		short := strings.TrimPrefix(name, "mcp__afrog_readonly__")
		if !expected[short] {
			return nil, errors.New("afrog exposes an unexpected tool")
		}
		delete(expected, short)
		cached = append(cached, settings.MCPTool{Name: name, Description: tool.Description(), Schema: tool.InputSchema()})
	}
	var saved *settings.MCPServer
	err = db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var admin int
		if err := tx.Raw(`SELECT u.id FROM auth_user u JOIN tenant_membership m ON m.user_id=u.id WHERE m.tenant_id=? AND m.role='admin' AND u.is_active AND u.is_superuser ORDER BY u.id LIMIT 1`, assets.DefaultTenantID).Row().Scan(&admin); err != nil {
			return errors.New("active platform administrator not found")
		}
		store := repository.NewMCPStore(tx)
		items, err := store.ListMCP(ctx, admin)
		if err != nil {
			return err
		}
		id := ""
		enabled := false
		for _, item := range items {
			if item.Name == "afrog_readonly" {
				if item.Transport != "http" || item.Command != "" || (item.Endpoint != connection.Endpoint && item.Endpoint != "http://127.0.0.1:16870/mcp") {
					return errors.New("existing afrog configuration is customized; use the MCP settings page")
				}
				id, enabled = item.ID, item.Enabled
			}
		}
		facade := settings.NewMCPFacade(store, airuntime.SecretBox{})
		saved, err = facade.Save(ctx, admin, id, settings.MCPInput{Name: "afrog_readonly", Transport: "http", Endpoint: connection.Endpoint, Headers: connection.Env, Enabled: enabled, PreserveAgents: true})
		if err != nil {
			return err
		}
		if err = store.CacheMCPTools(ctx, admin, saved.ID, cached); err != nil {
			return err
		}
		return tx.Exec(`INSERT INTO ai_runtime_seed(tenant_id,seed_key) VALUES(?,'mcp_default_v1/afrog_readonly') ON CONFLICT DO NOTHING`, assets.DefaultTenantID).Error
	})
	if err != nil {
		return nil, err
	}
	return map[string]any{"name": httpdto.AIMCPServerName(saved.ID), "displayName": "afrog_readonly", "enabled": saved.Enabled, "tools": len(cached), "agents": saved.Agents}, nil
}

func runAfrogMCPConfigure() int {
	connection, err := readAfrogConnection(os.Stdin)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	cfg, err := config.LoadDatabaseConfig()
	if err != nil {
		fmt.Fprintln(os.Stderr, "afrog setup: database configuration unavailable")
		return 1
	}
	db, err := database.NewDatabase(cfg)
	if err != nil {
		fmt.Fprintln(os.Stderr, "afrog setup: database unavailable")
		return 1
	}
	sqlDB, err := db.DB()
	if err != nil {
		return 1
	}
	defer sqlDB.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	result, err := configureAfrog(ctx, db, connection)
	if err != nil {
		fmt.Fprintln(os.Stderr, "afrog setup failed:", err)
		return 1
	}
	_ = json.NewEncoder(os.Stdout).Encode(result)
	return 0
}
