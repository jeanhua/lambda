package gittools

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
	"github.com/jeanhua/lambda/internal/planner"
)

func TestGitWindowsInstallPlanApplyAndCacheReuse(t *testing.T) {
	exec := &fakeExecutor{}
	rt, _ := newTestRuntime(t, exec)
	rt.GOOS = "windows"
	rt.GOARCH = "amd64"

	relTag := "v2.56.1.windows.2"
	filename := "MinGit-2.56.1.2-64-bit.zip"
	archive := makeZipBytes(t, map[string]string{
		"cmd/git.exe":              "fake-git.exe",
		"cmd/git-receive-pack.exe": "fake-receive-pack",
		"mingw64/bin/git.exe":      "fake-core-git",
		"etc/gitconfig":            "[core]\n",
	})
	digest := sha256Hex(archive)
	body := "## Assets\n\n| Asset | SHA-256 |\n| --- | --- |\n| [" + filename + "](https://example.invalid) | " + digest + " |\n"
	var archiveReqs, tagReqs, releaseReqs atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/git-for-windows/git/tags":
			tagReqs.Add(1)
			_, _ = fmt.Fprintf(w, `[{"name":%q}]`, relTag)
		case "/repos/git-for-windows/git/releases/tags/" + relTag:
			releaseReqs.Add(1)
			_, _ = fmt.Fprintf(w, `{"tag_name":%q,"body":%q,"draft":false,"prerelease":false,"published_at":"2026-10-15T12:00:00Z"}`, relTag, body)
		case "/dl/" + relTag + "/" + filename:
			archiveReqs.Add(1)
			_, _ = w.Write(archive)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	rt.HTTP = srv.Client()
	p := NewGit()
	p.APIBaseURL = srv.URL
	p.DownloadBaseURL = srv.URL + "/dl"

	targetDir := filepath.Join(rt.Paths.ManagedDir, "git", "2.56.1.2")
	exePath := filepath.Join(targetDir, "cmd", "git.exe")
	plan, err := p.PlanInstall(context.Background(), rt, domain.InstallRequest{
		Provider: "git",
		Activate: true,
	})
	if err != nil {
		t.Fatalf("PlanInstall: %v", err)
	}
	if plan.Provider != domain.ProviderGit || plan.Operation != "install" || plan.Title != "安装 Git v2.56.1.2" || !plan.ActivateAfter {
		t.Errorf("plan metadata = %+v", plan)
	}
	if plan.Target == nil {
		t.Fatal("plan.Target is nil")
	}
	if !core.SamePath(plan.Target.Path, targetDir) || !core.SamePath(plan.Target.Executable, exePath) {
		t.Errorf("target path/exe = %q / %q", plan.Target.Path, plan.Target.Executable)
	}
	if plan.Target.Version != "2.56.1.2" || !plan.Target.Managed || plan.Target.Active || plan.Target.Source != sourceManaged || plan.Target.Provider != domain.ProviderGit {
		t.Errorf("target flags = %+v", plan.Target)
	}
	if plan.Target.Details["tag"] != relTag {
		t.Errorf("target details = %+v", plan.Target.Details)
	}
	if plan.Target.Activation == nil || len(plan.Target.Activation.PathDirs) != 1 || !core.SamePath(plan.Target.Activation.PathDirs[0], filepath.Join(targetDir, "cmd")) {
		t.Errorf("target activation = %+v", plan.Target.Activation)
	}
	if plan.Target.ID == "" || plan.Target.ID != core.InstallationID(domain.ProviderGit, core.CanonicalPath(targetDir)) {
		t.Errorf("target ID = %q", plan.Target.ID)
	}
	if len(plan.Steps) != 6 || !strings.Contains(plan.Steps[1].Title, "SHA-256") || !strings.Contains(plan.Steps[2].Title, "下载并校验") {
		t.Errorf("plan steps = %+v", plan.Steps)
	}
	if len(plan.Warnings) == 0 || !strings.Contains(strings.Join(plan.Warnings, " "), "MinGit") || !strings.Contains(strings.Join(plan.Warnings, " "), "Git Bash") {
		t.Errorf("plan warnings = %v", plan.Warnings)
	}
	if archiveReqs.Load() != 0 {
		t.Errorf("planning must not download archive, got %d requests", archiveReqs.Load())
	}
	if releaseReqs.Load() != 1 || tagReqs.Load() != 1 {
		t.Errorf("metadata requests = tags:%d releases:%d, want 1/1", tagReqs.Load(), releaseReqs.Load())
	}
	if _, err := os.Stat(targetDir); !os.IsNotExist(err) {
		t.Fatalf("planning must be read-only: %v", err)
	}

	var lastProgress = -1
	res, err := plan.Apply(context.Background(), planner.FuncReporter{
		OnProgress: func(percent int, message string) {
			if percent >= 0 {
				lastProgress = percent
			}
		},
	})
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if lastProgress != 100 {
		t.Errorf("last progress = %d, want 100", lastProgress)
	}
	if res.Outputs["version"] != "2.56.1.2" || !core.SamePath(res.Outputs["path"], targetDir) || !core.SamePath(res.Outputs["executable"], exePath) || res.Outputs["installationId"] != plan.Target.ID {
		t.Errorf("outputs = %+v", res.Outputs)
	}
	if len(res.ChangedPaths) != 1 || !core.SamePath(res.ChangedPaths[0], targetDir) {
		t.Errorf("changed paths = %+v", res.ChangedPaths)
	}
	if data, err := os.ReadFile(exePath); err != nil || string(data) != "fake-git.exe" {
		t.Errorf("installed git.exe = %q, %v", string(data), err)
	}
	if data, err := os.ReadFile(filepath.Join(targetDir, "mingw64", "bin", "git.exe")); err != nil || string(data) != "fake-core-git" {
		t.Errorf("installed mingw64 git.exe = %q, %v", string(data), err)
	}
	if _, err := os.Stat(filepath.Join(targetDir, "etc", "gitconfig")); err != nil {
		t.Errorf("gitconfig missing: %v", err)
	}
	cachePath := filepath.Join(rt.Paths.DownloadsDir, "git", filename)
	if data, err := os.ReadFile(cachePath); err != nil || sha256Hex(data) != digest {
		t.Errorf("archive cache = %d bytes, %v", len(data), err)
	}
	if archiveReqs.Load() != 1 {
		t.Errorf("archive requests after apply = %d, want 1", archiveReqs.Load())
	}
	cleanupStagingDirs(t, filepath.Join(rt.Paths.ManagedDir, "git"))

	if _, err := p.PlanInstall(context.Background(), rt, domain.InstallRequest{Provider: "git"}); err == nil || !strings.Contains(err.Error(), "已安装") {
		t.Errorf("existing version error = %v", err)
	}

	// Reinstall after removing the target directory; the verified cached
	// archive must be reused without another HTTP download.
	if err := os.RemoveAll(targetDir); err != nil {
		t.Fatalf("remove target: %v", err)
	}
	plan2, err := p.PlanInstall(context.Background(), rt, domain.InstallRequest{Provider: "git", Version: "2.56.1.2"})
	if err != nil {
		t.Fatalf("PlanInstall cached: %v", err)
	}
	if _, err := plan2.Apply(context.Background(), planner.NopReporter{}); err != nil {
		t.Fatalf("Apply cached: %v", err)
	}
	if archiveReqs.Load() != 1 {
		t.Errorf("cached archive should be reused, archive requests = %d", archiveReqs.Load())
	}
	if releaseReqs.Load() != 3 || tagReqs.Load() != 3 {
		t.Errorf("metadata requests after reinstall = tags:%d releases:%d, want 3/3", tagReqs.Load(), releaseReqs.Load())
	}
	if data, err := os.ReadFile(exePath); err != nil || string(data) != "fake-git.exe" {
		t.Errorf("reinstalled git.exe = %q, %v", string(data), err)
	}
}

func TestGitWindowsResolveArchiveErrors(t *testing.T) {
	rt, _ := newTestRuntime(t, &fakeExecutor{})
	p := NewGit()
	rel := &gitForWindowsRelease{Tag: "v2.56.1.windows.2", Body: "nothing useful"}

	if _, err := p.resolveArchiveAsset(context.Background(), rt, "windows", "amd64", "2.56.1.2", rel); err == nil || !strings.Contains(err.Error(), "未找到") {
		t.Errorf("missing checksum error = %v", err)
	}
	if _, err := p.resolveArchiveAsset(context.Background(), rt, "windows", "riscv64", "2.56.1.2", rel); err == nil || !strings.Contains(err.Error(), "不支持的处理器架构") {
		t.Errorf("unsupported arch error = %v", err)
	}
	if _, err := p.resolveArchiveAsset(context.Background(), rt, "linux", "amd64", "2.56.1.2", rel); err == nil || !strings.Contains(err.Error(), "不支持") {
		t.Errorf("non-windows git error = %v", err)
	}
	if _, err := p.resolveArchiveAsset(context.Background(), rt, "windows", "amd64", "2.56.1.2", nil); err == nil || !strings.Contains(err.Error(), "发布信息") {
		t.Errorf("missing release error = %v", err)
	}
}

func TestGitHubCLIInstallWindowsAndChecksumMismatch(t *testing.T) {
	rt, _ := newTestRuntime(t, &fakeExecutor{})
	rt.GOOS = "windows"
	rt.GOARCH = "amd64"

	filename := "gh_2.108.0_windows_amd64.zip"
	archive := makeZipBytes(t, map[string]string{
		"gh_2.108.0_windows_amd64/bin/gh.exe":   "fake-gh.exe",
		"gh_2.108.0_windows_amd64/LICENSE":      "license",
		"gh_2.108.0_windows_amd64/share/doc.md": "docs",
	})
	digest := sha256Hex(archive)
	badArchive := makeZipBytes(t, map[string]string{
		"bin/gh.exe": "tampered",
	})
	var archiveReqs, checksumReqs, tagsReqs atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/cli/cli/tags":
			tagsReqs.Add(1)
			_, _ = w.Write([]byte(`[{"name":"v2.108.0"},{"name":"v2.107.1"},{"name":"v2.107.0"},{"name":"v2.109.0-rc.1"}]`))
		case "/dl/v2.108.0/gh_2.108.0_checksums.txt":
			checksumReqs.Add(1)
			_, _ = w.Write([]byte(digest + "  " + filename + "\n" + strings.Repeat("b", 64) + "  gh_2.108.0_linux_amd64.tar.gz\n"))
		case "/dl/v2.108.0/" + filename:
			archiveReqs.Add(1)
			_, _ = w.Write(archive)
		case "/dl/v2.107.0/gh_2.107.0_checksums.txt":
			_, _ = w.Write([]byte(strings.Repeat("c", 64) + "  gh_2.107.0_windows_amd64.zip\n"))
		case "/dl/v2.107.0/gh_2.107.0_windows_amd64.zip":
			archiveReqs.Add(1)
			_, _ = w.Write(badArchive)
		case "/dl/v2.109.0-rc.1/gh_2.109.0-rc.1_checksums.txt":
			_, _ = w.Write([]byte(strings.Repeat("d", 64) + "  gh_2.109.0-rc.1_windows_amd64.zip\n"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	rt.HTTP = srv.Client()
	p := NewGitHubCLI()
	p.APIBaseURL = srv.URL
	p.DownloadBaseURL = srv.URL + "/dl"

	plan, err := p.PlanInstall(context.Background(), rt, domain.InstallRequest{Provider: "gh", Version: "v2.108.0", Activate: true})
	if err != nil {
		t.Fatalf("PlanInstall: %v", err)
	}
	targetDir := filepath.Join(rt.Paths.ManagedDir, "gh", "2.108.0")
	exePath := filepath.Join(targetDir, "bin", "gh.exe")
	if plan.Title != "安装 GitHub CLI v2.108.0" || plan.Provider != domain.ProviderGitHubCLI || !plan.ActivateAfter {
		t.Errorf("plan metadata = %+v", plan)
	}
	if plan.Target == nil || !core.SamePath(plan.Target.Path, targetDir) || !core.SamePath(plan.Target.Executable, exePath) || plan.Target.Version != "2.108.0" || !plan.Target.Managed {
		t.Errorf("target = %+v", plan.Target)
	}
	if len(plan.Steps) != 6 || !strings.Contains(plan.Steps[1].Description, filename) || !strings.Contains(plan.Steps[1].Title, "SHA-256") {
		t.Errorf("steps = %+v", plan.Steps)
	}
	if archiveReqs.Load() != 0 || checksumReqs.Load() != 1 || tagsReqs.Load() != 1 {
		t.Errorf("requests during plan: archive=%d checksum=%d tags=%d", archiveReqs.Load(), checksumReqs.Load(), tagsReqs.Load())
	}
	if _, err := os.Stat(targetDir); !os.IsNotExist(err) {
		t.Fatalf("planning must be read-only: %v", err)
	}
	var lastProgress = -1
	res, err := plan.Apply(context.Background(), planner.FuncReporter{
		OnProgress: func(percent int, message string) {
			if percent >= 0 {
				lastProgress = percent
			}
		},
	})
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if lastProgress != 100 {
		t.Errorf("last progress = %d, want 100", lastProgress)
	}
	if res.Outputs["version"] != "2.108.0" || !core.SamePath(res.Outputs["executable"], exePath) {
		t.Errorf("outputs = %+v", res.Outputs)
	}
	if data, err := os.ReadFile(exePath); err != nil || string(data) != "fake-gh.exe" {
		t.Errorf("installed gh.exe = %q, %v", string(data), err)
	}
	top, err := os.ReadDir(targetDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(top) != 1 || top[0].Name() != "bin" || !top[0].IsDir() {
		t.Errorf("target layout should only contain bin: %v", top)
	}
	binEntries, err := os.ReadDir(filepath.Join(targetDir, "bin"))
	if err != nil || len(binEntries) != 1 || binEntries[0].Name() != "gh.exe" {
		t.Errorf("bin entries = %v, %v", binEntries, err)
	}
	if archiveReqs.Load() != 1 {
		t.Errorf("archive requests = %d, want 1", archiveReqs.Load())
	}
	if data, err := os.ReadFile(filepath.Join(rt.Paths.DownloadsDir, "gh", filename)); err != nil || sha256Hex(data) != digest {
		t.Errorf("archive cache = %d bytes, %v", len(data), err)
	}
	cleanupStagingDirs(t, filepath.Join(rt.Paths.ManagedDir, "gh"))

	// Unknown requested version is rejected during planning.
	if _, err := p.PlanInstall(context.Background(), rt, domain.InstallRequest{Provider: "gh", Version: "9.9.9"}); err == nil || !strings.Contains(err.Error(), "不支持的版本") {
		t.Errorf("unknown version error = %v", err)
	}

	// Checksum verification fails on tampered archive and cleans up staging.
	badPlan, err := p.PlanInstall(context.Background(), rt, domain.InstallRequest{Provider: "gh", Version: "2.107.0"})
	if err != nil {
		t.Fatalf("PlanInstall 2.107.0: %v", err)
	}
	if _, err := badPlan.Apply(context.Background(), planner.NopReporter{}); err == nil || !strings.Contains(err.Error(), "SHA-256") {
		t.Fatalf("expected SHA-256 mismatch, got %v", err)
	}
	if _, err := os.Stat(filepath.Join(rt.Paths.ManagedDir, "gh", "2.107.0")); !os.IsNotExist(err) {
		t.Errorf("target dir must not exist after checksum failure: %v", err)
	}
	if _, err := os.Stat(filepath.Join(rt.Paths.DownloadsDir, "gh", "gh_2.107.0_windows_amd64.zip")); !os.IsNotExist(err) {
		t.Errorf("corrupt archive must not be cached: %v", err)
	}
	cleanupStagingDirs(t, filepath.Join(rt.Paths.ManagedDir, "gh"))

	// Prerelease from tag list is installable and gets a warning.
	prePlan, err := p.PlanInstall(context.Background(), rt, domain.InstallRequest{Provider: "gh", Version: "2.109.0-rc.1"})
	if err != nil {
		t.Fatalf("PlanInstall prerelease: %v", err)
	}
	if !strings.Contains(strings.Join(prePlan.Warnings, " "), "预发布版本") {
		t.Errorf("prerelease warnings = %v", prePlan.Warnings)
	}
}

func TestGitHubCLIMissingChecksumEntry(t *testing.T) {
	rt, _ := newTestRuntime(t, &fakeExecutor{})
	rt.GOOS = "linux"
	rt.GOARCH = "amd64"
	var archiveReqs atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/cli/cli/tags":
			_, _ = w.Write([]byte(`[{"name":"v2.108.0"}]`))
		case "/dl/v2.108.0/gh_2.108.0_checksums.txt":
			_, _ = w.Write([]byte(strings.Repeat("a", 64) + "  gh_2.108.0_linux_arm64.tar.gz\n"))
		default:
			archiveReqs.Add(1)
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	rt.HTTP = srv.Client()
	p := NewGitHubCLI()
	p.APIBaseURL = srv.URL
	p.DownloadBaseURL = srv.URL + "/dl"
	if _, err := p.PlanInstall(context.Background(), rt, domain.InstallRequest{Provider: "gh"}); err == nil || !strings.Contains(err.Error(), "未找到") {
		t.Errorf("missing checksum entry error = %v", err)
	}
	if archiveReqs.Load() != 0 {
		t.Errorf("archive should not be requested when checksum is missing, got %d", archiveReqs.Load())
	}
}

func TestGitHubCLIInstallCustomRoot(t *testing.T) {
	rt, _ := newTestRuntime(t, &fakeExecutor{})
	rt.GOOS = "windows"
	rt.GOARCH = "amd64"
	filename := "gh_2.108.0_windows_amd64.zip"
	archive := makeZipBytes(t, map[string]string{"gh_2.108.0_windows_amd64/bin/gh.exe": "fake-gh.exe"})
	digest := sha256Hex(archive)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/cli/cli/tags":
			_, _ = w.Write([]byte(`[{"name":"v2.108.0"}]`))
		case "/dl/v2.108.0/gh_2.108.0_checksums.txt":
			_, _ = w.Write([]byte(digest + "  " + filename + "\n"))
		case "/dl/v2.108.0/" + filename:
			_, _ = w.Write(archive)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	rt.HTTP = srv.Client()
	p := NewGitHubCLI()
	p.APIBaseURL = srv.URL
	p.DownloadBaseURL = srv.URL + "/dl"
	customRoot := filepath.Join(t.TempDir(), "custom-gh")
	targetDir := filepath.Join(customRoot, "2.108.0")

	plan, err := p.PlanInstall(context.Background(), rt, domain.InstallRequest{Provider: "gh", Version: "v2.108.0", InstallRoot: customRoot})
	if err != nil {
		t.Fatalf("PlanInstall: %v", err)
	}
	if plan.Target == nil || !core.SamePath(plan.Target.Path, targetDir) || plan.Target.Managed {
		t.Fatalf("target = %+v", plan.Target)
	}
	if plan.RegisterScanDir != customRoot {
		t.Errorf("RegisterScanDir = %q, want %q", plan.RegisterScanDir, customRoot)
	}
	if !strings.Contains(strings.Join(plan.Warnings, "\n"), customRoot) {
		t.Errorf("Warnings missing custom root note: %v", plan.Warnings)
	}
	if _, err := os.Stat(customRoot); !os.IsNotExist(err) {
		t.Fatalf("planning must not create custom root: %v", err)
	}
	if _, err := plan.Apply(context.Background(), planner.NopReporter{}); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if data, err := os.ReadFile(filepath.Join(targetDir, "bin", "gh.exe")); err != nil || string(data) != "fake-gh.exe" {
		t.Errorf("installed gh.exe = (%q, %v)", string(data), err)
	}
	if _, err := os.Stat(filepath.Join(rt.Paths.ManagedDir, "gh")); !os.IsNotExist(err) {
		t.Errorf("managed provider root should not be created for custom install: %v", err)
	}
}

func TestGitUnixRejectsCustomInstallRoot(t *testing.T) {
	rt, _ := newTestRuntime(t, &fakeExecutor{})
	rt.GOOS = "linux"
	rt.GOARCH = "amd64"
	customRoot := filepath.Join(t.TempDir(), "custom-git")
	if _, err := NewGit().PlanInstall(context.Background(), rt, domain.InstallRequest{Provider: "git", InstallRoot: customRoot}); err == nil || !strings.Contains(err.Error(), "不支持自定义安装目录") {
		t.Fatalf("expected unsupported custom root error, got %v", err)
	}
}

func TestGitLFSLinuxInstallPlanApply(t *testing.T) {
	rt, _ := newTestRuntime(t, &fakeExecutor{})
	rt.GOOS = "linux"
	rt.GOARCH = "amd64"

	filename := "git-lfs-linux-amd64-v3.8.1.tar.gz"
	archive := makeTarGzBytes(t, map[string]string{
		"git-lfs-3.8.1/git-lfs":    "fake-lfs-binary",
		"git-lfs-3.8.1/install.sh": "#!/bin/sh\necho install\n",
		"git-lfs-3.8.1/README.md":  "readme",
	})
	digest := sha256Hex(archive)
	asc := "-----BEGIN PGP SIGNED MESSAGE-----\nHash: SHA256\n\n" +
		digest + " *" + filename + "\n" +
		strings.Repeat("f", 64) + " *git-lfs-windows-amd64-v3.8.1.zip\n" +
		"-----BEGIN PGP SIGNATURE-----\n\n" + strings.Repeat("g", 64) + "\n-----END PGP SIGNATURE-----\n"
	var archiveReqs, checksumReqs atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/git-lfs/git-lfs/tags":
			_, _ = w.Write([]byte(`[{"name":"v3.8.1"},{"name":"v3.8.0"}]`))
		case "/dl/v3.8.1/sha256sums.asc":
			checksumReqs.Add(1)
			_, _ = w.Write([]byte(asc))
		case "/dl/v3.8.1/" + filename:
			archiveReqs.Add(1)
			_, _ = w.Write(archive)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	rt.HTTP = srv.Client()
	p := NewGitLFS()
	p.APIBaseURL = srv.URL
	p.DownloadBaseURL = srv.URL + "/dl"

	plan, err := p.PlanInstall(context.Background(), rt, domain.InstallRequest{Provider: "git-lfs", Version: "v3.8.1", Activate: true})
	if err != nil {
		t.Fatalf("PlanInstall: %v", err)
	}
	targetDir := filepath.Join(rt.Paths.ManagedDir, "git-lfs", "3.8.1")
	exePath := filepath.Join(targetDir, "bin", "git-lfs")
	if plan.Title != "安装 Git LFS v3.8.1" || plan.Target == nil || !core.SamePath(plan.Target.Path, targetDir) || !core.SamePath(plan.Target.Executable, exePath) {
		t.Errorf("plan = %+v target = %+v", plan, plan.Target)
	}
	if checksumReqs.Load() != 1 || archiveReqs.Load() != 0 {
		t.Errorf("requests during plan: checksum=%d archive=%d", checksumReqs.Load(), archiveReqs.Load())
	}
	if _, err := os.Stat(targetDir); !os.IsNotExist(err) {
		t.Fatalf("planning must be read-only: %v", err)
	}
	res, err := plan.Apply(context.Background(), planner.NopReporter{})
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if res.Outputs["version"] != "3.8.1" || !core.SamePath(res.Outputs["executable"], exePath) || !core.SamePath(res.Outputs["path"], targetDir) {
		t.Errorf("outputs = %+v", res.Outputs)
	}
	if data, err := os.ReadFile(exePath); err != nil || string(data) != "fake-lfs-binary" {
		t.Errorf("installed git-lfs = %q, %v", string(data), err)
	}
	top, err := os.ReadDir(targetDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(top) != 1 || top[0].Name() != "bin" {
		t.Errorf("target layout should only contain bin: %v", top)
	}
	if archiveReqs.Load() != 1 {
		t.Errorf("archive requests = %d, want 1", archiveReqs.Load())
	}
	if data, err := os.ReadFile(filepath.Join(rt.Paths.DownloadsDir, "git-lfs", filename)); err != nil || sha256Hex(data) != digest {
		t.Errorf("archive cache = %d bytes, %v", len(data), err)
	}
	cleanupStagingDirs(t, filepath.Join(rt.Paths.ManagedDir, "git-lfs"))
}

func TestResolveArchiveAssetNaming(t *testing.T) {
	rt, _ := newTestRuntime(t, &fakeExecutor{})
	hash := strings.Repeat("a", 64)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/dl/v2.108.0/gh_2.108.0_checksums.txt":
			_, _ = w.Write([]byte(
				hash + "  gh_2.108.0_windows_amd64.zip\n" +
					hash + "  gh_2.108.0_windows_386.zip\n" +
					hash + "  gh_2.108.0_linux_amd64.tar.gz\n" +
					hash + "  gh_2.108.0_linux_arm64.tar.gz\n" +
					hash + "  gh_2.108.0_macOS_amd64.zip\n" +
					hash + "  gh_2.108.0_macOS_arm64.zip\n"))
		case "/dl/v3.8.1/sha256sums.asc":
			_, _ = w.Write([]byte(
				hash + " *git-lfs-windows-amd64-v3.8.1.zip\n" +
					hash + " *git-lfs-windows-arm64-v3.8.1.zip\n" +
					hash + " *git-lfs-windows-386-v3.8.1.zip\n" +
					hash + " *git-lfs-linux-amd64-v3.8.1.tar.gz\n" +
					hash + " *git-lfs-linux-arm64-v3.8.1.tar.gz\n" +
					hash + " *git-lfs-linux-386-v3.8.1.tar.gz\n" +
					hash + " *git-lfs-darwin-amd64-v3.8.1.zip\n" +
					hash + " *git-lfs-darwin-arm64-v3.8.1.zip\n"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	rt.HTTP = srv.Client()

	gh := NewGitHubCLI()
	gh.DownloadBaseURL = srv.URL + "/dl"
	ghCases := []struct {
		goos, arch, want string
	}{
		{"windows", "amd64", "gh_2.108.0_windows_amd64.zip"},
		{"windows", "386", "gh_2.108.0_windows_386.zip"},
		{"linux", "amd64", "gh_2.108.0_linux_amd64.tar.gz"},
		{"linux", "arm64", "gh_2.108.0_linux_arm64.tar.gz"},
		{"darwin", "amd64", "gh_2.108.0_macOS_amd64.zip"},
		{"darwin", "arm64", "gh_2.108.0_macOS_arm64.zip"},
	}
	for _, tc := range ghCases {
		asset, err := gh.resolveArchiveAsset(context.Background(), rt, tc.goos, tc.arch, "2.108.0", nil)
		if err != nil {
			t.Errorf("gh asset %s/%s: %v", tc.goos, tc.arch, err)
			continue
		}
		if asset.filename != tc.want || !strings.HasSuffix(asset.downloadURL, "/v2.108.0/"+tc.want) || asset.sha256 != hash || asset.checksumKind != "SHA-256" {
			t.Errorf("gh asset %s/%s = %+v, want %s", tc.goos, tc.arch, asset, tc.want)
		}
	}
	for _, tc := range []struct{ goos, arch string }{
		{"windows", "riscv64"},
		{"darwin", "386"},
		{"freebsd", "amd64"},
	} {
		if _, err := gh.resolveArchiveAsset(context.Background(), rt, tc.goos, tc.arch, "2.108.0", nil); err == nil {
			t.Errorf("gh asset %s/%s should fail", tc.goos, tc.arch)
		}
	}

	lfs := NewGitLFS()
	lfs.DownloadBaseURL = srv.URL + "/dl"
	lfsCases := []struct {
		goos, arch, want string
	}{
		{"windows", "amd64", "git-lfs-windows-amd64-v3.8.1.zip"},
		{"windows", "arm64", "git-lfs-windows-arm64-v3.8.1.zip"},
		{"windows", "386", "git-lfs-windows-386-v3.8.1.zip"},
		{"linux", "amd64", "git-lfs-linux-amd64-v3.8.1.tar.gz"},
		{"linux", "arm64", "git-lfs-linux-arm64-v3.8.1.tar.gz"},
		{"linux", "386", "git-lfs-linux-386-v3.8.1.tar.gz"},
		{"darwin", "amd64", "git-lfs-darwin-amd64-v3.8.1.zip"},
		{"darwin", "arm64", "git-lfs-darwin-arm64-v3.8.1.zip"},
	}
	for _, tc := range lfsCases {
		asset, err := lfs.resolveArchiveAsset(context.Background(), rt, tc.goos, tc.arch, "3.8.1", nil)
		if err != nil {
			t.Errorf("lfs asset %s/%s: %v", tc.goos, tc.arch, err)
			continue
		}
		if asset.filename != tc.want || !strings.HasSuffix(asset.downloadURL, "/v3.8.1/"+tc.want) || asset.sha256 != hash {
			t.Errorf("lfs asset %s/%s = %+v, want %s", tc.goos, tc.arch, asset, tc.want)
		}
	}
	for _, tc := range []struct{ goos, arch string }{
		{"darwin", "386"},
		{"freebsd", "amd64"},
		{"linux", "mips"},
	} {
		if _, err := lfs.resolveArchiveAsset(context.Background(), rt, tc.goos, tc.arch, "3.8.1", nil); err == nil {
			t.Errorf("lfs asset %s/%s should fail", tc.goos, tc.arch)
		}
	}
}

func TestNormalizeStagingLayout(t *testing.T) {
	t.Run("git wrapper flattened", func(t *testing.T) {
		staging := t.TempDir()
		writeFile(t, filepath.Join(staging, "MinGit-2.56.1.2-64-bit", "cmd", "git.exe"), "git")
		writeFile(t, filepath.Join(staging, "MinGit-2.56.1.2-64-bit", "etc", "gitconfig"), "cfg")
		if err := normalizeStagingLayout(domain.ProviderGit, "windows", "git", staging); err != nil {
			t.Fatalf("normalize: %v", err)
		}
		if exe := firstExecutableInRoot(domain.ProviderGit, "windows", staging); !core.SamePath(exe, filepath.Join(staging, "cmd", "git.exe")) {
			t.Errorf("flattened executable = %q", exe)
		}
		if _, err := os.Stat(filepath.Join(staging, "MinGit-2.56.1.2-64-bit")); !os.IsNotExist(err) {
			t.Errorf("wrapper directory should be removed: %v", err)
		}
		if _, err := os.Stat(filepath.Join(staging, "etc", "gitconfig")); err != nil {
			t.Errorf("etc/gitconfig lost: %v", err)
		}
	})

	t.Run("git already flat unchanged", func(t *testing.T) {
		staging := t.TempDir()
		writeFile(t, filepath.Join(staging, "cmd", "git.exe"), "git")
		writeFile(t, filepath.Join(staging, "LICENSE.txt"), "license")
		if err := normalizeStagingLayout(domain.ProviderGit, "windows", "git", staging); err != nil {
			t.Fatalf("normalize: %v", err)
		}
		if _, err := os.Stat(filepath.Join(staging, "LICENSE.txt")); err != nil {
			t.Errorf("flat git layout should be preserved: %v", err)
		}
	})

	t.Run("gh wrapper moved to bin", func(t *testing.T) {
		staging := t.TempDir()
		writeFile(t, filepath.Join(staging, "gh_2.108.0_windows_amd64", "bin", "gh.exe"), "gh")
		writeFile(t, filepath.Join(staging, "gh_2.108.0_windows_amd64", "LICENSE"), "license")
		if err := normalizeStagingLayout(domain.ProviderGitHubCLI, "windows", "gh", staging); err != nil {
			t.Fatalf("normalize: %v", err)
		}
		if data, err := os.ReadFile(filepath.Join(staging, "bin", "gh.exe")); err != nil || string(data) != "gh" {
			t.Errorf("normalized gh = %q, %v", string(data), err)
		}
		entries, err := os.ReadDir(staging)
		if err != nil || len(entries) != 1 || entries[0].Name() != "bin" {
			t.Errorf("staging entries = %v, %v", entries, err)
		}
	})

	t.Run("gh already in bin unchanged", func(t *testing.T) {
		staging := t.TempDir()
		writeFile(t, filepath.Join(staging, "bin", "gh"), "gh")
		if err := normalizeStagingLayout(domain.ProviderGitHubCLI, "linux", "gh", staging); err != nil {
			t.Fatalf("normalize: %v", err)
		}
		if data, err := os.ReadFile(filepath.Join(staging, "bin", "gh")); err != nil || string(data) != "gh" {
			t.Errorf("flat gh = %q, %v", string(data), err)
		}
	})

	t.Run("git-lfs root binary moved to bin", func(t *testing.T) {
		staging := t.TempDir()
		writeFile(t, filepath.Join(staging, "git-lfs-windows-amd64-v3.8.1", "git-lfs.exe"), "lfs")
		writeFile(t, filepath.Join(staging, "git-lfs-windows-amd64-v3.8.1", "install.bat"), "install")
		if err := normalizeStagingLayout(domain.ProviderGitLFS, "windows", "git-lfs", staging); err != nil {
			t.Fatalf("normalize: %v", err)
		}
		if data, err := os.ReadFile(filepath.Join(staging, "bin", "git-lfs.exe")); err != nil || string(data) != "lfs" {
			t.Errorf("normalized git-lfs = %q, %v", string(data), err)
		}
		entries, err := os.ReadDir(staging)
		if err != nil || len(entries) != 1 || entries[0].Name() != "bin" {
			t.Errorf("staging entries = %v, %v", entries, err)
		}
	})

	t.Run("missing binary errors", func(t *testing.T) {
		staging := t.TempDir()
		writeFile(t, filepath.Join(staging, "README.md"), "readme")
		if err := normalizeStagingLayout(domain.ProviderGitHubCLI, "linux", "gh", staging); err == nil || !strings.Contains(err.Error(), "未找到") {
			t.Errorf("missing binary error = %v", err)
		}
	})

	t.Run("git missing binary errors during apply", func(t *testing.T) {
		staging := t.TempDir()
		writeFile(t, filepath.Join(staging, "README.md"), "readme")
		if err := normalizeStagingLayout(domain.ProviderGit, "windows", "git", staging); err != nil {
			t.Errorf("normalize git without binary should pass through: %v", err)
		}
		if exe := firstExecutableInRoot(domain.ProviderGit, "windows", staging); exe != "" {
			t.Errorf("unexpected executable %q", exe)
		}
	})
}

func TestGitHubCLIUpgrade(t *testing.T) {
	rt, _ := newTestRuntime(t, &fakeExecutor{})
	rt.GOOS = "windows"
	rt.GOARCH = "amd64"

	oldDir := filepath.Join(rt.Paths.ManagedDir, "gh", "2.108.0")
	oldExe := filepath.Join(oldDir, "bin", "gh.exe")
	writeFile(t, oldExe, "old-gh")

	filename := "gh_2.109.0_windows_amd64.zip"
	archive := makeZipBytes(t, map[string]string{
		"bin/gh.exe": "new-gh",
	})
	digest := sha256Hex(archive)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/cli/cli/tags":
			_, _ = w.Write([]byte(`[{"name":"v2.109.0"},{"name":"v2.108.0"}]`))
		case "/dl/v2.109.0/gh_2.109.0_checksums.txt":
			_, _ = w.Write([]byte(digest + "  " + filename + "\n"))
		case "/dl/v2.109.0/" + filename:
			_, _ = w.Write(archive)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	rt.HTTP = srv.Client()
	p := NewGitHubCLI()
	p.APIBaseURL = srv.URL
	p.DownloadBaseURL = srv.URL + "/dl"

	inst := domain.Installation{
		ID:         core.InstallationID(domain.ProviderGitHubCLI, core.CanonicalPath(oldDir)),
		Provider:   domain.ProviderGitHubCLI,
		Name:       "GitHub CLI",
		Version:    "2.108.0",
		Path:       oldDir,
		Executable: oldExe,
		Source:     sourceManaged,
		Managed:    true,
		Active:     true,
		Selected:   true,
		Activation: activationFor(gitHubCLISpec(), oldDir, oldExe),
	}
	plan, err := p.PlanUpgrade(context.Background(), rt, inst)
	if err != nil {
		t.Fatalf("PlanUpgrade: %v", err)
	}
	newDir := filepath.Join(rt.Paths.ManagedDir, "gh", "2.109.0")
	newExe := filepath.Join(newDir, "bin", "gh.exe")
	if plan.Operation != "upgrade" || plan.Title != "升级 GitHub CLI 到 v2.109.0" || !strings.Contains(plan.Summary, "从 v2.108.0 升级到 v2.109.0") || !plan.ActivateAfter {
		t.Errorf("plan metadata = %+v", plan)
	}
	if plan.Target == nil || plan.Target.Version != "2.109.0" || !core.SamePath(plan.Target.Path, newDir) || !core.SamePath(plan.Target.Executable, newExe) {
		t.Errorf("upgrade target = %+v", plan.Target)
	}
	if !strings.Contains(strings.Join(plan.Warnings, " "), "旧版本 v2.108.0") {
		t.Errorf("upgrade warnings = %v", plan.Warnings)
	}
	foundActivateStep := false
	for _, step := range plan.Steps {
		if step.Kind == "activate" {
			foundActivateStep = true
		}
	}
	if !foundActivateStep {
		t.Errorf("upgrade plan missing activate step: %+v", plan.Steps)
	}
	if res, err := plan.Apply(context.Background(), planner.NopReporter{}); err != nil {
		t.Fatalf("Apply upgrade: %v", err)
	} else if res.Outputs["version"] != "2.109.0" || !core.SamePath(res.Outputs["executable"], newExe) {
		t.Errorf("upgrade outputs = %+v", res.Outputs)
	}
	if data, err := os.ReadFile(oldExe); err != nil || string(data) != "old-gh" {
		t.Errorf("old installation was modified: %q, %v", string(data), err)
	}
	if data, err := os.ReadFile(newExe); err != nil || string(data) != "new-gh" {
		t.Errorf("new installation = %q, %v", string(data), err)
	}

	// Already latest.
	latestInst := inst
	latestInst.Version = "2.109.0"
	latestInst.Path = newDir
	latestInst.Executable = newExe
	if _, err := p.PlanUpgrade(context.Background(), rt, latestInst); err == nil || !strings.Contains(err.Error(), "已是最新版本") {
		t.Errorf("already-latest error = %v", err)
	}

	wrongProvider := inst
	wrongProvider.Provider = domain.ProviderGit
	if _, err := p.PlanUpgrade(context.Background(), rt, wrongProvider); err == nil || !strings.Contains(err.Error(), "无法升级其他提供方") {
		t.Errorf("wrong provider upgrade error = %v", err)
	}
	if _, err := p.PlanUpgrade(context.Background(), nil, inst); err == nil {
		t.Error("expected nil runtime error")
	}
}

func TestPlanUninstallSafety(t *testing.T) {
	rt, base := newTestRuntime(t, &fakeExecutor{})
	rt.GOOS = "windows"
	rt.GOARCH = "amd64"
	p := NewGitHubCLI()

	version := "2.109.0"
	root := filepath.Join(rt.Paths.ManagedDir, "gh")
	targetDir := filepath.Join(root, version)
	targetExe := filepath.Join(targetDir, "bin", "gh.exe")
	writeFile(t, targetExe, "gh")
	inst := domain.Installation{
		ID:         core.InstallationID(domain.ProviderGitHubCLI, core.CanonicalPath(targetDir)),
		Provider:   domain.ProviderGitHubCLI,
		Name:       "GitHub CLI",
		Version:    version,
		Path:       targetDir,
		Executable: targetExe,
		Source:     sourceManaged,
		Managed:    true,
		Activation: activationFor(gitHubCLISpec(), targetDir, targetExe),
	}

	if _, err := p.PlanUninstall(context.Background(), nil, inst); err == nil {
		t.Error("expected nil runtime error")
	}
	wrongProvider := inst
	wrongProvider.Provider = domain.ProviderGit
	if _, err := p.PlanUninstall(context.Background(), rt, wrongProvider); err == nil || !strings.Contains(err.Error(), "无法卸载其他提供方") {
		t.Errorf("wrong provider error = %v", err)
	}
	nonManaged := inst
	nonManaged.Managed = false
	if _, err := p.PlanUninstall(context.Background(), rt, nonManaged); err == nil || !strings.Contains(err.Error(), "托管目录内") {
		t.Errorf("non-managed error = %v", err)
	}
	externalRoot := filepath.Join(base, "external-gh")
	writeFile(t, filepath.Join(externalRoot, "bin", "gh.exe"), "gh")
	external := inst
	external.Managed = false
	external.Path = externalRoot
	manualPlan, err := p.PlanUninstall(context.Background(), rt, external)
	if err != nil {
		t.Fatalf("external PlanUninstall: %v", err)
	}
	if !manualPlan.Manual || len(manualPlan.Commands) != 1 || !strings.Contains(manualPlan.Commands[0], externalRoot) {
		t.Errorf("manual plan = %+v", manualPlan.Plan)
	}
	if _, err := manualPlan.Apply(context.Background(), planner.NopReporter{}); err == nil {
		t.Fatal("manual plan Apply should fail with ErrManualAction")
	} else {
		var me planner.ErrManualAction
		if !errors.As(err, &me) {
			t.Errorf("Apply error = %T %v, want ErrManualAction", err, err)
		}
	}
	if _, err := os.Stat(externalRoot); err != nil {
		t.Errorf("manual plan must not delete external dir: %v", err)
	}
	outside := inst
	outside.Path = filepath.Join(base, "outside")
	if _, err := p.PlanUninstall(context.Background(), rt, outside); err == nil || !strings.Contains(err.Error(), "仅支持卸载由 Lambda 托管") {
		t.Errorf("outside path error = %v", err)
	}
	otherRoot := inst
	otherRoot.Path = filepath.Join(rt.Paths.ManagedDir, "other", "1.0")
	if _, err := p.PlanUninstall(context.Background(), rt, otherRoot); err == nil || !strings.Contains(err.Error(), "拒绝卸载托管目录之外") {
		t.Errorf("other provider root error = %v", err)
	}
	rootItself := inst
	rootItself.Path = root
	if _, err := p.PlanUninstall(context.Background(), rt, rootItself); err == nil || !strings.Contains(err.Error(), "拒绝卸载托管目录之外") {
		t.Errorf("root itself error = %v", err)
	}
	nested := inst
	nested.Path = filepath.Join(targetDir, "bin")
	if _, err := p.PlanUninstall(context.Background(), rt, nested); err == nil || !strings.Contains(err.Error(), "拒绝卸载非版本目录") {
		t.Errorf("nested path error = %v", err)
	}
	empty := inst
	empty.Path = "  "
	if _, err := p.PlanUninstall(context.Background(), rt, empty); err == nil || !strings.Contains(err.Error(), "安装路径为空") {
		t.Errorf("empty path error = %v", err)
	}
	active := inst
	active.Active = true
	if _, err := p.PlanUninstall(context.Background(), rt, active); err == nil || !strings.Contains(err.Error(), "无法卸载当前激活") {
		t.Errorf("active error = %v", err)
	}
	selected := inst
	selected.Selected = true
	if _, err := p.PlanUninstall(context.Background(), rt, selected); err == nil || !strings.Contains(err.Error(), "当前已被 Lambda 激活") {
		t.Errorf("selected flag error = %v", err)
	}
	rt.SetSelected(domain.ProviderGitHubCLI, inst)
	if _, err := p.PlanUninstall(context.Background(), rt, inst); err == nil || !strings.Contains(err.Error(), "当前已被 Lambda 激活") {
		t.Errorf("runtime selected error = %v", err)
	}
	rt.ClearSelected(domain.ProviderGitHubCLI)

	// Missing managed dir config.
	savedManaged := rt.Paths.ManagedDir
	rt.Paths.ManagedDir = ""
	if _, err := p.PlanUninstall(context.Background(), rt, inst); err == nil || !strings.Contains(err.Error(), "未配置 Lambda 托管目录") {
		t.Errorf("missing managed dir error = %v", err)
	}
	rt.Paths.ManagedDir = savedManaged

	plan, err := p.PlanUninstall(context.Background(), rt, inst)
	if err != nil {
		t.Fatalf("PlanUninstall: %v", err)
	}
	if plan.Operation != "uninstall" || plan.Title != "卸载 GitHub CLI v2.109.0" || !plan.Destructive || len(plan.Steps) != 2 {
		t.Errorf("uninstall plan = %+v", plan)
	}
	var lastProgress = -1
	res, err := plan.Apply(context.Background(), planner.FuncReporter{
		OnProgress: func(percent int, message string) {
			if percent >= 0 {
				lastProgress = percent
			}
		},
	})
	if err != nil {
		t.Fatalf("Apply uninstall: %v", err)
	}
	if lastProgress != 100 {
		t.Errorf("uninstall progress = %d, want 100", lastProgress)
	}
	if res.Outputs["version"] != version || !core.SamePath(res.Outputs["path"], targetDir) {
		t.Errorf("uninstall outputs = %+v", res.Outputs)
	}
	if _, err := os.Stat(targetDir); !os.IsNotExist(err) {
		t.Errorf("target should be removed: %v", err)
	}

	// Apply-time re-check: selection changing after planning blocks removal.
	writeFile(t, targetExe, "gh")
	plan2, err := p.PlanUninstall(context.Background(), rt, inst)
	if err != nil {
		t.Fatalf("PlanUninstall 2: %v", err)
	}
	rt.SetSelected(domain.ProviderGitHubCLI, inst)
	if _, err := plan2.Apply(context.Background(), planner.NopReporter{}); err == nil || !strings.Contains(err.Error(), "当前已被 Lambda 激活") {
		t.Errorf("apply-time selected error = %v", err)
	}
	if _, err := os.Stat(targetDir); err != nil {
		t.Errorf("directory must remain when apply is rejected: %v", err)
	}
	rt.ClearSelected(domain.ProviderGitHubCLI)

	// Canceled context blocks planning and applying.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := p.PlanUninstall(ctx, rt, inst); !errors.Is(err, context.Canceled) {
		t.Errorf("canceled PlanUninstall error = %v", err)
	}
}

func TestGitUnixManualPlans(t *testing.T) {
	t.Run("linux apt install", func(t *testing.T) {
		exec := &fakeExecutor{lookPaths: map[string]string{"apt-get": "/usr/bin/apt-get"}}
		rt, _ := newTestRuntime(t, exec)
		rt.GOOS = "linux"
		p := NewGit()
		plan, err := p.PlanInstall(context.Background(), rt, domain.InstallRequest{Provider: "git", Version: "2.43.0", Activate: true})
		if err != nil {
			t.Fatalf("PlanInstall: %v", err)
		}
		if !plan.Manual || !plan.RequiresElevation || plan.Target != nil || plan.ActivateAfter || plan.Provider != domain.ProviderGit || plan.Operation != "install" {
			t.Errorf("manual plan metadata = %+v", plan)
		}
		if plan.Title != "手动安装 Git" || !strings.Contains(plan.Summary, "Linux") || !strings.Contains(plan.Summary, "APT") {
			t.Errorf("manual title/summary = %q / %q", plan.Title, plan.Summary)
		}
		wantCommands := []string{"sudo apt-get update", "sudo apt-get install -y git"}
		if strings.Join(plan.Commands, "|") != strings.Join(wantCommands, "|") {
			t.Errorf("commands = %v, want %v", plan.Commands, wantCommands)
		}
		if len(plan.Steps) != 2 || plan.Steps[0].Kind != "command" || plan.Steps[0].Target != wantCommands[0] {
			t.Errorf("manual steps = %+v", plan.Steps)
		}
		warnings := strings.Join(plan.Warnings, " ")
		for _, want := range []string{"sudo", "重新打开终端", "2.43.0"} {
			if !strings.Contains(warnings, want) {
				t.Errorf("warnings missing %q: %v", want, plan.Warnings)
			}
		}
		_, applyErr := plan.Apply(context.Background(), planner.NopReporter{})
		var manual planner.ErrManualAction
		if !errors.As(applyErr, &manual) {
			t.Fatalf("Apply manual plan error = %v, want ErrManualAction", applyErr)
		}
		if strings.Join(manual.Commands, "|") != strings.Join(wantCommands, "|") {
			t.Errorf("ErrManualAction commands = %v", manual.Commands)
		}
	})

	t.Run("linux dnf latest no version warning", func(t *testing.T) {
		exec := &fakeExecutor{lookPaths: map[string]string{"dnf": "/usr/bin/dnf"}}
		rt, _ := newTestRuntime(t, exec)
		rt.GOOS = "linux"
		plan, err := NewGit().PlanInstall(context.Background(), rt, domain.InstallRequest{Provider: "git", Version: "latest"})
		if err != nil {
			t.Fatalf("PlanInstall: %v", err)
		}
		if strings.Join(plan.Commands, "|") != "sudo dnf install -y git" || !strings.Contains(plan.Summary, "DNF") {
			t.Errorf("dnf plan = %v / %q", plan.Commands, plan.Summary)
		}
		if strings.Contains(strings.Join(plan.Warnings, " "), "无法精确选择版本") {
			t.Errorf("latest should not warn about version mismatch: %v", plan.Warnings)
		}
	})

	t.Run("linux pacman upgrade", func(t *testing.T) {
		exec := &fakeExecutor{lookPaths: map[string]string{"pacman": "/usr/bin/pacman"}}
		rt, _ := newTestRuntime(t, exec)
		rt.GOOS = "linux"
		inst := domain.Installation{Provider: domain.ProviderGit, Version: "2.43.0", Path: "/usr/bin/git", Source: "system"}
		plan, err := NewGit().PlanUpgrade(context.Background(), rt, inst)
		if err != nil {
			t.Fatalf("PlanUpgrade: %v", err)
		}
		if !plan.Manual || plan.Operation != "upgrade" || plan.Title != "手动升级 Git" {
			t.Errorf("upgrade plan metadata = %+v", plan)
		}
		if strings.Join(plan.Commands, "|") != "sudo pacman -Syu" {
			t.Errorf("pacman upgrade commands = %v", plan.Commands)
		}
		if strings.Contains(strings.Join(plan.Warnings, " "), "重新打开终端") {
			t.Errorf("upgrade should not mention reopening terminal: %v", plan.Warnings)
		}
	})

	t.Run("linux unknown package manager", func(t *testing.T) {
		exec := &fakeExecutor{}
		rt, _ := newTestRuntime(t, exec)
		rt.GOOS = "linux"
		plan, err := NewGit().PlanInstall(context.Background(), rt, domain.InstallRequest{Provider: "git"})
		if err != nil {
			t.Fatalf("PlanInstall: %v", err)
		}
		if len(plan.Commands) != 6 || !strings.Contains(strings.Join(plan.Warnings, " "), "未检测到受支持的系统包管理器") {
			t.Errorf("unknown pm plan = %v / %v", plan.Commands, plan.Warnings)
		}
	})

	t.Run("linux invalid version and provider", func(t *testing.T) {
		rt, _ := newTestRuntime(t, &fakeExecutor{})
		rt.GOOS = "linux"
		p := NewGit()
		if _, err := p.PlanInstall(context.Background(), rt, domain.InstallRequest{Provider: "git", Version: "bad version!"}); err == nil || !strings.Contains(err.Error(), "无效的 Git 版本号") {
			t.Errorf("invalid version error = %v", err)
		}
		if _, err := p.PlanInstall(context.Background(), rt, domain.InstallRequest{Provider: "gh"}); err == nil || !strings.Contains(err.Error(), "不支持的提供方") {
			t.Errorf("provider mismatch error = %v", err)
		}
		wrongUpgrade := domain.Installation{Provider: domain.ProviderGitHubCLI}
		if _, err := p.PlanUpgrade(context.Background(), rt, wrongUpgrade); err == nil || !strings.Contains(err.Error(), "无法升级其他提供方") {
			t.Errorf("upgrade provider mismatch error = %v", err)
		}
	})

	t.Run("darwin brew install and upgrade", func(t *testing.T) {
		exec := &fakeExecutor{lookPaths: map[string]string{"brew": "/opt/homebrew/bin/brew"}}
		rt, _ := newTestRuntime(t, exec)
		rt.GOOS = "darwin"
		p := NewGit()
		plan, err := p.PlanInstall(context.Background(), rt, domain.InstallRequest{Provider: "git"})
		if err != nil {
			t.Fatalf("PlanInstall: %v", err)
		}
		if strings.Join(plan.Commands, "|") != "brew install git" || !strings.Contains(plan.Summary, "macOS") || !strings.Contains(plan.Summary, "Homebrew") {
			t.Errorf("darwin brew plan = %v / %q", plan.Commands, plan.Summary)
		}
		upgradePlan, err := p.PlanUpgrade(context.Background(), rt, domain.Installation{Provider: domain.ProviderGit, Version: "2.39.5"})
		if err != nil {
			t.Fatalf("PlanUpgrade: %v", err)
		}
		if strings.Join(upgradePlan.Commands, "|") != "brew update|brew upgrade git" {
			t.Errorf("darwin brew upgrade commands = %v", upgradePlan.Commands)
		}
	})

	t.Run("darwin without brew", func(t *testing.T) {
		exec := &fakeExecutor{}
		rt, _ := newTestRuntime(t, exec)
		rt.GOOS = "darwin"
		plan, err := NewGit().PlanInstall(context.Background(), rt, domain.InstallRequest{Provider: "git"})
		if err != nil {
			t.Fatalf("PlanInstall: %v", err)
		}
		if strings.Join(plan.Commands, "|") != "xcode-select --install|brew install git" {
			t.Errorf("darwin fallback commands = %v", plan.Commands)
		}
		warnings := strings.Join(plan.Warnings, " ")
		if !strings.Contains(warnings, "Homebrew") || !strings.Contains(plan.Summary, "Xcode") {
			t.Errorf("darwin fallback warnings/summary = %v / %q", plan.Warnings, plan.Summary)
		}
	})

	t.Run("package manager command table", func(t *testing.T) {
		installCases := map[string]string{
			"apt":    "sudo apt-get update|sudo apt-get install -y git",
			"dnf":    "sudo dnf install -y git",
			"yum":    "sudo yum install -y git",
			"pacman": "sudo pacman -S --needed git",
			"zypper": "sudo zypper install -y git",
			"apk":    "sudo apk add git",
		}
		upgradeCases := map[string]string{
			"apt":    "sudo apt-get update|sudo apt-get install --only-upgrade -y git",
			"dnf":    "sudo dnf upgrade -y git",
			"yum":    "sudo yum update -y git",
			"pacman": "sudo pacman -Syu",
			"zypper": "sudo zypper update git",
			"apk":    "sudo apk upgrade git",
		}
		for pm, want := range installCases {
			commands, _ := unixManualCommands("linux", pm, "install")
			if strings.Join(commands, "|") != want {
				t.Errorf("install %s commands = %v, want %s", pm, commands, want)
			}
			upgradeCommands, _ := unixManualCommands("linux", pm, "upgrade")
			if strings.Join(upgradeCommands, "|") != upgradeCases[pm] {
				t.Errorf("upgrade %s commands = %v, want %s", pm, upgradeCommands, upgradeCases[pm])
			}
		}
		for _, tc := range []struct {
			command, want string
		}{
			{"apt-get", "apt"}, {"dnf", "dnf"}, {"yum", "yum"}, {"pacman", "pacman"}, {"zypper", "zypper"}, {"apk", "apk"},
		} {
			rt, _ := newTestRuntime(t, &fakeExecutor{lookPaths: map[string]string{tc.command: "/usr/bin/" + tc.command}})
			if got := detectUnixPackageManager(rt, "linux"); got != tc.want {
				t.Errorf("detectUnixPackageManager(%s) = %q, want %q", tc.command, got, tc.want)
			}
		}
		rt, _ := newTestRuntime(t, &fakeExecutor{})
		if got := detectUnixPackageManager(rt, "linux"); got != "" {
			t.Errorf("detectUnixPackageManager empty = %q", got)
		}
	})
}

func TestDiagnosePathMismatch(t *testing.T) {
	rt, _ := newTestRuntime(t, &fakeExecutor{})
	rt.GOOS = "linux"
	rt.GOARCH = "amd64"
	p := NewGitHubCLI()

	managedDir := filepath.Join(rt.Paths.ManagedDir, "gh", "2.108.0")
	selected := domain.Installation{
		ID:         core.InstallationID(domain.ProviderGitHubCLI, core.CanonicalPath(managedDir)),
		Provider:   domain.ProviderGitHubCLI,
		Name:       "GitHub CLI",
		Version:    "2.108.0",
		Path:       managedDir,
		Executable: filepath.Join(managedDir, "bin", "gh"),
		Source:     sourceManaged,
		Managed:    true,
		Activation: activationFor(gitHubCLISpec(), managedDir, filepath.Join(managedDir, "bin", "gh")),
	}
	active := domain.Installation{
		ID:       "gh:active",
		Provider: domain.ProviderGitHubCLI,
		Name:     "GitHub CLI",
		Version:  "2.100.0",
		Path:     "/usr/bin",
		Source:   sourcePath,
		Active:   true,
	}
	rt.SetSelected(domain.ProviderGitHubCLI, selected)
	det := domain.Detection{Provider: domain.ProviderGitHubCLI, Found: true, Installations: []domain.Installation{active, selected}}

	findings, err := p.Diagnose(context.Background(), rt, det)
	if err != nil {
		t.Fatalf("Diagnose: %v", err)
	}
	if len(findings) != 1 {
		t.Fatalf("findings = %+v", findings)
	}
	f := findings[0]
	if f.ID != "gh.path-mismatch" || f.Severity != "info" || f.Provider != domain.ProviderGitHubCLI || f.Title == "" || f.Detail == "" {
		t.Errorf("finding = %+v", f)
	}
	if !strings.Contains(f.Detail, "2.100.0") || !strings.Contains(f.Detail, "2.108.0") {
		t.Errorf("finding detail = %q", f.Detail)
	}
	if f.Fix == nil || f.Fix.Kind != domain.FixKindActivate || f.Fix.Provider != domain.ProviderGitHubCLI || f.Fix.InstallationID != selected.ID || !f.Fix.Automatic {
		t.Errorf("finding fix = %+v", f.Fix)
	}

	// Active installation matches the selected one: no finding.
	sameActive := selected
	sameActive.Active = true
	det.Installations = []domain.Installation{sameActive, selected}
	if findings, err := p.Diagnose(context.Background(), rt, det); err != nil || len(findings) != 0 {
		t.Errorf("matching active findings = %+v, %v", findings, err)
	}

	// PATH overlay already leads with the selected activation directory.
	det.Installations = []domain.Installation{active, selected}
	rt.SetOverrides(map[string]string{
		"PATH": filepath.Join(selected.Path, "bin") + string(os.PathListSeparator) + "/usr/bin",
	})
	if findings, err := p.Diagnose(context.Background(), rt, det); err != nil || len(findings) != 0 {
		t.Errorf("PATH-leading findings = %+v, %v", findings, err)
	}
	// Selected directory present but not first still reports a mismatch.
	rt.SetOverrides(map[string]string{
		"PATH": "/usr/bin" + string(os.PathListSeparator) + filepath.Join(selected.Path, "bin"),
	})
	if findings, err := p.Diagnose(context.Background(), rt, det); err != nil || len(findings) != 1 {
		t.Errorf("PATH-trailing findings = %+v, %v", findings, err)
	}
	rt.SetOverrides(emptyTestEnv())

	// Non-managed selection is ignored.
	unmanaged := selected
	unmanaged.Managed = false
	unmanaged.Path = filepath.Join(rt.Paths.Home, "gh")
	rt.SetSelected(domain.ProviderGitHubCLI, unmanaged)
	if findings, err := p.Diagnose(context.Background(), rt, det); err != nil || len(findings) != 0 {
		t.Errorf("unmanaged selection findings = %+v, %v", findings, err)
	}

	if findings, err := p.Diagnose(context.Background(), rt, domain.Detection{}); err != nil || len(findings) != 0 {
		t.Errorf("empty detection findings = %+v, %v", findings, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := p.Diagnose(ctx, rt, det); !errors.Is(err, context.Canceled) {
		t.Errorf("canceled Diagnose error = %v", err)
	}
}
