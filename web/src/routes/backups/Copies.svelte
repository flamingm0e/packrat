<script>
	// The copies a linked system stores here (Phase 20; design: the
	// linked-copies canvas, Copies.dc.html and Late.dc.html).
	import { api } from '#lib/api.js';
	import { size } from '#lib/format.js';

	let { sender, readOnly = true, when = (t) => t ?? '—', status = () => ['', 'idle'], onsaved = () => {} } = $props();
	let removing = $state(false), pv = $state(null), typed = $state(''), err = $state(''), busy = $state(false);
	const s = $derived(sender);
	const over = $derived(s.plans.filter((p) => p.overdue));
	const access = $derived(!s.linked ? 'Not linked now' : (s.access === 'watch' ? 'Watch only' : 'Full control') + (s.allowed ? ', and may store copies here' : ', and may not store copies here'));
	async function review() {
		removing = true; typed = ''; err = ''; pv = null;
		try { pv = await api.planCopies({ action: 'remove', name: s.name }); } catch (e) { err = e.message; }
	}
	async function remove() {
		busy = true; err = '';
		try {
			const r = await api.applyCopies({ action: 'remove', name: s.name, confirm: typed.trim(), revision: pv.revision });
			if (r.ok) onsaved(); else err = r.error;
		} catch (e) { err = e.message; }
		busy = false;
	}
</script>

<section class="card detail" aria-labelledby="cs-h">
	<div class="row" style="align-items: flex-start">
		<div style="min-width: 0"><div class="small muted">Copies from another system</div><h2 id="cs-h" class="mono big-name">{s.name}</h2></div>
		<span class="pill {status(s)[1]} spacer">{status(s)[0]}</span>
	</div>
	{#each over as p (p.name)}<p class="note warn">{p.detail}</p>{/each}
	{#if s.why}<p class="note {s.state === 'unread' ? 'err' : 'info'}">{s.why}</p>{/if}
	<dl class="facts big">
		<dt>Schedule</dt><dd>{#each s.plans as p, i (p.name)}{i ? '; ' : ''}{p.schedule}{s.plans.length > 1 ? ` (${p.name})` : ''}{:else}No plan on {s.name} sends copies here{/each}{s.plans.length ? `, as ${s.name} set it` : ''}</dd>
		<dt>Newest</dt><dd>{s.newest ? when(s.newest) : 'Nothing has arrived yet'}</dd>
		<dt>Kept</dt><dd>{#each s.plans as p, i (p.name)}{i ? '; ' : ''}{p.keep_text}{s.plans.length > 1 ? ` (${p.name})` : ''}{/each}{s.plans.length ? '; ' : ''}never fewer than {s.always_keep_text}</dd>
		<dt>Space</dt><dd>{size(s.used_bytes)}{s.limit_bytes ? ` of the ${size(s.limit_bytes)} you allow it` : ', with no limit'}</dd>
		<dt>Access</dt><dd>{access}</dd>
	</dl>
	{#if s.datasets.length}
		<div>
			<h3 id="cs-d">Datasets</h3>
			<!-- svelte-ignore a11y_no_noninteractive_tabindex -->
			<div class="tbl" role="region" aria-labelledby="cs-d" tabindex="0">
				<table>
					<thead><tr><th>Dataset there</th><th>Newest copy</th><th>Copies</th><th>Used</th></tr></thead>
					<tbody>
						{#each s.datasets as d (d.name)}
							<tr class:late={over.some((p) => p.name === d.plan)}><td class="mono">{d.source || d.name}</td><td>{d.newest ? when(d.newest) : '—'}</td><td>{d.copies}</td><td>{size(d.used_bytes)}</td></tr>
						{/each}
					</tbody>
				</table>
			</div>
		</div>
	{/if}
	<p class="small muted" style="margin: 0">Kept under <span class="mono">{s.dataset}</span>, read-only and in no share. Destroying them, or the pool, names {s.name} and asks you to type it.</p>
	{#if removing}
		{#if pv}
			{#each pv.warnings ?? [] as w, i (i)}<p class="note warn">{w}</p>{/each}
			{#each pv.notes ?? [] as w, i (i)}<p class="note info">{w}</p>{/each}
			{#if pv.commands.length}<pre class="mono code">{pv.commands.join('\n')}</pre>{/if}
			<label class="fld"><span>Type <strong class="mono">{s.name}</strong> to remove its copies</span><input class="mono" bind:value={typed} spellcheck="false" autocomplete="off" /></label>
			<div class="mono small muted">Same thing from a terminal: <span style="color: var(--tx)">{pv.pkr}</span></div>
		{/if}
		{#if err}<p class="note err" role="alert">{err}</p>{/if}
		<div class="row" style="gap: 8px">
			<button class="btn big" onclick={() => (removing = false)}>Keep the copies</button>
			<button class="big big2 danger-btn" disabled={readOnly || !pv || busy || typed.trim() !== s.name} onclick={remove}>{busy ? 'Working…' : 'Remove these copies'}</button>
		</div>
	{:else}
		<div class="row" style="gap: 8px">
			<button class="btn danger" disabled={readOnly} onclick={review}>Remove these copies…</button>
			<span class="spacer"></span>
			{#if s.linked}<a class="btn" href="/system?show=systems">Change what it may do</a>{/if}
		</div>
	{/if}
</section>

<style>
	.detail { display: flex; flex-direction: column; gap: 14px; }
	h3 { margin: 0 0 6px; font-size: 14px; font-weight: 600; }
	.big-name { margin: 0; font-size: 22px; font-weight: 500; }
	dl.facts.big { font-size: 13px; gap: 8px 16px; }
	.tbl { overflow-x: auto; }
	table { width: 100%; min-width: 460px; border-collapse: collapse; font-size: 13px; }
	th { text-align: left; font-weight: 500; color: var(--mu); padding: 8px; border-bottom: 1px solid var(--bd); }
	td { padding: 11px 8px; border-bottom: 1px solid var(--bd); }
	tr.late td { color: var(--wn); }
	.fld { display: flex; flex-direction: column; gap: 6px; font-size: 13px; font-weight: 500; }
	.fld strong { font-weight: 600; }
	.fld input { min-height: 40px; box-sizing: border-box; padding: 0 10px; border-radius: 8px; border: 1px solid var(--bd); background: var(--sf); color: var(--tx); font-size: 14px; }
	.note { margin: 0; padding: 10px 12px; border-radius: 8px; font-size: 13px; line-height: 1.45; }
	.note.warn { background: var(--ws); color: var(--wn); }
	.note.info { background: var(--as); color: var(--at); }
	.note.err { background: var(--es); color: var(--er); }
	.code { margin: 0; padding: 12px 14px; border-radius: 8px; background: var(--code); color: var(--code-tx); font-size: 12px; line-height: 1.6; overflow-x: auto; white-space: pre-wrap; word-break: break-word; }
	.btn { display: inline-flex; align-items: center; justify-content: center; text-decoration: none; }
	.btn:disabled, .danger-btn:disabled { opacity: 0.5; cursor: not-allowed; }
	.danger { color: var(--er); }
	.danger-btn { border-radius: 8px; background: var(--es); color: var(--er); border: 1px solid var(--er); font: inherit; font-weight: 600; cursor: pointer; }
	.big { min-height: 44px; flex: 1; }
	.big2 { flex: 2; }
</style>
