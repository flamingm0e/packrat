<script>
	// rclone jobs (#115, SyncRcloneJob.dc.html): copy, sync (a dry run first,
	// then a delete guard) or bisync between a pool folder and a remote, or
	// two remotes. Same schedule and job runner as rsync jobs; plan → apply.
	// The page lists the jobs (owner 2026-12-09); this shows the picked
	// one (sel) or the form, in the page's details panel.
	import { onMount } from 'svelte';
	import { api } from '#lib/api.js';
	import { singleDisks } from '#lib/singledisks.js';
	import FolderPicker from '#lib/FolderPicker.svelte';

	// browsing for one end's folder: '' (closed), 'from' or 'to' (owner, 2026-12-07)
	let browsing = $state('');
	// a folder picked on the pools or single disks: its pool or disk, and the folder inside it
	function pickPool(k, p) {
		const pool = pools.filter((x) => p === x.mountpoint || p.startsWith(x.mountpoint.replace(/\/$/, '') + '/')).sort((a, b) => b.mountpoint.length - a.mountpoint.length)[0];
		if (pool) { form[k].base = pool.mountpoint; form[k].sub = p.slice(pool.mountpoint.length).replace(/^\/+/, ''); }
		browsing = '';
	}

	let { jobs = [], readOnly = true, creating = $bindable(false), sel = $bindable(''), editing = $bindable(false), onchange = () => {}, when = (t) => t, status = () => ['', 'idle'] } = $props();
	let remotes = $state([]), pools = $state([]), form = $state(null);
	let plan = $state(null), planned = null, planErr = $state(''), busy = $state(false), result = $state(null), runMsg = $state(''), confirmDelete = $state(false);

	onMount(async () => {
		try { remotes = (await api.remotes()).remotes; } catch { remotes = []; }
		try { pools = (await api.pools()).pools.filter((p) => p.imported && p.mountpoint && p.engine !== 'mergerfs'); } catch { pools = []; }
		pools = [...pools, ...(await singleDisks(pools))];
	});
	$effect(() => { if (creating) { edit(null); creating = false; } });
	$effect(() => { editing = !!form; });
	// the page closes the form when another job or form is opened
	export function close() { form = null; runMsg = ''; confirmDelete = false; }
	const cur = $derived(jobs.find((j) => j.name === sel));
	// an edit that moves the folder restic plans back up after this job (#215)
	const moved = $derived.by(() => {
		if (form?.action !== 'set') return false;
		const was = jobs.find((j) => j.name === form.name);
		const to = endOf(form.to);
		return !!was?.followed_by?.length && was.to.startsWith('/') && to.startsWith('/') && to !== was.to && (form.mode === 'copy' || form.mode === 'sync') && form.to.kind === 'pool';
	});

	const FLAGS = [['--checksum', 'Compare checksums, not sizes and times'], ['--fast-list', 'Fewer API calls on big buckets'], ['--track-renames', 'Moved files aren\'t copied again'], ['--create-empty-src-dirs', 'Copy empty folders too'], ['--ignore-existing', 'Never replace a file that exists'], ['--update', 'Skip files that are newer at the destination']];
	const MODES = [['copy', 'Copy', 'New and changed files go across. Nothing is deleted at the destination.'], ['sync', 'Sync', 'Makes the destination match: files gone from the source are deleted there.'], ['bisync', 'Bisync', 'Two-way: changes on either side go to the other.']];
	// an end is a pool folder (/mount/…) or remote:path
	const parseEnd = (s) => (s.startsWith('/') ? { kind: 'pool', base: pools.find((p) => s === p.mountpoint || s.startsWith(p.mountpoint + '/'))?.mountpoint ?? s, sub: '' } : { kind: 'remote', base: s.split(':')[0], sub: s.split(':').slice(1).join(':') });
	function endOf(e) {
		if (e.kind === 'pool') return e.base.replace(/\/$/, '') + (e.sub.trim() ? '/' + e.sub.trim().replace(/^\/+|\/+$/g, '') : '');
		return `${e.base}:${e.sub.trim().replace(/^\/+/, '')}`;
	}
	function edit(j) {
		result = null; plan = null; planErr = ''; confirmDelete = false;
		if (j) {
			const f = parseEnd(j.from), t = parseEnd(j.to);
			if (f.kind === 'pool') f.sub = j.from.slice(f.base.length).replace(/^\//, '');
			if (t.kind === 'pool') t.sub = j.to.slice(t.base.length).replace(/^\//, '');
			form = { action: 'set', name: j.name, mode: j.mode, from: f, to: t, every: j.every, time: j.time || '02:30', enabled: j.enabled, bwlimit: j.bwlimit || '', transfers: j.transfers || 4, guard: j.guard || 50, excludes: j.excludes.join('\n'), flags: Object.fromEntries(j.flags.map((f) => [f, true])), backupNew: false };
		} else {
			form = { action: 'create', name: '', mode: 'copy', from: { kind: 'pool', base: pools[0]?.mountpoint ?? '', sub: '' }, to: { kind: 'remote', base: remotes[0]?.name ?? '', sub: '' }, every: 'daily', time: '02:30', enabled: true, bwlimit: '', transfers: 4, guard: 50, excludes: '', flags: {} };
		}
	}
	function request() {
		if (confirmDelete && cur) return { action: 'delete', name: cur.name };
		if (!form || !form.name.trim() || !form.from.base || !form.to.base) return null;
		return {
			action: form.action, name: form.name.trim(),
			rclone: { name: form.name.trim(), mode: form.mode, from: endOf(form.from), to: endOf(form.to), every: form.every, time: form.every === 'daily' ? form.time : '', enabled: form.enabled,
				bwlimit: form.bwlimit.trim(), transfers: parseInt(form.transfers) || 0, guard: form.mode === 'sync' ? parseInt(form.guard) || 0 : 0,
				excludes: form.excludes.split('\n').map((s) => s.trim()).filter(Boolean), flags: Object.keys(form.flags).filter((k) => form.flags[k]) },
			...(moved && form.backupNew ? { backup_new_folder: true } : {})
		};
	}
	// planning: the form changed and its preview hasn't come back, so Save
	// would send the previous request (#261)
	let timer, seq = 0, planning = $state(false);
	$effect(() => {
		const q = request();
		clearTimeout(timer);
		if (!q) { seq++; plan = null; planned = null; planErr = ''; planning = false; return; }
		const n = ++seq;
		planning = true;
		timer = setTimeout(async () => {
			try { const p = await api.planSync(q); if (n === seq) { plan = p; planned = q; planErr = ''; planning = false; } }
			catch (e) { if (n === seq) { plan = null; planned = null; planErr = e.message; planning = false; } }
		}, 400);
		return () => clearTimeout(timer);
	});
	async function apply() {
		// never save something other than what the form shows
		if (planning || JSON.stringify(request()) !== JSON.stringify(planned)) return;
		busy = true; result = null;
		try {
			const r = await api.applySync({ ...planned, revision: plan.revision });
			result = r;
			if (r.ok) { sel = planned.action !== 'delete' ? planned.name : ''; form = null; plan = null; confirmDelete = false; onchange(); }
		} catch (e) { result = { ok: false, error: e.message }; }
		busy = false;
	}
	async function runNow() {
		runMsg = '';
		try { const j = await api.runJob({ task: 'rsync', pool: cur.name, revision: cur.revision }); runMsg = `Started job ${j.id}. Follow it on the Jobs page.`; setTimeout(onchange, 5000); }
		catch (e) { runMsg = e.message; }
	}
</script>

{#if form}
	<section class="card stack" aria-labelledby="rf-h">
		<h2 id="rf-h">{form.action === 'create' ? 'New rclone job' : `Edit ${form.name}`}</h2>
		<label class="fld">Name<input class="mono" bind:value={form.name} disabled={form.action === 'set'} placeholder="photos-offsite" spellcheck="false" /></label>
		{#each [['from', 'From'], ['to', 'To']] as [k, label] (k)}
			<div class="fld">{label}
				<div class="row endrow">
					<select bind:value={form[k].kind} onchange={() => { form[k].base = form[k].kind === 'pool' ? pools[0]?.mountpoint ?? '' : remotes[0]?.name ?? ''; form[k].sub = ''; }}><option value="pool">Folder on this NAS</option><option value="remote">Remote</option></select>
					<select bind:value={form[k].base}>
						{#if form[k].kind === 'pool'}{#each pools as p (p.name)}<option value={p.mountpoint} disabled={p.ro && (k === 'to' || form.mode === 'bisync')}>{p.mountpoint} ({p.engine === 'disk' ? 'single disk' : p.name})</option>{/each}
						{:else}{#each remotes as r (r.name)}<option value={r.name}>{r.name} ({r.type})</option>{/each}{/if}
					</select>
					<span class="mono muted">{form[k].kind === 'pool' ? '/' : ':'}</span>
					<input class="mono grow" bind:value={form[k].sub} placeholder={form[k].kind === 'pool' ? 'photos' : 'nas-photos'} spellcheck="false" />
					<button class="btn tall" disabled={!form[k].base} onclick={() => (browsing = browsing === k ? '' : k)}>Browse…</button>
				</div>
				{#if browsing === k}
					{#key form[k].kind + form[k].base}
						{#if form[k].kind === 'pool'}
							<FolderPicker value={endOf(form[k])} allowNew={k === 'to'} write={k === 'to' || form.mode === 'bisync'} action="Use this folder" onpick={(p) => pickPool(k, p)} oncancel={() => (browsing = '')} />
						{:else}
							<FolderPicker remote={form[k].base} value={form[k].sub} allowNew={k === 'to'} action="Use this folder" onpick={(p) => { form[k].sub = p; browsing = ''; }} oncancel={() => (browsing = '')} />
						{/if}
					{/key}
				{/if}
				<span class="small muted mono">{endOf(form[k])}</span>
			</div>
		{/each}
		{#if !remotes.length}<p class="note warn">No remotes yet: add one under <a href="/storage/remotes">Storage › Remotes</a>.</p>{/if}
		<div class="modes" role="radiogroup" aria-label="Mode">
			{#each MODES as [k, l, d] (k)}<button role="radio" aria-checked={form.mode === k} onclick={() => (form.mode = k)}><strong>{l}</strong><span class="small">{d}</span></button>{/each}
		</div>
		<div class="fields">
			<label class="fld">When<select bind:value={form.every}><option value="manual">Manual</option><option value="hourly">Every hour</option><option value="6h">Every 6 hours</option><option value="daily">Daily</option></select></label>
			{#if form.every === 'daily'}<label class="fld">At<input class="mono short" bind:value={form.time} /></label>{/if}
			<label class="fld">Bandwidth limit<input class="mono short" bind:value={form.bwlimit} placeholder="none" /></label>
			<label class="fld">Transfers<input class="mono short" type="number" min="1" max="32" bind:value={form.transfers} /></label>
			{#if form.mode === 'sync'}<label class="fld">Stop past deletions<input class="mono short" type="number" min="1" bind:value={form.guard} /></label>{/if}
			<label class="check"><input type="checkbox" bind:checked={form.enabled} /> On</label>
		</div>
		<label class="fld">Leave out (one pattern per line)<textarea class="mono" rows="2" bind:value={form.excludes} placeholder={'*.tmp\n.Trash-*/**'}></textarea></label>
		<div class="fld">Options
			<div class="flags">{#each FLAGS as [f, d] (f)}<label class="check" title={d}><input type="checkbox" bind:checked={form.flags[f]} /> <span class="mono small">{f}</span> <span class="small muted">{d}</span></label>{/each}</div>
		</div>
		{#if moved}<label class="check"><input type="checkbox" bind:checked={form.backupNew} /> Back up the new folder instead (in {jobs.find((j) => j.name === form.name)?.followed_by.join(', ')})</label>{/if}
		{#each plan?.warnings ?? [] as w, i (i)}<p class="note warn">{w}</p>{/each}
		{#each plan?.notes ?? [] as w, i (i)}<p class="note info">{w}</p>{/each}
		{#if planErr}<p class="note err">{planErr}</p>{/if}
		{#if plan}<pre class="mono code">{plan.commands.join('\n')}</pre><div class="mono small muted">Same thing from a terminal: <span style="color: var(--tx)">{plan.pkr}</span></div>{/if}
		{#if result && !result.ok}<p class="note err">{result.error}</p>{/if}
		<div class="row" style="gap: 8px"><button class="btn big" onclick={() => (form = null)}>Cancel</button><button class="primary big2" disabled={readOnly || !plan || busy || planning} onclick={apply}>{busy ? 'Working…' : form.action === 'create' ? 'Create the job' : 'Save'}</button></div>
	</section>
{/if}

{#if cur && !form}
	<section class="card detail" aria-labelledby="rd-h">
		<div class="row" style="align-items: flex-start">
			<div style="min-width: 0"><div class="small muted">rclone · {cur.mode}</div><h2 id="rd-h" class="mono big-name">{cur.name}</h2></div>
			<span class="pill {status(cur)[1]} spacer">{status(cur)[0]}</span>
		</div>
		<dl class="facts big">
			<dt>From</dt><dd class="mono">{cur.from}</dd>
			<dt>To</dt><dd class="mono">{cur.to}</dd>
			<dt>Schedule</dt><dd>{cur.schedule}{cur.enabled ? '' : ' · off'}{cur.next ? ` · next ${when(cur.next)}` : ''}</dd>
			{#if cur.excludes.length}<dt>Leaves out</dt><dd class="mono">{cur.excludes.join(', ')}</dd>{/if}
			<dt>Runs</dt><dd class="mono small">{cur.command}</dd>
			{#if cur.followed_by?.length}<dt>Then</dt><dd>{#each cur.followed_by as p, i (p)}{i ? ', ' : ''}restic plan <a class="mono" href="/backups?plan={encodeURIComponent(p)}">{p}</a>{/each} backs up the folder when this job finishes OK</dd>{/if}
			<dt>Last run</dt><dd>{cur.last ? `${when(cur.last.finished)} · ${cur.last.result || cur.last.state}` : 'Not run yet'}</dd>
		</dl>
		{#if runMsg}<p class="note info" role="status">{runMsg}</p>{/if}
		{#if confirmDelete}
			<p class="note warn">Delete the job <strong>{cur.name}</strong>? It stops; the files already copied stay, on both sides.</p>
			{#each (plan?.notes ?? []).filter((n) => n.startsWith('The restic plan')) as n, i (i)}<p class="note info">{n}</p>{/each}
			<div class="row" style="gap: 8px"><button class="btn big" onclick={() => (confirmDelete = false)}>Keep the job</button><button class="primary big2 danger-btn" disabled={readOnly || !plan || busy || planning} onclick={apply}>{busy ? 'Working…' : `Delete ${cur.name}`}</button></div>
		{:else}
			<div class="row" style="gap: 8px">
				<button class="btn danger" disabled={readOnly} onclick={() => { confirmDelete = true; result = null; }}>Delete job…</button>
				<span class="spacer"></span>
				<button class="btn" onclick={() => edit(cur)}>Edit job</button>
				<button class="primary" disabled={readOnly} onclick={runNow}>{cur.mode === 'sync' && !cur.checked ? 'Run the dry run' : 'Run now'}</button>
			</div>
		{/if}
	</section>
{/if}

<style>
	h2 { margin: 0 0 8px; font-size: 16px; font-weight: 600; }
	.stack { display: flex; flex-direction: column; gap: 14px; }
	.fields { display: flex; flex-wrap: wrap; gap: 16px; align-items: flex-end; }
	.fld { display: flex; flex-direction: column; gap: 6px; font-size: 13px; font-weight: 500; }
	.fld input, .fld textarea, .fld select, .endrow select { min-height: 40px; box-sizing: border-box; padding: 0 10px; border-radius: 8px; border: 1px solid var(--bd); background: var(--sf); color: var(--tx); font: inherit; font-size: 14px; }
	.fld textarea { padding: 8px 10px; }
	.fld input.short { width: 100px; }
	.tall { min-height: 40px; }
	.endrow { gap: 6px; flex-wrap: wrap; }
	.grow { flex: 1 1 160px; }
	.modes { display: grid; grid-template-columns: repeat(auto-fit, minmax(180px, 1fr)); gap: 10px; }
	.modes button { display: flex; flex-direction: column; gap: 4px; text-align: left; padding: 12px 14px; border-radius: 10px; border: 1px solid var(--bd); background: var(--sf); color: var(--tx); font: inherit; cursor: pointer; margin: 1px; }
	.modes button[aria-checked='true'] { border: 2px solid var(--ac); background: var(--as); margin: 0; }
	.modes .small { color: var(--t2); line-height: 1.4; }
	.flags { display: grid; grid-template-columns: repeat(auto-fit, minmax(300px, 1fr)); gap: 2px 16px; font-weight: 400; }
	.check { display: flex; align-items: center; gap: 8px; font-size: 13px; font-weight: 400; min-height: 32px; }
	.detail { display: flex; flex-direction: column; gap: 14px; }
	.big-name { margin: 0; font-size: 22px; font-weight: 500; }
	dl.facts.big { font-size: 13px; gap: 8px 16px; }
	.note { margin: 0; padding: 10px 12px; border-radius: 8px; font-size: 13px; line-height: 1.45; }
	.note.warn { background: var(--ws); color: var(--wn); }
	.note.info { background: var(--as); color: var(--at); }
	.note.err { background: var(--es); color: var(--er); }
	.code { margin: 0; padding: 12px 14px; border-radius: 8px; background: var(--code); color: var(--code-tx); font-size: 12px; line-height: 1.6; overflow-x: auto; white-space: pre-wrap; word-break: break-all; }
	.primary { display: inline-flex; align-items: center; justify-content: center; min-height: 40px; padding: 0 16px; border-radius: 8px; border: 0; background: var(--ac); color: var(--on); font: inherit; font-weight: 600; cursor: pointer; }
	.primary:disabled, .btn:disabled { opacity: 0.5; cursor: not-allowed; }
	.danger { color: var(--er); }
	.danger-btn { background: var(--es); color: var(--er); border: 1px solid var(--er); }
	.big { min-height: 44px; flex: 1; }
	.big2 { flex: 2; min-height: 44px; }
</style>
