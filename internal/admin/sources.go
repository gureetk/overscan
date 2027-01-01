// SPDX-License-Identifier: AGPL-3.0-or-later

package admin

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"overscan.gureet.ca/internal/catalog"
	"overscan.gureet.ca/internal/guide"
	"overscan.gureet.ca/internal/source"
	"overscan.gureet.ca/internal/store"
)

// The sources (D46): the administrator adds, changes, tests, reads, turns on
// or off and deletes them. A saved address or login is never shown again,
// only the address's host. An Xtream source is a server read through its API
// with a login (D50). A Jellyfin source is a server read for its films and
// series with an API key, and as a user if one is named (D66); the user is
// no secret, so its form shows the saved one. A Plex source is a server
// read for its films and series with a token (D72). A folder is a folder of
// films and series on this server (D67).

// Sources reads sources for the admin; the catalog's refresher does.
type Sources interface {
	// Test reads a source without storing anything.
	Test(ctx context.Context, settings source.Settings) (catalog.Tested, error)
	// RefreshNow reads a source and stores its channels.
	RefreshNow(ctx context.Context, id int64) (store.CatalogChanges, error)
	// Reload makes the reader take the sources' new settings.
	Reload()
	// ReadGuideNow reads a source's guide now, due or not; the read goes on
	// if ctx ends first.
	ReadGuideNow(ctx context.Context, id int64) (guide.Result, error)
	// GuideReading reports whether a source's guide is being read.
	GuideReading(id int64) bool
}

// UseSources gives the admin what reads the sources. Without it, the admin
// can change sources but cannot test or read them.
func (a *Admin) UseSources(s Sources) { a.sources = s }

// sourceError turns the store's and the reader's errors about a source into
// mistakes that the request can put right.
func sourceError(err error) error {
	var bad *source.Error
	switch {
	case err == nil:
		return nil
	case errors.As(err, &bad):
		return badEdit(http.StatusBadRequest, "bad_"+bad.Field, "%s", bad.Text)
	case errors.Is(err, store.ErrSourceExists):
		return badEdit(http.StatusConflict, "name_taken", "Another source has that name.")
	case errors.Is(err, store.ErrNotFound):
		return badEdit(http.StatusNotFound, "not_found", "There is no such source.")
	case errors.Is(err, store.ErrNoAddress):
		return badEdit(http.StatusConflict, "no_address", "The source has no address saved; enter one.")
	case errors.Is(err, store.ErrUnreadable):
		return badEdit(http.StatusConflict, "address_locked",
			"The saved address was encrypted with another key file; enter it again, or put back the key file that saved it.")
	}
	return err
}

// readError says why a source could not be read. The reader's errors never
// hold the address.
func readError(err error) error {
	if err := sourceError(err); err == nil || isEditError(err) {
		return err
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	return badEdit(http.StatusBadGateway, "source_failed", "The source could not be read: %s.", strings.TrimSuffix(err.Error(), "."))
}

func isEditError(err error) bool {
	var bad *editError
	return errors.As(err, &bad)
}

var errNoReader = badEdit(http.StatusServiceUnavailable, "no_reader", "This server cannot read sources from the admin.")

func (a *Admin) reloadSources() {
	if a.sources != nil {
		a.sources.Reload()
	}
}

// addSource adds a source. With onlyTicked, it brings only the categories
// that the administrator ticks once its first read lists them (D135), and
// that read keeps the categories alone.
func (a *Admin) addSource(ctx context.Context, settings source.Settings, onlyTicked bool) (int64, error) {
	var kinds []categoryKind
	if onlyTicked {
		kinds = sourceKinds(store.Source{Type: settings.WithDefaults().Type})
	}
	return a.addSourceTicked(ctx, settings, kinds)
}

// addSourceTicked adds a source that brings, of the kinds given, only the
// categories that somebody ticks once they are read.
func (a *Admin) addSourceTicked(ctx context.Context, settings source.Settings, kinds []categoryKind) (int64, error) {
	id, err := a.store.AddSource(ctx, settings)
	if err != nil {
		return 0, sourceError(err)
	}
	for _, k := range kinds {
		// Before the reader hears of the source, so that its first read
		// keeps to it.
		if _, err := a.store.SetCategoryChoice(ctx, id, k.Kind, true, false, a.now()); err != nil {
			a.reloadSources()
			return id, err
		}
	}
	a.log.Info("source added in the admin", "source", settings.Name, "only_ticked_categories", len(kinds) > 0)
	a.reloadSources()
	return id, nil
}

// updateSource saves a source's settings; an empty URL keeps the saved
// address. A playlist file uploaded for it before goes once no source
// reads it (D156).
func (a *Admin) updateSource(ctx context.Context, id int64, settings source.Settings) error {
	before, _ := a.store.SourceSettings(ctx, id)
	if err := a.store.UpdateSource(ctx, id, settings); err != nil {
		return sourceError(err)
	}
	a.dropUpload(ctx, playlistFiles, before.URL)
	a.log.Info("source changed in the admin", "source", settings.Name,
		"new_address", settings.URL != "" || settings.Username != "" || settings.Password != "")
	a.reloadSources()
	return nil
}

func (a *Admin) setSourceEnabled(ctx context.Context, id int64, on bool) error {
	if err := a.store.SetSourceEnabled(ctx, id, on); err != nil {
		return sourceError(err)
	}
	a.log.Info("source turned on or off in the admin", "source_id", id, "enabled", on)
	a.reloadSources()
	return nil
}

func (a *Admin) deleteSource(ctx context.Context, id int64) (string, error) {
	before, _ := a.store.SourceSettings(ctx, id)
	src, err := a.store.Source(ctx, id)
	if err == nil {
		err = a.store.DeleteSource(ctx, id)
	}
	if err != nil {
		return "", sourceError(err)
	}
	a.dropUpload(ctx, playlistFiles, before.URL)
	a.log.Info("source deleted in the admin", "source", src.Name)
	a.reloadSources()
	return src.Name, nil
}

func (a *Admin) refreshSource(ctx context.Context, id int64) (store.CatalogChanges, error) {
	if a.sources == nil {
		return store.CatalogChanges{}, errNoReader
	}
	ch, err := a.sources.RefreshNow(ctx, id)
	return ch, readError(err)
}

// testSource reads a source without saving anything. For a saved source
// (id not 0) that keeps its type, an empty address, username or password
// means the saved one, unless the address is at another server
// (source.Settings.CheckMove).
func (a *Admin) testSource(ctx context.Context, id int64, settings source.Settings) (catalog.Tested, error) {
	if a.sources == nil {
		return catalog.Tested{}, errNoReader
	}
	settings = settings.WithDefaults()
	if id != 0 && settings.Type == source.TypeStalker {
		if err := a.fillPortal(ctx, id, &settings); err != nil {
			return catalog.Tested{}, err
		}
	}
	login := settings.Type == source.TypeXtream || settings.Type == source.TypeJellyfin || settings.Type == source.TypePlex
	if id != 0 && settings.Type != source.TypeStalker && (settings.URL == "" || login && settings.Password == "" ||
		settings.Type == source.TypeXtream && settings.Username == "") {
		src, err := a.store.Source(ctx, id)
		if err != nil {
			return catalog.Tested{}, sourceError(err)
		}
		if src.Type == settings.Type {
			saved, err := a.store.SourceSettings(ctx, id)
			if err != nil {
				return catalog.Tested{}, sourceError(err)
			}
			if err := settings.CheckMove(saved); err != nil {
				return catalog.Tested{}, sourceError(err)
			}
			fill := []struct {
				to   *string
				from string
			}{{&settings.URL, saved.URL}, {&settings.Password, saved.Password}}
			if settings.Type == source.TypeXtream {
				// A Jellyfin source's user is as given: "" is every library.
				fill = append(fill, struct {
					to   *string
					from string
				}{&settings.Username, saved.Username})
			}
			for _, f := range fill {
				if *f.to == "" {
					*f.to = f.from
				}
			}
		}
	}
	settings = settings.WithDefaults()
	if err := settings.Check(); err != nil {
		return catalog.Tested{}, sourceError(err)
	}
	t, err := a.sources.Test(ctx, settings)
	return t, readError(err)
}

// fillPortal fills in what a test of a saved Stalker portal leaves out, as
// saving does: the address and login each from the saved ones, and the
// box's details too unless a MAC address is given, when the box is as
// given (store.Store.UpdateSource).
func (a *Admin) fillPortal(ctx context.Context, id int64, settings *source.Settings) error {
	src, err := a.store.Source(ctx, id)
	if err != nil {
		return sourceError(err)
	}
	if src.Type != source.TypeStalker {
		return nil
	}
	saved, err := a.store.SourceSettings(ctx, id)
	if err != nil {
		if settings.URL == "" || settings.Device.MAC == "" {
			return sourceError(err)
		}
		return nil
	}
	if err := settings.CheckMove(saved); err != nil {
		return sourceError(err)
	}
	fill := func(to *string, from string) {
		if *to == "" {
			*to = from
		}
	}
	fill(&settings.URL, saved.URL)
	fill(&settings.Username, saved.Username)
	fill(&settings.Password, saved.Password)
	if d := &settings.Device; d.MAC == "" {
		fill(&d.MAC, saved.Device.MAC)
		fill(&d.Serial, saved.Device.Serial)
		fill(&d.DeviceID, saved.Device.DeviceID)
		fill(&d.DeviceID2, saved.Device.DeviceID2)
		fill(&d.Signature, saved.Device.Signature)
		fill(&d.Model, saved.Device.Model)
	}
	return nil
}

// The API.

// apiSource is a source as the API describes it, without its address.
type apiSource struct {
	ID                  int64   `json:"id"`
	Name                string  `json:"name"`
	Type                string  `json:"type"`
	Host                string  `json:"host"`
	Address             string  `json:"address"` // saved, missing or locked
	Enabled             bool    `json:"enabled"`
	MaxConnections      int     `json:"max_connections"`
	RefreshSeconds      int64   `json:"refresh_seconds"`
	UserAgent           string  `json:"user_agent"`
	Numbers             string  `json:"numbers"`
	CatchupZone         string  `json:"catchup_zone"`
	NewCategoriesHidden bool    `json:"new_categories_hidden"`
	GuideLogos          string  `json:"guide_logos"`
	PosterLookup        bool    `json:"poster_lookup"`
	PublicOnly          bool    `json:"public_only"`
	ShortName           string  `json:"short_name"`
	Channels            int     `json:"channels"`
	RefreshedAt         *string `json:"refreshed_at"`
	RefreshError        string  `json:"refresh_error"`
	// LastChange is the last read that changed its list of channels (D191);
	// nil while none is known.
	LastChange *apiListChange `json:"last_change"`
	// StreamLimit is what Overscan keeps to: MaxConnections, or the
	// account's limit where that is lower; 0 for no limit.
	StreamLimit int         `json:"stream_limit"`
	Account     *apiAccount `json:"account"`
	Guide       apiGuide    `json:"guide"`
	// Films and Series are what the reads of an Xtream, a Jellyfin or a Plex
	// source's films and series did (D63); nil for M3U sources.
	Films  *apiLibraryRead `json:"films"`
	Series *apiLibraryRead `json:"series"`
	// Posters is how far the lookup of its posters is (D183); nil while it
	// is off.
	Posters *apiPosters `json:"posters"`
	// Ahead is how far reading a portal's categories that are picked for
	// players is (D204); nil if none is.
	Ahead *apiAhead `json:"ahead"`
	// Categories says what the source brings of each kind of category that
	// it has, by kind: live, movies and series (D135); none for a folder.
	Categories map[string]apiBrings `json:"categories"`
}

// apiBrings is what a source brings of a kind of category.
type apiBrings struct {
	OnlyTicked bool `json:"only_ticked"`
	Listed     int  `json:"listed"` // the categories that its reads listed
	Ticked     int  `json:"ticked"` // of those, the ticked ones
	// Over is how many channels or titles of the categories that it brings
	// are left out because Overscan keeps no more of one source (D205).
	Over int `json:"over"`
}

// apiLibraryRead is what the reads of a source's films, or series, did.
type apiLibraryRead struct {
	ReadAt  *string `json:"read_at"`
	TriedAt *string `json:"tried_at"`
	Error   string  `json:"error"`
	Titles  int     `json:"titles"`
	// LastChange is the last read that changed the list, as a source's.
	LastChange *apiListChange `json:"last_change"`
}

// apiListChange is what a read changed in what a source brings.
type apiListChange struct {
	At   string `json:"at"`
	New  int    `json:"new"`
	Gone int    `json:"gone"`
}

func listChangeBody(c store.ListChange) *apiListChange {
	if c.At.IsZero() {
		return nil
	}
	return &apiListChange{At: c.At.UTC().Format("2006-01-02T15:04:05Z"), New: c.New, Gone: c.Gone}
}

func libraryReadBody(r store.LibraryRead) *apiLibraryRead {
	out := &apiLibraryRead{Error: r.Error, Titles: r.Titles, LastChange: listChangeBody(r.Changed)}
	if !r.ReadAt.IsZero() {
		t := r.ReadAt.UTC().Format("2006-01-02T15:04:05Z")
		out.ReadAt = &t
	}
	if !r.TriedAt.IsZero() {
		t := r.TriedAt.UTC().Format("2006-01-02T15:04:05Z")
		out.TriedAt = &t
	}
	return out
}

// apiGuide is what the last read of a source's guide found (D51).
type apiGuide struct {
	Listed     bool    `json:"listed"` // the source's playlist names a guide
	ReadAt     *string `json:"read_at"`
	Error      string  `json:"error"`
	Channels   int     `json:"channels"`
	Programmes int     `json:"programmes"`
}

// apiAccount is what an Xtream server says about a source's account.
type apiAccount struct {
	Status         string  `json:"status"`
	ExpiresAt      *string `json:"expires_at"`
	MaxConnections int     `json:"max_connections"`
	TimeZone       string  `json:"time_zone"`
}

// accountBody returns what the API says about an account, nil if nothing is
// known.
func accountBody(a store.SourceAccount) *apiAccount {
	if a.Status == "" {
		return nil
	}
	out := &apiAccount{Status: a.Status, MaxConnections: a.MaxConnections, TimeZone: a.TimeZone}
	if !a.ExpiresAt.IsZero() {
		t := a.ExpiresAt.UTC().Format("2006-01-02T15:04:05Z")
		out.ExpiresAt = &t
	}
	return out
}

var addressNames = map[store.AddressState]string{
	store.AddressSaved: "saved", store.AddressMissing: "missing", store.AddressLocked: "locked",
}

func sourceBody(s store.Source, reads libraryReads, brings map[int64][]bringSummary, posters map[int64]*posterLookup, aheads map[int64]*libraryAhead) apiSource {
	out := apiSource{ID: s.ID, Name: s.Name, Type: s.Type, Host: s.Host, Address: addressNames[s.Address], Enabled: s.Enabled,
		MaxConnections: s.MaxConnections, RefreshSeconds: int64(s.Refresh / time.Second), UserAgent: s.UserAgent,
		Numbers: s.Numbers, CatchupZone: s.CatchupZone, NewCategoriesHidden: s.NewCategoriesHidden, GuideLogos: s.GuideLogos,
		PosterLookup: s.PosterLookup,
		Posters:      postersBody(posters[s.ID]),
		Ahead:        aheadBody(aheads[s.ID]),
		PublicOnly:   s.PublicOnly,
		ShortName:    s.ShortName,
		Channels:     s.Channels,
		RefreshError: s.RefreshError,
		LastChange:   listChangeBody(s.Changed),
		StreamLimit:  s.StreamLimit(), Account: accountBody(s.Account),
		Guide: apiGuide{Listed: s.Guide.Listed, Error: s.Guide.Error, Channels: s.Guide.Channels, Programmes: s.Guide.Programmes}}
	if !s.Guide.ReadAt.IsZero() {
		t := s.Guide.ReadAt.UTC().Format("2006-01-02T15:04:05Z")
		out.Guide.ReadAt = &t
	}
	if !s.RefreshedAt.IsZero() {
		t := s.RefreshedAt.UTC().Format("2006-01-02T15:04:05Z")
		out.RefreshedAt = &t
	}
	if s.Settings().HasLibrary() {
		out.Films = libraryReadBody(reads[s.ID][store.KindMovie])
		out.Series = libraryReadBody(reads[s.ID][store.KindSeries])
	}
	out.Categories = map[string]apiBrings{}
	for _, b := range brings[s.ID] {
		n := s.Channels
		if b.Kind.Kind != store.KindLive {
			n = reads[s.ID][b.Kind.Kind].Titles
		}
		out.Categories[b.Kind.Path] = apiBrings{OnlyTicked: b.OnlyTicked, Listed: b.Listed, Ticked: b.Ticked, Over: b.Over(n)}
	}
	return out
}

// libraryReads is what the reads of the sources' films and series did, by
// source and kind.
type libraryReads map[int64]map[string]store.LibraryRead

func (a *Admin) libraryReads(ctx context.Context) (libraryReads, error) {
	list, err := a.store.LibraryReads(ctx)
	if err != nil {
		return nil, err
	}
	out := libraryReads{}
	for _, r := range list {
		if out[r.SourceID] == nil {
			out[r.SourceID] = map[string]store.LibraryRead{}
		}
		out[r.SourceID][r.Kind] = r
	}
	return out, nil
}

func (a *Admin) apiSources(w http.ResponseWriter, r *http.Request, _ store.AdminSession) {
	srcs, err := a.store.Sources(r.Context())
	if a.editAnswer(w, err) {
		return
	}
	reads, err := a.libraryReads(r.Context())
	if a.editAnswer(w, err) {
		return
	}
	brings, err := a.sourceBrings(r.Context(), srcs)
	if a.editAnswer(w, err) {
		return
	}
	posters, err := a.posterLookups(r.Context(), srcs)
	if a.editAnswer(w, err) {
		return
	}
	aheads, err := a.libraryAheads(r.Context(), srcs)
	if a.editAnswer(w, err) {
		return
	}
	out := make([]apiSource, len(srcs))
	for i, s := range srcs {
		out[i] = sourceBody(s, reads, brings, posters, aheads)
	}
	writeJSON(w, http.StatusOK, struct {
		Sources []apiSource `json:"sources"`
	}{out})
}

// writeSource answers with a source.
func (a *Admin) writeSource(w http.ResponseWriter, r *http.Request, status int, id int64) {
	src, err := a.store.Source(r.Context(), id)
	if a.editAnswer(w, sourceError(err)) {
		return
	}
	reads, err := a.libraryReads(r.Context())
	if a.editAnswer(w, err) {
		return
	}
	brings, err := a.sourceBrings(r.Context(), []store.Source{src})
	if a.editAnswer(w, err) {
		return
	}
	posters, err := a.posterLookups(r.Context(), []store.Source{src})
	if a.editAnswer(w, err) {
		return
	}
	aheads, err := a.libraryAheads(r.Context(), []store.Source{src})
	if a.editAnswer(w, err) {
		return
	}
	writeJSON(w, status, sourceBody(src, reads, brings, posters, aheads))
}

// apiSourceChange is the body of a request that adds or changes a source.
// What it leaves out stays as it is, or takes its default for a new source.
type apiSourceChange struct {
	Name                *string `json:"name"`
	Type                *string `json:"type"`
	URL                 *string `json:"url"`
	Username            *string `json:"username"`
	Password            *string `json:"password"`
	UserAgent           *string `json:"user_agent"`
	MaxConnections      *int    `json:"max_connections"`
	RefreshSeconds      *int64  `json:"refresh_seconds"`
	Numbers             *string `json:"numbers"`
	CatchupZone         *string `json:"catchup_zone"`
	Enabled             *bool   `json:"enabled"`
	NewCategoriesHidden *bool   `json:"new_categories_hidden"`
	GuideLogos          *string `json:"guide_logos"`
	PosterLookup        *bool   `json:"poster_lookup"`
	PublicOnly          *bool   `json:"public_only"`
	ShortName           *string `json:"short_name"`
	// Bring is what a new source brings: "every" category, as before, or
	// only those "ticked" once its first read lists them (D135). A source
	// that exists changes it at sources/{id}/categories/{kind}.
	Bring *string `json:"bring"`
	// A Stalker portal's box (D76).
	MAC       *string `json:"mac"`
	Serial    *string `json:"serial"`
	DeviceID  *string `json:"device_id"`
	DeviceID2 *string `json:"device_id2"`
	Signature *string `json:"signature"`
	Model     *string `json:"model"`
}

// changesSettings reports whether the body changes any of the source's
// settings, besides whether it is on and how new categories start.
func (c apiSourceChange) changesSettings() bool {
	return c.Name != nil || c.Type != nil || c.URL != nil || c.Username != nil || c.Password != nil ||
		c.UserAgent != nil || c.MaxConnections != nil || c.RefreshSeconds != nil || c.Numbers != nil || c.CatchupZone != nil ||
		c.PublicOnly != nil || c.MAC != nil || c.Serial != nil || c.DeviceID != nil || c.DeviceID2 != nil || c.Signature != nil || c.Model != nil
}

// newSettings returns the settings of a new source that the body describes:
// what it leaves out takes its default.
func (c apiSourceChange) newSettings() source.Settings {
	s := c.apply(source.Settings{})
	if c.MaxConnections == nil {
		s.MaxConnections = source.DefaultLimit(s.WithDefaults().Type)
	}
	return s
}

// keepJellyfinUser puts back the saved user of a Jellyfin source that stays
// one when the body leaves the user out, since "" means every library. A
// saved user that cannot be read stays out.
func (a *Admin) keepJellyfinUser(ctx context.Context, id int64, src store.Source, c apiSourceChange, s *source.Settings) {
	if c.Username != nil || src.Type != source.TypeJellyfin || s.Type != source.TypeJellyfin {
		return
	}
	if saved, err := a.store.SourceSettings(ctx, id); err == nil {
		s.Username = saved.Username
	}
}

// apply puts the body's settings over s.
func (c apiSourceChange) apply(s source.Settings) source.Settings {
	set := func(dst *string, v *string) {
		if v != nil {
			*dst = *v
		}
	}
	set(&s.Name, c.Name)
	set(&s.Type, c.Type)
	set(&s.URL, c.URL)
	set(&s.Username, c.Username)
	set(&s.Password, c.Password)
	set(&s.UserAgent, c.UserAgent)
	set(&s.Numbers, c.Numbers)
	set(&s.CatchupZone, c.CatchupZone)
	set(&s.Device.MAC, c.MAC)
	set(&s.Device.Serial, c.Serial)
	set(&s.Device.DeviceID, c.DeviceID)
	set(&s.Device.DeviceID2, c.DeviceID2)
	set(&s.Device.Signature, c.Signature)
	set(&s.Device.Model, c.Model)
	if c.MaxConnections != nil {
		s.MaxConnections = *c.MaxConnections
	}
	if c.RefreshSeconds != nil {
		s.Refresh = time.Duration(*c.RefreshSeconds) * time.Second
	}
	if c.PublicOnly != nil {
		s.PublicOnly = *c.PublicOnly
	}
	return s
}

func (a *Admin) apiAddSource(w http.ResponseWriter, r *http.Request, _ store.AdminSession) {
	var body apiSourceChange
	if !readJSON(w, r, &body) {
		return
	}
	if body.URL == nil || *body.URL == "" {
		apiError(w, http.StatusBadRequest, "bad_url", "A new source needs its address, url.")
		return
	}
	settings := body.newSettings()
	onlyTicked := false
	if body.Bring != nil {
		switch *body.Bring {
		case "every":
		case "ticked":
			onlyTicked = true
		default:
			apiError(w, http.StatusBadRequest, "bad_bring", `What a source brings is "every" category or only those "ticked".`)
			return
		}
	}
	id, err := a.addSource(r.Context(), settings, onlyTicked)
	if a.editAnswer(w, err) {
		return
	}
	ctx := r.Context()
	if body.Enabled != nil && !*body.Enabled {
		err = a.setSourceEnabled(ctx, id, false)
	}
	if err == nil && body.NewCategoriesHidden != nil {
		err = sourceError(a.store.SetNewCategoriesHidden(ctx, id, *body.NewCategoriesHidden))
	}
	if err == nil && body.GuideLogos != nil {
		err = a.setSourceGuideLogos(ctx, id, *body.GuideLogos)
	}
	if err == nil && body.PosterLookup != nil {
		err = a.setPosterLookup(ctx, id, *body.PosterLookup)
	}
	if err == nil && body.ShortName != nil {
		err = a.setSourceShortName(ctx, id, *body.ShortName)
	}
	if a.editAnswer(w, err) {
		return
	}
	a.writeSource(w, r, http.StatusCreated, id)
}

func (a *Admin) apiChangeSource(w http.ResponseWriter, r *http.Request, _ store.AdminSession) {
	ctx := r.Context()
	id, err := pathID(r)
	if a.editAnswer(w, err) {
		return
	}
	var body apiSourceChange
	if !readJSON(w, r, &body) {
		return
	}
	if body == (apiSourceChange{}) {
		apiError(w, http.StatusBadRequest, "bad_json", "Say what to change.")
		return
	}
	if body.Bring != nil {
		apiError(w, http.StatusBadRequest, "bad_bring", "Change what a source brings with PUT sources/{id}/categories/{kind}.")
		return
	}
	src, err := a.store.Source(ctx, id)
	if a.editAnswer(w, sourceError(err)) {
		return
	}
	if body.changesSettings() {
		settings := body.apply(src.Settings())
		for field, v := range map[string]*string{"url": body.URL, "username": body.Username, "password": body.Password,
			"mac": body.MAC} {
			// A Jellyfin source's user can be none: every library.
			if v != nil && *v == "" && !(field == "username" && settings.Type == source.TypeJellyfin) {
				apiError(w, http.StatusBadRequest, "bad_"+field, "Leave "+field+" out to keep the saved one.")
				return
			}
		}
		a.keepJellyfinUser(ctx, id, src, body, &settings)
		if a.editAnswer(w, a.updateSource(ctx, id, settings)) {
			return
		}
	}
	if body.Enabled != nil && a.editAnswer(w, a.setSourceEnabled(ctx, id, *body.Enabled)) {
		return
	}
	if body.NewCategoriesHidden != nil && a.editAnswer(w, sourceError(a.store.SetNewCategoriesHidden(ctx, id, *body.NewCategoriesHidden))) {
		return
	}
	if body.GuideLogos != nil && a.editAnswer(w, a.setSourceGuideLogos(ctx, id, *body.GuideLogos)) {
		return
	}
	if body.PosterLookup != nil && a.editAnswer(w, a.setPosterLookup(ctx, id, *body.PosterLookup)) {
		return
	}
	if body.ShortName != nil && a.editAnswer(w, a.setSourceShortName(ctx, id, *body.ShortName)) {
		return
	}
	a.writeSource(w, r, http.StatusOK, id)
}

// setSourceGuideLogos sets how a source's guide's icons are used as its
// channels' logos (D141).
func (a *Admin) setSourceGuideLogos(ctx context.Context, id int64, how string) error {
	if !store.ValidGuideLogos(how) {
		return badEdit(http.StatusBadRequest, "bad_guide_logos", `How its guide's logos are used is "none", "fill" or "first".`)
	}
	if err := a.store.SetSourceGuideLogos(ctx, id, how); err != nil {
		return sourceError(err)
	}
	a.log.Info("a source's guide's logos set in the admin", "source_id", id, "guide_logos", how)
	// The channels' logos to check change with it.
	a.guidesChanged()
	return nil
}

func (a *Admin) apiDeleteSource(w http.ResponseWriter, r *http.Request, _ store.AdminSession) {
	id, err := pathID(r)
	if a.editAnswer(w, err) {
		return
	}
	if _, err := a.deleteSource(r.Context(), id); a.editAnswer(w, err) {
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// apiRead is what reading a source found.
type apiRead struct {
	Channels int `json:"channels"`
	Added    int `json:"added"`
	Missing  int `json:"missing"`
	Removed  int `json:"removed"`
	// LeftOut counts the channels of categories that the source does not
	// bring (D135).
	LeftOut int `json:"left_out"`
}

// readBody is what the API says of a read of a source's channels.
func readBody(ch store.CatalogChanges) *apiRead {
	return &apiRead{Channels: ch.Added + ch.Updated, Added: ch.Added, Missing: ch.Missing, Removed: ch.Purged, LeftOut: ch.LeftOut}
}

func (a *Admin) apiRefreshSource(w http.ResponseWriter, r *http.Request, _ store.AdminSession) {
	id, err := pathID(r)
	if a.editAnswer(w, err) {
		return
	}
	ch, err := a.refreshSource(r.Context(), id)
	if a.editAnswer(w, err) {
		return
	}
	writeJSON(w, http.StatusOK, readBody(ch))
}

// apiTested is what a test of a source found.
type apiTested struct {
	Channels int         `json:"channels"`
	Skipped  int         `json:"skipped"`
	Account  *apiAccount `json:"account"` // what an Xtream server says about the account
	// Server is what a media server, Jellyfin or Plex, says about itself,
	// and Libraries the names of its libraries of films and series that
	// boxes would see.
	Server    *apiServer `json:"server"`
	Libraries []string   `json:"libraries"`
	// Folder is a folder's name, and Films and Series what it holds.
	Folder *apiFolder `json:"folder"`
}

// apiFolder is what a folder holds.
type apiFolder struct {
	Name   string `json:"name"`
	Films  int    `json:"films"`
	Series int    `json:"series"`
}

// apiServer is what a media server says about itself.
type apiServer struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

func testedBody(t catalog.Tested) apiTested {
	out := apiTested{Channels: t.Channels, Skipped: t.Skipped, Libraries: t.Libraries}
	if a := t.Account; a != nil {
		out.Account = accountBody(store.SourceAccount{Status: a.Status, ExpiresAt: a.ExpiresAt,
			MaxConnections: a.MaxConnections, TimeZone: a.TimeZone})
	}
	if s := t.Server; s != nil {
		out.Server = &apiServer{Name: s.Name, Version: s.Version}
	}
	if t.Folder != "" {
		out.Folder = &apiFolder{Name: t.Folder, Films: t.Films, Series: t.Series}
	}
	return out
}

func (a *Admin) apiTestNewSource(w http.ResponseWriter, r *http.Request, _ store.AdminSession) {
	var body apiSourceChange
	if !readJSON(w, r, &body) {
		return
	}
	if body.URL == nil || *body.URL == "" {
		apiError(w, http.StatusBadRequest, "bad_url", "Say which address to test, url.")
		return
	}
	settings := body.newSettings()
	if settings.Name == "" {
		settings.Name = "test"
	}
	t, err := a.testSource(r.Context(), 0, settings)
	if a.editAnswer(w, err) {
		return
	}
	writeJSON(w, http.StatusOK, testedBody(t))
}

func (a *Admin) apiTestSource(w http.ResponseWriter, r *http.Request, _ store.AdminSession) {
	id, err := pathID(r)
	if a.editAnswer(w, err) {
		return
	}
	var body apiSourceChange
	if r.ContentLength != 0 && !readJSON(w, r, &body) {
		return
	}
	src, err := a.store.Source(r.Context(), id)
	if a.editAnswer(w, sourceError(err)) {
		return
	}
	settings := body.apply(src.Settings())
	a.keepJellyfinUser(r.Context(), id, src, body, &settings)
	t, err := a.testSource(r.Context(), id, settings)
	if a.editAnswer(w, err) {
		return
	}
	writeJSON(w, http.StatusOK, testedBody(t))
}
