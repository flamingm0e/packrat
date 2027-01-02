<script>
	import { visiblePoll } from '#lib/poll.js';
	// Notifications (owner 2026-12-12: the Backups / Jobs / Network layout,
	// design NotificationsSplit.dc.html): one list (open alerts, each its own
	// row; channels; rules: where alerts go and quiet hours; history) beside
	// the picked item or a summary. A channel's settings open in its panel;
	// an open alert can be dismissed. Pause and Add channel… in the header.
	import { tick } from 'svelte';
	import { page } from '$app/state';
	import { api, linked } from '#lib/api.js';
	import { around } from '#lib/logs.js';
	import { ANSWERED, beatRow, beatState } from '#lib/heartbeat.js';
	import { LEAD, logRows, endsAtOnce } from '#lib/alertlog.js';

	let ov = $state(null), error = $state(''), note = $state(''), tz = $state('UTC');
	let zoned = false; // the NAS's zone is read once
	const ORDER = ['email', 'ntfy', 'telegram', 'gotify'];
	let tests = $state({}), edit = $state(null), editErr = $state(''), saving = $state(false);
	let quietEdit = $state(null), showAll = $state(false), allAlerts = $state(null);
	// what's picked: '' (the summary), alert:<id>, ch:<kind>, new:<kind>, add,
	// heartbeat, rules, quiet, history
	let show = $state(page.url.searchParams.get('show') ?? ''), filter = $state('all'), q = $state(''), detailEl = $state(null);

	async function load(signal) {
		try {
			ov = sorted(await api.notifications(signal)); error = '';
			if (!zoned) { const z = (await api.maintenance(signal).catch(() => null))?.time_zone; if (z) { tz = z; zoned = true; } }
		} catch (e) { error = e.message; }
	}
	$effect(() => { return visiblePoll(load, 30000); });

	const NAMES = { email: 'Email', ntfy: 'ntfy', telegram: 'Telegram', gotify: 'Gotify' };
	const ABOUT = { email: 'Alerts by email, through your mail server or a relay.', ntfy: 'Push alerts to the ntfy app on your phone, from ntfy.sh or your own server.', telegram: 'A Telegram bot sends alerts to you or a group chat.', gotify: 'Your own Gotify server pushes alerts to its app.' };
	const KINDS = { email: 'SMTP', ntfy: 'Push', telegram: 'Bot', gotify: 'Self-hosted push' };
	const fmt = (d, o) => { try { return new Intl.DateTimeFormat(undefined, { timeZone: tz, ...o }).format(new Date(d)); } catch { return new Date(d).toLocaleString(); } };
	const hm = (d) => fmt(d, { hour: '2-digit', minute: '2-digit', hourCycle: 'h23' });
	const ago = (t) => {
		const s = (Date.now() - new Date(t)) / 1000;
		if (s < 90) return 'just now';
		if (s < 3600) return `${Math.round(s / 60)} min ago`;
		if (s < 86400) return `${Math.round(s / 3600)} h ago`;
		if (s < 172800) return 'yesterday';
		if (s < 7 * 86400) return `${Math.round(s / 86400)} days ago`;
		return fmt(t, { day: 'numeric', month: 'short' });
	};
	function target(c) {
		if (c.kind === 'email') return (c.to ?? []).join(', ');
		if (c.kind === 'telegram') return `chat ${c.chat_id}`;
		return c.url;
	}
	function rows(c) {
		switch (c.kind) {
			case 'email': return [['Relay', `${c.smtp_host}:${c.smtp_port} · ${c.security === 'starttls' ? 'STARTTLS' : c.security === 'tls' ? 'TLS' : 'no encryption'}`], ['From', c.from], ['Login', c.username || 'none']];
			case 'ntfy': return [['Priority', 'Critical 5 · Warning 3 · Info 2'], ['Auth', c.token ? `Access token ${c.token}` : 'none (public topic)']];
			case 'telegram': return [['Bot token', c.bot_token], ['Silent', 'Info sent without sound']];
			case 'gotify': return [['App token', c.token], ['Priority', 'Critical 8 · Warning 5 · Info 2']];
		}
		return [];
	}
	const lvlClass = { critical: 'err', warning: 'warn', info: 'info' };
	const lvlName = { critical: 'Critical', warning: 'Warning', info: 'Info' };
	const dot = (a) => (a.state === 'resolved' ? 'ok' : a.event === 'test' ? 'info' : lvlClass[a.level]);
	// Each message (opened, test, resolved) with its own result per channel,
	// like pkr alerts.
	const STATUS = { sent: '✓', failed: 'failed', held: 'waiting for the end of quiet hours', muted: 'muted (paused)' };
	function sentLine(a) {
		const parts = [];
		for (const what of ['opened', 'test', 'resolved']) {
			const by = {};
			for (const d of a.deliveries ?? []) if ((d.what ?? 'opened') === what) by[d.channel] = d;
			const ds = Object.values(by);
			if (ds.length) parts.push((what === 'resolved' ? 'Resolved: ' : '') + ds.map((d) => `${NAMES[d.channel]} ${STATUS[d.status]}`).join(', '));
		}
		return parts.length ? parts.join(' · ') : 'not sent: no channel for this event';
	}

	const free = $derived(ov ? ov.kinds.filter((k) => !ov.channels.some((c) => c.kind === k)) : []);
	const paused = $derived(!!ov?.paused_until);

	// Channels and routing columns always in the same order.
	function sorted(o) {
		o.channels.sort((a, b) => ORDER.indexOf(a.kind) - ORDER.indexOf(b.kind));
		return o;
	}
	async function act(fn, ok = '') {
		note = '';
		try { const r = await fn(); if (r?.channels) ov = sorted(r); else await load(); note = ok; } catch (e) { note = e.message; }
	}
	const toggle = (c) => act(() => api.enableChannel(c.kind, !c.enabled));
	const pause = () => act(() => api.pauseNotify(paused ? 0 : 60));
	async function test(c) {
		tests[c.kind] = 'sending';
		try {
			const a = await api.testChannel(c.kind);
			const d = a.deliveries?.[0];
			tests[c.kind] = d?.status === 'sent' ? 'sent' : `failed: ${d?.error ?? 'unknown error'}`;
		} catch (e) { tests[c.kind] = `failed: ${e.message}`; }
		await load();
	}
	// Routing edits (#236): each click changes the event's draft at once (what
	// the row shows), and one request at a time per event sends the latest
	// draft, so two quick clicks never send lists built from the old row.
	let drafts = $state({}), sending = {};
	const ruleOf = (r) => drafts[r.event] ?? { level: r.level, channels: r.channels };
	function setDraft(r, d) {
		drafts[r.event] = d;
		pushRule(r.event);
	}
	async function pushRule(event) {
		if (sending[event]) { sending[event] = 'again'; return; }
		sending[event] = 'busy';
		note = '';
		try {
			for (;;) {
				const d = $state.snapshot(drafts[event]);
				const o = await api.setRule({ event, level: d.level, channels: d.channels });
				if (sending[event] !== 'again') { ov = sorted(o); break; }
				sending[event] = 'busy';
			}
			delete drafts[event];
		} catch (e) { note = e.message; delete drafts[event]; await load(); }
		delete sending[event];
	}
	function flipRoute(r, kind) {
		const d = ruleOf(r);
		setDraft(r, { level: d.level, channels: d.channels.includes(kind) ? d.channels.filter((k) => k !== kind) : [...d.channels, kind] });
	}
	const setLevel = (r, level) => setDraft(r, { level, channels: ruleOf(r).channels });

	function openEdit(kind) {
		const c = ov.channels.find((x) => x.kind === kind);
		edit = c ? { ...c, to: (c.to ?? []).join(', ') } : { kind, enabled: true, security: 'starttls', smtp_port: 587, to: '' };
		editErr = '';
	}
	// The port follows the security choice while it's still the old default.
	const PORTS = { starttls: 587, tls: 465, none: 25 };
	function setSecurity(sec) {
		if (parseInt(edit.smtp_port) === PORTS[edit.security]) edit.smtp_port = PORTS[sec];
		if (sec === 'none') edit.password = '';
		edit.security = sec;
	}
	async function saveEdit(e) {
		const added = !ov.channels.some((c) => c.kind === edit.kind);
		const from = show; // the panel this save belongs to (#234)
		e.preventDefault();
		saving = true; editErr = '';
		const c = { ...$state.snapshot(edit) };
		// on or off is Turn on / Turn off's: Save keeps the channel's saved
		// state (the draft's copy may be from before a toggle, #233)
		const saved = ov.channels.find((x) => x.kind === c.kind);
		if (saved) c.enabled = saved.enabled;
		if (c.kind === 'email') {
			c.to = String(c.to).split(',').map((s) => s.trim()).filter(Boolean);
			c.smtp_port = Number(c.smtp_port) || 0;
		} else {
			// the form keeps "to" as text for every channel; only email has
			// addresses, and the API wants a list (sending "" broke Gotify,
			// ntfy and Telegram)
			delete c.to;
			delete c.smtp_port;
		}
		try {
			ov = sorted(await api.saveChannel(c));
			note = `${NAMES[c.kind]} saved. Press Send test to check it.`;
			// moved on meanwhile: only the shared data changes
			if (show === from) { if (added) choose('ch:' + c.kind); else openEdit(c.kind); }
		} catch (err) { if (show === from) editErr = err.message; else note = `${NAMES[c.kind]}: ${err.message}`; }
		saving = false;
	}
	async function removeChannel() {
		const kind = curChan?.kind ?? edit.kind, from = show; // the channel on screen (#234)
		saving = true;
		try {
			ov = sorted(await api.removeChannel(kind));
			note = `${NAMES[kind]} removed, with its saved password or token.`;
			if (show === from) choose('');
		} catch (err) { if (show === from) editErr = err.message; else note = `${NAMES[kind]}: ${err.message}`; }
		saving = false;
	}
	async function saveQuiet(e) {
		e.preventDefault();
		await act(() => api.setQuiet($state.snapshot(quietEdit)), 'Quiet hours saved.');
		if (!note || note === 'Quiet hours saved.') quietEdit = { ...ov.quiet };
	}
	// The heartbeat: its form (beat: the address typed, null when it isn't
	// open) and what a call made now said
	let beat = $state(null), beatSaid = $state(null), beatBusy = $state('');
	const hb = $derived(ov?.heartbeat);
	const beatForm = $derived(!!hb && (!hb.on || beat !== null));
	async function callNow() {
		beatBusy = 'call'; beatSaid = null;
		try {
			const b = await api.testHeartbeat(beatForm ? beat ?? '' : '');
			beatSaid = b.ok ? ['info', `The call got through: ${ANSWERED(b)}.`] : ['err', `The call didn't get through: ${b.error}.`];
			if (!beatForm) await load();
		} catch (e) { beatSaid = ['err', e.message]; }
		beatBusy = '';
	}
	async function saveBeat(e) {
		e.preventDefault();
		beatBusy = 'save'; beatSaid = null;
		try { ov = sorted(await api.setHeartbeat(beat ?? '')); beat = null; note = 'Heartbeat saved. The first call is made within a minute.'; } catch (err) { beatSaid = ['err', err.message]; }
		beatBusy = '';
	}
	async function beatOff() {
		beatBusy = 'off'; beatSaid = null;
		try { ov = sorted(await api.heartbeatOff()); beat = null; note = 'Heartbeat off: its address was removed.'; } catch (e) { beatSaid = ['err', e.message]; }
		beatBusy = '';
	}
	const moment = (t) => {
		const day = (d) => fmt(d, { year: 'numeric', month: 'short', day: 'numeric' });
		const hms = fmt(t, { hour: '2-digit', minute: '2-digit', second: '2-digit', hourCycle: 'h23' });
		return day(t) === day(Date.now()) ? `Today ${hms}` : `${fmt(t, { month: 'short', day: 'numeric' })} ${hms}`;
	};
	const beatAlert = $derived((ov?.open ?? []).find((a) => a.event === 'heartbeat_failed'));

	// Show older pages back 200 at a time, as far as the history goes (#241)
	let allDone = $state(false);
	async function viewAll(e) {
		e.preventDefault();
		const page = async (before) => (await api.alerts(200, before).catch(() => ({ alerts: [] }))).alerts;
		if (!showAll) { allAlerts = await page(0); allDone = allAlerts.length < 200; showAll = true; return; }
		if (allDone) { showAll = false; allAlerts = null; return; }
		const more = await page(allAlerts.at(-1)?.id ?? 0);
		allAlerts = [...allAlerts, ...more];
		allDone = more.length < 200;
	}
	const history = $derived(showAll ? allAlerts ?? [] : (ov?.history ?? []).slice(0, 20));

	// ---- the list ------------------------------------------------------------
	// a channel's newest delivery, from the recent alerts
	function lastDelivery(kind) {
		if (ov?.channel_last) return ov.channel_last[kind] ?? null;
		let best = null;
		for (const a of ov?.history ?? []) for (const d of a.deliveries ?? []) if (d.channel === kind && d.at && (!best || d.at > best.at)) best = d;
		return best;
	}
	const ruleName = (event) => ov?.rules.find((r) => r.event === event)?.name ?? event;
	const items = $derived.by(() => {
		if (!ov) return [];
		const r = [];
		for (const a of ov.open ?? []) r.push({ id: 'alert:' + a.id, g: 'Open alerts', name: a.title, kind: lvlName[a.level] ?? a.level, line: [a.detail, ago(a.opened)].filter(Boolean).join(' · '), st: ['Open', a.level === 'critical' ? 'err' : 'warn'], find: `${a.title} ${a.detail ?? ''} ${a.event}` });
		for (const c of ov.channels) {
			const d = lastDelivery(c.kind);
			const failing = c.enabled && d?.status === 'failed';
			r.push({ id: 'ch:' + c.kind, g: 'Channels', name: NAMES[c.kind], kind: KINDS[c.kind], line: [target(c), !c.enabled ? 'off' : d ? (d.status === 'failed' ? `last delivery failed ${ago(d.at)}` : `last sent ${ago(d.at)}`) : 'nothing sent yet'].filter(Boolean).join(' · '), st: !c.enabled ? ['Off', 'idle'] : failing ? ['Failing', 'warn'] : ['On', 'ok'], why: failing ? `The last delivery failed: ${d.error}` : '', find: `${c.kind} ${target(c)}` });
		}
		const used = ov.channels.filter((c) => ov.rules.some((x) => x.channels.includes(c.kind))).map((c) => NAMES[c.kind]);
		if (ov.heartbeat) r.push({ id: 'heartbeat', g: SILENT, name: 'Heartbeat', kind: ov.heartbeat.on ? 'Every 5 minutes' : 'Off', ...beatRow(ov.heartbeat, hm), why: ov.heartbeat.last?.error ? `No answer: ${ov.heartbeat.last.error}` : '', find: 'heartbeat silent healthchecks uptime kuma' });
		r.push({ id: 'rules', g: 'Rules', name: 'Where alerts go', kind: `${ov.rules.length} events`, line: ov.channels.length ? (used.length ? `To ${used.join(' and ')}` : 'No event goes anywhere yet') : 'Add a channel first', st: ov.channels.length && !used.length ? ['Nothing sent', 'warn'] : ['Set', 'ok'], find: ov.rules.map((x) => x.name).join(' ') });
		r.push({ id: 'quiet', g: 'Rules', name: 'Quiet hours', kind: 'Every day', line: ov.quiet.enabled ? `${ov.quiet.start}–${ov.quiet.end} · Critical always sends${ov.quiet_now ? ' · now' : ''}` : 'Off: every alert sends right away', st: ov.quiet.enabled ? ['On', 'ok'] : ['Off', 'idle'], find: 'quiet hours' });
		r.push({ id: 'history', g: 'History', name: 'Alert history', kind: 'A year', line: `${ov.stats.sent_week} sent this week · ${ov.stats.failed_week} failed${ov.history[0] ? ' · last ' + ago(ov.history[0].opened) : ''}`, st: ['', 'ok'], find: 'history' });
		return r;
	});
	const attention = (r) => r.st[1] === 'err' || r.st[1] === 'warn';
	const SILENT = 'If this NAS goes silent';
	const GROUPS = ['Open alerts', 'Channels', SILENT, 'Rules', 'History'];
	const FILTERS = [['all', 'All', () => true], ...GROUPS.filter((g) => g !== SILENT).map((g) => [g, g, (r) => r.g === g]), ['attention', 'Needs attention', attention]];
	const shown = $derived.by(() => {
		const f = FILTERS.find(([k]) => k === filter)?.[2] ?? (() => true);
		const words = q.trim().toLowerCase();
		return items.filter((r) => f(r) && (!words || `${r.name} ${r.kind} ${r.line} ${r.find}`.toLowerCase().includes(words)));
	});
	async function choose(id) {
		show = id === show && id !== 'add' ? '' : id;
		editErr = ''; tests = {}; beat = null; beatSaid = null;
		if (show.startsWith('ch:') || show.startsWith('new:')) openEdit(show.split(':')[1]);
		else edit = null;
		if (show === 'quiet' && ov) quietEdit = { ...ov.quiet };
		const u = new URL(location.href);
		if (show && show !== 'add' && !show.startsWith('new:')) u.searchParams.set('show', show); else u.searchParams.delete('show');
		globalThis.history.replaceState(globalThis.history.state, '', u);
		if (show && matchMedia('(max-width: 760px)').matches) { await tick(); detailEl?.scrollIntoView({ behavior: 'smooth', block: 'start' }); }
	}
	// a link with ?show= opens that item once the page knows it
	$effect(() => { if (ov && show && !edit && (show.startsWith('ch:') || show.startsWith('new:'))) openEdit(show.split(':')[1]); });
	$effect(() => { if (ov && show === 'quiet' && !quietEdit) quietEdit = { ...ov.quiet }; });
	const curAlert = $derived(show.startsWith('alert:') ? (ov?.open ?? []).find((a) => 'alert:' + a.id === show) ?? (ov?.history ?? []).find((a) => 'alert:' + a.id === show) : null);
	const curChan = $derived(show.startsWith('ch:') ? ov?.channels.find((c) => 'ch:' + c.kind === show) : null);
	async function dismiss(a) {
		await act(() => api.dismissAlert(a.id), endsAtOnce(a) ? `Dismissed: ${a.title}. It has ended; a new line in the log opens a new one.` : `Dismissed: ${a.title}. It stays open until it clears; if it starts again, it shows again.`);
		choose('');
	}
	const linkText = (l) => (l.includes('/jobs') ? 'Open the job' : l.includes('/storage/disk') ? 'Open the disk' : l.includes('/sync') ? 'Open on Sync jobs' : l.includes('/backups') ? 'Open on Backups' : l.includes('/storage') ? 'Open on Storage' : l.includes('/system') ? 'Open on System' : l.includes('/network') ? 'Open on Network' : l.includes('show=heartbeat') ? 'Open the heartbeat' : 'Open');
	const at = (t) => fmt(t, { weekday: 'short', day: 'numeric', month: 'short', hour: '2-digit', minute: '2-digit', second: '2-digit', hourCycle: 'h23' });
	const linkPath = (l) => { try { const u = new URL(l); return u.pathname + u.search + u.hash; } catch { return l; } };
</script>

<div class="page">
	<header class="row" style="align-items: flex-end">
		<div style="flex: 1 1 280px; min-width: 0">
			<h1>Notifications</h1>
			<p class="muted small" style="margin: 6px 0 0">Where alerts go, which events send them, and what has been sent.</p>
		</div>
		<button class="btn" aria-pressed={paused} onclick={pause}>{paused ? 'Resume now' : 'Pause for 1 hour'}</button>
		<button class="primary" disabled={!free.length} aria-expanded={show === 'add'} onclick={() => choose('add')}>Add channel…</button>
	</header>

	{#if error}<div class="banner err" role="alert">Can't reach packratd: {error}</div>{/if}
	{#if paused}<div class="banner warn" role="status"><span style="flex: 1">All notifications are paused until {hm(ov.paused_until)}. Critical alerts still go out on every channel.</span><button class="btn" onclick={pause}>Resume now</button></div>{/if}
	{#if note}<p class="note {/saved|removed|resumed|dismissed|paused/i.test(note) ? 'info' : 'err'}" role="status">{note}</p>{/if}

	{#if ov}
		<div class="row toolbar">
			<div class="chips" role="group" aria-label="Show">
				{#each FILTERS as [k, l, f] (k)}
					<button aria-pressed={filter === k} onclick={() => (filter = k)}>{l} <span class="cnt">{items.filter(f).length}</span></button>
				{/each}
			</div>
			<input class="find spacer" type="search" bind:value={q} placeholder="Find an alert, event or channel" aria-label="Find" />
		</div>

		<div class="split">
			<section class="card list" aria-label="Notifications">
				{#each GROUPS as g (g)}
					{@const rs = shown.filter((r) => r.g === g)}
					{#if rs.length}
						<h2 class="grp">{g}</h2>
						{#each rs as r (r.id)}
							<button class="item" aria-pressed={show === r.id} onclick={() => choose(r.id)}>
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
				{#if !ov.channels.length}<p class="small muted" style="margin: 4px 12px 10px">No channel yet: <strong>Add channel…</strong>. ntfy is the quickest: install the ntfy app on your phone, pick a topic name, and use <span class="mono">https://ntfy.sh/&lt;topic&gt;</span>.</p>{/if}
			</section>

			<div class="side" bind:this={detailEl}>
				{#if show === 'add'}
					<section class="card stack pad" aria-labelledby="add-h">
						<h2 id="add-h">Add a channel</h2>
						<div class="kinds">
							{#each free as k (k)}<button onclick={() => choose('new:' + k)}><strong>{NAMES[k]}</strong><span class="small">{ABOUT[k]}</span></button>{/each}
						</div>
						<p class="small muted" style="margin: 0">{ov.channels.length ? `${ov.channels.map((c) => NAMES[c.kind]).join(' and ')} ${ov.channels.length === 1 ? 'is' : 'are'} set up already: pick ${ov.channels.length === 1 ? 'it' : 'them'} on the left to change ${ov.channels.length === 1 ? 'it' : 'them'}.` : ''} Discord and Apprise (for anything else) come later.</p>
						<div><button class="btn" onclick={() => choose('')}>Cancel</button></div>
					</section>
				{:else if (curChan || show.startsWith('new:')) && edit}
					{@const isNew = !curChan}
					<form class="card stack pad" aria-labelledby="ch-h" onsubmit={saveEdit}>
						<div class="dhead">
							<div><div class="kind">{isNew ? 'Add a channel · ' : ''}{KINDS[edit.kind]}</div><h2 id="ch-h">{NAMES[edit.kind]}</h2></div>
							{#if curChan}<span class="pill {curChan.enabled ? (lastDelivery(curChan.kind)?.status === 'failed' ? 'warn' : 'ok') : 'idle'}">{curChan.enabled ? (lastDelivery(curChan.kind)?.status === 'failed' ? 'Failing' : 'On') : 'Off'}</span>{/if}
						</div>
						<p class="lead">{ABOUT[edit.kind]}{curChan && !curChan.enabled ? ' Off: its settings stay, and every rule that uses it waits.' : ''}</p>
						{#if curChan}
							{@const d = lastDelivery(curChan.kind)}
							<dl class="kv">
								<dt>Sends to</dt><dd class="mono">{target(curChan)}</dd>
								{#each rows(curChan) as [k, v] (k)}<dt>{k}</dt><dd>{v}</dd>{/each}
								<dt>Last delivery</dt><dd>{d ? `${ago(d.at)} · ${d.status === 'failed' ? 'failed' : 'sent'}` : 'nothing sent yet'}</dd>
							</dl>
							{#if d?.status === 'failed'}<p class="note warn">The last delivery failed: {d.error}</p>{/if}
							{#if tests[curChan.kind]?.startsWith('failed')}<p class="note err" style="overflow-wrap: anywhere">Test {tests[curChan.kind]}</p>{/if}
						{/if}
			{#if edit.kind === 'email'}
							<div class="grid2">
								<label>SMTP server<input bind:value={edit.smtp_host} placeholder="smtp.example.net" autocomplete="off" /></label>
								<label>Port<input bind:value={edit.smtp_port} inputmode="numeric" /></label>
							</div>
							<label>Security
								<select value={edit.security} onchange={(e) => setSecurity(e.currentTarget.value)}>
									<option value="starttls">STARTTLS (port 587)</option>
									<option value="tls">TLS (port 465)</option>
									<option value="none">None (local relay only; no password)</option>
								</select>
							</label>
							<div class="grid2">
								<label>User name (empty: no login)<input bind:value={edit.username} autocomplete="off" /></label>
								<label>Password<input type="password" bind:value={edit.password} placeholder={edit.security === 'none' ? 'not used' : 'none'} disabled={edit.security === 'none'} autocomplete="new-password" /></label>
							</div>
							<label>From<input bind:value={edit.from} placeholder="NAS &lt;nas@example.net&gt;" /></label>
							<label>Send to (comma-separated)<input bind:value={edit.to} placeholder="you@example.net" /></label>
						{:else if edit.kind === 'ntfy'}
							<label>Server and topic<input bind:value={edit.url} placeholder="https://ntfy.sh/my-nas-alerts" /></label>
							<label>Access token (only for a protected topic)<input type="password" bind:value={edit.token} autocomplete="new-password" /></label>
							<p class="small muted">Pick a long, hard-to-guess topic on ntfy.sh, or use your own ntfy server. Subscribe to it in the ntfy app on your phone.</p>
						{:else if edit.kind === 'telegram'}
							<label>Bot token (from @BotFather)<input type="password" bind:value={edit.bot_token} placeholder="123456:ABC…" autocomplete="new-password" /></label>
							<label>Chat ID<input bind:value={edit.chat_id} placeholder="-1001234567890" inputmode="numeric" /></label>
							<p class="small muted">Create a bot with @BotFather, send it a message (or add it to a group), then find the chat ID with @userinfobot or the bot API's getUpdates.</p>
						{:else if edit.kind === 'gotify'}
							<label>Server<input bind:value={edit.url} placeholder="https://gotify.home.arpa" /></label>
							<label>Application token<input type="password" bind:value={edit.token} autocomplete="new-password" /></label>
						{/if}
						<p class="small muted">Passwords and tokens are kept in <span class="mono">/etc/packrat/notifications.toml</span> (only root can read it) and never shown again: leave them as they are to keep them, or empty a field to remove it.</p>
						{#if editErr}<p class="note err">{editErr}</p>{/if}
						<div class="row" style="gap: 8px">
							{#if curChan}
								<button type="button" class="btn danger" disabled={saving} onclick={removeChannel}>Remove…</button>
								<span class="spacer"></span>
								<button type="button" class="btn" onclick={() => toggle(curChan)}>{curChan.enabled ? 'Turn off' : 'Turn on'}</button>
								<button type="button" class="btn" class:ok={tests[curChan.kind] === 'sent'} disabled={!curChan.enabled || tests[curChan.kind] === 'sending'} onclick={() => test(curChan)}>{tests[curChan.kind] === 'sent' ? 'Sent ✓' : tests[curChan.kind] === 'sending' ? 'Sending…' : 'Send test'}</button>
							{:else}
								<span class="spacer"></span>
								<button type="button" class="btn" onclick={() => choose('')}>Cancel</button>
							{/if}
							<button type="submit" class="primary" disabled={saving}>{saving ? 'Saving…' : isNew ? 'Add the channel' : 'Save'}</button>
						</div>
					</form>
				{:else if curAlert}
					{@const a = curAlert}
					<section class="card stack pad" aria-labelledby="al-h">
						<div class="dhead">
							<div><div class="kind">{lvlName[a.level] ?? a.level} · {ruleName(a.event)}</div><h2 id="al-h">{a.title}</h2></div>
							<span class="pill {a.state === 'open' ? lvlClass[a.level] : 'ok'}">{a.state === 'open' ? (a.dismissed ? 'Open · dismissed' : 'Open') : a.state === 'resolved' ? 'Resolved' : 'Sent'}</span>
						</div>
						<p class="lead">{LEAD[a.event] ? LEAD[a.event] + (a.state === 'open' && endsAtOnce(a) ? ' This alert ends after 24 hours without a new one.' : '') : a.state === 'open' ? 'It closes by itself when its condition clears, and each channel gets a "Resolved" message.' : ''}</p>
						{#if a.log?.hidden}<p class="note info">This link is watch only, so the log's lines stay on {linked?.name ?? 'that system'}.</p>{/if}
						<dl class="kv">
							{#each a.log?.facts ?? [] as f (f.name)}<dt>{f.name}</dt><dd>{f.value}</dd>{/each}
							{#if a.log}
								<dt>First</dt><dd>{at(a.log.first)}</dd>
								<dt>Latest</dt><dd>{at(a.log.latest)} · {a.log.count} in the log</dd>
							{/if}
							<dt>Opened</dt><dd>{fmt(a.opened, { weekday: 'short', day: 'numeric', month: 'short', hour: '2-digit', minute: '2-digit', hourCycle: 'h23' })} ({ago(a.opened)})</dd>
							{#if a.resolved}<dt>Resolved</dt><dd>{ago(a.resolved)}</dd>{/if}
							<dt>Sent</dt><dd>{sentLine(a)}</dd>
							{#if a.dismissed}<dt>Dismissed</dt><dd>{ago(a.dismissed)}{a.dismissed_by ? ` by ${a.dismissed_by}` : ''}</dd>{/if}
						</dl>
						{#if a.detail && (!a.log || a.event === 'log_service' || a.event === 'log_memory')}<p class="note warn" style="overflow-wrap: anywhere">{a.detail}</p>{/if}
						{#if a.log?.lines?.length}
							<div class="stack" style="gap: 6px">
								<div class="row" style="gap: 8px"><h3 class="loghead">From the system's log</h3><span class="small muted">{a.event === 'log_service' ? 'its last lines' : a.log.dropped ? 'the first and the latest lines' : ''}</span></div>
								<!-- svelte-ignore a11y_no_noninteractive_tabindex (a long line scrolls: the keyboard must reach it) -->
								<pre class="mono loglines" tabindex="0" role="region" aria-label="Lines from the system's log">{logRows(a.log, (t) => fmt(t, { hour: '2-digit', minute: '2-digit', second: '2-digit', hourCycle: 'h23' })).join('\n')}</pre>
							</div>
						{/if}
						{#each (a.deliveries ?? []).filter((d) => d.error) as d, i (i)}<p class="note err">{NAMES[d.channel]}: {d.error}</p>{/each}
						<div class="row" style="gap: 8px">
							<span class="mono small muted">pkr alerts{a.state === 'open' && !a.dismissed ? ` · pkr alerts dismiss ${a.id}` : ''}</span>
							<span class="spacer"></span>
							{#if a.state === 'open' && !a.dismissed}<button class="btn" onclick={() => dismiss(a)}>Dismiss</button>{/if}
							{#if a.log?.lines?.length}<a class={a.link?.includes('/system/logs') ? 'primary' : 'btn'} href={around(a.log.lines[a.log.lines.length - 1])}>Open the log</a>{/if}
							{#if a.link && !(a.log && a.link.includes('/system/logs'))}<a class="primary" href={linkPath(a.link)} onclick={(e) => { if (a.event === 'heartbeat_failed') { e.preventDefault(); choose('heartbeat'); } }}>{linkText(a.link)}</a>{/if}
						</div>
					</section>
				{:else if show === 'heartbeat' && hb}
					{@const st = beatState(hb)}
					<form class="card stack pad" aria-labelledby="hb-h" onsubmit={saveBeat}>
						<div class="dhead">
							<div><div class="kind">{SILENT}</div><h2 id="hb-h">Heartbeat</h2></div>
							<span class="pill {beatRow(hb, hm).st[1]}">{beatRow(hb, hm).st[0]}</span>
						</div>
						<p class="lead">{hb.on ? 'Packrat calls this address every 5 minutes, while it runs and its alert check works. The service behind it tells you when the calls stop.' : 'When this NAS loses power or its connection, its own alerts can’t get out. With a heartbeat, Packrat calls a web address every 5 minutes, and the service behind it tells you when the calls stop.'}</p>
						{#if st === 'failing'}<p class="note warn" role="status">No call has got through since {hm(hb.failing ?? hb.last.at)}: {hb.last.error}. The service will report this NAS as down, although it’s running. Check the internet connection, or the service itself. Packrat keeps trying.</p>{/if}
						{#if st === 'stalled'}<p class="note warn" role="status">Packrat makes no calls now, because its alert check doesn’t finish. The service will report this NAS as down. <a href="/system/logs?level=all&service=packratd">Packrat’s log</a> may say why.</p>{/if}
						{#if hb.on}
							<dl class="kv">
								<dt>Address</dt><dd class="mono">{hb.address}</dd>
								{#if hb.last?.ok}
									<dt>Last call</dt><dd>{moment(hb.last.at)} · {ANSWERED(hb.last)}</dd>
								{:else if hb.last}
									<dt>Last answer</dt><dd>{hb.answered ? moment(hb.answered) : 'none yet'}</dd>
									<dt>Last try</dt><dd>{moment(hb.last.at)} · {hb.last.error}</dd>
								{:else}
									<dt>Last call</dt><dd>none yet: the first is made within a minute</dd>
								{/if}
								{#if beatAlert}<dt>Alert</dt><dd>{lvlName[beatAlert.level]}, {hm(beatAlert.opened)} · {sentLine(beatAlert)}</dd>{/if}
								{#if hb.next && st === 'ok'}<dt>Next</dt><dd>{hm(hb.next)}</dd>{/if}
							</dl>
						{/if}
						{#if beatForm}
							<label>{hb.on ? 'The new address to call' : 'The address to call'}
								<input class="mono" value={beat ?? ''} oninput={(e) => { beat = e.currentTarget.value; beatSaid = null; }} placeholder="https://hc-ping.com/…" autocomplete="off" autocapitalize="off" spellcheck="false" inputmode="url" aria-describedby="hb-from" />
								<span id="hb-from" class="small muted" style="font-weight: 400; line-height: 1.5">From a check in Healthchecks, or a Push monitor in Uptime Kuma. It’s kept like a password: only its end is shown later.</span>
							</label>
							<p class="note info">The service gets the call and nothing else: no name, no state, no alerts. It does see this NAS’s public address. There, set the period to 5 minutes and the grace time to at least 15, so a restart doesn’t raise an alarm. If it runs at home, put it on another machine.</p>
						{/if}
						{#if beatSaid}<p class="note {beatSaid[0]}" role={beatSaid[0] === 'err' ? 'alert' : 'status'} style="overflow-wrap: anywhere">{beatSaid[1]}</p>{/if}
						<div class="row" style="gap: 8px">
							<span class="mono small muted">pkr notify heartbeat{hb.on && !beatForm ? '' : ' set'}</span>
							<span class="spacer"></span>
							{#if beatForm}
								{#if hb.on}<button type="button" class="btn" onclick={() => { beat = null; beatSaid = null; }}>Cancel</button>{/if}
								<button type="button" class="btn" disabled={!beat?.trim() || !!beatBusy} onclick={callNow}>{beatBusy === 'call' ? 'Calling…' : 'Send one now'}</button>
								<button type="submit" class="primary" disabled={!beat?.trim() || !!beatBusy}>{beatBusy === 'save' ? 'Saving…' : hb.on ? 'Save' : 'Turn on'}</button>
							{:else}
								<button type="button" class="btn danger" disabled={!!beatBusy} onclick={beatOff}>Turn off</button>
								<button type="button" class="btn" disabled={!!beatBusy} onclick={() => { beat = ''; beatSaid = null; }}>Change…</button>
								<button type="button" class={st === 'failing' ? 'primary' : 'btn'} disabled={!!beatBusy} onclick={callNow}>{beatBusy === 'call' ? 'Calling…' : 'Send one now'}</button>
							{/if}
						</div>
					</form>
				{:else if show === 'rules'}
					<section class="card stack pad" aria-labelledby="ru-h">
						<div class="dhead"><div><div class="kind">{ov.rules.length} events</div><h2 id="ru-h">Where alerts go</h2></div></div>
						<p class="lead">Each event's level, and the channels it goes to. {ov.quiet.enabled ? `Quiet hours ${ov.quiet.start}–${ov.quiet.end}: Info and Warning wait until morning, Critical always sends.` : 'No quiet hours: every alert sends right away.'}</p>
						{#if !ov.channels.length}<p class="small muted" style="margin: 0">Add a channel to choose where each event goes.</p>{/if}
				<div class="tablewrap">
					<table>
						<thead><tr><th>Event</th><th>Level</th>{#each ov.channels as c (c.kind)}<th style="text-align: center">{NAMES[c.kind]}</th>{/each}</tr></thead>
						<tbody>
							{#each ov.rules as r (r.event)}
								<tr>
									<td>{r.name}{#if r.hint}<div class="small muted">{r.hint}</div>{/if}</td>
									<td>
										<select class="lvl {lvlClass[ruleOf(r).level]}" value={ruleOf(r).level} onchange={(e) => setLevel(r, e.currentTarget.value)} aria-label="{r.name}: level">
											{#each ['critical', 'warning', 'info'] as l (l)}<option value={l}>{lvlName[l]}</option>{/each}
										</select>
									</td>
									{#each ov.channels as c (c.kind)}
										<td style="text-align: center"><input type="checkbox" class="cb" checked={ruleOf(r).channels.includes(c.kind)} onchange={() => flipRoute(r, c.kind)} aria-label="{r.name} via {NAMES[c.kind]}" /></td>
									{/each}
								</tr>
							{/each}
						</tbody>
					</table>
				</div>
					</section>
				{:else if show === 'quiet' && quietEdit}
					<form class="card stack pad" aria-labelledby="qh-h" onsubmit={saveQuiet}>
						<div class="dhead"><div><div class="kind">Every day</div><h2 id="qh-h">Quiet hours</h2></div><span class="pill {ov.quiet.enabled ? 'ok' : 'idle'}">{ov.quiet.enabled ? (ov.quiet_now ? 'Now' : 'On') : 'Off'}</span></div>
						<p class="lead">Warning and Info alerts wait until quiet hours end, then go out together; Critical ones always send.</p>
						<div class="quiet">
							<label class="inl small"><input type="checkbox" bind:checked={quietEdit.enabled} /> Quiet hours</label>
							<label class="inl small">from <input class="mono time" maxlength="5" bind:value={quietEdit.start} disabled={!quietEdit.enabled} aria-label="Quiet hours start, HH:MM" /></label>
							<label class="inl small">to <input class="mono time" maxlength="5" bind:value={quietEdit.end} disabled={!quietEdit.enabled} aria-label="Quiet hours end, HH:MM" /></label>
						</div>
						<div class="row"><span class="mono small muted">pkr notify quiet</span><span class="spacer"></span><button class="primary" type="submit">Save</button></div>
					</form>
				{:else if show === 'history'}
					<section class="card stack pad" aria-labelledby="hi-h">
						<div class="dhead"><div><div class="kind">Kept a year</div><h2 id="hi-h">Alert history</h2></div></div>
						{#if !history.length}<p class="small muted" style="margin: 0">No alerts yet.</p>{/if}
						<div>
							{#each history as a (a.id)}
								<div class="alert">
									<span class="dot {dot(a)}" aria-hidden="true"></span>
									<div style="flex: 1; min-width: 0">
										<div style="font-weight: 500">{a.state === 'resolved' ? 'Resolved: ' : ''}{a.title}{#if a.state === 'open'} <span class="pill {lvlClass[a.level]}">Open</span>{/if}</div>
										{#if a.detail}<div class="small muted" style="margin-top: 2px; overflow-wrap: anywhere">{a.detail}</div>{/if}
										<div class="small" style="margin-top: 2px; color: var({(a.deliveries ?? []).some((d) => d.status === 'failed') ? '--er' : '--mu'})">{sentLine(a)}{#each (a.deliveries ?? []).filter((d) => d.error) as d, i (i)}<br />{NAMES[d.channel]}: {d.error}{/each}</div>
									</div>
									<span class="small muted" style="white-space: nowrap">{ago(a.opened)}</span>
								</div>
							{/each}
						</div>
						<div class="row"><span class="mono small muted">pkr alerts{showAll ? ' --all' : ''}</span><span class="spacer"></span><a href="#all" class="small" onclick={viewAll}>{showAll && allDone ? 'Show recent' : 'Show older'}</a></div>
					</section>
				{:else}
					<section class="card stack pad" aria-labelledby="sum-h">
						<h2 id="sum-h">Alerts</h2>
						<div class="tiles">
							<div><strong>{ov.stats.open}</strong><span class="small muted">Open alerts{ov.stats.dismissed ? ` · ${ov.stats.dismissed} dismissed` : ''}</span></div>
							<div><strong>{ov.channels.filter((c) => c.enabled).length} of {ov.channels.length}</strong><span class="small muted">Channels on</span></div>
							<div><strong>{ov.stats.sent_week}</strong><span class="small muted">Sent this week · {ov.stats.failed_week} failed</span></div>
							<div><strong>{ov.quiet.enabled ? `${ov.quiet.start}–${ov.quiet.end}` : 'Off'}</strong><span class="small muted">Quiet hours</span></div>
						</div>
						{#if items.some(attention)}
							<div>
								<h3>Needs attention</h3>
								{#each items.filter(attention) as r (r.id)}
									<div class="line"><span class="pill {r.st[1]}">{r.st[0]}</span><button class="linkish" onclick={() => choose(r.id)}>{r.name}</button><span class="small" style="color: var(--t2)">{r.why || r.line}</span></div>
								{/each}
							</div>
						{/if}
						<div>
							<h3>Recent alerts <span class="small muted" style="font-weight: 400">· times in {tz}</span></h3>
							{#each (ov.history ?? []).slice(0, 5) as a (a.id)}
								<div class="line"><span class="when mono small">{fmt(a.opened, { weekday: 'short', hour: '2-digit', minute: '2-digit', hourCycle: 'h23' })}</span><span>{a.state === 'resolved' ? 'Resolved: ' : ''}{a.title}</span><span class="small muted spacer">{sentLine(a)}</span></div>
							{:else}
								<p class="small muted" style="margin: 0">No alerts yet.</p>
							{/each}
						</div>
						{#if ov.channels.length}
							<div>
								<h3>Channels</h3>
								{#each ov.channels as c (c.kind)}
									{@const d = lastDelivery(c.kind)}
									<div class="line"><span class="when">{NAMES[c.kind]}</span><span class="mono small">{target(c)}</span><span class="small muted spacer">{!c.enabled ? 'off' : d ? (d.status === 'failed' ? `last delivery failed ${ago(d.at)}` : `last sent ${ago(d.at)}`) : 'nothing sent yet'}</span></div>
								{/each}
							</div>
						{/if}
						<p class="small muted" style="margin: 0">Pick something on the left to see it and change it.</p>
					</section>
				{/if}
			</div>
		</div>
	{/if}
</div>

<style>
	.stack { display: flex; flex-direction: column; gap: 16px; }
	.pad { padding: 20px; }
	h2 { font-size: 16px; font-weight: 600; margin: 0; }
	h3 { margin: 0 0 6px; font-size: 14px; font-weight: 600; }
	.lead { margin: 0; font-size: 13px; color: var(--t2); line-height: 1.55; }
	.lead:empty { display: none; }
	/* the list and its details, as on Backups, Jobs and Network */
	.toolbar { gap: 8px; }
	.find { min-height: 36px; width: 260px; max-width: 100%; box-sizing: border-box; padding: 0 10px; border-radius: 8px; border: 1px solid var(--bd); background: var(--sf); color: var(--tx); font: inherit; font-size: 13px; }
	.cnt { opacity: 0.75; }
	.split { display: flex; flex-wrap: wrap; gap: 16px; align-items: flex-start; }
	.list { flex: 1 1 320px; max-width: 400px; min-width: 0; padding: 6px; display: flex; flex-direction: column; }
	.side { flex: 2 1 420px; min-width: 0; display: flex; flex-direction: column; gap: 16px; }
	.grp { margin: 0; padding: 12px 12px 6px; font-size: 12px; font-weight: 600; color: var(--mu); text-transform: uppercase; letter-spacing: 0.04em; }
	.item { display: flex; align-items: center; gap: 12px; width: 100%; min-height: 56px; padding: 10px 12px; border: 0; border-radius: 8px; background: transparent; color: var(--tx); font: inherit; text-align: left; cursor: pointer; }
	.item:hover { background: var(--sb); }
	.item[aria-pressed='true'] { background: var(--as); box-shadow: inset 0 0 0 1px var(--ac); }
	.dot { flex: none; width: 10px; height: 10px; border-radius: 50%; background: var(--pa); }
	.dot.ok { background: var(--ok); } .dot.warn { background: var(--wn); } .dot.err { background: var(--er); } .dot.info { background: var(--ac); }
	.it { flex: 1; min-width: 0; display: flex; flex-direction: column; gap: 3px; }
	.il { display: flex; align-items: center; gap: 8px; min-width: 0; }
	.name { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; min-width: 0; }
	.il .name { font-weight: 500; }
	.kind { margin-left: auto; white-space: nowrap; }
	.tiles { display: grid; grid-template-columns: repeat(auto-fit, minmax(120px, 1fr)); gap: 12px; }
	.tiles div { display: flex; flex-direction: column; gap: 2px; padding: 12px 14px; border-radius: 10px; background: var(--bg); border: 1px solid var(--bd); }
	.tiles strong { font-size: 22px; font-weight: 700; }
	.line { display: flex; flex-wrap: wrap; gap: 6px 12px; align-items: baseline; padding: 8px 0; border-top: 1px solid var(--bd); font-size: 13px; }
	.line .when { min-width: 110px; color: var(--t2); }
	.linkish { padding: 0; border: 0; background: none; color: var(--ac); font: inherit; font-size: 13px; cursor: pointer; text-align: left; }
	.linkish:hover { text-decoration: underline; }
	.kinds { display: grid; grid-template-columns: repeat(auto-fit, minmax(200px, 1fr)); gap: 10px; }
	.kinds button { display: flex; flex-direction: column; gap: 6px; min-height: 44px; padding: 14px; border-radius: 10px; border: 1px solid var(--bd); background: var(--sf); color: var(--tx); font: inherit; text-align: left; cursor: pointer; }
	.kinds button:hover { border-color: var(--ac); background: var(--as); }
	.kinds .small { color: var(--t2); line-height: 1.45; }
	/* panels */
	a.btn, a.primary { display: inline-flex; align-items: center; }
	.loghead { font-size: 13px; font-weight: 600; margin: 0; }
	.loglines { margin: 0; padding: 12px; border: 1px solid var(--bd); border-radius: 8px; background: var(--bg); color: var(--t2); font-size: 12px; line-height: 1.6; overflow-x: auto; white-space: pre; }
	.kv { margin: 0; display: grid; grid-template-columns: auto 1fr; gap: 6px 14px; font-size: 13px; }
	.kv dt { color: var(--mu); }
	.kv dd { margin: 0; color: var(--t2); overflow-wrap: anywhere; }
	form.pad label { display: flex; flex-direction: column; gap: 6px; font-size: 13px; font-weight: 500; }
	form.pad label.inl { flex-direction: row; align-items: center; }
	form.pad input:not([type='checkbox']), form.pad select { min-height: 42px; box-sizing: border-box; padding: 0 12px; border-radius: 8px; border: 1px solid var(--bd); background: var(--sf); color: var(--tx); font: inherit; font-size: 14px; }
	form.pad p { margin: 0; line-height: 1.5; }
	.grid2 { display: grid; grid-template-columns: 2fr 1fr; gap: 12px; }
	.alert { display: flex; gap: 12px; padding: 10px 0; border-top: 1px solid var(--bd); }
	.alert .dot { margin-top: 5px; }
	.cb { width: 18px; height: 18px; accent-color: var(--ac); cursor: pointer; }
	.lvl { min-height: 30px; padding: 0 6px; border-radius: 999px; border: 0; font: inherit; font-size: 12px; font-weight: 500; cursor: pointer; }
	.lvl.err { color: var(--er); background: var(--es); } .lvl.warn { color: var(--wn); background: var(--ws); } .lvl.info { color: var(--at); background: var(--as); }
	.quiet { display: flex; flex-wrap: wrap; align-items: center; gap: 14px; padding: 12px 14px; border-radius: 8px; background: var(--sb); }
	.inl { display: inline-flex; align-items: center; gap: 6px; }
	form.pad .time, .time { width: 72px; min-height: 36px; box-sizing: border-box; padding: 0 8px; border-radius: 8px; border: 1px solid var(--bd); background: var(--sf); color: var(--tx); font-size: 13px; }
	.note { margin: 0; padding: 12px 16px; border-radius: 10px; font-size: 13px; line-height: 1.45; }
	.note.warn { background: var(--ws); color: var(--wn); }
	.note.info { background: var(--as); color: var(--at); }
	.note.err { background: var(--es); color: var(--er); }
	.primary { display: inline-flex; align-items: center; justify-content: center; min-height: 40px; padding: 0 16px; border-radius: 8px; border: 0; background: var(--ac); color: var(--on); font: inherit; font-weight: 600; cursor: pointer; text-decoration: none; }
	.primary:disabled, .btn:disabled { opacity: 0.5; cursor: not-allowed; }
	.btn.ok { border-color: var(--os); background: var(--os); color: var(--ok); }
	.danger { color: var(--er); }
	@media (max-width: 760px) {
		.grid2 { grid-template-columns: 1fr; }
		.list { max-width: none; }
		.find { width: 100%; margin-left: 0; }
	}
</style>
