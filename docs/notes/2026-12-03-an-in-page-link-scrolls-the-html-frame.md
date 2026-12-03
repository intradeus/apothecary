# An in-page link scrolls the HTML frame

This corrects one line of
`2026-11-28-html-artifacts-render-in-a-sandboxed-frame-with-a-comment-bridge.md`:
"an in-page `#fragment` is left alone". Left alone, it takes the review
document away.

## Why

The HTML viewer shows a page as `<iframe srcdoc>`. A srcdoc document's base
URL is its parent's, so a page's `<a href="#risks">` resolves to the review
page's own URL plus `#risks`, not to `about:srcdoc#risks`. That is not a
same-document navigation for the frame: the browser loads the app into it,
the frame fires a second `load`, and `HtmlFrame` puts up "This page
navigated away from the document." A table of contents, a "back to top" —
every in-page link did it. The page cannot repair it with a `<base>`: the
frame's CSP sets `base-uri 'none'`.

`frameAgent.test.ts` pinned the bug: it expected a click on `#risks` not to
be prevented, and jsdom runs no navigation, so the test never showed what
happened next.

The owner chose to keep only in-page links inside the frame; a link to
elsewhere still opens in a new tab.

## What now

The frame agent (`frameAgent.ts`, `onFragment`) listens for clicks on the
frame's window, in the bubble phase. For a click on an `<a>` whose `href`
attribute starts with `#`, and that the page has not already prevented, it
prevents the navigation and scrolls to the target, found as the HTML spec
finds the indicated element:

- `#` alone: the top of the page;
- an element with that `id`, else the first `<a name>` with it; the fragment
  as written first, then percent-decoded (a malformed escape only drops the
  decoded try);
- no element and the fragment is `top` (any case): the top of the page;
- no element at all: nothing scrolls, and the frame still does not navigate.

The target's `scrollIntoView()` takes no options, so the page's own
`scroll-behavior` applies; the existing `scroll` listener posts the new
position, so the review page keeps it as before.

Options not taken:

- a `<base href="about:srcdoc">` in the page: `base-uri 'none'` refuses it,
  and loosening it lets a page re-root its links;
- setting `location.hash` instead of scrolling: it would give the page
  `:target` and `hashchange`, but whether a browser treats it as a
  same-document navigation in an opaque-origin srcdoc is unverified, and
  where it does not, the frame is lost again;
- preventing in the capture phase, as for links to elsewhere: a page's
  script that handles its own `href="#…"` (tabs) would lose to it.

What a page loses, accepted: no `:target` styling and no `hashchange` event.
What escapes the agent: a page script that stops the click's propagation
without preventing it, or a window click listener the page registers after
the agent; `<area href="#…">` and a middle-click. The away notice and its
reload still cover those.

## Tests

`cpui/src/lib/review/frameAgent.test.ts`, `links`: an in-page link clicked
on a child is prevented and scrolls to its `id`, opening nothing; `#` and a
missing `#top` scroll the window to the top; an `id="top"` wins over the
top; an `<a name>` and a percent-decoded `id` are found; a malformed escape
and a missing target are prevented with no scroll; a link the page prevents
itself is left to it. `stops listening once stopped` and `runs as source
text, every function standing alone` cover the new listener too.
