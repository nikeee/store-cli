package apple

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/nikeee/store-cli/internal/clierr"
	"github.com/nikeee/store-cli/internal/media"
	"github.com/nikeee/store-cli/internal/metadata"
	"github.com/nikeee/store-cli/internal/testutil/ascfake"
	"github.com/nikeee/store-cli/internal/testutil/pngfake"
)

var (
	headerCreative = func() media.Creative { c, _ := media.CreativeByName("header"); return c }()
	searchCreative = func() media.Creative { c, _ := media.CreativeByName("search"); return c }()
	iosVersion     = Version{ID: "v1", Version: "1.3.0", Platform: "ios"}
)

// libImage is an image of the fake asset library. polls are the states the
// next GETs of the image move it through, one per GET.
type libImage struct {
	id, fileName, state, specID, category string
	polls                                 []string
}

// libPlacement is a placement of the fake on localization loc; state ""
// means PARENT_PREPARE_FOR_SUBMISSION.
type libPlacement struct{ id, loc, typ, group, imageID, state string }

// libraryServer is a stateful fake of the asset library. Every collection is
// served one item per page, so every list follows links.next. Reference data:
// header group grp-header takes spec-header and spec-universal; spec-two maps
// to grp-iphone, grp-ipad and grp-mac (profile groups of the iPhone, iPad and
// Mac App Store); search group grp-search takes spec-search and
// spec-universal. grp-header and grp-search are platform ANY, like Apple's
// DEFAULT_PROFILE.
type libraryServer struct {
	*ascfake.Server
	mu         sync.Mutex
	images     []libImage
	placements []libPlacement
	nextID     int
	// processing is what an uploaded image goes through after the commit;
	// its spec becomes uploadedSpec.
	processing   []string
	uploadedSpec string
	// failCreateGroup answers POST placements of that group with 409.
	failCreateGroup string
	// hasPlacements answers DELETE images with ASSET_HAS_PLACEMENTS.
	hasPlacements bool
	// badInclude sends included images that do not decode.
	badInclude bool
}

func apiError(w http.ResponseWriter, status int, code, title string) {
	writeJSON(w, status, map[string]any{"errors": []any{map[string]any{"status": strconv.Itoa(status), "code": code, "title": title}}})
}

// page answers with the item at ?cursor= (default 0) and a links.next to the
// following one, keeping the other query parameters.
func (ls *libraryServer) page(w http.ResponseWriter, r *http.Request, items []any, included func(item any) []any) {
	i, _ := strconv.Atoi(r.URL.Query().Get("cursor"))
	links := map[string]any{"self": "x"}
	data, inc := []any{}, []any{}
	if i < len(items) {
		data = append(data, items[i])
		if included != nil {
			inc = included(items[i])
		}
	}
	if i+1 < len(items) {
		q := r.URL.Query()
		q.Set("cursor", strconv.Itoa(i+1))
		links["next"] = ls.URL + r.URL.Path + "?" + q.Encode()
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": data, "included": inc, "links": links})
}

func newLibraryServer(t *testing.T) *libraryServer {
	t.Helper()
	ls := &libraryServer{Server: ascfake.New(t), processing: []string{"UPLOAD_COMPLETE", "COMPLETE"}, uploadedSpec: "spec-header"}
	srv := ls.Server
	srv.Handle("GET", "/v1/appStoreVersions/{id}/appStoreVersionLocalizations", ascfake.JSON(http.StatusOK, "version_localizations.json"))
	srv.Handle("GET", "/v1/apps/{id}/assetLibrary", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"data": map[string]any{"type": "appAssetLibraries", "id": "lib-1"}, "links": map[string]any{"self": "x"}})
	})
	srv.Handle("GET", "/v1/appAssetLibraries/{id}/images", func(w http.ResponseWriter, r *http.Request) {
		ls.mu.Lock()
		defer ls.mu.Unlock()
		var items []any
		for _, im := range ls.images {
			items = append(items, imageJSON(im))
		}
		ls.page(w, r, items, nil)
	})
	srv.Handle("GET", "/v1/appAssetLibraryImages/{id}", func(w http.ResponseWriter, r *http.Request) {
		ls.mu.Lock()
		defer ls.mu.Unlock()
		for i, im := range ls.images {
			if im.id != r.PathValue("id") {
				continue
			}
			if len(im.polls) > 0 {
				im.state, im.polls = im.polls[0], im.polls[1:]
				if im.state != "UPLOAD_COMPLETE" && im.state != "FAILED" && im.specID == "" {
					im.specID = ls.uploadedSpec
				}
				ls.images[i] = im
			}
			writeJSON(w, http.StatusOK, map[string]any{"data": imageJSON(im), "links": map[string]any{"self": "x"}})
			return
		}
		apiError(w, http.StatusNotFound, "NOT_FOUND", "not found")
	})
	srv.Handle("POST", "/v1/appAssetLibraryImages", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Data struct {
				Attributes struct {
					FileName string `json:"fileName"`
					FileSize int    `json:"fileSize"`
				} `json:"attributes"`
			} `json:"data"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		ls.mu.Lock()
		ls.nextID++
		id := fmt.Sprintf("img-new-%d", ls.nextID)
		ls.images = append(ls.images, libImage{id: id, fileName: req.Data.Attributes.FileName, state: "AWAITING_UPLOAD"})
		ls.mu.Unlock()
		writeJSON(w, http.StatusCreated, map[string]any{"data": map[string]any{"type": "appAssetLibraryImages", "id": id,
			"attributes": map[string]any{"state": "AWAITING_UPLOAD", "fileName": req.Data.Attributes.FileName,
				"uploadOperations": []any{map[string]any{"method": "PUT", "url": srv.UploadURL(id), "offset": 0, "length": req.Data.Attributes.FileSize}}}},
			"links": map[string]any{"self": "x"}})
	})
	srv.Handle("PATCH", "/v1/appAssetLibraryImages/{id}", func(w http.ResponseWriter, r *http.Request) {
		ls.mu.Lock()
		defer ls.mu.Unlock()
		for i, im := range ls.images {
			if im.id == r.PathValue("id") {
				ls.images[i].state, ls.images[i].polls = "UPLOAD_COMPLETE", slices.Clone(ls.processing)
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"data": map[string]any{"type": "appAssetLibraryImages", "id": r.PathValue("id")}, "links": map[string]any{"self": "x"}})
	})
	srv.Handle("DELETE", "/v1/appAssetLibraryImages/{id}", func(w http.ResponseWriter, _ *http.Request) {
		if ls.hasPlacements {
			apiError(w, http.StatusConflict, "STATE_ERROR.ASSET_HAS_PLACEMENTS", "The asset has placements.")
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	srv.Handle("GET", "/v1/appAssetLibraryRefData", func(w http.ResponseWriter, r *http.Request) {
		mapping := func(group string, specs ...string) map[string]any {
			return map[string]any{"placementGroupId": group, "specs": specs}
		}
		ls.page(w, r, []any{
			map[string]any{"type": "appAssetLibraryRefData", "id": "ref-header", "attributes": map[string]any{
				"placementProfileGroups": []any{
					map[string]any{"placementProfileGroupId": "grp-iphone", "platform": "IPHONE_APP_STORE"},
					map[string]any{"placementProfileGroupId": "grp-ipad", "platform": "IPAD_APP_STORE"},
					map[string]any{"placementProfileGroupId": "grp-mac", "platform": "MAC_APP_STORE"},
					map[string]any{"placementProfileGroupId": "grp-header", "platform": "ANY"},
				},
				"placementTypes": []any{map[string]any{"placementTypeId": "PRODUCT_PAGE_HEADER_ASSET", "specMappings": []any{
					mapping("grp-header", "spec-header", "spec-universal"),
					mapping("grp-iphone", "spec-two"), mapping("grp-ipad", "spec-two"), mapping("grp-mac", "spec-two"),
				}}}}},
			map[string]any{"type": "appAssetLibraryRefData", "id": "ref-search", "attributes": map[string]any{
				"placementProfileGroups": []any{map[string]any{"placementProfileGroupId": "grp-search", "platform": "ANY"}},
				"placementTypes": []any{map[string]any{"placementTypeId": "APP_STORE_SEARCH_RESULTS_ASSET", "specMappings": []any{
					mapping("grp-search", "spec-search", "spec-universal"),
				}}}}},
		}, nil)
	})
	srv.Handle("GET", "/v1/appStoreVersionLocalizations/{id}/placements", func(w http.ResponseWriter, r *http.Request) {
		ls.mu.Lock()
		defer ls.mu.Unlock()
		types := strings.Split(r.URL.Query().Get("filter[placementType]"), ",")
		var items []any
		for _, p := range ls.placements {
			if p.loc != r.PathValue("id") || !slices.Contains(types, p.typ) {
				continue
			}
			state := p.state
			if state == "" {
				state = "PARENT_PREPARE_FOR_SUBMISSION"
			}
			items = append(items, map[string]any{"type": "appAssetLibraryPlacements", "id": p.id,
				"attributes":    map[string]any{"placementType": p.typ, "placementGroup": p.group, "state": state, "mediaType": "IMAGE"},
				"relationships": map[string]any{"image": map[string]any{"data": map[string]any{"type": "appAssetLibraryImages", "id": p.imageID}}}})
		}
		ls.page(w, r, items, func(item any) []any {
			id := item.(map[string]any)["relationships"].(map[string]any)["image"].(map[string]any)["data"].(map[string]any)["id"]
			if ls.badInclude {
				return []any{map[string]any{"type": "appAssetLibraryImages", "id": id, "attributes": map[string]any{"fileName": 42}}}
			}
			for _, im := range ls.images {
				if im.id == id {
					return []any{imageJSON(im)}
				}
			}
			return nil
		})
	})
	srv.Handle("POST", "/v1/appAssetLibraryPlacements", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Data struct {
				Attributes struct {
					PlacementType  string `json:"placementType"`
					PlacementGroup string `json:"placementGroup"`
				} `json:"attributes"`
				Relationships struct {
					Image struct{ Data struct{ ID string } } `json:"image"`
					Loc   struct{ Data struct{ ID string } } `json:"appStoreVersionLocalization"`
				} `json:"relationships"`
			} `json:"data"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		d := req.Data
		if d.Attributes.PlacementGroup == ls.failCreateGroup {
			apiError(w, http.StatusConflict, "STATE_ERROR.INVALID_STATE", "The parent is not editable.")
			return
		}
		ls.mu.Lock()
		ls.nextID++
		id := fmt.Sprintf("pl-new-%d", ls.nextID)
		ls.placements = append(ls.placements, libPlacement{id: id, loc: d.Relationships.Loc.Data.ID, typ: d.Attributes.PlacementType, group: d.Attributes.PlacementGroup, imageID: d.Relationships.Image.Data.ID})
		ls.mu.Unlock()
		writeJSON(w, http.StatusCreated, map[string]any{"data": map[string]any{"type": "appAssetLibraryPlacements", "id": id}, "links": map[string]any{"self": "x"}})
	})
	srv.Handle("DELETE", "/v1/appAssetLibraryPlacements/{id}", func(w http.ResponseWriter, r *http.Request) {
		ls.mu.Lock()
		defer ls.mu.Unlock()
		ls.placements = slices.DeleteFunc(ls.placements, func(p libPlacement) bool { return p.id == r.PathValue("id") })
		w.WriteHeader(http.StatusNoContent)
	})
	return ls
}

func imageJSON(im libImage) map[string]any {
	if im.category == "" {
		im.category = "CREATIVE_ASSETS"
	}
	a := map[string]any{"fileName": im.fileName, "state": im.state, "category": im.category, "imageAsset": map[string]any{"width": 3840, "height": 1646}}
	if im.specID != "" {
		a["specId"] = im.specID
	}
	return map[string]any{"type": "appAssetLibraryImages", "id": im.id, "attributes": a}
}

// groups returns the placement groups of typ on loc, sorted.
func (ls *libraryServer) groups(loc, typ string) []string {
	var out []string
	for _, p := range ls.placements {
		if p.loc == loc && p.typ == typ {
			out = append(out, p.group+"="+p.imageID)
		}
	}
	slices.Sort(out)
	return out
}

// gets counts the requests GET path.
func gets(srv *ascfake.Server, path string) int {
	n := 0
	for _, r := range srv.Requests() {
		if r.Method == http.MethodGet && r.Path == path {
			n++
		}
	}
	return n
}

// headerFile writes a valid header image; shade makes the content differ.
func headerFile(t *testing.T, name string, shade uint8) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	pngfake.Write(t, p, 3840, 1646, shade)
	return p
}

func md5Of(t *testing.T, p string) string {
	t.Helper()
	return sums(t, []string{p})[0]
}

func setHeader(path string) PlacementSet {
	return PlacementSet{Locale: "de-DE", Creative: headerCreative, Path: path, Timeout: defaultAssetTimeout}
}

func TestStoredAssetName(t *testing.T) {
	sum := "0123456789abcdef0123456789abcdef"
	name := storedAssetName("/x/header.png", sum)
	if name != "header-"+sum+".png" {
		t.Errorf("name = %q", name)
	}
	if got := checksumOf(name); got != sum {
		t.Errorf("checksumOf(%q) = %q", name, got)
	}
	for _, n := range []string{"header.png", "header-0123.png", "", "x-0123456789ABCDEF0123456789ABCDEF.png"} {
		if got := checksumOf(n); got != "" {
			t.Errorf("checksumOf(%q) = %q, want none", n, got)
		}
	}
}

func TestUploadAssetsDedupesByContent(t *testing.T) {
	ls := newLibraryServer(t)
	known := headerFile(t, "known.png", 1)
	fresh := headerFile(t, "fresh.png", 2)
	// the match is on the second page
	ls.images = []libImage{
		{id: "img-0", fileName: "other.png", state: "APPROVED"},
		{id: "img-1", fileName: storedAssetName("whatever.png", md5Of(t, known)), state: "APPROVED", specID: "spec-header"},
	}
	svc, _ := uploadService(t, ls.Server)

	assets, plan, err := svc.UploadAssets(t.Context(), testApp, []string{known, fresh}, defaultAssetTimeout, false)
	if err != nil {
		t.Fatal(err)
	}
	if got := changeLines(plan.Changes); strings.Join(got, "|") != "skip assets  known.png|create assets  fresh.png" {
		t.Errorf("plan = %v", got)
	}
	freshName := "fresh-" + md5Of(t, fresh) + ".png"
	if len(assets) != 2 || assets[0].ID != "img-1" || assets[1].ID != "img-new-1" || assets[1].FileName != freshName || assets[1].State != "COMPLETE" {
		t.Errorf("assets = %+v", assets)
	}
	// UPLOAD_COMPLETE, then COMPLETE, then the result
	if n := gets(ls.Server, "/v1/appAssetLibraryImages/img-new-1"); n != 3 {
		t.Errorf("%d GETs of the new image, want 3", n)
	}
	want := []string{"POST /v1/appAssetLibraryImages", "PATCH /v1/appAssetLibraryImages/img-new-1"}
	if got := mutations(ls.Server); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("mutations = %v", got)
	}
	for _, r := range ls.Requests() {
		switch {
		case r.Path == "/v1/appAssetLibraries/lib-1/images":
			if r.Query.Get("filter[category]") != "CREATIVE_ASSETS" {
				t.Errorf("library query = %s", r.Query.Encode())
			}
		case r.Method == "POST":
			var body struct {
				Data struct {
					Attributes    map[string]any
					Relationships struct {
						AssetLibrary struct{ Data struct{ Type, ID string } } `json:"assetLibrary"`
					}
				}
			}
			_ = json.Unmarshal(r.Body, &body)
			a := body.Data.Attributes
			if a["fileName"] != freshName || a["category"] != "CREATIVE_ASSETS" || body.Data.Relationships.AssetLibrary.Data.ID != "lib-1" {
				t.Errorf("reserve = %s", r.Body)
			}
		case r.Method == "PATCH":
			if string(r.Body) != `{"data":{"type":"appAssetLibraryImages","id":"img-new-1","attributes":{"uploaded":true}}}` {
				t.Errorf("commit = %s", r.Body)
			}
		}
	}
}

func TestUploadAssetsDryRun(t *testing.T) {
	ls := newLibraryServer(t)
	svc, _ := uploadService(t, ls.Server)
	assets, plan, err := svc.UploadAssets(t.Context(), testApp, []string{headerFile(t, "a.png", 1)}, defaultAssetTimeout, true)
	if err != nil || len(assets) != 0 || len(plan.Changes) != 1 || plan.Changes[0].Action != metadata.ActionCreate {
		t.Fatalf("assets=%v plan=%+v err=%v", assets, plan, err)
	}
	if m := mutations(ls.Server); len(m) != 0 {
		t.Errorf("dry run mutated: %v", m)
	}
}

// Copies that never finished, were archived or rejected carry the MD5 too,
// but are not reused.
func TestUploadAssetsIgnoresUnusableCopies(t *testing.T) {
	ls := newLibraryServer(t)
	p := headerFile(t, "a.png", 1)
	name := storedAssetName(p, md5Of(t, p))
	for _, st := range []string{"AWAITING_UPLOAD", "FAILED", "ARCHIVED", "REJECTED"} {
		ls.images = append(ls.images, libImage{id: "img-" + st, fileName: name, state: st})
	}
	svc, _ := uploadService(t, ls.Server)
	assets, _, err := svc.UploadAssets(t.Context(), testApp, []string{p}, defaultAssetTimeout, false)
	if err != nil || len(assets) != 1 || assets[0].ID != "img-new-1" {
		t.Fatalf("assets=%v err=%v", assets, err)
	}
}

// A finished copy wins over one Apple still processes, whatever the order.
func TestUploadAssetsPrefersFinishedCopy(t *testing.T) {
	ls := newLibraryServer(t)
	p := headerFile(t, "a.png", 1)
	name := storedAssetName(p, md5Of(t, p))
	ls.images = []libImage{{id: "img-busy", fileName: name, state: "UPLOAD_COMPLETE"}, {id: "img-done", fileName: name, state: "APPROVED", specID: "spec-header"}}
	svc, _ := uploadService(t, ls.Server)
	assets, _, err := svc.UploadAssets(t.Context(), testApp, []string{p}, defaultAssetTimeout, false)
	if err != nil || len(assets) != 1 || assets[0].ID != "img-done" {
		t.Fatalf("assets=%v err=%v", assets, err)
	}
	if n := gets(ls.Server, "/v1/appAssetLibraryImages/img-busy"); n != 0 {
		t.Errorf("waited for the busy copy (%d GETs)", n)
	}
}

// The only copy is still processing: it is waited for, not uploaded again.
func TestUploadAssetsWaitsForProcessingCopy(t *testing.T) {
	ls := newLibraryServer(t)
	p := headerFile(t, "a.png", 1)
	ls.images = []libImage{{id: "img-busy", fileName: storedAssetName(p, md5Of(t, p)), state: "UPLOAD_COMPLETE", polls: []string{"UPLOAD_COMPLETE", "COMPLETE"}}}
	svc, _ := uploadService(t, ls.Server)
	assets, _, err := svc.UploadAssets(t.Context(), testApp, []string{p}, defaultAssetTimeout, false)
	if err != nil || len(assets) != 1 || assets[0].ID != "img-busy" || assets[0].State != "COMPLETE" {
		t.Fatalf("assets=%+v err=%v", assets, err)
	}
	if m := mutations(ls.Server); len(m) != 0 {
		t.Errorf("mutations = %v", m)
	}
}

func TestUploadAssetsFailedProcessing(t *testing.T) {
	ls := newLibraryServer(t)
	ls.processing = []string{"UPLOAD_COMPLETE", "FAILED"}
	svc, _ := uploadService(t, ls.Server)
	_, _, err := svc.UploadAssets(t.Context(), testApp, []string{headerFile(t, "a.png", 1)}, defaultAssetTimeout, false)
	if err == nil || !strings.Contains(err.Error(), "Apple rejected asset a.png") {
		t.Fatalf("err = %v", err)
	}
}

func TestUploadAssetsRejectsAlphaLocally(t *testing.T) {
	ls := newLibraryServer(t)
	p := filepath.Join(t.TempDir(), "a.png")
	pngfake.WriteAlpha(t, p, 3840, 1646)
	svc, _ := uploadService(t, ls.Server)
	if _, _, err := svc.UploadAssets(t.Context(), testApp, []string{p}, defaultAssetTimeout, false); err == nil || !strings.Contains(err.Error(), "alpha") {
		t.Fatalf("err = %v", err)
	}
	if n := len(ls.Requests()); n != 0 {
		t.Errorf("%d requests, want 0", n)
	}
}

func TestListAssetsFollowsPages(t *testing.T) {
	ls := newLibraryServer(t)
	ls.images = []libImage{{id: "img-1", fileName: "a.png", state: "APPROVED"}, {id: "img-2", fileName: "b.png", state: "APPROVED"}, {id: "img-3", fileName: "c.png", state: "APPROVED"}}
	svc, _ := uploadService(t, ls.Server)
	assets, err := svc.ListAssets(t.Context(), testApp)
	if err != nil || len(assets) != 3 || assets[2].ID != "img-3" {
		t.Fatalf("assets=%v err=%v", assets, err)
	}
}

func TestDeleteAssets(t *testing.T) {
	ls := newLibraryServer(t)
	ls.images = []libImage{{id: "img-1", fileName: "a.png", state: "PREPARE_FOR_SUBMISSION"}}
	svc, _ := uploadService(t, ls.Server)
	res, plan, err := svc.DeleteAssets(t.Context(), []string{"img-1", "img-gone"}, true)
	if err != nil || len(res) != 0 || strings.Join(changeLines(plan.Changes), "|") != "delete assets  img-1|skip assets  img-gone" {
		t.Fatalf("res=%v plan=%v err=%v", res, changeLines(plan.Changes), err)
	}
	if m := mutations(ls.Server); len(m) != 0 {
		t.Errorf("dry run mutated: %v", m)
	}
	res, _, err = svc.DeleteAssets(t.Context(), []string{"img-1", "img-gone"}, false)
	if err != nil || len(res) != 2 || res[0].Action != metadata.ActionDelete || res[1].Action != metadata.ActionSkip {
		t.Fatalf("res=%+v err=%v", res, err)
	}
	if m := mutations(ls.Server); strings.Join(m, "|") != "DELETE /v1/appAssetLibraryImages/img-1" {
		t.Errorf("mutations = %v", m)
	}
}

func TestDeleteAssetsWithPlacementsHint(t *testing.T) {
	ls := newLibraryServer(t)
	ls.hasPlacements = true
	ls.images = []libImage{{id: "img-1", fileName: "a.png", state: "PREPARE_FOR_SUBMISSION"}}
	svc, _ := uploadService(t, ls.Server)
	_, _, err := svc.DeleteAssets(t.Context(), []string{"img-1"}, false)
	var ce *clierr.Error
	if !errors.As(err, &ce) || ce.Code != "STATE_ERROR.ASSET_HAS_PLACEMENTS" || !strings.HasPrefix(ce.Hint, "store apple placements delete") {
		t.Fatalf("err = %#v", err)
	}
}

func TestSetPlacementUnchangedNoMutation(t *testing.T) {
	ls := newLibraryServer(t)
	p := headerFile(t, "header.png", 1)
	ls.images = []libImage{{id: "img-1", fileName: storedAssetName(p, md5Of(t, p)), state: "APPROVED", specID: "spec-header"}}
	ls.placements = []libPlacement{{id: "pl-1", loc: "vl-de", typ: "PRODUCT_PAGE_HEADER_ASSET", group: "grp-header", imageID: "img-1"}}
	svc, _ := uploadService(t, ls.Server)
	_, ch, err := svc.SetPlacement(t.Context(), testApp, testVersion, setHeader(p))
	if err != nil {
		t.Fatal(err)
	}
	if ch.Action != metadata.ActionSkip || ch.Scope != "placements" || ch.Field != "header" || ch.Locale != "de-DE" {
		t.Errorf("change = %+v", ch)
	}
	if m := mutations(ls.Server); len(m) != 0 {
		t.Errorf("mutations: %v", m)
	}
}

func TestSetPlacementUploadsAndReplaces(t *testing.T) {
	ls := newLibraryServer(t)
	p := headerFile(t, "header.png", 1)
	ls.images = []libImage{{id: "img-old", fileName: "old.png", state: "APPROVED", specID: "spec-header"}}
	ls.placements = []libPlacement{
		{id: "pl-old", loc: "vl-de", typ: "PRODUCT_PAGE_HEADER_ASSET", group: "grp-header", imageID: "img-old"},
		{id: "pl-search", loc: "vl-de", typ: "APP_STORE_SEARCH_RESULTS_ASSET", group: "grp-search", imageID: "img-old"},
	}
	svc, _ := uploadService(t, ls.Server)
	got, ch, err := svc.SetPlacement(t.Context(), testApp, iosVersion, setHeader(p))
	if err != nil {
		t.Fatal(err)
	}
	stored := storedAssetName(p, md5Of(t, p))
	if ch.Action != metadata.ActionReplace || ch.Old != "old.png" || ch.New != stored {
		t.Errorf("change = %+v", ch)
	}
	want := []string{
		"POST /v1/appAssetLibraryImages", "PATCH /v1/appAssetLibraryImages/img-new-1",
		"DELETE /v1/appAssetLibraryPlacements/pl-old",
		"POST /v1/appAssetLibraryPlacements",
	}
	if m := mutations(ls.Server); strings.Join(m, "\n") != strings.Join(want, "\n") {
		t.Errorf("mutations:\n%s\nwant:\n%s", strings.Join(m, "\n"), strings.Join(want, "\n"))
	}
	for _, r := range ls.Requests() {
		if r.Method == "POST" && r.Path == "/v1/appAssetLibraryPlacements" {
			want := `{"data":{"type":"appAssetLibraryPlacements","attributes":{"placementType":"PRODUCT_PAGE_HEADER_ASSET","placementGroup":"grp-header"},` +
				`"relationships":{"image":{"data":{"type":"appAssetLibraryImages","id":"img-new-1"}},"appStoreVersionLocalization":{"data":{"type":"appStoreVersionLocalizations","id":"vl-de"}}}}}`
			if string(r.Body) != want {
				t.Errorf("create placement = %s", r.Body)
			}
		}
	}
	if len(got) != 1 || got[0].Locale != "de-DE" || got[0].Placement != "header" || got[0].AssetID != "img-new-1" || got[0].Group != "grp-header" || got[0].FileName != stored {
		t.Errorf("result = %+v", got)
	}
	// Running it again changes nothing.
	before := len(mutations(ls.Server))
	if _, ch, err := svc.SetPlacement(t.Context(), testApp, iosVersion, setHeader(p)); err != nil || ch.Action != metadata.ActionSkip {
		t.Fatalf("second run: %+v %v", ch, err)
	}
	if after := len(mutations(ls.Server)); after != before {
		t.Errorf("second run mutated %d times", after-before)
	}
}

// The same file in a second placement reuses the library asset; the search
// mapping is on the second page of the reference data.
func TestSetPlacementReusesLibraryAsset(t *testing.T) {
	ls := newLibraryServer(t)
	p := filepath.Join(t.TempDir(), "universal.png")
	pngfake.Write(t, p, 5244, 2950, 1)
	ls.images = []libImage{{id: "img-u", fileName: storedAssetName(p, md5Of(t, p)), state: "PREPARE_FOR_SUBMISSION", specID: "spec-universal"}}
	svc, _ := uploadService(t, ls.Server)
	_, ch, err := svc.SetPlacement(t.Context(), testApp, iosVersion, PlacementSet{Locale: "en-US", Creative: searchCreative, Path: p, Timeout: defaultAssetTimeout})
	if err != nil || ch.Action != metadata.ActionCreate {
		t.Fatalf("change=%+v err=%v", ch, err)
	}
	if m := mutations(ls.Server); strings.Join(m, "|") != "POST /v1/appAssetLibraryPlacements" {
		t.Errorf("mutations = %v", m)
	}
	if got := ls.groups("vl-en", "APP_STORE_SEARCH_RESULTS_ASSET"); strings.Join(got, ",") != "grp-search=img-u" {
		t.Errorf("placements = %v", got)
	}
}

func TestSetPlacementByAssetID(t *testing.T) {
	ls := newLibraryServer(t)
	ls.images = []libImage{{id: "img-ui", fileName: "made-in-ui.png", state: "APPROVED", specID: "spec-header"}}
	svc, _ := uploadService(t, ls.Server)
	o := PlacementSet{Locale: "de-DE", Creative: headerCreative, AssetID: "img-ui", Timeout: defaultAssetTimeout}
	_, ch, err := svc.SetPlacement(t.Context(), testApp, testVersion, o)
	if err != nil || ch.Action != metadata.ActionCreate || ch.New != "made-in-ui.png" {
		t.Fatalf("change=%+v err=%v", ch, err)
	}
	if got := ls.groups("vl-de", "PRODUCT_PAGE_HEADER_ASSET"); strings.Join(got, ",") != "grp-header=img-ui" {
		t.Errorf("placements = %v", got)
	}
	if _, ch, err = svc.SetPlacement(t.Context(), testApp, testVersion, o); err != nil || ch.Action != metadata.ActionSkip {
		t.Fatalf("second run: %+v %v", ch, err)
	}
}

// --asset with an image Apple still processes waits for it; an unusable one
// is an error naming its state.
func TestSetPlacementByAssetIDState(t *testing.T) {
	ls := newLibraryServer(t)
	ls.images = []libImage{
		{id: "img-busy", fileName: "busy.png", state: "UPLOAD_COMPLETE", polls: []string{"UPLOAD_COMPLETE", "UPLOAD_COMPLETE", "COMPLETE"}},
		{id: "img-old", fileName: "old.png", state: "ARCHIVED", specID: "spec-header"},
	}
	svc, _ := uploadService(t, ls.Server)
	_, ch, err := svc.SetPlacement(t.Context(), testApp, testVersion, PlacementSet{Locale: "de-DE", Creative: headerCreative, AssetID: "img-busy", Timeout: defaultAssetTimeout})
	if err != nil || ch.Action != metadata.ActionCreate {
		t.Fatalf("busy: change=%+v err=%v", ch, err)
	}
	if got := ls.groups("vl-de", "PRODUCT_PAGE_HEADER_ASSET"); strings.Join(got, ",") != "grp-header=img-busy" {
		t.Errorf("placements = %v", got)
	}
	before := len(mutations(ls.Server))
	_, _, err = svc.SetPlacement(t.Context(), testApp, testVersion, PlacementSet{Locale: "en-US", Creative: headerCreative, AssetID: "img-old", Timeout: defaultAssetTimeout})
	if err == nil || !strings.Contains(err.Error(), "ARCHIVED") {
		t.Fatalf("archived: err = %v", err)
	}
	if after := len(mutations(ls.Server)); after != before {
		t.Errorf("archived asset mutated")
	}
}

// An asset whose spec does not map to the placement type fails before any
// placement is touched.
func TestSetPlacementSpecDoesNotFit(t *testing.T) {
	ls := newLibraryServer(t)
	ls.images = []libImage{{id: "img-s", fileName: "search.png", state: "APPROVED", specID: "spec-search"}}
	ls.placements = []libPlacement{{id: "pl-old", loc: "vl-de", typ: "PRODUCT_PAGE_HEADER_ASSET", group: "grp-header", imageID: "img-x"}}
	svc, _ := uploadService(t, ls.Server)
	_, _, err := svc.SetPlacement(t.Context(), testApp, testVersion, PlacementSet{Locale: "de-DE", Creative: headerCreative, AssetID: "img-s"})
	if err == nil || !strings.Contains(err.Error(), "spec-search") || !strings.Contains(err.Error(), "header") {
		t.Fatalf("err = %v", err)
	}
	if m := mutations(ls.Server); len(m) != 0 {
		t.Errorf("mutations: %v", m)
	}
}

// An asset whose spec maps to several groups needs a placement in each group
// of the version's platform (not the Mac one); one that is missing is
// created, without touching the others.
func TestSetPlacementEveryGroup(t *testing.T) {
	ls := newLibraryServer(t)
	ls.images = []libImage{{id: "img-2", fileName: "two.png", state: "APPROVED", specID: "spec-two"}}
	ls.placements = []libPlacement{{id: "pl-iphone", loc: "vl-de", typ: "PRODUCT_PAGE_HEADER_ASSET", group: "grp-iphone", imageID: "img-2"}}
	svc, _ := uploadService(t, ls.Server)
	o := PlacementSet{Locale: "de-DE", Creative: headerCreative, AssetID: "img-2"}
	_, ch, err := svc.SetPlacement(t.Context(), testApp, iosVersion, o)
	if err != nil || ch.Action == metadata.ActionSkip {
		t.Fatalf("change=%+v err=%v", ch, err)
	}
	if m := mutations(ls.Server); strings.Join(m, "|") != "POST /v1/appAssetLibraryPlacements" {
		t.Errorf("mutations = %v", m)
	}
	if got := ls.groups("vl-de", "PRODUCT_PAGE_HEADER_ASSET"); strings.Join(got, ",") != "grp-ipad=img-2,grp-iphone=img-2" {
		t.Errorf("placements = %v", got)
	}
	if _, ch, err = svc.SetPlacement(t.Context(), testApp, iosVersion, o); err != nil || ch.Action != metadata.ActionSkip {
		t.Fatalf("second run: %+v %v", ch, err)
	}
}

// Groups are replaced one by one: a failure in one group leaves the groups
// before it done, and running again repairs the rest.
func TestSetPlacementGroupByGroup(t *testing.T) {
	ls := newLibraryServer(t)
	ls.failCreateGroup = "grp-ipad"
	ls.images = []libImage{{id: "img-2", fileName: "two.png", state: "APPROVED", specID: "spec-two"}}
	ls.placements = []libPlacement{
		{id: "pl-iphone", loc: "vl-de", typ: "PRODUCT_PAGE_HEADER_ASSET", group: "grp-iphone", imageID: "img-old"},
		{id: "pl-ipad", loc: "vl-de", typ: "PRODUCT_PAGE_HEADER_ASSET", group: "grp-ipad", imageID: "img-old"},
	}
	svc, _ := uploadService(t, ls.Server)
	o := PlacementSet{Locale: "de-DE", Creative: headerCreative, AssetID: "img-2"}
	_, _, err := svc.SetPlacement(t.Context(), testApp, iosVersion, o)
	if err == nil || !errors.As(err, new(setChangedError)) || !strings.Contains(err.Error(), "incomplete") {
		t.Fatalf("err = %v", err)
	}
	want := []string{
		"DELETE /v1/appAssetLibraryPlacements/pl-iphone", "POST /v1/appAssetLibraryPlacements",
		"DELETE /v1/appAssetLibraryPlacements/pl-ipad", "POST /v1/appAssetLibraryPlacements",
	}
	if m := mutations(ls.Server); !slices.Equal(m, want) {
		t.Errorf("mutations = %v, want %v", m, want)
	}
	if got := ls.groups("vl-de", "PRODUCT_PAGE_HEADER_ASSET"); strings.Join(got, ",") != "grp-iphone=img-2" {
		t.Errorf("after failure: %v", got)
	}
	ls.failCreateGroup = ""
	if _, ch, err := svc.SetPlacement(t.Context(), testApp, iosVersion, o); err != nil || ch.Action == metadata.ActionSkip {
		t.Fatalf("repair: %+v %v", ch, err)
	}
	if got := ls.groups("vl-de", "PRODUCT_PAGE_HEADER_ASSET"); strings.Join(got, ",") != "grp-ipad=img-2,grp-iphone=img-2" {
		t.Errorf("after repair: %v", got)
	}
}

func TestSetPlacementUnknownLocale(t *testing.T) {
	ls := newLibraryServer(t)
	svc, _ := uploadService(t, ls.Server)
	_, _, err := svc.SetPlacement(t.Context(), testApp, testVersion, PlacementSet{Locale: "fr-FR", Creative: headerCreative, AssetID: "img"})
	if err == nil || !strings.Contains(err.Error(), "no localization for fr-FR") {
		t.Fatalf("err = %v", err)
	}
}

func TestListAndDeletePlacements(t *testing.T) {
	ls := newLibraryServer(t)
	ls.images = []libImage{{id: "img-1", fileName: "h.png", state: "APPROVED"}}
	ls.placements = []libPlacement{
		{id: "pl-2", loc: "vl-de", typ: "APP_STORE_SEARCH_RESULTS_ASSET", group: "grp-search", imageID: "img-1"},
		{id: "pl-1", loc: "vl-de", typ: "PRODUCT_PAGE_HEADER_ASSET", group: "grp-header", imageID: "img-1"},
		{id: "pl-3", loc: "vl-en", typ: "APP_STORE_SEARCH_RESULTS_ASSET", group: "grp-search", imageID: "img-1"},
	}
	svc, _ := uploadService(t, ls.Server)
	list, err := svc.ListPlacements(t.Context(), testVersion, "")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, p := range list {
		got = append(got, p.Locale+" "+p.Placement+" "+p.FileName)
	}
	if want := []string{"de-DE header h.png", "de-DE search h.png", "en-US search h.png"}; !slices.Equal(got, want) {
		t.Errorf("list = %v, want %v", got, want)
	}
	res, ch, err := svc.DeletePlacements(t.Context(), testVersion, "de-DE", headerCreative, true)
	if err != nil || ch.Action != metadata.ActionDelete || ch.Old != "h.png" || res.Action != metadata.ActionDelete || len(mutations(ls.Server)) != 0 {
		t.Fatalf("dry run: res=%+v ch=%+v err=%v", res, ch, err)
	}
	if _, _, err := svc.DeletePlacements(t.Context(), testVersion, "de-DE", headerCreative, false); err != nil {
		t.Fatal(err)
	}
	if m := mutations(ls.Server); strings.Join(m, "|") != "DELETE /v1/appAssetLibraryPlacements/pl-1" {
		t.Errorf("mutations = %v", m)
	}
	res, _, err = svc.DeletePlacements(t.Context(), testVersion, "de-DE", headerCreative, false)
	if err != nil || res.Action != metadata.ActionSkip {
		t.Fatalf("again: %+v %v", res, err)
	}
}

func TestUploadAssetsSameContentTwice(t *testing.T) {
	ls := newLibraryServer(t)
	a := headerFile(t, "a.png", 1)
	b := filepath.Join(t.TempDir(), "b.png")
	pngfake.Write(t, b, 3840, 1646, 1)
	svc, _ := uploadService(t, ls.Server)
	_, plan, err := svc.UploadAssets(t.Context(), testApp, []string{a, b}, defaultAssetTimeout, true)
	if err != nil || strings.Join(changeLines(plan.Changes), "|") != "create assets  a.png|skip assets  b.png" {
		t.Fatalf("plan=%v err=%v", changeLines(plan.Changes), err)
	}
	assets, _, err := svc.UploadAssets(t.Context(), testApp, []string{a, b}, defaultAssetTimeout, false)
	if err != nil || len(assets) != 2 || assets[0].ID != assets[1].ID {
		t.Fatalf("assets=%v err=%v", assets, err)
	}
	if m := mutations(ls.Server); len(m) != 2 {
		t.Errorf("mutations = %v", m)
	}
}

// A reservation whose upload failed is deleted again; the upload error is
// what is reported.
func TestUploadAssetsDeletesFailedReservation(t *testing.T) {
	ls := newLibraryServer(t)
	ls.Handle("PUT", "/upload/{name}", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusForbidden) })
	svc, _ := uploadService(t, ls.Server)
	_, _, err := svc.UploadAssets(t.Context(), testApp, []string{headerFile(t, "a.png", 1)}, defaultAssetTimeout, false)
	if err == nil || !strings.Contains(err.Error(), "upload asset") {
		t.Fatalf("err = %v", err)
	}
	if m := mutations(ls.Server); strings.Join(m, "|") != "POST /v1/appAssetLibraryImages|DELETE /v1/appAssetLibraryImages/img-new-1" {
		t.Errorf("mutations = %v", m)
	}
}

func TestDeleteAssetsRefusesScreenshots(t *testing.T) {
	ls := newLibraryServer(t)
	ls.images = []libImage{{id: "img-shot", fileName: "01-home.png", state: "APPROVED", category: "APP_SCREENSHOTS_AND_PREVIEWS"}}
	svc, _ := uploadService(t, ls.Server)
	_, _, err := svc.DeleteAssets(t.Context(), []string{"img-shot"}, false)
	if err == nil || !strings.Contains(err.Error(), "APP_SCREENSHOTS_AND_PREVIEWS") {
		t.Fatalf("err = %v", err)
	}
	if m := mutations(ls.Server); len(m) != 0 {
		t.Errorf("mutations = %v", m)
	}
}

// A placement in a group of another platform is deleted after the wanted
// groups are done.
func TestSetPlacementDeletesOtherPlatformGroup(t *testing.T) {
	ls := newLibraryServer(t)
	ls.images = []libImage{{id: "img-2", fileName: "two.png", state: "APPROVED", specID: "spec-two"}}
	ls.placements = []libPlacement{
		{id: "pl-mac", loc: "vl-de", typ: "PRODUCT_PAGE_HEADER_ASSET", group: "grp-mac", imageID: "img-2"},
		{id: "pl-iphone", loc: "vl-de", typ: "PRODUCT_PAGE_HEADER_ASSET", group: "grp-iphone", imageID: "img-2"},
	}
	svc, _ := uploadService(t, ls.Server)
	o := PlacementSet{Locale: "de-DE", Creative: headerCreative, AssetID: "img-2"}
	if _, _, err := svc.SetPlacement(t.Context(), testApp, iosVersion, o); err != nil {
		t.Fatal(err)
	}
	want := []string{"POST /v1/appAssetLibraryPlacements", "DELETE /v1/appAssetLibraryPlacements/pl-mac"}
	if m := mutations(ls.Server); !slices.Equal(m, want) {
		t.Errorf("mutations = %v, want %v", m, want)
	}
	if _, ch, err := svc.SetPlacement(t.Context(), testApp, iosVersion, o); err != nil || ch.Action != metadata.ActionSkip {
		t.Fatalf("second run: %+v %v", ch, err)
	}
}

// A failed placement, or one whose image is archived, does not count as
// showing the asset.
func TestSetPlacementReplacesBrokenPlacement(t *testing.T) {
	p := headerFile(t, "header.png", 1)
	name := storedAssetName(p, md5Of(t, p))
	for _, tc := range []struct{ placement, image string }{{"FAILED", "APPROVED"}, {"", "ARCHIVED"}} {
		ls := newLibraryServer(t)
		ls.images = []libImage{{id: "img-1", fileName: name, state: tc.image, specID: "spec-header"}}
		ls.placements = []libPlacement{{id: "pl-1", loc: "vl-de", typ: "PRODUCT_PAGE_HEADER_ASSET", group: "grp-header", imageID: "img-1", state: tc.placement}}
		svc, _ := uploadService(t, ls.Server)
		_, ch, err := svc.SetPlacement(t.Context(), testApp, iosVersion, PlacementSet{Locale: "de-DE", Creative: headerCreative, Path: p, Timeout: defaultAssetTimeout, DryRun: true})
		if err != nil || ch.Action != metadata.ActionReplace {
			t.Errorf("%+v: change=%+v err=%v", tc, ch, err)
		}
	}
}

// A dry run with --asset reports an asset that does not fit.
func TestSetPlacementDryRunSpecDoesNotFit(t *testing.T) {
	ls := newLibraryServer(t)
	ls.images = []libImage{{id: "img-s", fileName: "search.png", state: "APPROVED", specID: "spec-search"}}
	svc, _ := uploadService(t, ls.Server)
	_, _, err := svc.SetPlacement(t.Context(), testApp, iosVersion, PlacementSet{Locale: "de-DE", Creative: headerCreative, AssetID: "img-s", DryRun: true})
	if err == nil || !strings.Contains(err.Error(), "does not fit the header placement") {
		t.Fatalf("err = %v", err)
	}
}

func TestListPlacementsDecodeError(t *testing.T) {
	ls := newLibraryServer(t)
	ls.badInclude = true
	ls.images = []libImage{{id: "img-1", fileName: "h.png", state: "APPROVED"}}
	ls.placements = []libPlacement{{id: "pl-1", loc: "vl-de", typ: "PRODUCT_PAGE_HEADER_ASSET", group: "grp-header", imageID: "img-1"}}
	svc, _ := uploadService(t, ls.Server)
	if _, err := svc.ListPlacements(t.Context(), testVersion, "de-DE"); err == nil || !strings.Contains(err.Error(), "decode image of de-DE placements") {
		t.Fatalf("err = %v", err)
	}
}
