<script lang="ts">
	// Adding or changing a custom model provider (admin): an OpenAI-compatible
	// endpoint — its id (fixed once created), name, base URL and whether a
	// credential for it must carry a key. The engine checks the URL: on ports
	// 80/443 its host joins the workspaces' allowed domains; on any other
	// port it must be an IPv4 address, opened as exactly that address:port.
	import { errorMessage } from '$lib/core/errors';
	import { untrack } from 'svelte';
	import { api } from '$lib/api';
	import type { CustomProvider } from '$lib/domain';
	import Toggle from '$lib/ui/Toggle.svelte';
	import { toast } from '$lib/ui/toast.svelte';
	import { t } from '$lib/i18n/index.svelte';

	let {
		editing,
		onsaved,
		oncancel
	}: {
		/** The provider being changed; none = a new one. */
		editing?: CustomProvider;
		onsaved: (saved: CustomProvider) => void;
		oncancel: () => void;
	} = $props();

	const prefix = 'custom-';
	// The form starts from the provider it edits; later changes to the prop
	// do not reset what the admin typed.
	const start = untrack(() => editing);
	let slug = $state(start ? start.id.slice(prefix.length) : '');
	let name = $state(start?.name ?? '');
	let baseUrl = $state(start?.baseUrl ?? '');
	let keyRequired = $state(start?.keyRequired ?? false);
	let busy = $state(false);
	let error = $state('');

	async function save(e: SubmitEvent) {
		e.preventDefault();
		busy = true;
		error = '';
		const body: CustomProvider = {
			id: start ? start.id : prefix + slug.trim(),
			name: name.trim(),
			baseUrl: baseUrl.trim(),
			keyRequired
		};
		try {
			const saved = start
				? await api.customProviders.update(body)
				: await api.customProviders.create(body);
			toast(t(start ? 'providers.custom.updated' : 'providers.custom.added', { name: saved.name }));
			onsaved(saved);
		} catch (err) {
			error = errorMessage(err);
		} finally {
			busy = false;
		}
	}

	const uid = Math.random().toString(36).slice(2, 7);
</script>

<form class="col" onsubmit={save}>
	<div class="grid2">
		<div class="field">
			<label for="cp-{uid}-id">{t('providers.custom.id')}</label>
			<div class="row">
				<span class="mono muted">{prefix}</span>
				<input
					id="cp-{uid}-id"
					class="mono"
					bind:value={slug}
					required
					disabled={!!start}
					pattern="[a-z0-9]([a-z0-9-]*[a-z0-9])?"
					maxlength="40"
					placeholder="gpu-box"
					autocomplete="off"
					autocapitalize="off"
					spellcheck="false"
				/>
			</div>
			<div class="help">{t('providers.custom.idHelp')}</div>
		</div>
		<div class="field">
			<label for="cp-{uid}-name">{t('providers.custom.name')}</label>
			<input id="cp-{uid}-name" bind:value={name} required placeholder="GPU box" />
		</div>
		<div class="field">
			<label for="cp-{uid}-url">{t('providers.custom.baseUrl')}</label>
			<input
				id="cp-{uid}-url"
				class="mono"
				type="url"
				bind:value={baseUrl}
				required
				placeholder="http://192.168.1.50:11434/v1"
				autocomplete="off"
			/>
			<div class="help">{t('providers.custom.baseUrlHelp')}</div>
		</div>
		<div class="field">
			<Toggle bind:checked={keyRequired} label={t('providers.custom.keyRequired')} />
			<div class="help">{t('providers.custom.keyRequiredHelp')}</div>
		</div>
	</div>
	{#if error}<div class="error">{error}</div>{/if}
	<div class="form-actions">
		<button type="button" class="btn-ghost" onclick={oncancel}>{t('common.cancel')}</button>
		<button class="btn-primary" type="submit" disabled={busy} aria-busy={busy}
			>{busy ? t('providers.saving') : t('providers.custom.save')}</button
		>
	</div>
</form>
