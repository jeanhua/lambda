package update

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jeanhua/lambda/internal/planner"
)

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func buildZip(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, content := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatalf("create zip entry: %v", err)
		}
		if _, err := w.Write([]byte(content)); err != nil {
			t.Fatalf("write zip entry: %v", err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("close zip: %v", err)
	}
	return buf.Bytes()
}

type releaseFixture struct {
	tag          string
	body         string
	assets       []githubAsset
	assetData    map[string][]byte
	publishedAt  time.Time
	draft        bool
	prerelease   bool
	releaseCalls int32
}

func serveRelease(t *testing.T, fx *releaseFixture) *httptest.Server {
	t.Helper()
	var ts *httptest.Server
	mux := http.NewServeMux()
	mux.HandleFunc("/releases/latest", func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&fx.releaseCalls, 1)
		assets := make([]githubAsset, 0, len(fx.assets))
		for _, a := range fx.assets {
			if a.BrowserDownloadURL == "" {
				a.BrowserDownloadURL = ts.URL + "/download/" + a.Name
			}
			if data, ok := fx.assetData[a.Name]; ok {
				a.Size = int64(len(data))
			}
			assets = append(assets, a)
		}
		rel := githubRelease{
			TagName:     fx.tag,
			Name:        fx.tag,
			Body:        fx.body,
			HTMLURL:     "https://github.com/jeanhua/lambda/releases/tag/" + fx.tag,
			PublishedAt: fx.publishedAt,
			Draft:       fx.draft,
			Prerelease:  fx.prerelease,
			Assets:      assets,
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(rel)
	})
	mux.HandleFunc("/download/", func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(r.URL.Path, "/download/")
		data, ok := fx.assetData[name]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(data)
	})
	ts = httptest.NewServer(mux)
	t.Cleanup(ts.Close)
	return ts
}

func windowsFixture(t *testing.T, binaryContent string) (*releaseFixture, []byte) {
	t.Helper()
	zipData := buildZip(t, map[string]string{
		"lambda-gui.exe": binaryContent,
	})
	checksums := sha256Hex(zipData) + "  lambda-gui-1.2.0-windows-amd64.zip\n" +
		strings.Repeat("0", 64) + "  other-asset.zip\n"
	fx := &releaseFixture{
		tag:         "v1.2.0",
		body:        "  ## 更新内容\n- 新增自动更新  \n",
		publishedAt: time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC),
		assetData: map[string][]byte{
			"lambda-gui-1.2.0-windows-amd64.zip": zipData,
			"SHA256SUMS":                         []byte(checksums),
		},
		assets: []githubAsset{
			{Name: "lambda-gui-1.2.0-windows-amd64.zip"},
			{Name: "SHA256SUMS"},
		},
	}
	return fx, zipData
}

func newTestUpdater(t *testing.T, ts *httptest.Server, binary, version string) *Update {
	t.Helper()
	return New(Options{
		CurrentVersion: version,
		BinaryPath:     binary,
		Args:           []string{"--minimized"},
		GOOS:           "windows",
		GOARCH:         "amd64",
		Client:         ts.Client(),
		DownloadsDir:   filepath.Join(t.TempDir(), "updates"),
		APIURL:         ts.URL + "/releases/latest",
		Now:            func() time.Time { return time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC) },
	})
}

func TestCheckUpdateAvailable(t *testing.T) {
	fx, zipData := windowsFixture(t, "new-binary")
	ts := serveRelease(t, fx)
	up := newTestUpdater(t, ts, filepath.Join(t.TempDir(), "lambda-gui.exe"), "0.1.0")

	// Before any check the updater reports an empty, non-dev state.
	if last := up.Last(); last.CheckedAt != nil || last.UpdateAvailable {
		t.Fatalf("unexpected initial state: %+v", last)
	}

	info, err := up.Check(context.Background())
	if err != nil {
		t.Fatalf("Check: %v", err)
	}
	if info.CurrentVersion != "0.1.0" || info.LatestVersion != "1.2.0" {
		t.Fatalf("versions = %q -> %q", info.CurrentVersion, info.LatestVersion)
	}
	if !info.UpdateAvailable {
		t.Fatal("expected UpdateAvailable")
	}
	if info.DevBuild {
		t.Fatal("unexpected DevBuild")
	}
	if info.ReleaseNotes != "## 更新内容\n- 新增自动更新" {
		t.Fatalf("ReleaseNotes = %q", info.ReleaseNotes)
	}
	if info.ReleaseURL != "https://github.com/jeanhua/lambda/releases/tag/v1.2.0" {
		t.Fatalf("ReleaseURL = %q", info.ReleaseURL)
	}
	if info.PublishedAt == nil || !info.PublishedAt.Equal(fx.publishedAt) {
		t.Fatalf("PublishedAt = %v", info.PublishedAt)
	}
	if info.CheckedAt == nil || !info.CheckedAt.Equal(time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)) {
		t.Fatalf("CheckedAt = %v", info.CheckedAt)
	}
	if info.AssetName != "lambda-gui-1.2.0-windows-amd64.zip" || info.AssetSize != int64(len(zipData)) {
		t.Fatalf("asset = %q (%d)", info.AssetName, info.AssetSize)
	}
	if got := up.Last(); got.LatestVersion != "1.2.0" || !got.UpdateAvailable {
		t.Fatalf("Last = %+v", got)
	}
}

func TestPlanApplyReplacesBinaryAndRelaunches(t *testing.T) {
	fx, _ := windowsFixture(t, "new-binary")
	ts := serveRelease(t, fx)
	dir := t.TempDir()
	binary := filepath.Join(dir, "lambda-gui.exe")
	if err := os.WriteFile(binary, []byte("old-binary"), 0o755); err != nil {
		t.Fatalf("write old binary: %v", err)
	}
	up := newTestUpdater(t, ts, binary, "v0.1.0")

	if _, err := up.PlanApply(); err == nil || !strings.Contains(err.Error(), "尚未检查更新") {
		t.Fatalf("PlanApply before check error = %v", err)
	}
	if _, err := up.Check(context.Background()); err != nil {
		t.Fatalf("Check: %v", err)
	}

	plan, err := up.PlanApply()
	if err != nil {
		t.Fatalf("PlanApply: %v", err)
	}
	if plan.Operation != operationAppUpdate {
		t.Fatalf("Operation = %q", plan.Operation)
	}
	if !strings.Contains(plan.Title, "v1.2.0") {
		t.Fatalf("Title = %q", plan.Title)
	}
	if !plan.RequiresRestart {
		t.Fatal("RequiresRestart should be true")
	}
	if len(plan.Steps) != 4 {
		t.Fatalf("steps = %d, want 4", len(plan.Steps))
	}
	if plan.EstimatedDownloadBytes <= 0 {
		t.Fatalf("EstimatedDownloadBytes = %d", plan.EstimatedDownloadBytes)
	}

	var lastPct int
	var logs []string
	rep := planner.FuncReporter{
		OnProgress: func(p int, _ string) {
			if p < lastPct {
				t.Errorf("progress moved backwards: %d -> %d", lastPct, p)
			}
			lastPct = p
		},
		OnLog: func(_, msg string) { logs = append(logs, msg) },
	}
	result, err := plan.Apply(context.Background(), rep)
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if !strings.Contains(result.Message, "v1.2.0") {
		t.Fatalf("result message = %q", result.Message)
	}
	if len(result.ChangedPaths) != 1 || result.ChangedPaths[0] != up.binaryPath {
		t.Fatalf("ChangedPaths = %v, want [%s]", result.ChangedPaths, up.binaryPath)
	}
	got, err := os.ReadFile(binary)
	if err != nil {
		t.Fatalf("read binary: %v", err)
	}
	if string(got) != "new-binary" {
		t.Fatalf("binary content = %q, want new-binary", got)
	}
	if _, err := os.Stat(binary + ".old"); !os.IsNotExist(err) {
		t.Fatalf("backup should be removed, stat err = %v", err)
	}
	// No extraction dirs or staged binaries should remain.
	matches, _ := filepath.Glob(filepath.Join(dir, ".lambda-gui.exe.new-*"))
	if len(matches) != 0 {
		t.Fatalf("leftover staged files: %v", matches)
	}
	if _, err := os.Stat(filepath.Join(up.downloadsDir, "lambda-gui-1.2.0-windows-amd64.zip")); !os.IsNotExist(err) {
		t.Fatalf("archive should be removed after apply, stat err = %v", err)
	}
	if len(logs) == 0 {
		t.Fatal("expected progress logs")
	}
	if lastPct != 96 {
		t.Fatalf("final progress = %d, want 96", lastPct)
	}

	var launchedPath string
	var launchedArgs []string
	up.launch = func(path string, args []string) error {
		launchedPath = path
		launchedArgs = args
		return nil
	}
	if err := up.Relaunch(); err != nil {
		t.Fatalf("Relaunch: %v", err)
	}
	if launchedPath != up.binaryPath {
		t.Fatalf("Relaunch path = %q, want %q", launchedPath, up.binaryPath)
	}
	if len(launchedArgs) != 1 || launchedArgs[0] != "--minimized" {
		t.Fatalf("Relaunch args = %v", launchedArgs)
	}
	// Relaunch must pass a copy so callers cannot mutate stored args.
	launchedArgs[0] = "mutated"
	var second []string
	up.launch = func(_ string, args []string) error {
		second = args
		return nil
	}
	_ = up.Relaunch()
	if len(second) != 1 || second[0] != "--minimized" {
		t.Fatalf("stored args mutated: %v", second)
	}
}

func TestApplyChecksumMismatchKeepsOldBinary(t *testing.T) {
	fx, _ := windowsFixture(t, "new-binary")
	fx.assetData["SHA256SUMS"] = []byte(strings.Repeat("a", 64) + "  lambda-gui-1.2.0-windows-amd64.zip\n")
	ts := serveRelease(t, fx)
	dir := t.TempDir()
	binary := filepath.Join(dir, "lambda-gui.exe")
	if err := os.WriteFile(binary, []byte("old-binary"), 0o755); err != nil {
		t.Fatalf("write old binary: %v", err)
	}
	up := newTestUpdater(t, ts, binary, "0.1.0")
	if _, err := up.Check(context.Background()); err != nil {
		t.Fatalf("Check: %v", err)
	}
	plan, err := up.PlanApply()
	if err != nil {
		t.Fatalf("PlanApply: %v", err)
	}
	if _, err := plan.Apply(context.Background(), planner.NopReporter{}); err == nil {
		t.Fatal("expected checksum failure")
	} else if !strings.Contains(err.Error(), "校验") {
		t.Fatalf("error = %v, want checksum error", err)
	}
	got, err := os.ReadFile(binary)
	if err != nil {
		t.Fatalf("read binary: %v", err)
	}
	if string(got) != "old-binary" {
		t.Fatalf("binary changed to %q", got)
	}
	if _, err := os.Stat(binary + ".old"); !os.IsNotExist(err) {
		t.Fatalf("backup should not exist, stat err = %v", err)
	}
	matches, _ := filepath.Glob(filepath.Join(dir, ".lambda-gui.exe.new-*"))
	if len(matches) != 0 {
		t.Fatalf("leftover staged files: %v", matches)
	}
}

func TestApplyChecksumEntryMissing(t *testing.T) {
	fx, _ := windowsFixture(t, "new-binary")
	fx.assetData["SHA256SUMS"] = []byte(strings.Repeat("b", 64) + "  something-else.zip\n")
	ts := serveRelease(t, fx)
	binary := filepath.Join(t.TempDir(), "lambda-gui.exe")
	if err := os.WriteFile(binary, []byte("old-binary"), 0o755); err != nil {
		t.Fatalf("write old binary: %v", err)
	}
	up := newTestUpdater(t, ts, binary, "0.1.0")
	if _, err := up.Check(context.Background()); err != nil {
		t.Fatalf("Check: %v", err)
	}
	plan, err := up.PlanApply()
	if err != nil {
		t.Fatalf("PlanApply: %v", err)
	}
	if _, err := plan.Apply(context.Background(), planner.NopReporter{}); err == nil || !strings.Contains(err.Error(), "校验文件中未找到") {
		t.Fatalf("error = %v", err)
	}
	if got, _ := os.ReadFile(binary); string(got) != "old-binary" {
		t.Fatalf("binary changed to %q", got)
	}
}

func TestApplyMissingExecutableInArchive(t *testing.T) {
	fx, _ := windowsFixture(t, "new-binary")
	zipData := buildZip(t, map[string]string{"README.txt": "no binary"})
	fx.assetData["lambda-gui-1.2.0-windows-amd64.zip"] = zipData
	fx.assetData["SHA256SUMS"] = []byte(sha256Hex(zipData) + "  lambda-gui-1.2.0-windows-amd64.zip\n")
	ts := serveRelease(t, fx)
	binary := filepath.Join(t.TempDir(), "lambda-gui.exe")
	if err := os.WriteFile(binary, []byte("old-binary"), 0o755); err != nil {
		t.Fatalf("write old binary: %v", err)
	}
	up := newTestUpdater(t, ts, binary, "0.1.0")
	if _, err := up.Check(context.Background()); err != nil {
		t.Fatalf("Check: %v", err)
	}
	plan, err := up.PlanApply()
	if err != nil {
		t.Fatalf("PlanApply: %v", err)
	}
	if _, err := plan.Apply(context.Background(), planner.NopReporter{}); err == nil || !strings.Contains(err.Error(), "未找到可执行文件") {
		t.Fatalf("error = %v", err)
	}
	if got, _ := os.ReadFile(binary); string(got) != "old-binary" {
		t.Fatalf("binary changed to %q", got)
	}
}

func TestCheckUpToDateAndNoPlan(t *testing.T) {
	fx, _ := windowsFixture(t, "same")
	fx.tag = "v0.1.0"
	ts := serveRelease(t, fx)
	binary := filepath.Join(t.TempDir(), "lambda-gui.exe")
	up := newTestUpdater(t, ts, binary, "0.1.0")
	info, err := up.Check(context.Background())
	if err != nil {
		t.Fatalf("Check: %v", err)
	}
	if info.UpdateAvailable {
		t.Fatalf("expected up to date, got %+v", info)
	}
	if info.AssetName != "" || info.AssetSize != 0 {
		t.Fatalf("asset info should be empty when up to date: %+v", info)
	}
	if _, err := up.PlanApply(); err == nil || !strings.Contains(err.Error(), "已是最新版本") {
		t.Fatalf("PlanApply error = %v", err)
	}
}

func TestCheckDevBuildSkipsNetwork(t *testing.T) {
	fx, _ := windowsFixture(t, "new-binary")
	ts := serveRelease(t, fx)
	up := newTestUpdater(t, ts, filepath.Join(t.TempDir(), "lambda-gui.exe"), "dev")
	info, err := up.Check(context.Background())
	if err != nil {
		t.Fatalf("Check: %v", err)
	}
	if !info.DevBuild || info.UpdateAvailable || info.CheckedAt == nil {
		t.Fatalf("info = %+v", info)
	}
	if calls := atomic.LoadInt32(&fx.releaseCalls); calls != 0 {
		t.Fatalf("dev build should not call API, calls = %d", calls)
	}
	if _, err := up.PlanApply(); err == nil || !strings.Contains(err.Error(), "开发版本") {
		t.Fatalf("PlanApply error = %v", err)
	}
}

func TestCheckRejectsPrereleaseAndDraft(t *testing.T) {
	for _, tc := range []struct {
		name string
		mod  func(*releaseFixture)
	}{
		{"prerelease", func(f *releaseFixture) { f.prerelease = true }},
		{"draft", func(f *releaseFixture) { f.draft = true }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fx, _ := windowsFixture(t, "x")
			tc.mod(fx)
			ts := serveRelease(t, fx)
			up := newTestUpdater(t, ts, filepath.Join(t.TempDir(), "lambda-gui.exe"), "0.1.0")
			if _, err := up.Check(context.Background()); err == nil {
				t.Fatal("expected error")
			}
		})
	}
}

func TestPlanApplyMissingAssetOrChecksum(t *testing.T) {
	t.Run("missing asset", func(t *testing.T) {
		fx, _ := windowsFixture(t, "x")
		fx.assets = []githubAsset{{Name: "SHA256SUMS"}}
		ts := serveRelease(t, fx)
		up := newTestUpdater(t, ts, filepath.Join(t.TempDir(), "lambda-gui.exe"), "0.1.0")
		if _, err := up.Check(context.Background()); err != nil {
			t.Fatalf("Check: %v", err)
		}
		if _, err := up.PlanApply(); err == nil || !strings.Contains(err.Error(), "暂无自动更新包") {
			t.Fatalf("PlanApply error = %v", err)
		}
	})
	t.Run("missing checksum asset", func(t *testing.T) {
		fx, _ := windowsFixture(t, "x")
		fx.assets = []githubAsset{{Name: "lambda-gui-1.2.0-windows-amd64.zip"}}
		ts := serveRelease(t, fx)
		up := newTestUpdater(t, ts, filepath.Join(t.TempDir(), "lambda-gui.exe"), "0.1.0")
		if _, err := up.Check(context.Background()); err != nil {
			t.Fatalf("Check: %v", err)
		}
		if _, err := up.PlanApply(); err == nil || !strings.Contains(err.Error(), "SHA256SUMS") {
			t.Fatalf("PlanApply error = %v", err)
		}
	})
	t.Run("other platform", func(t *testing.T) {
		fx, _ := windowsFixture(t, "x")
		ts := serveRelease(t, fx)
		up := newTestUpdater(t, ts, filepath.Join(t.TempDir(), "lambda-gui"), "0.1.0")
		up.goos = "linux"
		up.goarch = "amd64"
		info, err := up.Check(context.Background())
		if err != nil {
			t.Fatalf("Check: %v", err)
		}
		if !info.UpdateAvailable || info.AssetName != "" {
			t.Fatalf("info = %+v", info)
		}
		if _, err := up.PlanApply(); err == nil || !strings.Contains(err.Error(), "暂无自动更新包") {
			t.Fatalf("PlanApply error = %v", err)
		}
	})
}

func TestParseChecksums(t *testing.T) {
	sumA := strings.Repeat("A", 64)
	sumB := strings.Repeat("b", 64)
	data := "" +
		"# comment\n" +
		sumA + "  dir/lambda-gui-1.2.0-windows-amd64.zip\r\n" +
		sumB + " *lambda-gui-1.2.0-linux-amd64.tar.gz\n" +
		"not-a-hash  bad.zip\n" +
		"\n" +
		sumB + "  ./leading.zip\n" +
		"short  ignored.zip\n"
	got := parseChecksums([]byte(data))
	if got["lambda-gui-1.2.0-windows-amd64.zip"] != strings.ToLower(sumA) {
		t.Fatalf("windows sum = %q", got["lambda-gui-1.2.0-windows-amd64.zip"])
	}
	if got["lambda-gui-1.2.0-linux-amd64.tar.gz"] != sumB {
		t.Fatalf("linux sum = %q", got["lambda-gui-1.2.0-linux-amd64.tar.gz"])
	}
	if got["leading.zip"] != sumB {
		t.Fatalf("leading sum = %q", got["leading.zip"])
	}
	if len(got) != 3 {
		t.Fatalf("parsed %d entries, want 3: %v", len(got), got)
	}
}

func TestSelectAssetFallback(t *testing.T) {
	assets := []githubAsset{
		{Name: "lambda-cli-1.2.0-windows-amd64.zip", BrowserDownloadURL: "https://example.test/cli"},
		{Name: "lambda-gui-1.2.0-windows-amd64.zip", BrowserDownloadURL: "https://example.test/gui"},
	}
	if asset, ok := selectAsset(assets, "windows", "amd64", "1.2.0"); !ok || asset.Name != "lambda-gui-1.2.0-windows-amd64.zip" {
		t.Fatalf("asset = %+v, ok = %v", asset, ok)
	}
	fallback := []githubAsset{{Name: "lambda-gui-9.9.9-windows-amd64.zip", BrowserDownloadURL: "https://example.test/gui"}}
	if asset, ok := selectAsset(fallback, "windows", "amd64", "1.2.0"); !ok || asset.BrowserDownloadURL != "https://example.test/gui" {
		t.Fatalf("fallback asset = %+v, ok = %v", asset, ok)
	}
	if _, ok := selectAsset(fallback, "darwin", "arm64", "1.2.0"); ok {
		t.Fatal("unexpected match for darwin")
	}
}

func TestFindExtractedBinary(t *testing.T) {
	root := t.TempDir()
	nested := filepath.Join(root, "lambda-gui-1.2.0", "bin", "lambda-gui")
	if err := os.MkdirAll(filepath.Dir(nested), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(nested, []byte("binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	got, err := findExtractedBinary(root, "lambda-gui")
	if err != nil || got != nested {
		t.Fatalf("findExtractedBinary = %q, %v", got, err)
	}
	if _, err := findExtractedBinary(root, "missing"); err == nil || !strings.Contains(err.Error(), "未找到可执行文件") {
		t.Fatalf("missing error = %v", err)
	}
}

func TestCleanupOld(t *testing.T) {
	dir := t.TempDir()
	binary := filepath.Join(dir, "lambda-gui.exe")
	if err := os.WriteFile(binary, []byte("binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	old := binary + ".old"
	staged := filepath.Join(dir, ".lambda-gui.exe.new-abcd1234")
	for _, p := range []string{old, staged} {
		if err := os.WriteFile(p, []byte("stale"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	up := &Update{binaryPath: binary}
	up.CleanupOld()
	for _, p := range []string{old, staged} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Fatalf("%s should be removed, stat err = %v", p, err)
		}
	}
	if _, err := os.Stat(binary); err != nil {
		t.Fatalf("binary should remain: %v", err)
	}
}

func TestRelaunchErrors(t *testing.T) {
	empty := &Update{}
	if err := empty.Relaunch(); err == nil || !strings.Contains(err.Error(), "未找到应用可执行文件") {
		t.Fatalf("empty Relaunch error = %v", err)
	}
	up := &Update{
		binaryPath: filepath.Join(t.TempDir(), "does-not-exist"),
		launch: func(string, []string) error {
			return os.ErrPermission
		},
	}
	if err := up.Relaunch(); err == nil {
		t.Fatal("expected launch error to propagate")
	}
}

func TestCompareVersions(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"1.2.0", "1.2.0", 0},
		{"v1.2.0", "1.2.0", 0},
		{"1.2.1", "1.2.0", 1},
		{"1.10.0", "1.9.9", 1},
		{"0.1.0", "1.0.0", -1},
		{"2.0.0", "2.0", 0},
		{"2.0.0+build.5", "2.0.0", 0},
		{"1.0.0-rc.1", "1.0.0", -1},
		{"1.0.0", "1.0.0-rc.1", 1},
		{"1.0.0-alpha", "1.0.0-alpha.1", -1},
		{"1.0.0-alpha.2", "1.0.0-alpha.10", -1},
		{"1.0.0-beta", "1.0.0-alpha", 1},
		{"dev", "1.0.0", -1},
	}
	for _, tc := range cases {
		if got := compareVersions(tc.a, tc.b); got != tc.want {
			t.Errorf("compareVersions(%q, %q) = %d, want %d", tc.a, tc.b, got, tc.want)
		}
	}
	if normalizeVersion(" V1.2.3 ") != "1.2.3" {
		t.Fatalf("normalizeVersion = %q", normalizeVersion(" V1.2.3 "))
	}
	if displayVersion("1.2.3") != "v1.2.3" || displayVersion("v1.2.3") != "v1.2.3" || displayVersion("V1.2.3") != "v1.2.3" {
		t.Fatal("displayVersion formatting mismatch")
	}
	if _, ok := parseVersion("1.2.3.4"); ok {
		t.Fatal("four-part version should be invalid")
	}
	if _, ok := parseVersion("dev"); ok {
		t.Fatal("dev should be invalid")
	}
}

// Ensure plan construction does not mutate the pending update or perform I/O.
func TestPlanApplyIsReadOnly(t *testing.T) {
	fx, _ := windowsFixture(t, "new-binary")
	ts := serveRelease(t, fx)
	dir := t.TempDir()
	binary := filepath.Join(dir, "lambda-gui.exe")
	if err := os.WriteFile(binary, []byte("old-binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	up := newTestUpdater(t, ts, binary, "0.1.0")
	if _, err := up.Check(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := up.PlanApply(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(up.downloadsDir); !os.IsNotExist(err) {
		t.Fatalf("PlanApply must not create downloads dir, stat err = %v", err)
	}
	if got, _ := os.ReadFile(binary); string(got) != "old-binary" {
		t.Fatalf("binary changed to %q", got)
	}
}
