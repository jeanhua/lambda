package flutter

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/ulikunitz/xz"
)

var testNow = time.Date(2026, 5, 14, 8, 0, 0, 0, time.UTC)

type fakeExecutor struct {
	look map[string]string
	run  func(req core.ExecRequest) (core.ExecResult, error)
}

func (f *fakeExecutor) LookPath(file string) (string, error) {
	if f.look != nil {
		if p, ok := f.look[file]; ok && p != "" {
			return p, nil
		}
	}
	return "", fmt.Errorf("executable file not found in PATH: %s", file)
}

func (f *fakeExecutor) Run(ctx context.Context, req core.ExecRequest) (core.ExecResult, error) {
	if err := ctx.Err(); err != nil {
		return core.ExecResult{}, err
	}
	if f.run != nil {
		return f.run(req)
	}
	return core.ExecResult{ExitCode: 1}, fmt.Errorf("unexpected command: %s %v", req.Command, req.Args)
}

func newTestRuntime(t *testing.T, exec core.Executor, client *http.Client) (*core.Runtime, core.Paths) {
	t.Helper()
	root := t.TempDir()
	paths := core.Paths{
		Home:          filepath.Join(root, "home"),
		ConfigDir:     filepath.Join(root, "config"),
		DataDir:       filepath.Join(root, "data"),
		CacheDir:      filepath.Join(root, "cache"),
		ManagedDir:    filepath.Join(root, "managed"),
		DownloadsDir:  filepath.Join(root, "downloads"),
		SnapshotsDir:  filepath.Join(root, "snapshots"),
		QuarantineDir: filepath.Join(root, "quarantine"),
		TasksDir:      filepath.Join(root, "tasks"),
		StateFile:     filepath.Join(root, "data", "state.json"),
	}
	for _, dir := range []string{paths.Home, paths.DataDir, paths.ManagedDir, paths.DownloadsDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", dir, err)
		}
	}
	rt := core.NewRuntime(paths, exec, client, "test")
	rt.GOOS = "windows"
	rt.GOARCH = "amd64"
	rt.Now = func() time.Time { return testNow }
	rt.SetOverrides(map[string]string{
		"FLUTTER_ROOT":               "",
		"PUB_CACHE":                  "",
		"LOCALAPPDATA":               "",
		"LocalAppData":               "",
		"APPDATA":                    "",
		"AppData":                    "",
		"PUB_HOSTED_URL":             "",
		"FLUTTER_STORAGE_BASE_URL":   "",
		"FLUTTER_SUPPRESS_ANALYTICS": "",
	})
	return rt, paths
}

func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func exeName(base, goos string) string {
	if isWindows(goos) {
		return base + ".exe"
	}
	return base
}

// makeFlutterRoot creates a minimal Flutter SDK layout with version metadata.
// It returns the Flutter launcher and, when dartVersion is non-empty, the Dart
// executable path.
func makeFlutterRoot(t *testing.T, root, goos, version, dartVersion string, withDart bool) (wrapper, dartExe string) {
	t.Helper()
	wrapper = flutterExecutablePath(root, goos)
	writeTestFile(t, wrapper, "stub-flutter")
	if version != "" || dartVersion != "" {
		meta := flutterVersionJSON{FrameworkVersion: version, Channel: "stable", DartSDKVersion: dartVersion}
		b, err := json.Marshal(meta)
		if err != nil {
			t.Fatalf("marshal version metadata: %v", err)
		}
		writeTestFile(t, filepath.Join(root, "bin", "cache", "flutter.version.json"), string(b))
	}
	if dartVersion != "" {
		writeTestFile(t, filepath.Join(dartSDKDir(root), "version"), dartVersion+"\n")
	}
	if withDart {
		dartExe = filepath.Join(dartSDKDir(root), "bin", exeName("dart", goos))
		writeTestFile(t, dartExe, "stub-dart")
		wrapperDart := filepath.Join(root, "bin", "dart")
		if isWindows(goos) {
			wrapperDart = filepath.Join(root, "bin", "dart.bat")
		}
		writeTestFile(t, wrapperDart, "stub-dart-wrapper")
	}
	return wrapper, dartExe
}

func makeZipBytes(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		hdr := &zip.FileHeader{Name: name, Method: zip.Deflate}
		hdr.SetMode(0o755)
		w, err := zw.CreateHeader(hdr)
		if err != nil {
			t.Fatalf("zip create %s: %v", name, err)
		}
		if _, err := w.Write([]byte(files[name])); err != nil {
			t.Fatalf("zip write %s: %v", name, err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zip close: %v", err)
	}
	return buf.Bytes()
}

func makeTarXzBytes(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	xw, err := xz.NewWriter(&buf)
	if err != nil {
		t.Fatalf("xz writer: %v", err)
	}
	tw := tar.NewWriter(xw)
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		content := files[name]
		hdr := &tar.Header{Name: name, Mode: 0o755, Size: int64(len(content)), Typeflag: tar.TypeReg}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatalf("tar header %s: %v", name, err)
		}
		if _, err := tw.Write([]byte(content)); err != nil {
			t.Fatalf("tar write %s: %v", name, err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("tar close: %v", err)
	}
	if err := xw.Close(); err != nil {
		t.Fatalf("xz close: %v", err)
	}
	return buf.Bytes()
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func flutterZipFiles(goos, version, dartVersion string) map[string]string {
	files := map[string]string{
		"flutter/README.md": "flutter-sdk",
	}
	files["flutter/"+filepath.ToSlash(filepath.Join("bin", filepath.Base(flutterExecutablePath("x", goos))))] = "stub-flutter"
	files["flutter/bin/cache/flutter.version.json"] = fmt.Sprintf(
		`{"frameworkVersion":%q,"channel":"stable","dartSdkVersion":%q}`, version, dartVersion)
	files["flutter/bin/cache/dart-sdk/version"] = dartVersion + "\n"
	dartRel := filepath.ToSlash(filepath.Join("flutter", "bin", "cache", "dart-sdk", "bin", exeName("dart", goos)))
	files[dartRel] = "stub-dart"
	return files
}

func flutterTarXzFiles(goos, version, dartVersion string) map[string]string {
	files := flutterZipFiles(goos, version, dartVersion)
	files["flutter/bin/flutter"] = "stub-flutter"
	return files
}

func findInstallation(det interface {
	GetInstallations() []string
}) []string {
	return nil
}

func containsString(values []string, want string) bool {
	for _, v := range values {
		if strings.Contains(v, want) {
			return true
		}
	}
	return false
}

func envHas(env []string, key, value string) bool {
	for _, kv := range env {
		k, v, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		if strings.EqualFold(k, key) && v == value {
			return true
		}
	}
	return false
}
