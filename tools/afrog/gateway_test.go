package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRelayPreservesCredentialsAndRestrictsRoutes(t *testing.T) {
	calls := 0
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Header.Get("Authorization") != "Bearer fixture-token" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Mcp-Session-Id", "fixture-session")
		_, _ = io.Copy(w, r.Body)
	}))
	defer upstream.Close()
	relay := newRelay(upstream.URL)
	for _, auth := range []string{"", "Bearer fixture-token"} {
		request := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
		request.Header.Set("Authorization", auth)
		response := httptest.NewRecorder()
		relay.ServeHTTP(response, request)
		if auth == "" && response.Code != http.StatusUnauthorized {
			t.Fatal("relay bypassed authentication")
		}
		if auth != "" && (response.Code != http.StatusOK || response.Header().Get("Mcp-Session-Id") != "fixture-session" || !strings.Contains(response.Body.String(), "tools/list")) {
			t.Fatal("relay lost MCP metadata or request")
		}
	}
	for _, path := range []string{"/other", "/mcp?target=other"} {
		response := httptest.NewRecorder()
		relay.ServeHTTP(response, httptest.NewRequest(http.MethodPost, path, nil))
		if response.Code != http.StatusNotFound || calls != 2 {
			t.Fatal("unexpected route reached upstream")
		}
	}
}

func TestOnlyExistingObservationsReachAfrog(t *testing.T) {
	calls := 0
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		var request struct {
			ID     any    `json:"id"`
			Method string `json:"method"`
		}
		_ = json.NewDecoder(r.Body).Decode(&request)
		result := any(map[string]any{"content": []any{map[string]any{"type": "text", "text": "existing evidence"}}})
		if request.Method == "tools/list" {
			result = map[string]any{"tools": []any{map[string]any{"name": "observe.findings", "inputSchema": map[string]any{"type": "object"}}, map[string]any{"name": "unlisted.new_tool"}, map[string]any{"name": "scan.start"}}}
		} else if request.Method == "initialize" {
			result = map[string]any{"protocolVersion": "2025-06-18", "serverInfo": map[string]any{"name": "afrog", "version": "fixture"}, "capabilities": map[string]any{"tools": map[string]any{}, "prompts": map[string]any{}}, "instructions": "upstream instructions"}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": request.ID, "result": result})
	}))
	defer upstream.Close()
	g := newGateway(upstream.URL, "fixture-token")
	request := func(body, auth, origin string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "/mcp", strings.NewReader(body))
		r.Header.Set("Authorization", auth)
		r.Header.Set("Origin", origin)
		w := httptest.NewRecorder()
		g.ServeHTTP(w, r)
		return w
	}
	const read = `{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"observe_evidence","arguments":{"id":"fixture"}}}`
	if w := request(read, "", ""); w.Code != 401 || calls != 0 {
		t.Fatal("unauthenticated call reached upstream")
	}
	if w := request(read, "Bearer fixture-token", "https://other.example"); w.Code != 403 || calls != 0 {
		t.Fatal("browser origin reached upstream")
	}
	for _, body := range []string{
		`{"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"name":"scan.start","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"name":"unlisted.new_tool","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":8,"method":"prompts/get","params":{}}`,
	} {
		w := request(body, "Bearer fixture-token", "")
		if !strings.Contains(w.Body.String(), `"error"`) || calls != 0 {
			t.Fatal("non-observation method reached upstream")
		}
	}
	if w := request(read, "Bearer fixture-token", ""); w.Code != 200 || !strings.Contains(w.Body.String(), "existing evidence") || calls != 1 {
		t.Fatal("evidence query failed")
	}
	w := request(`{"jsonrpc":"2.0","id":9,"method":"tools/list"}`, "Bearer fixture-token", "")
	if strings.Contains(w.Body.String(), "scan.start") || strings.Contains(w.Body.String(), "unlisted") || !strings.Contains(w.Body.String(), `"readOnlyHint":true`) {
		t.Fatalf("unexpected catalog: %s", w.Body.String())
	}
	w = request(`{"jsonrpc":"2.0","id":10,"method":"initialize"}`, "Bearer fixture-token", "")
	if strings.Contains(w.Body.String(), "prompts") || strings.Contains(w.Body.String(), "instructions") {
		t.Fatal("unavailable capabilities advertised")
	}
	before := calls
	if w = request(strings.Repeat("x", (1<<20)+1), "Bearer fixture-token", ""); w.Code != 413 || calls != before {
		t.Fatal("oversized input was forwarded")
	}
}

func TestCompatibilityRequiresReadonlyAndObservationTools(t *testing.T) {
	mode := "readonly"
	findingsFailure := false
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Method string `json:"method"`
			Params struct {
				Name string `json:"name"`
			} `json:"params"`
		}
		_ = json.NewDecoder(r.Body).Decode(&request)
		var result any
		switch request.Method {
		case "initialize":
			result = map[string]any{"serverInfo": map[string]any{"version": "v3.5.12"}}
		case "tools/list":
			tools := []any{}
			for name := range allowedTools {
				tools = append(tools, map[string]any{"name": name})
			}
			result = map[string]any{"tools": tools}
		case "tools/call":
			result = map[string]any{"content": []any{map[string]any{"type": "text", "text": `{"policy":{"mode":"` + mode + `"}}`}}}
			if request.Params.Name == "observe.findings" {
				result = map[string]any{"isError": findingsFailure, "content": []any{map[string]any{"type": "text", "text": `{"items":[],"total":0}`}}}
			}
		}
		raw, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "result": result})
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "event: message\ndata: "+string(raw)+"\n\n")
	}))
	defer upstream.Close()
	g := newGateway(upstream.URL, "")
	if result, err := verify(g, false); err != nil || result["mode"] != "readonly" {
		t.Fatalf("valid MCP failed: %+v %v", result, err)
	}
	mode = "full"
	if _, err := verify(g, false); err == nil {
		t.Fatal("non-readonly upstream accepted")
	}
	mode = "readonly"
	findingsFailure = true
	if _, err := verify(g, false); err == nil {
		t.Fatal("unreadable results database accepted")
	}
}
