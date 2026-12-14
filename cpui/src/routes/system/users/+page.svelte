<script lang="ts">
	// Users (TODO 25), for the instance admin: every account, with what an
	// admin may do to one — create it, set its role (admin, member, guest),
	// disable it, set its password. Nothing here looks into anyone's work.
	import { errorMessage } from '$lib/core/errors';
	import { onMount } from 'svelte';
	import { api } from '$lib/api';
	import { session } from '$lib/app/session.svelte';
	import type { User, UserRole } from '$lib/domain';
	import { ago } from '$lib/core/format';
	import { initialsOf } from '$lib/core/urls';
	import { t } from '$lib/i18n/index.svelte';
	import { toast } from '$lib/ui/toast.svelte';
	import { confirmDialog } from '$lib/ui/confirm.svelte';
	import AddCard from '$lib/system/AddCard.svelte';
	import EmptyState from '$lib/ui/EmptyState.svelte';
	import ErrorCard from '$lib/ui/ErrorCard.svelte';
	import HeaderAction from '$lib/ui/HeaderAction.svelte';
	import Select, { type SelectOption } from '$lib/ui/Select.svelte';
	import Skeleton from '$lib/ui/Skeleton.svelte';
	import UserAvatar from '$lib/ui/UserAvatar.svelte';
	import { I } from '$lib/design/icons';

	let users = $state<User[]>([]);
	let loaded = $state(false);
	let loadError = $state('');
	let error = $state('');
	let adding = $state(false);
	let busy = $state<string | null>(null);

	// The new-account form.
	let handle = $state('');
	let email = $state('');
	let name = $state('');
	let password = $state('');
	let role = $state<UserRole>('member');

	const roles = $derived<SelectOption<UserRole>[]>(
		(['admin', 'member', 'guest'] as const).map((r) => ({
			value: r,
			label: t(`page.users.role.${r}`),
			detail: t(`page.users.roleHelp.${r}`)
		}))
	);

	// The password reset, inline under one row.
	let resetting = $state<string | null>(null);
	let newPassword = $state('');

	const refresh = async () => {
		try {
			users = await api.users.list();
			loaded = true;
			loadError = '';
		} catch (err) {
			loadError = errorMessage(err);
		}
	};
	onMount(refresh);

	async function create(e: SubmitEvent) {
		e.preventDefault();
		busy = 'new';
		error = '';
		try {
			const u = await api.users.create({
				handle: handle.trim(),
				email: email.trim(),
				name: name.trim(),
				password,
				role
			});
			handle = email = name = password = '';
			role = 'member';
			adding = false;
			toast(t('page.users.created', { handle: u.handle }));
			await refresh();
		} catch (err) {
			error = errorMessage(err);
		} finally {
			busy = null;
		}
	}

	async function patch(u: User, d: { role?: UserRole; disabled?: boolean }) {
		busy = u.id;
		error = '';
		try {
			await api.users.update(u.id, d);
			toast(t('page.users.updated', { handle: u.handle }));
			await refresh();
		} catch (err) {
			error = errorMessage(err);
		} finally {
			busy = null;
		}
	}

	async function disable(u: User) {
		const ok = await confirmDialog({
			title: t('page.users.disableTitle', { handle: u.handle }),
			body: t('page.users.disableBody'),
			action: t('page.users.disableAction')
		});
		if (ok) await patch(u, { disabled: true });
	}

	async function reset(e: SubmitEvent, u: User) {
		e.preventDefault();
		busy = u.id;
		error = '';
		try {
			await api.users.resetPassword(u.id, newPassword);
			newPassword = '';
			resetting = null;
			toast(t('page.users.passwordSet', { handle: u.handle }));
		} catch (err) {
			error = errorMessage(err);
		} finally {
			busy = null;
		}
	}

	const me = $derived(session.user?.id);
</script>

{#if loadError && !loaded}
	<ErrorCard cause={t('page.users.loadError')} detail={loadError} onretry={refresh} />
{:else if !loaded}
	<Skeleton pane lines={4} />
{:else}
	<HeaderAction>
		<button
			class="btn-primary btn-lg page-action"
			aria-pressed={adding}
			onclick={() => (adding = !adding)}
			>{adding ? I.close : I.add}
			<span class="page-action-label">{adding ? t('page.users.close') : t('page.users.add')}</span
			></button
		>
	</HeaderAction>

	{#if error}<ErrorCard
			cause={t('page.users.failed')}
			detail={error}
			ondismiss={() => (error = '')}
		/>{/if}

	{#if adding}
		<AddCard title={t('page.users.new')}>
			<form class="col form-dense" onsubmit={create}>
				<div class="grid2">
					<div class="field">
						<label for="nu-handle">{t('auth.handle')}</label>
						<input id="nu-handle" class="mono" bind:value={handle} required autocomplete="off" />
						<div class="help">{t('auth.handleHelp')}</div>
					</div>
					<div class="field">
						<label for="nu-name">{t('auth.name')}</label>
						<input id="nu-name" bind:value={name} autocomplete="off" />
					</div>
					<div class="field">
						<label for="nu-email">{t('auth.email')}</label>
						<input id="nu-email" type="email" bind:value={email} required autocomplete="off" />
					</div>
					<div class="field">
						<label for="nu-pw">{t('page.users.initialPassword')}</label>
						<input
							id="nu-pw"
							type="password"
							bind:value={password}
							required
							minlength="8"
							autocomplete="new-password"
						/>
						<div class="help">{t('page.users.initialPasswordHelp')}</div>
					</div>
				</div>
				<div class="field">
					<label for="nu-role">{t('page.users.role')}</label>
					<Select id="nu-role" bind:value={role} options={roles} />
					<div class="help">{t('page.users.adminHelp')}</div>
				</div>
				<div class="form-actions">
					<button type="button" class="btn-ghost" onclick={() => (adding = false)}
						>{t('common.cancel')}</button
					>
					<button
						class="btn-primary"
						type="submit"
						disabled={busy === 'new'}
						aria-busy={busy === 'new'}
						>{busy === 'new' ? t('page.users.creating') : t('page.users.create')}</button
					>
				</div>
			</form>
		</AddCard>
	{/if}

	{#if users.length}
		<section class="pane">
			<div class="rows">
				<div class="r head urow">
					<span></span><span>{t('page.users.name')}</span><span>{t('page.users.email')}</span><span
						>{t('page.users.role')}</span
					><span>{t('page.users.lastSeen')}</span><span></span>
				</div>
				{#each users as u (u.id)}
					<div class="r urow" class:off={u.disabled}>
						<UserAvatar name={u.name} initials={initialsOf(u.name)} presence={u.id === me} />
						<span class="col nm">
							<span class="truncate"
								>{u.name}
								{#if u.id === me}<span class="you">{t('page.users.you')}</span>{/if}</span
							>
							<span class="mono muted small">@{u.handle}</span>
						</span>
						<span class="muted truncate">{u.email}</span>
						<span class="chips">
							{#if u.id === me}<span class="pill sm" class:tint-brand={u.role === 'admin'}
									>{t(`page.users.role.${u.role}`)}</span
								>{:else}<Select
									size="sm"
									inline
									value={u.role}
									options={roles}
									disabled={busy === u.id}
									label={t('page.users.roleOf', { handle: u.handle })}
									onchange={(r) => patch(u, { role: r })}
								/>{/if}
							{#if u.disabled}<span class="pill sm t-rose">{t('page.users.disabled')}</span>{/if}
						</span>
						<span class="num muted small"
							>{u.lastSeenAt ? ago(u.lastSeenAt) : t('page.users.never')}</span
						>
						<span class="row nowrap acts">
							{#if u.id !== me}
								{#if u.disabled}
									<button
										class="btn-sm"
										aria-busy={busy === u.id}
										onclick={() => patch(u, { disabled: false })}>{t('page.users.enable')}</button
									>
								{:else}
									<button
										class="btn-danger btn-sm"
										aria-busy={busy === u.id}
										onclick={() => disable(u)}>{t('page.users.disable')}</button
									>
								{/if}
							{/if}
							<button
								class="btn-sm"
								class:btn-sel={resetting === u.id}
								onclick={() => (resetting = resetting === u.id ? null : u.id)}
								>{t('page.users.resetPassword')}</button
							>
						</span>
					</div>
					{#if resetting === u.id}
						<form class="r reset form-dense" onsubmit={(e) => reset(e, u)}>
							<div class="field grow">
								<label for="rp-{u.id}">{t('page.users.resetTitle', { handle: u.handle })}</label>
								<input
									id="rp-{u.id}"
									type="password"
									bind:value={newPassword}
									required
									minlength="8"
									autocomplete="new-password"
								/>
								<div class="help">{t('page.users.resetHelp')}</div>
							</div>
							<button
								class="btn-primary btn-sm"
								type="submit"
								disabled={busy === u.id}
								aria-busy={busy === u.id}>{t('page.users.resetAction')}</button
							>
						</form>
					{/if}
				{/each}
			</div>
		</section>
	{:else}
		<EmptyState title={t('page.users.count', { count: 0 })} />
	{/if}
{/if}

<style>
	/* Fixed widths, not auto: each row is its own grid, and auto columns sized
	   to each row's content (the head's labels, a row's chip or buttons) left
	   the head out of line with the rows. */
	.urow {
		grid-template-columns: 30px minmax(0, 1.1fr) minmax(0, 1.3fr) 120px 90px 230px;
		align-items: center;
	}
	.urow.off {
		opacity: 0.6;
	}
	.nm {
		gap: 0;
		line-height: 1.2;
	}
	.you {
		font-weight: 500;
		font-size: var(--fs-meta);
		color: var(--text-muted);
		margin-left: 4px;
	}
	.acts {
		gap: 6px;
		justify-content: flex-end;
	}
	.reset {
		display: flex;
		align-items: flex-end;
		gap: 10px;
		padding: 8px 16px 14px;
	}
	.reset .field {
		margin: 0;
	}
	/* A phone: the person and their state (role, disabled) on the left, what
	   to do on the right; the avatar, email and last seen are left out. */
	@media (max-width: 760px) {
		.urow {
			grid-template-columns: minmax(0, 1fr) auto;
			grid-template-areas:
				'nm acts'
				'st acts';
			row-gap: 6px;
		}
		.urow.head,
		.urow > :nth-child(1),
		.urow > :nth-child(3),
		.urow > :nth-child(5) {
			display: none;
		}
		.urow > .nm {
			grid-area: nm;
		}
		.urow > .chips {
			grid-area: st;
		}
		.urow > .acts {
			grid-area: acts;
			flex-direction: column;
			align-items: stretch;
			gap: 8px;
		}
		.reset {
			flex-wrap: wrap;
		}
		.reset > button {
			flex: 1 1 100%;
		}
	}
</style>
