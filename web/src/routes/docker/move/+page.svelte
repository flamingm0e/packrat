<script>
	// Move a stack to a pool (owner, 2026-12-22): its folder, or Dockge's
	// whole stacks folder (?folder=1). Never needed: a stack works from
	// where it is. The place is picked as in New stack; the review shows
	// what is copied, what changes and what stays. A job does the rest.
	import { onMount } from 'svelte';
	import { goto } from '$app/navigation';
	import { page } from '$app/state';
	import { api } from '#lib/api.js';
	import { bytes } from '#lib/format.js';
	import { singleDisks } from '#lib/singledisks.js';
	import StackPlace from '#lib/StackPlace.svelte';

	let mode = $state('read-only'), error = $state('');
	let stack = $state(null), pools = $state([]);
	let poolName = $state(''), place = $state({ dir: '' });
	let plan = $state(null), planErr = $state(''), planning = $state(false), busy = $state(false), applyErr = $state('');

	const name = $derived(page.url.searchParams.get('stack') ?? '');
	const whole = $derived(page.url.searchParams.get('folder') === '1');
	const stackName = $derived(whole ? 'stacks' : name || 'stack');
	const back = $derived(`/docker?stack=${encodeURIComponent(name)}`);
	const title = $derived(whole ? `Move ${name}'s stacks folder` : `Move ${name}`);
	const from = $derived(whole ? stack?.stacks_dir : stack?.dir);

	onMount(async () => {
		try {
			const [d, p, st] = await Promise.all([api.docker(), api.pools(), api.authState()]);
			mode = st.mode;
			stack = d.stacks.find((s) => s.name === name);
			if (!stack) { error = `There is no stack called ${name}.`; return; }
			const l = p.pools.filter((x) => x.imported && x.mountpoint && ['zfs', 'btrfs', 'snapraid', 'mdadm', 'mergerfs'].includes(x.engine));
			for (const x of await singleDisks(l)) l.push({ ...x, no: x.fat ? 'exFAT and FAT keep no permissions' : x.ro ? 'mounted read-only' : '' });
			pools = l;
			poolName = (l.find((x) => x.engine === 'zfs') ?? l.find((x) => x.engine === 'btrfs') ?? l.find((x) => !x.no))?.name ?? '';
		} catch (e) { error = e.message; }
	});
	$effect(() => {
		const f = (e) => { mode = e.detail; };
		window.addEventListener('packrat:mode', f);
		return () => window.removeEventListener('packrat:mode', f);
	});
	const readOnly = $derived(mode === 'read-only');
	const pool = $derived(pools.find((p) => p.name === poolName));

	let timer, seq = 0, planned = null;
	$effect(() => {
		const q = stack?.managed && place.dir ? { action: 'move', name, ...place, stacks_folder: whole } : null;
		clearTimeout(timer);
		const n = ++seq;
		if (!q) { plan = null; planned = null; planErr = ''; planning = false; return; }
		planning = true;
		timer = setTimeout(async () => {
			try { const p = await api.planStack(q); if (n === seq) { plan = p; planned = q; planErr = ''; } }
			catch (e) { if (n === seq) { plan = null; planned = null; planErr = e.message; } }
			if (n === seq) planning = false;
		}, 500);
		return () => clearTimeout(timer);
	});
	async function move() {
		busy = true; applyErr = '';
		try {
			const r = await api.applyStack({ ...planned, revision: plan.revision });
			if (r.ok) { await goto(back); return; }
			applyErr = r.error;
		} catch (e) { applyErr = e.message; }
		busy = false;
	}
	const mv = $derived(plan?.move);
</script>

<div class="page narrow">
	<header>
		<a href={back} class="small">← Docker</a>
		<h1>{title}</h1>
		<p class="muted" style="margin: 6px 0 0">Copies {#if from}<span class="mono">{from}</span>{:else}the folder{/if} to a pool or a single disk and starts {whole ? 'the stacks' : 'the stack'} from there. You don't have to: {whole ? 'they work' : 'it works'} from where {whole ? 'they are' : 'it is'} for as long as you like. The old folder stays until you delete it.</p>
	</header>
	{#if error}<div class="banner err" role="alert">{error}</div>{/if}
	{#if stack && !stack.managed}<p class="note info">Packrat doesn't manage {name} yet. <a href={back}>Adopt it first</a>.</p>{/if}
	{#if readOnly && stack}<p class="note info">Read-only mode: you can pick a place and see the review; switch to managing to move it.</p>{/if}

	{#if stack?.managed}
	<section aria-labelledby="where-h" class="card stack">
		<h2 id="where-h">Where it goes</h2>
		<label class="fl">Pool or disk
			<select bind:value={poolName}>
				{#each pools as p (p.name)}<option value={p.name} disabled={!!p.no}>{p.name} · {({ zfs: 'ZFS', btrfs: 'Btrfs', snapraid: 'SnapRAID', mdadm: 'mdadm', mergerfs: 'mergerfs', disk: 'single disk' })[p.engine]} · {p.no || `${bytes(p.size_bytes - p.used_bytes)} free`}</option>{/each}
			</select>
		</label>
		<StackPlace {pool} {stackName} {whole} bind:place />
	</section>

	<section aria-labelledby="rev-h" class="card stack" style="gap: 12px">
		<div class="row" style="gap: 10px; align-items: baseline"><h2 id="rev-h">Review</h2>{#if planning}<span class="small muted" role="status">Checking…</span>{/if}</div>
		{#if planErr}<p class="note err" role="alert">{planErr}</p>{/if}
		{#if mv}
			<dl class:stale={planning}>
				<dt>From</dt><dd class="mono">{mv.from}</dd>
				<dt>To</dt><dd class="mono">{mv.to}</dd>
				<dt>Copies</dt><dd>{mv.partial ? 'more than ' : ''}{bytes(mv.bytes)} in {mv.files} {mv.files === 1 ? 'file' : 'files'} · {bytes(mv.free)} free there</dd>
				{#if whole}<dt>Stacks</dt><dd class="mono">{mv.stacks.join(', ') || 'none yet'}</dd>{/if}
				<dt>Stops briefly</dt><dd class={mv.stopped?.length ? 'mono' : ''}>{mv.stopped?.join(', ') ?? 'nothing: no containers run'}</dd>
				{#if mv.stays?.length}<dt>Stays where it is</dt><dd class="mono">{#each mv.stays as s (s)}<div>{s}</div>{/each}</dd>{/if}
				{#if mv.volumes?.length}<dt>Docker volumes</dt><dd><span class="mono">{mv.volumes.join(', ')}</span> (not moved)</dd>{/if}
			</dl>
			{#each plan.warnings ?? [] as w, i (i)}<p class="note warn">{w}</p>{/each}
			{#each mv.changes ?? [] as c (c.file)}
				<div class="stack" style="gap: 6px"><span class="small">What changes in <span class="mono">{c.file}</span></span><pre class="mono code">{c.diff.join('\n')}</pre></div>
			{:else}<p class="small muted" style="margin: 0">No file changes: the compose files use no full paths in the old folder.</p>{/each}
			{#each plan.notes ?? [] as n, i (i)}<p class="note info">{n}</p>{/each}
			<div class="small muted">What Packrat will run</div>
			<pre class="mono code" class:stale={planning}>{plan.commands.join('\n')}</pre>
			<div class="mono small muted" style="overflow-wrap: anywhere">Same thing from a terminal: <span style="color: var(--tx)">{plan.pkr}</span></div>
		{/if}
		{#if applyErr}<p class="note err" role="alert">{applyErr}</p>{/if}
		<div class="row" style="gap: 8px">
			<a class="btn big" href={back}>Keep it where it is</a>
			<button class="primary big2" disabled={readOnly || !plan || planning || busy} onclick={move}>{busy ? 'Working…' : 'Move'}</button>
		</div>
	</section>
	{/if}
</div>

<style>
	.narrow { max-width: 980px; }
	h1 { margin: 6px 0 0; font-size: 28px; font-weight: 700; letter-spacing: -0.02em; }
	h2 { margin: 0; font-size: 16px; font-weight: 600; }
	.stack { display: flex; flex-direction: column; gap: 14px; }
	.fl { display: flex; flex-direction: column; gap: 6px; font-size: 13px; font-weight: 500; }
	.fl > select { min-height: 40px; box-sizing: border-box; padding: 0 10px; border-radius: 8px; border: 1px solid var(--bd); background: var(--sf); color: var(--tx); font-size: 14px; }
	dl { display: grid; grid-template-columns: max-content minmax(0, 1fr); gap: 8px 16px; margin: 0; font-size: 14px; }
	dt { color: var(--mu); }
	dd { margin: 0; overflow-wrap: anywhere; }
	.stale { opacity: 0.6; }
	.note { margin: 0; padding: 10px 12px; border-radius: 8px; font-size: 13px; line-height: 1.45; }
	.note.warn { background: var(--ws); color: var(--wn); }
	.note.info { background: var(--as); color: var(--at); }
	.note.err { background: var(--es); color: var(--er); }
	.code { margin: 0; padding: 12px 14px; border-radius: 8px; background: var(--code); color: var(--code-tx); font-size: 12px; line-height: 1.6; overflow-x: auto; white-space: pre-wrap; word-break: break-word; }
	.code.stale { opacity: 0.6; }
	.primary { min-height: 40px; padding: 0 16px; border-radius: 8px; border: 0; background: var(--ac); color: var(--on); font: inherit; font-weight: 600; cursor: pointer; }
	.primary:disabled { opacity: 0.5; cursor: not-allowed; }
	.big { min-height: 44px; flex: 1; display: inline-flex; align-items: center; justify-content: center; text-decoration: none; }
	.big2 { flex: 2; min-height: 44px; }
</style>
