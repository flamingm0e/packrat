<script>
	// May store backup copies here (Phase 20; design: the linked-copies
	// canvas, Allow.dc.html): what one linked system may store on this NAS,
	// under Systems that can open this NAS. Plan → review → apply.
	import { api } from './api.js';
	import { bytes } from './format.js';

	// name: the linked system; view: GET /api/v1/copies; ondone: it changed
	let { name, view = null, readOnly = true, ondone = () => {} } = $props();
	const sender = $derived(view?.senders.find((s) => s.name === name));
	const on = $derived(!!sender?.allowed);
	// open: '' closed, allow (the fields), stop (the review of turning it off)
	let open = $state(''), f = $state({ pool: '', limit: '', always: '' }), pv = $state(null), planned = null, err = $state(''), planning = $state(false), busy = $state(false), failed = $state('');

	const KINDS = [['frequent', 'most recent'], ['hourly', 'hourly'], ['daily', 'daily'], ['weekly', 'weekly'], ['monthly', 'monthly'], ['yearly', 'yearly']];
	const keepText = (k) => KINDS.filter(([a]) => k?.[a]).map(([a, l]) => `${k[a]} ${l}`).join(', ');
	// "7 daily, 6 monthly" → counts; null: not understood
	function keepOf(t) {
		const k = {};
		for (const part of t.split(/[,·]/).map((x) => x.trim()).filter(Boolean)) {
			const m = /^(\d+)\s+(.+)$/.exec(part.toLowerCase()), kind = m && KINDS.find(([a, l]) => a === m[2] || l === m[2]);
			if (!kind) return null;
			k[kind[0]] = parseInt(m[1]);
		}
		return Object.keys(k).length ? k : null;
	}
	// "12 TiB" → 12T, as ZFS writes it
	const limitOf = (t) => t.trim().toUpperCase().replace(/\s+/g, '').replace(/I?B$/, '');
	const limitText = (l) => (l ? l.replace(/([KMGTP])$/, ' $1iB') : '');

	function show() {
		failed = '';
		f = { pool: sender?.pool || view?.pools[0]?.name || '', limit: limitText(sender?.limit), always: sender ? keepText(sender.always_keep) : '7 daily' };
		open = 'allow';
	}
	function flip() {
		failed = '';
		if (open) { open = ''; return; }
		if (on) open = 'stop'; else show();
	}
	let timer, seq = 0;
	$effect(() => {
		const q = open === 'stop' ? { action: 'stop', name } : open === 'allow' ? { action: 'allow', name, pool: f.pool, limit: limitOf(f.limit), always_keep: keepOf(f.always) } : null;
		clearTimeout(timer);
		const n = ++seq;
		pv = null; planned = null; err = ''; planning = false;
		if (!q) return;
		if (q.action === 'allow' && !q.always_keep) { err = 'Always keep: write it like 7 daily, or 7 daily, 6 monthly.'; return; }
		planning = true;
		timer = setTimeout(async () => {
			try { const p = await api.planCopies(q); if (n === seq) { pv = p; planned = q; } } catch (e) { if (n === seq) err = e.message; }
			if (n === seq) planning = false;
		}, 300);
		return () => clearTimeout(timer);
	});
	async function apply() {
		busy = true; failed = '';
		const q = planned;
		try {
			const r = await api.applyCopies({ ...q, revision: pv.revision });
			if (r.ok) { open = ''; ondone(q.action === 'stop' ? `${name} may no longer store copies here. The ones it sent stay.` : `${name} may store copies in ${r.plan.dataset}. On ${name}, make a replication plan (Backups › New plan), or send its settings here (Backups › Settings).`); }
			else failed = r.error;
		} catch (e) { failed = e.message; }
		busy = false;
	}
</script>

<div class="cp">
	<div class="top">
		<div class="tx"><strong id="cp-{name}">May store backup copies here</strong>
			<span class="small muted">{name} can send its ZFS copies and its settings backup to a pool on this NAS. It can bring them back, but not change or delete them.</span></div>
		<button type="button" class="switch" role="switch" aria-checked={open === 'allow' ? true : open === 'stop' ? false : on} aria-labelledby="cp-{name}" disabled={!view || busy || !!sender?.asks} onclick={flip}><span class="track" aria-hidden="true"><span></span></span></button>
	</div>
	{#if on && !open}
		<div class="row small" style="gap: 8px 12px; flex-wrap: wrap"><span class="muted">Copies go to <span class="mono">{sender.dataset}</span> · {sender.limit ? `at most ${limitText(sender.limit)}` : 'no limit'} · always keeps {keepText(sender.always_keep)}</span>
			<button class="btn sm spacer" onclick={show}>Change…</button><a class="btn sm" href="/backups?copies={encodeURIComponent(name)}">See the copies</a></div>
		{#if sender.why}<p class="note warn">{sender.why}</p>{/if}
		{#if !sender.why && !sender.read_back}<p class="note info">{name} can't bring its copies back yet: it was allowed before Packrat could do that. To let it, choose Change… and save.</p>
		{:else if !sender.why && !sender.takes_settings}<p class="note info">New: {name} can also keep its settings backup here. It was allowed before this was added, so it can’t until you choose Change… and save.</p>{/if}
	{:else if sender?.asks && !open}
		<p class="note {sender.asks.refused ? 'info' : 'warn'}">{sender.why} <a href="/backups?copies={encodeURIComponent(name)}">{sender.asks.refused ? 'See the copies' : 'Answer it'}</a></p>
	{:else if sender && !open}
		<p class="small muted" style="margin: 0">{sender.why} <a href="/backups?copies={encodeURIComponent(name)}">See the copies</a></p>
	{/if}
	{#if open === 'allow'}
		{#if !view.pools.length}
			<p class="note warn">This NAS has no ZFS pool: copies need one.</p>
		{:else}
			<div class="fields">
				<label>Pool<select bind:value={f.pool}>{#each view.pools as p (p.name)}<option value={p.name}>{p.name} · {bytes(p.free_bytes)} free</option>{/each}</select></label>
				<label>At most<input bind:value={f.limit} placeholder="no limit" spellcheck="false" autocomplete="off" /></label>
				<label>Always keep<input bind:value={f.always} placeholder="7 daily" spellcheck="false" autocomplete="off" /></label>
			</div>
			<p class="small muted" style="margin: 0">{#if pv?.dataset}Copies go to <span class="mono">{pv.dataset}</span>.{' '}{/if}Old ones are removed by this NAS, as {name}'s plans ask, but never below what you always keep here.</p>
		{/if}
	{/if}
	{#if open}
		{#if err}<p class="note err" role="alert">{err}</p>{/if}
		{#if pv}
			{#each pv.warnings ?? [] as w, i (i)}<p class="note warn">{w}</p>{/each}
			{#each pv.notes ?? [] as w, i (i)}<p class="note info">{w}</p>{/each}
			{#if pv.commands.length}<h3>What Packrat will change here</h3><pre class="mono code">{pv.commands.join('\n')}</pre>{/if}
			<div class="mono small muted">Same thing from a terminal: <span style="color: var(--tx)">{pv.pkr}</span></div>
		{/if}
		{#if failed}<p class="note err" role="alert"><strong>Failed: {failed}</strong></p>{/if}
		<div class="row" style="gap: 8px"><span class="spacer"></span><button class="btn" onclick={() => (open = '')}>Cancel</button>
			<button class="primary" disabled={readOnly || !pv || planning || busy} onclick={apply}>{busy ? 'Working…' : open === 'stop' ? `Stop copies from ${name}` : on ? 'Save changes' : `Allow copies from ${name}`}</button></div>
		{#if readOnly}<p class="small muted" style="margin: 0">Read-only mode: you can see what would change; changing it needs managing mode.</p>{/if}
	{/if}
</div>

<style>
	.cp { flex: 1 1 100%; display: flex; flex-direction: column; gap: 10px; padding-top: 10px; border-top: 1px solid var(--bd); }
	.top { display: flex; align-items: center; gap: 16px; }
	.tx { flex: 1; min-width: 0; display: flex; flex-direction: column; gap: 2px; font-size: 14px; }
	.fields { display: flex; flex-wrap: wrap; gap: 12px 16px; }
	label { display: flex; flex-direction: column; gap: 6px; font-size: 13px; font-weight: 500; flex: 1 1 160px; min-width: 0; }
	input, select { min-height: 40px; box-sizing: border-box; width: 100%; padding: 0 10px; border-radius: 8px; border: 1px solid var(--bd); background: var(--sf); color: var(--tx); font: inherit; font-size: 14px; }
	h3 { margin: 0; font-size: 14px; font-weight: 600; }
	.switch { display: inline-flex; align-items: center; justify-content: center; min-height: 44px; min-width: 44px; padding: 0; border: 0; background: transparent; cursor: pointer; }
	.switch:disabled { opacity: 0.6; cursor: default; }
	.track { width: 44px; height: 26px; flex: none; box-sizing: border-box; border-radius: 13px; padding: 3px; display: flex; background: var(--pa); }
	.track span { width: 20px; height: 20px; border-radius: 50%; background: var(--code-tx); box-shadow: var(--knob-shadow); }
	.switch[aria-checked='true'] .track { justify-content: flex-end; background: var(--ac); }
	.note { margin: 0; padding: 10px 12px; border-radius: 8px; font-size: 13px; line-height: 1.5; }
	.note.warn { background: var(--ws); color: var(--wn); }
	.note.info { background: var(--as); color: var(--at); }
	.note.err { background: var(--es); color: var(--er); }
	.code { margin: 0; padding: 12px 14px; border-radius: 8px; background: var(--code); color: var(--code-tx); font-size: 12px; line-height: 1.6; overflow-x: auto; white-space: pre-wrap; word-break: break-word; }
	.primary { min-height: 44px; padding: 0 16px; border-radius: 8px; border: 0; background: var(--ac); color: var(--on); font: inherit; font-weight: 600; cursor: pointer; }
	.primary:disabled { opacity: 0.55; cursor: not-allowed; }
	.btn { display: inline-flex; align-items: center; min-height: 44px; text-decoration: none; }
	.sm { min-height: 30px; padding: 0 10px; font-size: 13px; }
</style>
