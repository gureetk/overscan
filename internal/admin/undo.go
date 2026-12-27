// SPDX-License-Identifier: AGPL-3.0-or-later

package admin

import (
	"context"
	"fmt"
	"math/rand/v2"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"overscan.gureet.ca/internal/store"
)

// Undo (D197): a change to many channels, categories, rules, shelves or
// titles at once says what it did with a button that takes it back. The
// routes that undoable wraps read what is set before the change, and the
// page that says what was done, whichever it is, works out what the change
// did and offers to undo it.

const (
	// maxUndo is how many changes can be undone, the latest ones.
	maxUndo = 20
	// undoFor is how long after a change it can be undone.
	undoFor = time.Hour
)

// undoList holds the changes that can be undone, and what the next page of a
// session says of one that was. It is kept in memory: after a restart, no
// earlier change can be undone.
type undoList struct {
	mu      sync.Mutex
	changes []undoEntry
	said    map[int64]string // by session: what its next page says
}

type undoEntry struct {
	id   int64
	at   time.Time
	undo *store.Undo
}

// add keeps a change, and returns the ID to undo it by.
func (l *undoList) add(u *store.Undo, now time.Time) int64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.drop(now)
	if len(l.changes) >= maxUndo {
		l.changes = slices.Delete(l.changes, 0, len(l.changes)-maxUndo+1)
	}
	// Not counted from 1, so that a page from before a restart does not
	// undo another change.
	e := undoEntry{id: rand.Int64(), at: now, undo: u}
	l.changes = append(l.changes, e)
	return e.id
}

// take returns a change to undo, which cannot be undone again, or nil.
func (l *undoList) take(id int64, now time.Time) *store.Undo {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.drop(now)
	for i, e := range l.changes {
		if e.id == id {
			l.changes = slices.Delete(l.changes, i, i+1)
			return e.undo
		}
	}
	return nil
}

// drop forgets the changes of too long ago.
func (l *undoList) drop(now time.Time) {
	l.changes = slices.DeleteFunc(l.changes, func(e undoEntry) bool { return now.Sub(e.at) > undoFor })
}

// say keeps what a session's next page says.
func (l *undoList) say(session int64, text string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.said == nil {
		l.said = map[int64]string{}
	}
	l.said[session] = text
}

// saidTo returns what a session's next page says, once.
func (l *undoList) saidTo(session int64) string {
	l.mu.Lock()
	defer l.mu.Unlock()
	text := l.said[session]
	delete(l.said, session)
	return text
}

type undoKey struct{}

// undoable lets what a form changes be undone, within the scope that it can
// reach. A form that only asks for a preview changes nothing.
func (a *Admin) undoable(scope func(*http.Request) (store.UndoScope, error), fn signedInFn) signedInFn {
	return func(w http.ResponseWriter, r *http.Request, s store.AdminSession) {
		if r.PostFormValue("action") != "preview" {
			sc, err := scope(r)
			var before *store.Snapshot
			if err == nil {
				before, err = a.store.Snapshot(r.Context(), sc)
			}
			if err == nil {
				r = r.WithContext(context.WithValue(r.Context(), undoKey{}, before))
			} else {
				a.log.Warn("cannot offer to undo a change", "error", err)
			}
		}
		fn(w, r, s)
	}
}

// The scopes of the forms.

func (a *Admin) lineupScope(r *http.Request) (store.UndoScope, error) {
	id, err := a.lineupID(r.Context())
	return store.UndoScope{Lineup: id}, err
}

func shelvesScope(kind string) func(*http.Request) (store.UndoScope, error) {
	return func(*http.Request) (store.UndoScope, error) { return store.UndoScope{Shelves: kind}, nil }
}

func titlesScope(r *http.Request) (store.UndoScope, error) {
	var out store.UndoScope
	for _, text := range r.PostForm["ids"] {
		if id, err := strconv.ParseInt(text, 10, 64); err == nil {
			out.Titles = append(out.Titles, id)
		}
	}
	return out, nil
}

// offerUndo adds to a page that says what a change did the button that
// undoes it, and to the page after an undo what came of that.
func (a *Admin) offerUndo(r *http.Request, v *view) {
	if v.Session == nil || v.Error != "" {
		return
	}
	if v.Notice == "" {
		if r.Method == http.MethodGet {
			v.Notice = a.undos.saidTo(v.Session.ID)
			v.Undone = v.Notice != ""
		}
		return
	}
	before, ok := r.Context().Value(undoKey{}).(*store.Snapshot)
	if !ok {
		return
	}
	u, err := a.store.Since(r.Context(), before)
	if err != nil {
		a.log.Warn("cannot offer to undo a change", "error", err)
	}
	if u != nil {
		v.Undo = a.undos.add(u, a.now())
	}
}

// undoForm takes a change back, and shows the page that it was made on
// again.
func (a *Admin) undoForm(w http.ResponseWriter, r *http.Request, s store.AdminSession) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		a.notFound(w, r)
		return
	}
	said := "Undone."
	if u := a.undos.take(id, a.now()); u == nil {
		said = "This can no longer be undone."
	} else if kept, err := a.store.TakeBack(r.Context(), u); err != nil {
		a.log.Error("cannot undo a change", "error", err)
		said = "Something went wrong; the server's log says what."
	} else {
		a.log.Info("a change undone in the admin", "left", kept)
		if kept > 0 {
			said = fmt.Sprintf("Undone, but for %s that changed again since.", inWords(kept))
		}
	}
	a.undos.say(s.ID, said)
	http.Redirect(w, r, pageBefore(r), http.StatusSeeOther)
}

// pageBefore is the admin's page that a form was sent from, or Home.
func pageBefore(r *http.Request) string {
	from := r.Header.Get("HX-Current-URL")
	if from == "" {
		from = r.Referer()
	}
	u, err := url.Parse(from)
	if err != nil || u.Host != r.Host || !strings.HasPrefix(u.Path, "/admin/") {
		return "/admin/"
	}
	return u.RequestURI()
}
