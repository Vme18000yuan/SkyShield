package application

import (
	"bytes"
	"encoding/json"
	"fmt"
	"path"
	"slices"
	"strings"
)

// ScanOptions is an immutable, per-scan execution plan. Enabling one capability
// does not enable the others, or change discovery jobs.
type ScanOptions struct {
	InventoryTool string               `json:"inventoryTool,omitempty"`
	InventoryPort int                  `json:"inventoryPort,omitempty"`
	Services      []string             `json:"services,omitempty"`
	BruteForce    bool                 `json:"bruteForce,omitempty"`
	WebPOC        bool                 `json:"webPoc,omitempty"`
	POCFilter     string               `json:"pocFilter,omitempty"`
	RedisExploit  *RedisExploitOptions `json:"redisExploit,omitempty"`
	Reason        string               `json:"reason,omitempty"`
}

type RedisExploitOptions struct {
	WritePath    string `json:"writePath"`
	WriteContent string `json:"writeContent"`
}

var AssessmentServices = []string{"netbios", "smb", "ssh", "ftp", "mysql", "mssql", "postgresql", "oracle", "redis", "mongodb", "memcached", "rdp", "vnc"}

// NetExec's unmodified SMB discovery also probes RPC and directory ports.
func NetexecInventoryPorts(smbPort int) []int {
	ports := []int{88, 135, 389, 636, 3268, 9389, smbPort}
	slices.Sort(ports)
	return slices.Compact(ports)
}

func (o *ScanOptions) UnmarshalJSON(data []byte) error {
	type plain ScanOptions
	var value plain
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&value); err != nil {
		return fmt.Errorf("%w：扫描选项无效：%v", ErrInvalid, err)
	}
	*o = ScanOptions(value)
	return nil
}

func NormalizeScanOptions(mode string, o ScanOptions) (ScanOptions, error) {
	if mode != "discovery" && mode != "assessment" {
		return ScanOptions{}, ErrInvalid
	}
	o.InventoryTool = strings.TrimSpace(o.InventoryTool)
	o.Reason = strings.TrimSpace(o.Reason)
	o.POCFilter = strings.TrimSpace(o.POCFilter)
	invalid := func(message string) (ScanOptions, error) {
		return ScanOptions{}, fmt.Errorf("%w：%s", ErrInvalid, message)
	}
	if len(o.Services) > len(AssessmentServices) || len(o.Reason) > 2000 {
		return invalid("扫描选项超出长度限制")
	}
	if o.InventoryTool != "" {
		if mode != "assessment" || (o.InventoryTool != "impacket" && o.InventoryTool != "netexec") || len(o.Services) > 0 || o.BruteForce || o.WebPOC || o.POCFilter != "" || o.RedisExploit != nil || o.Reason != "" {
			return invalid("SMB 盘点仅支持独立的 assessment 任务")
		}
		if o.InventoryTool == "impacket" && o.InventoryPort != 0 || o.InventoryTool == "netexec" && (o.InventoryPort < 1 || o.InventoryPort > 65535 || o.InventoryPort == 139) {
			return invalid("SMB 盘点端口无效")
		}
		return o, nil
	}
	if o.InventoryPort != 0 {
		return invalid("盘点端口需要指定盘点工具")
	}
	if mode != "assessment" {
		if len(o.Services) > 0 || o.BruteForce || o.WebPOC || o.POCFilter != "" || o.RedisExploit != nil || o.Reason != "" {
			return invalid("服务选择、暴力破解、Web PoC 和 Redis 利用只用于 assessment 模式")
		}
		return ScanOptions{}, nil
	}
	o.Services = slices.Clone(o.Services)
	for _, service := range o.Services {
		if !slices.Contains(AssessmentServices, service) {
			return invalid("不支持的服务模块：" + service)
		}
	}
	slices.Sort(o.Services)
	o.Services = slices.Compact(o.Services)
	if (o.BruteForce || o.WebPOC || o.RedisExploit != nil) && o.Reason == "" {
		return invalid("请填写 reason，说明本次检查与任务目标或已有服务证据的关系")
	}
	if o.BruteForce && len(o.Services) > 0 {
		eligible := false
		for _, service := range o.Services {
			eligible = eligible || service != "netbios" && service != "memcached"
		}
		if !eligible {
			return invalid("请选择支持口令验证的服务模块")
		}
	}
	if o.POCFilter != "" {
		if !o.WebPOC || len(o.POCFilter) > 256 {
			return invalid("pocFilter 需与 webPoc 一起使用，最多 256 字节")
		}
		for _, ch := range o.POCFilter {
			if !(ch >= 'a' && ch <= 'z' || ch >= 'A' && ch <= 'Z' || ch >= '0' && ch <= '9' || strings.ContainsRune("-_,.", ch)) {
				return invalid("pocFilter 仅接受内置 PoC 名称关键词，以逗号分隔")
			}
		}
		for _, part := range strings.Split(o.POCFilter, ",") {
			if len(part) < 2 {
				return invalid("每个 PoC 关键词至少包含两个字符")
			}
		}
	}
	if o.RedisExploit != nil {
		r := *o.RedisExploit
		if !path.IsAbs(r.WritePath) || path.Clean(r.WritePath) != r.WritePath || r.WritePath == "/" || len(r.WritePath) > 1024 || strings.ContainsAny(r.WritePath, "\x00\r\n") || len(r.WriteContent) == 0 || len(r.WriteContent) > 4096 || strings.ContainsRune(r.WriteContent, 0) {
			return invalid("Redis 利用需指定规范绝对文件路径及 1–4096 字节的写入内容")
		}
		o.RedisExploit = &r
	}
	return o, nil
}

func (o ScanOptions) RequiredFeatures() []string {
	out := []string{}
	if len(o.Services) > 0 {
		out = append(out, "service_selection")
	}
	if o.BruteForce {
		out = append(out, "brute_force")
	}
	if o.WebPOC {
		out = append(out, "web_poc")
	}
	if o.RedisExploit != nil {
		out = append(out, "redis_file_write")
	}
	return out
}
