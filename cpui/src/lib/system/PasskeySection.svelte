<script lang="ts">
	// The Account page's passkeys: the ones registered on one's account,
	// each renamed or removed in its row, and Add, which asks the browser to
	// make one (core/webauthn). Add shows only when the instance has passkeys
	// on and this browser can use one; the list shows whenever there are
	// rows. The engine refuses to remove one's last way to sign in.
	import { onMount } from 'svelte';
	import { api } from '$lib/api';
	import { session } from '$lib/app/session.svelte';
	import { errorMessage } from '$lib/core/errors';
	import { ago } from '$lib/core/format';
	import { attestationJSON, cancelled, creationOptions } from '$lib/core/webauthn';
	import { I } from '$lib/design/icons';
	import type { Passkey } from '$lib/domain';
	import { t } from '$lib/i18n/index.svelte';
	import { confirmDialog } from '$lib/ui/confirm.svelte';
	import EmptyState from '$lib/ui/EmptyState.svelte';
	import ErrorCard from '$lib/ui/ErrorCard.svelte';
	import Skeleton from '$lib/ui/Skeleton.svelte';
	import { toast } from '$lib/ui/toast.svelte';

	let keys = $state<Passkey[]>([]);
	let loaded = $state(false);
	let error = $state('');

	let label = $state('');
	let adding = $state(false);
	let addError = $state('');

	/** The row being renamed, and its new name. */
	let editing = $state<string | null>(null);
	let draft = $state('');
	let saving = $state(false);
	let removing = $state<string | null>(null);

	const load = async () => {
		try {
			keys = await api.auth.passkeys();
			loaded = true;
			error = '';
		} catch (err) {
			error = errorMessage(err);
		}
	};
	onMount(load);

	async function add(e: SubmitEvent) {
		e.preventDefault();
		adding = true;
		addError = '';
		try {
			const { ceremony, options } = await api.auth.passkeyRegistration();
			const credential = (await navigator.credentials.create({
				publicKey: creationOptions(options)
			})) as PublicKeyCredential | null;
			if (!credential) throw new DOMException('no passkey was made', 'NotAllowedError');
			await api.auth.addPasskey(ceremony, label.trim(), attestationJSON(credential));
			label = '';
			toast(t('page.account.passkeyAdded'));
			await load();
			await session.refresh();
		} catch (err) {
			addError = cancelled(err) ? t('page.account.passkeyCancelled') : errorMessage(err);
		} finally {
			adding = false;
		}
	}

	function startRename(k: Passkey) {
		editing = k.id;
		draft = k.label;
	}

	async function rename(e: SubmitEvent, k: Passkey) {
		e.preventDefault();
		saving = true;
		try {
			await api.auth.renamePasskey(k.id, draft.trim());
			editing = null;
			toast(t('page.account.passkeyRenamed'));
			await load();
		} catch (err) {
			error = errorMessage(err);
		} finally {
			saving = false;
		}
	}

	async function remove(k: Passkey) {
		const ok = await confirmDialog({
			title: t('page.account.passkeyRemove') + ` · ${k.label}`,
			body: t('page.account.passkeyRemoveBody'),
			action: t('page.account.passkeyRemove')
		});
		if (!ok) return;
		removing = k.id;
		try {
			await api.auth.removePasskey(k.id);
			toast(t('page.account.passkeyRemoved'));
			await load();
			await session.refresh();
		} catch (err) {
			error = errorMessage(err);
		} finally {
			removing = null;
		}
	}
</script>

{#if session.passkeyOffered || keys.length || error}
	<section class="glass pane form-dense">
		<div class="pane-head">
			<h2>{t('page.account.passkeys')}</h2>
			<span class="muted small wide-only">{t('page.account.passkeysSub')}</span>
		</div>
		<div class="pane-body col">
			{#if session.passkeyOffered}
				<form class="col" onsubmit={add}>
					<div class="row nowrap mint">
						<div class="field grow">
							<label for="ac-pklabel">{t('page.account.passkeyLabel')}</label>
							<input
								id="ac-pklabel"
								bind:value={label}
								required
								maxlength="64"
								placeholder={t('page.account.passkeyLabelPlaceholder')}
							/>
						</div>
						<button class="btn-primary" type="submit" disabled={adding} aria-busy={adding}
							>{I.add} {t('page.account.passkeyAdd')}</button
						>
					</div>
					{#if addError}<div class="error">{addError}</div>{/if}
				</form>
			{/if}
			{#if error}<ErrorCard cause={t('page.account.failed')} detail={error} />{/if}
			{#if !loaded}
				<Skeleton lines={2} />
			{:else if keys.length}
				<div class="rows">
					{#each keys as k (k.id)}
						{#if editing === k.id}
							<form class="r prow" onsubmit={(e) => rename(e, k)}>
								<input
									class="edit"
									bind:value={draft}
									required
									maxlength="64"
									aria-label={t('page.account.passkeyRenameLabel', { label: k.label })}
								/>
								<span class="row nowrap">
									<button class="btn-primary" type="submit" disabled={saving} aria-busy={saving}
										>{t('page.account.passkeySave')}</button
									>
									<button type="button" onclick={() => (editing = null)}
										>{t('page.account.passkeyCancel')}</button
									>
								</span>
							</form>
						{:else}
							<div class="r prow">
								<span class="nm truncate">{k.label}</span>
								<span class="muted small truncate wide-only">
									{t('page.account.created', { ago: ago(k.createdAt) })}
									· {k.lastUsedAt
										? t('page.account.lastUsed', { ago: ago(k.lastUsedAt) })
										: t('page.account.neverUsed')}
								</span>
								<span class="row nowrap">
									<button type="button" onclick={() => startRename(k)}
										>{t('page.account.passkeyRename')}</button
									>
									<button
										type="button"
										class="btn-danger"
										aria-busy={removing === k.id}
										onclick={() => remove(k)}>{t('page.account.passkeyRemove')}</button
									>
								</span>
							</div>
						{/if}
					{/each}
				</div>
			{:else}
				<EmptyState
					compact
					title={t('page.account.noPasskeys')}
					text={t('page.account.noPasskeysText')}
				/>
			{/if}
		</div>
	</section>
{/if}

<style>
	.mint {
		align-items: flex-end;
		gap: 10px;
	}
	.mint .field {
		margin: 0;
	}
	.prow {
		grid-template-columns: minmax(0, 1fr) minmax(0, 1.4fr) auto;
		align-items: center;
	}
	.prow .edit {
		grid-column: 1 / 3;
		font-size: var(--fs-input);
	}
	.nm {
		font-weight: 600;
	}
	@media (max-width: 760px) {
		/* The label and the actions; Add goes under the name, full width. */
		.mint {
			flex-wrap: wrap;
		}
		.mint > button {
			flex: 1 1 100%;
		}
		.prow {
			grid-template-columns: minmax(0, 1fr) auto;
		}
		.prow .edit {
			grid-column: auto;
		}
		.mint input,
		.prow .edit {
			font-size: var(--fs-input);
		}
		button {
			min-height: var(--hit);
		}
	}
</style>
