// Files, both directions: what humans give the factory (attachments) and what
// the engine captures out of a workspace (snapshots).

/** A file a human gave the factory (upload or tracker import). Ownership is
 *  structural — exactly one of ticketId / runId after the claim (pingId rides
 *  runId for answer files); neither = unclaimed. */
export interface Attachment {
	id: string;
	ticketId?: string;
	runId?: string;
	pingId?: string;
	filename: string;
	mime: string;
	size: number;
	sha256: string;
	createdAt: string;
	/** The chat a run-owned file came in on, when it did. */
	chat?: 'takeover' | 'ask';
}

/** output: a stage's declared output; log: an attempt's log; ping_file: a
 *  file a ping showed; session: an agent attempt's whole session history
 *  (JSON Lines). */
export type SnapshotKind = 'output' | 'log' | 'ping_file' | 'session';

/** An engine-captured, immutable record of workspace content. Outlives the
 *  run; content may expire under retention while the record remains. */
export interface Snapshot {
	id: string;
	runId: string;
	kind: SnapshotKind;
	stageId: string;
	attempt?: number;
	pingId?: string;
	/** Output role ('plan', 'verdict'). */
	name?: string;
	/** The output's port type ('file', 'verdict'); absent when unknown. */
	type?: string;
	/** The workspace path captured. */
	path?: string;
	filename: string;
	mime: string;
	size: number;
	sha256: string;
	truncated: boolean;
	createdAt: string;
}

export interface RunFiles {
	attachments: Attachment[];
	snapshots: Snapshot[];
}

/** One row of the artifacts library: a snapshot, its run's ticket, workshop
 *  and flow, and whether its bytes are still stored (retention may have
 *  swept them; the record stays). */
export interface SnapshotRow {
	id: string;
	runId: string;
	kind: SnapshotKind;
	stageId: string;
	attempt: number;
	pingId?: string;
	/** The output's name (its port); '' for a log. */
	name: string;
	/** The output's port type; '' when unknown (captured before types were
	 *  stored). */
	type: string;
	path: string;
	filename: string;
	/** The filename's extension, lowercased, without the dot; '' for none. */
	ext: string;
	mime: string;
	size: number;
	truncated: boolean;
	createdAt: string;
	stored: boolean;
	projectId: string;
	ticketId: string;
	ticketKey: string;
	ticketTitle: string;
	flowName: string;
}

/** One page of the library; next is the following page's cursor, '' on the
 *  last one. */
export interface SnapshotPage {
	snapshots: SnapshotRow[];
	next: string;
}

export type SnapshotSort = 'created_at' | 'filename' | 'size' | 'run';
export type SortOrder = 'asc' | 'desc';

/** The library's filters, sort and page (GET /api/snapshots). Every field is
 *  optional; lists combine with OR, filters with AND. `type` may hold
 *  'unknown'. Dates are YYYY-MM-DD; `to` runs through the end of its day. */
export interface SnapshotQuery {
	project?: string;
	run?: string;
	ticket?: string;
	flow?: string;
	stage?: string;
	kind?: SnapshotKind[];
	type?: string[];
	ext?: string[];
	mime?: string;
	q?: string;
	from?: string;
	to?: string;
	sort?: SnapshotSort;
	/** Default: desc for created_at, asc for the others. */
	order?: SortOrder;
	cursor?: string;
	limit?: number;
}

/** An artifact picked as an attachment: a snapshot reference, turned into an
 *  attachment (sharing its bytes) when the form is sent. */
export interface PickedArtifact {
	snapshotId: string;
	filename: string;
	size: number;
	mime: string;
	runId: string;
	stageId: string;
	attempt: number;
	/** The output's name. */
	name: string;
}

/** What a picker holds: files from the computer and picked artifacts. */
export type Attachable = File | PickedArtifact;

export function isPickedArtifact(a: Attachable): a is PickedArtifact {
	return typeof (a as PickedArtifact).snapshotId === 'string';
}

/** The upload policy, mirrored client-side so a bad pick fails inline. */
export interface UploadLimits {
	maxBytes: number;
	maxFiles: number;
	mimeAllow: string[];
}
