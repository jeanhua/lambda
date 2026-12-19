package java

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
)

func stagingDirs(t *testing.T, managedRoot string) []string {
	t.Helper()
	matches, err := filepath.Glob(filepath.Join(managedRoot, ".java-staging-*"))
	if err != nil {
		t.Fatalf("glob staging: %v", err)
	}
	return matches
}

func TestPlanInstallDefaultLTSAndApply(t *testing.T) {
	fake := newFakeExecutor()
	rt, paths, _ := newTestRuntime(t, fake)

	archive := testJDKZip(t, "jdk-25.0.1+8", map[string]string{
		"bin/java.exe": "stub-java-25",
		"release":      "JAVA_VERSION=\"25.0.1\"",
	})
	archiveName := "OpenJDK25U-jdk_x64_windows_hotspot_25.0.1_8.zip"
	sha := sha256Hex(archive)
	size := int64(len(archive))

	srv := newAdoptiumServer(t)
	rt.HTTP = srv.srv.Client()
	srv.addArchive(archiveName, archive)
	srv.setReleaseNames("jdk-26.0.1+2", "jdk-25.0.1+8", "jdk-21.0.5+11")
	srv.setAssetsFn(func(baseURL, major string) (int, []byte) {
		if major != "25" {
			return http.StatusNotFound, []byte(`{"error":"not found"}`)
		}
		rel := testAdoptiumRelease("jdk-25.0.1+8", "25.0.1+8", adoptiumPackage{
			Name:     archiveName,
			Link:     baseURL + "/files/" + archiveName,
			Size:     size,
			Checksum: sha,
		})
		return http.StatusOK, mustJSONValue([]adoptiumRelease{rel})
	})
	p := &Provider{BaseURL: srv.URL()}

	plan, err := p.PlanInstall(context.Background(), rt, domain.InstallRequest{
		Provider: "java",
		Version:  "",
		Activate: true,
	})
	if err != nil {
		t.Fatalf("PlanInstall error: %v", err)
	}
	targetDir := filepath.Join(paths.ManagedDir, "java", "25.0.1+8")
	exePath := javaExecutableFor("windows", targetDir)
	archivePath := filepath.Join(paths.DownloadsDir, "java", archiveName)

	if plan.Provider != "java" || plan.Operation != "install" {
		t.Errorf("Provider=%q Operation=%q", plan.Provider, plan.Operation)
	}
	if !strings.Contains(plan.Title, "安装") || !strings.Contains(plan.Title, "25.0.1+8") {
		t.Errorf("Title = %q", plan.Title)
	}
	if !strings.Contains(plan.Summary, "Temurin JDK 25.0.1+8") || !strings.Contains(plan.Summary, targetDir) {
		t.Errorf("Summary = %q", plan.Summary)
	}
	if len(plan.Steps) < 4 {
		t.Errorf("Steps = %+v, want at least 4", plan.Steps)
	}
	if plan.Warnings == nil || len(plan.Warnings) == 0 {
		t.Errorf("expected activation warning, got %v", plan.Warnings)
	}
	if !plan.CreatedAt.Equal(testNow) {
		t.Errorf("CreatedAt = %v, want %v", plan.CreatedAt, testNow)
	}
	if plan.EstimatedDownloadBytes != size {
		t.Errorf("EstimatedDownloadBytes = %d, want %d", plan.EstimatedDownloadBytes, size)
	}
	if plan.EstimatedDiskBytes <= 0 {
		t.Errorf("EstimatedDiskBytes = %d, want > 0", plan.EstimatedDiskBytes)
	}
	if plan.TargetDescription != targetDir {
		t.Errorf("TargetDescription = %q, want %q", plan.TargetDescription, targetDir)
	}
	if !plan.ActivateAfter {
		t.Errorf("ActivateAfter = false, want true")
	}
	if plan.Target == nil {
		t.Fatal("plan.Target is nil")
	}
	wantID := core.InstallationID("java", core.CanonicalPath(targetDir))
	if plan.Target.ID != wantID {
		t.Errorf("Target.ID = %q, want %q", plan.Target.ID, wantID)
	}
	if plan.Target.Name != "Temurin JDK 25.0.1+8" || plan.Target.Version != "25.0.1+8" {
		t.Errorf("Target Name=%q Version=%q", plan.Target.Name, plan.Target.Version)
	}
	if plan.Target.Path != targetDir || plan.Target.Executable != exePath {
		t.Errorf("Target Path=%q Executable=%q", plan.Target.Path, plan.Target.Executable)
	}
	if plan.Target.Source != "managed" || !plan.Target.Managed || plan.Target.Active {
		t.Errorf("Target Source=%q Managed=%v Active=%v", plan.Target.Source, plan.Target.Managed, plan.Target.Active)
	}
	if plan.Target.Activation == nil || plan.Target.Activation.Env["JAVA_HOME"] != targetDir {
		t.Errorf("Target Activation = %+v", plan.Target.Activation)
	}
	if plan.Target.Activation == nil || len(plan.Target.Activation.PathDirs) != 1 || plan.Target.Activation.PathDirs[0] != filepath.Join(targetDir, "bin") {
		t.Errorf("Target Activation PathDirs = %+v", plan.Target.Activation)
	}
	if plan.Target.Details["downloadUrl"] != srv.URL()+"/files/"+archiveName || plan.Target.Details["sha256"] != sha {
		t.Errorf("Target Details = %+v", plan.Target.Details)
	}

	// Planning must be read-only.
	if _, err := os.Stat(targetDir); !os.IsNotExist(err) {
		t.Errorf("target dir should not exist after planning: err=%v", err)
	}
	if _, err := os.Stat(archivePath); !os.IsNotExist(err) {
		t.Errorf("archive should not exist after planning: err=%v", err)
	}

	// Validate API requests.
	listReqs := srv.requestsWithPathSuffix("/v3/info/release_names")
	if len(listReqs) != 1 {
		t.Fatalf("release_names requests = %d, want 1", len(listReqs))
	}
	q := listReqs[0].Query
	for k, want := range map[string]string{
		"architecture": "x64", "os": "windows", "page_size": "60", "page": "0",
		"image_type": "jdk", "jvm_impl": "hotspot", "heap_size": "normal",
		"project": "jdk", "release_type": "ga", "semver": "true", "sort_order": "DESC", "vendor": "eclipse",
	} {
		if got := q.Get(k); got != want {
			t.Errorf("release_names query %s = %q, want %q", k, got, want)
		}
	}
	assetReq, ok := srv.assetRequest("25")
	if !ok {
		t.Fatalf("expected assets request for major 25, got %+v", srv.requestRecords())
	}
	for k, want := range map[string]string{
		"architecture": "x64", "os": "windows", "page_size": "20", "page": "0",
		"image_type": "jdk", "jvm_impl": "hotspot", "heap_size": "normal",
		"project": "jdk", "sort_order": "DESC", "vendor": "eclipse",
	} {
		if got := assetReq.Query.Get(k); got != want {
			t.Errorf("assets query %s = %q, want %q", k, got, want)
		}
	}

	// Apply the plan.
	rep := &captureReporter{}
	result, err := plan.Apply(context.Background(), rep)
	if err != nil {
		t.Fatalf("Apply error: %v", err)
	}
	if !strings.Contains(result.Message, "已安装") || !strings.Contains(result.Message, "25.0.1+8") {
		t.Errorf("result.Message = %q", result.Message)
	}
	if len(result.ChangedPaths) != 1 || result.ChangedPaths[0] != targetDir {
		t.Errorf("ChangedPaths = %v", result.ChangedPaths)
	}
	if result.Outputs["path"] != targetDir || result.Outputs["version"] != "25.0.1+8" {
		t.Errorf("Outputs = %v", result.Outputs)
	}
	data, err := os.ReadFile(filepath.Join(targetDir, "bin", "java.exe"))
	if err != nil || string(data) != "stub-java-25" {
		t.Errorf("installed java.exe content = %q err=%v", string(data), err)
	}
	if _, err := os.Stat(filepath.Join(targetDir, "release")); err != nil {
		t.Errorf("installed release file missing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(targetDir, "jdk-25.0.1+8")); !os.IsNotExist(err) {
		t.Errorf("top-level archive directory was not stripped: err=%v", err)
	}
	cached, err := os.ReadFile(archivePath)
	if err != nil || string(cached) != string(archive) {
		t.Errorf("cached archive mismatch: len=%d err=%v", len(cached), err)
	}
	if staged := stagingDirs(t, filepath.Join(paths.ManagedDir, "java")); len(staged) != 0 {
		t.Errorf("staging directories left behind: %v", staged)
	}
	if srv.archiveHits(archiveName) != 1 {
		t.Errorf("archive hits = %d, want 1", srv.archiveHits(archiveName))
	}
	progress, messages := rep.snapshot()
	if len(progress) == 0 {
		t.Fatal("expected progress updates")
	}
	if progress[len(progress)-1] != 100 {
		t.Errorf("final progress = %d, want 100", progress[len(progress)-1])
	}
	for i, pct := range progress {
		if pct < -1 || pct > 100 {
			t.Errorf("progress[%d] = %d out of range", i, pct)
		}
	}
	for _, msg := range messages {
		if strings.TrimSpace(msg) == "" {
			t.Errorf("empty progress message")
		}
	}

	// Re-planning after removing the installed directory should reuse the
	// verified archive cache without downloading it again.
	if err := os.RemoveAll(targetDir); err != nil {
		t.Fatalf("remove target: %v", err)
	}
	plan2, err := p.PlanInstall(context.Background(), rt, domain.InstallRequest{Provider: "java", Version: "", Activate: true})
	if err != nil {
		t.Fatalf("second PlanInstall error: %v", err)
	}
	if _, err := plan2.Apply(context.Background(), &captureReporter{}); err != nil {
		t.Fatalf("second Apply error: %v", err)
	}
	if srv.archiveHits(archiveName) != 1 {
		t.Errorf("archive hits after cached apply = %d, want 1", srv.archiveHits(archiveName))
	}
	if _, err := os.Stat(filepath.Join(targetDir, "bin", "java.exe")); err != nil {
		t.Errorf("second install missing java.exe: %v", err)
	}
}

func TestPlanInstallResolution(t *testing.T) {
	type testCase struct {
		name             string
		requestVersion   string
		names            []string
		assetsMajor      string
		releaseName      string
		releaseSemver    string
		binarySemver     string
		wantTarget       string
		wantListRequests int
	}
	cases := []testCase{
		{
			name: "empty defaults to first LTS", requestVersion: "",
			names:       []string{"jdk-26.0.1+2", "jdk-25.0.1+8", "jdk-21.0.5+11"},
			assetsMajor: "25", releaseName: "jdk-25.0.1+8", releaseSemver: "25.0.1+8", binarySemver: "25.0.1+8",
			wantTarget: "25.0.1+8", wantListRequests: 1,
		},
		{
			name: "lts picks first LTS", requestVersion: "lts",
			names:       []string{"jdk-26.0.1+2", "jdk-25.0.1+8", "jdk-21.0.5+11"},
			assetsMajor: "25", releaseName: "jdk-25.0.1+8", releaseSemver: "25.0.1+8", binarySemver: "25.0.1+8",
			wantTarget: "25.0.1+8", wantListRequests: 1,
		},
		{
			name: "lts falls back to first when no LTS", requestVersion: "lts",
			names:       []string{"jdk-26.0.1+2", "jdk-24.0.1+1"},
			assetsMajor: "26", releaseName: "jdk-26.0.1+2", releaseSemver: "26.0.1+2", binarySemver: "26.0.1+2",
			wantTarget: "26.0.1+2", wantListRequests: 1,
		},
		{
			name: "latest picks first", requestVersion: "latest",
			names:       []string{"jdk-26.0.1+2", "jdk-25.0.1+8"},
			assetsMajor: "26", releaseName: "jdk-26.0.1+2", releaseSemver: "26.0.1+2", binarySemver: "26.0.1+2",
			wantTarget: "26.0.1+2", wantListRequests: 1,
		},
		{
			name: "major prefix", requestVersion: "21",
			names:       []string{"jdk-26.0.1+2", "jdk-21.0.5+11", "jdk-21.0.4+7"},
			assetsMajor: "21", releaseName: "jdk-21.0.5+11", releaseSemver: "21.0.5+11", binarySemver: "21.0.5+11",
			wantTarget: "21.0.5+11", wantListRequests: 1,
		},
		{
			name: "major.minor prefix", requestVersion: "21.0",
			names:       []string{"jdk-21.0.4+7", "jdk-21.0.5+11"},
			assetsMajor: "21", releaseName: "jdk-21.0.4+7", releaseSemver: "21.0.4+7", binarySemver: "21.0.4+7",
			wantTarget: "21.0.4+7", wantListRequests: 1,
		},
		{
			name: "jdk-prefixed prefix normalized", requestVersion: "jdk-21",
			names:       []string{"jdk-26.0.1+2", "jdk-21.0.5+11"},
			assetsMajor: "21", releaseName: "jdk-21.0.5+11", releaseSemver: "21.0.5+11", binarySemver: "21.0.5+11",
			wantTarget: "21.0.5+11", wantListRequests: 1,
		},
		{
			name: "exact version skips release list", requestVersion: "jdk-21.0.5+11",
			names:       nil,
			assetsMajor: "21", releaseName: "jdk-21.0.5+11", releaseSemver: "21.0.5+11", binarySemver: "21.0.5+11",
			wantTarget: "21.0.5+11", wantListRequests: 0,
		},
		{
			name: "exact version not in list", requestVersion: "21.0.6+9",
			names:       nil,
			assetsMajor: "21", releaseName: "jdk-21.0.6+9", releaseSemver: "21.0.6+9", binarySemver: "21.0.6+9",
			wantTarget: "21.0.6+9", wantListRequests: 0,
		},
		{
			name: "jdk8 release name match", requestVersion: "8u432-b06",
			names:       nil,
			assetsMajor: "8", releaseName: "jdk8u432-b06", releaseSemver: "8.0.432+6", binarySemver: "8.0.432+6",
			wantTarget: "8u432-b06", wantListRequests: 0,
		},
		{
			name: "prefix absent from list attempts exact", requestVersion: "21.0",
			names:       []string{"jdk-17.0.13+11"},
			assetsMajor: "21", releaseName: "jdk-21.0", releaseSemver: "21.0", binarySemver: "21.0",
			wantTarget: "21.0", wantListRequests: 1,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fake := newFakeExecutor()
			rt, paths, _ := newTestRuntime(t, fake)
			srv := newAdoptiumServer(t)
			rt.HTTP = srv.srv.Client()
			if tc.wantListRequests == 0 {
				srv.setReleaseNamesRaw(http.StatusInternalServerError, `{"error":"release_names must not be called"}`)
			} else {
				srv.setReleaseNames(tc.names...)
			}
			srv.setAssetsFn(func(baseURL, major string) (int, []byte) {
				if major != tc.assetsMajor {
					return http.StatusNotFound, []byte(`{"error":"wrong major"}`)
				}
				rel := adoptiumRelease{
					ReleaseName: tc.releaseName,
					VersionData: adoptiumVersion{Semver: tc.releaseSemver},
					Binaries: []adoptiumBinary{{
						OS:           "windows",
						Architecture: "x64",
						ImageType:    "jdk",
						Package: adoptiumPackage{
							Name:     "jdk-test.zip",
							Link:     "https://example.invalid/jdk-test.zip",
							Size:     4321,
							Checksum: strings.Repeat("a", 64),
						},
						Version: adoptiumVersion{Semver: tc.binarySemver},
					}},
				}
				return http.StatusOK, mustJSONValue([]adoptiumRelease{rel})
			})
			p := &Provider{BaseURL: srv.URL()}
			plan, err := p.PlanInstall(context.Background(), rt, domain.InstallRequest{
				Provider: "java",
				Version:  tc.requestVersion,
			})
			if err != nil {
				t.Fatalf("PlanInstall(%q) error: %v", tc.requestVersion, err)
			}
			if plan.Target == nil || plan.Target.Version != tc.wantTarget {
				t.Fatalf("Target = %+v, want version %q", plan.Target, tc.wantTarget)
			}
			wantDir := filepath.Join(paths.ManagedDir, "java", safeDirName(tc.wantTarget))
			if plan.Target.Path != wantDir {
				t.Errorf("Target.Path = %q, want %q", plan.Target.Path, wantDir)
			}
			if !strings.Contains(plan.Title, tc.wantTarget) {
				t.Errorf("Title = %q, want to contain %q", plan.Title, tc.wantTarget)
			}
			if plan.ActivateAfter {
				t.Errorf("ActivateAfter = true, want false")
			}
			if plan.Warnings == nil || len(plan.Warnings) != 0 {
				t.Errorf("Warnings = %v, want empty", plan.Warnings)
			}
			if plan.EstimatedDownloadBytes != 4321 {
				t.Errorf("EstimatedDownloadBytes = %d, want 4321", plan.EstimatedDownloadBytes)
			}
			listReqs := srv.requestsWithPathSuffix("/v3/info/release_names")
			if len(listReqs) != tc.wantListRequests {
				t.Errorf("release_names requests = %d, want %d", len(listReqs), tc.wantListRequests)
			}
			assetReq, ok := srv.assetRequest(tc.assetsMajor)
			if !ok {
				t.Fatalf("missing assets request for major %s: %+v", tc.assetsMajor, srv.requestRecords())
			}
			if got := assetReq.Query.Get("page_size"); got != "20" {
				t.Errorf("assets page_size = %q, want 20", got)
			}
			if _, err := os.Stat(wantDir); !os.IsNotExist(err) {
				t.Errorf("target dir should not exist after planning: err=%v", err)
			}
		})
	}
}

func TestPlanInstallRejectsExistingTarget(t *testing.T) {
	t.Run("exact version", func(t *testing.T) {
		fake := newFakeExecutor()
		rt, paths, _ := newTestRuntime(t, fake)
		srv := newAdoptiumServer(t)
		rt.HTTP = srv.srv.Client()
		targetDir := filepath.Join(paths.ManagedDir, "java", "21.0.5+11")
		if err := os.MkdirAll(targetDir, 0o755); err != nil {
			t.Fatalf("mkdir target: %v", err)
		}
		p := &Provider{BaseURL: srv.URL()}
		_, err := p.PlanInstall(context.Background(), rt, domain.InstallRequest{Provider: "java", Version: "21.0.5+11"})
		if err == nil {
			t.Fatal("expected error for existing target directory")
		}
		if !strings.Contains(err.Error(), "已安装") {
			t.Errorf("error = %v, want already installed message", err)
		}
		if reqs := srv.requestRecords(); len(reqs) != 0 {
			t.Errorf("unexpected HTTP requests: %+v", reqs)
		}
	})

	t.Run("prefix resolved version", func(t *testing.T) {
		fake := newFakeExecutor()
		rt, paths, _ := newTestRuntime(t, fake)
		srv := newAdoptiumServer(t)
		rt.HTTP = srv.srv.Client()
		srv.setReleaseNames("jdk-21.0.5+11")
		targetDir := filepath.Join(paths.ManagedDir, "java", "21.0.5+11")
		if err := os.MkdirAll(targetDir, 0o755); err != nil {
			t.Fatalf("mkdir target: %v", err)
		}
		p := &Provider{BaseURL: srv.URL()}
		_, err := p.PlanInstall(context.Background(), rt, domain.InstallRequest{Provider: "java", Version: "21"})
		if err == nil || !strings.Contains(err.Error(), "已安装") {
			t.Fatalf("error = %v, want already installed error", err)
		}
		if len(srv.requestsWithPathSuffix("/v3/info/release_names")) != 1 {
			t.Errorf("expected one release_names request")
		}
		if _, ok := srv.assetRequest("21"); ok {
			t.Errorf("assets API should not be queried when target already exists")
		}
	})
}

func TestPlanInstallErrors(t *testing.T) {
	t.Run("invalid inputs make no requests", func(t *testing.T) {
		inputs := []string{"../evil", "21/0", `21\0`, "21..0", "a b", "abc"}
		for _, input := range inputs {
			fake := newFakeExecutor()
			rt, _, _ := newTestRuntime(t, fake)
			srv := newAdoptiumServer(t)
			rt.HTTP = srv.srv.Client()
			p := &Provider{BaseURL: srv.URL()}
			_, err := p.PlanInstall(context.Background(), rt, domain.InstallRequest{Provider: "java", Version: input})
			if err == nil {
				t.Errorf("PlanInstall(%q) = nil error, want error", input)
				continue
			}
			if len(srv.requestRecords()) != 0 {
				t.Errorf("PlanInstall(%q) made %d HTTP requests, want 0", input, len(srv.requestRecords()))
			}
		}
	})

	t.Run("default release list failures", func(t *testing.T) {
		cases := []struct {
			name    string
			version string
			status  int
			body    string
			wantErr string
		}{
			{"lts non-200", "lts", http.StatusBadGateway, `{"error":"upstream"}`, "获取 Adoptium 版本列表失败"},
			{"empty invalid JSON", "", http.StatusOK, `{"release_names": [`, "解析 Adoptium 版本列表失败"},
			{"latest non-200", "latest", http.StatusServiceUnavailable, `{}`, "获取 Adoptium 版本列表失败"},
			{"prefix non-200", "21", http.StatusInternalServerError, `{}`, "获取 Adoptium 版本列表失败"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				fake := newFakeExecutor()
				rt, _, _ := newTestRuntime(t, fake)
				srv := newAdoptiumServer(t)
				rt.HTTP = srv.srv.Client()
				srv.setReleaseNamesRaw(tc.status, tc.body)
				p := &Provider{BaseURL: srv.URL()}
				_, err := p.PlanInstall(context.Background(), rt, domain.InstallRequest{Provider: "java", Version: tc.version})
				if err == nil {
					t.Fatal("expected error")
				}
				if !strings.Contains(err.Error(), tc.wantErr) {
					t.Errorf("error = %v, want %q", err, tc.wantErr)
				}
			})
		}
	})

	t.Run("empty release list", func(t *testing.T) {
		fake := newFakeExecutor()
		rt, _, _ := newTestRuntime(t, fake)
		srv := newAdoptiumServer(t)
		rt.HTTP = srv.srv.Client()
		srv.setReleaseNames()
		p := &Provider{BaseURL: srv.URL()}
		_, err := p.PlanInstall(context.Background(), rt, domain.InstallRequest{Provider: "java", Version: "lts"})
		if err == nil || !strings.Contains(err.Error(), "未返回任何") {
			t.Fatalf("error = %v, want empty release list error", err)
		}
	})

	t.Run("assets API errors", func(t *testing.T) {
		cases := []struct {
			name    string
			status  int
			body    string
			wantErr string
		}{
			{"non-200", http.StatusInternalServerError, `{}`, "获取 Adoptium 构建信息失败"},
			{"invalid JSON", http.StatusOK, `[{"release_name":`, "解析 Adoptium 构建信息失败"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				fake := newFakeExecutor()
				rt, _, _ := newTestRuntime(t, fake)
				srv := newAdoptiumServer(t)
				rt.HTTP = srv.srv.Client()
				srv.setReleaseNames("jdk-21.0.5+11")
				srv.setAssetsRaw(tc.status, tc.body)
				p := &Provider{BaseURL: srv.URL()}
				_, err := p.PlanInstall(context.Background(), rt, domain.InstallRequest{Provider: "java", Version: "21"})
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("error = %v, want %q", err, tc.wantErr)
				}
				if _, ok := srv.assetRequest("21"); !ok {
					t.Errorf("expected assets request for major 21")
				}
			})
		}
	})

	t.Run("no matching binary", func(t *testing.T) {
		fake := newFakeExecutor()
		rt, _, _ := newTestRuntime(t, fake)
		srv := newAdoptiumServer(t)
		rt.HTTP = srv.srv.Client()
		srv.setAssetsFn(func(string, string) (int, []byte) {
			rel := testAdoptiumRelease("jdk-21.0.4+7", "21.0.4+7", adoptiumPackage{
				Name: "old.zip", Link: "https://example.invalid/old.zip", Size: 10, Checksum: strings.Repeat("a", 64),
			})
			return http.StatusOK, mustJSONValue([]adoptiumRelease{rel})
		})
		p := &Provider{BaseURL: srv.URL()}
		_, err := p.PlanInstall(context.Background(), rt, domain.InstallRequest{Provider: "java", Version: "21.0.5+11"})
		if err == nil || err.Error() != "Adoptium 未找到版本 21.0.5+11 的 JDK 构建" {
			t.Fatalf("error = %v, want exact not-found message", err)
		}
	})

	t.Run("missing link and checksum", func(t *testing.T) {
		for _, tc := range []struct {
			name     string
			link     string
			checksum string
			want     string
		}{
			{"missing link", "", strings.Repeat("a", 64), "缺少下载地址"},
			{"missing checksum", "https://example.invalid/jdk.zip", "", "SHA-256"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				fake := newFakeExecutor()
				rt, _, _ := newTestRuntime(t, fake)
				srv := newAdoptiumServer(t)
				rt.HTTP = srv.srv.Client()
				srv.setAssetsFn(func(string, string) (int, []byte) {
					rel := testAdoptiumRelease("jdk-21.0.5+11", "21.0.5+11", adoptiumPackage{
						Name: "jdk.zip", Link: tc.link, Size: 10, Checksum: tc.checksum,
					})
					return http.StatusOK, mustJSONValue([]adoptiumRelease{rel})
				})
				p := &Provider{BaseURL: srv.URL()}
				_, err := p.PlanInstall(context.Background(), rt, domain.InstallRequest{Provider: "java", Version: "21.0.5+11"})
				if err == nil || !strings.Contains(err.Error(), tc.want) {
					t.Fatalf("error = %v, want %q", err, tc.want)
				}
			})
		}
	})

	t.Run("missing managed directory configuration", func(t *testing.T) {
		fake := newFakeExecutor()
		rt, _, _ := newTestRuntime(t, fake)
		rt.Paths.ManagedDir = ""
		p := &Provider{BaseURL: "https://example.invalid"}
		_, err := p.PlanInstall(context.Background(), rt, domain.InstallRequest{Provider: "java", Version: "21.0.5+11"})
		if err == nil || !strings.Contains(err.Error(), "ManagedDir") {
			t.Fatalf("error = %v, want ManagedDir error", err)
		}
	})

	t.Run("cancelled context", func(t *testing.T) {
		fake := newFakeExecutor()
		rt, _, _ := newTestRuntime(t, fake)
		srv := newAdoptiumServer(t)
		rt.HTTP = srv.srv.Client()
		p := &Provider{BaseURL: srv.URL()}
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if _, err := p.PlanInstall(ctx, rt, domain.InstallRequest{Provider: "java", Version: "21.0.5+11"}); err == nil {
			t.Fatal("expected error for cancelled context")
		}
		if len(srv.requestRecords()) != 0 {
			t.Errorf("unexpected requests with cancelled context")
		}
	})
}

func setupInstallFixture(t *testing.T, archive []byte, checksum, pkgName string) (*Provider, *core.Runtime, core.Paths, *adoptiumServer) {
	t.Helper()
	fake := newFakeExecutor()
	rt, paths, _ := newTestRuntime(t, fake)
	srv := newAdoptiumServer(t)
	rt.HTTP = srv.srv.Client()
	if pkgName == "" {
		pkgName = "jdk-21.0.5+11.zip"
	}
	srv.addArchive(pkgName, archive)
	srv.setAssetsFn(func(baseURL, major string) (int, []byte) {
		if major != "21" {
			return http.StatusNotFound, []byte(`{"error":"wrong major"}`)
		}
		rel := testAdoptiumRelease("jdk-21.0.5+11", "21.0.5+11", adoptiumPackage{
			Name:     pkgName,
			Link:     baseURL + "/files/" + pkgName,
			Size:     int64(len(archive)),
			Checksum: checksum,
		})
		return http.StatusOK, mustJSONValue([]adoptiumRelease{rel})
	})
	return &Provider{BaseURL: srv.URL()}, rt, paths, srv
}

func TestPlanInstallCustomRoot(t *testing.T) {
	archive := testJDKZip(t, "jdk-21.0.5+11", map[string]string{
		"bin/java.exe": "stub-java-custom",
		"release":      "JAVA_VERSION=\"21.0.5\"",
	})
	archiveName := "jdk-21.0.5+11.zip"
	p, rt, _, srv := setupInstallFixture(t, archive, sha256Hex(archive), archiveName)
	srv.setReleaseNames("jdk-21.0.5+11")
	customRoot := filepath.Join(t.TempDir(), "custom-java")
	targetDir := filepath.Join(customRoot, "21.0.5+11")

	plan, err := p.PlanInstall(context.Background(), rt, domain.InstallRequest{Provider: "java", Version: "21.0.5+11", InstallRoot: customRoot})
	if err != nil {
		t.Fatalf("PlanInstall error: %v", err)
	}
	if plan.Target == nil || plan.Target.Path != targetDir || plan.Target.Managed {
		t.Fatalf("Target = %+v", plan.Target)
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
	if _, err := plan.Apply(context.Background(), &captureReporter{}); err != nil {
		t.Fatalf("Apply error: %v", err)
	}
	if data, err := os.ReadFile(filepath.Join(targetDir, "bin", "java.exe")); err != nil || string(data) != "stub-java-custom" {
		t.Errorf("installed java.exe = (%q, %v)", string(data), err)
	}
	if _, err := os.Stat(filepath.Join(rt.Paths.ManagedDir, "java")); !os.IsNotExist(err) {
		t.Errorf("managed provider root should not be created for custom install: %v", err)
	}
}

func TestPlanInstallApplyFailures(t *testing.T) {
	validArchive := testJDKZip(t, "jdk-21.0.5+11", map[string]string{
		"bin/java.exe": "stub-java",
		"release":      "JAVA_VERSION=\"21.0.5\"",
	})

	t.Run("checksum mismatch cleans up", func(t *testing.T) {
		p, rt, paths, srv := setupInstallFixture(t, validArchive, strings.Repeat("0", 64), "jdk.zip")
		plan, err := p.PlanInstall(context.Background(), rt, domain.InstallRequest{Provider: "java", Version: "21.0.5+11"})
		if err != nil {
			t.Fatalf("PlanInstall error: %v", err)
		}
		_, err = plan.Apply(context.Background(), &captureReporter{})
		if err == nil || !strings.Contains(err.Error(), "SHA-256") {
			t.Fatalf("Apply error = %v, want SHA-256 failure", err)
		}
		targetDir := filepath.Join(paths.ManagedDir, "java", "21.0.5+11")
		if _, err := os.Stat(targetDir); !os.IsNotExist(err) {
			t.Errorf("target dir should not exist after failed apply: %v", err)
		}
		if staged := stagingDirs(t, filepath.Join(paths.ManagedDir, "java")); len(staged) != 0 {
			t.Errorf("staging directories left behind: %v", staged)
		}
		if _, err := os.Stat(filepath.Join(paths.DownloadsDir, "java", "jdk.zip")); !os.IsNotExist(err) {
			t.Errorf("corrupt archive should not be cached: %v", err)
		}
		if srv.archiveHits("jdk.zip") != 1 {
			t.Errorf("archive hits = %d, want 1", srv.archiveHits("jdk.zip"))
		}
	})

	t.Run("archive missing java executable cleans staging", func(t *testing.T) {
		archive := testJDKZip(t, "jdk-21.0.5+11", map[string]string{"README.txt": "no bin here"})
		p, rt, paths, _ := setupInstallFixture(t, archive, sha256Hex(archive), "jdk-noexe.zip")
		plan, err := p.PlanInstall(context.Background(), rt, domain.InstallRequest{Provider: "java", Version: "21.0.5+11"})
		if err != nil {
			t.Fatalf("PlanInstall error: %v", err)
		}
		_, err = plan.Apply(context.Background(), &captureReporter{})
		if err == nil || !strings.Contains(err.Error(), "缺少可执行文件") {
			t.Fatalf("Apply error = %v, want missing executable error", err)
		}
		targetDir := filepath.Join(paths.ManagedDir, "java", "21.0.5+11")
		if _, err := os.Stat(targetDir); !os.IsNotExist(err) {
			t.Errorf("target dir should not exist: %v", err)
		}
		if staged := stagingDirs(t, filepath.Join(paths.ManagedDir, "java")); len(staged) != 0 {
			t.Errorf("staging directories left behind: %v", staged)
		}
		if _, err := os.Stat(filepath.Join(paths.DownloadsDir, "java", "jdk-noexe.zip")); err != nil {
			t.Errorf("valid archive should remain cached: %v", err)
		}
	})

	t.Run("corrupt archive fails extraction and cleans staging", func(t *testing.T) {
		archive := []byte("this is not a zip archive")
		p, rt, paths, _ := setupInstallFixture(t, archive, sha256Hex(archive), "jdk-bad.zip")
		plan, err := p.PlanInstall(context.Background(), rt, domain.InstallRequest{Provider: "java", Version: "21.0.5+11"})
		if err != nil {
			t.Fatalf("PlanInstall error: %v", err)
		}
		_, err = plan.Apply(context.Background(), &captureReporter{})
		if err == nil || !strings.Contains(err.Error(), "解压 JDK 归档失败") {
			t.Fatalf("Apply error = %v, want extraction error", err)
		}
		targetDir := filepath.Join(paths.ManagedDir, "java", "21.0.5+11")
		if _, err := os.Stat(targetDir); !os.IsNotExist(err) {
			t.Errorf("target dir should not exist: %v", err)
		}
		if staged := stagingDirs(t, filepath.Join(paths.ManagedDir, "java")); len(staged) != 0 {
			t.Errorf("staging directories left behind: %v", staged)
		}
	})

	t.Run("target appears between plan and apply", func(t *testing.T) {
		p, rt, paths, srv := setupInstallFixture(t, validArchive, sha256Hex(validArchive), "jdk.zip")
		plan, err := p.PlanInstall(context.Background(), rt, domain.InstallRequest{Provider: "java", Version: "21.0.5+11"})
		if err != nil {
			t.Fatalf("PlanInstall error: %v", err)
		}
		targetDir := filepath.Join(paths.ManagedDir, "java", "21.0.5+11")
		writeFile(t, filepath.Join(targetDir, "marker.txt"), "keep")
		_, err = plan.Apply(context.Background(), &captureReporter{})
		if err == nil || !strings.Contains(err.Error(), "目标目录已存在") {
			t.Fatalf("Apply error = %v, want existing target error", err)
		}
		marker, readErr := os.ReadFile(filepath.Join(targetDir, "marker.txt"))
		if readErr != nil || string(marker) != "keep" {
			t.Errorf("existing target modified: content=%q err=%v", string(marker), readErr)
		}
		if srv.archiveHits("jdk.zip") != 0 {
			t.Errorf("archive should not be downloaded when target exists")
		}
		if staged := stagingDirs(t, filepath.Join(paths.ManagedDir, "java")); len(staged) != 0 {
			t.Errorf("staging directories left behind: %v", staged)
		}
	})

	t.Run("cancelled context does nothing", func(t *testing.T) {
		p, rt, paths, srv := setupInstallFixture(t, validArchive, sha256Hex(validArchive), "jdk.zip")
		plan, err := p.PlanInstall(context.Background(), rt, domain.InstallRequest{Provider: "java", Version: "21.0.5+11"})
		if err != nil {
			t.Fatalf("PlanInstall error: %v", err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		_, err = plan.Apply(ctx, &captureReporter{})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Apply error = %v, want context.Canceled", err)
		}
		targetDir := filepath.Join(paths.ManagedDir, "java", "21.0.5+11")
		if _, err := os.Stat(targetDir); !os.IsNotExist(err) {
			t.Errorf("target dir should not exist: %v", err)
		}
		if srv.archiveHits("jdk.zip") != 0 {
			t.Errorf("archive should not be downloaded for cancelled apply")
		}
	})
}

func TestPlanInstallDownloadWithoutPackageName(t *testing.T) {
	archive := testJDKZip(t, "jdk-21.0.5+11", map[string]string{"bin/java.exe": "stub-java"})
	fake := newFakeExecutor()
	rt, paths, _ := newTestRuntime(t, fake)
	srv := newAdoptiumServer(t)
	rt.HTTP = srv.srv.Client()
	const urlName = "OpenJDK21U-jdk_x64_windows_hotspot_21.0.5_11.zip"
	srv.addArchive(urlName, archive)
	srv.setAssetsFn(func(baseURL, major string) (int, []byte) {
		rel := testAdoptiumRelease("jdk-21.0.5+11", "21.0.5+11", adoptiumPackage{
			Name: "", Link: baseURL + "/files/" + urlName, Size: int64(len(archive)), Checksum: sha256Hex(archive),
		})
		return http.StatusOK, mustJSONValue([]adoptiumRelease{rel})
	})
	p := &Provider{BaseURL: srv.URL()}
	plan, err := p.PlanInstall(context.Background(), rt, domain.InstallRequest{Provider: "java", Version: "21.0.5+11"})
	if err != nil {
		t.Fatalf("PlanInstall error: %v", err)
	}
	if _, err := plan.Apply(context.Background(), &captureReporter{}); err != nil {
		t.Fatalf("Apply error: %v", err)
	}
	if _, err := os.Stat(filepath.Join(paths.DownloadsDir, "java", urlName)); err != nil {
		t.Errorf("archive not cached under URL basename: %v", err)
	}
}

func TestPlanUpgrade(t *testing.T) {
	upgradeFixture := func(t *testing.T, names ...string) (*Provider, *core.Runtime, *adoptiumServer, core.Paths) {
		t.Helper()
		fake := newFakeExecutor()
		rt, paths, _ := newTestRuntime(t, fake)
		srv := newAdoptiumServer(t)
		rt.HTTP = srv.srv.Client()
		srv.setReleaseNames(names...)
		srv.setAssetsFn(func(baseURL, major string) (int, []byte) {
			if major != "25" {
				return http.StatusNotFound, []byte(`{"error":"not found"}`)
			}
			rel := testAdoptiumRelease("jdk-25.0.1+8", "25.0.1+8", adoptiumPackage{
				Name: "jdk25.zip", Link: baseURL + "/files/jdk25.zip", Size: 1000, Checksum: strings.Repeat("a", 64),
			})
			return http.StatusOK, mustJSONValue([]adoptiumRelease{rel})
		})
		return &Provider{BaseURL: srv.URL()}, rt, srv, paths
	}

	t.Run("active older installation activates new target", func(t *testing.T) {
		p, rt, srv, paths := upgradeFixture(t, "jdk-26.0.1+2", "jdk-25.0.1+8", "jdk-21.0.5+11")
		oldDir := filepath.Join(paths.ManagedDir, "java", "17.0.13+11")
		inst := domain.Installation{Provider: "java", Name: "Temurin JDK 17.0.13+11", Version: "17.0.13+11", Path: oldDir, Managed: true, Active: true}
		plan, err := p.PlanUpgrade(context.Background(), rt, inst)
		if err != nil {
			t.Fatalf("PlanUpgrade error: %v", err)
		}
		if plan.Operation != "upgrade" {
			t.Errorf("Operation = %q, want upgrade", plan.Operation)
		}
		if !plan.ActivateAfter {
			t.Errorf("ActivateAfter = false, want true")
		}
		if plan.Target == nil || plan.Target.Version != "25.0.1+8" || plan.Target.Name != "Temurin JDK 25.0.1+8" {
			t.Fatalf("Target = %+v", plan.Target)
		}
		if plan.Target.Path != filepath.Join(paths.ManagedDir, "java", "25.0.1+8") {
			t.Errorf("Target.Path = %q", plan.Target.Path)
		}
		if !strings.Contains(plan.Title, "升级") || !strings.Contains(plan.Title, "25.0.1+8") {
			t.Errorf("Title = %q", plan.Title)
		}
		if !strings.Contains(plan.Summary, "17.0.13+11") || !strings.Contains(plan.Summary, "25.0.1+8") {
			t.Errorf("Summary = %q", plan.Summary)
		}
		if len(plan.Steps) < 5 || plan.Steps[0].Title != "确认升级目标" {
			t.Errorf("Steps = %+v", plan.Steps)
		}
		hasWarning := false
		for _, w := range plan.Warnings {
			if strings.Contains(w, "旧版本") || strings.Contains(w, "不会被自动删除") {
				hasWarning = true
			}
		}
		if !hasWarning {
			t.Errorf("Warnings = %v, want old-version warning", plan.Warnings)
		}
		if !plan.CreatedAt.Equal(testNow) {
			t.Errorf("CreatedAt = %v, want %v", plan.CreatedAt, testNow)
		}
		if len(srv.requestsWithPathSuffix("/v3/info/release_names")) != 1 {
			t.Errorf("release_names requests = %d, want 1", len(srv.requestsWithPathSuffix("/v3/info/release_names")))
		}
		if _, ok := srv.assetRequest("25"); !ok {
			t.Errorf("expected assets request for major 25")
		}
	})

	t.Run("selected installation activates new target", func(t *testing.T) {
		p, rt, _, paths := upgradeFixture(t, "jdk-26.0.1+2", "jdk-25.0.1+8")
		inst := domain.Installation{Provider: "java", Version: "21.0.5", Path: filepath.Join(paths.ManagedDir, "java", "21.0.5+11"), Managed: true, Selected: true}
		plan, err := p.PlanUpgrade(context.Background(), rt, inst)
		if err != nil {
			t.Fatalf("PlanUpgrade error: %v", err)
		}
		if !plan.ActivateAfter {
			t.Errorf("ActivateAfter = false, want true for selected installation")
		}
	})

	t.Run("inactive installation does not activate", func(t *testing.T) {
		p, rt, _, paths := upgradeFixture(t, "jdk-26.0.1+2", "jdk-25.0.1+8")
		inst := domain.Installation{Provider: "java", Version: "21.0.4+7", Path: filepath.Join(paths.ManagedDir, "java", "21.0.4+7"), Managed: true}
		plan, err := p.PlanUpgrade(context.Background(), rt, inst)
		if err != nil {
			t.Fatalf("PlanUpgrade error: %v", err)
		}
		if plan.ActivateAfter {
			t.Errorf("ActivateAfter = true, want false")
		}
		for _, w := range plan.Warnings {
			if strings.Contains(w, "激活") {
				t.Errorf("unexpected activation warning: %q", w)
			}
		}
	})

	t.Run("already latest LTS", func(t *testing.T) {
		for _, version := range []string{"25.0.1+8", "25.0.1", "jdk-25.0.1+8"} {
			p, rt, srv, paths := upgradeFixture(t, "jdk-26.0.1+2", "jdk-25.0.1+8")
			inst := domain.Installation{Provider: "java", Version: version, Path: filepath.Join(paths.ManagedDir, "java", "25.0.1+8"), Managed: true}
			_, err := p.PlanUpgrade(context.Background(), rt, inst)
			if err == nil || !strings.Contains(err.Error(), "已是最新") {
				t.Errorf("PlanUpgrade(%q) error = %v, want already latest LTS", version, err)
			}
			if _, ok := srv.assetRequest("25"); ok {
				t.Errorf("PlanUpgrade(%q) should not query assets when already latest", version)
			}
		}
	})

	t.Run("no LTS available", func(t *testing.T) {
		p, rt, srv, _ := upgradeFixture(t, "jdk-26.0.1+2")
		_, err := p.PlanUpgrade(context.Background(), rt, domain.Installation{Version: "21.0.5"})
		if err == nil || !strings.Contains(err.Error(), "LTS") {
			t.Fatalf("error = %v, want no LTS error", err)
		}
		if _, ok := srv.assetRequest("25"); ok {
			t.Errorf("should not query assets when no LTS exists")
		}
	})

	t.Run("empty release list", func(t *testing.T) {
		p, rt, _, _ := upgradeFixture(t)
		_, err := p.PlanUpgrade(context.Background(), rt, domain.Installation{Version: "21.0.5"})
		if err == nil || !strings.Contains(err.Error(), "未返回任何") {
			t.Fatalf("error = %v, want empty list error", err)
		}
	})

	t.Run("release list failure", func(t *testing.T) {
		fake := newFakeExecutor()
		rt, _, _ := newTestRuntime(t, fake)
		srv := newAdoptiumServer(t)
		rt.HTTP = srv.srv.Client()
		srv.setReleaseNamesRaw(http.StatusInternalServerError, `{}`)
		p := &Provider{BaseURL: srv.URL()}
		_, err := p.PlanUpgrade(context.Background(), rt, domain.Installation{Version: "21.0.5"})
		if err == nil || !strings.Contains(err.Error(), "获取 Adoptium 版本列表失败") {
			t.Fatalf("error = %v, want release list error", err)
		}
	})

	t.Run("latest already installed directory refused", func(t *testing.T) {
		p, rt, srv, paths := upgradeFixture(t, "jdk-25.0.1+8")
		targetDir := filepath.Join(paths.ManagedDir, "java", "25.0.1+8")
		if err := os.MkdirAll(targetDir, 0o755); err != nil {
			t.Fatalf("mkdir target: %v", err)
		}
		inst := domain.Installation{Version: "21.0.5", Managed: true}
		_, err := p.PlanUpgrade(context.Background(), rt, inst)
		if err == nil || !strings.Contains(err.Error(), "已安装") {
			t.Fatalf("error = %v, want existing target error", err)
		}
		if _, ok := srv.assetRequest("25"); ok {
			t.Errorf("assets should not be queried when target dir exists")
		}
	})
}

func TestPlanUninstall(t *testing.T) {
	t.Run("managed installation is removed after verification", func(t *testing.T) {
		fake := newFakeExecutor()
		rt, paths, _ := newTestRuntime(t, fake)
		managedRoot := filepath.Join(paths.ManagedDir, "java")
		target, _ := makeJDKHome(t, filepath.Join(managedRoot, "21.0.5+11"), "windows")
		writeFile(t, filepath.Join(target, "release"), "JAVA_VERSION=\"21.0.5\"")
		sibling, _ := makeJDKHome(t, filepath.Join(managedRoot, "17.0.13+11"), "windows")

		inst := domain.Installation{
			Provider: "java",
			Name:     "Temurin JDK 21.0.5+11",
			Version:  "21.0.5+11",
			Path:     target,
			Managed:  true,
		}
		plan, err := (&Provider{}).PlanUninstall(context.Background(), rt, inst)
		if err != nil {
			t.Fatalf("PlanUninstall error: %v", err)
		}
		if plan.Provider != "java" || plan.Operation != "uninstall" {
			t.Errorf("Provider=%q Operation=%q", plan.Provider, plan.Operation)
		}
		if !plan.Destructive {
			t.Errorf("Destructive = false, want true")
		}
		if !strings.Contains(plan.Title, "卸载") || !strings.Contains(plan.Title, "Temurin JDK 21.0.5+11") {
			t.Errorf("Title = %q", plan.Title)
		}
		if len(plan.Steps) < 2 {
			t.Errorf("Steps = %+v, want at least 2", plan.Steps)
		}
		if plan.Target != nil || plan.ActivateAfter {
			t.Errorf("uninstall plan must not have a target or activation")
		}
		if plan.Warnings == nil || len(plan.Warnings) != 0 {
			t.Errorf("Warnings = %v, want empty non-nil", plan.Warnings)
		}
		if plan.TargetDescription != target {
			t.Errorf("TargetDescription = %q, want %q", plan.TargetDescription, target)
		}
		if _, err := os.Stat(target); err != nil {
			t.Errorf("planning should be read-only; target missing: %v", err)
		}

		rep := &captureReporter{}
		result, err := plan.Apply(context.Background(), rep)
		if err != nil {
			t.Fatalf("Apply error: %v", err)
		}
		if !strings.Contains(result.Message, "已卸载") {
			t.Errorf("result.Message = %q", result.Message)
		}
		if len(result.ChangedPaths) != 1 || result.ChangedPaths[0] != target {
			t.Errorf("ChangedPaths = %v", result.ChangedPaths)
		}
		if _, err := os.Lstat(target); !os.IsNotExist(err) {
			t.Errorf("target still exists after uninstall: err=%v", err)
		}
		if _, err := os.Stat(filepath.Join(sibling, "bin", "java.exe")); err != nil {
			t.Errorf("sibling installation was removed: %v", err)
		}
		progress, _ := rep.snapshot()
		if len(progress) == 0 || progress[len(progress)-1] != 100 {
			t.Errorf("progress = %v, want final 100", progress)
		}
	})

	t.Run("refuses invalid paths and guides manual uninstall", func(t *testing.T) {
		fake := newFakeExecutor()
		rt, paths, root := newTestRuntime(t, fake)
		managedRoot := filepath.Join(paths.ManagedDir, "java")
		inside, _ := makeJDKHome(t, filepath.Join(managedRoot, "21.0.5+11"), "windows")
		outside, _ := makeJDKHome(t, filepath.Join(root, "outside-jdk"), "windows")
		otherProvider, _ := makeJDKHome(t, filepath.Join(paths.ManagedDir, "go", "1.24"), "windows")
		nested := filepath.Join(inside, "bin")

		cases := []struct {
			name string
			inst domain.Installation
			want string
		}{
			{"non-managed inside root", domain.Installation{Path: inside, Managed: false}, "托管目录内"},
			{"managed outside root", domain.Installation{Path: outside, Managed: true}, "受管目录之外"},
			{"provider root itself", domain.Installation{Path: managedRoot, Managed: true}, "受管目录之外"},
			{"other provider root", domain.Installation{Path: otherProvider, Managed: true}, "受管目录之外"},
			{"nested path", domain.Installation{Path: nested, Managed: true}, "受管目录之外"},
			{"traversal path", domain.Installation{Path: filepath.Join(managedRoot, "..", "..", "outside-jdk"), Managed: true}, "受管目录之外"},
			{"empty path", domain.Installation{Path: "", Managed: true}, "路径为空"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				_, err := (&Provider{}).PlanUninstall(context.Background(), rt, tc.inst)
				if err == nil {
					t.Fatal("expected error")
				}
				if !strings.Contains(err.Error(), tc.want) {
					t.Errorf("error = %v, want substring %q", err, tc.want)
				}
				if _, statErr := os.Stat(inside); statErr != nil {
					t.Errorf("inside installation was modified: %v", statErr)
				}
				if _, statErr := os.Stat(outside); statErr != nil {
					t.Errorf("outside directory was modified: %v", statErr)
				}
				if _, statErr := os.Stat(otherProvider); statErr != nil {
					t.Errorf("other provider directory was modified: %v", statErr)
				}
			})
		}

		manualInst := domain.Installation{Provider: "java", Name: "Temurin JDK 21.0.5+11", Version: "21.0.5+11", Path: outside, Managed: false, Active: true}
		plan, err := (&Provider{}).PlanUninstall(context.Background(), rt, manualInst)
		if err != nil {
			t.Fatalf("outside non-managed PlanUninstall: %v", err)
		}
		if !plan.Manual || !plan.Destructive || len(plan.Commands) == 0 || !strings.Contains(plan.Commands[0], outside) {
			t.Errorf("manual plan = %+v", plan.Plan)
		}
		if !strings.Contains(strings.Join(plan.Warnings, "\n"), "激活") {
			t.Errorf("Warnings missing active note: %v", plan.Warnings)
		}
		if _, err := plan.Apply(context.Background(), nil); err == nil {
			t.Fatal("manual plan Apply should fail with ErrManualAction")
		}
		if _, err := os.Stat(outside); err != nil {
			t.Errorf("manual plan must not delete outside directory: %v", err)
		}
	})

	t.Run("refuses active installation", func(t *testing.T) {
		fake := newFakeExecutor()
		rt, paths, _ := newTestRuntime(t, fake)
		target, _ := makeJDKHome(t, filepath.Join(paths.ManagedDir, "java", "21.0.5+11"), "windows")
		inst := domain.Installation{Provider: "java", Name: "Temurin JDK 21.0.5+11", Version: "21.0.5+11", Path: target, Managed: true, Active: true}
		_, err := (&Provider{}).PlanUninstall(context.Background(), rt, inst)
		if err == nil {
			t.Fatal("expected error for active installation")
		}
		if !strings.Contains(err.Error(), "正在使用") || !strings.Contains(err.Error(), "切换") {
			t.Errorf("error = %v, want active refusal with suggestion", err)
		}
		if _, statErr := os.Stat(target); statErr != nil {
			t.Errorf("active installation was modified: %v", statErr)
		}
	})

	t.Run("selected installation warning and fallback name", func(t *testing.T) {
		fake := newFakeExecutor()
		rt, paths, _ := newTestRuntime(t, fake)
		target, _ := makeJDKHome(t, filepath.Join(paths.ManagedDir, "java", "17.0.13+11"), "windows")
		inst := domain.Installation{Provider: "java", Version: "17.0.13+11", Path: target, Managed: true, Selected: true}
		plan, err := (&Provider{}).PlanUninstall(context.Background(), rt, inst)
		if err != nil {
			t.Fatalf("PlanUninstall error: %v", err)
		}
		if !strings.Contains(plan.Title, "Temurin JDK 17.0.13+11") {
			t.Errorf("Title = %q, want version-derived name", plan.Title)
		}
		if len(plan.Warnings) != 1 || !strings.Contains(plan.Warnings[0], "选中") {
			t.Errorf("Warnings = %v, want selected warning", plan.Warnings)
		}
	})

	t.Run("cancelled context", func(t *testing.T) {
		fake := newFakeExecutor()
		rt, paths, _ := newTestRuntime(t, fake)
		target, _ := makeJDKHome(t, filepath.Join(paths.ManagedDir, "java", "21.0.5+11"), "windows")
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		_, err := (&Provider{}).PlanUninstall(ctx, rt, domain.Installation{Path: target, Managed: true})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("error = %v, want context.Canceled", err)
		}
	})
}
