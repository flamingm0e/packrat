<script>
	// Backups (design: BackupsSplit.dc.html, owner 2026-12-09; first
	// Backups.dc.html): ZFS snapshot plans, restic plans, ZFS replication
	// plans, and sync jobs (rsync, rclone) listed with them (owner,
	// 2026-12-07; edited on Sync jobs), in one list beside the picked plan,
	// a form, or a summary when nothing is picked; one New plan button asks
	// which kind. What's covered (the 3-2-1 check, Phase 18) opens in their
	// place.
	// Other tools' snapshot schedules are shown and can be turned off; a
	// plan waits while one covers its pool.
	import { page } from '$app/state';
	import { afterNavigate } from '$app/navigation';
	import { onMount, tick } from 'svelte';
	import { api } from '#lib/api.js';
	import { sources } from '#lib/appdata.js';
	import { bytes, whenIn } from '#lib/format.js';
	import { keepSizes, preset } from '#lib/coverage.js';
	import Coverage from './Coverage.svelte';
	import Restic from './Restic.svelte';
	import ResticRepo from './ResticRepo.svelte';
	import ResticCopy from './ResticCopy.svelte';
	import Replication from './Replication.svelte';
	import BringBack from './BringBack.svelte';
	import Copies from './Copies.svelte';
	import Computers from './Computers.svelte';
	import Held from './Held.svelte';
	import Settings from './Settings.svelte';
	import SnapshotRemove from '#lib/SnapshotRemove.svelte';

	let ov = $state(null), error = $state(''), mode = $state('read-only'), sel = $state('');
	// Other snapshots: the group whose removal is being reviewed ({ group })
	let removing = $state(null);
	let form = $state(null), plan = $state(null), planned = null, planErr = $state(''), planning = $state(false), busy = $state(false), result = $state(null);
	let confirmDelete = $state(false), runMsg = $state('');
	// restic plans: rsel selects one (sel is then ''); rEdit is undefined
	// (no form), null (a new plan) or the plan being edited
	let rov = $state({ installed: false, plans: [], repos: [] }), rsel = $state(''), rEdit = $state(undefined), newPassword = $state(''), pwCopied = $state(false);
	// restic repositories (Phase 13): xsel picks one; xEdit like rEdit
	let xsel = $state(''), xEdit = $state(undefined), xProgram = $state('restic'), noteBusy = $state(false);
	// a second copy of a repository (Phase 24): undefined (no form), or
	// { from } for a new one, or { copy } to edit
	let copyEdit = $state(undefined);
	// other computers that back up here (Phase 24, part 2): msel is the
	// picked one ('#': the server); mstart opens its set-up or Add form
	let pcs = $state({ on: false, computers: [], pools: [], proxy_certs: [] }), msel = $state(''), mstart = $state(''), pcBusy = $state(false);
	// the backup of this NAS's settings (Phase 18): one, picked or not;
	// settingsBusy: its form or the sheet is open
	let nas = $state(null), nsel = $state(false), nstart = $state(''), settingsBusy = $state(false);
	// replication plans: psel selects one; pEdit like rEdit
	let pov = $state({ plans: [], datasets: [], key: '' }), psel = $state(''), pEdit = $state(undefined);
	// sync jobs (rsync and rclone), shown with the plans; edited on Sync jobs
	let sv = $state({ jobs: [], rclone: [] });
	// what has a copy: covering, its screen is open; fill: what a new plan
	// starts with, from Back it up…
	let cov = $state(null), covering = $state(false), fill = $state(null);
	async function loadCov() { try { cov = keepSizes(await api.coverage(), cov); } catch { /* the rest of the page works without it */ } }
	function backUp(i) {
		const p = preset(i);
		newPlan(p ? 'restic' : 'repl');
		fill = p;
		tick().then(() => detailEl?.scrollIntoView({ behavior: 'smooth', block: 'start' }));
	}
	// ssel: a picked sync job (its key); choosing: the New plan choice is open
	let ssel = $state(''), csel = $state(''), hsel = $state(''), held = $state({ systems: [], pools: [] }), hback = $state(null), hjob = $state(null), cps = $state({ senders: [] }), choosing = $state(false), filter = $state('all'), q = $state(''), detailEl = $state(null), first = true;

	// ?plan= and ?repo= open one. A link to them on this page itself (a
	// plan's "open the repository", a repository's "Used by") only changes
	// the address, so it is read again after every navigation.
	function fromAddress() {
		const want = page.url.searchParams.get('plan'), repo = page.url.searchParams.get('repo');
		const own = page.url.searchParams.get('settings'), from = page.url.searchParams.get('copies');
		const pc = page.url.searchParams.get('computer');
		covering = !!page.url.searchParams.get('coverage');
		const kept = page.url.searchParams.get('held');
		if (kept) only('held', kept);
		if (covering) { only('', ''); covering = true; return; }
		if (own && nas) { only('nas', 'Settings'); nstart = own === 'setup' && !nas.on ? 'setup' : ''; }
		else if (want && ov?.plans.some((p) => p.name === want)) only('snap', want);
		else if (want && rov.plans.some((p) => p.name === want)) only('restic', want);
		else if (want && pov.plans.some((p) => p.name === want)) only('repl', want);
		else if (pc && pcs.computers.some((x) => x.name === pc)) only('pc', pc);
		else if (page.url.searchParams.get('computers') && (pcs.on || pcs.computers.length)) only('pc', '#');
		else if (from && cps.senders.some((x) => x.name === from)) only('copies', from);
		else if (repo && (rov.repos ?? []).some((x) => x.name === repo)) only('repo', repo);
		else return;
		if (matchMedia('(max-width: 760px)').matches) tick().then(() => detailEl?.scrollIntoView({ behavior: 'smooth', block: 'start' }));
	}
	afterNavigate(() => { if (!first) fromAddress(); });

	async function load(fresh = false) {
		try {
			const [o, s, r, y, z, n, c, d] = await Promise.all([api.snapshotPlans(), api.authState(), api.restic(fresh), api.syncs().catch(() => null), api.replication(fresh).catch(() => null), api.settingsBackup(fresh).catch(() => null), api.copies().catch(() => null), api.computers().catch(() => null)]);
			ov = o; mode = s.mode; rov = r; error = '';
			if (y) sv = y;
			if (z) pov = z;
			if (n) nas = n;
			if (c) cps = c;
			if (d) pcs = d;
			// nothing is picked at first (owner 2026-12-09); ?plan= opens one
			if (first) {
				first = false;
				fromAddress();
			}
			if (sel && !o.plans.some((p) => p.name === sel)) sel = '';
			if (rsel && !r.plans.some((p) => p.name === rsel)) rsel = '';
			if (psel && !pov.plans.some((p) => p.name === psel)) psel = '';
			if (xsel && !(r.repos ?? []).some((x) => x.name === xsel)) xsel = '';
			if (msel && msel !== '#' && !pcs.computers.some((x) => x.name === msel)) msel = '';
			if (csel && !cps.senders.some((x) => x.name === csel)) csel = '';
			if (ssel && !syncs.some((j) => j.key === ssel)) ssel = '';
			// a repository or target that hasn't answered yet: its answer is
			// asked for again soon instead of at the next 20 seconds
			clearTimeout(again);
			if ([...(rov.plans ?? []), ...(pov.plans ?? []), ...(nas?.repos ?? []).filter((x) => x.picked)].some((p) => p.reading)) again = setTimeout(() => { if (!form && rEdit === undefined && pEdit === undefined && xEdit === undefined && copyEdit === undefined && !pcBusy && !settingsBusy && !busy && !document.hidden) load(); }, 5000);
		} catch (e) { error = e.message; }
	}
	let again;
	// this NAS's copies on the linked systems, which are asked for them:
	// apart from the rest, so the page doesn't wait
	async function loadHeld() {
		try { held = await api.heldCopies(); } catch { return; }
		if (hsel && !lost.some((x) => x.system === hsel)) hsel = '';
	}
	const lost = $derived(held.systems.filter((x) => x.waits || (x.ok && x.datasets.some((d) => !d.plan))));
	onMount(() => {
		load();
		loadHeld();
		const h = setInterval(() => { if (!document.hidden && !hback) loadHeld(); }, 120000);
		loadCov();
		const t = setInterval(() => { if (!form && rEdit === undefined && pEdit === undefined && xEdit === undefined && copyEdit === undefined && !pcBusy && !settingsBusy && !busy && !document.hidden) load(); }, 20000);
		return () => { clearInterval(t); clearInterval(h); clearTimeout(again); };
	});
	$effect(() => {
		const on = (e) => { mode = e.detail; };
		window.addEventListener('packrat:mode', on);
		return () => window.removeEventListener('packrat:mode', on);
	});

	const readOnly = $derived(mode === 'read-only');
	const cur = $derived(ov?.plans.find((p) => p.name === sel));
	const rcur = $derived(rov.plans.find((p) => p.name === rsel));
	const pcur = $derived(pov.plans.find((p) => p.name === psel));
	const xcur = $derived((rov.repos ?? []).find((x) => x.name === xsel));
	const hcur = $derived(lost.find((x) => x.system === hsel));
	const ccur = $derived(cps.senders.find((x) => x.name === csel));
	const scur = $derived(syncs.find((j) => j.key === ssel));
	// one picked at a time; the forms and the New plan choice close
	function only(k, name) {
		sel = k === 'snap' ? name : ''; rsel = k === 'restic' ? name : ''; psel = k === 'repl' ? name : ''; ssel = k === 'sync' ? name : ''; csel = k === 'copies' ? name : ''; msel = k === 'pc' ? name : ''; mstart = ''; pcBusy = false; hsel = k === 'held' ? name : ''; hback = null; hjob = null; xsel = k === 'repo' ? name : ''; nsel = k === 'nas'; nstart = ''; covering = false; fill = null;
		form = null; rEdit = undefined; pEdit = undefined; xEdit = undefined; copyEdit = undefined; choosing = false; confirmDelete = false; runMsg = '';
	}
	function pickSnap(name) { only('snap', name); }
	function pickRestic(name) { only('restic', name); }
	function pickRepl(name) { only('repl', name); }
	// a row of the list: picking it again goes back to the summary
	async function choose(r) {
		only(r.picked ? '' : r.kind, r.picked ? '' : r.name);
		if (!r.picked && matchMedia('(max-width: 760px)').matches) { await tick(); detailEl?.scrollIntoView({ behavior: 'smooth', block: 'start' }); }
	}
	function newPlan(kind) {
		only('', ''); xProgram = 'restic';
		if (kind === 'pc') { msel = '#'; mstart = pcs.on ? 'add' : 'setup'; pcBusy = true; }
		else if (kind === 'snap') edit(null); else if (kind === 'restic') rEdit = null; else if (kind === 'repo') xEdit = null; else pEdit = null;
	}
	function pstatus(p) {
		if (!p.enabled) return ['Off', 'idle'];
		if (p.target_error) return ['Target?', 'err'];
		if (!p.last) return ['Not run yet', 'idle'];
		if (p.last.state === 'failed') return ['Failed', 'err'];
		return p.last.outcome === 'warn' ? ['Check', 'warn'] : ['OK', 'ok'];
	}
	// copies from a linked system (Phase 20)
	const cstatus = (s) => ({ ok: ['OK', 'ok'], waiting: ['Nothing yet', 'idle'], overdue: ['Overdue', 'warn'], asks: ['Asks for its old copies', 'warn'], unread: ['Can\'t be read', 'err'] })[s.state] ?? ['Stopped', 'idle'];
	const mstatus = (x) => ({ ok: ['OK', 'ok'], waiting: ['No backup yet', 'idle'], overdue: ['Overdue', 'warn'], full: ['Almost full', 'warn'], unread: ['Can\'t be read', 'err'] })[x.state] ?? ['Server off', 'idle'];
	function rstatus(p) {
		if (!p.enabled) return ['Off', 'idle'];
		if (p.repo_error) return ['Repository?', 'err'];
		if (!p.last) return ['Not run yet', 'idle'];
		if (p.last.state === 'failed') return ['Failed', 'err'];
		if (p.last.state === 'canceled' && (p.last.result ?? '').startsWith('Skipped')) return ['Skipped', 'warn'];
		// the backups went through, but can't all be restored (Phase 24)
		if (p.tests?.find((t) => t.state !== 'canceled' && t.state !== 'skipped')?.failed_count) return ['Test restore failed', 'err'];
		return p.last.outcome === 'warn' ? ['Check', 'warn'] : ['OK', 'ok'];
	}
	// the settings backup: the worst of its repositories
	function nstatus(v) {
		if (!v.on) return ['Not backed up', 'idle'];
		const st = [...v.systems, ...v.repos].filter((x) => x.picked).map((x) => rstatus({ enabled: true, repo_error: x.error, last: x.last }));
		return st.find((x) => x[1] === 'err') ?? st.find((x) => x[1] === 'warn') ?? st.find((x) => x[1] === 'idle') ?? ['OK', 'ok'];
	}
	const nasLast = $derived([...(nas?.systems ?? []), ...(nas?.repos ?? [])].filter((x) => x.picked && x.last).map((x) => x.last).sort((a, b) => new Date(b.finished) - new Date(a.finished))[0]);
	const nasPlaces = $derived([...(nas?.repositories ?? []), ...(nas?.systems ?? []).filter((x) => x.picked).map((x) => x.name)]);
	const nasRow = $derived(nas ? { kind: 'nas', name: 'Settings', label: 'Settings', method: !nas.on ? '' : nasPlaces.length === 1 ? 'restic → ' + nasPlaces[0] : `restic → ${nasPlaces.length} places`, st: nstatus(nas),
		p: { ...nas, enabled: nas.on, last: nasLast, repo_error: [...nas.systems, ...nas.repos].find((x) => x.picked && x.error)?.error }, what: 'this NAS settings ' + nasPlaces.join(' '), picked: nsel } : null);
	const syncs = $derived.by(() => [
		...sv.jobs.map((j) => ({ key: 'rsync-' + j.name, name: j.name, href: '/sync?job=' + encodeURIComponent(j.name), method: j.direction === 'push' ? 'rsync push → ' + j.remote.host : 'rsync pull ← ' + j.remote.host,
			what: `${j.from} → ${j.to}`, schedule: j.schedule, enabled: j.enabled, last: j.last, next: j.next })),
		...sv.rclone.map((j) => ({ key: 'rclone-' + j.name, name: j.name, href: '/sync?rclone=' + encodeURIComponent(j.name), method: 'rclone ' + j.mode,
			what: `${j.from} → ${j.to}`, schedule: j.schedule, enabled: j.enabled, last: j.last, next: j.next }))
	]);
	function sstatus(j) {
		if (!j.enabled) return ['Off', 'idle'];
		if (!j.last) return ['Not run yet', 'idle'];
		if (j.last.state === 'failed') return ['Failed', 'err'];
		return j.last.outcome === 'warn' ? ['Check', 'warn'] : ['OK', 'ok'];
	}
	const repoKind = (x) => ({ local: 'Folder', s3: 'S3', b2: 'B2', rclone: 'rclone', rest: 'REST server', ssh: 'SSH' })[x.repo.kind];
	const copyInto = (name) => (rov.copies ?? []).find((c) => c.to === name);
	function xstatus(x) {
		const c = copyInto(x.name);
		if (c?.enabled && c.last?.state === 'failed') return ['Copy failed', 'err'];
		if (x.last_check?.state === 'failed') return ['Check failed', 'err'];
		return x.plans.length || x.settings || copyInto(x.name) ? ['In use', 'ok'] : ['Not used', 'idle'];
	}
	// the note about plans moved to repositories, until dismissed
	async function dismissNote() {
		noteBusy = true;
		try { const pl = await api.planResticRepo({ action: 'dismiss' }); await api.applyResticRepo({ action: 'dismiss', revision: pl.revision }); await load(); }
		catch (e) { error = e.message; }
		noteBusy = false;
	}
	const method = (p) => (p.repo.program === 'borg' ? 'Borg' : 'restic') + ' → ' + { local: 'folder', s3: 'S3', b2: 'B2', rclone: 'rclone', rest: 'REST server', ssh: 'SSH' }[p.repo.kind];
	const KEEPS = [['frequent', 'Most recent'], ['hourly', 'Hourly'], ['daily', 'Daily'], ['weekly', 'Weekly'], ['monthly', 'Monthly'], ['yearly', 'Yearly']];
	const EVERY = [['15min', 'Every 15 min'], ['hourly', 'Every hour'], ['daily', 'Daily']];

	function status(p) {
		if (!p.enabled) return ['Off', 'idle'];
		if (p.waiting.length) return ['Waiting', 'warn'];
		if (!p.last) return ['Not run yet', 'idle'];
		if (p.last.state === 'failed') return ['Failed', 'err'];
		if (p.last.outcome === 'warn') return ['Check', 'warn'];
		return ['OK', 'ok'];
	}
	// times in the NAS's zone (owner 2026-12-09), as on Jobs and Sync jobs
	const tz = $derived(ov?.time_zone || 'UTC');
	const when = $derived(whenIn(tz));

	// every plan and sync job as one list: plans first, problems first, then by name
	const attention = (r) => r.st[1] === 'err' || r.st[1] === 'warn';
	const order = (a, b) => (attention(b) - attention(a)) || ((a.st[1] === 'err' ? 0 : 1) - (b.st[1] === 'err' ? 0 : 1)) || a.name.localeCompare(b.name);
	const rows = $derived(ov ? (nasRow ? [nasRow] : []).concat([
		...ov.plans.map((p) => ({ kind: 'snap', name: p.name, method: 'ZFS snapshots', st: status(p), p, what: [...p.datasets, ...(p.subvolumes ?? [])].join(', ') })),
		...rov.plans.map((p) => ({ kind: 'restic', name: p.name, method: method(p), st: rstatus(p), p, what: sources(p) })),
		...pov.plans.map((p) => ({ kind: 'repl', name: p.name, method: p.target.kind === 'linked' ? 'ZFS → ' + p.target.system : (p.subvolumes?.length ? 'Btrfs' : 'ZFS') + ' send / receive', st: pstatus(p), p, what: [...p.datasets, ...(p.subvolumes ?? [])].join(', ') }))
	].sort(order).concat((rov.repos ?? []).map((x) => ({ kind: 'repo', name: x.name, method: (x.repo.program === 'borg' ? 'Borg · ' : '') + repoKind(x), st: xstatus(x), p: { ...x, last: x.last_check, schedule: x.plans.length ? x.plans.length + (x.plans.length === 1 ? ' plan' : ' plans') : x.settings ? "this NAS's settings" : copyInto(x.name) ? 'copy of ' + copyInto(x.name).from : 'no plan' }, what: x.where + ' ' + x.plans.join(' ') })).sort((a, b) => a.name.localeCompare(b.name))).concat(syncs.map((j) => ({ kind: 'sync', name: j.key, label: j.name, method: j.method, st: sstatus(j), p: j, what: j.what })).sort(order)).concat(cps.senders.map((s) => ({ kind: 'copies', name: s.name, method: s.used_bytes ? bytes(s.used_bytes) : 'ZFS copies', st: cstatus(s),
		p: { ...s, enabled: s.state !== 'off', last: s.newest ? { finished: s.newest, result: s.plans.find((x) => x.overdue)?.detail || (s.settings?.overdue && s.settings.detail) || s.why } : null, schedule: (s.settings?.copies ? 'settings and ' : '') + s.datasets.length + (s.datasets.length === 1 ? ' dataset' : ' datasets') }, what: s.dataset })).sort(order)).concat(lost.map((s) => { const ds = s.datasets.filter((d) => !d.plan); return { kind: 'held', name: s.system, method: 'No plan here', st: s.waits ? ['Waits for its admin', 'warn'] : ['Kept there', 'ok'], p: { last: s.waits ? null : { finished: ds.map((d) => d.copies[0].created).sort().pop() }, waits: s.waits, schedule: ds.length + (ds.length === 1 ? ' dataset' : ' datasets') }, what: ds.map((d) => d.name).join(' ') }; }))
		.concat(pcs.computers.map((x) => ({ kind: 'pc', name: x.name, method: 'restic', st: mstatus(x), p: { ...x, enabled: true, waits: !x.newest, last: x.newest ? { finished: x.newest, result: x.detail } : null, schedule: `${bytes(x.used_bytes)} of ${bytes(x.limit_bytes)}` }, what: 'other computer ' + x.dataset })).sort(order),
			pcs.problem || (pcs.on && !pcs.computers.length) ? [{ kind: 'pc', name: '#', label: 'restic server', method: 'restic', st: pcs.problem ? ['Not running', 'err'] : ['No computers yet', 'idle'], p: { enabled: true, waits: true, last: null, schedule: '' }, what: 'other computers ' + pcs.dataset }] : [])
		.map((r) => ({ ...r, label: r.label ?? r.name, picked: r.kind === 'nas' ? nsel : r.kind === 'snap' ? sel === r.name : r.kind === 'restic' ? rsel === r.name : r.kind === 'repl' ? psel === r.name : r.kind === 'repo' ? xsel === r.name : r.kind === 'copies' ? csel === r.name : r.kind === 'held' ? hsel === r.name : r.kind === 'pc' ? msel === r.name : ssel === r.name }))) : []);
	const FILTERS = [['all', 'All', () => true], ['snap', 'Snapshots', (r) => r.kind === 'snap'], ['repl', 'Replication', (r) => ['repl', 'copies', 'held'].includes(r.kind)], ['restic', 'Backups', (r) => ['restic', 'nas', 'pc'].includes(r.kind)], ['repo', 'Repositories', (r) => r.kind === 'repo'], ['sync', 'Sync jobs', (r) => r.kind === 'sync'], ['attention', 'Needs attention', attention]];
	const shownRows = $derived.by(() => {
		const f = FILTERS.find((x) => x[0] === filter)[2], t = q.trim().toLowerCase();
		return rows.filter((r) => f(r) && (!t || [r.label, r.what, r.method].some((x) => (x ?? '').toLowerCase().includes(t))));
	});
	const upcoming = $derived(rows.filter((r) => r.p.enabled && r.p.next && new Date(r.p.next) - Date.now() < 864e5).sort((a, b) => new Date(a.p.next) - new Date(b.p.next)));
	const editing = $derived(!!form || rEdit !== undefined || pEdit !== undefined || xEdit !== undefined || copyEdit !== undefined || choosing);

	function edit(p) {
		result = null; plan = null; planErr = ''; confirmDelete = false;
		form = p
			? { action: 'set', name: p.name, datasets: [...p.datasets], subvolumes: [...(p.subvolumes ?? [])], recursive: p.recursive, every: p.every, time: p.time || '02:00', enabled: p.enabled, keep: { ...p.keep }, disable_old: false }
			: { action: 'create', name: '', datasets: [], subvolumes: [], recursive: false, every: 'hourly', time: '02:00', enabled: true, keep: { ...DEFAULTS.hourly }, disable_old: false };
	}
	// A new plan's retention follows how often it runs (hourly snapshots
	// can't be kept from a daily plan); a plan being edited keeps its own.
	const DEFAULTS = { '15min': { frequent: 4, hourly: 24, daily: 14, weekly: 8, monthly: 12, yearly: 0 }, hourly: { frequent: 0, hourly: 24, daily: 14, weekly: 8, monthly: 12, yearly: 0 },
		daily: { frequent: 0, hourly: 0, daily: 14, weekly: 8, monthly: 12, yearly: 0 } };
	function every(k) {
		if (form.action === 'create' && JSON.stringify(form.keep) === JSON.stringify(DEFAULTS[form.every])) form.keep = { ...DEFAULTS[k] };
		form.every = k;
	}
	function toggleDs(d) { form.datasets = form.datasets.includes(d) ? form.datasets.filter((x) => x !== d) : [...form.datasets, d]; }
	function toggleSv(d) { form.subvolumes = form.subvolumes.includes(d) ? form.subvolumes.filter((x) => x !== d) : [...form.subvolumes, d]; }
	function request() {
		if (confirmDelete && cur) return { action: 'delete', name: cur.name };
		if (!form || !form.name || !(form.datasets.length + form.subvolumes.length)) return null;
		const k = Object.fromEntries(Object.entries(form.keep).map(([a, b]) => [a, Math.max(0, parseInt(b) || 0)]));
		return { action: form.action, name: form.name.trim(), datasets: form.datasets, subvolumes: form.subvolumes, recursive: form.recursive, every: form.every,
			time: form.every === 'daily' ? form.time : '', enabled: form.enabled, keep: k, disable_old: form.disable_old };
	}
	let timer, seq = 0;
	$effect(() => {
		const q = request();
		clearTimeout(timer);
		if (!q) { seq++; plan = null; planned = null; planErr = ''; planning = false; return; }
		const n = ++seq;
		planning = true;
		timer = setTimeout(async () => {
			try { const p = await api.planSnapshot(q); if (n === seq) { plan = p; planned = q; planErr = ''; } }
			catch (e) { if (n === seq) { plan = null; planned = null; planErr = e.message; } }
			if (n === seq) planning = false;
		}, 300);
		return () => clearTimeout(timer);
	});
	async function apply() {
		busy = true; result = null;
		try {
			const r = await api.applySnapshot({ ...planned, revision: plan.revision });
			result = r;
			if (r.ok) {
				if (planned.action !== 'delete') sel = planned.name;
				form = null; plan = null; confirmDelete = false;
				await load();
			}
		} catch (e) { result = { ok: false, log: [], error: e.message }; }
		busy = false;
	}
	async function runNow() {
		runMsg = '';
		try { const j = await api.runJob({ task: 'snapshot', pool: cur.name, revision: cur.revision }); runMsg = `Started job ${j.id}.`; setTimeout(load, 4000); }
		catch (e) { runMsg = e.message; load(); }
	}
	// the same rule as the server: a tool's own dataset list (sanoid.conf), else its pool
	const covers = (s, d) => s.covers
		? s.covers.some((c) => c.dataset === d || (c.recursive && d.startsWith(c.dataset + '/')) || (form.recursive && c.dataset.startsWith(d + '/')))
		: !s.pool || d.split('/')[0] === s.pool;
	const blockers = $derived(ov && form ? ov.schedules.filter((s) => s.active && form.datasets.some((d) => covers(s, d))) : []);
</script>

<div class="page">
	<header class="row" style="align-items: flex-end">
		<div style="flex: 1 1 280px; min-width: 0">
			<h1>Backups</h1>
			<p class="small muted" style="margin: 6px 0 0">Snapshots, replication and offsite copies. Copies made by a pool's own parity live under Storage.</p>
		</div>
		<button class="primary" aria-expanded={choosing} onclick={() => { const was = choosing; only('', ''); choosing = !was; }}>New plan</button>
	</header>

	{#if error}<div class="banner err" role="alert">{error}</div>{/if}

	{#if ov}
		{#each ov.schedules.filter((s) => s.active) as s, i (i)}
			<div class="note warn" role="status">Another tool takes snapshots: <strong>{s.what}</strong> <span class="mono small">({s.source})</span>. Packrat's plans on {s.covers ? 'those datasets' : s.pool || 'any ZFS pool'} wait until it's turned off: edit a plan and tick “Turn it off”, or remove it yourself.</div>
		{/each}

		{#if newPassword}
			<div class="note warn" role="status">
				<strong>The repository password Packrat made, shown only now.</strong> Without it the backups can't be restored: keep it somewhere safe, away from this NAS.
				<div class="row" style="margin-top: 8px"><span class="mono">{newPassword}</span><button class="btn spacer" onclick={async () => { try { await navigator.clipboard.writeText(newPassword); pwCopied = true; } catch {} }}>{pwCopied ? 'Copied' : 'Copy'}</button><button class="btn" onclick={() => (newPassword = '')}>I saved it</button></div>
			</div>
		{/if}
		{#if rov.note}
			<div class="note info row" role="status" style="flex-wrap: wrap; gap: 12px">
				<span style="flex: 1 1 420px">{rov.note}</span>
				<button class="btn" disabled={readOnly || noteBusy} onclick={dismissNote}>Got it</button>
			</div>
		{/if}
		{#if cov && !editing}
			<section class="card cov" aria-label="What is covered">
				<div style="flex: 1 1 260px; min-width: 0; display: flex; flex-direction: column; gap: 2px"><strong>{cov.title}</strong><span class="small muted" style="overflow-wrap: anywhere">{cov.detail}</span></div>
				<button class="btn" style="min-height: 44px" onclick={() => { const was = covering; only('', ''); covering = !was; if (was) loadCov(); }}>{covering ? 'Back to the plans' : 'See what’s covered'}</button>
			</section>
		{/if}
		{#if covering && cov}
			<Coverage bind:view={cov} {readOnly} {when} onbackup={backUp} />
		{:else}
		<div class="row toolbar">
			<div class="chips" role="group" aria-label="Show">
				{#each FILTERS as [k, l, f] (k)}
					<button aria-pressed={filter === k} onclick={() => (filter = k)}>{l} <span class="cnt">{rows.filter(f).length}</span></button>
				{/each}
			</div>
			<input class="find spacer" type="search" bind:value={q} placeholder="Find a plan, dataset or folder" aria-label="Find a plan" />
		</div>

		<div class="split">
			{#if rows.length}
				<section class="card list" aria-label="Plans">
					{#each [['This NAS', shownRows.filter((r) => r.kind === 'nas')], ['Copies from other systems', shownRows.filter((r) => r.kind === 'copies')], ['Backup plans', shownRows.filter((r) => r.kind !== 'nas' && !['sync', 'repo', 'copies', 'held', 'pc'].includes(r.kind))], ['Your copies on linked systems', shownRows.filter((r) => r.kind === 'held')], ['Repositories', shownRows.filter((r) => r.kind === 'repo')], ['Other computers', shownRows.filter((r) => r.kind === 'pc')], ['Sync jobs', shownRows.filter((r) => r.kind === 'sync')]] as [g, rs] (g)}
						{#if rs.length}
							<h2 class="grp">{g}</h2>
							{#each rs as r (r.kind + r.name)}
								<button class="item" aria-pressed={r.picked} onclick={() => choose(r)}>
									<span class="dot {r.st[1]}" aria-hidden="true"></span>
									<span class="it">
										<span class="il"><span class="mono name">{r.label}</span><span class="small muted kind">{r.method}</span></span>
										<span class="small muted name">{r.kind === 'nas' && !r.p.on ? r.st[0] : `${r.st[0]}${r.p.waits ? '' : ` · ${r.p.last ? when(r.p.last.finished) : 'never'} · ${r.p.schedule}`}`}</span>
									</span>
								</button>
							{/each}
						{/if}
					{:else}
						<p class="small muted" style="margin: 10px">No plan matches.</p>
					{/each}
					{#if syncs.length}<p class="small muted" style="margin: 4px 12px 10px">Sync jobs are copies of your data too; they open on <a href="/sync">Sync jobs</a>.</p>{/if}
				</section>
			{/if}
			<div class="side" bind:this={detailEl}>
				{#if choosing}
					<section class="card stack" aria-labelledby="n-h">
						<h2 id="n-h">New plan</h2>
						<div class="kinds">
							<button onclick={() => newPlan('snap')}><strong>Snapshot plan</strong><span class="small">ZFS snapshots (and Btrfs subvolume snapshots) on a schedule, kept by hour, day, week and month. Instant, on the same pool.</span></button>
							<button onclick={() => newPlan('repl')}><strong>Replication plan</strong><span class="small">Copies ZFS datasets or Btrfs subvolumes to another pool here or another host, or ZFS datasets to a linked system, keeping restore points there.</span></button>
							<button onclick={() => newPlan('restic')}><strong>Backup plan</strong><span class="small">Backs folders up, encrypted, with restic or Borg: to a folder, S3, B2, an rclone remote, a REST server or another machine over SSH.</span></button>
							<button onclick={() => newPlan('repo')}><strong>restic repository</strong><span class="small">Set up where restic plans back up to, once: plans pick it and can share it.</span></button>
							<button onclick={() => { newPlan('repo'); xProgram = 'borg'; }}><strong>Borg repository</strong><span class="small">The same for Borg’s plans: a folder, or another machine with Borg over SSH. One that’s there already can be opened.</span></button>
							<button onclick={() => newPlan('pc')}><strong>{pcs.on ? 'Another computer' : 'Other computers'}</strong><span class="small">Laptops and servers back up to this NAS with restic, each with its own login and space. They can’t delete old backups.</span></button>
						</div>
						<p class="small muted" style="margin: 0">Copies to and from other machines with rsync or rclone are <a href="/sync">sync jobs</a>.</p>
						<div class="row"><button class="btn" onclick={() => (choosing = false)}>Cancel</button></div>
					</section>
				{:else if form}
					<section class="card stack" aria-labelledby="f-h">
						<h2 id="f-h">{form.action === 'create' ? 'New snapshot plan' : `Edit ${form.name}`}</h2>
						<div class="fields">
							{#if form.action === 'create'}
								<label class="fld">Name<input class="mono" bind:value={form.name} placeholder="e.g. hourly" spellcheck="false" autocomplete="off" /><span class="hint">Snapshots are named @packrat-{form.name || 'name'}-&lt;date&gt;-&lt;time&gt;</span></label>
							{/if}
							<div class="fld">How often
								<div class="seg" role="group" aria-label="How often">
									{#each EVERY as [k, l] (k)}<button aria-pressed={form.every === k} onclick={() => every(k)}>{l}</button>{/each}
								</div>
							</div>
							{#if form.every === 'daily'}<label class="fld">At<input class="mono" type="time" bind:value={form.time} /></label>{/if}
						</div>
						{#if ov.datasets.length || !ov.subvolumes?.length}
							<div class="fld">Datasets
								<div class="dslist">
									{#each ov.datasets as d (d)}
										<label class="check"><input type="checkbox" checked={form.datasets.includes(d)} onchange={() => toggleDs(d)} /><span class="mono small">{d}</span></label>
									{/each}
								</div>
								<label class="check"><input type="checkbox" bind:checked={form.recursive} /> Also every dataset inside them (one snapshot of all at the same moment)</label>
							</div>
						{/if}
						{#if ov.subvolumes?.length}
							<div class="fld">Btrfs subvolumes
								<div class="dslist">
									{#each ov.subvolumes as d (d)}
										<label class="check"><input type="checkbox" checked={form.subvolumes.includes(d)} onchange={() => toggleSv(d)} /><span class="mono small">{d}</span></label>
									{/each}
								</div>
								<span class="small muted" style="font-weight: 400">Read-only snapshots into the pool's .snapshots folder. Subvolumes inside one aren't part of its snapshot: tick them too.</span>
							</div>
						{/if}
						<div class="fld">Keep
							<div class="keeps">
								{#each KEEPS as [k, l] (k)}<label class="fld small">{l}<input inputmode="numeric" bind:value={form.keep[k]} /></label>{/each}
							</div>
							<span class="hint">The newest snapshot of each of the last N hours, days, weeks, months and years; “Most recent” keeps the newest N of any age.</span>
						</div>
						<label class="check"><input type="checkbox" bind:checked={form.enabled} /> Plan on</label>
						{#if blockers.length}
							<label class="check warnbox"><input type="checkbox" bind:checked={form.disable_old} /> Turn off {blockers.map((b) => b.what).join(', ')}: Packrat comments out its cron line (with a backup) or disables its timer, and turns it back on if you delete this plan.</label>
						{/if}
						{#if planErr}<p class="note err">{planErr}</p>{/if}
						{#if plan}
							{#each plan.warnings ?? [] as w, i (i)}<p class="note warn">{w}</p>{/each}
							{#each plan.notes ?? [] as w, i (i)}<p class="note info">{w}</p>{/each}
							{#if plan.commands.length || plan.files.length}
								<pre class="mono code" class:stale={planning}>{[...plan.commands, ...plan.files.flatMap((f) => [`~ ${f.path}${f.backup ? `   (backup: ${f.backup})` : ''}`, ...f.diff.map((l) => '  ' + l)])].join('\n')}</pre>
							{/if}
							<div class="mono small muted">Same thing from a terminal: <span style="color: var(--tx)">{plan.pkr}</span></div>
						{/if}
						{#if result && !result.ok}<div class="note err" role="status"><strong>Failed: {result.error}</strong></div>{/if}
						<div class="row" style="gap: 8px">
							<button class="btn big" onclick={() => (form = null)}>Cancel</button>
							<button class="primary big2" disabled={readOnly || !plan || planning || busy} onclick={apply}>{busy ? 'Working…' : form.action === 'create' ? 'Create plan' : 'Save changes'}</button>
						</div>
						{#if readOnly}<p class="small muted" style="margin: 0">Read-only mode: you can see the plan; saving needs managing mode.</p>{/if}
					</section>
				{:else if pEdit !== undefined}
					<Replication editing={pEdit} {readOnly} {when} datasets={pov.datasets} subvolumes={pov.subvolumes} key={pov.key} onclose={() => (pEdit = undefined)} onsaved={(name) => { pEdit = undefined; if (name) pickRepl(name); load(true); }} />
				{:else if xEdit !== undefined}
					<ResticRepo editing={xEdit} program={xProgram} {readOnly} {when} onclose={() => (xEdit = undefined)} onsaved={(name, r) => { xEdit = undefined; only(name ? 'repo' : '', name); if (r.password) { newPassword = r.password; pwCopied = false; } load(true); }} />
				{:else if copyEdit !== undefined}
					<ResticCopy copy={copyEdit.copy ?? null} from={copyEdit.from} {readOnly} repos={rov.repos ?? []} copies={rov.copies ?? []} onrepo={() => load(true)} onpassword={(pw) => { newPassword = pw; pwCopied = false; }} onclose={() => (copyEdit = undefined)} onsaved={(to) => { only('repo', to); load(true); loadCov(); }} />
				{:else if rEdit !== undefined}
					<Restic editing={rEdit} programs={rov.programs ?? []} preset={fill} {readOnly} {when} rclone={sv.rclone} repos={rov.repos ?? []} onrepo={() => load(true)} onpassword={(pw) => { newPassword = pw; pwCopied = false; }} onclose={() => (rEdit = undefined)} onsaved={(name, r) => { rEdit = undefined; if (name) pickRestic(name); load(true); loadCov(); }} />
				{:else if pcur}
					{#key pcur.name}<Replication plan={pcur} onstale={() => load()} {readOnly} key={pov.key} held={held.systems.find((x) => x.system === pcur.target.system)} pools={held.pools} {when} status={pstatus} onclose={() => (pEdit = pcur)} onsaved={(name) => { psel = name; load(true); loadHeld(); }} />{/key}
				{:else if rcur}
					{#key rcur.name}<Restic plan={rcur} copies={rov.copies ?? []} onstale={() => load()} {readOnly} {when} rclone={sv.rclone} repos={rov.repos ?? []} status={rstatus} onclose={() => (rEdit = rcur)} onsaved={(name) => { rsel = name; load(true); }} />{/key}
				{:else if xcur}
					{#key xcur.name}<ResticRepo repo={xcur} copies={rov.copies ?? []} oncopy={() => (copyEdit = { from: xcur.name })} oneditcopy={(copy) => (copyEdit = { copy })} onstopped={() => { load(true); loadCov(); }} onstale={() => load()} {readOnly} {when} onedit={() => (xEdit = xcur)} onsaved={() => { xsel = ''; load(true); }} />{/key}
				{:else if hcur && hback}
					<BringBack system={hcur.system} datasets={hcur.datasets.filter((d) => !d.plan)} start={hback} pools={held.pools} {readOnly} {when} onclose={() => (hback = null)} onstarted={(j) => { hback = null; hjob = j; }} />
				{:else if hcur}
					{#if hjob}<p class="note info" role="status">Started job {hjob.id}: {hjob.title}. Follow it on the <a href="/jobs">Jobs page</a>.</p>{/if}
					<Held held={hcur} {when} onback={(x) => { hjob = null; hback = x; }} />
				{:else if ccur}
					{#key csel}<Copies sender={ccur} {readOnly} {when} status={cstatus} onsaved={(name = '') => { csel = name; load(true); }} />{/key}
				{:else if msel}
					{#key msel + mstart}<Computers view={pcs} name={msel === '#' ? '' : msel} start={mstart} {readOnly} {when} status={mstatus} onediting={(on) => (pcBusy = on)} onpick={(n) => only('pc', n)} onchanged={() => load(true)} />{/key}
				{:else if nsel && nas}
					<Settings view={nas} {readOnly} {when} start={nstart} status={nstatus} onchanged={(fresh) => load(!!fresh)} onediting={(on) => (settingsBusy = on)} onpassword={(pw) => { newPassword = pw; pwCopied = false; }} />
				{:else if scur}
					<section class="card detail" aria-labelledby="sy-h">
						<div class="row" style="align-items: flex-start">
							<div style="min-width: 0"><div class="small muted">Sync job · {scur.method}</div><h2 id="sy-h" class="mono big-name">{scur.name}</h2></div>
							<span class="pill {sstatus(scur)[1]} spacer">{sstatus(scur)[0]}</span>
						</div>
						<dl class="facts big">
							<dt>Copies</dt><dd class="mono">{scur.what}</dd>
							<dt>Schedule</dt><dd>{scur.schedule}{scur.enabled ? '' : ' · off'}{scur.next ? ` · next ${when(scur.next)}` : ''}</dd>
							<dt>Last run</dt><dd>{scur.last ? `${when(scur.last.finished)} · ${scur.last.result || scur.last.state}` : 'Not run yet'}</dd>
						</dl>
						<p class="small muted" style="margin: 0">A sync job: see it, change it or run it on Sync jobs.</p>
						<div class="row"><a class="primary spacer" href={scur.href}>Open on Sync jobs</a></div>
					</section>
				{:else if cur}
					<section class="card detail" aria-labelledby="d-h">
						<div class="row" style="align-items: flex-start">
							<div style="min-width: 0"><div class="small muted">ZFS snapshots</div><h2 id="d-h" class="mono big-name">{cur.name}</h2></div>
							<span class="pill {status(cur)[1]} spacer">{status(cur)[0]}</span>
						</div>
						<dl class="facts big">
							<dt>Source</dt><dd class="mono">{[...cur.datasets, ...(cur.subvolumes ?? [])].join(', ')}{cur.recursive ? ' (and everything inside)' : ''}</dd>
							<dt>Destination</dt><dd>The same pool (snapshots)</dd>
							<dt>Schedule</dt><dd>{cur.schedule}{cur.enabled ? '' : ' · off'}{cur.next ? ` · next ${when(cur.next)}` : ''}</dd>
							<dt>Keep</dt><dd>{cur.keep_text}</dd>
							<dt>Encryption</dt><dd>Inherits the dataset's</dd>
							<dt>Last run</dt><dd>{cur.last ? `${when(cur.last.finished)} · ${cur.last.result || cur.last.state}` : 'Not run yet'}</dd>
						</dl>
						{#each cur.waiting as w, i (i)}<p class="note warn">Waiting: <strong>{w.what}</strong> ({w.source}) still takes snapshots of this pool. Edit the plan to turn it off.</p>{/each}
						<div>
							<h3>Restore points <span class="small muted">· {cur.snapshots_text}</span></h3>
							{#each cur.recent as r (r.name)}
								<div class="point"><span>{when(r.created)}</span><span class="mono small muted">{r.name.split('@')[1]}</span><span class="small muted spacer">{bytes(r.used_bytes)}</span></div>
							{:else}
								<p class="small muted">No snapshots yet.</p>
							{/each}
							<p class="small muted" style="margin: 8px 0 0">Browsing and restoring files from a snapshot comes later. Each dataset's <span class="mono">.zfs/snapshot</span> folder already holds them, read-only.</p>
						</div>
						{#if runMsg}<p class="note info" role="status">{runMsg}</p>{/if}
						{#if result?.ok}<p class="note info" role="status">Done.</p>{/if}
						{#if confirmDelete}
							<p class="note warn">Delete the plan <strong>{cur.name}</strong>? It takes no more snapshots. Its {cur.snapshots_text} stay.</p>
							{#each plan?.notes ?? [] as n, i (i)}<p class="note info">{n}</p>{/each}
							{#if planErr}<p class="note err">{planErr}</p>{/if}
							<div class="row" style="gap: 8px">
								<button class="btn big" onclick={() => (confirmDelete = false)}>Keep the plan</button>
								<button class="primary big2 danger-btn" disabled={readOnly || !plan || busy} onclick={apply}>{busy ? 'Working…' : `Delete ${cur.name}`}</button>
							</div>
						{:else}
							<div class="row" style="gap: 8px">
								<button class="btn danger" disabled={readOnly} onclick={() => { confirmDelete = true; result = null; }}>Delete plan…</button>
								<span class="spacer"></span>
								<button class="btn" onclick={() => edit(cur)}>Edit plan</button>
								<button class="primary" disabled={readOnly || !cur.enabled} onclick={runNow}>Run now</button>
							</div>
						{/if}
					</section>
				{:else}
					<section class="card stack" aria-labelledby="s-h">
						{#if !rows.some((r) => r.kind !== 'nas')}
							<h2 id="s-h">No backup plans yet</h2>
							<p class="muted" style="margin: 0">A snapshot plan takes ZFS snapshots on a schedule and keeps a sensible number of them, such as 24 hourly, 14 daily, 8 weekly and 12 monthly. Snapshots are instant and take no space until files change.</p>
							<p class="muted" style="margin: 0">A replication plan copies ZFS datasets or Btrfs subvolumes to another pool or another host, and a backup plan backs folders up with restic or Borg to a folder, S3, B2, an rclone remote, a REST server or another machine, encrypted. <strong>New plan</strong> starts one.</p>
						{:else}
							<h2 id="s-h">All backups</h2>
							<div class="tiles">
								<div><strong>{rows.filter((r) => r.kind !== 'nas' || r.p.on).length}</strong><span class="small muted">Plans and sync jobs</span></div>
								<div><strong>{rows.filter((r) => r.st[1] === 'ok').length}</strong><span class="small muted">OK</span></div>
								<div><strong>{rows.filter(attention).length}</strong><span class="small muted">Need attention</span></div>
								<div><strong>{rows.filter((r) => r.st[1] === 'idle' && (r.kind !== 'nas' || r.p.on)).length}</strong><span class="small muted">Off or not run yet</span></div>
							</div>
							{#if rows.some(attention)}
								<div>
									<h3>Needs attention</h3>
									{#each rows.filter(attention) as r (r.kind + r.name)}
										<div class="line"><span class="pill {r.st[1]}">{r.st[0]}</span><button class="linkish mono" onclick={() => choose(r)}>{r.label}</button><span class="small" style="color: var(--t2)">{r.p.last?.result || r.p.repo_error || r.p.target_error || (r.p.waiting?.length ? `Waiting for ${r.p.waiting[0].what}` : '')}</span></div>
									{/each}
								</div>
							{/if}
							<div>
								<h3>Next 24 hours <span class="small muted" style="font-weight: 400">· times in {tz}</span></h3>
								{#each upcoming as r (r.kind + r.name)}
									<div class="line"><span class="mono small when">{when(r.p.next)}</span><button class="linkish mono" onclick={() => choose(r)}>{r.label}</button><span class="small muted spacer">{r.method}</span></div>
								{:else}
									<p class="small muted" style="margin: 0">Nothing scheduled in the next 24 hours.</p>
								{/each}
							</div>
						{/if}

						{#if ov.schedules.length || ov.others.length}
							<div>
						<h3 id="o-h">Other snapshots on this system</h3>
						{#each ov.schedules as s, i (i)}
						<div class="point"><span>{s.what}</span><span class="mono small muted">{s.source}</span><span class="small spacer {s.active ? 'warn-t' : 'muted'}">{s.active ? 'active' : s.by ? `turned off by ${s.by}` : 'off'}</span></div>
						{/each}
						{#each ov.others as g (g.prefix)}
						<div class="point"><span class="mono">{g.prefix}…</span><span class="small muted">{g.count} {g.count === 1 ? 'snapshot' : 'snapshots'} of {g.datasets} {g.datasets === 1 ? 'dataset' : 'datasets'}</span><span class="small muted spacer">newest {when(g.newest)}</span><button class="linkish danger small" onclick={() => (removing = { group: g.prefix })}>Remove…</button></div>
						{/each}
						{#if removing}<div style="margin-top: 12px"><SnapshotRemove request={removing} {readOnly} onclose={() => (removing = null)} ondone={() => api.snapshotPlans().then((o) => (ov = o)).catch(() => {})} /></div>{/if}
						<p class="small muted" style="margin: 8px 0 0">A plan's run never removes these: <strong>Remove…</strong> deletes a whole group, after a review. A tool running in a container doesn't show as a schedule, but its snapshots appear here by name.</p>
							</div>
						{/if}
						{#if rows.length}<p class="small muted" style="margin: 0">Pick a plan on the left to see it and its restore points.</p>{/if}
					</section>
				{/if}
			</div>
		</div>
		{/if}
	{/if}
</div>

<style>
	h1 { margin: 0; font-size: 28px; font-weight: 700; letter-spacing: -0.02em; }
	h2 { margin: 0 0 8px; font-size: 16px; font-weight: 600; }
	h3 { margin: 0 0 6px; font-size: 14px; font-weight: 600; }
	.stack { display: flex; flex-direction: column; gap: 14px; }
	.fields { display: flex; flex-wrap: wrap; gap: 16px; align-items: flex-end; }
	.fld { display: flex; flex-direction: column; gap: 6px; font-size: 13px; font-weight: 500; }
	.fld input { min-height: 40px; box-sizing: border-box; padding: 0 10px; border-radius: 8px; border: 1px solid var(--bd); background: var(--sf); color: var(--tx); font: inherit; font-size: 14px; }
	.fld.small input { width: 84px; }
	.hint { font-size: 12px; font-weight: 400; color: var(--mu); }
	.dslist { display: grid; gap: 4px 16px; grid-template-columns: repeat(auto-fill, minmax(220px, 1fr)); max-height: 220px; overflow-y: auto; padding: 8px 10px; border: 1px solid var(--bd); border-radius: 8px; }
	.check { display: flex; align-items: center; gap: 8px; font-size: 13px; font-weight: 400; min-height: 32px; }
	.warnbox { padding: 10px 12px; border-radius: 8px; background: var(--ws); color: var(--wn); align-items: flex-start; }
	.keeps { display: flex; flex-wrap: wrap; gap: 12px; }
	.detail { display: flex; flex-direction: column; gap: 14px; }
	.toolbar { gap: 8px; }
	.find { min-height: 36px; width: 260px; max-width: 100%; box-sizing: border-box; padding: 0 10px; border-radius: 8px; border: 1px solid var(--bd); background: var(--sf); color: var(--tx); font: inherit; font-size: 13px; }
	.cnt { opacity: 0.75; }
	.cov { display: flex; flex-wrap: wrap; align-items: center; gap: 8px 16px; padding: 12px 16px; }
	.split { display: flex; flex-wrap: wrap; gap: 16px; align-items: flex-start; }
	.list { flex: 1 1 320px; max-width: 400px; min-width: 0; padding: 6px; display: flex; flex-direction: column; }
	.side { flex: 2 1 420px; min-width: 0; display: flex; flex-direction: column; gap: 16px; }
	.grp { margin: 0; padding: 12px 12px 6px; font-size: 12px; font-weight: 600; color: var(--mu); text-transform: uppercase; letter-spacing: 0.04em; }
	.item { display: flex; align-items: center; gap: 12px; width: 100%; min-height: 56px; padding: 10px 12px; border: 0; border-radius: 8px; background: transparent; color: var(--tx); font: inherit; text-align: left; cursor: pointer; }
	.item:hover { background: var(--sb); }
	.item[aria-pressed='true'] { background: var(--as); box-shadow: inset 0 0 0 1px var(--ac); }
	.dot { flex: none; width: 10px; height: 10px; border-radius: 50%; background: var(--pa); }
	.dot.ok { background: var(--ok); }
	.dot.warn { background: var(--wn); }
	.dot.err { background: var(--er); }
	.it { flex: 1; min-width: 0; display: flex; flex-direction: column; gap: 3px; }
	.il { display: flex; align-items: center; gap: 8px; min-width: 0; }
	.name { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; min-width: 0; }
	.il .name { font-weight: 500; }
	.kind { margin-left: auto; white-space: nowrap; }
	.tiles { display: grid; grid-template-columns: repeat(auto-fit, minmax(120px, 1fr)); gap: 12px; }
	.tiles div { display: flex; flex-direction: column; gap: 2px; padding: 12px 14px; border-radius: 10px; background: var(--bg); border: 1px solid var(--bd); }
	.tiles strong { font-size: 24px; font-weight: 700; }
	.line { display: flex; flex-wrap: wrap; gap: 6px 12px; align-items: baseline; padding: 8px 0; border-top: 1px solid var(--bd); font-size: 13px; }
	.line .when { min-width: 120px; color: var(--t2); }
	.linkish { padding: 0; border: 0; background: none; color: var(--ac); font: inherit; font-size: 13px; cursor: pointer; text-align: left; }
	.linkish:hover { text-decoration: underline; }
	.kinds { display: grid; grid-template-columns: repeat(auto-fit, minmax(200px, 1fr)); gap: 10px; }
	.kinds button { display: flex; flex-direction: column; gap: 6px; min-height: 44px; padding: 14px; border-radius: 10px; border: 1px solid var(--bd); background: var(--sf); color: var(--tx); font: inherit; text-align: left; cursor: pointer; }
	.kinds button:hover { border-color: var(--ac); background: var(--as); }
	.kinds .small { color: var(--t2); line-height: 1.45; }
	a.primary { text-decoration: none; }
	.big-name { margin: 0; font-size: 22px; font-weight: 500; }
	dl.facts.big { font-size: 13px; gap: 8px 16px; }
	.point { display: flex; flex-wrap: wrap; gap: 6px 12px; align-items: baseline; padding: 8px 0; border-top: 1px solid var(--bd); font-size: 13px; }
	.warn-t { color: var(--wn); }
	.note { margin: 0; padding: 10px 12px; border-radius: 8px; font-size: 13px; line-height: 1.45; }
	.note.warn { background: var(--ws); color: var(--wn); }
	.note.info { background: var(--as); color: var(--at); }
	.note.err { background: var(--es); color: var(--er); }
	.code { margin: 0; padding: 12px 14px; border-radius: 8px; background: var(--code); color: var(--code-tx); font-size: 12px; line-height: 1.6; overflow-x: auto; white-space: pre-wrap; word-break: break-word; }
	.code.stale { opacity: 0.6; }
	.primary { display: inline-flex; align-items: center; justify-content: center; min-height: 40px; padding: 0 16px; border-radius: 8px; border: 0; background: var(--ac); color: var(--on); font: inherit; font-weight: 600; cursor: pointer; }
	.primary:disabled, .btn:disabled { opacity: 0.5; cursor: not-allowed; }
	.danger { color: var(--er); }
	.danger-btn { background: var(--es); color: var(--er); border: 1px solid var(--er); }
	.big { min-height: 44px; flex: 1; }
	.big2 { flex: 2; min-height: 44px; }
	@media (max-width: 760px) {
		.fld.small input { width: 72px; }
		.list { max-width: none; }
		.find { width: 100%; margin-left: 0; }
	}
</style>
