<script>
	// The backup of this NAS's own settings (Phase 18 part 1; design
	// canvas/nas-recovery/Main): what it is while it's off, the form that
	// turns it on, its state and copies, and the recovery sheet, which asks
	// for the admin's password first.
	import { tick } from 'svelte';
	import { api, applyReviewed, changedNote } from '#lib/api.js';
	import { bytes, engineLabel } from '#lib/format.js';
	import ResticRepo from './ResticRepo.svelte';

	let { view, readOnly = true, start = '', when = (t) => t ?? '—', status = () => ['', 'idle'], onchanged, onpassword, onediting } = $props();

	// '' (off, or its state), setup or sheet
	let step = $state(''), addingRepo = $state(false), preset = $state(null);
	let form = $state(null), plan = $state(null), planned = null, planErr = $state(''), planning = $state(false), busy = $state(false), msg = $state(''), err = $state('');
	let turningOff = $state(false);
	let password = $state(''), code = $state(''), sheet = $state(null), sheetErr = $state(''), noted = $state('');
	$effect(() => { onediting?.(step !== '' || turningOff); });
	let opened = false; // the link's form opens once: not again after Cancel or Turn on
	$effect(() => { if (start === 'setup' && !opened) { opened = true; setup(); } });

	// the places it goes to: linked systems, then repositories
	const picked = $derived([...view.systems.filter((r) => r.picked).map((r) => ({ ...r, linked: true })), ...view.repos.filter((r) => r.picked)]);
	const names = $derived(picked.map((r) => r.name).join(', '));
	const linkedNames = $derived(picked.filter((r) => r.linked).map((r) => r.name).join(' or '));
	const helps = { nas: 'The whole NAS is lost', system: 'The system disk fails', unknown: 'Not sure: it may be on this NAS', nothing: 'Never: it’s on the system disk' };
	const copiesOf = (r) => view.copies.filter((c) => (r.linked ? c.system === r.name : c.repository === r.name)).length;
	const room = (r) => (r.limit ? `${bytes(r.free_bytes)} free of the ${r.limit.replace(/([KMGTP])$/, ' $1iB')} it allows this NAS` : `${bytes(r.free_bytes)} free`);
	const survives = (r) => ({ nas: 'Away from this NAS: helps if the whole machine is lost', system: 'On a pool here: helps if the system disk fails', unknown: 'On this NAS, or Packrat can’t tell: helps only if the disk that keeps the copy survives', nothing: 'On the system disk: lost with the settings if that disk fails' })[r.survives];
	const KINDS = { local: 'Folder', s3: 'S3', b2: 'B2', rclone: 'rclone', rest: 'REST server' };
	const count = (n, one, many) => `${n} ${n === 1 ? one : many}`;
	const inIt = $derived([`Packrat's settings, secrets and ${count(view.in_it.dataset_keys, 'dataset key', 'dataset keys')}`, count(view.in_it.smb_passwords, 'SMB password', 'SMB passwords'),
		...(view.in_it.wireguard ? ["WireGuard's keys"] : []), ...(view.in_it.caddy ? ["the reverse proxy's files"] : []),
		...(view.in_it.stacks.length ? [`${count(view.in_it.stacks.length, 'compose folder', 'compose folders')} on the system disk`] : [])].join(' · '));
	const day = (s) => new Date(s + 'T12:00:00').toLocaleDateString('en-US', { month: 'short', day: 'numeric', year: 'numeric' });

	function setup() {
		form = { repositories: [...view.repositories], systems: view.systems.filter((x) => x.picked).map((x) => x.name), time: view.time, daily: view.keep.daily, monthly: view.keep.monthly };
		msg = ''; err = ''; addingRepo = false; turningOff = false; step = 'setup';
	}
	function pickSystem(n) { form.systems = form.systems.includes(n) ? form.systems.filter((x) => x !== n) : [...form.systems, n]; }
	function pick(n) { form.repositories = form.repositories.includes(n) ? form.repositories.filter((x) => x !== n) : [...form.repositories, n]; }
	// a repository in a folder on a pool, ready to be made in one step
	async function addRepo() {
		preset = null;
		if (!view.repos.some((r) => r.survives === 'system')) {
			try {
				const p = (await api.pools()).pools.find((x) => x.imported && x.mountpoint?.startsWith('/') && ['healthy', 'warning', 'degraded'].includes(x.health));
				if (p) preset = { kind: 'local', name: view.repos.some((r) => r.name === 'home-nas') ? '' : 'home-nas', path: p.mountpoint.replace(/\/$/, '') + '/backups/restic' };
			} catch { /* an empty form then */ }
		}
		addingRepo = true;
	}
	function request() {
		if (turningOff) return { action: 'off' };
		if (step !== 'setup' || !(form?.repositories.length || form?.systems.length)) return null;
		const n = (v) => Math.max(0, parseInt(v) || 0);
		return { action: 'set', repositories: [...form.repositories], systems: [...form.systems], time: form.time, keep: { ...view.keep, daily: n(form.daily), monthly: n(form.monthly) } };
	}
	let timer, seq = 0;
	$effect(() => {
		const q = request();
		clearTimeout(timer);
		if (!q) { seq++; plan = null; planned = null; planErr = ''; planning = false; return; }
		const n = ++seq;
		planning = true;
		timer = setTimeout(async () => {
			try { const p = await api.planSettingsBackup(q); if (n === seq) { plan = p; planned = q; planErr = ''; } }
			catch (e) { if (n === seq) { plan = null; planned = null; planErr = e.message; } }
			if (n === seq) planning = false;
		}, 300);
		return () => clearTimeout(timer);
	});
	async function apply() {
		busy = true; err = '';
		const wasOn = view.on;
		try {
			const a = await applyReviewed(api.planSettingsBackup, api.applySettingsBackup, planned, plan);
			if (a.replanned) { plan = a.replanned; err = changedNote; }
			else if (a.gone) err = a.gone;
			else if (!a.res.ok) err = a.res.error;
			else {
				const on = planned.action === 'set';
				step = ''; form = null; turningOff = false; msg = on ? '' : 'Turned off. The copies stay where they are.';
				await onchanged?.();
				if (on && !wasOn) await run();
			}
		} catch (e) { err = e.message; }
		busy = false;
	}
	// a run is a job for each place
	async function run() {
		msg = ''; err = '';
		const v = await api.settingsBackup(), started = [], failed = [];
		for (const r of [...v.systems, ...v.repos].filter((x) => x.picked)) {
			try { started.push((await api.runJob({ task: 'restic', pool: r.run, revision: r.revision })).id); }
			catch (e) { failed.push(`${r.name}: ${e.message}`); }
		}
		if (started.length) msg = `Started ${started.length === 1 ? 'job' : 'jobs'} ${started.join(' and ')}. Follow ${started.length === 1 ? 'it' : 'them'} on the Jobs page.`;
		err = failed.join('; ');
		setTimeout(() => onchanged?.(true), 5000);
	}

	function openSheet() { password = ''; code = ''; sheet = null; sheetErr = ''; noted = ''; turningOff = false; step = 'sheet'; }
	function closeSheet() { password = ''; code = ''; sheet = null; step = ''; onchanged?.(); }
	async function show(e) {
		e.preventDefault();
		busy = true; sheetErr = '';
		try { sheet = await api.settingsSheet({ password, code: code.trim() }); password = ''; code = ''; }
		catch (x) { sheetErr = x.message; }
		busy = false;
	}
	async function saved() {
		try { await api.settingsSheetSaved({ hash: sheet.hash }); noted = ''; }
		catch (e) { noted = `Packrat couldn't note that you saved it: ${e.message}`; }
	}
	async function print() { await tick(); window.print(); saved(); }
	// the same text as pkr settings sheet
	function text() {
		const l = [`${sheet.hostname} - recovery sheet`, `${day(sheet.date)} - Packrat ${sheet.packrat} - ${sheet.distribution}`, '', 'Whoever has this sheet can read every secret in the backup. Keep it somewhere', "that isn't this NAS."];
		for (const r of sheet.repos) {
			l.push('', r.name);
			for (const x of r.lines) l.push(...(x.value.includes('\n') ? [`  ${x.label}:`, ...x.value.split('\n').map((v) => '    ' + v)] : [`  ${x.label.padEnd(15)} ${x.value}`]));
		}
		return [...l, '', 'To bring this NAS back', ...sheet.steps.map((s, i) => `  ${i + 1}. ${s}`), ''].join('\n');
	}
	function save() {
		const a = document.createElement('a');
		a.href = URL.createObjectURL(new Blob([text()], { type: 'text/plain' }));
		a.download = `recovery-sheet-${sheet.hostname}.txt`;
		a.click();
		setTimeout(() => URL.revokeObjectURL(a.href), 10000);
		saved();
	}
</script>

{#if step === 'setup' && form}
	<section class="card stack" aria-labelledby="sb-h">
		<h2 id="sb-h">Back up the settings</h2>
		<p class="small muted" style="margin: 0">Pick one or more. One away from this NAS also helps if the whole machine is lost.</p>
		{#if view.systems.length}
			<h3 class="group">Linked systems</h3>
			{#each view.systems as r (r.name)}
				{@const off = !r.ok && !form.systems.includes(r.name)}
				<label class="place" class:on={form.systems.includes(r.name)} class:off>
					<input type="checkbox" checked={form.systems.includes(r.name)} disabled={off} onchange={() => pickSystem(r.name)} />
					<span class="what"><span><strong class="mono">{r.name}</strong> <span class="small muted">{[r.access === 'watch' ? 'Watch only' : 'Full control', r.how].filter(Boolean).join(' · ')}</span></span><span class="small">{r.ok ? room(r) : r.reason}</span>
						{#if r.ok}<span class="small muted">Another machine: helps if this whole NAS is lost</span>{/if}</span>
				</label>
			{/each}
			<h3 class="group">Repositories</h3>
		{/if}
		{#each view.repos as r (r.name)}
			<label class="place" class:on={form.repositories.includes(r.name)}>
				<input type="checkbox" checked={form.repositories.includes(r.name)} onchange={() => pick(r.name)} />
				<span class="what"><span><strong class="mono">{r.name}</strong> <span class="small muted">{KINDS[r.kind]}</span></span><span class="mono small">{r.where}</span>
					<span class="small" class:muted={r.survives !== 'nothing'} class:warn-t={r.survives === 'nothing'}>{survives(r)}</span></span>
			</label>
		{:else}
			{#if !addingRepo}<p class="note info">There is no restic repository yet. <strong>Add a repository…</strong> makes one in a folder on a pool, or connects to one elsewhere.</p>{/if}
		{/each}
		{#if addingRepo}
			<ResticRepo editing={null} embedded {preset} {readOnly} onclose={() => (addingRepo = false)} onsaved={async (name, r) => { addingRepo = false; if (r.password) onpassword?.(r.password); await onchanged?.(); form.repositories = [...form.repositories, name]; }} />
		{:else}
			<div><button class="btn tall" onclick={addRepo}>Add a repository…</button></div>
		{/if}
		<div class="fields">
			<label class="fld">Every day at<input class="mono" type="time" bind:value={form.time} /></label>
			{#if form.repositories.length || !form.systems.length}
				<label class="fld num">Keep daily<input inputmode="numeric" bind:value={form.daily} /></label>
				<label class="fld num">Keep monthly<input inputmode="numeric" bind:value={form.monthly} /></label>
			{/if}
		</div>
		{#if form.repositories.length && form.systems.length}<p class="small muted" style="margin: 0">These numbers are for the repositories. {form.systems.join(', ')} {form.systems.length === 1 ? 'keeps' : 'keep'} every copy.</p>{/if}
		{#if planErr}<p class="note err" role="alert">{planErr}</p>{/if}
		{#if plan}
			{#each plan.warnings as w, i (i)}<p class="note warn">{w}</p>{/each}
			{#each plan.notes as w, i (i)}<p class="note info">{w}</p>{/each}
			<pre class="mono code" class:stale={planning}>{[...plan.commands, '~ /etc/packrat/backups.toml'].join('\n')}</pre>
			<div class="mono small muted">Same thing from a terminal: <span style="color: var(--tx)">{plan.pkr}</span></div>
		{/if}
		{#if err}<p class="note err" role="alert">{err}</p>{/if}
		<div class="row" style="gap: 8px">
			<button class="btn tall" onclick={() => { step = ''; form = null; }}>Cancel</button>
			<button class="primary" disabled={readOnly || !plan || planning || busy || addingRepo} onclick={apply}>{busy ? 'Working…' : view.on ? 'Save changes' : 'Turn on and back up now'}</button>
		</div>
		{#if readOnly}<p class="small muted" style="margin: 0">Read-only mode: you can see the plan; turning it on needs managing mode.</p>{/if}
	</section>
{:else if step === 'sheet'}
	<section class="card stack" aria-labelledby="rs-h">
		<h2 id="rs-h">Recovery sheet</h2>
		{#if !sheet}
			<p class="t2" style="margin: 0">It shows the password of each place that holds this NAS's settings, so Packrat asks who you are first. The log notes that it was shown.</p>
			<form class="stack" onsubmit={show}>
				<div class="fields">
					<label class="fld grow">Your admin password<input type="password" bind:value={password} autocomplete="current-password" required /></label>
					<label class="fld">Two-factor code (if it's on)<input class="mono" bind:value={code} inputmode="numeric" autocomplete="one-time-code" /></label>
				</div>
				{#if sheetErr}<p class="note err" role="alert">{sheetErr}</p>{/if}
				<div class="row" style="gap: 8px"><button type="button" class="btn tall" onclick={closeSheet}>Cancel</button><button class="primary" disabled={busy || !password}>{busy ? 'Checking…' : 'Show the sheet'}</button></div>
			</form>
		{:else}
			<p class="note warn">Print it or save it somewhere that isn't this NAS{linkedNames ? `, and not on ${linkedNames}` : ''}. Whoever has it can read every secret in the backup.</p>
			<div class="sheet" id="recovery-sheet">
				<div><strong class="title">{sheet.hostname} · recovery sheet</strong><div class="small muted" style="margin-top: 4px">{day(sheet.date)} · Packrat {sheet.packrat} · {sheet.distribution}</div></div>
				{#each sheet.repos as r, i (i)}
					<div class="part"><strong>{r.name}</strong>
						<dl>{#each r.lines as l, k (k)}<dt>{l.label}</dt><dd class="mono">{l.value}</dd>{/each}</dl>
					</div>
				{/each}
				<div class="part"><strong>To bring this NAS back</strong><ol>{#each sheet.steps as s, i (i)}<li>{s}</li>{/each}</ol></div>
			</div>
			<div class="mono small muted">Same thing from a terminal: <span style="color: var(--tx)">pkr settings sheet</span></div>
			{#if noted}<p class="note warn" role="status">{noted}</p>{/if}
			<div class="row" style="gap: 8px"><button class="btn tall" onclick={closeSheet}>Done</button><button class="btn tall" onclick={save}>Save as a file</button><button class="primary" onclick={print}>Print</button></div>
		{/if}
	</section>
{:else if !view.on}
	<section class="card stack" aria-labelledby="so-h">
		<h2 id="so-h">Back up this NAS's settings</h2>
		<p class="t2" style="margin: 0">If the system disk fails, your pools can be imported again. Users, shares, backup plans, notifications, keys and passwords can't: they are only on that disk. Packrat can keep a copy in a restic repository or on a linked system, and bring them back on a fresh install.</p>
		<div><h3>In it</h3><p class="t2">Packrat's settings, secrets and dataset keys · SMB passwords · WireGuard's and the reverse proxy's files · compose files kept on the system disk</p></div>
		<div><h3>Not in it</h3><p class="t2">The operating system, home folders, job history, and apps' data</p></div>
		{#if msg}<p class="note info" role="status">{msg}</p>{/if}
		<div><button class="primary" onclick={setup}>Set up…</button></div>
	</section>
{:else}
	<section class="card stack" aria-labelledby="st-h">
		<div class="row" style="align-items: flex-start">
			<div style="min-width: 0"><div class="small muted">This NAS</div><h2 id="st-h" class="big-name">Settings</h2></div>
			<span class="pill {status(view)[1]} spacer">{status(view)[0]}</span>
		</div>
		{#if !view.sheet.saved || !view.sheet.current}
			<div class="note warn">
				<strong class="title-line">{view.sheet.saved ? 'Save a new recovery sheet' : 'Save the recovery sheet'}</strong>
				{view.sheet.saved ? `The one saved ${day(view.sheet.saved)} no longer matches: a place, its login or its password changed since. Without the right password, the copies can’t be opened when the system disk is gone.` : "Without it, this backup can't be opened when the system disk is gone: its password is in the settings themselves."}
				<div style="margin-top: 10px"><button class="btn tall" onclick={openSheet}>Recovery sheet…</button></div>
			</div>
		{/if}
		<div>
			<h3 id="st-w">Where they go</h3>
			<!-- svelte-ignore a11y_no_noninteractive_tabindex -->
			<div class="tbl" role="region" aria-labelledby="st-w" tabindex="0">
				<table>
					<thead><tr><th scope="col">Place</th><th scope="col">Helps if</th><th scope="col">Last run</th><th scope="col">Copies</th></tr></thead>
					<tbody>
						{#each picked as r (r.run)}
							<tr><th scope="row">{#if r.linked}<span class="mono">{r.name}</span> (linked){:else}<a class="mono" href="/backups?repo={encodeURIComponent(r.name)}" title={r.where}>{r.name}</a>{/if}</th><td>{helps[r.survives]}</td>
								<td>{r.last ? `${when(r.last.finished)} · ${r.last.result || r.last.state}` : 'Not run yet'}</td><td class="nowrap">{r.error || r.reading ? '—' : `${copiesOf(r)}${r.linked ? ', all kept' : ''}`}</td></tr>
						{/each}
					</tbody>
				</table>
			</div>
		</div>
		<dl class="facts big">
			<dt>Schedule</dt><dd>{view.schedule}{view.next ? ` · next ${when(view.next)}` : ''}</dd>
			{#if view.repositories.length}<dt>Keep</dt><dd>{view.keep_text}{picked.some((r) => r.linked) ? ', in the repositories' : ''}</dd>{/if}
			<dt>In it</dt><dd>{inIt}</dd>
			<dt>Not in it</dt><dd>The operating system, home folders, job history, and apps' data</dd>
			<dt>Recovery sheet</dt><dd>{view.sheet.saved ? `Saved ${day(view.sheet.saved)} · ${view.sheet.current ? 'still right' : 'no longer matches'}` : 'Not saved yet'}</dd>
		</dl>
		{#each view.in_it.unread ?? [] as u, i (i)}<p class="note warn">Couldn't be read: {u}</p>{/each}
		<div>
			<h3>Copies</h3>
			{#each picked.filter((r) => r.error || r.reading) as r (r.run)}<p class="note {r.error ? 'err' : 'info'}" style="margin-bottom: 8px">{r.error ? `${r.name} can't be read: ${r.error}` : `Reading ${r.name}…`}</p>{/each}
			{#each view.copies.slice(0, 20) as c (`${c.system ? 'linked' : 'repository'} ${c.system ?? c.repository} ${c.id}`)}
				<div class="point"><span class="at">{when(c.time)}</span><span class="mono small muted">{c.system ?? c.repository}</span><span class="small muted spacer">{c.size_bytes ? bytes(c.size_bytes) : ''}</span></div>
			{:else}
				<p class="small muted" style="margin: 0">No copies yet.</p>
			{/each}
			{#if view.copies.length > 20}<p class="small muted" style="margin: 8px 0 0">The newest 20 of {view.copies.length}: <span class="mono">pkr settings list</span> shows them all.</p>{/if}
		</div>
		<p class="small muted" style="margin: 0">To bring settings back on this NAS: <a href="/setup?restore=new">Restore settings…</a> On a fresh install, first-run setup offers it.</p>
		{#if msg}<p class="note info" role="status">{msg}</p>{/if}
		{#if err}<p class="note err" role="alert">{err}</p>{/if}
		{#if turningOff}
			{#each plan?.notes ?? [] as n, i (i)}<p class="note warn">{n}</p>{/each}
			{#if planErr}<p class="note err">{planErr}</p>{/if}
			<div class="row" style="gap: 8px"><button class="btn tall" onclick={() => (turningOff = false)}>Keep it on</button><button class="btn tall danger" disabled={readOnly || !plan || busy} onclick={apply}>{busy ? 'Working…' : 'Turn off'}</button></div>
		{:else}
			<div class="row" style="gap: 8px">
				<button class="btn tall" disabled={readOnly} onclick={() => { turningOff = true; msg = ''; err = ''; }}>Turn off…</button>
				<button class="btn tall" onclick={setup}>Edit</button>
				<button class="btn tall" onclick={openSheet}>Recovery sheet…</button>
				<button class="primary" disabled={readOnly || busy} title={names} onclick={() => { busy = true; run().catch((e) => (err = e.message)).finally(() => (busy = false)); }}>Back up now</button>
			</div>
		{/if}
	</section>
{/if}

<style>
	h2 { margin: 0; font-size: 17px; font-weight: 600; }
	h3 { margin: 0 0 6px; font-size: 14px; font-weight: 600; }
	.stack { display: flex; flex-direction: column; gap: 14px; }
	.t2 { margin: 0; color: var(--t2); font-size: 13px; line-height: 1.5; }
	.big-name { margin: 0; font-size: 22px; font-weight: 500; }
	.fields { display: flex; flex-wrap: wrap; gap: 14px; align-items: flex-end; }
	.fld { display: flex; flex-direction: column; gap: 6px; font-size: 13px; font-weight: 500; }
	.fld.grow { flex: 1 1 220px; }
	.fld.num input { width: 110px; }
	.fld input { min-height: 44px; box-sizing: border-box; padding: 0 12px; border-radius: 8px; border: 1px solid var(--bd); background: var(--sf); color: var(--tx); font: inherit; font-size: 14px; }
	.place { display: flex; align-items: flex-start; gap: 12px; padding: 12px 14px; border: 1px solid var(--bd); border-radius: 10px; cursor: pointer; }
	.place.on { border-color: var(--ac); background: var(--as); }
	.place input { width: 18px; height: 18px; margin: 1px 0 0; accent-color: var(--ac); flex: none; }
	.place.off { cursor: default; background: var(--sb); }
	.group { margin: 4px 0 0; }
	.tbl { overflow-x: auto; }
	table { width: 100%; min-width: 440px; border-collapse: collapse; font-size: 13px; }
	thead th { text-align: left; font-size: 12px; font-weight: 500; color: var(--mu); padding: 8px; }
	tbody th { text-align: left; font-weight: 500; padding: 11px 8px; vertical-align: top; }
	tbody tr { border-top: 1px solid var(--bd); }
	td { padding: 11px 8px; vertical-align: top; overflow-wrap: anywhere; }
	.nowrap { white-space: nowrap; }
	.what { display: flex; flex-direction: column; gap: 2px; min-width: 0; overflow-wrap: anywhere; }
	.what strong { font-size: 14px; font-weight: 500; }
	.warn-t { color: var(--wn); }
	.tall { min-height: 44px; }
	.danger { color: var(--er); }
	.primary { display: inline-flex; align-items: center; justify-content: center; min-height: 44px; padding: 0 16px; border-radius: 8px; border: 0; background: var(--ac); color: var(--on); font: inherit; font-weight: 600; cursor: pointer; }
	.primary:disabled, .btn:disabled { opacity: 0.5; cursor: not-allowed; }
	dl.facts.big { font-size: 13px; gap: 8px 16px; }
	dl.facts.big dd { overflow-wrap: anywhere; }
	.point { display: flex; flex-wrap: wrap; gap: 4px 16px; padding: 10px 0; border-top: 1px solid var(--bd); font-size: 13px; }
	.point .at { flex: 0 0 130px; }
	.note { margin: 0; padding: 10px 12px; border-radius: 8px; font-size: 13px; line-height: 1.5; }
	.note.warn { background: var(--ws); color: var(--wn); }
	.note.info { background: var(--as); color: var(--at); }
	.note.err { background: var(--es); color: var(--er); }
	.title-line { display: block; margin-bottom: 4px; }
	.code { margin: 0; padding: 12px 14px; border-radius: 8px; background: var(--code); color: var(--code-tx); font-size: 12px; line-height: 1.6; overflow-x: auto; white-space: pre-wrap; word-break: break-word; }
	.code.stale { opacity: 0.6; }
	.sheet { border: 1px solid var(--bd); border-radius: 8px; background: var(--bg); padding: 20px; display: flex; flex-direction: column; gap: 14px; }
	.sheet .title { font-size: 16px; }
	.part { border-top: 1px solid var(--bd); padding-top: 12px; break-inside: avoid; }
	.part dl { margin: 6px 0 0; display: grid; grid-template-columns: minmax(84px, 130px) minmax(0, 1fr); gap: 6px 16px; font-size: 13px; }
	.part dt { color: var(--mu); }
	.part dd { margin: 0; overflow-wrap: anywhere; white-space: pre-wrap; }
	.part ol { margin: 8px 0 0; padding-left: 20px; font-size: 13px; line-height: 1.6; }
	/* on paper: the sheet alone, in the paper's own colors */
	@media print {
		:global(body:has(#recovery-sheet) *) { visibility: hidden; }
		:global(body:has(#recovery-sheet) .card) { backdrop-filter: none !important; }
		.sheet, .sheet :global(*) { visibility: visible !important; color: CanvasText !important; background: Canvas !important; color-scheme: light; }
		.sheet { position: absolute; left: 0; top: 0; width: 100%; box-sizing: border-box; border: 0; }
	}
</style>
