package rust

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jeanhua/lambda/internal/domain"
)

func findingsByID(findings []domain.Finding) map[string]domain.Finding {
	out := make(map[string]domain.Finding, len(findings))
	for _, f := range findings {
		out[f.ID] = f
	}
	return out
}

func TestDiagnoseNoFindings(t *testing.T) {
	env := newTestRuntime(t, "linux", "amd64")
	rt := env.rt
	p := &provider{}

	findings, err := p.Diagnose(testContext(t), rt, domain.Detection{})
	if err != nil {
		t.Fatalf("Diagnose error: %v", err)
	}
	if len(findings) != 0 {
		t.Fatalf("findings = %+v, want none", findings)
	}

	// A single existing rustup home is normal and must not produce an info finding.
	triple := "x86_64-unknown-linux-gnu"
	createToolchain(t, systemRustupHome(rt), "stable-"+triple, "linux")
	findings, err = p.Diagnose(testContext(t), rt, domain.Detection{})
	if err != nil {
		t.Fatalf("Diagnose error: %v", err)
	}
	if len(findings) != 0 {
		t.Fatalf("findings with single rustup home = %+v, want none", findings)
	}
}

func TestDiagnoseEnvMissingPaths(t *testing.T) {
	env := newTestRuntime(t, "linux", "amd64")
	rt := env.rt
	missingRustup := filepath.Join(env.root, "no-such-rustup")
	missingCargo := filepath.Join(env.root, "no-such-cargo")
	env.setEnv(map[string]string{"RUSTUP_HOME": missingRustup, "CARGO_HOME": missingCargo})

	findings, err := (&provider{}).Diagnose(testContext(t), rt, domain.Detection{})
	if err != nil {
		t.Fatalf("Diagnose error: %v", err)
	}
	if len(findings) != 2 {
		t.Fatalf("findings = %+v, want 2 warnings", findings)
	}
	byID := findingsByID(findings)
	rustupFinding, ok := byID["rust.env.rustup-home.missing"]
	if !ok {
		t.Fatalf("missing rustup finding; have %+v", findings)
	}
	if rustupFinding.Severity != "warning" || rustupFinding.Provider != providerID {
		t.Errorf("rustup finding severity/provider = %q/%q", rustupFinding.Severity, rustupFinding.Provider)
	}
	if !strings.Contains(rustupFinding.Title, "RUSTUP_HOME") || !strings.Contains(rustupFinding.Detail, missingRustup) {
		t.Errorf("rustup finding title/detail = %q / %q", rustupFinding.Title, rustupFinding.Detail)
	}
	if strings.TrimSpace(rustupFinding.Suggestion) == "" {
		t.Errorf("rustup finding suggestion empty")
	}
	cargoFinding, ok := byID["rust.env.cargo-home.missing"]
	if !ok {
		t.Fatalf("missing cargo finding; have %+v", findings)
	}
	if cargoFinding.Severity != "warning" || cargoFinding.Provider != providerID {
		t.Errorf("cargo finding severity/provider = %q/%q", cargoFinding.Severity, cargoFinding.Provider)
	}
	if !strings.Contains(cargoFinding.Title, "CARGO_HOME") || !strings.Contains(cargoFinding.Detail, missingCargo) {
		t.Errorf("cargo finding title/detail = %q / %q", cargoFinding.Title, cargoFinding.Detail)
	}
	if _, ok := byID["rust.multiple-rustup-homes"]; ok {
		t.Errorf("unexpected multiple-homes finding: %+v", findings)
	}
}

func TestDiagnoseEnvPathIsFile(t *testing.T) {
	env := newTestRuntime(t, "linux", "amd64")
	rt := env.rt
	rustupFile := filepath.Join(env.root, "rustup-file")
	cargoFile := filepath.Join(env.root, "cargo-file")
	writeFile(t, rustupFile, "not a directory", 0o644)
	writeFile(t, cargoFile, "not a directory", 0o644)
	env.setEnv(map[string]string{"RUSTUP_HOME": rustupFile, "CARGO_HOME": cargoFile})

	findings, err := (&provider{}).Diagnose(testContext(t), rt, domain.Detection{})
	if err != nil {
		t.Fatalf("Diagnose error: %v", err)
	}
	if len(findings) != 2 {
		t.Fatalf("findings = %+v, want 2", findings)
	}
	byID := findingsByID(findings)
	for _, tc := range []struct {
		id, envKey, path string
	}{
		{"rust.env.rustup-home.not-directory", "RUSTUP_HOME", rustupFile},
		{"rust.env.cargo-home.not-directory", "CARGO_HOME", cargoFile},
	} {
		f, ok := byID[tc.id]
		if !ok {
			t.Errorf("missing finding %q; have %+v", tc.id, findings)
			continue
		}
		if f.Severity != "warning" {
			t.Errorf("%s severity = %q", tc.id, f.Severity)
		}
		if !strings.Contains(f.Title, tc.envKey) || !strings.Contains(f.Title, "不是目录") {
			t.Errorf("%s title = %q", tc.id, f.Title)
		}
		if !strings.Contains(f.Detail, tc.path) {
			t.Errorf("%s detail = %q, want path", tc.id, f.Detail)
		}
	}
}

func TestDiagnoseExistingEnvPaths(t *testing.T) {
	env := newTestRuntime(t, "linux", "amd64")
	rt := env.rt
	rustupDir := filepath.Join(env.root, "custom-rustup")
	cargoDir := filepath.Join(env.root, "custom-cargo")
	writeFile(t, filepath.Join(rustupDir, "settings.toml"), "default_toolchain = \"stable\"\n", 0o644)
	if err := os.MkdirAll(cargoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	env.setEnv(map[string]string{"RUSTUP_HOME": rustupDir, "CARGO_HOME": cargoDir})

	findings, err := (&provider{}).Diagnose(testContext(t), rt, domain.Detection{})
	if err != nil {
		t.Fatalf("Diagnose error: %v", err)
	}
	if len(findings) != 0 {
		t.Fatalf("findings = %+v, want none for existing env dirs", findings)
	}
}

func TestDiagnoseMultipleRustupHomes(t *testing.T) {
	t.Run("filesystem homes", func(t *testing.T) {
		env := newTestRuntime(t, "linux", "amd64")
		rt := env.rt
		managedRustup := managedRustupHome(rt)
		createToolchain(t, managedRustup, "stable-x86_64-unknown-linux-gnu", "linux")
		customRustup := filepath.Join(env.root, "custom-rustup")
		writeFile(t, filepath.Join(customRustup, "settings.toml"), "default_toolchain = \"stable\"\n", 0o644)
		env.setEnv(map[string]string{"RUSTUP_HOME": customRustup})

		findings, err := (&provider{}).Diagnose(testContext(t), rt, domain.Detection{})
		if err != nil {
			t.Fatalf("Diagnose error: %v", err)
		}
		if len(findings) != 1 {
			t.Fatalf("findings = %+v, want 1 info", findings)
		}
		f := findings[0]
		if f.ID != "rust.multiple-rustup-homes" || f.Severity != "info" || f.Provider != providerID {
			t.Errorf("finding = %+v", f)
		}
		if !strings.Contains(f.Title, "多个 rustup") {
			t.Errorf("title = %q", f.Title)
		}
		if !strings.Contains(f.Detail, managedRustup) || !strings.Contains(f.Detail, customRustup) {
			t.Errorf("detail = %q, want both homes", f.Detail)
		}
		if strings.TrimSpace(f.Suggestion) == "" {
			t.Errorf("suggestion empty")
		}
	})

	t.Run("managed system and user default homes", func(t *testing.T) {
		env := newTestRuntime(t, "linux", "amd64")
		rt := env.rt
		createToolchain(t, managedRustupHome(rt), "stable-x86_64-unknown-linux-gnu", "linux")
		createToolchain(t, systemRustupHome(rt), "beta-x86_64-unknown-linux-gnu", "linux")
		homeDefault := filepath.Join(rt.Paths.Home, ".rustup")
		writeFile(t, filepath.Join(homeDefault, "settings.toml"), "default_toolchain = \"nightly\"\n", 0o644)

		findings, err := (&provider{}).Diagnose(testContext(t), rt, domain.Detection{})
		if err != nil {
			t.Fatalf("Diagnose error: %v", err)
		}
		if len(findings) != 1 || findings[0].ID != "rust.multiple-rustup-homes" {
			t.Fatalf("findings = %+v, want one multiple-homes info", findings)
		}
		detail := findings[0].Detail
		for _, want := range []string{managedRustupHome(rt), systemRustupHome(rt), homeDefault} {
			if !strings.Contains(detail, want) {
				t.Errorf("detail missing %q: %q", want, detail)
			}
		}
	})

	t.Run("same rustup home is deduplicated", func(t *testing.T) {
		env := newTestRuntime(t, "linux", "amd64")
		rt := env.rt
		managedRustup := managedRustupHome(rt)
		createToolchain(t, managedRustup, "stable-x86_64-unknown-linux-gnu", "linux")
		env.setEnv(map[string]string{"RUSTUP_HOME": managedRustup})
		findings, err := (&provider{}).Diagnose(testContext(t), rt, domain.Detection{})
		if err != nil {
			t.Fatalf("Diagnose error: %v", err)
		}
		if len(findings) != 0 {
			t.Fatalf("findings = %+v, want none when system RUSTUP_HOME equals managed", findings)
		}
	})

	t.Run("homes from detection argument", func(t *testing.T) {
		env := newTestRuntime(t, "linux", "amd64")
		rt := env.rt
		homeA := filepath.Join(env.root, "rustup-a")
		homeB := filepath.Join(env.root, "rustup-b")
		detection := domain.Detection{
			Provider: providerID,
			Installations: []domain.Installation{
				{Source: sourceRustup, Details: map[string]string{"rustupHome": homeB}},
				{Source: sourceManaged, Details: map[string]string{"rustupHome": homeA}},
				{Source: sourceManaged, Details: map[string]string{"rustupHome": homeA}},
				{Source: sourcePath, Details: map[string]string{"rustupHome": filepath.Join(env.root, "ignored")}},
			},
		}
		findings, err := (&provider{}).Diagnose(testContext(t), rt, detection)
		if err != nil {
			t.Fatalf("Diagnose error: %v", err)
		}
		if len(findings) != 1 || findings[0].ID != "rust.multiple-rustup-homes" {
			t.Fatalf("findings = %+v, want one multiple-homes info", findings)
		}
		detail := findings[0].Detail
		if !strings.Contains(detail, homeA) || !strings.Contains(detail, homeB) {
			t.Errorf("detail = %q, want both homes", detail)
		}
		if strings.Contains(detail, "ignored") {
			t.Errorf("standalone installation home should be ignored: %q", detail)
		}
	})

	t.Run("homes from activation env", func(t *testing.T) {
		env := newTestRuntime(t, "linux", "amd64")
		rt := env.rt
		homeA := filepath.Join(env.root, "activation-a")
		homeB := filepath.Join(env.root, "activation-b")
		detection := domain.Detection{
			Provider: providerID,
			Installations: []domain.Installation{
				{Source: sourceManaged, Activation: &domain.Activation{Env: map[string]string{"RUSTUP_HOME": homeA}}},
				{Source: sourceRustup, Activation: &domain.Activation{Env: map[string]string{"RUSTUP_HOME": homeB}}},
			},
		}
		findings, err := (&provider{}).Diagnose(testContext(t), rt, detection)
		if err != nil {
			t.Fatalf("Diagnose error: %v", err)
		}
		if len(findings) != 1 || findings[0].ID != "rust.multiple-rustup-homes" {
			t.Fatalf("findings = %+v, want one multiple-homes info", findings)
		}
		if !strings.Contains(findings[0].Detail, homeA) || !strings.Contains(findings[0].Detail, homeB) {
			t.Errorf("detail = %q, want both homes", findings[0].Detail)
		}
	})
}

func TestDiagnoseContextCanceled(t *testing.T) {
	env := newTestRuntime(t, "linux", "amd64")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := (&provider{}).Diagnose(ctx, env.rt, domain.Detection{}); err == nil {
		t.Fatal("Diagnose error = nil for canceled context")
	}
}

func TestRustupHomeLooksPresent(t *testing.T) {
	root := t.TempDir()
	if rustupHomeLooksPresent(filepath.Join(root, "missing")) {
		t.Error("missing dir should not look present")
	}
	empty := filepath.Join(root, "empty")
	if err := os.MkdirAll(empty, 0o755); err != nil {
		t.Fatal(err)
	}
	if rustupHomeLooksPresent(empty) {
		t.Error("empty dir should not look present")
	}
	settings := filepath.Join(root, "settings-only")
	writeFile(t, filepath.Join(settings, "settings.toml"), "version = \"12\"\n", 0o644)
	if !rustupHomeLooksPresent(settings) {
		t.Error("dir with settings.toml should look present")
	}
	toolchains := filepath.Join(root, "toolchains-only")
	if err := os.MkdirAll(filepath.Join(toolchains, "toolchains", "stable"), 0o755); err != nil {
		t.Fatal(err)
	}
	if !rustupHomeLooksPresent(toolchains) {
		t.Error("dir with toolchains/<toolchain> should look present")
	}
	fileInToolchains := filepath.Join(root, "toolchains-file")
	writeFile(t, filepath.Join(fileInToolchains, "toolchains", "not-a-dir"), "x", 0o644)
	if rustupHomeLooksPresent(fileInToolchains) {
		t.Error("toolchains containing only a file should not look present")
	}
}
