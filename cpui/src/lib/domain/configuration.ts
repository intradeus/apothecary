// Configurations: a workshop's named way of running one of its owner's flows —
// the flow, its parameter values and the skillsets to install. A start names
// one (or falls to the workshop's default for the item's kind and type).

import type { OperatesOn } from '$lib/domain/flowdoc';

export interface Configuration {
	id: string;
	projectId: string;
	name: string;
	description: string;
	flowName: string;
	params: Record<string, string>;
	/** Skillset ids, installed in this order; skillsetNames runs parallel. */
	skillsets: string[];
	skillsetNames: string[];
	/** What the flow starts on; '' when the flow is gone or no longer parses. */
	operatesOn: OperatesOn | '';
	/** The flow is a built-in the owner has not saved their own copy of. */
	flowBuiltin: boolean;
	/** The secrets its flow and skillsets read: who may start it. */
	secrets: string[];
	/** Why it cannot run as it stands ('' when it can). */
	problem: string;
	createdAt: string;
	updatedAt: string;
}

/** The kinds of work item a start is made on. */
export type DefaultKind = 'ticket' | 'merge_request' | 'nothing';

/** Which configuration a start of the kind (and type: '' = any) gets when it
 *  names none. */
export interface ConfigurationDefault {
	kind: DefaultKind;
	type: string;
	configurationId: string;
	configurationName: string;
	/** Why it is skipped (its flow starts on another kind now); '' when not. */
	problem: string;
}

/** What the configuration form sends. */
export interface ConfigurationInput {
	name: string;
	description: string;
	flowName: string;
	params: Record<string, string>;
	skillsets: string[];
}

/** A configuration a flow edit or delete left unable to run. */
export interface ConfigurationProblem {
	projectId: string;
	projectName: string;
	configurationId: string;
	name: string;
	problem: string;
}

/** The configuration a run was started on; customized when the start
 *  overrode its values, rerun when copied from the original run. */
export interface RunConfiguration {
	id: string;
	name: string;
	customized: boolean;
	rerun: boolean;
}

/** A harness integration a workshop's runs may use. */
export interface ProjectHarness {
	id: string;
	kind: string;
	name: string;
}

/** A skillset a configuration of the workshop may install. */
export interface ProjectSkillset {
	id: string;
	name: string;
	description: string;
}

/** The types each kind's items have; the ticket kind's are the change
 *  types. A kind with none takes one default (type ''). */
export const TICKET_CHANGE_TYPES = ['feat', 'fix', 'hotfix', 'perf', 'docs', 'chore'] as const;

export const typesOf = (kind: DefaultKind): readonly string[] =>
	kind === 'ticket' ? TICKET_CHANGE_TYPES : [];

/** The default an item of the kind and type opens on: its type's own, else
 *  the kind's any-type one; undefined when neither is set. A default whose
 *  configuration `fits` refuses (its flow now starts on another kind) is
 *  skipped for the next, as a start skips it. */
export const defaultFor = (
	defaults: ConfigurationDefault[],
	kind: DefaultKind,
	type = '',
	fits: (configurationId: string) => boolean = () => true
): ConfigurationDefault | undefined =>
	(type
		? defaults.find((d) => d.kind === kind && d.type === type && fits(d.configurationId))
		: undefined) ??
	defaults.find((d) => d.kind === kind && d.type === '' && fits(d.configurationId));
