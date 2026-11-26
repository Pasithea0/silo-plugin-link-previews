# Link Previews for Silo

Rich link previews for Silo items shared outside Silo.

A link to `https://your-silo/item/movie-tmdb-1340206` shows up in Discord, Slack,
Telegram, Signal, WhatsApp or iMessage as a bare URL with the title "Silo": the
item page needs a signed-in session, and the chat client's crawler has none.
This plugin adds a **public preview page** per item, so the crawler can read a
title, a year, an overview and artwork, while a person opening the same link
lands on the item itself.

```
https://your-silo/api/v2/plugin-content/plugins/<id>/p/movie-tmdb-1340206
        │                                                └── what a crawler reads
        └── the host's plugin content mount
```

**The item link itself cannot be given a preview.** A plugin is only reachable
under its own path (`/api/v2/plugin-content/plugins/<id>/…`), so `/item/<id>`
keeps serving the app shell with no tags. Making `/item/…` and other pages
preview natively is a change to Silo's own frontend handler, not something a
plugin can do — see [Limitations](#limitations).

## Server card

A preview link that is not an item — `/p/site`, the bare `/p/`, and the fallback
for anything a shared link points at that is not an item — renders the server
itself: the site name, a one-line description and the Silo logo, which the
plugin serves from `/assets/site.png`. Both are configurable, and the logo can
be swapped for any absolute image URL.

## What a preview shows, and what it does not

The page is built from **the content ID in the URL** and **public TMDB
metadata**. Nothing else.

| | |
|---|---|
| Title, year, overview, artwork | TMDB |
| Artwork host | `image.tmdb.org` (the crawler never touches your server for it) |
| Reply for an item you have | identical to the reply for an item you do not have |
| Library rows, files, watch state, users | never read |

That last row is the point. A preview route that answered only for items in the
library would be an oracle: anyone who can reach it could walk TMDB IDs and
learn exactly what a server holds. So by default this plugin answers for any
well-formed ID.

`require_library_item` changes that trade-off on purpose — turn it on only if
you want previews to 404 for items you do not have, and accept that the route
then tells people what you have.

## Install

A plugin package is the `plugin` binary (its manifest is embedded) or a zip with
`plugin` + `manifest.json` at the root.

```sh
make build          # ./plugin for this machine
make package        # dist/*.zip for linux/amd64, linux/arm64, darwin/arm64
```

Then, in Silo: **Admin → Plugins → Install**, upload `plugin` (or the zip), and
open **Link Previews**.

## Configure

### TMDB credential (required)

Link Previews needs a key of its own — a **v4 read access token** (the long
`eyJ…` JWT) or a **v3 API key** (32 hex characters), from your TMDB account
under *Settings → API*. This is separate from the key Silo's own metadata
provider uses; plugins cannot read host settings.

Use **Test configuration** to check it before saving.

### Public URL (needed for the logo and absolute links)

**Admin → Settings → General → Network → Public URL**, or `server.public_url`.
Set it to whatever clients reach this server at — a Tailscale name counts, and
the previewer does not have to be a crawler on the internet: Signal, for one,
fetches previews on the device you are using.

Preview pages get `og:url` and the site card gets its logo from this address.
Without it the pages still render and item previews still work (TMDB artwork is
already absolute) — only `og:url` and the site card's logo are missing. The
setting is marked restart-required in Silo.

The **link the picker gives you never depends on this setting**: it is built on
the host of the URL you paste, so a link copied on a LAN address and sent over a
Tailscale name (or the other way round) still resolves for whoever opens it.

### Settings

| Key | Default | Meaning |
|---|---|---|
| `tmdb.api_key` | — | TMDB v3 API key |
| `tmdb.read_token` | — | TMDB v4 read access token (wins over the API key) |
| `tmdb.language` | `en-US` | Metadata language |
| `previews.site_name` | `Silo` | Label above the title; the title of the server card |
| `previews.site_description` | `Self-hosted media server.` | Body text of the server card |
| `previews.site_image_url` | — | Image for the server card; empty uses the bundled logo |
| `previews.prefer_backdrop` | `true` | Landscape art for banner-style previews, poster otherwise |
| `previews.require_library_item` | `false` | Only answer for items in the library (see above) |
| `previews.cache_ttl_seconds` | `3600` | `Cache-Control` lifetime; also the in-memory answer cache |
| `previews.max_requests_per_second` | `5` | Public route rate limit (members are never limited) |

## Routes

| Path | Access | Purpose |
|---|---|---|
| `GET /p/<content id>` | public | The Open Graph page. Sends a browser to `/item/<content id>`; a crawler reads the tags and stops. |
| `GET /p/site`, `GET /p/` | public | The server's own card: site name, description, logo. |
| `GET /assets/site.png` | public | The bundled logo the server card points at. |
| `GET /api/card?item=<content id>` | authenticated | The same card as JSON, for the picker page. |
| `GET /` | authenticated, navigable | Picker: paste an item link, copy the preview link. The link is built on the pasted link's host, falling back to the address the page is open on. |

Content IDs are Silo's own: `movie-…`, `series-…`, `season-…`, `episode-…`, with
a `tmdb`, `imdb` or `tvdb` provider. IMDb and TVDB IDs are mapped to TMDB
through `/3/find`, so a `series-tvdb-…` link previews like any other.

## Rate limiting and caching

The public route is the only one the internet can reach, so it is bounded:
answers are cached in memory (bounded at 4096 entries, `cache_ttl_seconds`),
and requests over `max_requests_per_second` get `429`. One upstream lookup per
distinct ID per TTL is the worst case, not one per request.

## Development

```sh
make test                     # unit tests, no network
make lint

# End-to-end, driving the built binary the way the host does, live against TMDB:
go build -o plugin . && go run ./tools/preview-e2e \
  -plugin ./plugin -item movie-tmdb-1340206 -read-token "$TMDB_READ_TOKEN"
```

`tools/preview-e2e` starts the plugin over go-plugin, sends `Configure`, calls
the configuration check, and then calls the routes — the closest thing to a
host that runs without a Silo instance.

## Limitations

- **`/item/…` and root pages cannot preview through a plugin.** The plugin
  route namespace is the only path a plugin controls. Native previews for those
  URLs need Silo itself to render tags in its SPA shell — an upstream change,
  or a fork with its own image.
- **There is no share button in Silo's item page.** Plugins cannot inject UI
  into the item page today, so sharing is: copy the item URL from the address
  bar, paste it into **Link Previews**, copy the preview link. A host-side
  "copy preview link" action would remove that step.
- **One link per item.** The preview link is not the item link; paste the
  item link and the picker converts it.
- **TVDB IDs** are resolved through TMDB's mapping. A show TMDB does not know,
  or one mapped only by TVDB, has no preview.
- **Local items** (`local-<hex>`) have no external identity and no preview.

## License

MIT.
