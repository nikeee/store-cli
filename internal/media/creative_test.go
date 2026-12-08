package media

import (
	"image"
	"image/jpeg"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/nikeee/store-cli/internal/apple/asc"
	"github.com/nikeee/store-cli/internal/clierr"
)

func writeJPEG(t *testing.T, path string, w, h int) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	if err := jpeg.Encode(f, image.NewGray(image.Rect(0, 0, w, h)), nil); err != nil {
		t.Fatal(err)
	}
}

func TestValidateAppleCreative(t *testing.T) {
	header, _ := CreativeByName("header")
	search, _ := CreativeByName("search")
	dir := t.TempDir()
	file := func(name string, w, h int) string {
		p := filepath.Join(dir, name)
		if strings.HasSuffix(name, ".jpg") {
			writeJPEG(t, p, w, h)
		} else {
			writeOpaque(t, p, w, h)
		}
		return p
	}
	cases := []struct {
		c       Creative
		path    string
		wantErr string
	}{
		{header, file("h.png", 3840, 1646), ""},
		{header, file("u.png", 5244, 2950), ""},
		{search, file("u.png", 5244, 2950), ""},
		{search, file("s-min.png", 1920, 1280), ""},
		{search, file("s-max.jpg", 3840, 2560), ""},
		{search, file("s-mid.png", 3000, 2000), ""},
		{header, file("h.jpg", 3840, 1646), "must be a PNG"},
		{header, file("h-small.png", 1920, 823), "1920x823 is not a header size"},
		{search, file("s-small.png", 1500, 1000), "1500x1000 is not a search size"},
		{search, file("s-ratio.png", 2000, 1280), "2000x1280 is not a search size"},
		{search, file("s-big.png", 4200, 2800), "4200x2800 is not a search size"},
		{header, file("header", 3840, 1646), "needs a .png, .jpg or .jpeg extension"},
	}
	for _, tc := range cases {
		err := ValidateAppleCreative(tc.path, tc.c)
		if tc.wantErr == "" && err != nil || tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)) {
			t.Errorf("%s %s: err = %v, want %q", tc.c.Name, filepath.Base(tc.path), err, tc.wantErr)
		}
	}
	alpha := filepath.Join(dir, "alpha.png")
	writeSized(t, alpha, 100, 100) // alpha is checked before the size
	if err := ValidateAppleCreative(alpha, header); err == nil || !strings.Contains(err.Error(), "alpha channel") {
		t.Errorf("alpha: %v", err)
	}
}

func TestCreativeByName(t *testing.T) {
	if _, ok := CreativeByName("footer"); ok {
		t.Error("footer must be unknown")
	}
	for _, c := range Creatives {
		if got, ok := CreativeByName(c.Name); !ok || got.Name != c.Name {
			t.Errorf("%s: %v %v", c.Name, got, ok)
		}
	}
}

func TestCreativeNames(t *testing.T) {
	if got := CreativeNames(); !reflect.DeepEqual(got, []string{"header", "search"}) {
		t.Errorf("CreativeNames() = %v", got)
	}
}

func TestCreativesMatchASCEnums(t *testing.T) {
	want := map[string]asc.AppAssetLibraryPlacementType{
		"header": asc.AppAssetLibraryPlacementTypeProductPageHeaderAsset,
		"search": asc.AppAssetLibraryPlacementTypeAppStoreSearchResultsAsset,
	}
	for _, c := range Creatives {
		if asc.AppAssetLibraryPlacementType(c.PlacementType) != want[c.Name] {
			t.Errorf("%s: placement type %q", c.Name, c.PlacementType)
		}
	}
}

func TestScanAppleCreatives(t *testing.T) {
	root := t.TempDir()
	loc := filepath.Join(root, "de-DE")
	if err := os.MkdirAll(loc, 0o755); err != nil {
		t.Fatal(err)
	}
	writeOpaque(t, filepath.Join(loc, "header.png"), 3840, 1646)
	writeJPEG(t, filepath.Join(loc, "search.jpg"), 3840, 2560)
	writeOpaque(t, filepath.Join(loc, ".hidden.png"), 1, 1)
	if err := os.WriteFile(filepath.Join(loc, "notes.txt"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	var c clierr.Collector
	got, err := ScanAppleCreatives(root, &c)
	if err != nil || c.Err() != nil {
		t.Fatal(err, c.Err())
	}
	want := map[string]map[string]string{"de-DE": {"header": filepath.Join(loc, "header.png"), "search": filepath.Join(loc, "search.jpg")}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("creatives = %v, want %v", got, want)
	}
	if got, err := ScanAppleCreatives(filepath.Join(root, "missing"), &c); err != nil || len(got) != 0 {
		t.Errorf("missing dir: %v, %v", got, err)
	}
}

// An image file or folder in a creatives locale folder that is no creative
// would be left out, so it is reported.
func TestScanAppleCreativesReportsUnknown(t *testing.T) {
	root := t.TempDir()
	loc := filepath.Join(root, "en-US")
	if err := os.MkdirAll(filepath.Join(loc, "iphone-6.9"), 0o755); err != nil {
		t.Fatal(err)
	}
	odd := filepath.Join(loc, "hero.png")
	writeOpaque(t, odd, 3840, 1646)
	var c clierr.Collector
	if _, err := ScanAppleCreatives(root, &c); err != nil {
		t.Fatal(err)
	}
	err := c.Err()
	if err == nil || !strings.Contains(err.Error(), odd+": unknown creative file") || !strings.Contains(err.Error(), `unknown folder "iphone-6.9"`) {
		t.Errorf("err = %v", err)
	}
}

// A screenshot named like a creative stays a screenshot.
func TestScanAppleScreenshotsKeepsHeaderName(t *testing.T) {
	root := t.TempDir()
	loc := filepath.Join(root, "de-DE")
	if err := os.MkdirAll(loc, 0o755); err != nil {
		t.Fatal(err)
	}
	writeOpaque(t, filepath.Join(loc, "header.png"), 1284, 2778)
	var c clierr.Collector
	shots, err := ScanAppleScreenshots(root, "ios", &c)
	if err != nil || c.Err() != nil {
		t.Fatal(err, c.Err())
	}
	if want := (map[string]map[string][]string{"de-DE": {"iphone-6.5": {filepath.Join(loc, "header.png")}}}); !reflect.DeepEqual(shots, want) {
		t.Errorf("screenshots = %v", shots)
	}
}

func TestScanAppleCreativesTwoFilesForOnePlacement(t *testing.T) {
	root := t.TempDir()
	loc := filepath.Join(root, "en-US")
	if err := os.MkdirAll(loc, 0o755); err != nil {
		t.Fatal(err)
	}
	writeOpaque(t, filepath.Join(loc, "search.png"), 3840, 2560)
	writeJPEG(t, filepath.Join(loc, "search.jpg"), 3840, 2560)
	var c clierr.Collector
	if _, err := ScanAppleCreatives(root, &c); err != nil {
		t.Fatal(err)
	}
	if err := c.Err(); err == nil || !strings.Contains(err.Error(), "search.jpg") {
		t.Errorf("err = %v", err)
	}
}
