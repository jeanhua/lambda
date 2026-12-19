package domain

import "time"

// ConfigField describes one editable configuration value for dynamic forms.
type ConfigField struct {
	Key         string `json:"key"`
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
	Type        string `json:"type"` // text, url, bool, select
	Placeholder string `json:"placeholder,omitempty"`
	Sensitive   bool   `json:"sensitive,omitempty"`
	Required    bool   `json:"required,omitempty"`
}

// ConfigPreset is a named set of values for a config target.
type ConfigPreset struct {
	ID          string            `json:"id"`
	Name        string            `json:"name"`
	Description string            `json:"description,omitempty"`
	Values      map[string]string `json:"values"`
	Recommended bool              `json:"recommended,omitempty"`
}

// ConfigTargetInfo describes a configuration file or tool setting.
type ConfigTargetInfo struct {
	ID          string         `json:"id"`
	Provider    string         `json:"provider"`
	Name        string         `json:"name"`
	Description string         `json:"description,omitempty"`
	Path        string         `json:"path,omitempty"`
	Fields      []ConfigField  `json:"fields"`
	Presets     []ConfigPreset `json:"presets,omitempty"`
	Notes       []string       `json:"notes,omitempty"`
}

// ConfigState is the current effective state of a config target.
type ConfigState struct {
	Target       ConfigTargetInfo  `json:"target"`
	Values       map[string]string `json:"values"`
	Origins      map[string]string `json:"origins,omitempty"`
	ActivePreset string            `json:"activePreset,omitempty"`
	Exists       bool              `json:"exists"`
	Warnings     []string          `json:"warnings,omitempty"`
}

// ConfigTestRequest asks to verify connectivity for a target.
type ConfigTestRequest struct {
	TargetID string            `json:"targetId"`
	Values   map[string]string `json:"values,omitempty"`
}

// ConnectivityResult reports a mirror connectivity probe.
type ConnectivityResult struct {
	TargetID   string    `json:"targetId"`
	Endpoint   string    `json:"endpoint,omitempty"`
	Reachable  bool      `json:"reachable"`
	StatusCode int       `json:"statusCode,omitempty"`
	LatencyMS  int64     `json:"latencyMs,omitempty"`
	Message    string    `json:"message,omitempty"`
	TestedAt   time.Time `json:"testedAt"`
}

// ConfigSnapshot is a stored backup of a config target before an edit.
type ConfigSnapshot struct {
	ID        string    `json:"id"`
	TargetID  string    `json:"targetId"`
	Provider  string    `json:"provider"`
	Path      string    `json:"path"`
	Reason    string    `json:"reason,omitempty"`
	CreatedAt time.Time `json:"createdAt"`
	SizeBytes int64     `json:"sizeBytes,omitempty"`
	Missing   bool      `json:"missing,omitempty"` // file did not exist at snapshot time
}

// ConfigExportTarget is one exported target in a migration bundle.
type ConfigExportTarget struct {
	TargetID string            `json:"targetId"`
	Provider string            `json:"provider"`
	Values   map[string]string `json:"values"`
}

// ConfigExport is a portable, human-readable config migration bundle.
type ConfigExport struct {
	SchemaVersion  int                  `json:"schemaVersion"`
	AppVersion     string               `json:"appVersion,omitempty"`
	ExportedAt     time.Time            `json:"exportedAt"`
	IncludeSecrets bool                 `json:"includeSecrets,omitempty"`
	Targets        []ConfigExportTarget `json:"targets"`
}

// ConfigSetRequest applies a preset or explicit custom values.
type ConfigSetRequest struct {
	TargetID string            `json:"targetId"`
	PresetID string            `json:"presetId,omitempty"`
	Values   map[string]string `json:"values,omitempty"`
}

// ConfigImportRequest imports a previously exported bundle. Only target IDs
// that exist locally are applied; unknown targets are reported as warnings.
type ConfigImportRequest struct {
	Bundle ConfigExport `json:"bundle"`
}
