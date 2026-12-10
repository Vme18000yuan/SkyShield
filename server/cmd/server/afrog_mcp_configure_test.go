package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAfrogSetupCommandAndPrivateConnection(t *testing.T) {
	command, err := parseServerCommand([]string{"server", "afrog-mcp-configure"})
	if err != nil || command.kind != serverCommandAfrogConfigure {
		t.Fatal("afrog command was not parsed")
	}
	if _, err = parseServerCommand([]string{"server", "afrog-mcp-configure", "token"}); err == nil {
		t.Fatal("secrets must not be accepted through arguments")
	}
	input := `{"displayName":"afrog_readonly","transport":"http","endpoint":"http://127.0.0.1:16870/mcp","enabled":false,"insecure":false,"env":{"Authorization":"Bearer ` + strings.Repeat("a", 64) + `"},"agents":[]}`
	if _, err = readAfrogConnection(strings.NewReader(input)); err != nil {
		t.Fatal(err)
	}
	for _, invalid := range []string{
		input + "{}", strings.Replace(input, "127.0.0.1", "other.example", 1), strings.Replace(input, `"enabled":false`, `"enabled":true`, 1),
		strings.Replace(input, `"agents":[]`, `"agents":["auto"]`, 1), strings.Replace(input, "afrog_readonly", "other", 1), strings.Replace(input, "Bearer ", "Basic ", 1),
	} {
		if _, err = readAfrogConnection(strings.NewReader(invalid)); err == nil {
			t.Fatal("invalid configuration accepted")
		}
	}
}

func TestAfrogSetupRejectsUnexpectedToolsBeforeDatabaseWrite(t *testing.T) {
	fixture := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			ID     any    `json:"id"`
			Method string `json:"method"`
		}
		_ = json.NewDecoder(r.Body).Decode(&request)
		if request.ID == nil {
			w.WriteHeader(202)
			return
		}
		result := any(map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{"tools": map[string]any{}}, "serverInfo": map[string]any{"name": "fixture", "version": "1"}})
		if request.Method == "tools/list" {
			result = map[string]any{"tools": []any{map[string]any{"name": "unexpected_tool", "inputSchema": map[string]any{"type": "object"}}}}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": request.ID, "result": result})
	}))
	defer fixture.Close()
	if _, err := configureAfrog(context.Background(), nil, afrogConnection{Endpoint: fixture.URL + "/mcp", Env: map[string]string{}}); err == nil {
		t.Fatal("unsupported catalog reached database")
	}
}
