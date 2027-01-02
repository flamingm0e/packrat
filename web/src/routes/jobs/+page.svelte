<script>
	// Jobs (design: JobsSplit.dc.html, owner 2026-12-09; first Jobs.dc.html,
	// 2026-12-06): everything Packrat runs in the background, by kind. A
	// list on the left (now, then a year of history by day) beside the
	// picked job's details and log, or a summary when none is picked.
	import { page } from '$app/state';
	import { tick } from 'svelte';
	import { api } from '#lib/api.js';
	import { hidden, poll } from '#lib/poll.js';
	import { byDay } from '#lib/jobdays.js';

	let shown = $state(50), v = $state(null), error = $state(''), mode = $state('read-only'), note = $state('');
	let group = $state(page.url.searchParams.get('group') ?? ''), q = $state(''), openLog = $state(0), log = $state(null), confirmForce = $state(false), detailEl = $state(null);

	// only the newest request shows: an answer for the group or search picked
	// before never replaces it (#496)
	let seq = 0;
	async function load(signal) {
		const n = ++seq;
		try {
			const [r, a] = await Promise.all([api.jobs(group, q.trim(), signal), api.authState(signal)]);
			if (n !== seq) return;
			v = { ...r, now: r.now ?? [], next: r.next ?? [], history: r.history ?? [], groups: r.groups ?? [], counts: r.counts ?? {} }; mode = a.mode; error = '';
			const id = openLog, j = id && await api.job(id, signal).catch(() => null);
			if (j && id === openLog) log = j;
		} catch (e) { if (n === seq) error = e.message; }
	}
	// ?job=N opens that job's log (links from other pages)
	$effect(() => {
		const id = +(page.url.searchParams.get('job') ?? 0);
		if (id) { openLog = id; api.job(id).then((j) => (log = j)).catch(() => {}); }
	});
	let first = true; // the refresh below reads the first list
	$effect(() => {
		group; q;
		if (first) { first = false; return; }
		const t = setTimeout(() => load(), q ? 250 : 0);
		return () => clearTimeout(t);
	});
	$effect(() => poll(load, () => (v?.now.length ? 4000 : 30000), hidden));
	$effect(() => {
		const on = (e) => { mode = e.detail; load(); };
		window.addEventListener('packrat:mode', on);
		return () => window.removeEventListener('packrat:mode', on);
	});
	const readOnly = $derived(mode === 'read-only');

	const groupLabel = (g) => v?.groups.find((x) => x[0] === g)?.[1] ?? g;
	const pillOf = (j) => j.state === 'running' ? 'info' : j.state === 'waiting' ? 'warn' : { ok: 'ok', warn: 'warn', error: 'err' }[j.outcome] ?? 'idle';
	const stateLabel = (j) => ({ running: 'Running', waiting: 'Waiting', done: 'Done', failed: 'Failed', canceled: 'Canceled', skipped: 'Skipped' })[j.state];
	const tz = $derived(v?.time_zone || 'UTC');
	const fmt = (d, o) => { try { return new Intl.DateTimeFormat(undefined, { timeZone: tz, ...o }).format(d); } catch { return new Intl.DateTimeFormat(undefined, { timeZone: 'UTC', ...o }).format(d); } };
	const dayKey = (d) => fmt(d, { year: 'numeric', month: '2-digit', day: '2-digit' });
	const hm = (d) => fmt(d, { hour: '2-digit', minute: '2-digit', hourCycle: 'h23' });
	const when = (t) => {
		if (!t) return '–';
		const d = new Date(t), now = new Date();
		const day = dayKey(d) === dayKey(now) ? 'Today' : dayKey(d) === dayKey(new Date(now - 864e5)) ? 'Yesterday' : dayKey(d) === dayKey(new Date(+now + 864e5)) ? 'Tomorrow' : fmt(d, { weekday: 'short', day: 'numeric', month: 'short' });
		return `${day} ${hm(d)}`;
	};
	const who = (by) => (by === 'local' ? 'pkr on the NAS' : by);
	const took = (j) => {
		if (!j.started || !j.finished) return '–';
		const s = Math.max(0, (new Date(j.finished) - new Date(j.started)) / 1000);
		return s < 60 ? `${Math.round(s)} s` : s < 3600 ? `${Math.round(s / 60)} min` : `${Math.floor(s / 3600)} h ${String(Math.round((s % 3600) / 60)).padStart(2, '0')} min`;
	};
	const running = $derived(v ? v.now.filter((j) => j.state === 'running').length : 0);
	const waiting = $derived(v ? v.now.length - running : 0);
	const total = (g) => (g ? v?.counts[g] ?? 0 : Object.values(v?.counts ?? {}).reduce((a, b) => a + b, 0));

	async function cancel(j) {
		note = '';
		try { await api.cancelJob(j.id); await load(); } catch (e) { note = e.message; }
	}
	// pick a job (again: back to the summary); its log comes with it
	async function pick(id) {
		openLog = openLog === id ? 0 : id; confirmForce = false; log = null;
		if (openLog && matchMedia('(max-width: 760px)').matches) { await tick(); detailEl?.scrollIntoView({ behavior: 'smooth', block: 'start' }); }
		if (openLog) log = await api.job(openLog).catch(() => null);
	}
	// the picked job: its row (kind, where it came from) with the full
	// record (log, live progress) over it once loaded
	const cur = $derived.by(() => {
		if (!openLog) return null;
		const row = v?.now.find((j) => j.id === openLog) ?? v?.history.find((j) => j.id === openLog);
		const full = log?.id === openLog ? log : null;
		return row || full ? { ...row, ...Object.fromEntries(Object.entries(full ?? {}).filter(([, x]) => x !== '' && x != null)) } : null;
	});
	const dayOf = (t) => {
		const d = new Date(t), now = new Date();
		return dayKey(d) === dayKey(now) ? 'Today' : dayKey(d) === dayKey(new Date(now - 864e5)) ? 'Yesterday' : fmt(d, { weekday: 'long', day: 'numeric', month: 'long' });
	};
	const days = $derived(byDay(v?.history.slice(0, shown) ?? [], dayOf));
	// failed or warned in the last 7 days, not dismissed, and no later run
	// of the same task went fine (packratd decides: attention, cleared;
	// design JobsDismiss.dc.html, owner 2026-12-11)
	const attention = $derived((v?.history ?? []).filter((h) => h.attention));
	// one line per task: the newest run that a later success cleared
	const cleared = $derived((v?.history ?? []).filter((h, i, all) => h.cleared && !h.dismissed && Date.now() - new Date(h.finished ?? h.due) < 7 * 864e5 && all.findIndex((o) => o.cleared && !o.dismissed && o.pool === h.pool && o.task === h.task) === i));
	async function dismiss(id) {
		note = '';
		try { await api.dismissJob(id); await load(); } catch (e) { note = e.message; }
	}
	async function dismissAll() {
		note = '';
		try { await api.dismissJobs(); await load(); } catch (e) { note = e.message; }
	}
	const guardHit = (j) => j?.kind === 'sync' && j.state === 'skipped' && /guard/.test(j.result ?? '');
	async function syncAnyway() {
		confirmForce = false; note = '';
		try { await api.runJob({ pool: cur.pool, task: 'sync', force: true }); await load(); } catch (e) { note = e.message; }
	}
	const protectedStep = (j) => (j.kind === 'disk' && ['md-wait', 'zpool-wait'].includes(j.step)) ||
		(j.state === 'running' && ['disk', 'update'].includes(j.kind) && ['tar', 'package', 'upgrade', 'reboot', 'poweroff'].includes(j.step));
	const cancelLabel = (j) => (j.kind === 'smart' ? 'Abort test' : j.state === 'waiting' ? 'Skip this run' : 'Cancel');
</script>

<div class="page">
	<header class="row" style="align-items: flex-end">
		<div style="flex: 1 1 420px">
			<h1>Jobs</h1>
			<p class="muted" style="margin: 6px 0 0; line-height: 1.5">Everything Packrat runs in the background: pool maintenance, backups and snapshots, sync jobs, disk changes, copies from Files, installs and updates. One job per disk at a time: a job whose disks are busy waits, jobs on other disks run side by side.</p>
		</div>
		{#if v}
			<div class="row" style="gap: 8px">
				{#if v.now.length}<span class="pill info">{running} running{waiting ? ` · ${waiting} waiting` : ''}</span>{/if}
				<span class="pill {v.managing ? 'ok' : 'idle'}">{v.managing ? 'Scheduler on' : 'Read-only mode: nothing is scheduled'}</span>
			</div>
		{/if}
	</header>

	{#if error}<div class="banner err" role="alert">Can't reach packratd: {error}</div>{/if}
	{#if note}<p class="note err" role="status">{note}</p>{/if}

	{#if v}
		<div class="row toolbar">
			<div class="row" role="group" aria-label="Show" style="gap: 8px">
				{#each [['', 'All'], ...v.groups] as [g, l] (g)}
					<button class="chip" aria-pressed={group === g} onclick={() => (group = g)}>{l}{#if total(g)}<span class="cnt">{total(g)}</span>{/if}</button>
				{/each}
			</div>
			<input class="find spacer" type="search" bind:value={q} placeholder="Find a job, pool or plan" aria-label="Find a job" />
		</div>

		<div class="split">
			<section class="card list" aria-label="Jobs">
				{#if v.now.length}
					<h2 class="grp">Now</h2>
					{#each v.now as j (j.id)}
						<button class="item" aria-pressed={openLog === j.id} onclick={() => pick(j.id)}>
							<span class="dot {pillOf(j)}" aria-hidden="true"></span>
							<span class="it">
								<span class="il"><span class="name">{j.title}</span><span class="small muted kind">{groupLabel(j.group)}</span></span>
								<span class="small muted name">{j.state === 'running' ? j.progress_text || 'Running' : j.waiting_for ? `Waiting for ${j.waiting_for}` : 'Starting…'}</span>
								{#if j.state === 'running'}<span class="bar thin"><i class:indet={j.progress < 0} style="width: {j.progress >= 0 ? j.progress : 100}%"></i></span>{/if}
							</span>
						</button>
					{/each}
				{/if}
				{#each days as d (d.label)}
					<h2 class="grp">{d.label}</h2>
					{#each d.items as h (h.id)}
						<button class="item" aria-pressed={openLog === h.id} onclick={() => pick(h.id)}>
							<span class="dot {pillOf(h)}" aria-hidden="true"></span>
							<span class="it">
								<span class="il"><span class="name">{h.title}</span><span class="small muted kind">{groupLabel(h.group)}</span></span>
								<span class="small muted name">{stateLabel(h)} · {hm(new Date(h.started ?? h.due))}{h.started && h.finished ? ` · took ${took(h)}` : ''}{h.by !== 'schedule' ? ` · ${who(h.by)}` : ''}</span>
							</span>
						</button>
					{/each}
				{/each}
				{#if !v.now.length && !v.history.length}<p class="small muted" style="margin: 10px">{q || group ? 'No job matches.' : 'No jobs yet.'}</p>{/if}
				{#if v.history.length > shown}<button class="more" onclick={() => (shown += 100)}>Show older ({v.history.length - shown} more)</button>{/if}
			</section>

			<div class="side" bind:this={detailEl}>
				{#if cur}
					<section class="card pad stack detail" aria-labelledby="d-h">
						<div class="row" style="align-items: flex-start">
							<div style="min-width: 0">
								<div class="small muted">{groupLabel(cur.group)} · job {cur.id}</div>
								<h2 id="d-h" class="big-name">{cur.title}</h2>
							</div>
							<span class="pill {pillOf(cur)} spacer">{stateLabel(cur)}</span>
						</div>
						{#if cur.state === 'running'}
							<div>
								<div class="row small muted" style="justify-content: space-between; margin-bottom: 6px"><span>{cur.progress_text || 'Running'}</span><span>{cur.eta ?? ''}</span></div>
								<div class="bar" role="progressbar" aria-label="{cur.title} progress" aria-valuenow={cur.progress >= 0 ? Math.round(cur.progress) : undefined} aria-valuemin="0" aria-valuemax="100"><i class:indet={cur.progress < 0} style="width: {cur.progress >= 0 ? cur.progress : 100}%"></i></div>
							</div>
						{:else if cur.state === 'waiting'}
							<p class="note warn">{cur.waiting_for ? `Waiting for ${cur.waiting_for}.` : 'Starting…'}</p>
						{/if}
						<dl class="facts big">
							<dt>{cur.started ? 'Started' : 'Due'}</dt><dd>{when(cur.started ?? cur.due)}</dd>
							{#if cur.started && cur.finished}<dt>Took</dt><dd>{took(cur)}</dd>{/if}
							<dt>By</dt><dd>{cur.by === 'schedule' ? 'schedule' : who(cur.by)}</dd>
							{#if cur.disks?.length}<dt>{cur.state === 'waiting' ? 'Needs' : 'Disks'}</dt><dd class="mono">{cur.disks.join(' ')}</dd>{/if}
							{#if cur.from}<dt>From</dt><dd><a href={cur.from_href}>{cur.from}</a></dd>{/if}
						</dl>
						{#if cur.result}<p class="note {pillOf(cur) === 'err' ? 'err' : pillOf(cur) === 'warn' ? 'warn' : 'plain'}">{cur.result}</p>{/if}
						{#if cur.dismissed}<p class="small muted" style="margin: 0">Dismissed by {who(cur.dismissed.by)} {when(cur.dismissed.at)}. It stays here with its log.</p>
						{:else if cur.cleared}<p class="small muted" style="margin: 0">Cleared from Needs attention by itself: the same task ran ok {when(cur.cleared)}.</p>{/if}
						{#if guardHit(cur) && confirmForce}
							<div class="note warn stack">
								<span>The removed files are listed in the log below (lines starting with <span class="mono">remove</span>). If a disk failed or wasn't mounted, don't sync: SnapRAID needs the old parity to bring those files back. If you deleted them on purpose, sync once anyway; the guard stays on for the next runs.</span>
								<div class="row" style="gap: 8px">
									<button class="primary" disabled={readOnly} onclick={syncAnyway}>Sync {cur.pool_name} anyway</button>
									<button class="btn" onclick={() => (confirmForce = false)}>Not now</button>
								</div>
							</div>
						{/if}
						<div>
							<h3>Log</h3>
							<pre class="code mono">{log?.log?.join('\n') ?? 'Loading…'}</pre>
						</div>
						<div class="row" style="gap: 8px">
							{#if (cur.state === 'running' || cur.state === 'waiting') && protectedStep(cur)}<span class="muted">This step cannot be stopped safely.</span>{:else if cur.state === 'running' || cur.state === 'waiting'}<button class="btn danger" onclick={() => cancel(cur)} disabled={readOnly}>{cancelLabel(cur)}</button>{/if}
							{#if guardHit(cur) && !confirmForce}<button class="primary" disabled={readOnly} onclick={() => (confirmForce = true)}>Review the removed files and sync anyway…</button>{/if}
							{#if cur.attention}<button class="btn" onclick={() => dismiss(cur.id)}>Dismiss</button>{/if}
							<span class="spacer"></span>
							<button class="btn" onclick={() => pick(cur.id)}>Close</button>
						</div>
						<p class="mono small muted" style="margin: 0">From a terminal: <span style="color: var(--tx)">pkr job show {cur.id}</span>{#if (cur.state === 'running' || cur.state === 'waiting') && !protectedStep(cur)} · <span style="color: var(--tx)">pkr job cancel {cur.id}</span>{/if}{#if cur.attention} · <span style="color: var(--tx)">pkr job dismiss {cur.id}</span>{/if}</p>
					</section>
				{:else}
					<section class="card pad stack" aria-labelledby="g-h">
						<h2 id="g-h">At a glance</h2>
						<div class="tiles">
							<div><strong>{running}</strong><span class="small muted">Running</span></div>
							<div><strong>{waiting}</strong><span class="small muted">Waiting</span></div>
							<div><strong>{attention.length}</strong><span class="small muted">Need attention (7 days)</span></div>
							<div><strong>{v.next.length}</strong><span class="small muted">Coming up (24 h)</span></div>
						</div>
						{#if attention.length || cleared.length}
							<div>
								<div class="row" style="align-items: center"><h3 style="margin: 0">Needs attention · last 7 days</h3>{#if attention.length}<button class="dismiss-all spacer" onclick={dismissAll}>Dismiss all</button>{/if}</div>
								{#each attention as h (h.id)}
									<div class="line att"><span class="pill {pillOf(h)}">{stateLabel(h)}</span><button class="linkish" onclick={() => pick(h.id)}>{h.title}</button><span class="small" style="color: var(--t2); flex: 1 1 200px">{when(h.started ?? h.due)} · {h.result}</span><button class="btn small-btn" aria-label="Dismiss {h.title}" onclick={() => dismiss(h.id)}>Dismiss</button></div>
								{:else}
									<p class="line small muted" style="margin: 0">Nothing needs attention. Dismissed jobs stay in the list on the left, with their logs.</p>
								{/each}
								{#each cleared as h (h.id)}
									<p class="line small muted" style="margin: 0">Cleared by a later success: {h.title} {stateLabel(h).toLowerCase()} {when(h.finished ?? h.due)} and ran ok {when(h.cleared)}, so it left this list by itself.</p>
								{/each}
							</div>
						{/if}
						<div>
							<h3>Coming up · next 24 hours <span class="small muted" style="font-weight: 400">· times in {tz} · change a schedule where it's set</span></h3>
							{#each v.next as n, i (i)}
								<div class="line"><span class="mono small when">{when(n.at)}</span><span class="tag">{groupLabel(n.group)}</span><span>{n.title}</span><a class="small spacer" href={n.from_href}>{n.from}</a></div>
							{:else}
								<p class="muted small" style="margin: 0">Nothing scheduled{group ? ' of this kind' : ''} in the next 24 hours.</p>
							{/each}
						</div>
						<p class="small muted" style="margin: 0">Pick a job on the left for its details and log. From a terminal: <span class="mono" style="color: var(--tx)">pkr job list</span></p>
					</section>
				{/if}
			</div>
		</div>
	{/if}
</div>

<style>
	.stack { display: flex; flex-direction: column; gap: 10px; }
	.pad { padding: 16px 18px; }
	h2 { margin: 0; font-size: 16px; font-weight: 600; }
	.chip { display: inline-flex; align-items: center; gap: 6px; min-height: 34px; padding: 0 12px; border-radius: 999px; border: 1px solid var(--bd); background: var(--sf); color: var(--t2); font: inherit; font-size: 13px; cursor: pointer; }
	.chip[aria-pressed='true'] { background: var(--tx); color: var(--bg); border-color: var(--tx); }
	.cnt { font-size: 11px; padding: 1px 6px; border-radius: 999px; background: var(--as); color: var(--at); }
	.chip[aria-pressed='true'] .cnt { background: var(--bg); color: var(--tx); }
	.bar { height: 8px; border-radius: 4px; background: var(--sb); overflow: hidden; }
	.bar i { display: block; height: 100%; border-radius: inherit; background: var(--ac); }
	.bar i.indet { opacity: 0.35; }
	.code { margin: 0; padding: 12px 14px; border-radius: 8px; background: var(--code); color: var(--code-tx); font-size: 12px; line-height: 1.6; overflow: auto; white-space: pre; max-height: 420px; }
	.toolbar { gap: 8px; }
	.split { display: flex; flex-wrap: wrap; gap: 16px; align-items: flex-start; }
	.list { flex: 1 1 320px; max-width: 400px; min-width: 0; padding: 6px; display: flex; flex-direction: column; }
	.side { flex: 2 1 420px; min-width: 0; display: flex; flex-direction: column; gap: 16px; }
	.grp { padding: 12px 12px 6px; font-size: 12px; font-weight: 600; color: var(--mu); text-transform: uppercase; letter-spacing: 0.04em; }
	.item { display: flex; align-items: center; gap: 12px; width: 100%; min-height: 56px; padding: 10px 12px; border: 0; border-radius: 8px; background: transparent; color: var(--tx); font: inherit; text-align: left; cursor: pointer; }
	.item:hover { background: var(--sb); }
	.item[aria-pressed='true'] { background: var(--as); box-shadow: inset 0 0 0 1px var(--ac); }
	.dot { flex: none; width: 10px; height: 10px; border-radius: 50%; background: var(--pa); }
	.dot.ok { background: var(--ok); }
	.dot.warn { background: var(--wn); }
	.dot.err { background: var(--er); }
	.dot.info { background: var(--ac); }
	.it { flex: 1; min-width: 0; display: flex; flex-direction: column; gap: 3px; }
	.il { display: flex; align-items: center; gap: 8px; min-width: 0; }
	.name { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; min-width: 0; }
	.il .name { font-weight: 500; }
	.kind { margin-left: auto; white-space: nowrap; }
	.bar.thin { display: block; height: 4px; margin-top: 3px; }
	.more { min-height: 44px; margin-top: 4px; border: 0; border-top: 1px solid var(--bd); background: transparent; color: var(--ac); font: inherit; font-size: 13px; cursor: pointer; }
	.big-name { margin: 2px 0 0; font-size: 20px; }
	dl.facts.big { font-size: 13px; gap: 8px 16px; }
	h3 { margin: 0 0 6px; font-size: 14px; font-weight: 600; }
	.tiles { display: grid; grid-template-columns: repeat(auto-fit, minmax(120px, 1fr)); gap: 12px; }
	.tiles div { display: flex; flex-direction: column; gap: 2px; padding: 12px 14px; border-radius: 10px; background: var(--bg); border: 1px solid var(--bd); }
	.tiles strong { font-size: 24px; font-weight: 700; }
	.line { display: flex; flex-wrap: wrap; gap: 6px 12px; align-items: baseline; padding: 8px 0; border-top: 1px solid var(--bd); font-size: 13px; }
	.line .when { min-width: 120px; color: var(--t2); }
	.note.plain { background: var(--sb); color: var(--t2); }
	@media (max-width: 760px) { .list { max-width: none; } .find { width: 100%; margin-left: 0; } }
	.find { min-height: 36px; width: 240px; max-width: 100%; box-sizing: border-box; padding: 0 10px; border-radius: 8px; border: 1px solid var(--bd); background: var(--sf); color: var(--tx); font: inherit; font-size: 13px; }
	.line.att { align-items: center; padding: 4px 0; }
	.small-btn { min-height: 44px; padding: 0 12px; font-size: 13px; }
	.dismiss-all { min-height: 44px; padding: 0 12px; border: 0; border-radius: 8px; background: transparent; color: var(--ac); font: inherit; font-size: 13px; cursor: pointer; }
	.linkish { padding: 0; border: 0; background: transparent; color: var(--ac); font: inherit; cursor: pointer; text-align: left; }
	.note { margin: 0; padding: 10px 12px; border-radius: 8px; font-size: 13px; line-height: 1.45; }
	.note.warn { background: var(--ws); color: var(--wn); }
	.note.err { background: var(--es); color: var(--er); }
	.primary { min-height: 36px; padding: 0 12px; border-radius: 8px; border: 0; background: var(--ac); color: var(--on); font: inherit; font-size: 13px; font-weight: 600; cursor: pointer; }
	.primary:disabled, .btn:disabled { opacity: 0.55; cursor: not-allowed; }
	.danger { color: var(--er); }
</style>
