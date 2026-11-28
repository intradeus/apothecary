# HTML artifacts render in a sandboxed frame with a comment bridge

A flow's `plan.html` (any `.html`/`.htm`, or a snapshot served as
`text/html`) opens in the review page as the page itself, its CSS and
scripts running, and stays commentable: a selection opens the composer, the
highlight is exact, the outline lists its headings, the scroll position is
kept and a submitted review finds its comments again.

## Why

The ticket decided an inline render: parse, split into blocks, sanitise
with a DOMPurify allowlist, no script, no remote resource. At the plan gate
the owner asked for more: agents write HTML plans with working controls and
web fonts, so the page must run script and load from the network. Script
inline in the app's document would run as the app, with its session; no
sanitiser can allow it. So the page goes in a sandboxed iframe, and the
owner settled the two choices that follow: any https GET may load, and a
script of ours inside the frame carries comments out over `postMessage`, in
a strict shape.

A shadow root was ruled out for the same reason as in the ticket, and an
iframe *with* `allow-same-origin` would hand the page the app's origin.

## What now

- **The frame** (`HtmlFrame.svelte`): `<iframe srcdoc>` with
  `sandbox="allow-scripts allow-popups allow-popups-to-escape-sandbox"`,
  never `allow-same-origin`, `allow-top-navigation*`, `allow-forms` or
  `allow-modals`, `referrerpolicy="no-referrer"` and no `allow=`
  delegation. The opaque origin means the page cannot read the app's DOM,
  storage or cookies, and the response of any request it makes to the app is
  unreadable to it. The session cookie is `SameSite=Lax`, so it is not sent
  from the cross-site frame, and the API's `sameOrigin`/`sameOriginUpgrade`
  refuse its writes and WebSocket upgrades. The srcdoc is an attribute
  value Svelte escapes; no `{@html}` is involved.
- **What the page gets** (`frameBridge.ts` `frameDoc`), right after its
  doctype (standards mode kept) or first: a CSP meta,
  `default-src https: data: blob: 'unsafe-inline' 'unsafe-eval';
  form-action 'none'; base-uri 'none'` (the sandbox is the boundary; this
  only fixes the network: https, never plain http, no form posts); a
  `no-referrer` meta (a srcdoc page would otherwise send the app's URL as
  its `Referer`); and the frame agent's script. Its settings are JSON with
  `<` escaped, so the script cannot be closed early.
- **The frame agent** (`frameAgent.ts`) is one function written into the
  page as source text, so it references nothing outside its body; it is
  handed the window, a `post` bound to the parent at startup, its settings,
  and reviewDoc's own `textOffset`, `rangeAt` and `locate`. Its anchors are
  offsets into the body's text as one block (`startBlock`/`endBlock` 0), so
  the review page's `CommentAnchor` and drafts are unchanged. It posts
  `ready`, `select` (quote, nearest heading, anchor, rectangle), `outline`
  (after start and after mutations that change the headings), `located` and
  `scroll`; it takes `locate`, `paint` (Custom Highlight API in its own
  document, colours from the parent's `--brand`), `jump`, `reveal`,
  `scrollTo` and `clear`, only from `event.source === parent`. A click on a
  link to elsewhere is prevented and opened in a new tab, the web and
  `mailto:` only, so the review document never navigates away; an in-page
  `#fragment` is left alone.
- **The trust model.** The page's scripts share the agent's realm, so they
  can post look-alike messages: the parent can tell which frame sent one,
  never which script. `parseFrameMessage` is the only door: the source must
  be that frame's `contentWindow`, the origin `'null'`, the shape exact per
  kind (a plain object of the exact keys, no extra, inherited or
  `__proto__` key), every string capped (quote 4096, heading 512, id 64),
  offsets integers in `[0, 1e8]`, rectangles finite, outlines at most 1000
  entries of level 1–6, and a `located` id one of those last sent. What
  passes is shown as escaped text. The composer, the comment and Submit stay
  in the parent behind the reviewer's click, so the worst a forged message
  does is a misleading quote or heading, or a composer opening uninvited.
  **Comment bodies never enter the frame**: it is sent quotes and anchors,
  the page's own text.
- **A page that navigates itself away** (a second `load`) loses the agent:
  the frame says so (`doc.frameLeft`) and offers a reload.
- **Optional lines.** A comment on a page carries its quote and heading but
  no source lines. `isWholeFile` is now "no lines and no quote", and the
  engine's `renderReview` writes such a passage as `[§ Heading]` and the
  quote, or the bare quote; never `[the whole file]`. A verdict comment
  with a quote and no `line` now reads the same way. Old drafts' whole-file
  comments have no quote, so they stay whole; the API's `start_line` was
  already optional.
- **Dropped from the ticket:** the DOMPurify sanitiser (`core/html.ts`), the
  `parse5` block splitter (`htmlDoc.ts`), `HtmlDoc.svelte`, the ESLint
  `{@html}` widening and the `.html` source lines. With the frame as the
  boundary they would only break the page; `dompurify` and `parse5` are
  not added. `serveFile` still serves `text/html` as an attachment under
  `default-src 'none'; sandbox`: opening a snapshot's URL downloads it.
- The parent module is `frameBridge.ts`, not the plan's `htmlFrame.ts`:
  beside `HtmlFrame.svelte` its test would differ from the component's only
  by case, which `check-tests` refuses.

Accepted by the owner: any https GET lets a page learn when and from where
it is read, and send out its own content or what the reviewer types into
it. j/k and the composer's click-outside do not fire while focus is in the
frame. Forms do not submit.

## Tests

`frameBridge.test.ts` (the sandbox flags, the CSP, where `frameDoc` puts
its part and that it holds no early `</script`, the injected script running,
and `parseFrameMessage` refusing every malformed, oversized, prototype-laden
or unsent shape); `frameAgent.test.ts` (selection, outline, locate, paint,
commands, links, the source check, `stop()`, and every function run again
from its source text alone); `HtmlFrame.test.ts` (the iframe's attributes,
none of a hostile page's markup in the app's document and a spied global
never called, messages kept only from the frame at origin `null`, the away
notice); the HTML cases in `FileView`, `DocReview` (no comment body ever
posted into the frame), `ReviewHistory`, `Outline`, `CommentList`,
`files.svelte` and `reviewDoc` tests; `internal/engine/review_test.go`
`TestAPassageWithoutLinesIsPlacedByItsQuote`. jsdom runs no srcdoc and lays
nothing out: the rendering, highlights, scrolling and isolation in a real
browser rest on a manual check with `task dev:up`.
