package application

import (
	"context"
	"fmt"
	"math/big"
	"net/netip"
	"slices"
	"strings"
	"unicode/utf8"
)

type Facade struct {
	Store       Store
	Scanner     Scanner
	LookupNetIP func(context.Context, string, string) ([]netip.Addr, error)
}

func (f *Facade) CreateProject(ctx context.Context, user int, in CreateProject) (*Project, error) {
	if user <= 0 {
		return nil, ErrInvalid
	}
	var err error
	if in.TargetInputs != nil {
		in.TargetInputs, err = normalizeTargetInputs(in.TargetInputs)
		if err != nil {
			return nil, err
		}
		in.CIDRs, err = f.resolveTargetInputs(ctx, in.TargetInputs)
		if err != nil {
			return nil, err
		}
	}
	in, err = NormalizeProject(in)
	if err != nil {
		return nil, err
	}
	return f.Store.CreateProject(ctx, user, in)
}

func (f *Facade) UpdateProjectScope(ctx context.Context, user int, id string, in UpdateProjectScope) (*Project, error) {
	if user <= 0 || !ValidID(id) || len(in.Previous.CIDRs) == 0 || len(in.Previous.Ports) == 0 {
		return nil, ErrInvalid
	}
	if len(in.Ports) == 0 {
		return nil, fmt.Errorf("%w：至少保留一个端口", ErrInvalid)
	}
	var err error
	if (in.TargetInputs == nil) != (in.PreviousTargetInputs == nil) {
		return nil, ErrInvalid
	}
	if in.TargetInputs != nil {
		in.TargetInputs, err = normalizeTargetInputs(in.TargetInputs)
		if err != nil {
			return nil, err
		}
		current, err := f.Store.GetProject(ctx, user, id, true)
		if err != nil {
			return nil, err
		}
		if slices.Equal(in.TargetInputs, current.ConfiguredTargets()) {
			in.CIDRs = current.Networks()
		} else {
			if !current.Scope().Equal(in.Previous) || !slices.Equal(in.PreviousTargetInputs, current.ConfiguredTargets()) {
				return nil, ErrScopeChanged
			}
			in.CIDRs, err = f.resolveTargetInputs(ctx, in.TargetInputs)
			if err != nil {
				return nil, err
			}
		}
	}
	in.CIDRs, err = NormalizeNetworks(in.CIDRs)
	if err != nil {
		return nil, err
	}
	in.Ports, err = NormalizePorts(in.Ports)
	if err != nil {
		return nil, err
	}
	if (in.Settings == nil) != (in.PreviousSettings == nil) {
		return nil, ErrInvalid
	}
	if in.Settings != nil {
		if err = in.Settings.normalize(); err != nil {
			return nil, err
		}

	}
	return f.Store.UpdateProjectScope(ctx, user, id, in)
}

func (f *Facade) CreateScan(ctx context.Context, user int, project string, in CreateScan) (*Scan, error) {
	if !ValidID(project) || !ValidID(in.RequestID) {
		return nil, ErrInvalid
	}
	p, err := f.Store.GetProject(ctx, user, project, true)
	if err != nil {
		return nil, err
	}
	if in.Mode != "discovery" && in.Mode != "assessment" {
		return nil, ErrInvalid
	}
	in.Options, err = NormalizeScanOptions(in.Mode, in.Options)
	if err != nil {
		return nil, err
	}
	caps, err := f.Scanner.Capabilities(ctx, user)
	if err != nil {
		return nil, err
	}
	if in.Options.InventoryTool != "" {
		capability := caps.Impacket
		if in.Options.InventoryTool == "netexec" {
			capability = caps.Netexec
		}
		if !capability.Ready {
			return nil, fmt.Errorf("%w：%s", ErrUnavailable, capability.Message)
		}
		if in.Options.InventoryTool == "netexec" {
			needed := NetexecInventoryPorts(in.Options.InventoryPort)
			if len(in.Ports) == 0 {
				in.Ports = needed
			} else {
				for _, port := range needed {
					if !slices.Contains(in.Ports, port) {
						return nil, fmt.Errorf("%w：NetExec 需要选择 SMB 及 RPC/AD 端口 %v", ErrInvalid, needed)
					}
				}
			}
		} else if len(in.Ports) == 0 {
			in.Ports = []int{445}
		}
		if in.Options.InventoryTool == "impacket" && (len(in.Ports) != 1 || in.Ports[0] == 139) {
			return nil, fmt.Errorf("%w：SMB 盘点需要一个 TCP 端口，不能使用 139", ErrInvalid)
		}
	} else {
		if !caps.Fscan.Ready {
			return nil, fmt.Errorf("%w：%s", ErrUnavailable, caps.Fscan.Message)
		}
		for _, feature := range in.Options.RequiredFeatures() {
			if !slices.Contains(caps.Fscan.Features, feature) {
				return nil, fmt.Errorf("%w：当前 fscan 未安装 %s 能力，请更新内网工具", ErrUnavailable, feature)
			}
		}
	}
	scope, err := SelectTargetScope(*p, in.Targets)
	if err != nil {
		return nil, err
	}
	if in.Options.InventoryTool == "impacket" && scope.Count().Cmp(big.NewInt(32)) > 0 {
		return nil, fmt.Errorf("%w：SMB 盘点单次最多 32 个地址", ErrInvalid)
	}
	if in.Options.InventoryTool == "netexec" && scope.Count().Cmp(big.NewInt(8)) > 0 {
		return nil, fmt.Errorf("%w：NetExec 盘点单次最多 8 个地址", ErrInvalid)
	}
	in.Targets = scope.Targets()
	if scope.Count().Cmp(big.NewInt(TargetBatchSize)) <= 0 {
		in.Targets, err = ExpandTargets(*p, in.Targets)
		if err != nil {
			return nil, err
		}
	}
	if in.Options.InventoryTool == "netexec" {
		for _, target := range in.Targets {
			ip, e := netip.ParseAddr(target)
			if e != nil || !ip.Is4() {
				return nil, fmt.Errorf("%w：NetExec 盘点当前仅支持 IPv4", ErrInvalid)
			}
		}
	}
	in.Ports, err = p.ScanPorts(in.Mode, in.TaskID, in.Ports)
	if err != nil {
		return nil, err
	}
	return f.Store.CreateScan(ctx, user, *p, in)
}
func (f *Facade) CreateRun(ctx context.Context, user int, project string, in CreateRun) (*Run, error) {
	in.Goal = strings.TrimSpace(in.Goal)
	if user <= 0 || !ValidID(project) || !ValidID(in.RequestID) || in.Goal == "" || utf8.RuneCountInString(in.Goal) > 4000 {
		return nil, ErrInvalid
	}
	if len(in.LLMProfileIDs) > 8 {
		return nil, ErrInvalid
	}
	for _, id := range in.LLMProfileIDs {
		if !ValidID(id) {
			return nil, ErrInvalid
		}
	}
	return f.Store.CreateRun(ctx, user, project, in)
}
