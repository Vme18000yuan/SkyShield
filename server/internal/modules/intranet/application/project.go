package application

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
)

const Kind = "internal_pentest"

var (
	ErrInvalid      = errors.New("内网项目参数无效")
	ErrNotFound     = errors.New("内网资源不存在或无访问权限")
	ErrForbidden    = errors.New("需要分析员或管理员权限")
	ErrConflict     = errors.New("请求编号已用于不同参数")
	ErrScopeChanged = errors.New("项目配置已更改，请重新打开后再试")
	ErrBusy         = errors.New("项目仍有正在执行的任务")
	ErrUnavailable  = errors.New("执行工具未配置或不可用")
)

type Project struct {
	ID               string          `json:"id"`
	DisplayName      string          `json:"displayName"`
	Description      string          `json:"description"`
	OrganizationID   int             `json:"organizationId"`
	OrganizationName string          `json:"organizationName"`
	AssetID          int64           `json:"assetId,string"`
	OwnerUserID      int             `json:"-"`
	CanEditScope     bool            `json:"canEditScope"`
	CIDRs            json.RawMessage `json:"cidrs" gorm:"column:cidrs"`
	TargetInputs     json.RawMessage `json:"targetInputs,omitempty" gorm:"column:target_inputs"`
	Ports            json.RawMessage `json:"ports"`
	BasePorts        json.RawMessage `json:"-" gorm:"column:base_ports"`
	HostCount        int64           `json:"hostCount"`
	ServiceCount     int64           `json:"serviceCount"`
	FindingCount     int64           `json:"findingCount"`
	ActiveScanCount  int64           `json:"activeScanCount"`
	CreatedAt        time.Time       `json:"createdAt"`
}
type CreateProject struct {
	DisplayName    string   `json:"displayName"`
	Description    string   `json:"description"`
	OrganizationID int      `json:"organizationId"`
	CIDRs          []string `json:"cidrs"`
	TargetInputs   []string `json:"targetInputs,omitempty"`
	Ports          []int    `json:"ports"`
}

type ProjectScope struct {
	CIDRs []string `json:"cidrs"`
	Ports []int    `json:"ports"`
}

type UpdateProjectScope struct {
	ProjectScope
	TargetInputs         []string         `json:"targetInputs,omitempty"`
	PreviousTargetInputs []string         `json:"previousTargetInputs,omitempty"`
	Previous             ProjectScope     `json:"previous"`
	Settings             *ProjectSettings `json:"settings,omitempty"`
	PreviousSettings     *ProjectSettings `json:"previousSettings,omitempty"`
}

type ProjectSettings struct {
	Description string `json:"description"`
}

func (p Project) Settings() ProjectSettings {
	return ProjectSettings{Description: p.Description}
}

func (p Project) Scope() ProjectScope {
	return ProjectScope{CIDRs: p.Networks(), Ports: p.PortNumbers()}
}

func (s ProjectScope) Equal(other ProjectScope) bool {
	return slices.Equal(s.CIDRs, other.CIDRs) && slices.Equal(s.Ports, other.Ports)
}

func ValidID(id string) bool         { parsed, e := uuid.Parse(id); return e == nil && parsed.String() == id }
func (p Project) Networks() []string { var out []string; _ = json.Unmarshal(p.CIDRs, &out); return out }
func (p Project) PortNumbers() []int { var out []int; _ = json.Unmarshal(p.Ports, &out); return out }
func (p Project) ConfiguredTargets() []string {
	if len(p.TargetInputs) == 0 {
		return p.Networks()
	}
	var out []string
	_ = json.Unmarshal(p.TargetInputs, &out)
	return out
}
func NormalizeProject(in CreateProject) (CreateProject, error) {
	in.DisplayName = strings.TrimSpace(in.DisplayName)
	if in.OrganizationID <= 0 || in.DisplayName == "" || utf8.RuneCountInString(in.DisplayName) > 200 {
		return in, ErrInvalid
	}
	var err error
	in.CIDRs, err = NormalizeNetworks(in.CIDRs)
	if err != nil {
		return in, err
	}
	in.Ports, err = NormalizePorts(in.Ports)
	if err != nil {
		return in, err
	}
	settings := ProjectSettings{Description: in.Description}
	if err := settings.normalize(); err != nil {
		return in, err
	}
	in.Description = settings.Description
	return in, nil
}

func (s *ProjectSettings) normalize() error {
	s.Description = strings.TrimSpace(s.Description)
	if utf8.RuneCountInString(s.Description) > 4000 || strings.ContainsRune(s.Description, 0) {
		return fmt.Errorf("%w：备注最多 4000 个字符，不能包含空字符", ErrInvalid)
	}
	return nil
}
func NormalizeNetworks(values []string) ([]string, error) {
	if len(values) == 0 {
		return nil, fmt.Errorf("%w：至少需要一个 IP 或 CIDR", ErrInvalid)
	}
	seen := map[string]bool{}
	out := []string{}
	for _, value := range values {
		value = strings.TrimSpace(value)
		p, err := netip.ParsePrefix(value)
		if err != nil {
			if a, e := netip.ParseAddr(value); e == nil {
				p = netip.PrefixFrom(a, a.BitLen())
				err = nil
			}
		}
		if err != nil || p.Addr().Is4In6() || p.Addr().Zone() != "" {
			return nil, fmt.Errorf("%w：无效 IP/CIDR %s", ErrInvalid, value)
		}
		p = p.Masked()
		if p.Addr().IsUnspecified() || p.Addr().IsMulticast() || p.Addr().IsLinkLocalUnicast() {
			return nil, fmt.Errorf("%w：地址不可用于测绘", ErrInvalid)
		}
		if !seen[p.String()] {
			out = append(out, p.String())
			seen[p.String()] = true
		}
	}
	sort.Strings(out)
	return out, nil
}
func ContainsIP(project Project, ip string) bool {
	a, err := netip.ParseAddr(ip)
	if err != nil || a.Is4In6() {
		return false
	}
	for _, cidr := range project.Networks() {
		if p, e := netip.ParsePrefix(cidr); e == nil && p.Contains(a) {
			return true
		}
	}
	return false
}
func ExpandTargets(project Project, requested []string) ([]string, error) {
	scope, err := SelectTargetScope(project, requested)
	if err != nil {
		return nil, err
	}
	out := []string{}
	for _, p := range scope.Prefixes() {
		for ip := p.Addr(); ip.IsValid() && p.Contains(ip); ip = ip.Next() {
			out = append(out, ip.String())
		}
	}
	sort.Strings(out)
	return out, nil
}

type Host struct {
	ID              string    `json:"id"`
	IP              string    `json:"ip"`
	AssetID         int64     `json:"assetId,string"`
	Hostname        string    `json:"hostname"`
	OperatingSystem string    `json:"operatingSystem"`
	ServiceCount    int64     `json:"serviceCount"`
	FirstSeenAt     time.Time `json:"firstSeenAt"`
	LastSeenAt      time.Time `json:"lastSeenAt"`
}
type Service struct {
	ID            string    `json:"id"`
	IP            string    `json:"ip"`
	Port          int       `json:"port"`
	Protocol      string    `json:"protocol"`
	AssetID       int64     `json:"assetId,string"`
	ServiceName   string    `json:"serviceName"`
	Version       string    `json:"version"`
	Banner        string    `json:"banner"`
	ObservationID string    `json:"observationId"`
	LastSeenAt    time.Time `json:"lastSeenAt"`
}
type Finding struct {
	ID              string    `json:"id"`
	DisplayName     string    `json:"displayName"`
	Severity        string    `json:"severity"`
	Vulnclass       string    `json:"vulnclass"`
	Summary         string    `json:"summary"`
	Recommendation  string    `json:"recommendation"`
	Source          string    `json:"source"`
	ObservationID   string    `json:"observationId"`
	VulnerabilityID *int      `json:"vulnerabilityId"`
	CreatedAt       time.Time `json:"createdAt"`
}
type Overview struct {
	ProjectCount   int64              `json:"projectCount"`
	HostCount      int64              `json:"hostCount"`
	ServiceCount   int64              `json:"serviceCount"`
	FindingCount   int64              `json:"findingCount"`
	Critical       int64              `json:"critical"`
	High           int64              `json:"high"`
	Medium         int64              `json:"medium"`
	Low            int64              `json:"low"`
	Info           int64              `json:"info"`
	Unknown        int64              `json:"unknown"`
	TypeCount      int64              `json:"typeCount"`
	Types          []FindingTypeCount `json:"types" gorm:"-"`
	RunningScans   int64              `json:"runningScans"`
	CompletedScans int64              `json:"completedScans"`
	FailedScans    int64              `json:"failedScans"`
}

type FindingTypeCount struct {
	Vulnclass string `json:"vulnclass"`
	Count     int64  `json:"count"`
}
