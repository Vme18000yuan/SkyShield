package infrastructure

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	app "github.com/yyhuni/lunafox/server/internal/modules/intranet/application"
)

type Scanner struct {
	Root string
}

func (s *Scanner) fscan() app.Capability {
	raw, e := os.ReadFile(filepath.Join(s.Root, "fscan.json"))
	if e != nil {
		return app.Capability{Message: "尚未安装 fscan，请运行 scripts/install-intranet-tools.py"}
	}
	var manifest struct {
		Version, Commit, SHA256 string
		Features                []string
	}
	if json.Unmarshal(raw, &manifest) != nil || manifest.Commit != "477d81b0083a4b88fb99e4f8eb6fbab538bc8881" {
		return app.Capability{Message: "fscan 安装清单无效"}
	}
	f, e := os.Open(filepath.Join(s.Root, "fscan"))
	if e != nil {
		return app.Capability{Message: "fscan 不可用"}
	}
	defer f.Close()
	h := sha256.New()
	_, e = io.Copy(h, f)
	st, se := f.Stat()
	if e != nil || se != nil || st.Mode()&0111 == 0 || hex.EncodeToString(h.Sum(nil)) != manifest.SHA256 {
		return app.Capability{Message: "fscan 校验失败，请重新安装"}
	}
	return app.Capability{Ready: true, Version: manifest.Version, Features: manifest.Features}
}
func (s *Scanner) Capabilities(ctx context.Context, _ int) (app.Capabilities, error) {
	return app.Capabilities{Fscan: s.fscan(), Impacket: s.impacket(ctx), Netexec: s.netexec(ctx), Executor: "本机服务端"}, nil
}
func (s *Scanner) Scan(ctx context.Context, p app.Project, scan app.Scan, progress func(string)) (app.ScanOutput, error) {
	var targets []string
	if scan.Mode != "discovery" && scan.Mode != "assessment" {
		return app.ScanOutput{}, app.ErrInvalid
	}
	if json.Unmarshal(scan.Targets, &targets) != nil {
		return app.ScanOutput{}, app.ErrInvalid
	}
	if !slices.ContainsFunc(targets, func(target string) bool { return strings.Contains(target, "/") }) {
		return s.scanTargets(ctx, p, scan, progress)
	}
	scope, err := app.SelectTargetScope(p, targets)
	if err != nil {
		return app.ScanOutput{}, err
	}
	var combined app.ScanOutput
	for batch, err := range scope.Batches(ctx) {
		if err != nil {
			return combined, err
		}
		scan.Targets, _ = json.Marshal(batch)
		out, err := s.scanTargets(ctx, p, scan, progress)
		combined.EngineVersion = out.EngineVersion
		combined.Incomplete = out.Incomplete
		combined.Diagnostic = out.Diagnostic
		remaining := 20000 - len(combined.Observations)
		if len(out.Observations) > remaining {
			combined.Observations = append(combined.Observations, out.Observations[:remaining]...)
			combined.Incomplete = true
			return combined, errors.New("结果超过 20000 条，已保留部分记录")
		}
		combined.Observations = append(combined.Observations, out.Observations...)
		if err != nil || out.Incomplete {
			return combined, err
		}
	}
	return combined, nil
}

func (s *Scanner) scanTargets(ctx context.Context, p app.Project, scan app.Scan, progress func(string)) (app.ScanOutput, error) {
	options, e := scanOptions(scan)
	if e != nil {
		return app.ScanOutput{}, e
	}
	if options.InventoryTool == "impacket" {
		return s.impacketScan(ctx, p, scan, progress)
	}
	if options.InventoryTool == "netexec" {
		return s.netexecScan(ctx, p, scan, options.InventoryPort, progress)
	}
	caps := s.fscan()
	out := app.ScanOutput{EngineVersion: caps.Version}
	if !caps.Ready {
		return out, errors.New(caps.Message)
	}
	for _, feature := range options.RequiredFeatures() {
		if !slices.Contains(caps.Features, feature) {
			return out, fmt.Errorf("fscan 缺少 %s 能力，请更新内网工具", feature)
		}
	}
	if options.POCFilter != "" {
		names, e := s.POCNames()
		if e != nil {
			return out, e
		}
		if e = validatePOCFilter(options.POCFilter, names); e != nil {
			return out, e
		}
	}
	var targets []string
	var ports []int
	if json.Unmarshal(scan.Targets, &targets) != nil || json.Unmarshal(scan.Ports, &ports) != nil || len(targets) == 0 || len(ports) == 0 {
		return out, app.ErrInvalid
	}
	portText := []string{}
	for _, port := range ports {
		if port < 1 || port > 65535 {
			return out, app.ErrInvalid
		}
		portText = append(portText, strconv.Itoa(port))
	}
	projectScope, e := app.NewTargetScope(p.Networks())
	if e != nil {
		return out, e
	}
	for _, ip := range targets {
		if !projectScope.ContainsIP(ip) {
			return out, app.ErrInvalid
		}
	}
	dir, e := os.MkdirTemp("", "skyshield-intranet-")
	if e != nil {
		return out, e
	}
	defer os.RemoveAll(dir)
	targetFile := filepath.Join(dir, "targets.txt")
	if e = os.WriteFile(targetFile, []byte(strings.Join(targets, "\n")), 0600); e != nil {
		return out, e
	}
	portFile := filepath.Join(dir, "ports.txt")
	if e = os.WriteFile(portFile, []byte(strings.Join(portText, "\n")+"\n"), 0600); e != nil {
		return out, e
	}
	output := filepath.Join(dir, "results.json")
	scopeFile := filepath.Join(dir, "scope.json")
	scope, _ := json.Marshal(map[string]any{"targets": targets, "ports": ports})
	if e = os.WriteFile(scopeFile, scope, 0600); e != nil {
		return out, e
	}
	args, e := fscanArguments(scan, targetFile, output, portFile)
	if e != nil {
		return out, e
	}
	cmd := exec.CommandContext(ctx, filepath.Join(s.Root, "fscan"), args...)
	cmd.Dir = dir
	cmd.Env = []string{"PATH=/usr/bin:/bin", "LANG=C.UTF-8", "TMPDIR=" + dir, "SKYSHIELD_SCAN_SCOPE_FILE=" + scopeFile}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		e := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if e == syscall.ESRCH {
			return os.ErrProcessDone
		}
		return e
	}
	cmd.WaitDelay = 5 * time.Second
	logs := &limitedLog{}
	cmd.Stdout = logs
	cmd.Stderr = logs
	phase := "探测主机、开放端口和服务"
	if options.BruteForce {
		phase += "；暴力破解"
	}
	if options.WebPOC {
		phase += "；Web PoC"
	}
	if options.RedisExploit != nil {
		phase += "；Redis 文件写入验证"
	}
	progress(phase)
	runErr := cmd.Run()
	raw, e := readLimited(output, 32<<20)
	complete := e == nil
	if e != nil || !json.Valid(raw) {
		raw, e = readLimited(output+".realtime.tmp", 32<<20)
		complete = false
	}
	if e == nil {
		out.Observations, e = parseFscan(raw, targets, ports, complete)
	}
	if e != nil {
		out.Incomplete = true
		out.Diagnostic = "fscan 输出无法完整解析"
	}
	if !complete {
		out.Incomplete = true
	}
	if options.RedisExploit != nil {
		seen := false
		for _, observation := range out.Observations {
			var detail map[string]any
			_ = json.Unmarshal(observation.Details, &detail)
			if detail["operation"] != "redis_file_write" {
				continue
			}
			seen = true
			if detail["success"] != true || detail["config_restored"] != true || detail["temporary_key_removed"] != true {
				out.Incomplete = true
				out.Diagnostic = strings.TrimSpace(out.Diagnostic + "\nRedis 文件写入或恢复未完整完成，请查看操作证据中的 error / restore_error / cleanup_error。")
			}
		}
		if !seen {
			out.Incomplete = true
			out.Diagnostic = strings.TrimSpace(out.Diagnostic + "\n未获得 Redis 文件写入结果，不能认定利用成功；若执行被中断，需复核目标配置与文件状态。")
		}
	}
	if runErr != nil {
		out.Incomplete = true
		out.Diagnostic = strings.TrimSpace(out.Diagnostic + "\n" + logs.String())
		if ctx.Err() != nil {
			return out, ctx.Err()
		}
		return out, fmt.Errorf("fscan 执行失败：%w", runErr)
	}
	if e != nil {
		return out, e
	}
	return out, nil
}

type limitedLog struct{ bytes.Buffer }

func (b *limitedLog) Write(p []byte) (int, error) {
	n := len(p)
	if b.Len() < 16384 {
		_, _ = b.Buffer.Write(p[:min(n, 16384-b.Len())])
	}
	return n, nil
}
func readLimited(path string, max int64) ([]byte, error) {
	f, e := os.Open(path)
	if e != nil {
		return nil, e
	}
	defer f.Close()
	data, e := io.ReadAll(io.LimitReader(f, max+1))
	if len(data) > int(max) {
		return nil, errors.New("结果超过存储上限")
	}
	return data, e
}

type fscanRecord struct {
	Time                 time.Time `json:"time"`
	Type, Target, Status string
	Details              map[string]any
}

func parseFscan(raw []byte, targets []string, ports []int, complete bool) ([]app.Observation, error) {
	records := []fscanRecord{}
	var parseErr error
	if complete {
		var doc struct {
			ScanTime                      time.Time `json:"scan_time"`
			Hosts, Ports, Services, Vulns []fscanRecord
		}
		if e := json.Unmarshal(raw, &doc); e != nil || doc.ScanTime.IsZero() {
			return nil, errors.New("无效 fscan JSON")
		}
		records = append(records, doc.Hosts...)
		records = append(records, doc.Ports...)
		records = append(records, doc.Services...)
		records = append(records, doc.Vulns...)
	} else {
		lines := bufio.NewScanner(bytes.NewReader(raw))
		lines.Buffer(make([]byte, 4096), 1<<20)
		for lines.Scan() {
			var item fscanRecord
			if json.Unmarshal(lines.Bytes(), &item) != nil {
				parseErr = errors.New("部分结果行损坏")
				continue
			}
			records = append(records, item)
		}
		if lines.Err() != nil {
			parseErr = lines.Err()
		}
	}
	hosts := map[string]bool{}
	selected := map[int]bool{}
	for _, ip := range targets {
		hosts[ip] = true
	}
	for _, port := range ports {
		selected[port] = true
	}
	out := []app.Observation{}
	for _, r := range records {
		if len(out) >= 20000 {
			return out, errors.New("结果超过 20000 条，已保留部分记录")
		}
		ip := r.Target
		port := 0
		if strings.Contains(ip, "://") {
			if u, e := url.Parse(ip); e == nil {
				ip = u.Hostname()
				port, _ = strconv.Atoi(u.Port())
				if u.Port() == "" && u.Scheme == "http" {
					port = 80
				}
				if u.Port() == "" && u.Scheme == "https" {
					port = 443
				}
			}
		} else if h, v, e := net.SplitHostPort(ip); e == nil {
			ip = h
			port, _ = strconv.Atoi(v)
		}
		if v, ok := r.Details["port"].(float64); ok && v == float64(int(v)) {
			port = int(v)
		}
		a, e := netip.ParseAddr(ip)
		if e != nil || !hosts[a.String()] || port < 0 || port > 65535 || port > 0 && !selected[port] {
			parseErr = errors.New("已丢弃范围外或无效扫描记录")
			continue
		}
		switch r.Type {
		case "HOST", "PORT", "SERVICE", "VULN":
		default:
			parseErr = errors.New("未知扫描记录类型")
			continue
		}
		if r.Type != "HOST" && port == 0 {
			parseErr = errors.New("服务记录缺少端口")
			continue
		}
		if r.Details == nil {
			r.Details = map[string]any{}
		}
		if r.Details["type"] == "weak_credential" {
			service, _ := r.Details["service"].(string)
			r.Details["vulnerability"] = strings.TrimSpace(service + " 弱口令")
			r.Details["severity"] = "high"
		}
		details, _ := json.Marshal(r.Details)
		if len(details) > 65536 {
			parseErr = errors.New("单条证据超过 64 KiB")
			continue
		}
		out = append(out, app.Observation{IP: a.String(), Port: port, Kind: r.Type, Status: r.Status, Details: details, ObservedAt: r.Time})
	}
	return out, parseErr
}
