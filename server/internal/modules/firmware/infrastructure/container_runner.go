package infrastructure

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	app "github.com/yyhuni/lunafox/server/internal/modules/firmware/application"
)

type ContainerRunner struct {
	Root  string
	Image string
	// Volume is the Docker volume mounted at Root in the Server container.
	// Empty retains native-host deployments' existing bind-mount behavior.
	Volume string
	once   sync.Once
	slots  chan struct{}
}

// The shared Runner admits one heavy parser per Server process. Waiting is
// cancellable and does not consume the parser's execution deadline or an AI
// budget. In particular, three ARTEX workers cannot start three 6 GiB JVMs.
func (r *ContainerRunner) acquire(ctx context.Context) (func(), error) {
	r.once.Do(func() { r.slots = make(chan struct{}, 1) })
	select {
	case r.slots <- struct{}{}:
		return func() { <-r.slots }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

var operations = map[string]bool{"inventory": true, "regions": true, "extract": true, "files": true, "read": true, "strings": true, "rules": true, "filesystem_metadata": true, "elf": true, "prepare_program": true, "languages": true, "formats": true, "carve": true, "sbom": true, "cve": true, "certificate": true, "list_procedures": true, "search_strings": true, "search_procedures": true, "analyze_function": true, "xrefs": true, "trace_native_values": true}
var contextRegisterName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,63}$`)

func init() {
	for _, name := range []string{"triage", "disassemble", "security_map", "recover_function"} {
		operations[name] = true
	}
}

func hexAddress(value string) bool {
	if !strings.HasPrefix(value, "0x") || len(value) < 3 || len(value) > 18 {
		return false
	}
	_, err := strconv.ParseUint(value[2:], 16, 64)
	return err == nil
}

func ValidateRequest(in app.ToolRequest) error {
	if in.DecompileSeconds != 0 && (in.DecompileSeconds < 10 || in.DecompileSeconds > 600) {
		return fmt.Errorf("单函数反编译时间需为 10–600 秒；失败后可使用分段反汇编")
	}
	if in.Operation == "recover_function" && (!hexAddress(in.Address) || strings.TrimSpace(in.Reason) == "" || !app.ValidText(in.Reason, 4000)) {
		return fmt.Errorf("函数恢复需提供 address 和基于指令/交叉引用的 reason")
	}
	if in.Operation == "disassemble" && (in.Address == "" && in.Procedure == "" || in.Address != "" && !hexAddress(in.Address) || in.Length < 0 || in.Length > 65536) {
		return app.ErrInvalid
	}
	if !operations[in.Operation] || in.Offset < 0 || int64(in.Offset) > 2<<30 || len(in.Query) > 200 || len(in.Procedure) > 512 || len(in.Address) > 80 {
		return app.ErrInvalid
	}
	for _, v := range []string{in.Path, in.Query, in.Procedure, in.Address, in.EntryPoint, in.BaseAddress, in.InstructionSet, in.ABI, in.Reason, in.LanguageID, in.CompilerSpecID} {
		if strings.ContainsRune(v, 0) {
			return app.ErrInvalid
		}
	}
	if in.Path != "" && in.Path != "firmware" && (!filepath.IsLocal(in.Path) || strings.Contains(in.Path, "\\") || strings.HasPrefix(in.Path, "checkpoints/") || strings.HasPrefix(in.Path, ".private/")) {
		return fmt.Errorf("%w：仅能读取本任务的相对产物路径", app.ErrInvalid)
	}
	if in.Format != "" && in.Format != "raw-binary" {
		return app.ErrInvalid
	}
	if in.Backend != "" && in.Backend != "auto" && in.Backend != "rea" && in.Backend != "ghidra" {
		return app.ErrInvalid
	}
	if in.Operation == "carve" && (in.Length <= 0 || in.Length > 1<<30) {
		return app.ErrInvalid
	}
	preparing := in.Operation == "prepare_program" || in.Format == "raw-binary" && (in.LanguageID != "" || in.Architecture == "riscv32" || in.Architecture == "riscv64")
	if preparing {
		if !hexAddress(in.BaseAddress) || !hexAddress(in.EntryPoint) || strings.TrimSpace(in.Reason) == "" || !app.ValidText(in.Reason, 4000) || len(in.MemoryMap) > 16 {
			return fmt.Errorf("加载模型需提供 baseAddress、entryPoint 和依据 reason")
		}
		if in.LanguageID != "" {
			if len(in.LanguageID) > 160 || in.CompilerSpecID == "" || len(in.CompilerSpecID) > 80 || len(in.ContextRegisters) > 16 {
				return app.ErrInvalid
			}
			for name, value := range in.ContextRegisters {
				if !contextRegisterName.MatchString(name) || !hexAddress(value) {
					return app.ErrInvalid
				}
			}
		} else if (in.Architecture != "riscv32" && in.Architecture != "riscv64") || len(in.InstructionSet) > 40 || in.InstructionSet == "" || len(in.ABI) > 12 || in.ABI == "" {
			return fmt.Errorf("查询 languages 选择通用 languageId/compilerSpecId，或提供 RISC-V architecture/instructionSet/abi 构造 ELF")
		}
		for _, region := range in.MemoryMap {
			if !hexAddress(region.Address) || region.Size <= 0 || region.Size > 256<<20 || region.Offset != nil && *region.Offset < 0 || region.Permissions != "" && region.Permissions != "r" && region.Permissions != "rw" && region.Permissions != "rx" && region.Permissions != "rwx" {
				return app.ErrInvalid
			}
		}
	} else if in.Format == "raw-binary" {
		if in.Architecture != "arm" && in.Architecture != "arm64" && in.Architecture != "x86" && in.Architecture != "x86_64" {
			return fmt.Errorf("该裸固件架构需要专用加载器；不得猜测架构")
		}
		if !hexAddress(in.EntryPoint) {
			return app.ErrInvalid
		}
	}
	return nil
}

type cappedBuffer struct {
	bytes.Buffer
	limit int
}

func (b *cappedBuffer) Write(p []byte) (int, error) {
	if b.Len()+len(p) > b.limit {
		return 0, fmt.Errorf("工具输出超过证据容量")
	}
	return b.Buffer.Write(p)
}
func (r *ContainerRunner) command(ctx context.Context, name string, args []string, input []byte) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "docker", args...)
	cmd.Stdin = bytes.NewReader(input)
	cmd.WaitDelay = 3 * time.Second
	out := &cappedBuffer{limit: 8 << 20}
	errout := &cappedBuffer{limit: 32 << 10}
	cmd.Stdout = out
	cmd.Stderr = errout
	e := cmd.Run()
	if name != "" {
		cleanup, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = exec.CommandContext(cleanup, "docker", "rm", "-f", name).Run()
	}
	if e != nil {
		return nil, fmt.Errorf("%w：%v；%s", app.ErrUnavailable, e, strings.TrimSpace(errout.String()))
	}
	return out.Bytes(), nil
}
func (r *ContainerRunner) baseArgs(name string) []string {
	return []string{"run", "--rm", "--init", "--name", name, "--network", "none", "--read-only", "--cap-drop", "ALL", "--security-opt", "no-new-privileges", "--security-opt", "label=disable", "--pids-limit", "256", "--memory", "6g", "--cpus", "2", "--user", fmt.Sprintf("%d:%d", os.Getuid(), os.Getgid()), "--tmpfs", "/tmp:rw,nosuid,nodev,size=1g", "--interactive"}
}
func (r *ContainerRunner) imagePresent(ctx context.Context) bool {
	if strings.TrimSpace(r.Image) == "" {
		return false
	}
	checkCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	return exec.CommandContext(checkCtx, "docker", "image", "inspect", r.Image).Run() == nil
}
func (r *ContainerRunner) grypeDBMounts() []string {
	if r.Root == "" || !filepath.IsAbs(r.Root) {
		return nil
	}
	dbDir := filepath.Join(r.Root, "grype-db")
	info, err := os.Stat(dbDir)
	if err != nil || !info.IsDir() {
		return nil
	}
	if r.Volume == "" {
		return []string{"--mount", "type=bind,source=" + dbDir + ",target=/grype-db,readonly"}
	}
	if !dockerVolumeName.MatchString(r.Volume) {
		return nil
	}
	return []string{"--mount", "type=volume,source=" + r.Volume + ",volume-subpath=grype-db,target=/grype-db,readonly"}
}
func (r *ContainerRunner) Capabilities(ctx context.Context) ([]app.Capability, error) {
	if !r.imagePresent(ctx) {
		return []app.Capability{{Name: "firmware-worker", Available: false, Detail: "固件分析镜像尚未下载（首次部署默认跳过以提速）；可执行 ./deploy.sh pull-firmware 按需下载"}}, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	name := "skyshield-fw-doctor-" + uuid.NewString()
	args := append(r.baseArgs(name), r.grypeDBMounts()...)
	args = append(args, r.Image, "doctor")
	raw, e := r.command(ctx, name, args, nil)
	if e != nil {
		return []app.Capability{{Name: "firmware-worker", Available: false, Detail: e.Error()}}, nil
	}
	var out []app.Capability
	if e = json.Unmarshal(raw, &out); e != nil {
		return nil, e
	}
	return out, nil
}
func (r *ContainerRunner) Execute(ctx context.Context, b app.Binding, in app.ToolRequest) (app.Evidence, error) {
	out := app.Evidence{Tool: in.Operation, Status: "failed", TargetSHA256: b.Image.SHA256}
	if e := ValidateRequest(in); e != nil {
		return out, e
	}
	if !app.ValidID(b.Run.ID) || !filepath.IsAbs(r.Root) || !filepath.IsLocal(b.Image.StorageKey) {
		return out, app.ErrInvalid
	}
	release, e := r.acquire(ctx)
	if e != nil {
		return out, e
	}
	defer release()
	root, e := os.OpenRoot(r.Root)
	if e != nil {
		return out, e
	}
	f, e := root.Open(b.Image.StorageKey)
	root.Close()
	if e != nil {
		return out, e
	}
	stat, e := f.Stat()
	f.Close()
	if e != nil || !stat.Mode().IsRegular() {
		return out, app.ErrInvalid
	}
	work := filepath.Join(r.Root, "runs", b.Run.ID)
	if e = os.MkdirAll(work, 0700); e != nil {
		return out, e
	}
	// A wall-clock limit contains a single parser invocation, not the AI task.
	ctx, cancel := context.WithTimeout(ctx, 30*time.Minute)
	defer cancel()
	name := "skyshield-fw-" + uuid.NewString()
	args := r.baseArgs(name)
	mounts, e := r.storageMounts(b.Image.StorageKey, b.Run.ID)
	if e != nil {
		return out, e
	}
	args = append(args, mounts...)
	args = append(args, r.grypeDBMounts()...)
	args = append(args, r.Image, "analyze")
	input, _ := json.Marshal(map[string]any{"request": in, "imageSha256": b.Image.SHA256, "invocationId": uuid.NewString()})
	raw, e := r.command(ctx, name, args, input)
	if e != nil {
		if ctx.Err() != nil {
			return out, ctx.Err()
		}
		out.Status = "unavailable"
		out.Payload, _ = json.Marshal(map[string]any{"status": "unavailable", "error": e.Error(), "operation": in.Operation})
		return out, nil
	}
	var envelope struct {
		Status       string `json:"status"`
		TargetSHA256 string `json:"targetSha256"`
	}
	if json.Unmarshal(raw, &envelope) != nil {
		return out, fmt.Errorf("工具未返回可验证的 JSON")
	}
	switch envelope.Status {
	case "complete", "partial", "failed", "unavailable":
		out.Status = envelope.Status
	default:
		return out, fmt.Errorf("工具覆盖状态无效")
	}
	if len(envelope.TargetSHA256) == 64 {
		out.TargetSHA256 = envelope.TargetSHA256
	}
	out.Payload = raw
	return out, nil
}

var _ io.Writer = (*cappedBuffer)(nil)

var dockerVolumeName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]+$`)

func (r *ContainerRunner) storageMounts(imageKey, runID string) ([]string, error) {
	if !app.ValidID(runID) || !filepath.IsLocal(imageKey) || strings.ContainsAny(imageKey, ",\\\x00") {
		return nil, app.ErrInvalid
	}
	if r.Volume == "" {
		return []string{"--mount", "type=bind,source=" + filepath.Join(r.Root, imageKey) + ",target=/sample.bin,readonly", "--mount", "type=bind,source=" + filepath.Join(r.Root, "runs", runID) + ",target=/work"}, nil
	}
	if !dockerVolumeName.MatchString(r.Volume) {
		return nil, app.ErrInvalid
	}
	// Docker resolves subpaths in its own storage. No host directory identity
	// is assumed, and the worker sees only this sample and this run's output.
	return []string{"--mount", "type=volume,source=" + r.Volume + ",volume-subpath=" + filepath.ToSlash(imageKey) + ",target=/sample.bin,readonly", "--mount", "type=volume,source=" + r.Volume + ",volume-subpath=runs/" + runID + ",target=/work"}, nil
}
