// What a stage does, in one line: its agent, its command, the action it
// runs, the signal it waits for… The canvas's node and the phone's list of
// stages both say it; `unset` marks a placeholder (nothing chosen yet).
import { t } from '$lib/i18n/index.svelte';
import type { DocSequence, DocStage } from '$lib/domain/flowdoc';

export interface StageDetail {
	text: string;
	unset: boolean;
}

/** The sequence a sequence stage runs, among the flow's. */
export const sequenceOfStage = (
	stage: DocStage,
	sequences: readonly DocSequence[]
): DocSequence | undefined =>
	stage.type === 'sequence' ? sequences.find((q) => q.id === stage.sequence) : undefined;

export function stageDetail(stage: DocStage, sequences: readonly DocSequence[]): StageDetail {
	const set = (text: string) => ({ text, unset: false });
	const unset = (text: string) => ({ text, unset: true });
	if (stage.type === 'agent') return stage.agent ? set(stage.agent) : unset(t('flow.node.noAgent'));
	if (stage.type === 'command')
		return stage.run_ref
			? set(stage.run_ref)
			: stage.run
				? set(t('flow.node.script'))
				: unset(t('flow.node.noCommand'));
	if (stage.type === 'action')
		return stage.action ? set(stage.action) : unset(t('flow.node.noAction'));
	if (stage.type === 'wait')
		return stage.for
			? set(t('flow.node.waitFor', { signal: stage.for }))
			: unset(t('flow.node.waitFor', { signal: t('flow.node.noSignal') }));
	// A service stage says what it does to which: "start $app".
	if (stage.type === 'service')
		return stage.service
			? set(`${stage.do ?? 'start'} ${stage.service}`)
			: unset(t('flow.node.noService', { do: stage.do ?? 'start' }));
	if (stage.type === 'sequence') {
		const sequence = sequenceOfStage(stage, sequences);
		return !stage.sequence
			? unset(t('flow.node.noSequence'))
			: sequence
				? set(`${sequence.id}: ${sequence.stages.map((q) => q.id).join(' → ')}`)
				: unset(t('flow.node.unknownSequence', { sequence: stage.sequence }));
	}
	if (stage.type === 'manual') return set(stage.question || t('flow.node.byHand'));
	return set(stage.question || t('flow.node.asksHuman'));
}
