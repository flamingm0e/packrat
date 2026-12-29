<script>
	// A restore point of a restic repository, browsed folder by folder and
	// restored from (Phase 13, owner 2026-12-16; design
	// canvas/restic-restore/RestoreBrowse; Q25-Q30): admins only; each folder
	// is read from the repository when it's opened and kept; items are
	// compared with the NAS now; one item downloads (a folder as a .zip);
	// a restore is reviewed (size, where it downloads from, room, the
	// staging folder), then runs as a job, never overwriting.
	import { untrack } from 'svelte';
	import { api, resticDumpURL } from '#lib/api.js';
	import { bytes } from '#lib/format.js';
	import FolderPicker from '#lib/FolderPicker.svelte';

	let { repo, snapshots = [], start = '', readOnly = true, when = (t) => t ?? '—', onclose } = $props();

	// the restore point opened first; picked anew in the page after
	let snap = $state(untrack(() => start || snapshots[0]?.id || '')), dir = $state(''), nodes = $state([]), loading = $state(false), err = $state('');
	let picked = $state({}), step = $state('browse'), toOther = $state(false), toDir = $state(''), choosing = $state(false);
	let plan = $state(null), planErr = $state(''), planning = $state(false), busy = $state(false), started = $state(null);
	const cur = $derived(snapshots.find((s) => s.id === snap));
	const cloud = $derived(repo.repo.kind !== 'local');
	// the snapshot's own folders are its top
	// (an archive another Borg client made may not say: then it's opened at /)
	const topOf = (s) => (s?.paths.length === 1 ? s.paths[0] : s && !s.paths.length ? '/' : '');
	const tops = $derived((cur?.paths ?? []).map((p) => ({ name: p, path: p, dir: true, now: '' })));
	// the name, not repo: the page's refresh makes a new object of the same
	// repository, which must not drop the picks or the review
	const repoName = $derived(repo.name);
	let seq = 0;
	$effect(() => {
		const name = repoName, s = snap, d = dir, n = ++seq;
		picked = {}; step = 'browse'; plan = null; err = '';
		// The rows go at once, not when the answer comes: until then they'd
		// be the last restore point's or folder's, and a pick, a download
		// or a restore would take them from this one (#380).
		nodes = [];
		if (!s || !d) { loading = false; return; }
		loading = true;
		api.resticLs(name, s, d).then((r) => { if (n === seq) nodes = r.nodes; }).catch((e) => { if (n === seq) { nodes = []; err = e.message; } }).finally(() => { if (n === seq) loading = false; });
	});
	// a restore point picked anew starts at its top
	function pickSnap(id) { snap = id; dir = topOf(snapshots.find((s) => s.id === id)); }
	$effect(() => { if (cur && !dir) dir = topOf(cur); });
	const shown = $derived(dir ? nodes : tops);
	const crumbs = $derived(dir ? dir.split('/').filter(Boolean).map((n, i, a) => ({ label: n, to: '/' + a.slice(0, i + 1).join('/') })) : []);
	const chosen = $derived(Object.keys(picked).filter((k) => picked[k]));
	const one = $derived(chosen.length === 1 ? shown.find((x) => x.path === chosen[0]) : null);
	const nowTag = { gone: ['Gone', 'warn'], different: ['Different', 'info'], same: ['Same', 'idle'] };

	async function review() {
		step = 'review'; plan = null; planErr = ''; started = null;
		if (toOther && !toDir) return; // a folder is picked first
		planning = true;
		try { plan = await api.planResticRestore({ repository: repo.name, snapshot: snap, paths: chosen, to: toOther ? toDir : '' }); }
		catch (e) { planErr = e.message; }
		planning = false;
	}
	// a new target reviews again (only the target: not step, or it'd loop)
	$effect(() => { toOther; toDir; untrack(() => { if (step === 'review') review(); }); });
	async function apply() {
		busy = true; planErr = '';
		try { const r = await api.applyResticRestore({ repository: repo.name, snapshot: snap, paths: chosen, to: toOther ? toDir : '', revision: plan.revision }); started = r.job; step = 'browse'; picked = {}; }
		catch (e) { planErr = e.message; }
		busy = false;
	}
</script>

<section class="card detail" aria-labelledby="rb-h">
	<div class="small muted"><button class="linkish" onclick={() => onclose?.()}>{repo.name}</button> / Restore points</div>
	<div class="row" style="align-items: flex-end; flex-wrap: wrap; gap: 12px">
		<div style="min-width: 0; flex: 1 1 280px">
			<h2 id="rb-h" class="big-name">{cur ? when(cur.time) : 'Restore point'} <span class="mono small muted">{snap}</span></h2>
			{#if cur}<p class="small muted" style="margin: 4px 0 0">{cur.plan ? `Plan ${cur.plan}` : `Another ${repo.repo.program === 'borg' ? 'Borg' : 'restic'} client (${cur.host})`} · <span class="mono">{cur.paths.join(', ') || cur.archive}</span>{cur.files ? ` · ${cur.files.toLocaleString()} files` : ''}</p>{/if}
		</div>
		<label class="fld small">Restore point
			<select value={snap} onchange={(e) => pickSnap(e.currentTarget.value)}>
				{#each snapshots as s (s.id)}<option value={s.id}>{when(s.time)} · {s.plan || 'other'}</option>{/each}
			</select>
		</label>
	</div>
	<p class="note info" style="margin: 0">Read-only{cloud ? `, from ${repo.where.split(' · ')[0]}: each folder is listed when you open it (a few seconds), then kept on the NAS, so going back is instant` : ''}. Nothing is downloaded until you download or restore.</p>
	{#if started}<p class="note ok row" role="status" style="gap: 12px; margin: 0"><span>Started job {started.id}: {started.title}.</span><a class="btn" style="margin-left: auto" href="/jobs">Jobs</a></p>{/if}

	<nav aria-label="Folder" class="crumbs mono small">
		<button onclick={() => (dir = topOf(cur))}>/</button>
		{#each crumbs as c (c.to)}<span class="muted" aria-hidden="true">/</span><button onclick={() => (dir = c.to)} aria-current={c.to === dir ? 'page' : undefined}>{c.label}</button>{/each}
	</nav>
	{#if chosen.length && !loading}
		<div class="selbar row">
			<strong>{chosen.length} {chosen.length === 1 ? 'item' : 'items'} picked</strong>
			<span style="margin-left: auto"></span>
			{#if one}<a class="ghost" href={resticDumpURL(repo.name, snap, one.path)}>{one.dir ? 'Download .zip' : 'Download'}</a>{:else}<span class="small muted">Download one item at a time</span>{/if}
			<button class="primary" disabled={readOnly} onclick={review}>Restore…</button>
		</div>
	{/if}
	{#if err}<p class="note err">{err}</p>{/if}
	<div class="scroll">
		<table class="tbl">
			<thead><tr><th><span class="sr">Pick</span></th><th>Name</th><th>Modified</th><th>Owner</th><th style="text-align: right">Size</th><th>Now</th></tr></thead>
			<tbody>
				{#each shown as n (n.path)}
					<tr>
						<td><input type="checkbox" aria-label="Pick {n.name}" disabled={loading} bind:checked={picked[n.path]} /></td>
						<td class="mono">{#if n.dir}<button class="linkish mono" onclick={() => (dir = n.path)}>{n.name}/</button>{:else}{n.name}{/if}</td>
						<td class="muted">{n.mtime && !n.mtime.startsWith('0001') ? when(n.mtime) : ''}</td>
						<td class="mono small muted">{n.mtime?.startsWith('0001') ? '' : `${n.user || (n.uid ?? 0)}:${n.group || (n.gid ?? 0)}`}</td>
						<td class="muted" style="text-align: right">{n.dir ? '' : bytes(n.size)}</td>
						<td>{#if nowTag[n.now]}<span class="pill {nowTag[n.now][1]}">{nowTag[n.now][0]}</span>{/if}</td>
					</tr>
				{:else}
					<tr><td colspan="6" class="muted">{loading ? 'Reading the folder…' : 'Empty'}</td></tr>
				{/each}
			</tbody>
		</table>
	</div>
	<p class="small muted" style="margin: 0"><strong>Now</strong> compares with the same path on the NAS: Gone (deleted since), Different, Same.</p>

	{#if step === 'review'}
		<div class="review stack" aria-label="Restore">
			<h3>Restore {chosen.length} {chosen.length === 1 ? 'item' : 'items'}{plan ? ` · ${bytes(plan.bytes)}` : ''}</h3>
			<fieldset class="where">
				<legend>Where to</legend>
				<label class="check"><input type="radio" name="rto" checked={!toOther} onchange={() => (toOther = false)} /> Where {chosen.length === 1 ? 'it was' : 'they were'}. A name that's taken gets “(restored)”, so nothing is overwritten.</label>
				<label class="check"><input type="radio" name="rto" checked={toOther} onchange={() => { toOther = true; choosing = !toDir; }} /> Another folder on a pool or single disk{toDir ? ':' : '…'} {#if toDir}<span class="mono">{toDir}</span> <button class="linkish" onclick={() => (choosing = true)}>Change…</button>{/if}</label>
			</fieldset>
			{#if toOther && choosing}<FolderPicker value={toDir} write owners action="Restore into this folder" onpick={(p) => { toDir = p; choosing = false; }} oncancel={() => { choosing = false; if (!toDir) toOther = false; }} />{/if}
			{#if planning}<p class="small muted">Working out the size and the room…</p>{/if}
			{#if planErr}<p class="note err">{planErr}</p>{/if}
			{#if plan}
				{#each plan.warnings ?? [] as w, i (i)}<p class="note warn">{w}</p>{/each}
				{#each plan.notes ?? [] as n, i (i)}<p class="note info">{n}</p>{/each}
				<pre class="mono code">{plan.commands.join('\n')}</pre>
				<div class="mono small muted">Same thing from a terminal: <span style="color: var(--tx)">{plan.pkr}</span></div>
			{/if}
			<div class="row" style="gap: 8px">
				<button class="btn big" onclick={() => (step = 'browse')}>Back</button>
				<button class="primary big2" disabled={readOnly || !plan || planning || busy} onclick={apply}>{busy ? 'Starting…' : 'Restore'}</button>
			</div>
			{#if readOnly}<p class="small muted" style="margin: 0">Read-only mode: you can browse and download; restoring needs managing mode.</p>{/if}
		</div>
	{/if}
</section>

<style>
	h2 { margin: 0; font-size: 20px; font-weight: 500; }
	h3 { margin: 0; font-size: 15px; font-weight: 600; }
	.detail, .stack { display: flex; flex-direction: column; gap: 14px; }
	.big-name { margin: 0; }
	.fld { display: flex; flex-direction: column; gap: 6px; font-size: 13px; font-weight: 500; }
	.fld select { min-height: 36px; padding: 0 8px; border-radius: 8px; border: 1px solid var(--bd); background: var(--sf); color: var(--tx); font: inherit; font-size: 13px; }
	.crumbs { display: flex; flex-wrap: wrap; gap: 6px; align-items: center; }
	.crumbs button, .linkish { border: 0; background: transparent; color: var(--ac); font: inherit; cursor: pointer; padding: 0; }
	.crumbs button[aria-current] { color: var(--tx); }
	.selbar { gap: 8px; padding: 8px 8px 8px 16px; border-radius: 12px; background: var(--tx); color: var(--bg); flex-wrap: wrap; }
	.selbar .ghost { color: inherit; border: 1px solid currentColor; }
	.ghost { display: inline-flex; align-items: center; min-height: 36px; padding: 0 14px; border-radius: 8px; border: 1px solid var(--bd); background: transparent; color: var(--tx); font: inherit; cursor: pointer; text-decoration: none; }
	.scroll { overflow-x: auto; }
	.tbl { width: 100%; border-collapse: collapse; font-size: 13px; }
	.tbl th { text-align: left; font-weight: 500; color: var(--mu); padding: 6px 8px; }
	.tbl td { padding: 8px; border-top: 1px solid var(--bd); }
	.tbl input[type='checkbox'] { width: 18px; height: 18px; margin: 0; accent-color: var(--ac); }
	.sr { position: absolute; width: 1px; height: 1px; overflow: hidden; clip: rect(0 0 0 0); }
	.review { padding: 16px; border-radius: 12px; background: var(--sb); }
	.where { margin: 0; padding: 0; border: 0; display: flex; flex-direction: column; gap: 8px; font-size: 13px; }
	.where legend { padding: 0 0 6px; color: var(--t2); }
	.check { display: flex; gap: 8px; align-items: flex-start; }
	.check input { margin-top: 3px; }
	.note { margin: 0; padding: 10px 12px; border-radius: 8px; font-size: 13px; line-height: 1.45; }
	.note.warn { background: var(--ws); color: var(--wn); }
	.note.info { background: var(--as); color: var(--at); }
	.note.err { background: var(--es); color: var(--er); }
	.note.ok { background: var(--os); color: var(--ok); }
	.code { margin: 0; padding: 12px 14px; border-radius: 8px; background: var(--code); color: var(--code-tx); font-size: 12px; line-height: 1.6; overflow-x: auto; white-space: pre-wrap; word-break: break-word; }
	.primary { display: inline-flex; align-items: center; justify-content: center; min-height: 40px; padding: 0 16px; border-radius: 8px; border: 0; background: var(--ac); color: var(--on); font: inherit; font-weight: 600; cursor: pointer; }
	.primary:disabled { opacity: 0.5; cursor: not-allowed; }
	.big { min-height: 44px; flex: 1; }
	.big2 { flex: 2; min-height: 44px; }
</style>
