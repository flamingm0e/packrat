<script>
	// The copies a linked system stores here (Phase 20; design: the
	// linked-copies canvas, Copies.dc.html and Late.dc.html).
	import { api } from '#lib/api.js';
	import { size } from '#lib/format.js';

	let { sender, readOnly = true, when = (t) => t ?? '—', status = () => ['', 'idle'], onsaved = () => {} } = $props();
	// removing: '' or the action, remove or remove_settings
	let removing = $state(''), pv = $state(null), typed = $state(''), err = $state(''), busy = $state(false);
	const s = $derived(sender);
	const over = $derived([...(s.settings?.overdue ? [{ name: '/settings', detail: s.settings.detail }] : []), ...s.plans.filter((p) => p.overdue)]);
	const own = $derived(s.settings);
	const held = (n) => `${own?.copies ? 'Settings and ' : ''}${n} ${n === 1 ? 'dataset' : 'datasets'} here`;
	const access = $derived(!s.linked ? 'Not linked now' : (s.access === 'watch' ? 'Watch only' : 'Full control') + (s.allowed ? ', and may store copies here' : ', and may not store copies here'));
	// a system linked again under this name (design: Takeover.dc.html)
	const a = $derived(s.asks && (!s.asks.refused || changed) ? s.asks : null);
	let changed = $state(false), hp = $state(null), herr = $state('');
	$effect(() => {
		if (!a) { hp = null; return; }
		const q = { action: 'hand_over', name: s.name, from: a.from };
		api.planCopies(q).then((p) => { hp = p; herr = ''; }, (e) => { hp = null; herr = e.message; });
	});
	async function answer(action) {
		busy = true; herr = '';
		try {
			const q = { action, name: s.name, from: a.from }, p = action === 'refuse' ? await api.planCopies(q) : hp;
			const r = await api.applyCopies({ ...q, revision: p.revision });
			if (r.ok) onsaved(s.name); else herr = r.error;
		} catch (e) { herr = e.message; }
		busy = false;
	}
	const day = (t) => (t ? when(t) : 'not noted');
	const facts = $derived(a ? [
		[`The old ${s.name}`, [`Linked ${day(a.old.linked_at)}`, `Certificate ${a.old.certificate || 'not known'}`, `Last seen ${day(a.old.last_seen)}`, `${held(s.datasets.length)}, ${size(s.used_bytes)}`]],
		['The one that asks', [`Linked ${day(a.now.linked_at)}`, `Certificate ${a.now.certificate || 'not known: it doesn\'t answer at its address'}`, `From ${a.now.addr || 'an address not noted'}`, 'No copies here yet']]
	] : []);
	async function review(action) {
		removing = action; typed = ''; err = ''; pv = null;
		try { pv = await api.planCopies({ action, name: s.name }); } catch (e) { err = e.message; }
	}
	async function remove() {
		busy = true; err = '';
		try {
			const r = await api.applyCopies({ action: removing, name: s.name, confirm: typed.trim(), revision: pv.revision });
			if (r.ok) onsaved(removing === 'remove' ? '' : s.name); else err = r.error;
		} catch (e) { err = e.message; }
		busy = false;
	}
</script>

{#if a}
<section class="card detail" aria-labelledby="tk-h">
	<h2 id="tk-h" class="ask">Is this the same {s.name}?</h2>
	<p class="lead">A system named <strong class="mono">{s.name}</strong> linked to this NAS {day(a.now.linked_at)} and asks for the copies the old {s.name} left here. A name proves nothing, so check that you reinstalled it yourself.</p>
	{#if a.settings}<p class="lead">If it’s being set up now, it waits on its screen for your answer to read its settings backup.</p>{/if}
	<div class="two">
		{#each facts as [t, l] (t)}<div class="side"><strong>{t}</strong>{#each l as x, i (i)}<span>{x}</span>{/each}</div>{/each}
	</div>
	{#if hp}
		{#each hp.warnings ?? [] as w, i (i)}<p class="note warn">{w}</p>{/each}
		<h3 style="margin: 0">If you hand them over</h3>
		{#each hp.notes ?? [] as w, i (i)}<p class="lead">{w}</p>{/each}
		{#if hp.commands.length}<pre class="mono code">{hp.commands.join('\n')}</pre>{/if}
		<div class="mono small muted" style="overflow-wrap: anywhere">Same thing from a terminal: <span style="color: var(--tx)">{hp.pkr}</span></div>
	{/if}
	{#if herr}<p class="note err" role="alert">{herr}</p>{/if}
	<div class="row" style="gap: 8px; flex-wrap: wrap"><span class="spacer"></span>
		{#if changed}<button class="btn mid" onclick={() => (changed = false)}>Cancel</button>{:else}<button class="btn mid" disabled={readOnly || busy} onclick={() => answer('refuse')}>Not mine: refuse</button>{/if}
		<button class="primary" disabled={readOnly || !hp || busy} onclick={() => answer('hand_over')}>{busy ? 'Working…' : 'Hand the copies over'}</button></div>
	{#if readOnly}<p class="small muted" style="margin: 0">Read-only mode: answering this needs managing mode.</p>{/if}
</section>
{/if}
<section class="card detail" aria-labelledby="cs-h">
	<div class="row" style="align-items: flex-start">
		<div style="min-width: 0"><div class="small muted">Copies from another system</div><h2 id="cs-h" class="mono big-name">{s.name}</h2></div>
		<span class="pill {status(s)[1]} spacer">{status(s)[0]}</span>
	</div>
	{#each over as p (p.name)}<p class="note warn">{p.detail}</p>{/each}
	{#if s.why}<p class="note {s.state === 'unread' ? 'err' : 'info'}">{s.why}</p>{/if}
	<dl class="facts big">
		<dt>Schedule</dt><dd>{#if own?.on}Settings daily {own.time}{s.plans.length ? ', datasets ' : `, as ${s.name} set it`}{/if}{#each s.plans as p, i (p.name)}{i ? '; ' : ''}{own?.on ? p.schedule[0].toLowerCase() + p.schedule.slice(1) : p.schedule}{s.plans.length > 1 ? ` (${p.name})` : ''}{:else}{#if !own?.on}No plan on {s.name} sends copies here{/if}{/each}{s.plans.length ? `, as ${s.name} set it` : ''}</dd>
		<dt>Newest</dt><dd>{s.newest ? when(s.newest) : 'Nothing has arrived yet'}</dd>
		<dt>Kept</dt><dd>{own && s.plans.length ? 'Datasets: ' : ''}{#each s.plans as p, i (p.name)}{i ? '; ' : ''}{p.keep_text}{s.plans.length > 1 ? ` (${p.name})` : ''}{/each}{s.plans.length ? '; ' : ''}never fewer than {s.always_keep_text}</dd>
		<dt>Space</dt><dd>{size(s.used_bytes)}{s.limit_bytes ? ` of the ${size(s.limit_bytes)} you allow it${own ? ', settings included' : ''}` : ', with no limit'}</dd>
		<dt>Access</dt><dd>{access}</dd>
	</dl>
	{#if own}
		<div>
			<h3>Settings</h3>
			<div class="own">
				<div class="row"><strong>{s.name}’s own settings</strong><span class="pill {own.overdue ? 'warn' : own.newest ? 'ok' : 'idle'} spacer">{own.newest ? when(own.newest) : 'Nothing yet'}</span></div>
				{#if own.copies}<p class="small muted" style="margin: 0">{own.copies} {own.copies === 1 ? 'copy' : 'copies'}, {size(own.used_bytes)}. Encrypted by {s.name}: this NAS can’t open them, only keep them. They’re all kept until you remove them.</p>
					<div><button class="btn mid danger" disabled={readOnly || removing === 'remove_settings'} onclick={() => review('remove_settings')}>Remove the settings copies…</button></div>{/if}
			</div>
		</div>
	{/if}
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
			<label class="fld"><span>Type <strong class="mono">{s.name}</strong> to remove {removing === 'remove' ? 'its copies' : 'the copies of its settings'}</span><input class="mono" bind:value={typed} spellcheck="false" autocomplete="off" /></label>
			<div class="mono small muted">Same thing from a terminal: <span style="color: var(--tx)">{pv.pkr}</span></div>
		{/if}
		{#if err}<p class="note err" role="alert">{err}</p>{/if}
		<div class="row" style="gap: 8px">
			<button class="btn big" onclick={() => (removing = '')}>Keep the copies</button>
			<button class="big big2 danger-btn" disabled={readOnly || !pv || busy || typed.trim() !== s.name} onclick={remove}>{busy ? 'Working…' : removing === 'remove' ? 'Remove these copies' : 'Remove the settings copies'}</button>
		</div>
	{:else}
		<div class="row" style="gap: 8px">
			<button class="btn danger" disabled={readOnly} onclick={() => review('remove')}>Remove these copies…</button>
			<span class="spacer"></span>
			{#if s.asks?.refused && !changed}<button class="btn" onclick={() => (changed = true)}>Hand them over after all…</button>{/if}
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
	.ask { margin: 0; font-size: 18px; font-weight: 600; }
	.lead { margin: 0; font-size: 14px; line-height: 1.5; }
	.two { display: grid; grid-template-columns: repeat(auto-fit, minmax(220px, 1fr)); gap: 12px; }
	.own { display: flex; flex-direction: column; gap: 10px; padding: 14px; border: 1px solid var(--bd); border-radius: 10px; font-size: 13px; }
	.side { display: flex; flex-direction: column; gap: 6px; padding: 14px; border: 1px solid var(--bd); border-radius: 10px; font-size: 13px; min-width: 0; overflow-wrap: anywhere; }
	.primary { min-height: 44px; padding: 0 16px; border-radius: 8px; border: 0; background: var(--ac); color: var(--on); font: inherit; font-weight: 600; cursor: pointer; }
	.primary:disabled { opacity: 0.55; cursor: not-allowed; }
	.mid { min-height: 44px; }
	section + section { margin-top: 16px; }
	.big { min-height: 44px; flex: 1; }
	.big2 { flex: 2; }
</style>
