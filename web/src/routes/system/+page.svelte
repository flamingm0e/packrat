<script>
	// System (design: SystemUpdates.dc.html, PhoneSystemUpdates.dc.html;
	// owner decisions 2026-12-05, questions 12–16), in the Backups / Jobs /
	// Network layout (owner 2026-12-12, SystemSplit.dc.html): one list
	// (Updates, Platform, Look) beside the picked item or a summary.
	import { tick } from 'svelte';
	import { page } from '$app/state';
	import { goto } from '$app/navigation';
	import { api, linked } from '#lib/api.js';
	import { hidden, poll, SLOW_LIMIT } from '#lib/poll.js';
	import Appearance from '#lib/Appearance.svelte';
	import BeszelCard from '#lib/BeszelCard.svelte';
	import Systems from '#lib/Systems.svelte';
	import Modal from '#lib/Modal.svelte';
	import ShutdownDialog from '#lib/ShutdownDialog.svelte';
	import { inlineMarkdown } from '#lib/format.js';

	let v = $state(null), error = $state(''), note = $state(''), noteKind = $state('info');
	let checking = $state(false), busy = $state(false);
	let review = $state(null); // the plan being reviewed
	let open = $state({ kernel: true, security: false, other: false });
	let showLog = $state(false), restartDialog = $state(false), shutdownDialog = $state(false);
	let windowText = $state(''), windowFocus = $state(false);
	let feedText = $state(''), feedFocus = $state(false), relChecking = $state(false);
	// A Packrat release being installed: packratd restarts at the end, so
	// the page waits for it and reloads into the new version (its pages
	// come with packratd).
	let awaiting = $state(null); // { from: version, job: id, title }
	let restarting = $state(false);

	// Storage tools (owner request 2026-12-05): what a fresh system lacks.
	let tl = $state(null), pick = $state({}), toolPlan = $state(null), toolErr = $state(''), toolBusy = $state(false);
	// what a restore of a settings backup left to do (Phase 18 part 2)
	let rec = $state(null);
	$effect(() => { api.recovery().then((r) => (rec = r)).catch(() => {}); });
	async function loadTools(signal) { try { tl = await api.tools(signal); } catch { /* the card stays hidden */ } }
	$effect(() => poll(loadTools, () => (tl?.job ? 5000 : 60000), hidden, SLOW_LIMIT));
	// Monitoring: the Beszel agent (Phase 19)
	let bz = $state(null);
	$effect(() => poll(async (signal) => { try { bz = await api.beszel(signal); } catch { /* its row stays hidden */ } }, () => 30000, hidden));
	const picked = $derived(Object.keys(pick).filter((k) => pick[k]));
	async function reviewTools() {
		toolBusy = true; toolErr = '';
		try { toolPlan = await api.planTools(picked); } catch (e) { toolErr = e.message; }
		toolBusy = false;
	}
	// installed tools fold away; a row that needs something always shows
	// (owner, 2026-12-06: "collapsible, except for the missing tools")
	let showInstalled = $state(false);
	const toolProblem = (t) => !!t.missing || (t.secure_boot && t.secure_boot !== 'ok') || (t.key === 'zfs' && (keyPlan || keyDone || keyErr));
	// A version newer than the tested one isn't here: installing it was the
	// user's choice, made at the warning (owner, 2026-12-22). Going back is
	// offered among the installed tools.
	const toolMissing = (t) => !t.installed && !t.unavailable && !t.optional;
	const toolAttention = (t) => (!t.installed && !t.unavailable) || toolProblem(t) || t.newer;
	// upstream's newest release, marked untested (owner, 2026-12-06)
	async function reviewTested(key) {
		toolBusy = true; toolErr = '';
		try { toolPlan = await api.planTools([key], undefined, [key]); } catch (e) { toolErr = e.message; }
		toolBusy = false;
	}
	async function reviewLatest(key) {
		toolBusy = true; toolErr = '';
		try { toolPlan = await api.planTools([key], [key]); } catch (e) { toolErr = e.message; }
		toolBusy = false;
	}
	// Secure Boot keeps ZFS from loading (#136): queue DKMS's key with a
	// one-time password, then confirm it at the console at the next boot.
	let keyPlan = $state(null), keyPw = $state(''), keyPw2 = $state(''), keyErr = $state(''), keyDone = $state(null);
	async function reviewKey() {
		keyErr = ''; keyDone = null;
		try { keyPlan = await api.planZFSKey(); } catch (e) { keyErr = e.message; }
	}
	async function enrollKey() {
		keyErr = '';
		if (keyPw !== keyPw2) { keyErr = "The passwords don't match."; return; }
		toolBusy = true;
		try { keyDone = await api.applyZFSKey(keyPw, keyPlan.revision); keyPlan = null; keyPw = keyPw2 = ''; await loadTools(); }
		catch (e) { keyErr = e.message; if (e.code === 'plan_changed') keyPlan = null; }
		toolBusy = false;
	}
	async function installTools() {
		toolBusy = true; toolErr = '';
		try { const j = await api.applyTools(toolPlan.install, toolPlan.revision, toolPlan.latest, toolPlan.tested); toolPlan = null; pick = {}; say(`Started job ${j.id}: installing the tools.`); await loadTools(); }
		catch (e) { toolErr = e.message; if (e.code === 'plan_changed') toolPlan = null; }
		toolBusy = false;
	}

	async function load(signal) {
		try {
			const nv = await api.updates(signal);
			if (awaiting && nv.about.packrat !== awaiting.from) {
				location.reload(); // the new packratd and its pages
				return;
			}
			if (awaiting && !nv.job && !restarting) {
				const h = nv.history.find((x) => x.id === awaiting.job);
				if (h && h.state !== 'done') { say(h.result, 'err'); awaiting = null; }
			}
			v = nv;
			error = '';
			if (!windowFocus) windowText = `${v.settings.window.start}–${v.settings.window.end}`;
			if (!feedFocus) feedText = v.settings.feed === 'none' ? 'none' : v.settings.feed;
		} catch (e) {
			if (awaiting) restarting = true; // packratd is restarting with the new version
			else error = e.message;
		}
	}
	// a new Packrat release shows as the page opens (owner, 2026-12-06):
	// the feed only, once per visit; the 30 s refresh reads the result
	$effect(() => { api.checkReleases().then((nv) => { if (v) v = { ...v, release: nv.release }; }).catch(() => {}); });
	$effect(() => poll(load, () => (v?.job || v?.release?.installing || awaiting ? 2000 : 30000), () => hidden() && !awaiting, SLOW_LIMIT));
	$effect(() => {
		const on = () => load();
		window.addEventListener('packrat:mode', on);
		return () => window.removeEventListener('packrat:mode', on);
	});

	const readOnly = $derived(v && !v.managing);
	const say = (msg, kind = 'info') => { note = msg; noteKind = kind; };

	// Times in the NAS's zone, 24-hour.
	const tz = $derived(v?.time_zone || 'UTC');
	const fmt = (d, o) => { try { return new Intl.DateTimeFormat(undefined, { timeZone: tz, ...o }).format(new Date(d)); } catch { return new Intl.DateTimeFormat(undefined, { timeZone: 'UTC', ...o }).format(new Date(d)); } };
	const hm = (d) => fmt(d, { hour: '2-digit', minute: '2-digit', hourCycle: 'h23' });
	const dayHm = (d) => `${fmt(d, { day: 'numeric', month: 'short' })} ${hm(d)}`;
	const wdHm = (d) => `${fmt(d, { weekday: 'short' })} ${hm(d)}`;
	const today = (d) => fmt(d, { year: 'numeric', month: '2-digit', day: '2-digit' }) === fmt(Date.now(), { year: 'numeric', month: '2-digit', day: '2-digit' });
	const checked = (d) => (Date.now() - new Date(d) < 60e3 ? 'Checked just now' : Date.now() - new Date(d) < 3600e3 ? `Checked ${Math.round((Date.now() - new Date(d)) / 60e3)} min ago` : today(d) ? `Checked ${hm(d)}` : `Checked ${dayHm(d)}`);
	const short = (s) => (s || '').replace(/^\d+:/, '').replace(/\.el\d.*$/, '');
	// From and to for a package row: with the distro tag when that's all
	// that changes (Rocky: dbus 1.14.10-6.el10 → 1.14.10-6.el10_3.1)
	const vers = (p) => {
		const [f, t] = [short(p.from), short(p.to)];
		return f && f === t ? [(p.from || '').replace(/^\d+:/, ''), (p.to || '').replace(/^\d+:/, '')] : [f, t];
	};
	const plural = (n, one, many = one + 's') => `${n} ${n === 1 ? one : many}`;

	// held: a kernel newer than OpenZFS supports, which dnf skips: listed,
	// never counted or installed
	const all = $derived(v?.check?.packages ?? []);
	const pkgs = $derived(all.filter((p) => !p.held));
	const groups = $derived.by(() => {
		const g = [
			{ key: 'kernel', title: 'Kernel', tag: 'restart needed', kind: 'warn' },
			{ key: 'security', title: 'Security', tag: v?.check?.advisories ? plural(v.check.advisories, 'advisory', 'advisories') : 'security archive', kind: 'err' },
			{ key: 'other', title: 'Bug fixes and others', tag: pkgs.some((p) => p.repo === 'epel') ? 'EPEL included' : '', kind: 'idle' }
		];
		const heldRows = all.filter((p) => p.held);
		const held = { key: 'held', title: 'Held back', tag: heldRows.every((p) => p.group === 'kernel') ? 'newer than OpenZFS supports' : 'dnf skips them', kind: 'idle', rows: heldRows };
		return [...g.map((x) => ({ ...x, rows: pkgs.filter((p) => p.group === x.key) })), held].filter((x) => x.rows.length);
	});
	const why = (p) => [...(p.advisories ?? []).map((a) => (!a.id ? 'security archive' : a.severity ? `${a.id} (${a.severity.toLowerCase()})` : `${a.id}${a.kind ? ` · ${a.kind}` : ''}`)), p.note].filter(Boolean).join(' · ') || '–';

	const job = $derived(v?.job ?? null);
	const relJob = $derived(job && (job.title.startsWith('Packrat') || job.title.startsWith('Go back')) ? job : null);
	$effect(() => { if (relJob && v && !awaiting) awaiting = { from: v.about.packrat, job: relJob.id, title: relJob.title }; });
	const installing = $derived(job && job.title !== 'Restart' && !job.title.startsWith('Restart (') && !job.title.startsWith('Packrat') && !job.title.startsWith('Go back'));
	const lastInstall = $derived(v?.history.find((h) => h.state === 'done' && /^Installed \d/.test(h.result)));

	const osPill = $derived.by(() => {
		if (!v?.supported) return ['Not supported here', 'idle'];
		if (installing) return ['Installing', 'info'];
		if (!v.check) return ['Not checked yet', 'idle'];
		if (pkgs.length) return [`${plural(pkgs.length, 'update')}${v.check.security ? ` · ${v.check.security} security` : ''}`, 'warn'];
		if (v.restart.needed) return ['Installed · restart needed', 'info'];
		return ['Up to date', 'ok'];
	});

	// The running job's steps.
	const steps = $derived.by(() => {
		if (!installing) return [];
		const at = { backup: 0, upgrade: 1, restart: 3, reboot: 3, poweroff: 3 }[job.step] ?? -1;
		const items = ['Back up /etc', job.step === 'upgrade' && job.progress_text ? job.progress_text : 'Install packages', 'Check the new kernel’s ZFS module (kernel and ZFS guard)', 'Restart, if needed and allowed'];
		return items.map((t, i) => ({ t, s: i < at ? 'done' : i === at ? 'now' : 'todo' }));
	});
	const pct = $derived(installing ? Math.max(0, Math.round(job.progress)) : 0);

	// Kernel and ZFS card.
	const kg = $derived.by(() => {
		const k = v?.kernel;
		if (!k || !k.applies) return null;
		const def = k.kernels.find((x) => x.default), run = k.kernels.find((x) => x.running);
		let pill = ['Protected', 'ok'], text = 'The boot default kernel has a working ZFS module. A new kernel becomes the boot default only once its ZFS module is built and loads; until then the working kernel stays, so the pools always import after a restart.';
		if (installing && job.step === 'upgrade') { pill = ['Watching', 'info']; text = `A new kernel isn’t the boot default yet: Packrat checks its ZFS module once ${v.tool || 'dnf'} has finished.`; }
		else if (k.state === 'waiting' || k.state === 'protected') { pill = ['Kept the old kernel', 'warn']; text = k.message; }
		else if (k.state === 'at-risk') { pill = ['At risk', 'err']; text = k.message; }
		else if (def && run && def.version !== run.version) { pill = ['Ready', 'ok']; text = 'The new kernel’s ZFS module was built and loads, so Packrat made it the boot default. The old one stays installed: pick it in the boot menu if anything goes wrong.'; }
		const rows = k.kernels.slice(0, 3).map((x) => ({
			name: x.version,
			note: x.running && x.default ? 'running, default' : x.default ? 'default after restart' : x.running ? 'running' : 'installed',
			// a missing module matters on the default or a newer kernel; an older one is just left over
			zfs: x.zfs === 'ok' ? ['ZFS ok', 'ok'] : [x.zfs === 'missing' ? 'No ZFS module' : x.note || x.zfs, x.default || x.running ? 'err' : k.kernels.indexOf(x) < k.kernels.findIndex((y) => y.default) ? 'warn' : 'idle']
		}));
		return { pill, text, rows };
	});

	const waitingZFS = $derived(v?.kernel && (v.kernel.state === 'waiting' || v.kernel.state === 'protected'));

	async function check() {
		checking = true; note = '';
		try { v = await api.checkUpdates(); } catch (e) { say(e.message, 'err'); }
		checking = false;
	}
	async function startReview(what) {
		busy = true; note = '';
		try { review = await api.planUpdates(what); } catch (e) { say(e.message, 'err'); }
		busy = false;
	}
	async function apply() {
		busy = true;
		try {
			const j = await api.applyUpdates(review.what, review.revision, review.version);
			if (review.what.startsWith('packrat') && v) awaiting = { from: v.about.packrat, job: j.id, title: j.title };
			review = null;
			note = '';
			await load();
		} catch (e) {
			say(e.message, 'err');
			if (e.code === 'plan_changed') { review = null; await load(); }
		}
		busy = false;
	}
	async function restart(when) {
		busy = true;
		try { const r = await api.restartNAS(when); say(r.message); restartDialog = false; await load(); } catch (e) { say(e.message, 'err'); restartDialog = false; }
		busy = false;
	}
	async function save(q) {
		try { await api.updateSettings(q); say('Saved.'); await load(); } catch (e) { say(e.message, 'err'); await load(); }
	}
	// the release feed: empty is the official feed, none turns it off
	function saveFeed() {
		feedFocus = false;
		const f = feedText.trim();
		if (f === (v.settings.feed ?? '')) return;
		save({ feed: f });
	}
	async function checkReleasesNow() {
		relChecking = true;
		try { const nv = await api.checkReleases(true); if (v) v = { ...v, release: nv.release }; } catch (e) { say(e.message, 'err'); }
		relChecking = false;
	}
	function saveWindow() {
		windowFocus = false;
		const m = windowText.trim().match(/^(\d{2}:\d{2})\s*[-–]\s*(\d{2}:\d{2})$/);
		if (!m) { say('The window is two times such as 04:00–06:00.', 'err'); windowText = `${v.settings.window.start}–${v.settings.window.end}`; return; }
		if (m[1] === v.settings.window.start && m[2] === v.settings.window.end) return;
		save({ window: { ...v.settings.window, start: m[1], end: m[2] } });
	}

	const rel = $derived(v?.release ?? null);
	// one entry per line, its Markdown (bold, links, code) in pieces
	const relNotes = $derived((rel?.latest?.notes ?? '').split('\n').map((l) => l.replace(/^[-*]\s+/, '').trim()).filter(Boolean).map(inlineMarkdown));
	// ---- the list (owner 2026-12-12: SystemSplit.dc.html) --------------------
	// what's picked: '' (the summary), packages, packrat, auto, history,
	// kernel, tools, appearance
	let show = $state(page.url.searchParams.get('show') ?? ''), filter = $state('all'), q = $state(''), detailEl = $state(null), look = $state(null);
	// linked systems (owner, 2026-12-14): the list line; ?link=1 opens Link another system
	let sysv = $state(null);
	const startLink = page.url.searchParams.get('link') === '1';
	$effect(() => { if (!linked) api.systems().then((x) => (sysv = x)).catch(() => {}); });
	$effect(() => { api.authState().then((a) => { if (!look) look = { theme: a.theme, fonts: a.fonts }; }).catch(() => {}); });
	const THEMES = { aurora: 'Aurora', ocean: 'Ocean', ember: 'Ember', forest: 'Forest', midnight: 'Midnight', light: 'Light', dark: 'Dark', dusk: 'Dusk', sand: 'Sand', contrast: 'High contrast' };
	const FONTS = { inter: 'Inter + JetBrains Mono', plex: 'IBM Plex Sans + Mono', atkinson: 'Atkinson Hyperlegible + JetBrains Mono', source: 'Source Sans 3 + Source Code Pro' };
	const tone = (k) => (k === 'info' ? 'ok' : k);
	const relRow = $derived.by(() => {
		if (!rel) return null;
		// up to date only after a check that found nothing newer (#243)
		const st = rel.installing || relJob ? ['Installing', 'ok'] : !rel.feed ? ['Feed off', 'idle'] : rel.error ? ['Can’t check', 'warn'] : !rel.checked_at ? ['Not checked', 'idle'] : rel.available && rel.latest ? [`${rel.latest.version} available`, 'warn'] : rel.dev ? ['Development build', 'idle'] : ['Up to date', 'ok'];
		const state = !rel.feed ? 'the release feed is off' : rel.error ? 'the feed can’t be read' : !rel.checked_at ? 'not checked yet' : rel.available && rel.latest ? `${rel.latest.version} available` : rel.dev ? 'a development build' : 'up to date';
		const line = [v.about.packrat, state, rel.checked_at ? checked(rel.checked_at).toLowerCase() : ''].filter(Boolean).join(' · ');
		return { id: 'packrat', g: 'Updates', name: 'Packrat', kind: `Release · ${rel.channel === 'beta' ? 'Beta' : 'Stable'}`, line, st };
	});
	const toolsRow = $derived.by(() => {
		if (!tl) return null;
		const missing = tl.tools.filter(toolMissing);
		const problem = tl.tools.some((t) => t.installed && toolProblem(t));
		const newer = tl.tools.filter((t) => t.installed && t.newer);
		const st = tl.job ? ['Installing', 'ok'] : missing.length ? [`${missing.length} missing`, 'warn'] : problem ? ['Needs attention', 'warn'] : newer.length ? [newer.length === 1 ? `${newer[0].name} ${newer[0].latest} available` : `${newer.length} newer versions available`, 'idle'] : ['All installed', 'ok'];
		const have = tl.tools.filter((t) => t.installed && !t.unavailable).length;
		const off = tl.tools.filter((t) => t.unavailable).map((t) => `${t.name} not available here`);
		const line = [tl.job ? `${tl.job.title}…` : missing.length ? `${missing.length} missing: ${missing.map((t) => t.name).join(', ')} · ${have} installed` : `${have} installed`, ...(tl.job ? [] : off)].join(' · ');
		return { id: 'tools', g: 'Platform', name: 'Storage tools', kind: 'Packages', line, st, find: tl.tools.map((t) => `${t.name} ${t.key} ${t.command} ${t.for}`).join(' ') };
	});
	const items = $derived.by(() => {
		if (!v) return [];
		const r = [];
		const pk = !v.supported ? 'Update it the usual way on this system' : installing ? `${job.title}: ${job.progress_text || job.state}` : !v.check ? 'Not checked yet' : pkgs.length ? `${plural(pkgs.length, 'update')}${v.check.security ? ` · ${v.check.security} security` : ''} · ${checked(v.check.checked_at).toLowerCase()}` : `Up to date · ${checked(v.check.checked_at).toLowerCase()}`;
		// find: what each row's panel lists, for the search (#244)
		r.push({ id: 'packages', g: 'Updates', name: 'System packages', kind: v.tool || 'dnf', line: pk, st: [osPill[0], osPill[1] === 'info' ? 'ok' : osPill[1]], find: all.map((p) => p.name).join(' ') });
		if (relRow) r.push(relRow);
		const days = { daily: 'every day', sun: 'Sun', mon: 'Mon', tue: 'Tue', wed: 'Wed', thu: 'Thu', fri: 'Fri', sat: 'Sat' }[v.settings.window.days] ?? v.settings.window.days;
		r.push({ id: 'auto', g: 'Updates', name: 'Automatic updates', kind: 'Settings', line: `Security updates ${v.settings.auto_security ? 'on' : 'off'} · restarts ${v.settings.restart === 'window' ? 'in the window' : 'ask'} · window ${days} ${v.settings.window.start}–${v.settings.window.end}`, st: v.settings.auto_security ? ['On', 'ok'] : ['Off', 'idle'] });
		const h0 = v.history[0];
		r.push({ id: 'history', g: 'Updates', name: 'History', kind: 'Updates and restarts', find: v.history.map((h) => `${h.title} ${h.result}`).join(' '), line: h0 ? `${h0.title} · ${dayHm(h0.finished)} · ${plural(v.history.length, 'entry', 'entries')}` : 'No updates yet', st: h0 ? [histPill(h0)[0], histPill(h0)[1] === 'err' ? 'err' : 'ok'] : ['', 'idle'] });
		if (kg) r.push({ id: 'kernel', g: 'Platform', name: 'Kernel and ZFS', kind: 'The guard', find: kg.rows.map((k) => k.name).join(' ') + ' zfs', line: `${kg.pill[0]} · ${kg.rows[0]?.name ?? ''} ${kg.rows[0]?.note ?? ''}`.trim(), st: [kg.pill[0], tone(kg.pill[1])] });
		if (toolsRow) r.push(toolsRow);
		// not for a watch-only link: it's refused there (Q70)
		if (linked?.access !== 'watch') r.push({ id: 'logs', href: '/system/logs', g: 'Monitoring', name: 'Logs', kind: 'The journal', line: 'What the system and its services wrote', find: 'log journal kernel errors warnings journalctl', st: ['', 'ok'] });
		if (bz) {
			const at = (bz.hub ?? '').replace(/^https?:\/\//, '');
			const line = bz.job ? `${bz.job.title}…` : !bz.configured && bz.external ? `Runs outside Packrat, as ${bz.external.unit}` : !bz.configured ? 'Send stats to your Beszel hub' : bz.state === 'connected' ? `Connected · ${at}` : bz.state === 'connecting' ? `Connecting to ${at}` : bz.problem === 'unreachable' ? `Can’t reach ${at}` : `Not connected to ${at}`;
			r.push({ id: 'beszel', g: 'Monitoring', name: 'Beszel agent', kind: 'Beszel', line, find: 'monitoring hub stats ' + bz.pools.map((p) => p.name).join(' '), st: bz.job || !bz.configured || bz.state === 'connecting' ? ['', 'idle'] : bz.state === 'connected' ? ['Connected', 'ok'] : ['Not connected', 'warn'] });
		}
		{
			const ls = sysv?.links ?? [], bad = ls.filter((l) => l.state !== 'ok' && l.state !== 'unknown');
			const line = !sysv ? 'Other Packrat systems on this desktop' : ls.length || sysv.peers.length ? [ls.length ? `${ls.length} linked` : '', sysv.peers.length ? `${sysv.peers.length} can open this NAS` : '', bad.length ? `${bad.length} not answering` : ''].filter(Boolean).join(' · ') : 'None linked';
			r.push({ id: 'systems', g: 'Linked', name: 'Systems', kind: 'Linked Packrat systems', find: 'link linked systems token code ' + ls.map((l) => l.name).join(' '), line, st: bad.length ? ['', 'warn'] : ['', 'ok'] });
		}
		r.push({ id: 'appearance', g: 'Look', name: 'Appearance', kind: 'For everyone', find: 'theme fonts ' + Object.values(THEMES).join(' ') + ' ' + Object.values(FONTS).join(' '), line: look ? `${THEMES[look.theme] ?? look.theme} · ${FONTS[look.fonts] ?? look.fonts}` : 'The default theme and the fonts', st: ['', 'ok'] });
		return r;
	});
	// the version as it is, rc and beta kept; a development build's git
	// suffix (-4-gf164bfc-dirty) shortened (#243)
	const shownVersion = $derived((v?.about.packrat ?? '').replace(/-\d+-g[0-9a-f]+(-dirty)?$/, ' (dev)'));
	const attention = (r) => r.st[1] === 'err' || r.st[1] === 'warn';
	const GROUPS = ['Updates', 'Platform', 'Monitoring', 'Linked', 'Look'];
	const FILTERS = [['all', 'All', () => true], ...GROUPS.map((g) => [g, g, (r) => r.g === g]), ['attention', 'Needs attention', attention]];
	const shown = $derived.by(() => {
		const f = FILTERS.find(([k]) => k === filter)?.[2] ?? (() => true);
		const words = q.trim().toLowerCase();
		return items.filter((r) => f(r) && (!words || `${r.name} ${r.kind} ${r.line} ${r.find ?? ''}`.toLowerCase().includes(words)));
	});
	async function choose(id) {
		show = id === show ? '' : id;
		const u = new URL(location.href);
		if (show) u.searchParams.set('show', show); else u.searchParams.delete('show');
		history.replaceState(history.state, '', u);
		if (show && matchMedia('(max-width: 760px)').matches) { await tick(); detailEl?.scrollIntoView({ behavior: 'smooth', block: 'start' }); }
	}
	const about = $derived(v ? [
		['OS', v.about.os, ''], ['Kernel', v.about.kernel, kg?.rows.find((k) => k.note.includes('running'))?.note ?? ''],
		...(v.about.zfs ? [['OpenZFS', `${v.about.zfs}${v.about.zfs_kind ? ` (${v.about.zfs_kind})` : ''}`, '']] : []),
		...(v.about.root_fs ? [['Root', v.about.root_fs.toUpperCase(), 'the system disk']] : []),
		['Packrat', v.about.packrat, rel ? (rel.channel === 'beta' ? 'Beta channel' : 'Stable channel') : '']
	] : []);
	const size = (n) => (n >= 1 << 20 ? `${Math.round(n / (1 << 20))} MB` : `${Math.round(n / 1024)} KB`);
	const histPill = (h) => (h.state === 'failed' ? ['Failed', 'err'] : h.state === 'skipped' ? ['Next window', 'idle'] : h.state === 'canceled' ? ['Canceled', 'idle'] : h.outcome === 'warn' ? ['Next window', 'warn'] : ['Done', 'ok']);
</script>

<div class="page">
	<header class="row" style="align-items: center; gap: 16px">
		<div style="flex: 1 1 420px; min-width: 0">
			<h1>System</h1>
			{#if v}
				<div class="mono small muted" style="margin-top: 6px; overflow-wrap: anywhere">Packrat {v.about.packrat} · {v.about.os} · kernel {v.about.kernel}{v.about.zfs ? ` · OpenZFS ${v.about.zfs}${v.about.zfs_kind ? ` (${v.about.zfs_kind})` : ''}` : ''}{v.about.root_fs ? ` · root on ${v.about.root_fs.toUpperCase()}` : ''}</div>
			{/if}
		</div>
		<div class="spacer row" style="gap: 8px">
			<button class="btn danger" onclick={() => (restartDialog = true)} disabled={!v || readOnly}>Restart…</button>
			<button class="btn danger" onclick={() => (shutdownDialog = true)} disabled={!v || readOnly}>Shut down…</button>
		</div>
	</header>

	{#if restarting}<div class="banner info" role="status">Packrat is restarting with the new version. This page reloads by itself in a few seconds.</div>{/if}
	{#if error}<div class="banner err" role="alert">Can't reach packratd: {error}</div>{/if}
	{#if note}<p class="note {noteKind}" role="status">{note}</p>{/if}
	{#if readOnly}<p class="note info">Read-only mode: you can check for updates and review them; installing, restarting and changing these settings need managing mode.</p>{/if}

	{#if v}
		{#if v.restart.needed && !installing}
			<div class="banner info big" role="status">
				<div style="flex: 1 1 360px; min-width: 0">
					<div style="font-weight: 600">Restart to finish the update</div>
					<div class="small" style="margin-top: 4px; line-height: 1.45; font-size: 13px">{v.restart.why[0].toUpperCase() + v.restart.why.slice(1)}. The NAS is back in a few minutes; shares disconnect and containers stop until then.{v.restart.asked ? ` It restarts in the maintenance window (${v.next_window ? wdHm(v.next_window) : v.settings.window_describe}).` : ''}</div>
				</div>
				{#if !v.restart.asked}<button class="btn" disabled={readOnly || busy} onclick={() => restart('window')}>Restart in the window{v.next_window ? ` (${wdHm(v.next_window)})` : ''}</button>{/if}
				<button class="primary" disabled={readOnly || busy} onclick={() => (restartDialog = true)}>Restart now…</button>
			</div>
		{:else if waitingZFS}
			<div class="banner warn big" role="status">
				<div style="flex: 1 1 360px; min-width: 0">
					<div style="font-weight: 600">A new kernel waits for ZFS</div>
					<div style="margin-top: 4px; line-height: 1.45; font-size: 13px">{v.kernel.message} A restart is safe: the working kernel boots and the pools import as usual.</div>
				</div>
			</div>
		{/if}

		<div class="row toolbar">
			<div class="chips" role="group" aria-label="Show">
				{#each FILTERS as [k, l, f] (k)}
					<button aria-pressed={filter === k} onclick={() => (filter = k)}>{l} <span class="cnt">{items.filter(f).length}</span></button>
				{/each}
			</div>
			<input class="find spacer" type="search" bind:value={q} placeholder="Find a package, tool or setting" aria-label="Find" />
		</div>

		<div class="split">
			<section class="card list" aria-label="System">
				{#each GROUPS as g (g)}
					{@const rs = shown.filter((r) => r.g === g)}
					{#if rs.length}
						<h2 class="grp">{g}</h2>
						{#each rs as r (r.id)}
							<button class="item" aria-pressed={show === r.id} onclick={() => (r.href ? goto(r.href) : choose(r.id))}>
								<span class="dot {r.st[1]}" aria-hidden="true"></span>
								<span class="it">
									<span class="il"><span class="name">{r.name}</span><span class="small muted kind">{r.kind}</span></span>
									<span class="small muted name">{r.line}</span>
								</span>
							</button>
						{/each}
					{/if}
				{/each}
				{#if !shown.length}<p class="small muted" style="margin: 10px">Nothing matches.</p>{/if}
			</section>

			<div class="detail" bind:this={detailEl}>
				{#if show === 'packages'}
<section aria-labelledby="os-h" class="card stack">
					<div class="dhead">
						<div><div class="kind">{v.tool || 'dnf'}</div><h2 id="os-h">System packages</h2></div>
						<span class="pill {osPill[1]}">{osPill[0]}</span>
					</div>
					{#if v.supported}<p class="small muted" style="margin: 0">{v.check ? checked(v.check.checked_at) : 'Not checked'} · <button class="linkish" onclick={check} disabled={checking}>{checking ? 'Checking…' : 'Check now'}</button></p>{/if}

					{#if !v.supported}
						<p class="muted" style="margin: 0">Packrat installs system updates on EL10 (AlmaLinux, Rocky) and Debian 13. On this system, update it the usual way.</p>
					{:else if installing}
						<div class="stack">
							<div class="row" style="gap: 10px; align-items: baseline"><span class="pct">{pct}%</span><span class="muted">{job.state === 'waiting' ? (job.waiting_for ? `Waiting for ${job.waiting_for}` : 'Starting…') : job.progress_text}</span></div>
							<div class="bar" role="progressbar" aria-label="Update progress" aria-valuenow={pct} aria-valuemin="0" aria-valuemax="100"><i style="width: {pct}%"></i></div>
							<ol class="steps">
								{#each steps as s, i (i)}<li class={s.s}><span class="mark" aria-hidden="true">{s.s === 'done' ? '✓' : s.s === 'now' ? '●' : '○'}</span><span>{s.t}</span></li>{/each}
							</ol>
							<p class="note info">You can close this page: the update runs as job {job.id} (on the <a href="/jobs?job={job.id}">Jobs</a> page) and keeps going if packratd restarts. Packrat sends an alert when it ends.</p>
							<div><button class="btn" aria-expanded={showLog} onclick={() => (showLog = !showLog)}>Job log</button></div>
							{#if showLog}<pre class="code mono">{job.log?.join('\n') ?? ''}</pre>{/if}
						</div>
					{:else if review && !review.what.startsWith('packrat')}
						{@render reviewBox()}
					{:else if pkgs.length}
						<p class="small" style="margin: 0; color: var(--t2); line-height: 1.5; font-size: 13px">{v.tool === 'apt' ? 'Debian updates (and those of any other apt source), installed with apt.' : v.about.os.startsWith('Fedora') ? 'Fedora updates (and those of any other dnf repository), installed with dnf.' : 'AlmaLinux and EPEL updates, installed with dnf.'} A new kernel only becomes the boot default once its ZFS module works.</p>
						{#if v.unattended}<p class="note warn" style="margin: 0">unattended-upgrades is on: it installs updates automatically, beside Packrat and outside the maintenance window, and they can collide. Turn it off with <span class="mono">sudo dpkg-reconfigure -plow unattended-upgrades</span> (answer No); Packrat's automatic security updates do the same job in the window.</p>{/if}
						<div class="groups">
							{#each groups as g (g.key)}
								<div class="group">
									<button class="ghead" aria-expanded={!!open[g.key]} onclick={() => (open = { ...open, [g.key]: !open[g.key] })}>
										<span class="muted" aria-hidden="true" style="width: 12px">{open[g.key] ? '▾' : '▸'}</span>
										<span style="font-weight: 600">{g.title}</span>
										{#if g.tag}<span class="pill {g.kind}">{g.tag}</span>{/if}
										<span class="spacer muted" style="font-size: 13px">{plural(g.rows.length, 'package')}</span>
									</button>
									{#if open[g.key]}
										<div class="tablewrap"><table class="pk"><tbody>
											{#each g.rows as p, i (i)}
												<tr><td class="mono">{p.name}</td><td class="mono small muted">{vers(p)[0] || 'new'} → <span style="color: var(--tx)">{p.remove ? 'removed' : vers(p)[1]}</span></td><td style="color: var(--t2)">{why(p)}</td></tr>
											{/each}
										</tbody></table></div>
									{/if}
								</div>
							{/each}
						</div>
						<div class="row" style="gap: 8px">
							<button class="primary" disabled={busy || !!job || restarting} onclick={() => startReview('system')}>Review and install {plural(pkgs.length, 'update')}</button>
							{#if v.check.security && v.check.security < pkgs.length}<button class="btn" disabled={busy} onclick={() => startReview('security')}>Only the {plural(v.check.security, 'security update')}</button>{/if}
						</div>
					{:else if v.check}
						{#if all.some((p) => p.held)}<p class="note info" style="margin: 0">Held back: {all.filter((p) => p.held).map((p) => `${p.name} ${short(p.to)}`).join(', ')}{#if all.filter((p) => p.held).every((p) => p.group === 'kernel')}, newer than OpenZFS supports. dnf installs it once an OpenZFS update supports it.{:else}: dnf skips them (each one's note says why).{/if}</p>{/if}
						<p class="small" style="margin: 0; color: var(--t2); font-size: 13px">Everything is up to date.{lastInstall ? ` The last update was installed ${today(lastInstall.finished) ? `today at ${hm(lastInstall.finished)}` : `on ${fmt(lastInstall.finished, { day: 'numeric', month: 'short' })}`} (job ${lastInstall.id}).` : ''}{v.undo ? ` Its packages can be put back with ${v.undo}.` : ''}</p>
					{:else}
						<p class="small muted" style="margin: 0">Packrat checks a few minutes after it starts and then every 6 hours. Check now to see what's available.</p>
					{/if}
				</section>
				{:else if show === 'packrat' && rel}

					<section aria-labelledby="pk-h" class="card stack">
						<div class="dhead">
							<div><div class="kind">Release · {rel.channel === 'beta' ? 'Beta' : 'Stable'}</div><h2 id="pk-h">Packrat</h2></div>
							<span class="pill {relRow?.st[1] ?? 'ok'}">{relRow?.st[0] ?? ''}</span>
						</div>
						{#if review?.what.startsWith('packrat')}{@render reviewBox()}{/if}
						<div class="row" style="gap: 12px">
							<span class="small muted">Channel</span>
							<div class="seg" role="group" aria-label="Release channel">
								{#each [['stable', 'Stable'], ['beta', 'Beta']] as [c, l] (c)}<button aria-pressed={rel.channel === c} disabled={readOnly} onclick={() => rel.channel !== c && save({ channel: c })}>{l}</button>{/each}
							</div>
						</div>
						{#if relJob || restarting}
							<div class="relbox" role="status">
								<div style="flex: 1 1 240px; min-width: 0; display: flex; flex-direction: column; gap: 8px">
									<div class="small">{restarting ? 'Restarting' : relJob.state === 'waiting' ? 'Starting' : 'Installing'}</div>
									<div class="relv">{relJob?.title ?? awaiting?.title ?? 'Packrat'}</div>
									<div style="font-size: 13px">{restarting ? 'packratd is restarting with the new version; this page reloads by itself.' : relJob.state === 'waiting' ? (relJob.waiting_for ? `Waiting for ${relJob.waiting_for}` : 'Starting…') : `${relJob.progress_text || rel.installing || 'Starting'}…`}</div>
									<div class="bar indet" role="progressbar" aria-label="Installing the release"><i></i></div>
								</div>
							</div>
							<p class="small muted" style="margin: 0">Job {relJob?.id ?? awaiting?.job} · you can leave this page; the install keeps going.</p>
						{:else if rel.latest && rel.available}
							<div class="relbox">
								<div style="flex: 1 1 240px; min-width: 0">
									<div class="small">Available on {rel.latest.channel === 'beta' ? 'Beta' : 'Stable'}</div>
									<div class="relv">Packrat {rel.latest.version}</div>
									<div style="font-size: 13px; margin-top: 4px">Released {fmt(rel.latest.date, { day: 'numeric', month: 'short', year: 'numeric' })} · {size(rel.latest.size)} · restarts packratd only</div>
								</div>
								<button class="primary big" disabled={readOnly || busy || !rel.can_install || !!job} onclick={() => startReview('packrat')}>Install {rel.latest.version}</button>
							</div>
							{#if relNotes.length}<ul class="notes">{#each relNotes as n, i (i)}<li>{#each n as p, k (k)}{#if p.t === 'b'}<strong>{p.text}</strong>{:else if p.t === 'a'}<a href={p.href} target="_blank" rel="noopener noreferrer">{p.text}</a>{:else if p.t === 'code'}<code class="mono">{p.text}</code>{:else}{p.text}{/if}{/each}</li>{/each}</ul>{/if}
						{:else}
							<p class="small" style="margin: 0; color: var(--t2); font-size: 13px">
								Running Packrat {rel.running}{rel.dev ? ' (a development build)' : ''}.
								{#if !rel.feed}The release feed is off.{:else if rel.error}<span style="color: var(--er)">The release feed has a problem: {rel.error}</span>{:else if !rel.checked_at}{v.settings.auto_check ? "Releases haven't been checked since packratd started." : 'Packrat looks for releases only when you ask.'}{:else if rel.latest}Up to date on the {rel.channel === 'beta' ? 'Beta' : 'Stable'} channel.{:else}No release on the {rel.channel === 'beta' ? 'Beta' : 'Stable'} channel yet.{/if}
								{#if rel.feed && rel.checked_at && !rel.error}<span class="muted">{checked(rel.checked_at)}.</span>{/if}
								{#if rel.feed}<button class="linkish" disabled={relChecking} onclick={checkReleasesNow}>{relChecking ? 'Checking…' : 'Check for releases'}</button>{/if}
							</p>
						{/if}
						{#if rel.previous && !relJob && !restarting}<p class="small" style="margin: 0"><button class="linkish" disabled={readOnly || busy || !!job} onclick={() => startReview('packrat-previous')}>Go back to Packrat {rel.previous}</button></p>{/if}
						<label class="field">Release feed
							<input class="mono" placeholder={v.settings.official_feed} bind:value={feedText} disabled={readOnly} onfocus={() => (feedFocus = true)} onblur={saveFeed} onkeydown={(e) => e.key === 'Enter' && e.currentTarget.blur()} />
							<span class="hint">The list of releases Packrat installs from. Empty: the official feed{v.settings.feed === '' ? ' (in use)' : ''}; none: no feed.</span>
						</label>
						<p class="small muted" style="margin: 0; line-height: 1.5">Packrat is one program and its web pages: {rel.install === 'rpm' || rel.install === 'deb' ? `installing puts in the release's .${rel.install} with ${rel.install === 'rpm' ? 'dnf' : 'apt'} and restarts packratd` : 'installing replaces them and restarts packratd'}, in seconds and without a reboot. Running jobs (scrubs, syncs, backups) carry on. Releases are signed; Packrat checks the signature before it installs anything.{rel.channel === 'beta' ? ' Beta gets every Stable release too; switching back to Stable waits for the next Stable release rather than going back a version.' : ''}</p>
						<p class="small muted" style="margin: 0; line-height: 1.5">Packrat is free software under the <a href="/license.txt" target="_blank" rel="noopener">GNU General Public License, version 3 or later</a>. It includes software by others, each under its own license: <a href="/third-party-notices.txt" target="_blank" rel="noopener">third-party notices</a>.</p>
						<p class="small muted" style="margin: 0; line-height: 1.5">App icons on the Overview are downloaded, when an app is added, from <a href="https://github.com/homarr-labs/dashboard-icons" target="_blank" rel="noopener">dashboard-icons</a> by Homarr Labs, under <a href="https://creativecommons.org/licenses/by/4.0/" target="_blank" rel="noopener">CC BY 4.0</a>.</p>
					</section>
				
				{:else if show === 'auto'}
<section aria-labelledby="au-h" class="card stack">
					<div class="dhead"><div><div class="kind">Settings</div><h2 id="au-h">Automatic updates</h2></div></div>
					<label class="check">
						<input type="checkbox" checked={v.settings.auto_security} disabled={readOnly || !v.supported} onchange={(e) => save({ auto_security: e.currentTarget.checked })} />
						<span><span style="font-weight: 500">Install security updates automatically</span><span class="hint">In the maintenance window, as a job like any other. Never a new kernel's boot default before its ZFS module works.</span></span>
					</label>
					<label class="check">
						<input type="checkbox" checked={v.settings.auto_check} disabled={readOnly} onchange={(e) => save({ auto_check: e.currentTarget.checked })} />
						<span><span style="font-weight: 500">Look for Packrat releases automatically</span><span class="hint">A few minutes after Packrat starts, every 6 hours and when this page opens. Off: only when you press Check for releases.</span></span>
					</label>
					<label class="check">
						<input type="checkbox" checked={v.settings.auto_packrat} disabled={readOnly} onchange={(e) => save({ auto_packrat: e.currentTarget.checked })} />
						<span><span style="font-weight: 500">Install Packrat releases automatically</span><span class="hint">Stable channel only; looks for releases automatically too. Off: Packrat tells you, and you install them here.</span></span>
					</label>
					<label class="field">Restart after an update
						<select value={v.settings.restart} disabled={readOnly} onchange={(e) => save({ restart: e.currentTarget.value })}>
							<option value="ask">Ask me (never automatically)</option>
							<option value="window">In the maintenance window, when one is needed</option>
						</select>
					</label>
					<div class="field">
						<span id="win-l">Maintenance window</span>
						<span class="row" style="gap: 8px; flex-wrap: nowrap">
							<select style="flex: 1" aria-labelledby="win-l" value={v.settings.window.days} disabled={readOnly} onchange={(e) => save({ window: { ...v.settings.window, days: e.currentTarget.value } })}>
								{#each [['daily', 'Every day'], ['sun', 'Sundays'], ['mon', 'Mondays'], ['tue', 'Tuesdays'], ['wed', 'Wednesdays'], ['thu', 'Thursdays'], ['fri', 'Fridays'], ['sat', 'Saturdays']] as [d, l] (d)}<option value={d}>{l}</option>{/each}
							</select>
							<input class="mono" style="width: 130px" aria-label="Window times, from–to, 24-hour" bind:value={windowText} disabled={readOnly} onfocus={() => (windowFocus = true)} onblur={saveWindow} onkeydown={(e) => e.key === 'Enter' && e.currentTarget.blur()} />
						</span>
						<span class="hint">A restart waits for running scrubs, syncs, rebuilds and backups, and moves to the next window if they don't end in time.{v.next_window ? ` Next: ${wdHm(v.next_window)} (${tz}).` : ''}</span>
					</div>
				</section>
				{:else if show === 'history'}
<section aria-labelledby="hi-h" class="card" style="display: flex; flex-direction: column; gap: 4px">
					<div class="dhead" style="margin-bottom: 6px"><div><div class="kind">Updates and restarts</div><h2 id="hi-h">History</h2></div></div>
					{#if !v.history.length}<p class="small muted" style="margin: 0">No updates yet.</p>{/if}
					{#each v.history.slice(0, 20) as h (h.id)}
						<div class="hrow">
							<span class="mono small muted" style="width: 92px; flex: none">{dayHm(h.finished)}</span>
							<span style="flex: 1 1 160px; min-width: 0">{h.title}<span class="small muted" style="display: block">{h.result}</span></span>
							<span class="pill {histPill(h)[1]}">{histPill(h)[0]}</span>
						</div>
					{/each}
					<p class="small muted" style="margin: 6px 0 0; line-height: 1.45">Boot environments (boot the system as it was before an update) need the system disk on ZFS.{v.about.root_fs && v.about.root_fs !== 'zfs' ? ` This NAS has ${v.about.root_fs.toUpperCase()}, so Packrat keeps a copy of /etc and ${v.tool === 'apt' ? "apt's history" : 'the dnf history'} instead.` : ''}</p>
				</section>
				{:else if show === 'kernel' && kg}

					<section aria-labelledby="kg-h" class="card stack">
						<div class="dhead"><div><div class="kind">The kernel and ZFS guard</div><h2 id="kg-h">Kernel and ZFS</h2></div><span class="pill {kg.pill[1]}">{kg.pill[0]}</span></div>
						<p class="small" style="margin: 0; color: var(--t2); line-height: 1.5; font-size: 13px">{kg.text}</p>
						<div>
							{#each kg.rows as k (k.name)}
								<div class="krow"><span class="mono small" style="flex: 1 1 200px; min-width: 0; overflow-wrap: anywhere">{k.name}</span><span class="small muted">{k.note}</span><span class="pill {k.zfs[1]}">{k.zfs[0]}</span></div>
							{/each}
						</div>
					</section>
				
				{:else if show === 'tools' && tl}

					<section aria-labelledby="tl-h" class="card stack">
						<div class="dhead"><div><div class="kind">Packages</div><h2 id="tl-h">Storage tools</h2></div><span class="pill {toolsRow?.st[1] ?? 'ok'}">{toolsRow?.st[0] ?? ''}</span></div>
						<p class="small" style="margin: 0; color: var(--t2); line-height: 1.5; font-size: 13px">Every program Packrat uses that a fresh install may lack: for each kind of pool, preparing disks, disk health, backups, sync jobs and Docker. Packrat installs the ones you pick. Samba and NFS come with their services (Services, above).</p>
						{#if tl.secure_boot && tl.tools.some((t) => t.key === 'zfs' && !t.installed)}<p class="note info" style="margin: 0">Secure Boot is on. ZFS installs like the rest, but the kernel loads its module only once DKMS's signing key is enrolled: after the install, use <strong>Enroll the key</strong> under ZFS (then restart and confirm it at the console), or turn Secure Boot off in the firmware.</p>{/if}
						{#if tl.supported && !tl.job && tl.tools.some((t) => toolMissing(t) && t.can_install)}<div><button class="btn" disabled={readOnly} onclick={() => { pick = Object.fromEntries(tl.tools.filter((t) => toolMissing(t) && t.can_install).map((t) => [t.key, true])); }}>Select all missing</button></div>{/if}
						<div>
							{#each tl.tools.filter((t) => showInstalled || toolAttention(t)) as t (t.key)}
								<div class="krow">
									{#if !t.installed && t.can_install && tl.supported}<input type="checkbox" id="tool-{t.key}" bind:checked={pick[t.key]} disabled={readOnly || !!tl.job} style="width: 18px; height: 18px; margin: 0; accent-color: var(--ac)" />{/if}
									<label for="tool-{t.key}" style="flex: 1 1 200px; min-width: 0"><span style="font-weight: 500">{t.name}</span><span class="hint">{t.for}{t.installed && t.version ? ` · ${t.version}` : ''}</span></label>
									<span class="pill {t.unavailable ? 'idle' : t.installed ? 'ok' : t.missing ? 'warn' : 'idle'}">{t.unavailable ? 'Not available' : t.installed ? 'Installed' : t.missing ? 'Incomplete' : t.optional ? 'Not installed' : 'Missing'}</span>
								</div>
								{#if t.unavailable}<p class="note info" style="margin: 0 0 8px">{t.unavailable}</p>{/if}
								{#if t.missing}<p class="note warn" style="margin: 0 0 8px">{t.missing}</p>{/if}
								{#if t.newer && tl.supported}<div class="row small" style="gap: 8px; margin: 0 0 8px; color: var(--t2)"><span>{t.latest === t.tested ? `${t.latest} is out, the version Packrat is tested with.` : `Upstream has ${t.latest} (Packrat is tested with ${t.tested}).`}</span><button class="btn" disabled={readOnly || !!tl.job || toolBusy} onclick={() => reviewLatest(t.key)}>Install {t.latest}{t.latest === t.tested ? '' : ' (untested)'}</button></div>{/if}
								{#if t.untested && tl.supported}<div class="row small" style="gap: 8px; margin: 0 0 8px; color: var(--t2)"><span>Newer than the version Packrat is tested with ({t.tested}).</span><button class="btn" disabled={readOnly || !!tl.job || toolBusy} onclick={() => reviewTested(t.key)}>Go back to {t.tested}</button></div>{/if}
								{#if t.secure_boot === 'unenrolled' && !keyPlan && !keyDone}<div style="margin: 0 0 8px"><button class="btn" disabled={readOnly} onclick={reviewKey}>Enroll the key…</button></div>{/if}
								{#if t.key === 'zfs' && keyPlan}
									<div class="stack" style="margin: 0 0 12px">
										{#each keyPlan.notes as n, i (i)}<p class="note info">{n}</p>{/each}
										<pre class="code mono">{keyPlan.commands.join('\n')}</pre>
										<div class="small" style="color: var(--t2)">Then, at the console at the next boot:<ol style="margin: 6px 0 0; padding-left: 20px; line-height: 1.6">{#each keyPlan.console as c, i (i)}<li>{c}</li>{/each}</ol></div>
										<label class="field small" style="display: flex; flex-direction: column; gap: 4px; max-width: 360px">One-time password (8–64 characters; you type it again at the console)<input type="password" bind:value={keyPw} autocomplete="new-password" /></label>
										<label class="field small" style="display: flex; flex-direction: column; gap: 4px; max-width: 360px">Repeat it<input type="password" bind:value={keyPw2} autocomplete="new-password" /></label>
										<div class="mono small muted">Same thing from a terminal: <span style="color: var(--tx)">{keyPlan.pkr}</span></div>
										<div class="row" style="gap: 8px"><button class="btn" onclick={() => { keyPlan = null; keyPw = keyPw2 = ''; }}>Back</button><button class="primary" disabled={readOnly || toolBusy || keyPw.length < 8} onclick={enrollKey}>Queue the key</button></div>
									</div>
								{/if}
								{#if t.key === 'zfs' && keyDone}<div class="note info" style="margin: 0 0 8px">Queued. Now restart the NAS and, at the console:<ol style="margin: 6px 0 0; padding-left: 20px">{#each keyDone.console as c, i (i)}<li>{c}</li>{/each}</ol></div>{/if}
								{#if t.key === 'zfs' && keyErr}<p class="note err" style="margin: 0 0 8px">{keyErr}</p>{/if}
								{#if !t.installed && t.manual?.length}<details class="small"><summary>Install {t.name} by hand (Packrat can't install it on this system)</summary><pre class="code mono">{t.manual.join('\n')}</pre></details>{/if}
							{/each}
							{#if tl.tools.some((t) => !toolAttention(t))}
								{@const n = tl.tools.filter((t) => !toolAttention(t)).length}
								<p class="small" style="margin: 8px 0 0; color: var(--t2)">{#if !tl.tools.some(toolAttention)}All {n} tools are installed. {/if}<button class="linkish" aria-expanded={showInstalled} onclick={() => (showInstalled = !showInstalled)}>{showInstalled ? 'Hide installed tools' : `Show ${n} installed ${n === 1 ? 'tool' : 'tools'}`}</button></p>
							{/if}
						</div>
						{#if tl.job}<p class="note info">Installing (job {tl.job}, on the <a href="/jobs?job={tl.job}">Jobs</a> page).</p>{/if}
						{#if !tl.supported}<p class="small muted" style="margin: 0">Packrat installs these on AlmaLinux 10, Rocky Linux 10, Debian 13 and Fedora 45 only.</p>{/if}
						{#if toolPlan}
							<div class="stack">
								{#each toolPlan.notes as n, i (i)}<p class="note info">{n}</p>{/each}
								{#each toolPlan.warnings ?? [] as w, i (i)}<p class="note warn">{w}</p>{/each}
								<pre class="code mono">{toolPlan.commands.join('\n')}</pre>
								<div class="mono small muted">Same thing from a terminal: <span style="color: var(--tx)">{toolPlan.pkr}</span></div>
								<div class="row" style="gap: 8px"><button class="btn" onclick={() => (toolPlan = null)}>Back</button><button class="primary" disabled={readOnly || toolBusy} onclick={installTools}>Install</button></div>
							</div>
						{:else if picked.length}
							<div><button class="primary" disabled={toolBusy} onclick={reviewTools}>{toolBusy ? 'Working out…' : `Review and install ${picked.length} ${picked.length === 1 ? 'tool' : 'tools'}`}</button></div>
						{/if}
						{#if toolErr}<p class="note err">{toolErr}</p>{/if}
					</section>
				
				{:else if show === 'beszel'}
					<BeszelCard {readOnly} onchange={(x) => (bz = x)} />
				{:else if show === 'systems'}
					<Systems {startLink} onchange={(x) => (sysv = x)} />
				{:else if show === 'appearance'}
					<Appearance onchange={(t) => (look = t)} />
				{:else}
					<section class="card stack" aria-labelledby="sum-h">
						<h2 id="sum-h">This system</h2>
						<div class="tiles">
							<div><strong>{v.supported ? (v.check ? pkgs.length : '—') : '—'}</strong><span class="small muted">{pkgs.length === 1 ? 'Update' : 'Updates'} waiting{v.check?.security ? ` · ${v.check.security} security` : ''}</span></div>
							<div><strong>{shownVersion}</strong><span class="small muted">Packrat · {rel?.channel === 'beta' ? 'Beta' : 'Stable'}</span></div>
							<div><strong>{kg ? kg.pill[0] : '—'}</strong><span class="small muted">Kernel and ZFS</span></div>
							<div><strong>{tl ? tl.tools.filter(toolMissing).length : '—'}</strong><span class="small muted">Tools missing</span></div>
						</div>
						{#if items.some(attention)}
							<div>
								<h3>Needs attention</h3>
								{#each items.filter(attention) as r (r.id)}
									<div class="line"><span class="pill {r.st[1]}">{r.st[0]}</span><button class="linkish" onclick={() => choose(r.id)}>{r.name}</button><span class="small" style="color: var(--t2)">{r.line}</span></div>
								{/each}
							</div>
						{/if}
						<div>
							<h3>About</h3>
							{#each about as [k, val, n] (k)}<div class="line"><span class="when">{k}</span><span class="mono small">{val}</span><span class="small muted spacer">{n}</span></div>{/each}
						</div>
						{#if rec?.paused.length || rec?.off.length || rec?.waiting.length}
							<p class="note warn">Settings restored from {rec.host}: {[rec.paused.length && `${rec.paused.length} still paused`, rec.off.length && `${rec.off.length} turned off`, rec.waiting.length && `${rec.waiting.length} waiting for a pool`].filter(Boolean).join(', ')}. <a href="/setup?restore">See what is left</a></p>
						{/if}
						<div>
							<h3>Settings backup</h3>
							<div class="line"><span class="small muted">Bring back users, shares, plans and passwords from a backup of a NAS’s settings.</span><a class="btn spacer" style="display: inline-flex; align-items: center" href="/setup?restore=new">Restore from a backup</a></div>
						</div>
						{#if v.next_window}
							<div>
								<h3>Coming up <span class="small muted" style="font-weight: 400">· times in {tz}</span></h3>
								<div class="line"><span class="when mono small">{wdHm(v.next_window)}</span><span>Maintenance window: {[v.settings.auto_security && v.supported ? 'security updates' : '', v.auto_release ? `Packrat ${v.auto_release}` : '', v.restart.asked ? 'the restart' : ''].filter(Boolean).join(', then ') || 'nothing waits for it'}</span><span class="small muted spacer">{(v.settings.auto_security && v.supported) || v.auto_release ? 'automatic' : ''}</span></div>
							</div>
						{/if}
						{#if v.history.length}
							<div>
								<h3>Recently <span class="small muted" style="font-weight: 400">· History</span></h3>
								{#each v.history.slice(0, 3) as h (h.id)}<div class="line"><span class="when mono small">{dayHm(h.finished)}</span><span>{h.title}</span><span class="pill {histPill(h)[1]} spacer">{histPill(h)[0]}</span></div>{/each}
							</div>
						{/if}
						<p class="small muted" style="margin: 0">Pick something on the left to see it and change it.</p>
					</section>
				{/if}
			</div>
		</div>
	{/if}
</div>

<ShutdownDialog bind:open={shutdownDialog} />
<Modal bind:open={restartDialog} labelledby="rs-h">
	<div class="card dialog stack">
		<h2 id="rs-h">Restart the NAS?</h2>
		<p style="margin: 0; line-height: 1.5">The NAS is back in a few minutes. Shares disconnect and containers stop until then. A restart now is refused while a scrub, sync, rebuild or backup runs; in the maintenance window it waits for them.</p>
		<div class="row" style="gap: 8px; justify-content: flex-end">
			<button class="btn" onclick={() => (restartDialog = false)}>Cancel</button>
			{#if v?.restart.planned}<button class="btn" disabled={busy} onclick={() => restart('cancel')}>Cancel the planned restart</button>{/if}{#if !v?.restart.asked}<button class="btn" disabled={busy} onclick={() => restart('window')}>In the maintenance window</button>{/if}
			<button class="dangerbtn" disabled={busy} onclick={() => restart('now')}>Restart now</button>
		</div>
	</div>
</Modal>

{#snippet reviewBox()}
						<div class="stack">
		<h3>Review</h3>
		{#each review.notes as n, i (i)}<p class="note info">{n}</p>{/each}
		{#each review.warnings ?? [] as w, i (i)}<p class="note warn">{w}</p>{/each}
		{#if review.packages.length}
			<div class="tablewrap"><table><thead><tr><th>Package</th><th>From</th><th>To</th></tr></thead><tbody>
				{#each review.packages as p, i (i)}<tr><td class="mono">{p.name}</td><td class="mono small muted">{vers(p)[0] || '–'}</td><td class="mono small">{p.remove ? 'removed' : vers(p)[1]}</td></tr>{/each}
			</tbody></table></div>
		{/if}
		<div>
			<div class="small muted" style="margin-bottom: 6px">What Packrat will run</div>
			<pre class="code mono">{review.commands.join('\n')}</pre>
			<div class="mono small muted" style="margin-top: 8px; overflow-wrap: anywhere">Same thing from a terminal: <span style="color: var(--tx)">{review.pkr}</span></div>
		</div>
		<div class="row" style="gap: 8px">
			<button class="btn" onclick={() => (review = null)}>Back</button>
			<button class="primary" disabled={readOnly || busy} onclick={apply}>{review.what === 'packrat' ? `Install Packrat ${review.version}` : review.what === 'packrat-previous' ? `Go back to ${review.version}` : `Install ${plural(review.packages.length, review.what === 'security' ? 'security update' : 'update')}`}</button>
		</div>
	</div>
{/snippet}

<style>
	.stack { display: flex; flex-direction: column; gap: 12px; }
	/* the list and its details, as on Backups, Jobs and Network */
	.toolbar { gap: 8px; }
	.find { min-height: 36px; width: 260px; max-width: 100%; box-sizing: border-box; padding: 0 10px; border-radius: 8px; border: 1px solid var(--bd); background: var(--sf); color: var(--tx); font: inherit; font-size: 13px; }
	.cnt { opacity: 0.75; }
	.split { display: flex; flex-wrap: wrap; gap: 16px; align-items: flex-start; }
	.list { flex: 1 1 320px; max-width: 400px; min-width: 0; padding: 6px; display: flex; flex-direction: column; }
	.detail { flex: 2 1 420px; min-width: 0; display: flex; flex-direction: column; gap: 16px; }
	.grp { margin: 0; padding: 12px 12px 6px; font-size: 12px; font-weight: 600; color: var(--mu); text-transform: uppercase; letter-spacing: 0.04em; }
	.item { display: flex; align-items: center; gap: 12px; width: 100%; min-height: 56px; padding: 10px 12px; border: 0; border-radius: 8px; background: transparent; color: var(--tx); font: inherit; text-align: left; cursor: pointer; }
	.item:hover { background: var(--sb); }
	.item[aria-pressed='true'] { background: var(--as); box-shadow: inset 0 0 0 1px var(--ac); }
	.dot { flex: none; width: 10px; height: 10px; border-radius: 50%; background: var(--pa); }
	.dot.ok { background: var(--ok); } .dot.warn { background: var(--wn); } .dot.err { background: var(--er); }
	.it { flex: 1; min-width: 0; display: flex; flex-direction: column; gap: 3px; }
	.il { display: flex; align-items: center; gap: 8px; min-width: 0; }
	.name { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; min-width: 0; }
	.il .name { font-weight: 500; }
	.kind { margin-left: auto; white-space: nowrap; }
	.tiles { display: grid; grid-template-columns: repeat(auto-fit, minmax(120px, 1fr)); gap: 12px; }
	.tiles div { display: flex; flex-direction: column; gap: 2px; padding: 12px 14px; border-radius: 10px; background: var(--bg); border: 1px solid var(--bd); }
	.tiles strong { font-size: 22px; font-weight: 700; overflow-wrap: anywhere; }
	.line { display: flex; flex-wrap: wrap; gap: 6px 12px; align-items: baseline; padding: 8px 0; border-top: 1px solid var(--bd); font-size: 13px; }
	.line .when { min-width: 110px; color: var(--t2); }
	.banner.big { flex-wrap: wrap; align-items: center; gap: 12px 16px; padding: 16px 18px; border-radius: 12px; }
	.note { margin: 0; padding: 10px 12px; border-radius: 8px; font-size: 13px; line-height: 1.45; }
	.note.warn { background: var(--ws); color: var(--wn); }
	.note.info { background: var(--as); color: var(--at); }
	.note.err { background: var(--es); color: var(--er); }
	.groups { display: flex; flex-direction: column; border: 1px solid var(--bd); border-radius: 10px; overflow: hidden; }
	.group + .group { border-top: 1px solid var(--bd); }
	.ghead { width: 100%; display: flex; align-items: center; gap: 10px; min-height: 48px; padding: 0 14px; border: 0; background: transparent; color: var(--tx); font: inherit; text-align: left; cursor: pointer; }
	table.pk td { padding: 8px 14px; }
	table.pk td:first-child { padding-left: 36px; }
	.pct { font-size: 30px; font-weight: 700; letter-spacing: -0.02em; }
	.bar { height: 10px; border-radius: 6px; }
	.steps { margin: 0; padding: 0; list-style: none; display: flex; flex-direction: column; gap: 8px; font-size: 13px; }
	.steps li { display: flex; gap: 10px; align-items: baseline; }
	.steps .mark { width: 14px; flex: none; text-align: center; }
	.steps .done .mark { color: var(--ok); }
	.steps .now { font-weight: 600; }
	.steps .now .mark { color: var(--ac); }
	.steps .todo { color: var(--mu); }
	.code { margin: 0; padding: 12px 14px; border-radius: 8px; background: var(--code); color: var(--code-tx); font-size: 12px; line-height: 1.6; overflow-x: auto; white-space: pre-wrap; word-break: break-word; max-height: 420px; }
	.relbox { display: flex; flex-wrap: wrap; gap: 16px; align-items: center; padding: 16px; border-radius: 10px; background: var(--as); color: var(--at); }
	.relv { font-size: 22px; font-weight: 700; margin-top: 2px; }
	.bar.indet { height: 6px; border-radius: 3px; overflow: hidden; background: var(--sb); position: relative; }
	.bar.indet i { position: absolute; top: 0; bottom: 0; width: 35%; border-radius: inherit; background: var(--ac); animation: slide 1.4s ease-in-out infinite; }
	@keyframes slide { from { left: -35%; } to { left: 100%; } }
	@media (prefers-reduced-motion: reduce) { .bar.indet i { animation: none; left: 0; width: 100%; opacity: 0.5; } }
	.notes { margin: 0; padding-left: 18px; display: flex; flex-direction: column; gap: 6px; color: var(--t2); line-height: 1.45; }
	.notes strong { color: var(--tx); font-weight: 600; }
	.notes a { color: var(--ac); }
	.notes code { font-size: 0.92em; padding: 1px 5px; border-radius: 4px; background: var(--sb); color: var(--tx); }
	.krow { display: flex; flex-wrap: wrap; align-items: center; gap: 8px; padding: 8px 0; border-top: 1px solid var(--bd); }
	.hrow { display: flex; flex-wrap: wrap; gap: 4px 10px; align-items: baseline; padding: 8px 0; border-top: 1px solid var(--bd); font-size: 13px; }
	.check { display: flex; gap: 10px; align-items: flex-start; cursor: pointer; }
	.check input { width: 18px; height: 18px; margin: 1px 0 0; accent-color: var(--ac); flex: none; }
	.hint { display: block; color: var(--mu); font-size: 12px; margin-top: 2px; line-height: 1.45; font-weight: 400; }
	.field { display: flex; flex-direction: column; gap: 6px; font-size: 13px; font-weight: 500; }
	.field select, .field input { min-height: 40px; padding: 0 10px; border-radius: 8px; border: 1px solid var(--bd); background: var(--sf); color: var(--tx); font: inherit; font-size: 13px; }
	.linkish { min-height: 32px; padding: 0; border: 0; background: transparent; color: var(--ac); font: inherit; cursor: pointer; }
	.danger { color: var(--er); }
	.primary { min-height: 44px; padding: 0 18px; border-radius: 8px; border: 0; background: var(--ac); color: var(--on); font: inherit; font-weight: 600; cursor: pointer; }
	.dangerbtn { min-height: 44px; padding: 0 18px; border-radius: 8px; border: 0; background: var(--er); color: var(--on); font: inherit; font-weight: 600; cursor: pointer; }
	button:disabled { opacity: 0.5; cursor: not-allowed; }
	.dialog { width: 520px; max-width: 100%; background: var(--popover); }
	@media (max-width: 760px) {
		.primary, .dangerbtn, .banner .btn { width: 100%; }
		.list { max-width: none; }
		.find { width: 100%; margin-left: 0; }
		.relbox .primary { width: 100%; }
		.dialog { width: 100%; height: 100%; border-radius: 0; }
	}
</style>
