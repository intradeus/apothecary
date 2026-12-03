// Flows: the documents a run executes, and the registries their stages may
// name.

import type { FlowDoc, PhaseKind, OperatesOn } from '$lib/domain/flowdoc';
import type { ConfigurationProblem } from '$lib/domain/configuration';

export interface FlowLayout {
	nodes: Record<string, { x: number; y: number }>;
}

export interface Flow {
	/** A flow of a person's library: their own document, or a built-in they
	 *  have not saved a copy of. Configurations of their workshops name it. */
	name: string;
	yaml: string;
	hash: string;
	layout?: FlowLayout;
	/** Absent on a built-in. */
	updatedAt?: string;
	/** A compiled-in template the owner has not saved. Saving it creates
	 *  their own copy. */
	builtin: boolean;
	/** The owner's own copy of a template's name; deleting it resets to the
	 *  template. */
	shadowsBuiltin: boolean;
	/** What its runs are started on, the document's parameters (the
	 *  engine-known six always present) and its phases: the main chain, the
	 *  watchers, the outcomes. Empty (operatesOn undefined) when the
	 *  document no longer parses. */
	operatesOn?: OperatesOn;
	parameters: ParamDecl[];
	phases: PhaseSummary[];
	/** The workshops whose configurations name it, and those configurations. */
	configuredIn: FlowConfiguredIn[];
}

export interface FlowConfiguredIn {
	projectId: string;
	projectName: string;
	configurations: string[];
}

/** A flow written, and the configurations the edit left unable to run. */
export interface FlowSaved {
	flow: Flow;
	problems: ConfigurationProblem[];
}

export interface FlowVersion {
	hash: string;
	name: string;
	yaml: string;
	createdAt: string;
}

export interface FlowValidation {
	ok: boolean;
	errors: string[];
	warnings: string[];
	name?: string;
	hash?: string;
	stages?: number;
	agents?: number;
	doc?: FlowDoc;
	/** What its runs are started on, the document's parameters (the
	 *  engine-known six always present) and where they are read; its phases
	 *  with the wait point's effective values. */
	operatesOn?: OperatesOn;
	parameters: ParamDecl[];
	refs: ParamRef[];
	phases: PhaseSummary[];
}

/** One declared parameter of a flow (FLOWLANG §1). */
export interface ParamDecl {
	name: string;
	type: 'bool' | 'int' | 'float' | 'string' | 'duration';
	/** Any number of values of its type: default and values are then JSON
	 *  arrays (`["apothecary"]`). */
	list?: boolean;
	default: string;
	description?: string;
	enum?: string[];
	/** One of the six the engine reads itself. */
	known: boolean;
	/** No default: unbound until a configuration sets it or a run does
	 *  (only a model, a harness or a ticket status may wait). */
	required?: boolean;
	/** The parameter this one's default reads (`default: $model`). */
	defaultRef?: string;
	/** How the document reads it: at agent stages' model, at their harness
	 *  (or the Ask pane's), or neither. Picks the form's control. */
	role?: 'model' | 'harness';
	/** On a model parameter: the harness its stages run on — a kind, or
	 *  `$name` of a harness parameter — whose models a form lists for it. */
	harness?: string;
}

/** One place a document reads a parameter. */
export interface ParamRef {
	param: string;
	phase?: string;
	stage?: string;
	field: string;
	input?: string;
}

/** One phase of a flow — its main chain, a watcher or an outcome — with its
 *  wait point's effective values. */
export interface PhaseSummary {
	id: string;
	description?: string;
	kind: PhaseKind;
	signal: string;
	start: 'auto' | 'confirm' | 'manual';
	quietFor?: string;
	max: number;
	/** How an outcome ends the run. */
	then?: 'done' | 'abort';
	/** Its runs act on one merge request. */
	subject: boolean;
	stages: number;
}

/** One input or output in a built-in action's signature. A 'file' carries an
 *  artifact path; a 'value' is engine-held and reaches later stages through
 *  its $SENTINEL. */
/** One file an action reads or writes: a port a stage states (FLOWLANG §4). */
export interface ActionPort {
	name: string;
	description?: string;
	/** The port type of the file (`file`, `commit_message`, …). */
	type: string;
	required: boolean;
	/** The conventional path the editor prefills. */
	defaultPath?: string;
}

/** One literal an action takes under `with:` — a choice, not data. */
export interface ActionSetting {
	name: string;
	description?: string;
	/** enum: one of `values` (sync_target's strategy), `defaultValue` when
	 *  the stage gives none; text: a free literal (a tracker's status or
	 *  field name). */
	kind: 'enum' | 'text' | 'list';
	required: boolean;
	values?: string[];
	defaultValue?: string;
	/** It may read a string parameter still waiting for a binding — a
	 *  tracker status the workshop says (ticket_transition's to), like a
	 *  model: the run waits until it is bound. */
	unbound?: boolean;
}

/** What an `action` stage may name. Compiled in, not project data. */
export interface ActionSpec {
	slug: string;
	title: string;
	description?: string;
	/** Integration port the project must have configured (e.g. 'repository'). */
	requires?: string;
	/** At most one stage per phase may use it. */
	single: boolean;
	/** Inputs or settings of which a stage gives exactly one
	 *  (ticket_set_field's value / text). */
	exactlyOne?: string[];
	/** Acts on an external service only (the ticket tracker): needs no
	 *  workspace unless a file input is bound. */
	remote: boolean;
	/** A run fact the action depends on ('merge_request' for ticket_link). */
	needs?: string;
	inputs: ActionPort[];
	outputs: ActionPort[];
	settings: ActionSetting[];
}

/** One option an agent stage's harness_options may set for a harness. */
export interface HarnessOptionSpec {
	name: string;
	description?: string;
	kind: 'model' | 'enum';
	values?: string[];
	/** Another option of the same block this one means nothing without. */
	needs?: string;
}

/** The options one harness kind takes. Compiled in, not project data. */
export interface HarnessSpec {
	kind: string;
	options: HarnessOptionSpec[];
}

/** A signal (FLOWLANG §1): what it is, never what it does — the section
 *  that names it decides that. */
export interface SignalSpec {
	slug: string;
	title: string;
	description?: string;
	requires?: string;
	/** A run fact the signal depends on ('merge_request'), so a flow cannot
	 *  wait on something that can never happen. */
	needs?: string;
	/** hand: manual, a person's start of a watcher; observed: a fact about
	 *  the run's merge requests — which any watcher, outcome, wait or gate
	 *  may name. */
	kind: 'hand' | 'observed';
	/** It fires on activity, so a watcher on it may take a quiet_for. */
	debounced: boolean;
	/** As an outcome or a wait on the whole run, it holds once every merge
	 *  request has it; otherwise as soon as one does. */
	all: boolean;
}
