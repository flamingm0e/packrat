// The user guide: on the public site (owner, 2026-12-15; it was on Gitea,
// Q24), at the running release's version (v1.1 for 1.1.x), so it matches
// this version; a development build (not a release) gets the latest.
const SITE = 'https://packrat.jmf.tech';

// Which guide page explains a page of the UI: the longest matching path.
const PAGES = [
	['/storage/new', 'create-pool.md'],
	['/storage/add', 'pool-disks.md'],
	['/storage/replace', 'pool-disks.md'],
	['/storage/remove', 'pool-disks.md'],
	['/storage/destroy', 'destroy-pool.md'],
	['/storage/subvolumes', 'subvolumes.md'],
	['/storage/import', 'import-and-adopt.md'],
	['/storage/maintenance', 'maintenance.md'],
	['/storage/datasets', 'datasets.md'],
	['/storage/remotes', 'remotes.md'],
	// Storage › Disks itself (true: this address only), then a disk's page
	['/storage/disks', 'disks.md', true],
	['/storage/disks', 'web-ui.md#disk-details'],
	['/storage', 'web-ui.md#storage'],
	['/monitor', 'monitor.md'],
	['/jobs', 'jobs.md'],
	['/notifications', 'notifications.md'],
	['/shares', 'shares.md'],
	['/files', 'files.md'],
	['/backups', 'backups.md'],
	['/sync', 'sync.md'],
	['/docker/logs', 'docker.md#container-logs'],
	['/docker', 'docker.md'],
	['/users', 'users.md'],
	['/network', 'network.md'],
	['/system/logs', 'logs.md'],
	['/system', 'updates.md']
];

/** The guide's address for a page of the UI, for Packrat version v. */
export function guideFor(path, v) {
	const m = /^(v\d+\.\d+)\.\d+$/.exec(v ?? '');
	const ver = m ? m[1] : 'latest';
	const hit = PAGES.find(([p, , only]) => path === p || (!only && path.startsWith(p + '/')));
	const page = hit ? hit[1] : path === '/' ? 'web-ui.md#overview' : 'README.md';
	const [file, anchor] = page.split('#');
	const folder = file === 'README.md' ? '' : file.replace(/\.md$/, '/');
	return `${SITE}/docs/${ver}/${folder}${anchor ? '#' + anchor : ''}`;
}
