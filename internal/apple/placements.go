package apple

import (
	"context"
	"fmt"
	"io"
	"slices"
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

// placementsScope is the metadata.Change scope of header and search results
// changes.
const placementsScope = "placements"

// CreativePlacement is one header or search results placement of a version
// localization: it shows the library asset AssetID in placement group Group.
// Placement is header or search; State is Apple's placement state.
type CreativePlacement struct {
	ID        string `json:"id"`
	Locale    string `json:"locale"`
	Placement string `json:"placement"`
	Group     string `json:"group"`
	State     string `json:"state"`
	AssetID   string `json:"assetId"`
	FileName  string `json:"fileName"`
	// specID and assetState are of the asset
	specID, assetState string
}

// CreativePlacements is the result of ListPlacements and SetPlacement.
type CreativePlacements []CreativePlacement

// RenderText implements output.TextRenderer.
func (l CreativePlacements) RenderText(w io.Writer, s output.Styles) error {
	if len(l) == 0 {
		_, err := io.WriteString(w, s.Dim.Render("(none)")+"\n")
		return err
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "LOCALE\tPLACEMENT\tFILE\tSTATE\tASSET")
	for _, p := range l {
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", p.Locale, p.Placement, p.FileName, p.State, p.AssetID)
	}
	return tw.Flush()
}

// PlacementsDeleted is the result of removing the header or search results
// asset of a locale. Action is delete, or skip when there was none.
type PlacementsDeleted struct {
	Locale    string          `json:"locale"`
	Placement string          `json:"placement"`
	Action    metadata.Action `json:"action"`
}

// CreativeByName returns the creative of a CLI name; an unknown one is a
// usage error.
func CreativeByName(name string) (media.Creative, error) {
	c, ok := media.CreativeByName(name)
	if !ok {
		return c, clierr.Usagef("unknown placement %q (use %s)", name, strings.Join(media.CreativeNames(), " or "))
	}
	return c, nil
}

// creativeName is the CLI name of an API placement type, else the type.
func creativeName(placementType string) string {
	for _, c := range media.Creatives {
		if c.PlacementType == placementType {
			return c.Name
		}
	}
	return placementType
}

// creativeTypes are the placement types of the creatives (all without
// only).
func creativeTypes(only *media.Creative) []string {
	var types []string
	for _, c := range media.Creatives {
		if only == nil || c.Name == only.Name {
			types = append(types, c.PlacementType)
		}
	}
	return types
}

// localizationPlacements returns the placements of the creatives on a version
// localization (all creatives without only), with their images.
func (s *Service) localizationPlacements(ctx context.Context, localizationID, locale string, only *media.Creative) ([]CreativePlacement, error) {
	types := creativeTypes(only)
	first, err := s.client.AppStoreVersionLocalizationsPlacementsGetToManyRelated(ctx, asc.AppStoreVersionLocalizationsPlacementsGetToManyRelatedParams{
		ID: localizationID, FilterPlacementType: types, Include: []string{"image"}, Limit: 50,
	})
	if err != nil {
		return nil, fmt.Errorf("list placements of %s: %w", locale, err)
	}
	var out []CreativePlacement
	images := map[string]LibraryAsset{}
	var decodeErr error
	err = ascclient.Paginate(ctx, s.client, first, func(p *asc.AppAssetLibraryPlacementsResponse) *string {
		for _, inc := range p.Included {
			if inc.Type != asc.ResourceTypeAppAssetLibraryImages {
				continue
			}
			var im asc.AppAssetLibraryImage
			if decodeErr = inc.Decode(&im); decodeErr != nil {
				return nil
			}
			images[im.ID] = assetFromAPI(im)
		}
		for _, d := range p.Data {
			cp := CreativePlacement{ID: d.ID, Locale: locale}
			typ := ""
			if a := d.Attributes; a != nil {
				typ = string(deref(a.PlacementType))
				cp.Placement = creativeName(typ)
				cp.Group = deref(a.PlacementGroup)
				cp.State = string(deref(a.State))
			}
			if r := d.Relationships; r != nil && r.Image != nil && r.Image.Data != nil {
				cp.AssetID = r.Image.Data.ID
			}
			// The filter is applied by Apple; checking again keeps another
			// type from ever being replaced.
			if slices.Contains(types, typ) {
				out = append(out, cp)
			}
		}
		return p.Links.Next
	})
	if decodeErr != nil {
		return nil, fmt.Errorf("decode image of %s placements: %w", locale, decodeErr)
	}
	for i := range out {
		im := images[out[i].AssetID]
		out[i].FileName, out[i].specID, out[i].assetState = im.FileName, im.specID, im.State
	}
	return out, err
}

// ListPlacements returns the header and search results placements of v, per
// locale (sorted), header first. locale "" means all locales.
func (s *Service) ListPlacements(ctx context.Context, v Version, locale string) (CreativePlacements, error) {
	ids, err := s.VersionLocalizationIDs(ctx, v)
	if err != nil {
		return nil, err
	}
	var locales []string
	if locale != "" {
		if _, ok := ids[locale]; !ok {
			return nil, noLocalization(v, locale)
		}
		locales = []string{locale}
	} else {
		for l := range ids {
			locales = append(locales, l)
		}
		slices.Sort(locales)
	}
	out := CreativePlacements{}
	for _, l := range locales {
		ps, err := s.localizationPlacements(ctx, ids[l], l, nil)
		if err != nil {
			return nil, err
		}
		slices.SortStableFunc(ps, func(a, b CreativePlacement) int { return strings.Compare(a.Placement, b.Placement) })
		out = append(out, ps...)
	}
	return out, nil
}

// PlacementSet is the input of SetPlacement: the creative of Locale shows the
// file Path (uploaded to the library unless its content is there) or the
// library asset AssetID; exactly one of them is set.
type PlacementSet struct {
	Locale   string
	Creative media.Creative
	Path     string
	AssetID  string
	// Timeout is the time an upload may take until Apple processed it.
	Timeout time.Duration
	DryRun  bool
}

// wanted is the asset a placement should show: a file by content (sum), or
// an asset already in the library.
type wanted struct {
	path, sum string
	asset     LibraryAsset // when not a file
	name      string       // for the plan
}

// shownBy reports whether p shows w; a failed placement or an unusable image
// shows nothing.
func (w wanted) shownBy(p CreativePlacement) bool {
	if p.State == string(asc.AppAssetLibraryPlacementStateFailed) || (LibraryAsset{State: p.assetState}).unusable() {
		return false
	}
	if w.path == "" {
		return p.AssetID == w.asset.ID
	}
	return checksumOf(p.FileName) == w.sum
}

// SetPlacement makes the creative of o.Locale in v show the wanted asset and
// returns the resulting placements (not read with DryRun) and the planned or
// applied change. The caller checks that o has exactly one of Path and
// AssetID, and the file with media.ValidateAppleCreative.
func (s *Service) SetPlacement(ctx context.Context, app App, v Version, o PlacementSet) (CreativePlacements, metadata.Change, error) {
	out := CreativePlacements{}
	var w wanted
	var err error
	if o.Path != "" {
		if w, err = wantedFile(o.Path); err != nil {
			return out, metadata.Change{}, err
		}
	}
	ids, err := s.VersionLocalizationIDs(ctx, v)
	if err != nil {
		return out, metadata.Change{}, err
	}
	locID, ok := ids[o.Locale]
	if !ok {
		return out, metadata.Change{}, noLocalization(v, o.Locale)
	}
	if o.AssetID != "" {
		a, err := s.getAsset(ctx, o.AssetID)
		if err != nil {
			return out, metadata.Change{}, err
		}
		// a dry run does not wait for processing
		if !o.DryRun || a.unusable() {
			if a, err = s.readyAsset(ctx, a, o.Timeout); err != nil {
				return out, metadata.Change{}, err
			}
		}
		w = wanted{asset: a, name: a.FileName}
	}
	lib := &library{app: app, platform: v.Platform}
	change, err := s.syncPlacement(ctx, lib, locID, o.Locale, o.Creative, w, o.Timeout, o.DryRun)
	if err != nil || o.DryRun {
		return out, change, err
	}
	ps, err := s.localizationPlacements(ctx, locID, o.Locale, &o.Creative)
	return append(out, ps...), change, err
}

// wantedFile returns the checked file path as the wanted asset.
func wantedFile(path string) (wanted, error) {
	sums, err := media.MD5List([]string{path})
	if err != nil {
		return wanted{}, err
	}
	return wanted{path: path, sum: sums[0], name: storedAssetName(path, sums[0])}, nil
}

// fileNames lists the distinct file names of placements.
func fileNames(ps []CreativePlacement) string {
	var names []string
	for _, p := range ps {
		if !slices.Contains(names, p.FileName) {
			names = append(names, p.FileName)
		}
	}
	return strings.Join(names, ", ")
}

// syncPlacement makes creative c of a version localization show w: one
// placement per placement group the asset's spec maps to (for lib.platform),
// none elsewhere. It skips when that holds. Otherwise it ensures the asset
// in the library and replaces group by group: placements cannot be changed,
// so a wrong one is deleted before its group gets the new one, and a failure
// leaves the other groups intact. An error after the first change is a
// setChangedError. With dryRun it only reads.
func (s *Service) syncPlacement(ctx context.Context, lib *library, localizationID, locale string, c media.Creative, w wanted, timeout time.Duration, dryRun bool) (metadata.Change, error) {
	change := metadata.Change{Scope: placementsScope, Locale: locale, Field: c.Name, New: w.name}
	remote, err := s.localizationPlacements(ctx, localizationID, locale, &c)
	if err != nil {
		return change, err
	}
	change.Old = fileNames(remote)
	// An asset given by ID must fit c, also in a dry run (a processing one
	// has no spec yet).
	asset := w.asset
	var groups []string
	if w.path == "" && !asset.processing() {
		if groups, err = s.placementGroups(ctx, lib, c, asset); err != nil {
			return change, err
		}
	}
	switch {
	case len(remote) == 0:
		change.Action = metadata.ActionCreate
	case slices.ContainsFunc(remote, func(p CreativePlacement) bool { return !w.shownBy(p) }):
		change.Action = metadata.ActionReplace
	default:
		// every placement shows the asset: done when they are its groups
		shown := LibraryAsset{ID: remote[0].AssetID, FileName: remote[0].FileName, specID: remote[0].specID}
		groups, err := s.placementGroups(ctx, lib, c, shown)
		if err != nil {
			return change, err
		}
		var have []string
		for _, p := range remote {
			have = append(have, p.Group)
		}
		if slices.Equal(slices.Sorted(slices.Values(have)), slices.Sorted(slices.Values(groups))) {
			change.Action = metadata.ActionSkip
			return change, nil
		}
		change.Action = metadata.ActionUpdate
	}
	if dryRun {
		return change, nil
	}

	if w.path != "" {
		if asset, err = s.ensureAsset(ctx, lib, w.path, w.sum, timeout); err != nil {
			return change, err
		}
	}
	if groups == nil {
		if groups, err = s.placementGroups(ctx, lib, c, asset); err != nil {
			return change, err
		}
	}
	changed := false
	fail := func(err error) error {
		if changed {
			return setChangedError{fmt.Errorf("%s %s of %s incomplete, run again: %w", placementsScope, c.Name, locale, err)}
		}
		return err
	}
	remove := func(p CreativePlacement) error {
		if err := s.client.AppAssetLibraryPlacementsDeleteInstance(ctx, asc.AppAssetLibraryPlacementsDeleteInstanceParams{ID: p.ID}); err != nil {
			return fail(fmt.Errorf("delete %s placement %s: %w", c.Name, p.ID, err))
		}
		changed = true
		return nil
	}
	for _, g := range groups {
		kept := false
		for _, p := range remote {
			if p.Group != g {
				continue
			}
			if p.AssetID == asset.ID && !kept {
				kept = true
				continue
			}
			if err := remove(p); err != nil {
				return change, err
			}
		}
		if kept {
			continue
		}
		if err := s.createPlacement(ctx, localizationID, c, g, asset.ID); err != nil {
			return change, fail(fmt.Errorf("create %s placement of %s: %w", c.Name, locale, err))
		}
		changed = true
	}
	for _, p := range remote {
		if !slices.Contains(groups, p.Group) {
			if err := remove(p); err != nil {
				return change, err
			}
		}
	}
	return change, nil
}

func (s *Service) createPlacement(ctx context.Context, localizationID string, c media.Creative, group, assetID string) error {
	attrs := &asc.AppAssetLibraryPlacementCreateRequestDataAttributes{PlacementType: asc.Value(asc.AppAssetLibraryPlacementType(c.PlacementType))}
	if group != "" {
		attrs.PlacementGroup = asc.Value(group)
	}
	_, err := s.client.AppAssetLibraryPlacementsCreateInstance(ctx, asc.AppAssetLibraryPlacementCreateRequest{
		Data: asc.AppAssetLibraryPlacementCreateRequestData{
			Type:       asc.ResourceTypeAppAssetLibraryPlacements,
			Attributes: attrs,
			Relationships: &asc.AppAssetLibraryPlacementCreateRequestDataRelationships{
				Image: &asc.AppAssetLibraryPlacementCreateRequestDataRelationshipsImage{
					Data: &asc.ResourceIdentifier{Type: asc.ResourceTypeAppAssetLibraryImages, ID: assetID},
				},
				AppStoreVersionLocalization: &asc.AppAssetLibraryPlacementCreateRequestDataRelationshipsAppStoreVersionLocalization{
					Data: &asc.ResourceIdentifier{Type: asc.ResourceTypeAppStoreVersionLocalizations, ID: localizationID},
				},
			},
		},
	})
	return err
}

// placementPlatforms are the placement platforms of a --platform value.
var placementPlatforms = map[string][]asc.AppAssetLibraryPlacementPlatform{
	"ios":      {asc.AppAssetLibraryPlacementPlatformIphoneAppStore, asc.AppAssetLibraryPlacementPlatformIpadAppStore},
	"macos":    {asc.AppAssetLibraryPlacementPlatformMacAppStore},
	"tvos":     {asc.AppAssetLibraryPlacementPlatformTvAppStore},
	"visionos": {asc.AppAssetLibraryPlacementPlatformVisionProAppStore},
}

// placementGroups returns the placement groups of creative c that accept
// asset a, from Apple's reference data (the group IDs are only published
// there), without the groups of platforms other than lib.platform. In 2026
// both creatives have the one group DEFAULT_PROFILE (platform ANY). "" stands
// for a mapping without a group. None is an error: the asset does not fit c.
func (s *Service) placementGroups(ctx context.Context, lib *library, c media.Creative, a LibraryAsset) ([]string, error) {
	if lib.refData == nil {
		first, err := s.client.AppAssetLibraryRefDataGetCollection(ctx, asc.AppAssetLibraryRefDataGetCollectionParams{FilterPlacementTypes: creativeTypes(nil)})
		if err != nil {
			return nil, fmt.Errorf("get asset library reference data: %w", err)
		}
		ref := []asc.AppAssetLibraryRefDatum{}
		err = ascclient.Paginate(ctx, s.client, first, func(p *asc.AppAssetLibraryRefDataResponse) *string {
			ref = append(ref, p.Data...)
			return p.Links.Next
		})
		if err != nil {
			return nil, fmt.Errorf("get asset library reference data: %w", err)
		}
		lib.refData = ref
	}
	// A group is kept when it has no profile entry or one for ANY or the
	// version's platform.
	listed, allowed := map[string]bool{}, map[string]bool{}
	for _, d := range lib.refData {
		for _, g := range deref(d.Attributes).PlacementProfileGroups {
			id, p := deref(g.PlacementProfileGroupID), deref(g.Platform)
			listed[id] = true
			if lib.platform == "" || p == asc.AppAssetLibraryPlacementPlatformAny || slices.Contains(placementPlatforms[lib.platform], p) {
				allowed[id] = true
			}
		}
	}
	var groups []string
	for _, d := range lib.refData {
		for _, pt := range deref(d.Attributes).PlacementTypes {
			if string(deref(pt.PlacementTypeID)) != c.PlacementType {
				continue
			}
			for _, m := range pt.SpecMappings {
				g := deref(m.PlacementGroupID)
				if slices.Contains(m.Specs, a.specID) && (!listed[g] || allowed[g]) && !slices.Contains(groups, g) {
					groups = append(groups, g)
				}
			}
		}
	}
	if len(groups) == 0 {
		return nil, clierr.New("asset %s (%s, spec %q) does not fit the %s placement", a.ID, a.FileName, a.specID, c.Name)
	}
	return groups, nil
}

// DeletePlacements removes the creative c of locale in v: its placements, not
// the assets, which stay in the library. A missing locale or placement is a
// skip. With dryRun it only reads.
func (s *Service) DeletePlacements(ctx context.Context, v Version, locale string, c media.Creative, dryRun bool) (PlacementsDeleted, metadata.Change, error) {
	res := PlacementsDeleted{Locale: locale, Placement: c.Name, Action: metadata.ActionSkip}
	change := metadata.Change{Action: metadata.ActionSkip, Scope: placementsScope, Locale: locale, Field: c.Name}
	ids, err := s.VersionLocalizationIDs(ctx, v)
	if err != nil {
		return res, change, err
	}
	locID, ok := ids[locale]
	if !ok {
		return res, change, nil
	}
	remote, err := s.localizationPlacements(ctx, locID, locale, &c)
	if err != nil || len(remote) == 0 {
		return res, change, err
	}
	change.Action, change.Old, res.Action = metadata.ActionDelete, fileNames(remote), metadata.ActionDelete
	if dryRun {
		return res, change, nil
	}
	for _, p := range remote {
		if err := s.client.AppAssetLibraryPlacementsDeleteInstance(ctx, asc.AppAssetLibraryPlacementsDeleteInstanceParams{ID: p.ID}); err != nil {
			return res, change, fmt.Errorf("delete %s placement %s: %w", c.Name, p.ID, err)
		}
	}
	return res, change, nil
}
