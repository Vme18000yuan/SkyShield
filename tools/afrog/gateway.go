// afrog-observe exposes only existing findings and evidence, never execution.
package main

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"syscall"
	"time"
)

var allowedTools = map[string]bool{
	"server.status": true, "observe.findings": true,
	"observe.evidence": true, "observe.observations": true,
}

// Model function names accept underscores, while afrog uses dotted names.
var publicTools = map[string]string{
	"server_status": "server.status", "observe_findings": "observe.findings",
	"observe_evidence": "observe.evidence", "observe_observations": "observe.observations",
}

const maxResponse = 32 << 20

type gateway struct {
	endpoint string
	token    string
	client   *http.Client
}

func newGateway(endpoint, token string) *gateway {
	return &gateway{endpoint: endpoint, token: token, client: &http.Client{
		Timeout:       30 * time.Second,
		Transport:     &http.Transport{Proxy: nil, DialContext: (&net.Dialer{Timeout: 3 * time.Second}).DialContext},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

// Only this relay joins the ingress network. The afrog process stays on the
// internal network, including while upstream performs startup housekeeping.
func newRelay(endpoint string) http.Handler {
	target, err := url.Parse(endpoint)
	if err != nil {
		panic(err)
	}
	proxy := httputil.NewSingleHostReverseProxy(target)
	proxy.Transport = newGateway(endpoint, "").client.Transport
	proxy.ErrorHandler = func(w http.ResponseWriter, _ *http.Request, _ error) {
		http.Error(w, "afrog is unavailable", http.StatusBadGateway)
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RawQuery != "" || r.Header.Get("Origin") != "" ||
			!(r.URL.Path == "/mcp" && r.Method == http.MethodPost || r.URL.Path == "/healthz" && r.Method == http.MethodGet) {
			http.NotFound(w, r)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		proxy.ServeHTTP(w, r)
	})
}

func serve(ctx context.Context, handler http.Handler) {
	server := &http.Server{Addr: ":16870", Handler: handler, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 30 * time.Second, WriteTimeout: 40 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 8192}
	go func() {
		<-ctx.Done()
		closeCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = server.Shutdown(closeCtx)
	}()
	if err := server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Fatal(err)
	}
}

func (g *gateway) rpc(ctx context.Context, payload []byte, session string) ([]byte, http.Header, int, error) {
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, g.endpoint+"/mcp", bytes.NewReader(payload))
	if err != nil {
		return nil, nil, 0, err
	}
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Accept", "application/json, text/event-stream")
	r.Header.Set("MCP-Protocol-Version", "2025-06-18")
	if g.token != "" {
		r.Header.Set("Authorization", "Bearer "+g.token)
	}
	if session != "" {
		r.Header.Set("Mcp-Session-Id", session)
	}
	response, err := g.client.Do(r)
	if err != nil {
		return nil, nil, 0, err
	}
	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, maxResponse+1))
	if err != nil || len(body) > maxResponse {
		return nil, nil, 0, errors.New("upstream response exceeds limit or is incomplete")
	}
	if strings.HasPrefix(response.Header.Get("Content-Type"), "text/event-stream") {
		var data []string
		for _, line := range strings.Split(strings.ReplaceAll(string(body), "\r\n", "\n"), "\n") {
			if strings.HasPrefix(line, "data:") {
				data = append(data, strings.TrimSpace(strings.TrimPrefix(line, "data:")))
			}
		}
		body = []byte(strings.Join(data, "\n"))
	}
	return body, response.Header, response.StatusCode, nil
}

func rpcError(w http.ResponseWriter, id json.RawMessage, code int, message string) {
	if len(id) == 0 {
		id = json.RawMessage("null")
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": id, "error": map[string]any{"code": code, "message": message}})
}

func filterResponse(body []byte, method string) ([]byte, error) {
	var envelope map[string]json.RawMessage
	if err := json.Unmarshal(body, &envelope); err != nil {
		return nil, err
	}
	if envelope["error"] != nil {
		return body, nil
	}
	var result map[string]json.RawMessage
	if err := json.Unmarshal(envelope["result"], &result); err != nil {
		return nil, err
	}
	if method == "tools/list" {
		var tools []map[string]json.RawMessage
		if err := json.Unmarshal(result["tools"], &tools); err != nil {
			return nil, err
		}
		visible := make([]map[string]json.RawMessage, 0, len(allowedTools))
		for _, item := range tools {
			var name string
			if json.Unmarshal(item["name"], &name) != nil || !allowedTools[name] {
				continue
			}
			item["name"], _ = json.Marshal(strings.ReplaceAll(name, ".", "_"))
			item["annotations"] = json.RawMessage(`{"readOnlyHint":true,"destructiveHint":false,"openWorldHint":false}`)
			visible = append(visible, item)
		}
		result["tools"], _ = json.Marshal(visible)
		// The compatible upstream catalog is returned in one page.
		if len(result["nextCursor"]) > 0 && string(result["nextCursor"]) != `""` && string(result["nextCursor"]) != "null" {
			return nil, errors.New("paginated upstream catalog is unsupported")
		}
	} else if method == "initialize" {
		result["capabilities"] = json.RawMessage(`{"tools":{}}`)
		delete(result, "instructions")
	}
	envelope["result"], _ = json.Marshal(result)
	return json.Marshal(envelope)
}

func (g *gateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.URL.Path == "/healthz" && r.Method == http.MethodGet {
		request, _ := http.NewRequestWithContext(r.Context(), http.MethodGet, g.endpoint+"/healthz", nil)
		response, err := g.client.Do(request)
		if err != nil {
			http.Error(w, "unavailable", 503)
			return
		}
		defer response.Body.Close()
		if response.StatusCode != 200 {
			http.Error(w, "unavailable", 503)
			return
		}
		_, _ = io.WriteString(w, "ok\n")
		return
	}
	if r.URL.Path != "/mcp" || r.URL.RawQuery != "" {
		http.NotFound(w, r)
		return
	}
	if subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+g.token)) != 1 {
		http.Error(w, "unauthorized", 401)
		return
	}
	if r.Header.Get("Origin") != "" {
		http.Error(w, "native MCP clients only", 403)
		return
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		http.Error(w, "POST required", 405)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	body, err := io.ReadAll(r.Body)
	if err != nil {
		http.Error(w, "request too large", 413)
		return
	}
	var request struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      json.RawMessage `json:"id"`
		Method  string          `json:"method"`
		Params  json.RawMessage `json:"params"`
	}
	if json.Unmarshal(body, &request) != nil || request.JSONRPC != "2.0" {
		rpcError(w, nil, -32600, "Invalid request")
		return
	}
	switch request.Method {
	case "initialize", "ping", "notifications/initialized", "notifications/cancelled", "tools/list":
	case "tools/call":
		var params map[string]json.RawMessage
		var name string
		if json.Unmarshal(request.Params, &params) != nil || json.Unmarshal(params["name"], &name) != nil || publicTools[name] == "" {
			rpcError(w, request.ID, -32601, "Only existing findings, evidence, observations and status are available")
			return
		}
		params["name"], _ = json.Marshal(publicTools[name])
		request.Params, _ = json.Marshal(params)
		body, _ = json.Marshal(request)
	default:
		rpcError(w, request.ID, -32601, "Method unavailable")
		return
	}
	result, headers, status, err := g.rpc(r.Context(), body, r.Header.Get("Mcp-Session-Id"))
	if err != nil {
		rpcError(w, request.ID, -32603, "afrog is unavailable")
		return
	}
	if status < 200 || status >= 300 {
		http.Error(w, "afrog rejected the request", 502)
		return
	}
	if len(request.ID) == 0 {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	if request.Method == "tools/list" || request.Method == "initialize" {
		result, err = filterResponse(result, request.Method)
		if err != nil {
			rpcError(w, request.ID, -32603, "afrog MCP response is incompatible")
			return
		}
	}
	if !json.Valid(result) {
		rpcError(w, request.ID, -32603, "Invalid afrog MCP response")
		return
	}
	if session := headers.Get("Mcp-Session-Id"); session != "" {
		w.Header().Set("Mcp-Session-Id", session)
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(result)
}

func verify(g *gateway, public bool) (map[string]any, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
	defer cancel()
	call := func(method string, params any) (map[string]json.RawMessage, error) {
		payload, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
		body, _, status, err := g.rpc(ctx, payload, "")
		if err != nil || status != 200 {
			return nil, fmt.Errorf("MCP handshake failed (HTTP %d)", status)
		}
		var envelope struct {
			Result map[string]json.RawMessage `json:"result"`
			Error  json.RawMessage            `json:"error"`
		}
		if json.Unmarshal(body, &envelope) != nil || envelope.Result == nil || len(envelope.Error) > 0 {
			return nil, errors.New("MCP reply is incompatible")
		}
		return envelope.Result, nil
	}
	init, err := call("initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{}, "clientInfo": map[string]any{"name": "skyshield-afrog-check", "version": "1"}})
	if err != nil {
		return nil, err
	}
	result, err := call("tools/list", map[string]any{})
	if err != nil {
		return nil, err
	}
	var tools []struct {
		Name string `json:"name"`
	}
	if json.Unmarshal(result["tools"], &tools) != nil {
		return nil, errors.New("missing tool catalog")
	}
	found := map[string]bool{}
	for _, t := range tools {
		if public && publicTools[t.Name] != "" || !public && allowedTools[t.Name] {
			found[t.Name] = true
		}
	}
	if len(found) != len(allowedTools) {
		return nil, errors.New("required observation tools are missing")
	}
	statusTool := "server.status"
	if public {
		statusTool = "server_status"
	}
	result, err = call("tools/call", map[string]any{"name": statusTool, "arguments": map[string]any{}})
	if err != nil {
		return nil, err
	}
	var content []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	_ = json.Unmarshal(result["content"], &content)
	mode := ""
	for _, block := range content {
		var status struct {
			Policy struct {
				Mode string `json:"mode"`
			} `json:"policy"`
		}
		if json.Unmarshal([]byte(block.Text), &status) == nil {
			mode = status.Policy.Mode
		}
	}
	if mode != "readonly" {
		return nil, errors.New("afrog did not confirm read-only policy")
	}
	findingsTool := "observe.findings"
	if public {
		findingsTool = "observe_findings"
	}
	findings, err := call("tools/call", map[string]any{"name": findingsTool, "arguments": map[string]any{"limit": 1}})
	if err != nil || string(findings["isError"]) == "true" {
		return nil, errors.New("afrog cannot read the results database")
	}
	var info any
	_ = json.Unmarshal(init["serverInfo"], &info)
	return map[string]any{"serverInfo": info, "mode": mode, "tools": found, "catalogSize": len(tools)}, nil
}

func main() {
	if len(os.Args) == 2 && os.Args[1] == "--relay" {
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		serve(ctx, newRelay("http://afrog-observe:16870"))
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "--self-check" {
		token, err := os.ReadFile("/run/secrets/afrog_token")
		if err != nil {
			log.Fatal("MCP token unavailable")
		}
		result, err := verify(newGateway("http://127.0.0.1:16870", strings.TrimSpace(string(token))), true)
		if err != nil {
			log.Fatal(err)
		}
		if result["catalogSize"] != len(allowedTools) {
			log.Fatal("unexpected exposed tool catalog")
		}
		_ = json.NewEncoder(os.Stdout).Encode(result)
		return
	}
	if len(os.Args) != 1 {
		log.Fatal("unsupported argument")
	}
	token, err := os.ReadFile("/run/secrets/afrog_token")
	if err != nil || len(strings.TrimSpace(string(token))) < 32 {
		log.Fatal("MCP token is missing or invalid")
	}
	if err = os.MkdirAll("/root/.config/afrog", 0700); err != nil {
		log.Fatal(err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	command := exec.CommandContext(ctx, "/usr/local/lib/afrog/afrog", "mcp", "-listen", "127.0.0.1:16871", "-policy", "/etc/afrog/readonly-policy.yaml", "-audit", "/root/.config/afrog/mcp-audit.jsonl")
	command.Stdout = os.Stderr
	command.Stderr = os.Stderr
	if err = command.Start(); err != nil {
		log.Fatal("afrog failed to start")
	}
	go func() { _ = command.Wait(); stop() }()
	defer func() { _ = command.Process.Kill() }()
	g := newGateway("http://127.0.0.1:16871", strings.TrimSpace(string(token)))
	var ready error
	for attempt := 0; attempt < 30; attempt++ {
		_, ready = verify(g, false)
		if ready == nil {
			break
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Second):
		}
	}
	if ready != nil {
		log.Fatal("afrog read-only MCP compatibility check failed")
	}
	log.Print("afrog results MCP is ready")
	serve(ctx, g)
}
