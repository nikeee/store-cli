package cli_test

import (
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nikeee/store-cli/internal/testutil/ascfake"
	"github.com/nikeee/store-cli/internal/testutil/pngfake"
)

// placementCLIServer serves a version with two localizations without
// placements and an asset library with one image.
func placementCLIServer(t *testing.T) *ascfake.Server {
	t.Helper()
	srv := versionCLIServer(t, "app_appStoreVersions.json")
	srv.Handle("GET", "/v1/appStoreVersions/{id}/appStoreVersionLocalizations", ascfake.JSON(http.StatusOK, "version_localizations.json"))
	srv.Handle("GET", "/v1/appStoreVersionLocalizations/{id}/placements", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"data":[],"links":{"self":"x"}}`)
	})
	srv.Handle("GET", "/v1/apps/{id}/assetLibrary", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"data":{"type":"appAssetLibraries","id":"lib-1"},"links":{"self":"x"}}`)
	})
	srv.Handle("GET", "/v1/appAssetLibraries/{id}/images", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"data":[{"type":"appAssetLibraryImages","id":"img-1","attributes":{"fileName":"header-0123456789abcdef0123456789abcdef.png",`+
			`"state":"APPROVED","imageAsset":{"width":3840,"height":1646}}}],"links":{"self":"x"}}`)
	})
	return srv
}

func TestAppleAssetsList(t *testing.T) {
	srv := placementCLIServer(t)
	code, stdout, stderr := runEnv(t, buildEnv(srv), false, "apple", "assets", "list", "-o", "json")
	want := `"id": "img-1"`
	if code != 0 || !strings.Contains(stdout, want) || !strings.Contains(stdout, `"checksum": "0123456789abcdef0123456789abcdef"`) {
		t.Fatalf("code=%d stdout=%s stderr=%s", code, stdout, stderr)
	}
}

func TestApplePlacementsSetDryRun(t *testing.T) {
	srv := placementCLIServer(t)
	p := filepath.Join(t.TempDir(), "header.png")
	pngfake.Write(t, p, 3840, 1646, 1)
	code, stdout, stderr := runEnv(t, buildEnv(srv), false, "apple", "placements", "set", "header", "--locale", "de-DE", "--dry-run", p, "-o", "json")
	if code != 0 || !strings.Contains(stdout, `"scope": "placements"`) || !strings.Contains(stdout, `"action": "create"`) || !strings.Contains(stdout, `"field": "header"`) {
		t.Fatalf("code=%d stdout=%s stderr=%s", code, stdout, stderr)
	}
	for _, r := range srv.Requests() {
		if r.Method != http.MethodGet {
			t.Errorf("dry run sent %s %s", r.Method, r.Path)
		}
	}
}

func TestApplePlacementsSetUsage(t *testing.T) {
	p := filepath.Join(t.TempDir(), "header.png")
	pngfake.Write(t, p, 3840, 1646, 1)
	for name, args := range map[string][]string{
		"unknown placement": {"set", "footer", "--locale", "de-DE", p},
		"no asset":          {"set", "header", "--locale", "de-DE"},
		"file and asset":    {"set", "header", "--locale", "de-DE", "--asset", "img-1", p},
		"no locale":         {"set", "header", p},
	} {
		srv := placementCLIServer(t)
		code, _, stderr := runEnv(t, buildEnv(srv), false, append([]string{"apple", "placements"}, args...)...)
		if code != 2 {
			t.Errorf("%s: code=%d stderr=%s", name, code, stderr)
		}
	}
}

// lint (like push and submit) reads the creatives from --creatives; a
// screenshot named header.png stays a screenshot.
func TestAppleLintCreativesFlag(t *testing.T) {
	root := t.TempDir()
	meta := filepath.Join(root, "metadata")
	dirs := []string{meta, filepath.Join(root, "screenshots", "en-US"), filepath.Join(root, "creatives", "en-US"), filepath.Join(root, "art", "en-US")}
	for _, d := range dirs {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// a screenshot named header.png next to a real header in the default dir
	pngfake.Write(t, filepath.Join(root, "screenshots", "en-US", "header.png"), 1290, 2796, 1)
	pngfake.Write(t, filepath.Join(root, "creatives", "en-US", "header.png"), 3840, 1646, 1)
	pngfake.Write(t, filepath.Join(root, "art", "en-US", "header.png"), 3840, 2560, 1)
	code, stdout, stderr := runEnv(t, nil, false, "apple", "lint", meta, "-o", "json")
	if code != 0 {
		t.Errorf("both dirs: code=%d %s %s", code, stdout, stderr)
	}
	code, stdout, stderr = runEnv(t, nil, false, "apple", "lint", meta, "--creatives", filepath.Join(root, "art"), "-o", "json")
	if code != 1 || !strings.Contains(stdout+stderr, "3840x2560 is not a header size") {
		t.Fatalf("code=%d stdout=%s stderr=%s", code, stdout, stderr)
	}
}

// A file is checked before credentials or the version are looked at.
func TestApplePlacementsSetChecksFileFirst(t *testing.T) {
	p := filepath.Join(t.TempDir(), "header.png")
	pngfake.Write(t, p, 3840, 2560, 1)
	code, _, stderr := runEnv(t, nil, false, "apple", "placements", "set", "header", "--locale", "de-DE", p)
	if code != 1 || !strings.Contains(stderr, "3840x2560 is not a header size") {
		t.Fatalf("code=%d stderr=%s", code, stderr)
	}
}
