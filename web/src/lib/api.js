// Thin client for packratd's API (same API as pkr). See api/openapi.yaml.
import { loginHref } from './signin.js';

// A request error that keeps the HTTP status and API error code.
export class ApiError extends Error {
	constructor(status, code, message) {
		super(message);
		this.status = status;
		this.code = code;
	}
}

// Apply a plan the person reviewed (q: the request it was made from).
// When what it changes changed since (409 plan_changed), nothing ran: the
// same request is planned again, and comes back as { replanned } (marked
// .replanned, to show with changedNote) or { gone } (why it can't be done
// now). Otherwise { res }, the apply's answer. Other errors are thrown.
export async function applyReviewed(planFn, applyFn, q, plan, extra = {}) {
	try {
		return { res: await applyFn({ ...q, ...extra, revision: plan.revision }) };
	} catch (e) {
		if (e.code !== 'plan_changed') throw e;
		try { return { replanned: { ...(await planFn(q)), replanned: true } }; }
		catch (e2) { return { gone: `This changed since you reviewed it, and it can't be done now: ${e2.message}` }; }
	}
}
export const changedNote = 'This changed since you reviewed it, so nothing was changed. This is the plan as it is now: check it, then apply again.';

// A desktop window showing a linked system (owner, 2026-12-14): the
// desktop names its frame packrat-system:NAME:ACCESS, which stays with the
// frame as it moves between pages, and every API call then goes to that
// system through this NAS (/api/v1/systems/NAME/api/…).
export const linked = (() => {
	try {
		const m = /^packrat-system:([A-Za-z0-9-]{1,63}):(full|watch)$/.exec(window.name || '');
		return m ? { name: m[1], access: m[2] } : null;
	} catch { return null; }
})();
export const apiPath = (p) => (linked && p.startsWith('/api/') ? `/api/v1/systems/${linked.name}${p}` : p);

// A session that ended: back to sign-in, which then returns to the page
// that was open (owner, 2026-12-21), when it can be read (the top window
// may be another system's).
function toLogin() {
	if (location.pathname.startsWith('/login') || location.pathname.startsWith('/setup') || location.pathname.startsWith('/network/confirm')) return;
	const w = window.top ?? window;
	let here = '';
	try { here = w.location.pathname + w.location.search; } catch { /* another origin */ }
	w.location.href = loginHref(here);
}

async function handle(r) {
	const body = await r.json().catch(() => ({}));
	if (r.status === 401 && body.code === 'login_required') toLogin();
	if (!r.ok) throw new ApiError(r.status, body.code, body.message || `${r.status} ${r.statusText}`);
	return body;
}

// signal cancels a read; a page's refresh passes one with a time limit
// (poll.js).
async function get(path, signal) {
	try {
		const body = await handle(await fetch(apiPath(path), { signal, headers: { Accept: 'application/json' } }));
		// canceled while the answer came in: body would be empty
		signal?.throwIfAborted();
		return body;
	} catch (e) {
		if (signal?.reason?.name === 'TimeoutError') throw new Error('No answer in time. Trying again.');
		throw e;
	}
}

// Every state-changing request carries X-Packrat (CSRF protection).
async function post(path, data, signal) {
	return handle(await fetch(apiPath(path), {
		method: 'POST',
		headers: { 'Content-Type': 'application/json', Accept: 'application/json', 'X-Packrat': '1' },
		body: JSON.stringify(data ?? {}),
		signal
	}));
}

const qs = (o) => Object.entries(o).flatMap(([k, v]) => (Array.isArray(v) ? v.map((x) => [k, x]) : v === undefined || v === '' ? [] : [[k, v]])).map(([k, v]) => `${encodeURIComponent(k)}=${encodeURIComponent(v)}`).join('&');

// Files (#114): a download is a plain link (GET, the session cookie).
export const filesDownloadURL = (o) => apiPath('/api/v1/files/download?' + qs(o));
// A file to show in the page (owner, 2027-01-02).
export const filesViewURL = (o) => apiPath('/api/v1/files/view?' + qs(o));
// The same for the editor: its text, and the tag a save names.
export async function filesText(o, signal) {
	const r = await fetch(filesViewURL({ ...o, text: '1' }), { signal });
	if (!r.ok) await handle(r);
	return { raw: new TextDecoder('utf-8', { ignoreBOM: true }).decode(await r.arrayBuffer()), etag: r.headers.get('ETag') ?? '' };
}
// Saves an edited file over the version that was opened, and only that one
// (409 changed); the old content goes to the recycle bin.
export async function filesSave(place, path, text, etag) {
	const headers = { 'Content-Type': 'application/octet-stream', Accept: 'application/json', 'X-Packrat': '1', 'If-Match': etag };
	return handle(await fetch(apiPath('/api/v1/files/upload?' + qs({ place, path, replace: '1', keep: '1' })), { method: 'POST', headers, body: new Blob([text]) }));
}
// a file from a restic snapshot, or a folder as a .zip (Phase 13)
export const logsDownloadURL = (o) => apiPath('/api/v1/logs/download?' + qs(o));
export const containerLinesDownloadURL = (o) => apiPath('/api/v1/docker/lines/download?' + qs(o));
export const resticDumpURL = (repo, snapshot, path) => apiPath(`/api/v1/restic/repos/${encodeURIComponent(repo)}/dump?` + qs({ snapshot, path }));

// filesUpload sends one file with progress (XMLHttpRequest: fetch has no
// upload progress). onprogress gets the bytes sent so far.
export function filesUpload(place, path, file, onprogress, replace = false) {
	return new Promise((resolve, reject) => {
		const x = new XMLHttpRequest();
		x.open('POST', apiPath('/api/v1/files/upload?' + qs({ place, path, replace: replace ? '1' : '' })));
		x.setRequestHeader('X-Packrat', '1');
		x.upload.onprogress = (e) => onprogress?.(e.loaded);
		x.onload = () => {
			// As handle(): a body that isn't JSON (a proxy's 413 or 502
			// page) must still settle the promise, or the upload hangs.
			let body = {};
			try {
				body = JSON.parse(x.responseText || '{}') ?? {};
			} catch {
				body = {};
			}
			if (x.status === 401 && body.code === 'login_required') toLogin();
			x.status >= 200 && x.status < 300 ? resolve(body) : reject(new ApiError(x.status, body.code, body.message || `${x.status} ${x.statusText}`.trim()));
		};
		x.onerror = () => reject(new ApiError(0, 'network', 'the upload was cut off'));
		x.onabort = () => reject(new ApiError(0, 'aborted', 'the upload was canceled'));
		x.send(file);
	});
}

// postFile sends a file as the request body (an app's icon).
async function postFile(path, file) {
	return handle(await fetch(apiPath(path), { method: 'POST', headers: { 'Content-Type': 'application/octet-stream', Accept: 'application/json', 'X-Packrat': '1' }, body: file }));
}

export const api = {
	remotes: () => get('/api/v1/remotes'),
	remoteProviders: () => get('/api/v1/remotes/providers'),
	addRemote: (name, type, options) => post('/api/v1/remotes/add', { name, type, options }),
	previewRemotes: (content) => post('/api/v1/remotes/import/preview', { content }),
	importRemotes: (content, pick) => post('/api/v1/remotes/import', { content, pick }),
	testRemote: (name) => post('/api/v1/remotes/test', { name }),
	removeRemote: (name) => post('/api/v1/remotes/remove', { name }),
	planMount: (q) => post('/api/v1/remotes/mount/plan', q),
	applyMount: (q) => post('/api/v1/remotes/mount/apply', q),
	unmountRemote: (name) => post('/api/v1/remotes/unmount', { name }),
	filesPlaces: (signal) => get('/api/v1/files/places', signal),
	filesList: (place, path, snapshot, hidden = false) => get('/api/v1/files/list?' + qs({ place, path, snapshot, hidden: hidden ? '1' : '' })),
	filesSnapshots: (place, path = '') => get('/api/v1/files/snapshots?' + qs({ place, path })),
	filesVersions: (place, path, backups = false) => get('/api/v1/files/versions?' + qs({ place, path, backups: backups ? '1' : '' })),
	filesMkdir: (place, path) => post('/api/v1/files/mkdir', { place, path }),
	filesRename: (place, path, to) => post('/api/v1/files/rename', { place, path, to }),
	filesTrash: (place, paths) => post('/api/v1/files/trash', { place, paths }),
	// between shares, pools and disks: the review, then its revision; to or
	// from a remote: no review (Phase 16)
	filesCopyPlan: (place, paths, to_place, to, replace = '', move = false) => post('/api/v1/files/copy/plan', { place, paths, to_place, to, replace, move }),
	// a copy or move started in Files: a share user sees only their own moves
	filesJob: (id, signal) => get(`/api/v1/files/jobs/${id}`, signal),
	filesJobCancel: (id) => post(`/api/v1/files/jobs/${id}/cancel`),
	filesCopy: (place, paths, to_place, to, revision, replace = '', move = false) => post('/api/v1/files/copy', { place, paths, to_place, to, revision, replace, move }),
	// the recycle bin (owner, 2026-12-19)
	filesBin: (place, user = '') => get('/api/v1/files/bin?' + qs({ place, user })),
	filesBinRestore: (place, ids) => post('/api/v1/files/bin/restore', { place, ids }),
	filesBinDelete: (place, ids) => post('/api/v1/files/bin/delete', { place, ids }),
	filesBinEmpty: (place, user = '') => post('/api/v1/files/bin/empty', { place, user }),
	filesRestore: (place, snapshot, paths, to, replace = false) => post('/api/v1/files/restore', { place, snapshot, paths, to, replace }),
	// from a backup (snapshot restic:…, Phase 13): a review, then a job
	filesRestorePlan: (place, snapshot, paths, to) => post('/api/v1/files/restore', { place, snapshot, paths, to, plan: true }),
	filesRestoreApply: (place, snapshot, paths, to, revision) => post('/api/v1/files/restore', { place, snapshot, paths, to, revision }),
	status: (signal) => get('/api/v1/status', signal),
	disks: (signal) => get('/api/v1/disks', signal),
	disk: (name, signal) => get(`/api/v1/disks/${encodeURIComponent(name)}`, signal),
	pools: (signal) => get('/api/v1/pools', signal),
	folders: (path) => get('/api/v1/files/folders?path=' + encodeURIComponent(path)),
	pool: (id) => get(`/api/v1/pools/${encodeURIComponent(id)}`),
	throughput: (signal) => get('/api/v1/network/throughput', signal),
	netClients: (signal) => get('/api/v1/network/clients', signal),
	authState: (signal) => get('/api/v1/auth/state', signal),
	login: (username, password, code) => post('/api/v1/auth/login', { username, password, ...(code ? { code } : {}) }),
	logout: () => post('/api/v1/auth/logout'),
	mode: () => get('/api/v1/mode'),
	setMode: (mode, confirm) => post('/api/v1/mode', { mode, ...(confirm ? { confirm } : {}) }),
	imports: () => get('/api/v1/imports'),
	probeDisks: () => post('/api/v1/imports/probe'),
	planImport: (opts) => post('/api/v1/imports/plan', opts),
	applyImport: (opts) => post('/api/v1/imports/apply', opts),
	builder: () => get('/api/v1/builder'),
	planSingleDisk: (opts) => post('/api/v1/singledisk/plan', opts),
	applySingleDisk: (opts) => post('/api/v1/singledisk/apply', opts),
	planCreate: (opts) => post('/api/v1/builder/plan', opts),
	applyCreate: (opts) => post('/api/v1/builder/apply', opts),
	monitor: (range = 'live', group = true, sort = 'cpu', tree = false, signal) => get(`/api/v1/monitor?range=${range}&group=${group ? 1 : 0}&sort=${sort}${tree ? '&tree=1' : ''}`, signal),
	poolDisks: (pool) => get(`/api/v1/pools/${encodeURIComponent(pool)}/disks`),
	removeInfo: (pool, disk) => get(`/api/v1/pools/${encodeURIComponent(pool)}/remove/${encodeURIComponent(disk)}`),
	replaceInfo: (pool, disk) => get(`/api/v1/pools/${encodeURIComponent(pool)}/replace/${encodeURIComponent(disk)}`),
	planPoolDisks: (opts) => post('/api/v1/pooldisks/plan', opts),
	applyPoolDisks: (opts) => post('/api/v1/pooldisks/apply', opts),
	planDestroy: (pool, opts) => post(`/api/v1/pools/${encodeURIComponent(pool)}/destroy/plan`, opts),
	applyDestroy: (pool, opts) => post(`/api/v1/pools/${encodeURIComponent(pool)}/destroy/apply`, opts),
	locateDisk: (disk, on) => post(`/api/v1/disks/${encodeURIComponent(disk)}/locate`, { on }),
	spindown: (signal) => get('/api/v1/spindown', signal),
	setPoolSpindown: (pool, after_minutes) => post(`/api/v1/pools/${encodeURIComponent(pool)}/spindown`, { after_minutes }),
	setDiskSpindown: (disk, after_minutes) => post(`/api/v1/disks/${encodeURIComponent(disk)}/spindown`, { after_minutes }),
	spinDownNow: (disk) => post(`/api/v1/disks/${encodeURIComponent(disk)}/spindown`, {}),
	maintenance: (signal) => get('/api/v1/maintenance', signal),
	setSchedule: (change) => post('/api/v1/maintenance/schedule', change),
	planJob: (req) => post('/api/v1/jobs/plan', req),
	runJob: (req) => post('/api/v1/jobs', req),
	job: (id, signal) => get(`/api/v1/jobs/${id}`, signal),
	// brief: what runs and comes up, without the history
	jobs: (group, q, signal, brief = false) => get('/api/v1/jobs?' + qs({ group, q, brief: brief ? '1' : '' }), signal),
	jobCounts: (signal) => get('/api/v1/jobs?counts=1', signal),
	cancelJob: (id) => post(`/api/v1/jobs/${id}/cancel`),
	dismissJob: (id) => post(`/api/v1/jobs/${id}/dismiss`),
	dismissJobs: () => post('/api/v1/jobs/dismiss'),
	notifications: (signal) => get('/api/v1/notifications', signal),
	saveChannel: (c) => post('/api/v1/notifications/channel', c),
	enableChannel: (kind, enabled) => post(`/api/v1/notifications/channel/${kind}/enable`, { enabled }),
	removeChannel: (kind) => post(`/api/v1/notifications/channel/${kind}/remove`),
	testChannel: (channel) => post('/api/v1/notifications/test', { channel }),
	testDraft: (draft) => post('/api/v1/notifications/test', { draft }),
	setHeartbeat: (address) => post('/api/v1/notifications/heartbeat', { address }),
	heartbeatOff: () => post('/api/v1/notifications/heartbeat/off'),
	testHeartbeat: (address = '') => post('/api/v1/notifications/heartbeat/test', { address }),
	setRule: (rule) => post('/api/v1/notifications/rule', rule),
	setQuiet: (q) => post('/api/v1/notifications/quiet', q),
	pauseNotify: (minutes) => post('/api/v1/notifications/pause', { minutes }),
	alerts: (limit = 200, before = 0, signal) => get(`/api/v1/alerts?limit=${limit}${before ? `&before=${before}` : ''}`, signal),
	dismissAlert: (id) => post(`/api/v1/alerts/${id}/dismiss`, {}),
	kernel: (signal) => get('/api/v1/system/kernel', signal),
	datasets: (pool) => get(`/api/v1/datasets?pool=${encodeURIComponent(pool)}`),
	snapshots: (name) => get(`/api/v1/datasets/snapshots?name=${encodeURIComponent(name)}`),
	planDataset: (q) => post('/api/v1/datasets/plan', q),
	applyDataset: (q) => post('/api/v1/datasets/apply', q),
	subvolumes: (pool) => get('/api/v1/subvolumes?pool=' + encodeURIComponent(pool)),
	planSubvol: (q) => post('/api/v1/subvolumes/plan', q),
	applySubvol: (q) => post('/api/v1/subvolumes/apply', q),
	restic: (fresh, signal) => get('/api/v1/restic' + (fresh ? '?fresh=1' : ''), signal),
	// the backup of this NAS's own settings (Phase 18)
	settingsBackup: (fresh) => get('/api/v1/settings-backup' + (fresh ? '?fresh=1' : '')),
	planSettingsBackup: (q) => post('/api/v1/settings-backup/plan', q),
	applySettingsBackup: (q) => post('/api/v1/settings-backup/apply', q),
	settingsSheet: (q) => post('/api/v1/settings-backup/sheet', q),
	settingsSheetSaved: (q) => post('/api/v1/settings-backup/sheet/saved', q),
	coverage: (sizes) => get('/api/v1/backup/coverage' + (sizes ? '?sizes=1' : '')),
	markCoverage: (q) => post('/api/v1/backup/coverage', q),
	resticStacks: (plan, sizes) => get('/api/v1/restic/stacks?' + qs({ plan, sizes: sizes ? '1' : '' })),
	planRestic: (q) => post('/api/v1/restic/plan', q),
	applyRestic: (q) => post('/api/v1/restic/apply', q),
	planResticRepo: (q) => post('/api/v1/restic/repos/plan', q),
	applyResticRepo: (q) => post('/api/v1/restic/repos/apply', q),
	planResticCopy: (q) => post('/api/v1/restic/copies/plan', q),
	applyResticCopy: (q) => post('/api/v1/restic/copies/apply', q),
	resticLocks: (repo) => get(`/api/v1/restic/repos/${encodeURIComponent(repo)}/locks`),
	resticSnapshots: (repo, fresh) => get(`/api/v1/restic/repos/${encodeURIComponent(repo)}/snapshots` + (fresh ? '?fresh=1' : '')),
	resticLs: (repo, snapshot, path) => get(`/api/v1/restic/repos/${encodeURIComponent(repo)}/ls?` + qs({ snapshot, path })),
	planResticRestore: (q) => post('/api/v1/restic/restore/plan', q),
	applyResticRestore: (q) => post('/api/v1/restic/restore/apply', q),
	replication: (fresh, signal) => get('/api/v1/replication' + (fresh ? '?fresh=1' : ''), signal),
	planReplication: (q) => post('/api/v1/replication/plan', q),
	applyReplication: (q) => post('/api/v1/replication/apply', q),
	// linked systems as targets, and the copies they store here (Phase 20)
	replicationSizes: () => get('/api/v1/replication/sizes'),
	replicationSystems: () => get('/api/v1/replication/systems'),
	heldCopies: () => get('/api/v1/replication/held'),
	planBringBack: (q) => post('/api/v1/replication/bring-back/plan', q),
	applyBringBack: (q) => post('/api/v1/replication/bring-back/apply', q),
	computers: () => get('/api/v1/computers'),
	planComputers: (q) => post('/api/v1/computers/plan', q),
	applyComputers: (q) => post('/api/v1/computers/apply', q),
	copies: (signal) => get('/api/v1/copies', signal),
	planCopies: (q) => post('/api/v1/copies/plan', q),
	applyCopies: (q) => post('/api/v1/copies/apply', q),
	syncs: (signal) => get('/api/v1/syncs', signal),
	planSync: (q) => post('/api/v1/syncs/plan', q),
	applySync: (q) => post('/api/v1/syncs/apply', q),
	testSync: (name) => post('/api/v1/syncs/test', { name }),
	snapshotPlans: () => get('/api/v1/snapshots'),
	planSnapshot: (q) => post('/api/v1/snapshots/plan', q),
	applySnapshot: (q) => post('/api/v1/snapshots/apply', q),
	planSnapshotRemove: (q) => post('/api/v1/snapshots/remove/plan', q),
	applySnapshotRemove: (q) => post('/api/v1/snapshots/remove/apply', q),
	// Overview › Apps (owner, 2026-12-13)
	apps: (signal) => get('/api/v1/apps', signal).then((r) => ({ ...r, apps: (r.apps ?? []).map((a) => ({ ...a, icon_url: a.icon_url ? apiPath(a.icon_url) : a.icon_url })) })),
	appCandidates: () => get('/api/v1/apps/candidates'),
	addApp: (q) => post('/api/v1/apps/add', q),
	setApp: (q) => post('/api/v1/apps/set', q),
	removeApp: (id) => post('/api/v1/apps/remove', { id }),
	orderApps: (ids) => post('/api/v1/apps/order', { ids }),
	renameAppGroup: (from, to) => post('/api/v1/apps/group', { from, to }),
	uploadAppIcon: (id, file) => postFile(`/api/v1/apps/${encodeURIComponent(id)}/icon`, file),
	docker: (signal) => get('/api/v1/docker', signal),
	dockerBrief: (signal) => get('/api/v1/docker?brief=1', signal),
	dockerResources: (signal) => get('/api/v1/docker/resources', signal),
	planDockerResource: (q) => post('/api/v1/docker/resources/plan', q),
	applyDockerResource: (q) => post('/api/v1/docker/resources/apply', q),
	checkStackUpdates: () => post('/api/v1/docker/updates/check'),
	autoStackUpdates: (name, on) => post('/api/v1/docker/updates/auto', { name, on }),
	dailyStackUpdates: (on) => post('/api/v1/docker/updates/daily', { on }),
	startDocker: () => post('/api/v1/docker/start'),
	stackEnv: (stack, values) => get('/api/v1/docker/env?' + qs({ stack, values: values ? '1' : '' })),
	planStack: (q) => post('/api/v1/docker/plan', q),
	dockerTemplates: () => get('/api/v1/docker/templates'),
	dockerTemplate: (key, port, stacksDir) => get(`/api/v1/docker/template?${new URLSearchParams({ key, port: String(port || ''), stacks_dir: stacksDir || '' })}`),
	applyStack: (q) => post('/api/v1/docker/apply', q),
	// service '' is the whole stack, tail then per container
	containerLines: (o, signal) => get('/api/v1/docker/lines?' + qs(o), signal),
	shares: (signal) => get('/api/v1/shares', signal),
	planShare: (q) => post('/api/v1/shares/plan', q),
	applyShare: (q) => post('/api/v1/shares/apply', q),
	planInside: (q, signal) => post('/api/v1/shares/inside/plan', q, signal),
	applyInside: (q) => post('/api/v1/shares/inside/apply', q),
	accounts: () => get('/api/v1/accounts'),
	planAccount: (q) => post('/api/v1/accounts/plan', q),
	applyAccount: (q) => post('/api/v1/accounts/apply', q),
	userQuotas: (user) => get(`/api/v1/accounts/${encodeURIComponent(user)}/quotas`),
	quotaTotals: () => get('/api/v1/quotas'),
	shareSpace: (name) => get(`/api/v1/shares/${encodeURIComponent(name)}/space`),
	planQuota: (q) => post('/api/v1/quotas/plan', q),
	applyQuota: (q) => post('/api/v1/quotas/apply', q),
	davPasswords: (user) => get(`/api/v1/accounts/${encodeURIComponent(user)}/webdav`),
	addDavPassword: (user, name) => post(`/api/v1/accounts/${encodeURIComponent(user)}/webdav`, { name }),
	removeDavPassword: (user, name) => post(`/api/v1/accounts/${encodeURIComponent(user)}/webdav/remove`, { name }),
	firewall: (signal) => get('/api/v1/firewall', signal),
	firewallPlan: (q) => post('/api/v1/firewall/plan', q),
	tailscale: (signal) => get('/api/v1/tailscale', signal),
	wireguard: (signal) => get('/api/v1/wireguard', signal),
	wireguardPlan: (q) => post('/api/v1/wireguard/plan', q),
	wireguardApply: (q) => post('/api/v1/wireguard/apply', q),
	wgConnections: (signal) => get('/api/v1/wireguard/connections', signal),
	wgConnPlan: (q) => post('/api/v1/wireguard/connections/plan', q),
	wgConnApply: (q) => post('/api/v1/wireguard/connections/apply', q),
	proxy: (signal) => get('/api/v1/proxy', signal),
	proxyPlan: (q) => post('/api/v1/proxy/plan', q),
	proxyApply: (q) => post('/api/v1/proxy/apply', q),
	proxyDNS: (q) => post('/api/v1/proxy/dns', q),
	proxyPeople: () => get('/api/v1/proxy/people'),
	proxyRenew: (name) => post('/api/v1/proxy/renew', { name }),
	ddns: (signal) => get('/api/v1/ddns', signal),
	ddnsSet: (q) => post('/api/v1/ddns', q),
	ddnsUpdate: () => post('/api/v1/ddns/update'),
	ddnsOff: () => post('/api/v1/ddns/off'),
	tailscalePlan: (q) => post('/api/v1/tailscale/plan', q),
	tailscaleApply: (q) => post('/api/v1/tailscale/apply', q),
	zerotier: (signal) => get('/api/v1/zerotier', signal),
	zerotierPlan: (q) => post('/api/v1/zerotier/plan', q),
	zerotierApply: (q) => post('/api/v1/zerotier/apply', q),
	netbird: (signal) => get('/api/v1/netbird', signal),
	netbirdPlan: (q) => post('/api/v1/netbird/plan', q),
	netbirdApply: (q) => post('/api/v1/netbird/apply', q),
	beszel: (signal) => get('/api/v1/beszel', signal),
	// the system's log (Phase 23); signal stops a search
	logs: (o, signal) => get('/api/v1/logs?' + qs(o), signal),
	logsAbout: () => get('/api/v1/logs/about'),
	keepLogs: (dry_run) => post('/api/v1/logs/keep', { dry_run }),
	beszelLog: () => get('/api/v1/beszel/log'),
	beszelPlan: (q) => post('/api/v1/beszel/plan', q),
	beszelApply: (q) => post('/api/v1/beszel/apply', q),
	pangolin: (signal) => get('/api/v1/pangolin', signal),
	pangolinLog: () => get('/api/v1/pangolin/log'),
	pangolinPlan: (q) => post('/api/v1/pangolin/plan', q),
	pangolinApply: (q) => post('/api/v1/pangolin/apply', q),
	firewallApply: (q) => post('/api/v1/firewall/apply', q),
	network: (signal) => get('/api/v1/network', signal),
	planNetwork: (q) => post('/api/v1/network/plan', q),
	applyNetwork: (q) => post('/api/v1/network/apply', q),
	confirmNetwork: (token) => post('/api/v1/network/confirm', { token }),
	keepNetwork: () => post('/api/v1/network/keep'),
	undoNetwork: () => post('/api/v1/network/undo'),
	tools: (signal) => get('/api/v1/system/tools', signal),
	planTools: (install, latest, tested) => post('/api/v1/system/tools/plan', { install, latest, tested }),
	applyTools: (install, revision, latest, tested) => post('/api/v1/system/tools/apply', { install, revision, latest, tested }),
	planZFSKey: () => post('/api/v1/system/tools/zfs-key/plan', {}),
	applyZFSKey: (password, revision) => post('/api/v1/system/tools/zfs-key/apply', { password, revision }),
	updates: (signal) => get('/api/v1/updates', signal),
	checkUpdates: () => post('/api/v1/updates/check'),
	checkReleases: (now = false) => post('/api/v1/updates/releases/check', now ? { now: true } : {}),
	planUpdates: (what) => post('/api/v1/updates/plan', { what }),
	applyUpdates: (what, revision, version) => post('/api/v1/updates/apply', { what, revision, ...(version ? { version } : {}) }),
	restartNAS: (when) => post('/api/v1/updates/restart', { when }),
	shutdownNAS: () => post('/api/v1/system/shutdown'),
	updateSettings: (q) => post('/api/v1/updates/settings', q),
	system: () => get('/api/v1/system'),
	planSystem: (q) => post('/api/v1/system/plan', q),
	applySystem: (q) => post('/api/v1/system/apply', q),
	// restoring a settings backup (Phase 18 part 2)
	recovery: () => get('/api/v1/recovery'),
	recoveryPools: () => get('/api/v1/recovery/pools'),
	recoveryTools: (kind) => get('/api/v1/recovery/tools?kind=' + encodeURIComponent(kind)),
	recoveryLinked: () => get('/api/v1/recovery/linked'),
	recoveryLinkedCheck: (q) => post('/api/v1/recovery/linked/check', q),
	recoveryLink: (q) => post('/api/v1/recovery/linked', q),
	recoveryInstall: (q) => post('/api/v1/recovery/tools', q),
	recoveryBegin: (code) => post('/api/v1/recovery/begin', { code }),
	recoveryFind: (q) => post('/api/v1/recovery/find', q),
	recoveryLoad: (id) => post('/api/v1/recovery/load', { id }),
	recoveryReview: (choices) => post('/api/v1/recovery/review', choices),
	recoveryStart: (q) => post('/api/v1/recovery/start', q),
	recoveryAgain: () => post('/api/v1/recovery/again', {}),
	recoveryResume: (items) => post('/api/v1/recovery/resume', { items }),
	recoveryTurnOn: () => post('/api/v1/recovery/turn-on', { confirmed: true }),
	recoveryForget: () => post('/api/v1/recovery/forget', {}),
	recoveryFinish: () => post('/api/v1/recovery/finish', {}),
	setupBegin: (code) => post('/api/v1/setup/begin', { code }),
	setupAdmin: (code, username, password) => post('/api/v1/setup/admin', { code, username, password }),
	setupFinish: () => post('/api/v1/setup/finish'),
	mePassword: (current, next) => post('/api/v1/me/password', { current, new: next }),
	setAppearance: (theme, fonts) => post('/api/v1/appearance', { theme, fonts }),
	// linked systems (owner, 2026-12-14): always this NAS's own, never a
	// linked system's (a window of one can't manage links)
	systems: (check = false, signal) => get(`/api/v1/systems${check ? '?check=1' : ''}`, signal),
	systemCode: (access) => post('/api/v1/systems/code', { access }),
	cancelSystemCode: () => post('/api/v1/systems/code/cancel'),
	checkSystem: (url, code) => post('/api/v1/systems/check', { url, code }),
	linkSystem: (q) => post('/api/v1/systems/link', q),
	setSystem: (q) => post('/api/v1/systems/set', q),
	removeSystem: (name) => post('/api/v1/systems/remove', { name }),
	allowSystem: (name, access) => post('/api/v1/systems/peers/set', { name, access }),
	revokeSystem: (name) => post('/api/v1/systems/peers/revoke', { name }),
	// a linked system's alerts, through this NAS (the desktop's bell)
	alertsOn: (name, limit = 15, signal) => get(`/api/v1/systems/${encodeURIComponent(name)}/api/v1/alerts?limit=${limit}`, signal),
	dismissAlertOn: (name, id) => post(`/api/v1/systems/${encodeURIComponent(name)}/api/v1/alerts/${id}/dismiss`),
	// the desktop (owner, 2026-12-14): the NAS holds each person's desktop
	myDesktop: () => get('/api/v1/me/desktop'),
	saveMyDesktop: (d) => post('/api/v1/me/desktop', d),
	resetMyDesktop: () => post('/api/v1/me/desktop/reset'),
	// the enclosure: where each disk sits (Storage › Disks)
	enclosure: (signal) => get('/api/v1/enclosure', signal),
	enclosureModels: (signal) => get('/api/v1/enclosure/models', signal),
	saveEnclosure: (e) => post('/api/v1/enclosure', e),
	clearEnclosure: () => post('/api/v1/enclosure/clear'),
	// a 10-inch rack laid out, saving nothing: { enclosure, drawing }
	rackLayout: (rack) => post('/api/v1/enclosure/rack', rack),
	myWallpaperUrl: '/api/v1/me/desktop/wallpaper',
	uploadMyWallpaper: (file) => postFile('/api/v1/me/desktop/wallpaper', file),
	removeMyWallpaper: () => post('/api/v1/me/desktop/wallpaper/remove'),
	desktops: () => get('/api/v1/desktop'),
	setDefaultDesktop: (from, role = 'admin') => post('/api/v1/desktop/default', { from, role }),
	clearDefaultDesktop: () => post('/api/v1/desktop/default/clear'),
	meTOTPBegin: () => post('/api/v1/me/totp/begin'),
	meTOTPEnable: (secret, code) => post('/api/v1/me/totp/enable', { secret, code })
};
