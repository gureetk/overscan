# The admin's web files

The admin's pages (D14, D44) are Go templates, rendered by `internal/admin` and embedded in the binary with the rest of `web/`. Nothing here needs building.

| Path | What |
| --- | --- |
| `templates/layout.html` | The layout of every page: the bar with the tabs, or on a phone the bar with the page's name and the tabs along the bottom; the switch between the pages of a tab; the alerts, the logo mark and the icons. `internal/admin/tabs.go` lists the tabs and which pages belong to each. |
| `templates/*.html` | One file per page; each defines `content` for the layout, `side` if a list stands beside it, and `panel` if what is open shows at its right. |
| `templates/settings-side.html` | The list at the side of the pages of *Settings*, and the row of a setting that is on or off. `internal/admin/settings_pages.go` lists the pages. |
| `templates/channels-side.html` | What the pages of *Channels* share: the playlist, its categories and what to sort out at the side, the views at the right of the title, and both as one choice on a phone. `internal/admin/channels_side.go` fills it. In the pages, a lineup is a playlist and its groups are categories (D188); the store, the API and the names of files and paths keep `lineup` and `group`. |
| `templates/people-side.html`, `people-parts.html` | What the pages of *People* share: everyone and who waits to join at the side, the same as one choice on a phone, and what a TV app asks for. `internal/admin/people.go` fills it. In the pages, an account is a person (D190); the store, the API and the names of files and paths keep `account`. |
| `templates/sources-side.html`, `source-form.html` | What the pages of *Sources* share: the sources, the household's own guides and the logo packs at the side, the same as one choice on a phone, what can be added, and the buttons; and the form of what a source is and where it is read. `internal/admin/sources_side.go` fills the side (D191). |
| `templates/tvguide.html` | The TV guide of a playlist, along `internal/admin/timeline.go`'s hours, which *Home* uses too; `internal/admin/tvguide.go` fills it (D193). |
| `templates/library-side.html` | What the pages of *Library* share: the films and the series by their shelves, and what to sort out, at the side, and the same as one choice on a phone. `internal/admin/library_pages.go` fills it (D192). |
| `static/admin.css` | The styles (D187), dark or light with the browser. The colours are named at the top, once for each. |
| `static/admin.js` | Small helps that the pages work without: filtering the categories, ticking every channel, marking the channel open in the panel, copying an address, keeping what is open while *Home* asks for itself again, closing menus and keeping them on the screen, choosing a category on a phone. |
| `static/fonts/` | Radio Canada, by the Radio-Canada Project Authors, under the SIL Open Font License 1.1 (`OFL.txt`). `radio-canada.woff2` is made from [the variable font in Google Fonts](https://github.com/google/fonts/tree/main/ofl/radiocanada) with fontTools: the normal width alone, the weights from 400 to 700, and the Latin letters, accents and marks. |
| `static/lockup.svg` | The mark and the name, `docs/logo/overscan-lockup-on-dark.svg` with its coordinates rounded, for the bar and the sign-in page (Apache-2.0). |
| `static/icon.svg` | The Overscan icon from `docs/logo`, as the favicon (Apache-2.0). |
| `static/vendor/` | Files from other projects, listed below. |

Static files are served at `/admin/static/` with a hash of their content in the address, so a browser keeps a file until it changes. The admin runs in desktop browsers, so its scripts need not be ES5, and `tools/check-es5.sh` leaves them out.

Pages carry a strict content security policy: scripts and styles come only from these files, never inline. htmx is configured to match, in `templates/layout.html`: no indicator styles of its own, no `eval`, no history kept in the browser's storage.

## Vendored files

| File | From | Licence |
| --- | --- | --- |
| `static/vendor/htmx-2.0.11.min.js` | [htmx](https://htmx.org) 2.0.11: `dist/htmx.min.js` of the npm package `htmx.org`, whose tarball has the integrity `sha512-Thx/WtpeOQqSrqBCw/A1cwGJGg4UrVa3+sW0GmrM3p4gJgO89ecH4qtbnyzDDWFvBTqjnIMCgELTNt636dtamA==` | 0BSD ([LICENSES/0BSD.txt](../../LICENSES/0BSD.txt)) |

Each vendored file starts with two comment lines, its SPDX licence identifier and where it came from; the rest of the file is the original, unchanged. To check htmx against the original, whose SHA-256 is `d6fdc75f204e6bdefa99b69bf1e6d4ac69b8a364f77929f45c13476b4000f717`:

    tail -n +3 web/admin/static/vendor/htmx-2.0.11.min.js | sha256sum

To update it, fetch the new version with `npm pack htmx.org@VERSION`, check the tarball's integrity against `npm view htmx.org@VERSION dist.integrity`, replace the file under its new name with the two comment lines on top, and change the name in `templates/layout.html` and the version, integrity and checksum here.
