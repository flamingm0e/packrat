<script>
	// One copy sent back from a linked system as a new dataset (Phase 20;
	// design: the linked-copies canvas, Back.dc.html). Plan → review → a job.
	import { api } from '#lib/api.js';
	import { size } from '#lib/format.js';

	// system: where the copies are; datasets: its held datasets to choose
	// from; plan: the plan here that sends them ('' none); start: the copy
	// picked, { dataset, copy }
	let { system, datasets = [], plan = '', start, pools = [], readOnly = true, when = (t) => t ?? '—', onclose = () => {}, onstarted = () => {} } = $props();
	const init = start; // the form opens on it, and is the person's from then on
	let ds = $state(init.dataset), copy = $state(init.copy), pool = $state(''), name = $state(''), named = false;
	let pv = $state(null), planned = null, err = $state(''), planning = $state(false), busy = $state(false), failed = $state('');

	const cur = $derived(datasets.find((d) => d.name === ds) ?? datasets[0]);
	const label = (d) => d.source || d.name;
	const sel = $derived(cur.copies.find((c) => c.name === copy) ?? cur.copies[0]);
	$effect(() => { if (!cur.copies.some((c) => c.name === copy)) copy = cur.copies[0].name; });
	// a name until one is typed; the pool it came from, when it has room
	$effect(() => {
		if (!named) name = `${cur.name.split('/').pop()}-from-${system}`;
		if (!pool) pool = (pools.find((p) => p.name === cur.source?.split('/')[0]) ?? pools.find((p) => p.free_bytes >= sel.size_bytes) ?? pools[0])?.name ?? '';
	});
	const took = (s) => { const m = Math.max(1, Math.round(s / 60)), h = Math.floor(m / 60); return h ? `${h} h ${m % 60} min` : `${m} min`; };

	// names, not objects: a refresh of the page makes new objects of the
	// same copies, which must not drop the review
	const fromName = $derived(label(cur)), copyName = $derived(sel.name), planName = $derived(plan), systemName = $derived(system);
	let timer, seq = 0;
	$effect(() => {
		const q = { dataset: fromName, copy: copyName, as: `${pool}/${name.trim()}`, ...(planName ? { plan: planName } : { system: systemName }) };
		clearTimeout(timer);
		const n = ++seq;
		pv = null; planned = null; err = ''; planning = false;
		if (!pool || !name.trim()) return;
		planning = true;
		timer = setTimeout(async () => {
			try { const p = await api.planBringBack(q); if (n === seq) { pv = p; planned = q; } } catch (e) { if (n === seq) err = e.message; }
			if (n === seq) planning = false;
		}, 300);
		return () => clearTimeout(timer);
	});
	async function go() {
		busy = true; failed = '';
		try { const r = await api.applyBringBack({ ...planned, revision: pv.revision }); onstarted(r.job); }
		catch (e) { failed = e.message; }
		busy = false;
	}
</script>

<section class="card stack" aria-labelledby="bb-h">
	<h2 id="bb-h">Bring back {label(cur)} from {system}</h2>
	<p class="lead">One copy is sent back to this NAS as a new dataset. Nothing that's here now is changed.</p>
	{#if datasets.length > 1}
		<label class="fld">Dataset<select bind:value={ds}>{#each datasets as d (d.name)}<option value={d.name}>{label(d)}{d.encrypted ? ' · encrypted' : ''}</option>{/each}</select></label>
	{/if}
	<label class="fld">Copy<select bind:value={copy}>{#each cur.copies as c, i (c.name)}<option value={c.name}>{when(c.created)}{i ? '' : ' (newest)'}</option>{/each}</select></label>
	<div class="fields">
		<label class="fld grow">Pool<select bind:value={pool}>{#each pools as p (p.name)}<option value={p.name}>{p.name} · {size(p.free_bytes)} free{p.free_bytes < sel.size_bytes ? ': too small' : ''}</option>{/each}</select></label>
		<label class="fld grow">New dataset<input class="mono" value={name} oninput={(e) => { named = true; name = e.currentTarget.value; }} spellcheck="false" autocomplete="off" /></label>
	</div>
	{#if err}<p class="note err" role="alert">{err}</p>{/if}
	<dl class="facts big">
		<dt>To send</dt><dd>{size(pv?.size_bytes ?? sel.size_bytes)}{pv?.seconds ? `; about ${took(pv.seconds)} at the last run's speed` : ''}</dd>
		<dt>Runs as</dt><dd>A job. If it's interrupted, it goes on where it stopped</dd>
		<dt>Not brought back</dt><dd>Older copies: they stay on {system}</dd>
	</dl>
	{#if pv}
		{#each pv.warnings ?? [] as w, i (i)}<p class="note warn">{w}</p>{/each}
		{#each pv.notes ?? [] as w, i (i)}<p class="note info">{w}</p>{/each}
		<pre class="mono code">{pv.commands.join('\n')}</pre>
		<div class="mono small muted cmd">Same thing from a terminal: <span style="color: var(--tx)">{pv.pkr}</span></div>
	{:else if planning}<p class="small muted" role="status" style="margin: 0">Asking {system}…</p>{/if}
	{#if failed}<p class="note err" role="alert"><strong>Failed: {failed}</strong></p>{/if}
	<div class="row" style="gap: 8px"><span class="spacer"></span>
		<button class="btn big" onclick={onclose}>Cancel</button>
		<button class="primary" disabled={readOnly || !pv || planning || busy} onclick={go}>{busy ? 'Working…' : 'Bring it back'}</button></div>
	{#if readOnly}<p class="small muted" style="margin: 0">Read-only mode: you can see what would run; bringing a copy back needs managing mode.</p>{/if}
</section>

<style>
	h2 { margin: 0; font-size: 16px; font-weight: 600; overflow-wrap: anywhere; }
	.lead { margin: 0; font-size: 14px; line-height: 1.5; }
	.stack { display: flex; flex-direction: column; gap: 14px; min-width: 0; }
	.fields { display: flex; flex-wrap: wrap; gap: 16px; }
	.fld { display: flex; flex-direction: column; gap: 6px; font-size: 13px; font-weight: 500; min-width: 0; }
	.grow { flex: 1 1 200px; }
	input, select { min-height: 40px; box-sizing: border-box; width: 100%; padding: 0 10px; border-radius: 8px; border: 1px solid var(--bd); background: var(--sf); color: var(--tx); font: inherit; font-size: 14px; }
	input.mono { font-family: var(--mono, monospace); }
	dl.facts.big { font-size: 13px; gap: 8px 16px; margin: 0; }
	.note { margin: 0; padding: 10px 12px; border-radius: 8px; font-size: 13px; line-height: 1.5; }
	.note.warn { background: var(--ws); color: var(--wn); }
	.note.info { background: var(--as); color: var(--at); }
	.note.err { background: var(--es); color: var(--er); }
	.code { margin: 0; padding: 12px 14px; border-radius: 8px; background: var(--code); color: var(--code-tx); font-size: 12px; line-height: 1.6; overflow-x: auto; white-space: pre-wrap; word-break: break-word; }
	.cmd { overflow-wrap: anywhere; }
	.primary { min-height: 44px; padding: 0 16px; border-radius: 8px; border: 0; background: var(--ac); color: var(--on); font: inherit; font-weight: 600; cursor: pointer; }
	.primary:disabled { opacity: 0.55; cursor: not-allowed; }
	.big { min-height: 44px; }
</style>
