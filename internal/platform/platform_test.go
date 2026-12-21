package platform

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/jeanhua/lambda/internal/core"
)

func TestMergePathEntries(t *testing.T) {
	current := []string{"/old/bin", "/usr/bin", "/new/bin", "", "/usr/bin", "/custom/bin"}
	got := mergePathEntries(current, []string{"/old/bin"}, []string{"/new/bin", "/prepended/bin", "/prepended/bin"})
	want := []string{"/new/bin", "/prepended/bin", "/usr/bin", "/new/bin", "/custom/bin"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("mergePathEntries = %v, want %v", got, want)
	}
	if runtime.GOOS == "windows" {
		gotWin := mergePathEntries(
			[]string{`C:\Old\Bin`, `C:\Windows`, `C:\Keep\`},
			[]string{`c:\old\bin\`},
			[]string{`C:\New\Bin`, `c:\new\bin`},
		)
		wantWin := []string{`C:\New\Bin`, `C:\Windows`, `C:\Keep\`}
		if !reflect.DeepEqual(gotWin, wantWin) {
			t.Fatalf("mergePathEntries windows = %v, want %v", gotWin, wantWin)
		}
	}
	if got := mergePathEntries(nil, nil, nil); len(got) != 0 {
		t.Fatalf("empty inputs should give empty result, got %v", got)
	}
}

func TestMergePathEntriesRemovesOnlyManagedCopy(t *testing.T) {
	current := []string{"/a/bin", "/usr/bin", "/a/bin", "/custom/bin"}
	got := mergePathEntries(current, []string{"/a/bin"}, []string{"/b/bin"})
	want := []string{"/b/bin", "/usr/bin", "/a/bin", "/custom/bin"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("mergePathEntries = %v, want %v", got, want)
	}
}

func TestMergePathEntriesPromotesExistingManagedPath(t *testing.T) {
	sep := string(os.PathListSeparator)
	vsBin := filepath.Join("vs", "cmake", "bin")
	customBin := filepath.Join("environment", "cmake", "bin")
	windowsDir := filepath.Join("Windows")
	base := strings.Join([]string{vsBin, customBin, windowsDir}, sep)
	got := effectivePathAfterUpdate(base, EnvUpdate{
		PreviousPath: []string{filepath.Join("environment", "mingw64", "bin")},
		PathPrepend:  []string{customBin},
	})
	want := strings.Join([]string{customBin, vsBin, windowsDir}, sep)
	if got != want {
		t.Fatalf("effectivePathAfterUpdate = %q, want %q", got, want)
	}
}

func TestEffectivePathAfterUpdateKeepsBaseEntries(t *testing.T) {
	sep := string(os.PathListSeparator)
	base := strings.Join([]string{"/machine/bin", "/old/bin", "/user/bin"}, sep)
	got := effectivePathAfterUpdate(base, EnvUpdate{
		PreviousPath: []string{"/old/bin"},
		PathPrepend:  []string{"/new/bin"},
	})
	want := strings.Join([]string{"/new/bin", "/machine/bin", "/old/bin", "/user/bin"}, sep)
	if got != want {
		t.Fatalf("effectivePathAfterUpdate = %q, want %q", got, want)
	}
}

func TestResolvePathsAndEnsureBaseDirs(t *testing.T) {
	root := t.TempDir()
	userHome := filepath.Join(t.TempDir(), "fake-home")
	t.Setenv("LAMBDA_HOME", root)
	t.Setenv("LAMBDA_USER_HOME", userHome)
	p, err := ResolvePaths()
	if err != nil {
		t.Fatalf("ResolvePaths: %v", err)
	}
	if p.Home != userHome {
		t.Fatalf("Home = %q, want %q", p.Home, userHome)
	}
	checks := map[string]string{
		"ConfigDir":     filepath.Join(root, "config"),
		"DataDir":       filepath.Join(root, "data"),
		"CacheDir":      filepath.Join(root, "cache"),
		"ManagedDir":    filepath.Join(root, "data", "toolchains"),
		"DownloadsDir":  filepath.Join(root, "cache", "downloads"),
		"SnapshotsDir":  filepath.Join(root, "data", "snapshots"),
		"QuarantineDir": filepath.Join(root, "data", "quarantine"),
		"TasksDir":      filepath.Join(root, "data", "tasks"),
		"StateFile":     filepath.Join(root, "data", "state.json"),
		"ConfigFile":    filepath.Join(root, "config", "config.json"),
		"EnvFile":       filepath.Join(root, "config", "env.sh"),
	}
	actual := map[string]string{
		"ConfigDir": p.ConfigDir, "DataDir": p.DataDir, "CacheDir": p.CacheDir,
		"ManagedDir": p.ManagedDir, "DownloadsDir": p.DownloadsDir, "SnapshotsDir": p.SnapshotsDir,
		"QuarantineDir": p.QuarantineDir, "TasksDir": p.TasksDir, "StateFile": p.StateFile,
		"ConfigFile": p.ConfigFile, "EnvFile": p.EnvFile,
	}
	for k, want := range checks {
		if actual[k] != want {
			t.Fatalf("%s = %q, want %q", k, actual[k], want)
		}
	}
	if err := EnsureBaseDirs(p); err != nil {
		t.Fatalf("EnsureBaseDirs: %v", err)
	}
	for _, d := range []string{p.ConfigDir, p.DataDir, p.CacheDir, p.ManagedDir, p.DownloadsDir, p.SnapshotsDir, p.QuarantineDir, p.TasksDir} {
		info, err := os.Stat(d)
		if err != nil || !info.IsDir() {
			t.Fatalf("directory not created: %s err=%v", d, err)
		}
	}
}

func TestWriteEnvBackup(t *testing.T) {
	paths := core.Paths{DataDir: filepath.Join(t.TempDir(), "data")}
	backup := envBackup{
		Reason: "test activation",
		Update: EnvUpdate{
			PathPrepend:  []string{"/tool/bin"},
			PreviousPath: []string{"/old/tool/bin"},
			Set:          map[string]string{"TOOL_HOME": "/tool"},
			Unset:        []string{"STALE_TOOL_HOME"},
		},
		Before: map[string]string{"PATH": "/usr/bin"},
		After:  map[string]string{"PATH": "/tool/bin:/usr/bin"},
	}
	path, err := writeEnvBackup(paths, backup)
	if err != nil {
		t.Fatalf("writeEnvBackup: %v", err)
	}
	if filepath.Dir(path) != filepath.Join(paths.DataDir, "env-backups") || !strings.HasSuffix(path, ".json") {
		t.Fatalf("unexpected backup path: %s", path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read backup: %v", err)
	}
	var decoded envBackup
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatalf("backup JSON invalid: %v", err)
	}
	if decoded.Reason != backup.Reason || decoded.Platform != runtime.GOOS || decoded.CreatedAt.IsZero() || decoded.Update.Set["TOOL_HOME"] != "/tool" || len(decoded.Update.Unset) != 1 {
		t.Fatalf("unexpected decoded backup: %+v", decoded)
	}
}
