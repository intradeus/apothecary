<script lang="ts">
	// The app shell (DESIGN §5): the grainy backdrop behind everything, then
	// the sidebar and the main column the pages fill.
	// On a phone the sidebar becomes a sheet (flick it away) and the nav a
	// bottom tab bar whose bead slides between tabs.
	//
	// Before any of it: who is here (TODO 25). The session check decides
	// between the setup page (no account yet), the sign-in page, and the app;
	// a 401 later drops back to sign-in in place, so a deep link survives.
	import '../app.css';
	import Glyph from '$lib/ui/Glyph.svelte';
	import favicon from '../assets/mark/svg/apothecary-tile-primary.svg?url';
	import faviconPng from '../assets/app-icons/favicon-32x32.png?url';
	import { goto, afterNavigate } from '$app/navigation';
	import { onMount, untrack } from 'svelte';
	import { fleet } from '$lib/app/fleet.svelte';
	import { prefs } from '$lib/app/prefs.svelte';
	import { session } from '$lib/app/session.svelte';
	import { i18n, t } from '$lib/i18n/index.svelte';
	import { NAV, navByChord } from '$lib/app/nav';
	import { activeDesk } from '$lib/desk/active.svelte';
	import Noise from '$lib/ui/Noise.svelte';
	import ConfirmHost from '$lib/ui/ConfirmHost.svelte';
	import Toaster from '$lib/ui/Toaster.svelte';
	import Sheet from '$lib/ui/Sheet.svelte';
	import ErrorCard from '$lib/ui/ErrorCard.svelte';
	import Loading from '$lib/ui/Loading.svelte';
	import { bump, indicator } from '$lib/ui/motion';
	import Sidebar from '$lib/shell/Sidebar.svelte';
	import CommandPalette from '$lib/shell/CommandPalette.svelte';
	import AssistantDock from '$lib/assistant/AssistantDock.svelte';
	import { assistant } from '$lib/assistant/assistant.svelte';
	import FabCorner from '$lib/ui/FabCorner.svelte';
	import LayoutButton from '$lib/desk/LayoutButton.svelte';
	import SignIn from '$lib/shell/SignIn.svelte';
	import Setup from '$lib/shell/Setup.svelte';
	import { page } from '$app/state';

	let { children } = $props();

	let paletteOpen = $state(false);
	let drawerOpen = $state(false);

	onMount(() => {
		document.documentElement.dataset.theme = prefs.theme;
		void i18n.init();
		void session.load();
	});

	// The fleet polls only while someone is signed in, and starts over for
	// whoever signs in next.
	$effect(() => {
		if (!session.user) return;
		// Untracked: the first poll reads and sets fleet state, and must not
		// re-run this and wipe what it just loaded.
		return untrack(() => {
			fleet.reset();
			return fleet.use();
		});
	});

	onMount(() => {
		// "G then I/R/T/D" chords (from $lib/app/nav): the G arms for a second.
		let gArmed = 0;
		const key = (e: KeyboardEvent) => {
			if (!session.user) return;
			const mod = e.metaKey || e.ctrlKey;
			if (mod && e.key.toLowerCase() === 'k') {
				e.preventDefault();
				paletteOpen = !paletteOpen;
				return;
			}
			if (mod && e.key === '\\') {
				e.preventDefault();
				prefs.toggleCollapsed();
				return;
			}
			const el = e.target as HTMLElement | null;
			if (mod || e.altKey || el?.closest('input, textarea, select, [contenteditable], .xterm'))
				return;
			if (e.key === 'g' || e.key === 'G') {
				gArmed = Date.now();
				return;
			}
			const desk = activeDesk.desk;
			if ((e.key === 'l' || e.key === 'L') && desk && !desk.compact) {
				e.preventDefault();
				desk.menuOpen = !desk.menuOpen;
				return;
			}
			if (gArmed && Date.now() - gArmed < 1000) {
				const dest = navByChord(e.key);
				gArmed = 0;
				if (dest) {
					e.preventDefault();
					void goto(dest.href());
				}
			}
		};
		window.addEventListener('keydown', key);
		return () => window.removeEventListener('keydown', key);
	});

	afterNavigate(() => (drawerOpen = false));

	const tabs = NAV.filter((n) => n.mobile);
</script>

<svelte:head>
	<link rel="icon" href={favicon} type="image/svg+xml" />
	<link rel="icon" href={faviconPng} sizes="32x32" />
</svelte:head>

<Noise />
{#if session.error}
	<div class="gate">
		<ErrorCard
			cause={t('auth.unreachable')}
			detail={session.error}
			onretry={() => session.load()}
		/>
	</div>
{:else if !session.ready}
	<div class="gate"><Loading /></div>
{:else if session.setupRequired}
	<Setup />
{:else if !session.user}
	<SignIn />
{:else}
	<div class="app">
		<div class="shell">
			<div class="side-slot">
				<Sidebar onsearch={() => (paletteOpen = true)} />
			</div>
			<main class="main">
				{@render children()}
			</main>
		</div>

		<nav class="mtabs island" aria-label={t('page.layout.primary')} use:indicator>
			<!-- First, on the side the drawer comes out from. -->
			<button aria-expanded={drawerOpen} onclick={() => (drawerOpen = true)}
				><span class="ti"><Glyph name="more" size="22px" /></span>{t('page.layout.more')}</button
			>
			{#each tabs as tab (tab.id)}
				{@const on = tab.match(page.url.pathname)}
				{@const n = tab.id === 'inbox' ? fleet.inboxCount : 0}
				<a class:on href={tab.href()} aria-current={on ? 'page' : undefined}
					><span class="ti"
						><Glyph name={tab.icon} size="22px" />{#if tab.id === 'inbox'}<span
								class="count hot sm"
								class:gone={!n}
								use:bump={n}>{n}</span
							>{/if}</span
					>{tab.label}</a
				>
			{/each}
		</nav>
		<Sheet bind:open={drawerOpen} side="left" label={t('page.layout.navigation')}>
			<!-- The search takes the drawer's place: one layer at a time. -->
			<Sidebar
				drawer
				onsearch={() => {
					drawerOpen = false;
					paletteOpen = true;
				}}
				onnavigate={() => (drawerOpen = false)}
				onassistant={() => {
					drawerOpen = false;
					assistant.show();
				}}
			/>
		</Sheet>

		<CommandPalette bind:open={paletteOpen} />
		<!-- The corner, a row: a page's buttons left, the assistant in the corner. -->
		<FabCorner>
			<LayoutButton />
			<AssistantDock />
		</FabCorner>
	</div>
{/if}
<ConfirmHost />
<Toaster />

<style>
	.gate {
		position: fixed;
		inset: 0;
		display: flex;
		align-items: center;
		justify-content: center;
		padding: 16px;
		color: var(--text);
	}
	.app {
		position: fixed;
		inset: 0;
		display: flex;
		flex-direction: column;
		overflow: hidden;
		color: var(--text);
		/* The notch and the rounded corners (viewport-fit=cover): the tab
		   bar takes the bottom inset itself. */
		padding: var(--safe-top) var(--safe-right) 0 var(--safe-left);
	}
	.shell {
		position: relative;
		z-index: var(--z-raise);
		flex: 1;
		min-height: 0;
		display: flex;
	}
	.side-slot {
		display: flex;
		min-height: 0;
	}
	.main {
		position: relative;
		flex: 1;
		min-width: 0;
		min-height: 0;
		display: flex;
		flex-direction: column;
	}

	/* Mobile: the sidebar becomes a sheet and the rail a bottom tab bar. */
	.mtabs {
		display: none;
	}
	.gone {
		display: none;
	}
	@media (max-width: 760px) {
		.side-slot {
			display: none;
		}
		.main {
			padding-bottom: var(--tabbar-h);
		}
		.mtabs {
			display: flex;
			position: fixed;
			z-index: var(--z-float);
			left: calc(8px + var(--safe-left));
			right: calc(8px + var(--safe-right));
			bottom: calc(8px + var(--safe-bottom));
			height: 56px;
			border-radius: var(--r-group);
			padding: 4px;
			justify-content: space-around;
		}
		.mtabs > :global(.ind) {
			border-radius: var(--r-card);
		}
		.mtabs > a,
		.mtabs > button {
			all: unset;
			cursor: pointer;
			min-height: var(--hit);
			flex: 1;
			display: flex;
			flex-direction: column;
			align-items: center;
			justify-content: center;
			gap: 2px;
			font-size: var(--fs-id);
			line-height: 1.1;
			color: var(--text-muted);
			border-radius: var(--r-card);
			position: relative;
			-webkit-tap-highlight-color: transparent;
		}
		.mtabs > a:active,
		.mtabs > button:active {
			opacity: 0.7;
		}
		.mtabs > a.on {
			color: var(--text);
			font-weight: 600;
		}
		/* Every tab's icon in the same box, the count on its corner: the
		 * icons line up whatever the labels' widths. */
		.ti {
			position: relative;
			display: grid;
			place-items: center;
			width: 28px;
			height: 26px;
		}
		.mtabs .count {
			position: absolute;
			top: -3px;
			left: calc(100% - 10px);
		}
	}
</style>
