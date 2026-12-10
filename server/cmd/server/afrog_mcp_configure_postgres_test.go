package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/yyhuni/lunafox/server/internal/airuntime"
	settings "github.com/yyhuni/lunafox/server/internal/modules/aisettings/application"
	repository "github.com/yyhuni/lunafox/server/internal/modules/aisettings/repository"
	assets "github.com/yyhuni/lunafox/server/internal/modules/assetregistry/application"
)

func TestAfrogSetupPostgres(t *testing.T) {
	db, _ := openIntranetTestDB(t)
	ctx := context.Background()
	t.Setenv("TIANQIONG_AI_ENCRYPTION_KEY", base64.StdEncoding.EncodeToString(bytes.Repeat([]byte("a"), 32)))
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	var admin int
	must(db.Raw(`INSERT INTO auth_user(username,password,is_superuser,is_active) VALUES(?,'unused',true,true) RETURNING id`, uuid.NewString()).Row().Scan(&admin))
	must(db.Exec(`INSERT INTO tenant_membership(tenant_id,user_id,role) VALUES(?,?,'admin') ON CONFLICT(tenant_id,user_id) DO UPDATE SET role='admin'`, assets.DefaultTenantID, admin).Error)
	store := repository.NewMCPStore(db)
	must(store.SeedMCPDefaults(ctx))
	authorization := "Bearer " + strings.Repeat("a", 64)
	fixture := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != authorization {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		var request struct {
			ID     any    `json:"id"`
			Method string `json:"method"`
		}
		_ = json.NewDecoder(r.Body).Decode(&request)
		if request.ID == nil {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		result := any(map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{"tools": map[string]any{}}, "serverInfo": map[string]any{"name": "fixture", "version": "1"}})
		if request.Method == "tools/list" {
			catalog := []any{}
			for _, name := range []string{"server_status", "observe_findings", "observe_evidence", "observe_observations"} {
				catalog = append(catalog, map[string]any{"name": name, "inputSchema": map[string]any{"type": "object"}})
			}
			result = map[string]any{"tools": catalog}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": request.ID, "result": result})
	}))
	defer fixture.Close()
	connection := afrogConnection{DisplayName: "afrog_readonly", Transport: "http", Endpoint: fixture.URL + "/mcp", Env: map[string]string{"Authorization": authorization}}
	result, err := configureAfrog(ctx, db, connection)
	must(err)
	id := strings.TrimPrefix(result["name"].(string), "aiMcpServers/")
	row, err := store.GetMCPForAdmin(ctx, admin, id)
	must(err)
	if row.Enabled || len(row.Agents) != 0 || len(row.Tools) != 4 {
		t.Fatal("initial registration must be disabled, unbound and discover four tools")
	}
	box := airuntime.SecretBox{}
	assertSecret := func() {
		t.Helper()
		row, err = store.GetMCPForAdmin(ctx, admin, id)
		must(err)
		if bytes.Contains(row.EncryptedHeaders, []byte(authorization)) {
			t.Fatal("plaintext credential stored")
		}
		plain, err := box.Open(assets.DefaultTenantID+"/mcp/"+id, row.EncryptedHeaders)
		must(err)
		var headers map[string]string
		must(json.Unmarshal([]byte(plain), &headers))
		if headers["Authorization"] != authorization {
			t.Fatal("saved credential did not round-trip")
		}
	}
	assertSecret()
	facade := settings.NewMCPFacade(store, box)
	must(facade.SetEnabled(ctx, admin, id, true))
	must(store.SetMCPVisible(ctx, admin, id, "mainagent", true))
	authorization = "Bearer " + strings.Repeat("b", 64)
	connection.Env["Authorization"] = authorization
	updated, err := configureAfrog(ctx, db, connection)
	must(err)
	if updated["name"] != result["name"] {
		t.Fatal("reconnect created a different MCP record")
	}
	assertSecret()
	if !row.Enabled || len(row.Agents) != 1 || row.Agents[0] != "mainagent" || len(row.Tools) != 4 {
		t.Fatal("reconnect changed activation, bindings or discovered tools")
	}
	input := settings.MCPInput{Name: "afrog_readonly", Transport: "http", Endpoint: connection.Endpoint, Enabled: true, PreserveAgents: true}
	_, err = facade.Save(ctx, admin, id, input)
	must(err)
	assertSecret()
	input.ClearHeaders = true
	_, err = facade.Save(ctx, admin, id, input)
	must(err)
	row, err = store.GetMCPForAdmin(ctx, admin, id)
	must(err)
	if row.HasHeaders || len(row.EncryptedHeaders) != 0 {
		t.Fatal("explicit credential removal failed")
	}
}
