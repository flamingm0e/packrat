<script>
	// Maintenance: the pools' schedules, the next 7 days and the storage
	// jobs running now (design: Maintenance.dc.html with jobsPage, owner
	// 2026-12-06). Every job's log and history are on the Jobs page.
	import { api } from '#lib/api.js';

	let ov = $state(null), error = $state(''), mode = $state('read-only'), busy = $state(''), note = $state('');


	async function load() {
		try {
			const [o, a] = await Promise.all([api.maintenance(), api.authState()]);
			ov = o; mode = a.mode; error = '';

		} catch (e) {
			error = e.message;
		}
	}
	$effect(() => {
		load();
		let t;
		const loop = () => { t = setTimeout(async () => { await load(); loop(); }, ov?.now.length ? 4000 : 30000); };
		loop();
		return () => clearTimeout(t);
	});

	const readOnly = $derived(mode === 'read-only');
	$effect(() => {
		const on = (e) => { mode = e.detail; load(); };
		window.addEventListener('packrat:mode', on);
		return () => window.removeEventListener('packrat:mode', on);
	});

	const DAYS = [['mon', 'Monday'], ['tue', 'Tuesday'], ['wed', 'Wednesday'], ['thu', 'Thursday'], ['fri', 'Friday'], ['sat', 'Saturday'], ['sun', 'Sunday']];
	const dayName = (d) => DAYS.find((x) => x[0] === d)?.[1] ?? '';
	const taskName = { scrub: 'Scrub', trim: 'TRIM', check: 'Check', sync: 'Sync' };
	const taskHint = (engine, t) => ({
		'zfs.scrub': 'Reads every block and repairs from redundancy',
		'zfs.trim': 'Tells SSDs which blocks are free (does nothing on hard disks)',
		'mdadm.check': 'Compares the copies or parity of the array (mdadm check, no repair)',
		'btrfs.scrub': 'Checks every file\'s checksum, and repairs from another copy when there is one',
		'mdadm.scrub': 'Checks the checksums of the files on the array\'s Btrfs. With one copy of the data it finds damage but can\'t repair it',
		'snapraid.sync': 'Updates parity for files added, changed or removed',
		'snapraid.scrub': 'Checks part of the array against parity, oldest blocks first'
	})[engine + '.' + t] ?? '';
	const runLabel = (t) => `${taskName[t] ?? t} now`;

	const pillOf = (j) => j.state === 'running' ? 'info' : j.state === 'waiting' ? 'warn' : { ok: 'ok', warn: 'warn', error: 'err' }[j.outcome] ?? 'idle';
	const stateLabel = (j) => ({ running: 'Running', waiting: 'Waiting', done: 'Done', failed: 'Failed', canceled: 'Canceled', skipped: 'Skipped' })[j.state];
	// Times are shown in the NAS's time zone, 24-hour: schedules run in it.
	const tz = $derived(ov?.time_zone || 'UTC');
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

	// Next 7 days, one column per day.
	const days = $derived.by(() => {
		if (!ov) return [];
		const out = [];
		for (let i = 0; i < 7; i++) {
			const d = new Date(Date.now() + i * 864e5);
			const items = ov.next.filter((n) => dayKey(new Date(n.at)) === dayKey(d)).map((n) => ({ t: hm(new Date(n.at)), what: n.title }));
			const label = fmt(d, { weekday: 'short', day: 'numeric' });
			out.push({ day: i === 0 ? `Today · ${label}` : label, items });
		}
		return out;
	});

	async function save(pool, task, sc, extra = {}) {
		busy = pool + task; note = '';
		try {
			const { describe, last, next, ...schedule } = sc;
			ov = await api.setSchedule({ pool, task, schedule, ...extra });
			note = 'Saved.';
		} catch (e) {
			note = e.message;
			await load();
		}
		busy = '';
	}
	async function saveGuard(p, v) {
		const n = parseInt(v, 10);
		if (Number.isNaN(n) || n < 0) { note = 'The sync guard limit is a number of files, 0 or more.'; return; }
		busy = p.id + 'guard'; note = '';
		try { ov = await api.setSchedule({ pool: p.id, task: 'sync', guard_removed: n }); note = 'Saved.'; } catch (e) { note = e.message; }
		busy = '';
	}
	function setFreq(pool, t, freq) {
		const sc = { ...t, freq };
		if (freq !== 'daily' && !sc.day) sc.day = 'sun';
		save(pool, t.task, sc);
	}
	async function run(req) {
		note = '';
		try { await api.runJob(req); await load(); } catch (e) { note = e.message; }
	}
	async function cancel(j) {
		note = '';
		try { await api.cancelJob(j.id); await load(); } catch (e) { note = e.message; }
	}
</script>

<div class="page">
	<header>
		<p class="small"><a href="/storage">← Storage</a></p>
		<div class="row" style="align-items: flex-end">
			<div style="flex: 1 1 420px">
				<h1>Maintenance</h1>
				<p class="muted" style="margin: 6px 0 0; line-height: 1.5">Schedules for the pools Packrat manages: scrubs, checks, syncs and SMART tests. What runs now and what ran before, with logs, is on the <a href="/jobs">Jobs</a> page, with every other kind of job.</p>
			</div>
			{#if ov}
				<span class="pill {ov.managing ? 'ok' : 'idle'}">{ov.managing ? `Scheduler on · ${ov.pools.filter((p) => p.maintenance === 'packrat').length} pools, ${ov.smart.disks} disks with SMART` : 'Read-only mode: nothing runs'}</span>
			{/if}
		</div>
	</header>

	{#if error}<div class="banner err" role="alert">Can't reach packratd: {error}</div>{/if}
	{#if note}<p class="note {note === 'Saved.' ? 'info' : 'err'}" role="status">{note}</p>{/if}

	{#if ov}
		<section aria-labelledby="sj-h" class="card pad stack" style="gap: 6px">
			<div class="row" style="gap: 10px; align-items: baseline"><h2 id="sj-h">Storage jobs now</h2><a class="small spacer" href="/jobs?group=storage">All jobs, with logs and history →</a></div>
			{#if !ov.now.length}<p class="muted small" style="margin: 0">Nothing running.</p>{/if}
			{#each ov.now as j (j.id)}
				<div class="sj row small">
					<strong style="font-weight: 600">{j.title}</strong><span class="pill {pillOf(j)}">{stateLabel(j)}</span>
					<span class="muted">{j.state === 'running' ? `${j.progress >= 0 ? Math.round(j.progress) + '%' : 'running'}${j.eta ? ' · ' + j.eta : ''}` : j.waiting_for ? `waiting for ${j.waiting_for}` : 'starting…'}</span>
					<button class="btn danger spacer" onclick={() => cancel(j)} disabled={readOnly}>{j.kind === 'smart' ? 'Abort test' : j.state === 'waiting' ? 'Skip this run' : 'Cancel'}</button>
				</div>
			{/each}
		</section>

		<section aria-labelledby="next-h" class="card pad stack">
			<h2 id="next-h">Next 7 days</h2>
			<div class="days">
				{#each days as d (d.day)}
					<div class="day">
						<div class="small" style="font-weight: 600; color: var(--t2)">{d.day}</div>
						{#each d.items as i, k (k)}<div class="small" style="display: flex; gap: 6px; line-height: 1.35"><span class="mono muted">{i.t}</span><span>{i.what}</span></div>{/each}
						{#if !d.items.length}<div class="small muted">Nothing</div>{/if}
					</div>
				{/each}
			</div>
		</section>

		<section aria-labelledby="sched-h" class="stack">
			<h2 id="sched-h">Schedules</h2>
			{#if !ov.pools.length}<p class="muted">No pool is managed yet. <a href="/storage/import">Adopt or import a pool</a> to let Packrat maintain it.</p>{/if}
			{#each ov.pools as p (p.id)}
				<article class="card pad">
					<div class="row" style="gap: 8px; margin-bottom: 6px">
						<h3 class="mono" style="font-size: 17px; font-weight: 500">{p.name}</h3>
						<span class="tag">{p.engine === 'snapraid' ? 'SnapRAID + mergerfs' : p.engine === 'zfs' ? 'ZFS' : p.engine}</span>
						<span class="pill {p.maintenance === 'packrat' ? 'ok' : 'warn'}">{p.maintenance === 'packrat' ? 'Packrat maintains it' : p.maintenance === 'waiting' ? 'Waiting for the old schedule' : p.maintenance === 'read-only' ? 'Waiting until read-write' : 'Maintenance off'}</span>
						<span class="small muted spacer">{p.layout}</span>
					</div>
					{#if p.maintenance === 'waiting'}
						<p class="note warn">Old cron lines or timers still maintain this pool (they're listed for {p.name} on <a href="/storage/import">Import or adopt</a>), so Packrat runs nothing here. Remove or disable them, and Packrat takes over within a minute. Run-now still works.</p>
					{:else if p.maintenance === 'read-only'}
						<p class="note warn">{p.name} was imported read-only first, so Packrat runs nothing that writes to it. Once it's mounted read-write, Packrat starts its schedule within a minute.</p>
					{:else if p.maintenance === 'off'}
						<p class="note info">Maintenance is off for this pool, so nothing is scheduled. Run-now still works.</p>
					{/if}
					{#each p.tasks as t (t.task)}
						<div class="task">
							<label class="tname">
								<input type="checkbox" checked={t.enabled} disabled={readOnly || busy} onchange={(e) => save(p.id, t.task, { ...t, enabled: e.currentTarget.checked })} />
								<span style="display: flex; flex-direction: column"><span style="font-weight: 500">{t.freq === 'after-sync' ? 'Scrub after the sync' : taskName[t.task]}</span><span class="small muted">{taskHint(p.engine, t.task)}</span></span>
							</label>
							<div class="twhen">
								{#if t.freq === 'after-sync'}
									<label class="small muted inl">Scrub <input class="mono num" type="number" min="1" max="100" value={t.percent} disabled={readOnly} onchange={(e) => save(p.id, t.task, { ...t, percent: +e.currentTarget.value })} aria-label="Percent of the array per run" />%</label>
									<label class="small muted inl">of blocks older than <input class="mono num" type="number" min="0" max="999" value={t.older_days} disabled={readOnly} onchange={(e) => save(p.id, t.task, { ...t, older_days: +e.currentTarget.value })} aria-label="Only blocks older than (days)" /> days</label>
								{:else}
									<div class="seg" role="group" aria-label="{taskName[t.task]}: how often">
										{#each [['daily', 'Daily'], ['weekly', 'Weekly'], ['monthly', 'Monthly']] as [f, l] (f)}<button aria-pressed={t.freq === f} disabled={readOnly} onclick={() => setFreq(p.id, t, f)}>{l}</button>{/each}
									</div>
									{#if t.freq !== 'daily'}
										<select value={t.day} disabled={readOnly} onchange={(e) => save(p.id, t.task, { ...t, day: e.currentTarget.value })} aria-label="{taskName[t.task]}: day">
											{#each DAYS as [v, n] (v)}<option value={v}>{t.freq === 'monthly' ? `1st ${n}` : n}</option>{/each}
										</select>
									{/if}
									<label class="small muted inl">at <input class="mono time" inputmode="numeric" maxlength="5" placeholder="HH:MM" value={t.time} disabled={readOnly} onchange={(e) => save(p.id, t.task, { ...t, time: e.currentTarget.value.trim() })} aria-label="{taskName[t.task]}: time, 24-hour HH:MM" /></label>
								{/if}
							</div>
							<div class="tlast small">
								{#if t.last}<a href="/jobs?job={t.last.id}" style="color: var({t.last.outcome === 'ok' ? '--ok' : t.last.outcome === 'error' ? '--er' : t.last.outcome === 'warn' ? '--wn' : '--mu'})">Last: {when(t.last.finished)} · {t.last.result}</a>{:else}<span class="muted">Never run by Packrat</span>{/if}
								<span class="muted">{t.next ? `Next: ${when(t.next)}` : t.freq === 'after-sync' ? 'Next: after the next sync' : p.maintenance === 'packrat' && t.enabled ? '' : 'Not scheduled'}</span>
							</div>
							<button class="btn" disabled={readOnly || ov.now.some((j) => j.pool === p.id && j.task === t.task)} onclick={() => run({ pool: p.id, task: t.task })}>{runLabel(t.task)}</button>
							{#if p.engine === 'snapraid' && t.task === 'sync'}
								<div class="guard small">
									<svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" aria-hidden="true"><path d="M12 3l8 3v6c0 5-3.5 8-8 9-4.5-1-8-4-8-9V6z" /></svg>
									<span>Sync guard: runs <span class="mono">snapraid diff</span> first and skips the sync if a data disk is missing or more than</span>
									<input class="mono num" type="number" min="0" value={p.guard_removed} disabled={readOnly} onchange={(e) => saveGuard(p, e.currentTarget.value)} aria-label="Most removed files before a sync is skipped" />
									<span>files were removed. A skipped run is on the Jobs page (the Last link above), where you can review the removed files and sync anyway once.</span>
								</div>
							{/if}
						</div>
					{/each}
				</article>
			{/each}
			<article class="card pad row" style="gap: 8px 16px">
				<div style="flex: 2 1 320px">
					<h3 style="font-size: 15px; font-weight: 600">SMART self-tests · every disk of these pools</h3>
					<p class="small" style="margin: 4px 0 0; color: var(--t2); line-height: 1.5">Short test: {ov.smart.short.enabled ? ov.smart.short.describe : 'off'}. Long test: {ov.smart.long.enabled ? ov.smart.long.describe : 'off'}. A disk busy with a scrub, check or sync gets its test after the job; a sleeping disk is not woken for a short test. {ov.smart.disks} {ov.smart.disks === 1 ? 'disk has' : 'disks have'} SMART.</p>
				</div>
				<div class="row" style="gap: 8px">
					<label class="small inl"><input type="checkbox" checked={ov.smart.short.enabled} disabled={readOnly} onchange={(e) => save('', 'smart-short', { ...ov.smart.short, enabled: e.currentTarget.checked })} /> Short</label>
					<label class="small inl"><input type="checkbox" checked={ov.smart.long.enabled} disabled={readOnly} onchange={(e) => save('', 'smart-long', { ...ov.smart.long, enabled: e.currentTarget.checked })} /> Long</label>
				</div>
			</article>
		</section>

	{/if}
</div>

<style>
	.stack { display: flex; flex-direction: column; gap: 10px; }
	.sj { gap: 8px 12px; padding: 8px 0; border-top: 1px solid var(--bd); }
	.pad { padding: 16px 18px; }
	h2 { font-size: 16px; font-weight: 600; margin: 0; }
	.days { display: grid; grid-template-columns: repeat(auto-fit, minmax(150px, 1fr)); gap: 10px; }
	.day { border: 1px solid var(--bd); border-radius: 10px; padding: 10px 12px; display: flex; flex-direction: column; gap: 6px; min-height: 92px; }
	.task { display: flex; flex-wrap: wrap; align-items: center; gap: 8px 16px; padding: 10px 0; border-top: 1px solid var(--bd); }
	.tname { display: flex; align-items: center; gap: 10px; flex: 1 1 220px; cursor: pointer; }
	.tname input, .inl input[type='checkbox'] { width: 18px; height: 18px; margin: 0; accent-color: var(--ac); }
	.twhen { flex: 2 1 300px; display: flex; flex-wrap: wrap; align-items: center; gap: 8px; }
	.tlast { flex: 1 1 200px; display: flex; flex-direction: column; }
	.inl { display: inline-flex; align-items: center; gap: 6px; }
	.num { width: 64px; }
	.time { width: 72px; }
	.num, .time, select { min-height: 34px; box-sizing: border-box; padding: 0 8px; border-radius: 8px; border: 1px solid var(--bd); background: var(--sf); color: var(--tx); font: inherit; font-size: 13px; }
	.guard { flex: 1 1 100%; margin-left: 28px; display: flex; flex-wrap: wrap; align-items: center; gap: 8px; padding: 10px 12px; border-radius: 8px; background: var(--sb); }
	.code { margin: 0; padding: 12px 14px; border-radius: 8px; background: var(--code); color: var(--code-tx); font-size: 12px; line-height: 1.6; overflow: auto; max-height: 420px; white-space: pre; flex: 1 1 100%; }
	.note { margin: 0; padding: 10px 12px; border-radius: 8px; font-size: 13px; line-height: 1.45; }
	.note.warn { background: var(--ws); color: var(--wn); }
	.note.info { background: var(--as); color: var(--at); }
	.note.err { background: var(--es); color: var(--er); }
	.linkish { min-height: 32px; padding: 0; border: 0; background: transparent; color: var(--ac); font: inherit; cursor: pointer; text-align: left; }
	.danger { color: var(--er); }
	.primary { min-height: 36px; padding: 0 14px; border-radius: 8px; border: 0; background: var(--ac); color: var(--on); font: inherit; font-size: 13px; font-weight: 600; cursor: pointer; }
	.primary:disabled, .btn:disabled { opacity: 0.5; cursor: not-allowed; }
	@media (max-width: 760px) {
		.guard { margin-left: 0; }
	}
</style>
