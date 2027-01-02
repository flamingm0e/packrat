<script>
	// System › Logs (Phase 23; design: system-logs/Main.dc.html and
	// PhoneLogs.dc.html): the system's log, the systemd journal. For admins,
	// and never over a watch-only link.
	import { goto } from '$app/navigation';
	import { page } from '$app/state';
	import { tick, untrack } from 'svelte';
	import { api, logsDownloadURL } from '#lib/api.js';
	import { poll, SLOW_LIMIT } from '#lib/poll.js';
	import { LEVELS, TIMES, around, fresh, fromURL, toCommand, toQuery, toURL } from '#lib/logs.js';
	import Modal from '#lib/Modal.svelte';

	const KEEP = 2000; // lines kept while following
	let lines = $state([]), more = $state(false), note = $state(''), error = $state(''), loading = $state(true), slow = $state(false), older = $state(false);
	let about = $state(null), mode = $state('managing'), follow = $state(false), openId = $state(''), copied = $state('');
	let plan = $state(null), planErr = $state(''), keeping = $state(false), kept = $state(''), down = $state(false), text = $state('');
	let asked = null, typing;
	const f = $derived(fromURL(page.url.searchParams));
	const readOnly = $derived(mode === 'read-only');

	const set = (o) => goto('/system/logs' + toURL({ ...f, line: '', ...o }), { replaceState: true, keepFocus: true, noScroll: true });

	async function load(q) {
		asked?.abort();
		const mine = (asked = new AbortController());
		loading = true; slow = false; error = '';
		const t = setTimeout(() => (slow = true), 300);
		try {
			const r = await api.logs(toQuery(q, Date.now()), mine.signal);
			if (asked !== mine) return;
			lines = r.lines; more = r.more; note = r.note ?? '';
			openId = q.line;
			if (q.line) { await tick(); document.querySelector('.line.on')?.scrollIntoView({ block: 'center' }); }
		} catch (e) {
			if (asked !== mine) return;
			lines = []; more = false; note = '';
			if (e.name !== 'AbortError') error = e.message;
		} finally {
			clearTimeout(t);
			if (asked === mine) { loading = false; slow = false; }
		}
	}
	$effect(() => {
		const q = f;
		untrack(() => { if (text.trim() !== q.search) text = q.search; follow &&= canFollow(q); load(q); });
	});
	$effect(() => () => { asked?.abort(); clearTimeout(typing); });

	async function loadAbout() { try { about = await api.logsAbout(); } catch { /* the lines say what's wrong */ } }
	$effect(() => { untrack(loadAbout); api.authState().then((a) => (mode = a.mode)).catch(() => {}); });

	function typed() {
		clearTimeout(typing);
		typing = setTimeout(() => set({ search: text.trim() }), 400);
	}
	function stop() {
		clearTimeout(typing);
		asked?.abort();
		text = '';
		set({ search: '' });
	}

	// New lines every 2 seconds, from the newest one's moment on.
	const canFollow = (q) => q.time !== 'before' && !(q.time === 'range' && q.until);
	$effect(() => {
		if (!follow) return;
		return poll(async (signal) => {
			const q = f, mine = asked;
			const since = lines[0]?.time;
			try {
				const r = await api.logs({ ...toQuery(q, Date.now()), ...(since ? { since } : {}), limit: 1000 }, signal);
				if (q !== f || asked !== mine || !follow) return;
				error = '';
				// more than fit in one answer: start again from the newest
				if (r.more) { lines = r.lines; more = true; }
				else {
					const all = [...fresh(lines, r.lines), ...lines];
					if (all.length > KEEP) more = true;
					lines = all.slice(0, KEEP);
				}
			} catch (e) { error = e.message; }
		}, () => 2000, () => loading || document.hidden, SLOW_LIMIT);
	});

	async function showOlder() {
		const q = f, mine = asked;
		older = true;
		try {
			const r = await api.logs({ ...toQuery(q, Date.now()), until: lines.at(-1).time, before: lines.at(-1).id, limit: 400 });
			if (q !== f || asked !== mine) return;
			const add = fresh(lines, r.lines);
			lines = [...lines, ...add];
			more = r.more && add.length > 0; // none new: a linked system from before v1.14.3 knows only until
		} catch (e) { error = e.message; } finally { older = false; }
	}

	async function openPlan() {
		planErr = '';
		try { plan = await api.keepLogs(true); } catch (e) { planErr = e.message; }
	}
	async function keep() {
		keeping = true; planErr = '';
		try { kept = (await api.keepLogs(false)).message; plan = null; await loadAbout(); } catch (e) { planErr = e.message; }
		keeping = false;
	}

	const tz = $derived(about?.time_zone || 'UTC');
	const fmt = (t, o) => { try { return new Intl.DateTimeFormat(undefined, { timeZone: tz, ...o }).format(new Date(t)); } catch { return new Intl.DateTimeFormat(undefined, { timeZone: 'UTC', ...o }).format(new Date(t)); } };
	const day = (t) => fmt(t, { month: 'short', day: 'numeric' });
	const clock = (t) => fmt(t, { hour: '2-digit', minute: '2-digit', second: '2-digit', hourCycle: 'h23' });
	const today = $derived(day(Date.now()));
	const when = (t) => (day(t) === today ? '' : day(t) + ' ') + clock(t);
	const LV = { error: ['Error', 'err'], warning: ['Warning', 'warn'], info: ['Info', 'idle'] };
	const nameOf = (s) => (s === 'kernel' ? 'Kernel' : s);
	const services = $derived([...new Set([...(about?.services ?? []), ...(f.service && f.service !== 'kernel' ? [f.service] : [])])].sort());
	const facts = (l) => [['Time', `${day(l.time) === today ? 'Today' : day(l.time)} ${clock(l.time)} · ${tz}`], ['Level', LV[l.level][0]], ['Service', nameOf(l.service)],
		...(l.program ? [['Program', l.program + (l.pid ? ` (process ${l.pid})` : '')]] : []),
		...(l.disk ? [['Disk', [l.disk, l.bay, l.pool ? `pool ${l.pool}` : ''].filter(Boolean).join(' · ')]] : [])];
	async function copy(l) {
		try { await navigator.clipboard.writeText(`${day(l.time)} ${clock(l.time)} ${l.level === 'info' ? '' : LV[l.level][0].toUpperCase() + ' '}${l.service}: ${l.message}`); copied = l.id; setTimeout(() => (copied = ''), 2000); } catch { /* the line is there to select */ }
	}
	const none = $derived(note || `No line matches these filters.${about?.oldest ? ` The oldest line kept is from ${day(about.oldest)}.` : ''}`);
	const searching = $derived(loading && slow && !!f.search);
</script>

<div class="page">
	<header class="row" style="align-items: flex-end">
		<div style="flex: 1 1 280px; min-width: 0">
			<a href="/system" class="small">← System</a>
			<h1>Logs</h1>
			<p class="muted sub">What this system and its services wrote to the journal. Only admins see this.</p>
		</div>
		<div class="row" style="gap: 8px">
			<button class={follow ? 'primary' : 'btn'} aria-pressed={follow} disabled={!canFollow(f)} title={canFollow(f) ? '' : 'These lines have an end: nothing new comes'} onclick={() => (follow = !follow)}>{follow ? 'Pause' : 'Follow'}</button>
			<button class="btn" onclick={() => (down = true)}>Download…</button>
		</div>
	</header>

	{#if kept}<p class="note info" role="status" style="margin: 0">{kept}</p>{/if}
	{#if about && !about.kept}
		<section class="note warn lost" aria-label="Logs are lost at a restart">
			<div>
				<strong>These logs are lost at every restart</strong>
				<span>This system keeps them in memory only, so after a crash there would be nothing left to explain it.{about.volatile ? ` ${about.volatile} says so (Storage=), so Packrat leaves it.` : ''}</span>
			</div>
			{#if !plan && !about.volatile}<button class="btn" onclick={openPlan}>Keep logs across restarts…</button>{/if}
		</section>
	{/if}
	{#if planErr}<p class="note err" role="alert" style="margin: 0">{planErr}</p>{/if}
	{#if plan}
		<section class="card stack" aria-labelledby="keep-h">
			<h2 id="keep-h">Keep logs across restarts: the plan</h2>
			<pre class="code mono">{plan.commands.join('\n')}</pre>
			<p class="muted sub">Nothing restarts. The logs so far are kept too. They take at most a tenth of the system disk, never more than 4 GB, and the oldest go first.</p>
			{#if readOnly}<p class="note info" style="margin: 0">Read-only mode: switch to managing to do this.</p>{/if}
			<div class="row" style="gap: 8px">
				<span class="mono small muted" style="flex: 1 1 160px">pkr logs keep</span>
				<button class="btn" onclick={() => (plan = null)}>Cancel</button>
				<button class="primary" disabled={keeping || readOnly} onclick={keep}>{keeping ? 'Working…' : 'Keep logs'}</button>
			</div>
		</section>
	{/if}

	<section class="filters" aria-label="Filters">
		<div class="levels" role="group" aria-label="Level">
			{#each LEVELS as [k, l] (k)}<button aria-pressed={f.level === k} onclick={() => set({ level: k })}>{l}</button>{/each}
		</div>
		<select aria-label="Service" value={f.service} onchange={(e) => set({ service: e.currentTarget.value })}>
			<option value="">All services</option>
			<option value="kernel">Kernel</option>
			{#each services as s (s)}<option value={s}>{s}</option>{/each}
		</select>
		<select aria-label="Time" value={f.time} onchange={(e) => set({ time: e.currentTarget.value, since: '', until: '' })}>
			{#each TIMES as [k, l] (k)}<option value={k}>{l}</option>{/each}
		</select>
		<input type="search" class="text" aria-label="Find text" placeholder="Find text" maxlength="200" bind:value={text} oninput={typed} />
		{#if f.time === 'range'}
			{#if f.since.endsWith('Z')}
				<span class="small muted">{when(f.since)} to {when(f.until)}</span>
			{:else}
				<label class="small">From <input type="datetime-local" value={f.since} onchange={(e) => set({ since: e.currentTarget.value })} /></label>
				<label class="small">To <input type="datetime-local" value={f.until} onchange={(e) => set({ until: e.currentTarget.value })} /></label>
			{/if}
		{/if}
	</section>

	{#if searching}
		<div class="note info lost" role="status"><div>Searching the logs for “{f.search}”. In a big journal this can take several seconds.</div><button class="btn" onclick={stop}>Stop</button></div>
	{/if}
	{#if error}<div class="banner err" role="alert">{error}</div>{/if}

	<section class="card lines" aria-label="Log lines" aria-busy={loading}>
		<div class="top small muted">
			<span>{loading ? 'Looking…' : lines.length ? `Newest first · times in ${tz}` : 'Nothing found'}</span>
			<span style="margin-left: auto">{#if follow}<span aria-hidden="true">● </span>New lines appear here{:else if about}{about.kept ? `Kept since ${day(about.oldest)}` : 'Kept until the next restart'}{about.size ? ` · ${about.size}` : ''}{/if}</span>
		</div>
		{#each searching ? [] : lines as l (l.id)}
			{@const on = openId === l.id}
			<div class="line" class:on>
				<button class="head" aria-expanded={on} onclick={() => (openId = on ? '' : l.id)}>
					<span class="mono time">{when(l.time)}</span>
					<span class="pill lv {LV[l.level][1]}">{LV[l.level][0]}</span>
					<span class="mono svc">{nameOf(l.service)}</span>
					<span class="mono msg">{l.message}</span>
				</button>
				{#if on}
					<div class="more">
						<dl>{#each facts(l) as [k, v] (k)}<div><dt>{k}</dt><dd>{v}</dd></div>{/each}</dl>
						<div class="row" style="gap: 8px">
							<a class="btn link" href={around(l)}>Lines around it</a>
							<button class="btn" onclick={() => copy(l)}>{copied === l.id ? 'Copied' : 'Copy'}</button>
							{#if l.disk}<a class="btn link" href="/storage/disks/{encodeURIComponent(l.disk)}">Open the disk</a>{/if}
						</div>
					</div>
				{/if}
			</div>
		{/each}
		{#if !loading && !error && !lines.length}<p class="none small muted">{none}</p>{/if}
		{#if more && !searching}<div class="foot"><button class="btn" disabled={older || loading} onclick={showOlder}>{older ? 'Looking…' : 'Show older'}</button></div>{/if}
	</section>
	<p class="muted sub">Logs can hold names, addresses and file names: look through a download before you share it. Same thing from a terminal: <span class="mono" style="color: var(--tx)">{toCommand(f, follow)}</span></p>
</div>

<Modal bind:open={down} labelledby="dl-h">
	<div class="card dialog stack">
		<h2 id="dl-h">Download these lines</h2>
		<p style="margin: 0; line-height: 1.5">A text file with every line these filters match, oldest first: at most the newest 50,000 lines or 20 MB.</p>
		<p class="note warn" style="margin: 0">Logs can hold names, addresses and file names: look through the file before you share it.</p>
		<div class="row" style="gap: 8px; justify-content: flex-end">
			<button class="btn" onclick={() => (down = false)}>Cancel</button>
			<a class="primary link" href={down ? logsDownloadURL(toQuery(f, Date.now())) : '#dl-h'} download onclick={() => (down = false)}>Download</a>
		</div>
	</div>
</Modal>

<style>
	.sub { margin: 6px 0 0; font-size: 13px; line-height: 1.5; overflow-wrap: anywhere; }
	.note { margin: 0; padding: 10px 12px; border-radius: 8px; font-size: 13px; line-height: 1.5; }
	.note.info { background: var(--as); color: var(--at); }
	.note.warn { background: var(--ws); color: var(--wn); }
	.note.err { background: var(--es); color: var(--er); }
	.code { margin: 0; padding: 12px 14px; border-radius: 8px; background: var(--code); color: var(--code-tx); font-size: 12px; line-height: 1.6; white-space: pre-wrap; overflow-wrap: anywhere; }
	.lost { display: flex; flex-wrap: wrap; align-items: center; gap: 10px 16px; }
	.lost > div { flex: 1 1 320px; min-width: 0; }
	.lost strong { display: block; margin-bottom: 2px; }
	.lost.warn span { color: var(--t2); }
	.stack { display: flex; flex-direction: column; gap: 12px; }
	.dialog { width: min(480px, 100%); box-sizing: border-box; background: var(--sf); }
	.btn, .primary { min-height: 44px; }
	.primary { padding: 0 16px; border-radius: 8px; border: 0; background: var(--ac); color: var(--on); font: inherit; font-weight: 600; cursor: pointer; }
	.primary:disabled, .btn:disabled { opacity: .45; cursor: not-allowed; }
	.link { display: inline-flex; align-items: center; text-decoration: none; }
	.btn.link { color: var(--tx); }
	.filters, .levels { display: flex; flex-wrap: wrap; gap: 10px; align-items: center; }
	.levels { gap: 6px; }
	.levels button { min-height: 44px; padding: 0 14px; border-radius: 8px; border: 1px solid var(--bd); background: var(--sf); color: var(--tx); font: inherit; font-weight: 500; cursor: pointer; }
	.levels button[aria-pressed='true'] { border-color: var(--ac); background: var(--as); color: var(--at); font-weight: 600; }
	select, input { min-height: 44px; box-sizing: border-box; padding: 0 12px; border-radius: 8px; border: 1px solid var(--bd); background: var(--sf); color: var(--tx); font: inherit; }
	select { flex: 1 1 150px; min-width: 0; max-width: 230px; }
	.text { flex: 2 1 200px; min-width: 0; }
	.lines { padding: 0; overflow: hidden; }
	.top { display: flex; flex-wrap: wrap; gap: 4px 14px; padding: 12px 16px; }
	.line, .none, .foot { border-top: 1px solid var(--bd); }
	.head { display: flex; align-items: baseline; gap: 14px; width: 100%; min-height: 44px; padding: 11px 16px; border: 0; text-align: left; font: inherit; cursor: pointer; color: var(--tx); background: transparent; }
	.on { background: var(--as); }
	.time { flex: none; font-size: 12px; color: var(--mu); }
	.lv { flex: none; width: 66px; box-sizing: border-box; text-align: center; font-weight: 600; padding: 2px 7px; border-radius: 4px; }
	.svc { flex: none; width: 112px; font-size: 12px; color: var(--t2); overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
	.msg { flex: 1; min-width: 0; font-size: 12px; line-height: 1.5; overflow-wrap: anywhere; white-space: pre-wrap; }
	.more { padding: 4px 16px 16px; display: flex; flex-direction: column; gap: 12px; }
	dl { margin: 0; display: grid; grid-template-columns: repeat(auto-fill, minmax(min(200px, 100%), 1fr)); gap: 10px 24px; font-size: 13px; }
	dt { font-size: 12px; color: var(--mu); }
	dd { margin: 2px 0 0; overflow-wrap: anywhere; }
	.none { margin: 0; padding: 20px 16px; font-size: 13px; }
	.foot { padding: 12px 16px; }
	@media (max-width: 760px) {
		.head { display: grid; grid-template-columns: auto auto minmax(0, 1fr); gap: 6px 10px; }
		.lv { width: auto; }
		.svc { width: auto; }
		.msg { grid-column: 1 / -1; }
	}
</style>
