package apple

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"regexp"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/nikeee/store-cli/internal/apple/asc"
	"github.com/nikeee/store-cli/internal/apple/ascclient"
	"github.com/nikeee/store-cli/internal/clierr"
	"github.com/nikeee/store-cli/internal/media"
	"github.com/nikeee/store-cli/internal/metadata"
	"github.com/nikeee/store-cli/internal/output"
)

// assetsScope is the metadata.Change scope of asset library changes.
const assetsScope = "assets"

// LibraryAsset is a creative image in the asset library of the app.
// Checksum is the MD5 that store put into FileName on upload ("" for an image
// uploaded another way): library images have no checksum attribute, so this
// is how a local file finds its asset again. State is the library state, e.g.
// PREPARE_FOR_SUBMISSION or APPROVED.
type LibraryAsset struct {
	ID       string `json:"id"`
	FileName string `json:"fileName"`
	Checksum string `json:"checksum"`
	Width    int    `json:"width"`
	Height   int    `json:"height"`
	State    string `json:"state"`
	// specID is the spec Apple matched the image to; it decides the placements.
	specID   string
	category string
}

// LibraryAssets is the result of ListAssets and UploadAssets.
type LibraryAssets []LibraryAsset

// RenderText implements output.TextRenderer.
func (l LibraryAssets) RenderText(w io.Writer, s output.Styles) error {
	if len(l) == 0 {
		_, err := io.WriteString(w, s.Dim.Render("(none)")+"\n")
		return err
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "ID\tFILE\tSIZE\tSTATE")
	for _, a := range l {
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%dx%d\t%s\n", a.ID, a.FileName, a.Width, a.Height, a.State)
	}
	return tw.Flush()
}

// AssetDeleted is the result of deleting one asset. Action is delete, or skip
// when there was no such asset.
type AssetDeleted struct {
	ID     string          `json:"id"`
	Action metadata.Action `json:"action"`
}

// checksumRe finds the MD5 in a file name written by storedAssetName.
var checksumRe = regexp.MustCompile(`-([0-9a-f]{32})\.[^.]+$`)

// storedAssetName is the file name an upload of path with MD5 sum gets in the
// library: <stem>-<md5>.<ext>. fileName cannot be changed later (unlike
// referenceName, which App Store Connect lets users rename), so it is a
// stable place for the checksum.
func storedAssetName(path, sum string) string {
	base := filepath.Base(path)
	ext := filepath.Ext(base)
	return strings.TrimSuffix(base, ext) + "-" + sum + ext
}

// checksumOf returns the MD5 storedAssetName put into fileName, else "".
func checksumOf(fileName string) string {
	if m := checksumRe.FindStringSubmatch(fileName); m != nil {
		return m[1]
	}
	return ""
}

func assetFromAPI(im asc.AppAssetLibraryImage) LibraryAsset {
	a := LibraryAsset{ID: im.ID}
	if at := im.Attributes; at != nil {
		a.FileName = deref(at.FileName)
		a.Checksum = checksumOf(a.FileName)
		a.State = string(deref(at.State))
		a.specID = deref(at.SpecID)
		a.category = string(deref(at.Category))
		if at.ImageAsset != nil {
			a.Width, a.Height = deref(at.ImageAsset.Width), deref(at.ImageAsset.Height)
		}
	}
	return a
}

// unusable reports whether an asset cannot be shown: reserved but never
// uploaded, failed, rejected or archived. Such an asset is not reused.
func (a LibraryAsset) unusable() bool {
	switch asc.AppAssetLibraryAssetState(a.State) {
	case asc.AppAssetLibraryAssetStateAwaitingUpload, asc.AppAssetLibraryAssetStateFailed,
		asc.AppAssetLibraryAssetStateRejected, asc.AppAssetLibraryAssetStateArchived:
		return true
	}
	return false
}

// processing reports whether Apple still processes the uploaded asset.
func (a LibraryAsset) processing() bool {
	return a.State == string(asc.AppAssetLibraryAssetStateUploadComplete)
}

// findAsset returns the usable asset with MD5 sum, preferring one Apple has
// processed over one it still processes.
func findAsset(assets []LibraryAsset, sum string) (LibraryAsset, bool) {
	var busy LibraryAsset
	found := false
	for _, a := range assets {
		switch {
		case a.Checksum != sum || a.unusable():
		case !a.processing():
			return a, true
		case !found:
			busy, found = a, true
		}
	}
	return busy, found
}

// library is the asset library of an app as one command sees it: read on
// first use and kept, with the command's uploads added. refData is Apple's
// placement reference data, also read on first use.
type library struct {
	app App
	// platform is the --platform of the version placements are set on;
	// "" keeps the groups of every platform.
	platform string
	id       string
	assets   []LibraryAsset
	loaded   bool
	refData  []asc.AppAssetLibraryRefDatum
}

func (s *Service) loadLibrary(ctx context.Context, lib *library) error {
	if lib.loaded {
		return nil
	}
	id, err := s.assetLibraryID(ctx, lib.app)
	if err != nil {
		return err
	}
	if lib.assets, err = s.libraryAssets(ctx, id); err != nil {
		return err
	}
	lib.id, lib.loaded = id, true
	return nil
}

func (s *Service) assetLibraryID(ctx context.Context, app App) (string, error) {
	resp, err := s.client.AppsAssetLibraryGetToOneRelated(ctx, asc.AppsAssetLibraryGetToOneRelatedParams{ID: app.ID})
	if err != nil {
		return "", fmt.Errorf("get asset library: %w", err)
	}
	return resp.Data.ID, nil
}

// libraryAssets returns the creative images of the library.
func (s *Service) libraryAssets(ctx context.Context, libraryID string) ([]LibraryAsset, error) {
	first, err := s.client.AppAssetLibrariesImagesGetToManyRelated(ctx, asc.AppAssetLibrariesImagesGetToManyRelatedParams{
		ID: libraryID, FilterCategory: []string{string(asc.AppAssetLibraryAssetCategoryCreativeAssets)}, Limit: 200,
	})
	if err != nil {
		return nil, fmt.Errorf("list asset library: %w", err)
	}
	out := []LibraryAsset{}
	err = ascclient.Paginate(ctx, s.client, first, func(p *asc.AppAssetLibraryImagesResponse) *string {
		for _, im := range p.Data {
			out = append(out, assetFromAPI(im))
		}
		return p.Links.Next
	})
	return out, err
}

func (s *Service) getAsset(ctx context.Context, id string) (LibraryAsset, error) {
	resp, err := s.client.AppAssetLibraryImagesGetInstance(ctx, asc.AppAssetLibraryImagesGetInstanceParams{ID: id})
	if err != nil {
		return LibraryAsset{}, fmt.Errorf("get asset %s: %w", id, err)
	}
	return assetFromAPI(resp.Data), nil
}

// ListAssets returns the creative images in the asset library of app.
func (s *Service) ListAssets(ctx context.Context, app App) (LibraryAssets, error) {
	id, err := s.assetLibraryID(ctx, app)
	if err != nil {
		return nil, err
	}
	return s.libraryAssets(ctx, id)
}

// CheckAssetFiles validates the files locally (PNG or JPEG, no alpha).
func CheckAssetFiles(paths []string) error {
	if len(paths) == 0 {
		return clierr.Usagef("no asset files given")
	}
	var c clierr.Collector
	for _, p := range paths {
		c.Add(media.ValidateAppleAssetImage(p))
	}
	return c.Err()
}

// UploadAssets puts the files into the asset library of app as creative
// assets. A file whose content (MD5) is already there is not uploaded again;
// its asset is returned. The plan has create or skip per file. With dryRun
// it only reads and returns no assets. Files are validated before the first
// API call.
func (s *Service) UploadAssets(ctx context.Context, app App, paths []string, timeout time.Duration, dryRun bool) (LibraryAssets, metadata.Plan, error) {
	plan := metadata.Plan{Changes: []metadata.Change{}}
	if err := CheckAssetFiles(paths); err != nil {
		return LibraryAssets{}, plan, err
	}
	sums, err := media.MD5List(paths)
	if err != nil {
		return LibraryAssets{}, plan, err
	}
	lib := &library{app: app}
	if err := s.loadLibrary(ctx, lib); err != nil {
		return LibraryAssets{}, plan, err
	}
	planned := map[string]string{} // MD5 -> stored name of an earlier file
	for i, p := range paths {
		c := metadata.Change{Action: metadata.ActionCreate, Scope: assetsScope, Field: filepath.Base(p), New: storedAssetName(p, sums[i])}
		if a, ok := findAsset(lib.assets, sums[i]); ok {
			c.Action, c.Old, c.New = metadata.ActionSkip, a.FileName, a.FileName
		} else if name, ok := planned[sums[i]]; ok {
			c.Action, c.New = metadata.ActionSkip, name
		}
		planned[sums[i]] = c.New
		plan.Changes = append(plan.Changes, c)
	}
	out := LibraryAssets{}
	if dryRun {
		return out, plan, nil
	}
	for i, p := range paths {
		a, err := s.ensureAsset(ctx, lib, p, sums[i], timeout)
		if err != nil {
			return out, plan, err
		}
		out = append(out, a)
	}
	return out, plan, nil
}

// ensureAsset returns the library asset with the content of path (MD5 sum),
// ready to be placed: the one in lib, else a new upload, which is added to
// lib.
func (s *Service) ensureAsset(ctx context.Context, lib *library, path, sum string, timeout time.Duration) (LibraryAsset, error) {
	if err := s.loadLibrary(ctx, lib); err != nil {
		return LibraryAsset{}, err
	}
	if a, ok := findAsset(lib.assets, sum); ok {
		return s.readyAsset(ctx, a, timeout)
	}
	id, err := s.uploadAsset(ctx, libraryKind(storedAssetName(path, sum)), lib.id, path, timeout)
	if err != nil {
		if id != "" {
			s.dropUnfinished(ctx, id)
		}
		return LibraryAsset{}, err
	}
	a, err := s.getAsset(ctx, id)
	if err != nil {
		return LibraryAsset{}, err
	}
	lib.assets = append(lib.assets, a)
	return a, nil
}

// dropUnfinished deletes the reserved asset id after a failed upload, unless
// Apple still processes it (a later run waits for it then). It only warns on
// failure: the upload error is what counts.
func (s *Service) dropUnfinished(ctx context.Context, id string) {
	a, err := s.getAsset(ctx, id)
	if err == nil && a.processing() {
		return
	}
	if err == nil {
		err = s.client.AppAssetLibraryImagesDeleteInstance(ctx, asc.AppAssetLibraryImagesDeleteInstanceParams{ID: id})
	}
	if err != nil {
		s.report.Warnf("could not delete the unfinished asset %q: %v", id, err)
	}
}

// readyAsset returns a once Apple has processed it, waiting up to timeout
// while it is processing. An unusable asset is an error naming its state.
func (s *Service) readyAsset(ctx context.Context, a LibraryAsset, timeout time.Duration) (LibraryAsset, error) {
	if a.processing() {
		if err := s.waitForAsset(ctx, libraryKind(a.FileName), a.ID, a.FileName, s.now(), timeout); err != nil {
			return LibraryAsset{}, err
		}
		var err error
		if a, err = s.getAsset(ctx, a.ID); err != nil {
			return LibraryAsset{}, err
		}
	}
	if a.unusable() {
		return a, clierr.New("asset %s (%s) is %s and cannot be placed", a.ID, a.FileName, a.State)
	}
	return a, nil
}

// DeleteAssets deletes the creative assets with the given IDs from the
// library; another category is an error before anything is deleted. An ID
// that does not exist is a skip. With dryRun it only reads and returns the
// plan, no results. Apple refuses to delete an asset that still has
// placements (delete them first) or was submitted.
func (s *Service) DeleteAssets(ctx context.Context, ids []string, dryRun bool) ([]AssetDeleted, metadata.Plan, error) {
	plan := metadata.Plan{Changes: []metadata.Change{}}
	found := make([]bool, len(ids))
	for i, id := range ids {
		a, err := s.getAsset(ctx, id)
		var re *asc.ResponseError
		switch {
		case errors.As(err, &re) && re.StatusCode == http.StatusNotFound:
			plan.Changes = append(plan.Changes, metadata.Change{Action: metadata.ActionSkip, Scope: assetsScope, Field: id})
			continue
		case err != nil:
			return []AssetDeleted{}, plan, err
		case a.category != string(asc.AppAssetLibraryAssetCategoryCreativeAssets):
			return []AssetDeleted{}, plan, clierr.New("asset %s (%s) is in category %s, not a creative asset; delete screenshots and previews with their own commands", id, a.FileName, a.category)
		}
		found[i] = true
		plan.Changes = append(plan.Changes, metadata.Change{Action: metadata.ActionDelete, Scope: assetsScope, Field: id, Old: a.FileName})
	}
	out := []AssetDeleted{}
	if dryRun {
		return out, plan, nil
	}
	for i, id := range ids {
		if !found[i] {
			out = append(out, AssetDeleted{ID: id, Action: metadata.ActionSkip})
			continue
		}
		if err := s.client.AppAssetLibraryImagesDeleteInstance(ctx, asc.AppAssetLibraryImagesDeleteInstanceParams{ID: id}); err != nil {
			e := ascclient.MapError(fmt.Errorf("delete asset %s: %w", id, err))
			var ce *clierr.Error
			if errors.As(e, &ce) && ce.Code == "STATE_ERROR.ASSET_HAS_PLACEMENTS" {
				ce.Hint = "store apple placements delete <header|search> --locale <l>"
			}
			return out, plan, e
		}
		out = append(out, AssetDeleted{ID: id, Action: metadata.ActionDelete})
	}
	return out, plan, nil
}

// libraryKind is the assetKind of creative images in the asset library. The
// image is reserved as name (see storedAssetName). Library images have no
// checksum attribute, so the commit sends only uploaded: true. Their state is
// mapped to the assetDeliveryState words waitForAsset knows: not yet
// uploaded or processed passes through, unusable is FAILED, the rest
// (COMPLETE, PREPARE_FOR_SUBMISSION and later) is COMPLETE.
func libraryKind(name string) assetKind {
	return assetKind{
		name: "asset",
		reserve: func(ctx context.Context, c *ascclient.Client, libraryID, _ string, size int64) (assetReservation, error) {
			resp, err := c.AppAssetLibraryImagesCreateInstance(ctx, asc.AppAssetLibraryImageCreateRequest{
				Data: asc.AppAssetLibraryImageCreateRequestData{
					Type: asc.ResourceTypeAppAssetLibraryImages,
					Attributes: asc.AppAssetLibraryImageCreateRequestDataAttributes{
						Category: asc.AppAssetLibraryAssetCategoryCreativeAssets, FileName: name, FileSize: size,
					},
					Relationships: asc.AppAssetLibraryImageCreateRequestDataRelationships{
						AssetLibrary: asc.AppAssetLibraryImageCreateRequestDataRelationshipsAssetLibrary{
							Data: asc.ResourceIdentifier{Type: asc.ResourceTypeAppAssetLibraries, ID: libraryID},
						},
					},
				},
			})
			if err != nil {
				return assetReservation{}, err
			}
			res := assetReservation{ID: resp.Data.ID}
			if a := resp.Data.Attributes; a != nil {
				res.Ops = a.UploadOperations
			}
			return res, nil
		},
		commit: func(ctx context.Context, c *ascclient.Client, id, _ string) error {
			_, err := c.AppAssetLibraryImagesUpdateInstance(ctx, asc.AppAssetLibraryImagesUpdateInstanceParams{ID: id}, asc.AppAssetLibraryImageUpdateRequest{
				Data: asc.AppAssetLibraryImageUpdateRequestData{
					Type:       asc.ResourceTypeAppAssetLibraryImages,
					ID:         id,
					Attributes: &asc.AppAssetLibraryImageUpdateRequestDataAttributes{Uploaded: asc.Value(true)},
				},
			})
			return err
		},
		state: func(ctx context.Context, c *ascclient.Client, id string) (assetState, error) {
			resp, err := c.AppAssetLibraryImagesGetInstance(ctx, asc.AppAssetLibraryImagesGetInstanceParams{ID: id})
			if err != nil {
				return assetState{}, err
			}
			a := assetFromAPI(resp.Data)
			switch {
			case a.State == "", a.State == string(asc.AppAssetLibraryAssetStateAwaitingUpload), a.processing():
				return assetState{State: a.State}, nil
			case a.unusable():
				st := assetState{State: string(asc.AppMediaAssetStateStateFailed)}
				if at := resp.Data.Attributes; at != nil {
					for _, d := range at.StateDetails {
						st.Errors = append(st.Errors, asc.AppMediaStateError(d))
					}
				}
				return st, nil
			}
			return assetState{State: string(asc.AppMediaAssetStateStateComplete)}, nil
		},
	}
}
