package media

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/nikeee/store-cli/internal/clierr"
	"github.com/nikeee/store-cli/internal/metadata"
)

// Creative is a placement of the App Store product page that shows one
// creative asset from the asset library: the header or the search results
// image. Name is the CLI name and the file stem in a creatives folder.
type Creative struct {
	Name string
	// PlacementType is the App Store Connect AppAssetLibraryPlacementType.
	PlacementType string
	PNGOnly       bool
	// Sizes lists the accepted sizes for messages.
	Sizes   string
	accepts func(w, h int) bool
}

// universal is the 16:9 image that fits both creatives.
func universal(w, h int) bool { return w == 5244 && h == 2950 }

// Creatives are the creative placements store manages. Sizes from
// https://developer.apple.com/help/app-store-connect/reference/app-information/creative-assets-specifications
// (retrieved 2026-12-07).
var Creatives = []Creative{
	{Name: "header", PlacementType: "PRODUCT_PAGE_HEADER_ASSET", PNGOnly: true, Sizes: "3840x1646, or 5244x2950 (universal)",
		accepts: func(w, h int) bool { return w == 3840 && h == 1646 || universal(w, h) }},
	{Name: "search", PlacementType: "APP_STORE_SEARCH_RESULTS_ASSET", Sizes: "3:2 from 1920x1280 to 3840x2560, or 5244x2950 (universal, PNG)",
		accepts: func(w, h int) bool { return w*2 == h*3 && w >= 1920 && w <= 3840 || universal(w, h) }},
}

// CreativeByName returns the creative named name ("header", "search").
func CreativeByName(name string) (Creative, bool) {
	for _, c := range Creatives {
		if c.Name == name {
			return c, true
		}
	}
	return Creative{}, false
}

// CreativeNames returns the names of the creatives, in table order.
func CreativeNames() []string {
	names := make([]string, len(Creatives))
	for i, c := range Creatives {
		names[i] = c.Name
	}
	return names
}

// ValidateAppleAssetImage checks what every image of the asset library must
// be: PNG or JPEG without an alpha channel.
func ValidateAppleAssetImage(path string) error {
	_, err := inspectAssetImage(path, false)
	return err
}

func inspectAssetImage(path string, pngOnly bool) (ImageInfo, error) {
	// the extension stays in the library file name (see apple.storedAssetName)
	if !isImageFile(filepath.Base(path)) {
		return ImageInfo{}, clierr.Filef(path, "needs a .png, .jpg or .jpeg extension")
	}
	info, err := Inspect(path)
	if err != nil {
		return info, err
	}
	if err := checkFormat(path, info, pngOnly); err != nil {
		return info, err
	}
	if info.HasAlpha {
		return info, clierr.Filef(path, "has an alpha channel, App Store Connect rejects it")
	}
	return info, nil
}

// ValidateAppleCreative checks format, alpha channel and pixel size of a
// creative asset file for c.
func ValidateAppleCreative(path string, c Creative) error {
	info, err := inspectAssetImage(path, c.PNGOnly)
	if err != nil {
		return err
	}
	// The universal size is PNG only, also for search results.
	if universal(info.Width, info.Height) && info.Format != "png" {
		return clierr.Filef(path, "must be a PNG")
	}
	if !c.accepts(info.Width, info.Height) {
		return clierr.Filef(path, "%dx%d is not a %s size (accepted: %s)", info.Width, info.Height, c.Name, c.Sizes)
	}
	return nil
}

// ScanAppleCreatives returns locale -> creative name -> file from the files
// <dir>/<locale>/<creative name>.<png|jpg|jpeg>. Another image file or a
// folder in a locale folder, and two files for one creative, go to c; the
// error is only for unreadable directories. A missing dir yields none.
func ScanAppleCreatives(dir string, c *clierr.Collector) (map[string]map[string]string, error) {
	out := map[string]map[string]string{}
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return out, nil
	}
	if err != nil {
		return nil, clierr.New("%v", err)
	}
	names := CreativeNames()
	for _, e := range entries {
		if !e.IsDir() || !metadata.IsLocale(e.Name()) {
			continue
		}
		locDir := filepath.Join(dir, e.Name())
		subs, err := os.ReadDir(locDir)
		if err != nil {
			return nil, clierr.New("%v", err)
		}
		for _, s := range subs {
			if s.IsDir() && !strings.HasPrefix(s.Name(), ".") {
				c.Add(clierr.New("%s: unknown folder %q (creatives are files: %s)", filepath.Join(locDir, s.Name()), s.Name(), strings.Join(names, ", ")))
			}
		}
		files, err := imageFiles(locDir)
		if err != nil {
			return nil, err
		}
		found := map[string]string{}
		for _, p := range files {
			cr, ok := CreativeByName(strings.TrimSuffix(filepath.Base(p), filepath.Ext(p)))
			if !ok {
				c.Add(clierr.Filef(p, "unknown creative file (use %s)", strings.Join(names, ", ")))
				continue
			}
			if prev, dup := found[cr.Name]; dup {
				c.Add(clierr.Filef(p, "a second %s file next to %s", cr.Name, filepath.Base(prev)))
				continue
			}
			found[cr.Name] = p
		}
		if len(found) > 0 {
			out[e.Name()] = found
		}
	}
	return out, nil
}
