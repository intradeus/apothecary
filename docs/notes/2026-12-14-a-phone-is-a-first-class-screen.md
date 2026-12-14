# A phone is a first-class screen

## Why

The UI was built for a 1440px desktop. On a phone (390×844) it still
reflowed into one column, but everything kept its desktop size: 11–13px
type, 24–29px controls (32 of 33 controls on a run page under 32px), every
id, hash, cost and timestamp a desktop row shows, and list and detail
stacked in one scroll (the inbox put the selected ping below the list).
There were six breakpoints in use (700, 720, 760, 900, 1000, 1180) and no
rule for touch. The standard now lives in `docs/frontend-standards.md`,
"Mobile"; this note records the choices behind it.

## What now

- **Two axes.** Layout follows the width (760px phone, 1000px narrow,
  1180px wide, nothing else); target size follows the pointer,
  `(pointer: coarse)`. A tablet in landscape gets 44px targets in a
  desktop layout; a narrow desktop window keeps mouse-sized controls.
- **The shared layer does most of it.** The phone steps the `--fs-*`
  tokens up once in `tokens.css` (body 15px, smallest 12px, fields 16px
  so iOS doesn't zoom on focus); a coarse pointer raises `--hit` to 44px,
  and `components.css` gives every button, tab, segmented option, menu
  item, row and field that minimum height. A component written with tokens
  and shared classes is mostly right without a line of its own.
- **Less, not smaller.** `.wide-only` marks what a phone leaves out (ids
  beside a title, a second timestamp, costs, legends); a row keeps its
  title, its state and its one action. Each feature applies it.
- **Popover stays anchored on a phone** and spans the screen width,
  flipping to the side with room, rather than docking to the bottom as an
  action sheet: several popovers hold a field, and a bottom-fixed panel
  sits under the iOS keyboard. `Modal` does rise from the bottom (its
  fields are near its top, and it scrolls).
- **Breadcrumbs** become one link up on a phone, and nothing on a page
  right under the root: the tab bar is the way back there.
- **`dvh`, never `vh`**: a phone's `vh` includes its hidden browser bars,
  so a full-height thing hid under them. The shell takes the safe-area
  insets (`viewport-fit=cover`) and publishes `--tabbar-h` for what sits
  above the tab bar.
- **`viewport` in code** (`$lib/ui/viewport.svelte`) only where structure
  changes (one pane instead of two); a style change stays in CSS.

- **Per feature**, the choices that aren't obvious from the code:
  - **Inbox:** on a phone, picking a ping is a `pushState` entry, so the phone's own Back returns to the list. A desktop pick still replaces the URL.
  - **Run page:** the compact desk fills what the header leaves, instead of a full screen of height under a page that scrolls. With two scrollers the docked ping sat below the fold, under the tab bar. On a phone the docked ping is folded to one line with Answer.
  - **Review:** a finger dragging selection handles fires no `touchend`. A selection that rests for 600ms under a coarse pointer opens the comment box.
  - **Flow editor:** on a phone the canvas is a list of stages, each opening the inspector in a sheet. Graph editing says it needs a larger screen.
  - **Focus:** nothing focuses a field on its own on a phone, because that opens the keyboard. The command palette is the exception: it was opened to search.
  - **Assistant:** no corner button on a phone. It sat over every page, where the thumb reaches, and pushed footers up to keep clear of it (`--fab-clear-*`, now 0 on a phone). The More drawer opens it, always as the whole screen: a card above a button that isn't there had nothing to unfold from.
  - **Main action:** a header's primary button is its glyph alone at the top right (`.page-action`, the label kept for a screen reader in `.page-action-label`). Its text pushed the title onto a second row. A ticket list's New moves to the filter row beside Refresh, which is where a list's controls already are.
  - **Segmented and tabs:** `all: unset` left their options `content-box`, so a 44px `min-height` plus padding came to 54px inside a 44px strip and the selected bead spilled out. They are `border-box` now, and a segmented option fills its strip (`--hit` less the inset) rather than being 44px itself.
  - **Edge to edge:** the 8px of backdrop each side of every window cost width and read as a desktop shrunk. On a phone `.page` and the `.bleed` strips above it lose their margin and corners; the floating tab bar is the one island left.
  - **Small buttons:** `.btn-sm` is 36px under a finger, not 44. A row's own button (the desk's Review plan.md) sits in a row that is a stretched link already, and at 44px it outweighed the question it acts on.
  - **The sidebar scrolls** as one (its head, the nav, the workshops) on every screen, with the capacity and the person pinned below. Only the workshop list scrolled before, so a tablet's 44px targets left it no height and nothing scrolled at all.
  - **Reading room:** where a page is for reading, the reading gets the height.
    - The review page is one scroll on a phone: the file at its full height, then the review panel, with the foot staying put. A file used to sit in a small scroller of its own above the panel.
    - The run page has no row of controls on a phone. Its primary control is a glyph at the header's top right, and the rest (Abort…, the workspace's entries) sit in the one Workspace menu beside it.
    - The flow editor keeps Save and one More menu top right, with the Graph/Agents/YAML switch in a full-width strip under the header.
  - **Say it once:** a ping row's question wraps to two lines on a phone, and the run's title under it goes when the question already contains it (`repeatsTitle` in `core/ping.ts`).
  - **Ticket page:** with runs, they come right under the tracker's fields on a phone, before the goal and the history: they are what is happening now.
  - **Filters in two rows:** a ticket list's search, then its selects with Refresh (a glyph) and New. An artifact row shows what it was made for under its name, the column for it being a wide screen's.
  - **More comes first in the tab bar** (More, Desk, Inbox, Runs, Tickets): it opens the drawer, which comes out from the left, so the button sits on that side.
  - **Tab bar:** the icons sit in one fixed box at one size, with the inbox count on the icon's corner. Before, the glyphs' artwork filled their box unevenly and the count hung off the label's width.

## What holds it

- `scripts/check-tokens.mjs` rule 6 (an `@media` width other than the
  three breakpoints fails; `@container` is free) and rule 7 (`vh`).
- `src/lib/ui/viewport.svelte.test.ts`; `asPhone()` in `$test/helpers`
  for each structural phone change (`Breadcrumbs.test.ts`,
  `Popover.test.ts` "on a phone", `AssistantDock.test.ts` "on a phone,
  opens … as the whole screen", and the features' own); `SidebarHead`
  and `Sidebar` tests for the drawer's Assistant; `TicketList` and
  `TicketsTab` tests for the action beside Refresh.
- jsdom has no layout: the sizes themselves are checked by eye at
  390×844 and 320 wide.
