package apple

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/nikeee/store-cli/internal/clierr"
	"github.com/nikeee/store-cli/internal/media"
	"github.com/nikeee/store-cli/internal/metadata"
)

// The parts of a push (values of PushOptions.Only).
const (
	partTexts       = "texts"
	partScreenshots = "screenshots"
	partCreatives   = "creatives"
	partReview      = "review"
)

// PushParts are the valid values of PushOptions.Only.
var PushParts = []string{partTexts, partScreenshots, partCreatives, partReview}

// nameFile is the metadata file of the app name, which cannot be cleared.
const nameFile = "name.txt"

// PushOptions selects what Push makes App Store Connect match.
type PushOptions struct {
	Dir            string   // metadata directory (fastlane layout)
	ScreenshotsDir string   // "" means <Dir>/../screenshots
	CreativesDir   string   // header and search results images; "" means <Dir>/../creatives
	Version        string   // "" means the one editable version of Platform
	Platform       string   // --platform value: ios, macos, tvos or visionos
	Only           []string // parts to push (PushParts); empty means all
	DryRun         bool
}

// screenshotsRoot is the screenshots directory given, else <dir>/../screenshots.
func screenshotsRoot(dir, given string) string {
	return siblingDir(dir, given, "screenshots")
}

// siblingDir is given, else <dir>/../<name>.
func siblingDir(dir, given, name string) string {
	if given != "" {
		return given
	}
	return filepath.Join(dir, "..", name)
}

// PushInput is a metadata directory and its screenshots, read and validated
// by ReadPushDir. Parts that are not pushed are empty.
type PushInput struct {
	opts    PushOptions
	locales map[string]metadata.Texts
	review  metadata.Texts
	shots   map[string]map[string][]string // locale -> device alias -> files
	// creatives is locale -> creative name -> file (header.png, search.png)
	creatives map[string]map[string]string
}

// ReadPushDir reads the directories of o and checks every text and image that
// is pushed. It works offline, so every problem shows before any API call.
func ReadPushDir(o PushOptions) (*PushInput, error) {
	var c clierr.Collector
	in, err := readPushDir(o, &c)
	if err != nil {
		return nil, err
	}
	in.validate(&c)
	if err := c.Err(); err != nil {
		return nil, err
	}
	return in, nil
}

// readPushDir reads the directories of o. Screenshots that cannot be used go
// to c; the error is for what stops reading.
func readPushDir(o PushOptions, c *clierr.Collector) (*PushInput, error) {
	for _, p := range o.Only {
		if !slices.Contains(PushParts, p) {
			return nil, clierr.Usagef("invalid --only %q (use %s)", p, strings.Join(PushParts, ", "))
		}
	}
	if fi, err := os.Stat(o.Dir); err != nil || !fi.IsDir() {
		return nil, clierr.New("metadata directory %s not found", o.Dir)
	}
	in := &PushInput{opts: o}
	locales, review, err := metadata.ReadAppleTexts(o.Dir)
	if err != nil {
		return nil, err
	}
	if in.pushes(partTexts) {
		in.locales = locales
	}
	if in.pushes(partReview) {
		in.review = review
	}
	if in.pushes(partScreenshots) {
		// A missing screenshots directory means no screenshots.
		if in.shots, err = media.ScanAppleScreenshots(screenshotsRoot(o.Dir, o.ScreenshotsDir), o.Platform, c); err != nil {
			return nil, err
		}
	}
	if in.pushes(partCreatives) {
		// A missing creatives directory means no header and search results images.
		if in.creatives, err = media.ScanAppleCreatives(siblingDir(o.Dir, o.CreativesDir, "creatives"), c); err != nil {
			return nil, err
		}
	}
	return in, nil
}

func (in *PushInput) pushes(part string) bool {
	return len(in.opts.Only) == 0 || slices.Contains(in.opts.Only, part)
}

// validate adds to c the problems of the texts (lengths and values) and of
// the screenshots and creatives (format, alpha channel, size and count).
func (in *PushInput) validate(c *clierr.Collector) {
	name, ok := metadata.FieldByFile(metadata.AppleFields, nameFile)
	if !ok {
		c.Add(clierr.New("internal error: no name field"))
		return
	}
	for _, l := range slices.Sorted(maps.Keys(in.locales)) {
		t := in.locales[l]
		dir := filepath.Join(in.opts.Dir, l)
		c.Add(metadata.ValidateLocaleTexts(l, dir, metadata.AppleFields, t))
		// App Store Connect requires a name, so it cannot be cleared.
		if v, ok := t[name.API]; ok && v == "" {
			c.Add(clierr.At(l+"/"+name.File, clierr.Issue{File: filepath.Join(dir, name.File), Message: "must not be empty, App Store Connect requires a name"}))
		}
	}
	c.Add(metadata.ValidateLocaleTexts(metadata.ReviewDir, filepath.Join(in.opts.Dir, metadata.ReviewDir), metadata.AppleReviewFields, in.review))
	for _, l := range slices.Sorted(maps.Keys(in.shots)) {
		for _, d := range media.Devices {
			if paths, ok := in.shots[l][d.Alias]; ok {
				c.Add(CheckScreenshotFiles(d, paths))
			}
		}
	}
	for _, l := range slices.Sorted(maps.Keys(in.creatives)) {
		for _, cr := range media.Creatives {
			if p, ok := in.creatives[l][cr.Name]; ok {
				c.Add(media.ValidateAppleCreative(p, cr))
			}
		}
	}
}

// PushPlan is a computed push: the plan to show and what ApplyPush sends.
type PushPlan struct {
	// Plan lists the changes in the order ApplyPush sends them, secrets masked.
	Plan metadata.Plan

	app       App
	version   Version
	texts     []metadata.Change // app info level of every locale, then version level
	review    []metadata.Change
	shots     []shotSync
	creatives []creativeSync
	lib       *library // read once for planning and applying the creatives
}

// creativeSync is a header or search results placement that ApplyPush sets.
type creativeSync struct {
	change   metadata.Change
	creative media.Creative
	want     wanted
}

// shotSync is a screenshot set that ApplyPush replaces with paths.
type shotSync struct {
	change metadata.Change
	device media.Device
	paths  []string
}

// PlanPush resolves the target version (PushOptions.Version, else the one
// editable version) and compares the input with it: the texts per locale and
// level, the App Review information, the screenshots per locale and device
// and the header and search results per locale. It only reads. Unchanged
// values are not part of the plan.
func (s *Service) PlanPush(ctx context.Context, app App, in *PushInput) (*PushPlan, error) {
	v, err := s.pushVersion(ctx, app, in.opts)
	if err != nil {
		return nil, err
	}
	p := &PushPlan{app: app, version: v, lib: &library{app: app, platform: v.Platform}}
	if p.texts, err = s.planTexts(ctx, app, v, in.locales); err != nil {
		return nil, err
	}
	if p.review, err = s.planReview(ctx, v, in.review); err != nil {
		return nil, err
	}
	if p.shots, err = s.planScreenshots(ctx, v, in.shots, p.texts); err != nil {
		return nil, err
	}
	if p.creatives, err = s.planCreatives(ctx, p.lib, v, in.creatives, p.texts); err != nil {
		return nil, err
	}
	changes := append([]metadata.Change{}, p.texts...)
	changes = append(changes, p.review...)
	for _, sh := range p.shots {
		changes = append(changes, sh.change)
	}
	for _, cs := range p.creatives {
		changes = append(changes, cs.change)
	}
	p.Plan = metadata.Plan{Changes: metadata.MaskSecrets(metadata.AppleReviewFields, changes)}
	return p, nil
}

// pushVersion returns the version named in o, else the one editable version.
func (s *Service) pushVersion(ctx context.Context, app App, o PushOptions) (Version, error) {
	if o.Version == "" {
		return s.EditableVersion(ctx, app, o.Platform)
	}
	v, ok, err := s.FindVersion(ctx, app, o.Version, o.Platform)
	if err != nil {
		return Version{}, err
	}
	if !ok {
		e := clierr.New("version %s not found", o.Version)
		e.Hint = "store apple version create " + o.Version
		return Version{}, e
	}
	return v, nil
}

// planTexts diffs the local texts with the listing of v: the app info level
// of every locale first, then the version level, as ApplyTextChanges sends
// them. A locale missing on the store is created. What's New is left out
// with a warning while the app has never been released (Apple rejects it).
func (s *Service) planTexts(ctx context.Context, app App, v Version, local map[string]metadata.Texts) ([]metadata.Change, error) {
	if len(local) == 0 {
		return nil, nil
	}
	info, version, err := s.listingLevels(ctx, app, v)
	if err != nil {
		return nil, err
	}
	locales := slices.Sorted(maps.Keys(local))
	var changes []metadata.Change
	for _, level := range []metadata.Level{metadata.LevelAppInfo, metadata.LevelVersion} {
		remote := info
		if level == metadata.LevelVersion {
			remote = version
		}
		for _, l := range locales {
			changes = append(changes, metadata.DiffTexts(level, l, metadata.AppleFields, local[l], trimmed(remote[l]))...)
		}
	}
	if changes, err = s.dropWhatsNewBeforeRelease(ctx, app, v, changes); err != nil {
		return nil, err
	}
	// App info texts change only while the app info is editable; checked here
	// so that a dry run reports it too.
	if slices.ContainsFunc(changes, func(c metadata.Change) bool { return c.Scope == string(metadata.LevelAppInfo) }) {
		if _, err := s.EditableAppInfo(ctx, app); err != nil {
			return nil, err
		}
	}
	return changes, nil
}

// dropWhatsNewBeforeRelease removes the What's New changes, with a warning,
// when app has never had a released version on the platform of v; App Store
// Connect accepts the field only after the first release (as in submit).
func (s *Service) dropWhatsNewBeforeRelease(ctx context.Context, app App, v Version, changes []metadata.Change) ([]metadata.Change, error) {
	f, ok := metadata.FieldByFile(metadata.AppleFields, releaseNotesFile)
	if !ok {
		return nil, clierr.New("internal error: no release notes field")
	}
	isWhatsNew := func(c metadata.Change) bool { return c.Field == f.API }
	if !slices.ContainsFunc(changes, isWhatsNew) {
		return changes, nil
	}
	released, err := s.HasReleasedVersion(ctx, app, v.Platform)
	if err != nil || released {
		return changes, err
	}
	s.report.Warnf("skipping What's New: App Store Connect accepts it only after the first release")
	return slices.DeleteFunc(changes, isWhatsNew), nil
}

// trimmed returns t with every value trimmed like a value read from a file,
// so that a remote value with trailing whitespace equals its pulled file; nil
// (no such localization) stays nil.
func trimmed(t metadata.Texts) metadata.Texts {
	if t == nil {
		return nil
	}
	out := make(metadata.Texts, len(t))
	for k, v := range t {
		out[k] = metadata.TrimValue(v)
	}
	return out
}

// planReview diffs the local App Review texts with those of v. An empty
// demo_required.txt means "no change", and on a version without review
// information an empty file has nothing to clear.
func (s *Service) planReview(ctx context.Context, v Version, local metadata.Texts) ([]metadata.Change, error) {
	if len(local) == 0 {
		return nil, nil
	}
	remote, err := s.ReviewTexts(ctx, v)
	if err != nil {
		return nil, err
	}
	remote = trimmed(remote)
	local = maps.Clone(local)
	maps.DeleteFunc(local, func(api, val string) bool { return reviewNoOp(api, val, remote != nil) })
	return metadata.DiffTexts(metadata.LevelReview, "", metadata.AppleReviewFields, local, remote), nil
}

// planScreenshots compares the local screenshots per locale and device with
// the sets of v. A locale without a version localization needs a version
// text change that creates it; its sets are created.
func (s *Service) planScreenshots(ctx context.Context, v Version, local map[string]map[string][]string, texts []metadata.Change) ([]shotSync, error) {
	if len(local) == 0 {
		return nil, nil
	}
	ids, err := s.VersionLocalizationIDs(ctx, v)
	if err != nil {
		return nil, err
	}
	var out []shotSync
	for _, l := range slices.Sorted(maps.Keys(local)) {
		id, exists := ids[l]
		createdByTexts := slices.ContainsFunc(texts, func(c metadata.Change) bool {
			return c.Scope == string(metadata.LevelVersion) && c.Locale == l
		})
		if !exists && !createdByTexts {
			return nil, noLocalization(v, l)
		}
		for _, d := range media.Devices {
			paths, ok := local[l][d.Alias]
			if !ok {
				continue
			}
			change := metadata.Change{Action: metadata.ActionCreate, Scope: screenshotsScope, Locale: l, Field: d.Alias,
				Old: screenshotMedia.count(0), New: screenshotMedia.count(len(paths))}
			if exists {
				if change, err = s.SyncScreenshots(ctx, id, l, d, paths, true); err != nil {
					return nil, err
				}
			}
			if change.Action != metadata.ActionSkip {
				out = append(out, shotSync{change: change, device: d, paths: paths})
			}
		}
	}
	return out, nil
}

// planCreatives compares the local header and search results files per
// locale with the placements of v, like planScreenshots.
func (s *Service) planCreatives(ctx context.Context, lib *library, v Version, local map[string]map[string]string, texts []metadata.Change) ([]creativeSync, error) {
	if len(local) == 0 {
		return nil, nil
	}
	ids, err := s.VersionLocalizationIDs(ctx, v)
	if err != nil {
		return nil, err
	}
	var out []creativeSync
	for _, l := range slices.Sorted(maps.Keys(local)) {
		id, exists := ids[l]
		createdByTexts := slices.ContainsFunc(texts, func(c metadata.Change) bool {
			return c.Scope == string(metadata.LevelVersion) && c.Locale == l
		})
		if !exists && !createdByTexts {
			return nil, noLocalization(v, l)
		}
		for _, cr := range media.Creatives {
			path, ok := local[l][cr.Name]
			if !ok {
				continue
			}
			// validated by ReadPushDir
			w, err := wantedFile(path)
			if err != nil {
				return nil, err
			}
			change := metadata.Change{Action: metadata.ActionCreate, Scope: placementsScope, Locale: l, Field: cr.Name, New: w.name}
			if exists {
				if change, err = s.syncPlacement(ctx, lib, id, l, cr, w, defaultAssetTimeout, true); err != nil {
					return nil, err
				}
			}
			if change.Action != metadata.ActionSkip {
				out = append(out, creativeSync{change: change, creative: cr, want: w})
			}
		}
	}
	return out, nil
}

// changeKey identifies a change within a plan.
type changeKey struct{ scope, locale, field string }

func keyOf(c metadata.Change) changeKey { return changeKey{c.Scope, c.Locale, c.Field} }

// ApplyPush sends the changes of p in this order: app info texts, version
// texts, App Review information, screenshots, header and search results. It
// returns the plan with the action of every applied change and skip for the
// others. On an error it stops; the error says how many changes were
// applied. A screenshot set or placement that was changed before the error
// keeps its action and is reported incomplete.
func (s *Service) ApplyPush(ctx context.Context, p *PushPlan) (metadata.Plan, error) {
	applied, incomplete, err := s.applyPush(ctx, p)
	done := map[changeKey]bool{}
	for _, c := range applied {
		done[keyOf(c)] = true
	}
	out := metadata.Plan{Changes: make([]metadata.Change, len(p.Plan.Changes))}
	n := 0
	for i, c := range p.Plan.Changes {
		switch {
		case done[keyOf(c)]:
			n++
		case incomplete != nil && keyOf(c) == keyOf(*incomplete):
		default:
			c.Action = metadata.ActionSkip
		}
		out.Changes[i] = c
	}
	if err == nil {
		return out, nil
	}
	if incomplete != nil {
		return out, fmt.Errorf("applied %d of %d changes, 1 incomplete: %w", n, len(out.Changes), err)
	}
	return out, fmt.Errorf("applied %d of %d changes: %w", n, len(out.Changes), err)
}

// applyPush returns the changes applied, also on error, and the screenshot or
// placement change that was started but not finished (nil if none).
func (s *Service) applyPush(ctx context.Context, p *PushPlan) (applied []metadata.Change, incomplete *metadata.Change, err error) {
	if len(p.texts) > 0 {
		a, err := s.ApplyTextChanges(ctx, p.app, p.version, p.texts)
		applied = append(applied, a...)
		if err != nil {
			return applied, nil, err
		}
	}
	if len(p.review) > 0 {
		a, err := s.ApplyReviewChanges(ctx, p.version, p.review)
		if err != nil {
			return applied, nil, err
		}
		applied = append(applied, a...)
	}
	if len(p.shots) == 0 && len(p.creatives) == 0 {
		return applied, nil, nil
	}
	// Read again: the texts may have created localizations.
	ids, err := s.VersionLocalizationIDs(ctx, p.version)
	if err != nil {
		return applied, nil, err
	}
	for _, sh := range p.shots {
		c := sh.change
		id, ok := ids[c.Locale]
		if !ok {
			return applied, nil, noLocalization(p.version, c.Locale)
		}
		if _, err := s.SyncScreenshots(ctx, id, c.Locale, sh.device, sh.paths, false); err != nil {
			if errors.As(err, new(setChangedError)) {
				return applied, &c, fmt.Errorf("%s %s %s: set incomplete, run push again: %w", c.Scope, c.Locale, c.Field, err)
			}
			return applied, nil, err
		}
		applied = append(applied, c)
	}
	for _, cs := range p.creatives {
		c := cs.change
		id, ok := ids[c.Locale]
		if !ok {
			return applied, nil, noLocalization(p.version, c.Locale)
		}
		if _, err := s.syncPlacement(ctx, p.lib, id, c.Locale, cs.creative, cs.want, defaultAssetTimeout, false); err != nil {
			if errors.As(err, new(setChangedError)) {
				return applied, &c, err
			}
			return applied, nil, err
		}
		applied = append(applied, c)
	}
	return applied, nil, nil
}

// Push makes App Store Connect match the metadata directory of o: it reads
// and checks the directory (ReadPushDir), computes the plan (PlanPush) and,
// unless o.DryRun, applies it (ApplyPush). The plan has secrets masked.
func (s *Service) Push(ctx context.Context, app App, o PushOptions) (metadata.Plan, error) {
	in, err := ReadPushDir(o)
	if err != nil {
		return metadata.Plan{}, err
	}
	p, err := s.PlanPush(ctx, app, in)
	if err != nil {
		return metadata.Plan{}, err
	}
	if o.DryRun {
		return p.Plan, nil
	}
	return s.ApplyPush(ctx, p)
}

// PullResult is the result of Pull.
type PullResult struct {
	Locales []string `json:"locales"`
	Files   int      `json:"files"`
}

// Pull writes the texts of every locale of v and its App Review information
// into the metadata directory dir. Secret fields (the demo password) are
// never written. It overwrites the files it writes and leaves all others
// alone; everything is read before the first file is written.
func (s *Service) Pull(ctx context.Context, app App, v Version, dir string) (PullResult, error) {
	listing, err := s.ListingTexts(ctx, app, v)
	if err != nil {
		return PullResult{}, err
	}
	review, err := s.ReviewTexts(ctx, v)
	if err != nil {
		return PullResult{}, err
	}
	res := PullResult{Locales: []string{}}
	for _, l := range slices.Sorted(maps.Keys(listing)) {
		// The locale becomes a folder name: never one like "../x".
		if !metadata.IsLocale(l) {
			s.report.Warnf("skipping store locale %q: not a locale name", l)
			continue
		}
		res.Locales = append(res.Locales, l)
	}
	write := func(sub string, fields []metadata.Field, t metadata.Texts) error {
		written, err := metadata.WriteTexts(filepath.Join(dir, sub), fields, t)
		res.Files += len(written)
		return err
	}
	// A field the store has no value for is written empty, so a value cleared
	// in the store does not come back with the next push. The name is never
	// empty: without one there is no app info localization to mirror.
	clearable := slices.DeleteFunc(slices.Clone(metadata.AppleFields), func(f metadata.Field) bool { return f.File == nameFile })
	for _, l := range res.Locales {
		if err := write(l, metadata.AppleFields, withEmpty(clearable, listing[l])); err != nil {
			return res, err
		}
	}
	// Without review information on v the files are left alone.
	if review != nil {
		public := slices.DeleteFunc(slices.Clone(metadata.AppleReviewFields), func(f metadata.Field) bool { return f.Secret })
		if err := write(metadata.ReviewDir, public, withEmpty(public, review)); err != nil {
			return res, err
		}
	}
	return res, nil
}

// withEmpty returns a copy of t with "" for every field of fields it lacks.
func withEmpty(fields []metadata.Field, t metadata.Texts) metadata.Texts {
	out := maps.Clone(t)
	if out == nil {
		out = metadata.Texts{}
	}
	for _, f := range fields {
		if _, ok := out[f.API]; !ok {
			out[f.API] = ""
		}
	}
	return out
}

// Init scaffolds a metadata directory offline: per locale one empty file per
// AppleFields row, review_information/ with its files and
// <screenshotsDir>/<locale>/ (screenshotsDir "" means <dir>/../screenshots).
// Existing files and folders are left alone and reported in Existing. A
// locale that is not a locale folder name is a usage error; nothing is written
// then.
func Init(dir, screenshotsDir string, locales []string) (metadata.InitResult, error) {
	for _, l := range locales {
		if !metadata.IsLocale(l) {
			return metadata.InitResult{Created: []string{}, Existing: []string{}},
				clierr.Usagef("invalid --locale %q (use a locale like en-US, de-DE or zh-Hans)", l)
		}
	}
	res, err := metadata.Scaffold(dir, metadata.AppleFields, locales)
	if err != nil {
		return res, err
	}
	r, err := metadata.ScaffoldDir(filepath.Join(dir, metadata.ReviewDir), metadata.AppleReviewFields)
	res.Merge(r)
	if err != nil {
		return res, err
	}
	shots := screenshotsRoot(dir, screenshotsDir)
	if err := os.MkdirAll(shots, 0o755); err != nil {
		return res, clierr.New("%v", err)
	}
	for _, l := range locales {
		p := filepath.Join(shots, l)
		switch err := os.Mkdir(p, 0o755); {
		case errors.Is(err, fs.ErrExist):
			res.Existing = append(res.Existing, p)
		case err != nil:
			return res, clierr.New("%v", err)
		default:
			res.Created = append(res.Created, p)
		}
	}
	return res, nil
}
