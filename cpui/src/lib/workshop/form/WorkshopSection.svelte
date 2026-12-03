<script lang="ts">
	// 2 · Workshop: its name and the commands flows run by name (editable key → script rows), then what the form adds
	// (its ticket source).
	import type { Snippet } from 'svelte';
	import KeyValueEditor, { type KVRow } from '$lib/ui/KeyValueEditor.svelte';
	import { t, th } from '$lib/i18n/index.svelte';
	import FormPane from './FormPane.svelte';
	import FormSub from './FormSub.svelte';

	let {
		dupKeys,
		name = $bindable(),
		commandRows = $bindable(),
		children
	}: {
		/** Command names used twice: Save refuses these, so the form computes them. */
		dupKeys: Set<string>;
		name: string;
		commandRows: KVRow[];
		/** More groups of the pane, after the commands. */
		children?: Snippet;
	} = $props();

	const commandCount = $derived(commandRows.filter((r) => r.key.trim()).length);
</script>

<FormPane
	id="workshop"
	step={2}
	title={t('form.project.workshopHead')}
	lead={t('form.project.workshopSub')}
>
	<div class="field">
		<label for="p-name">{t('form.project.workshopName')}</label>
		<input id="p-name" bind:value={name} required />
	</div>

	<FormSub>
		<div class="row">
			<h3>{t('form.project.commands')}</h3>
			<span class="count">{commandCount}</span>
		</div>
		<div class="help">{@html th('form.project.commandsHelp')}</div>
		<KeyValueEditor
			bind:rows={commandRows}
			multiline
			keyWidth={150}
			keyPlaceholder={t('form.project.cmdKey')}
			valuePlaceholder="make test"
			addLabel={t('form.project.addCommand')}
			invalid={dupKeys}
		/>
		{#if dupKeys.size}<div class="error">
				{t('form.project.dupCommands', { names: [...dupKeys].join(', ') })}
			</div>{/if}
	</FormSub>
	{@render children?.()}
</FormPane>
