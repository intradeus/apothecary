// The filters of a saved view (or of All), on the Tickets and the Merge
// requests pages: the two editors, what the lists say about them, and the
// notices the pages show when a view or its workshop is gone.
export default {
	// Both editors.
	'filters.workshop': 'Workshop',
	'filters.workshop.page': 'The page’s workshop',
	'filters.text': 'Search',
	'filters.either': 'Either',
	'filters.labels': 'Labels',
	'filters.labels.type': 'Type a label…',
	'filters.labels.add': 'Add a label',
	'filters.labels.help': 'Every label must be on it.',
	'filters.labels.unknown': 'not one of the labels it lists',
	'filters.labels.error': 'Couldn’t read the labels: {error}',

	// The tickets editor.
	'filters.ticket.state': 'Show',
	'filters.ticket.open': 'Open',
	'filters.ticket.done': 'Done',
	'filters.ticket.any': 'Both',
	'filters.ticket.assignee': 'Assignee',
	'filters.ticket.project': 'Project',
	'filters.ticket.projectHelp':
		'A Jira project key, a GitHub owner/repo, a GitLab project path. The internal tracker has no projects.',
	'filters.ticket.statuses': 'Statuses',
	'filters.ticket.noStatuses': 'The tracker lists no statuses.',
	'filters.ticket.types': 'Types',
	'filters.ticket.noTypes': 'The tracker lists no types.',
	'filters.ticket.listsError': 'Couldn’t read the tracker’s statuses, types or labels: {error}',

	// The merge requests editor.
	'filters.mr.repo': 'Repository',
	'filters.mr.repoAll': 'Every repository',
	'filters.mr.repoMain': 'The main repository',
	'filters.mr.state': 'State',
	'filters.mr.open': 'Open',
	'filters.mr.merged': 'Merged',
	'filters.mr.closed': 'Closed',
	'filters.mr.any': 'Any',
	'filters.mr.assignee': 'Assignee',
	'filters.mr.author': 'Author',
	'filters.mr.reviewer': 'Reviewer',
	'filters.mr.reviewerHelp': 'On GitHub: a review is requested from them, and not given yet.',
	'filters.mr.draftLabel': 'Draft',
	'filters.mr.draft': 'Draft',
	'filters.mr.ready': 'Ready',
	'filters.mr.approvedLabel': 'Approved',
	'filters.mr.approved': 'Approved',
	'filters.mr.notApproved': 'Not approved',
	'filters.mr.target': 'Target branch',

	// The lists.
	'filters.tickets.empty': 'No tickets',
	'filters.tickets.emptyText': 'The workshop’s ticket source has none.',
	'filters.tickets.noMatchText': 'Change the search or the view’s filters.',
	'filters.mrs.search': 'Search the repositories',
	'filters.mrs.count_one': '{count} merge request',
	'filters.mrs.count_other': '{count} merge requests',
	'filters.mrs.loadErrorRepo': 'Could not list the merge requests of {workshop} ({repo})',

	// The pages.
	'filters.viewsError': 'Couldn’t read your views: {error}',
	'filters.viewLoadError': 'Couldn’t read the view this link opens',
	'filters.viewGone': 'That view no longer exists: this is All.',
	'filters.workshopGone': 'The view’s workshop no longer exists: this is {name}.',
	'filters.workshopGoneAll': 'The view’s workshop no longer exists: this is every workshop.',
	'filters.repoGone':
		'The view’s repository {repo} is no longer in {workshops}: this is every repository there.'
};
