// Package config implements configuration target discovery, safe editing,
// presets, connectivity testing and migration helpers. It deliberately does
// not depend on core or the engine.
package config

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/jeanhua/lambda/internal/domain"
	"github.com/jeanhua/lambda/internal/planner"
)

// RawState is the backend-specific read result of a target.
type RawState struct {
	Values   map[string]string
	Origins  map[string]string
	Exists   bool
	Warnings []string
}

// Target is one configurable item (a file or a tool's environment settings).
type Target struct {
	Info      domain.ConfigTargetInfo
	Read      func(ctx context.Context) (RawState, error)
	PlanWrite func(ctx context.Context, desired map[string]string) (*planner.Plan, error)
	Test      func(ctx context.Context, values map[string]string) domain.ConnectivityResult
}

// State reads the current values and annotates them with metadata and the
// matching preset, if any.
func (t *Target) State(ctx context.Context) (domain.ConfigState, error) {
	if t.Read == nil {
		return domain.ConfigState{}, fmt.Errorf("配置目标 %s 不支持读取", t.Info.ID)
	}
	raw, err := t.Read(ctx)
	if err != nil {
		return domain.ConfigState{}, err
	}
	values := raw.Values
	if values == nil {
		values = map[string]string{}
	}
	for _, f := range t.Info.Fields {
		if _, ok := values[f.Key]; !ok {
			values[f.Key] = ""
		}
	}
	state := domain.ConfigState{
		Target:       t.Info,
		Values:       values,
		Origins:      raw.Origins,
		ActivePreset: matchPreset(t.Info.Presets, values),
		Exists:       raw.Exists,
		Warnings:     raw.Warnings,
	}
	return state, nil
}

// TestValues runs connectivity testing against explicit values, falling back
// to the currently read values for missing keys.
func (t *Target) TestValues(ctx context.Context, values map[string]string) domain.ConnectivityResult {
	if t.Test == nil {
		return domain.ConnectivityResult{
			TargetID: t.Info.ID,
			Message:  "该配置目标不支持连通性测试",
			TestedAt: time.Now(),
		}
	}
	if values == nil {
		if state, err := t.State(ctx); err == nil {
			values = state.Values
		}
	}
	return t.Test(ctx, values)
}

func matchPreset(presets []domain.ConfigPreset, values map[string]string) string {
	for _, p := range presets {
		if len(p.Values) == 0 {
			continue
		}
		ok := true
		for k, want := range p.Values {
			if strings.TrimSpace(values[k]) != strings.TrimSpace(want) {
				ok = false
				break
			}
		}
		if ok {
			return p.ID
		}
	}
	return ""
}

// MergePreset computes the desired full values from current values, a preset
// selection, and optional explicit overrides. Empty preset ID means custom.
func MergePreset(current map[string]string, presets []domain.ConfigPreset, presetID string, custom map[string]string) (map[string]string, error) {
	desired := make(map[string]string, len(current))
	for k, v := range current {
		desired[k] = v
	}
	if presetID != "" {
		found := false
		for _, p := range presets {
			if p.ID == presetID {
				found = true
				for k, v := range p.Values {
					desired[k] = v
				}
				break
			}
		}
		if !found {
			return nil, fmt.Errorf("未知的配置预设 %q", presetID)
		}
	}
	for k, v := range custom {
		desired[k] = v
	}
	return desired, nil
}

// TestHTTP probes url and treats any HTTP response as reachable.
func TestHTTP(ctx context.Context, client *http.Client, targetID, endpoint string) domain.ConnectivityResult {
	res := domain.ConnectivityResult{
		TargetID: targetID,
		Endpoint: endpoint,
		TestedAt: time.Now(),
	}
	if endpoint == "" {
		res.Message = "没有可测试的地址"
		return res
	}
	if client == nil {
		client = &http.Client{Timeout: 8 * time.Second}
	}
	reqCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, endpoint, nil)
	if err != nil {
		res.Message = "无效地址: " + err.Error()
		return res
	}
	req.Header.Set("User-Agent", "Lambda-Toolchain-Manager")
	start := time.Now()
	resp, err := client.Do(req)
	res.LatencyMS = time.Since(start).Milliseconds()
	if err != nil {
		res.Message = "连接失败: " + err.Error()
		return res
	}
	defer resp.Body.Close()
	res.StatusCode = resp.StatusCode
	res.Reachable = true
	res.Message = fmt.Sprintf("服务可达（HTTP %d）", resp.StatusCode)
	if resp.StatusCode >= 500 {
		res.Message = fmt.Sprintf("服务返回错误（HTTP %d）", resp.StatusCode)
	}
	return res
}

// ValidHTTPURL reports whether s is an absolute http(s) URL.
func ValidHTTPURL(s string) bool {
	s = strings.TrimSpace(s)
	return strings.HasPrefix(s, "https://") || strings.HasPrefix(s, "http://")
}

// validMirrorURL reports whether s is an absolute http(s) URL that is safe to
// write into a configuration file: no spaces or control characters.
func validMirrorURL(s string) bool {
	if !ValidHTTPURL(s) {
		return false
	}
	for _, r := range s {
		if r <= 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}
