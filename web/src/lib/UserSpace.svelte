<script>
	// Users › a user's space in each share, with per-user limits on ZFS
	// (Phase 10, owner 2026-12-12; design UsersQuotas.dc.html).
	import { api, applyReviewed, changedNote } from './api.js';
	import { bytes } from './format.js';

	let { user, readOnly = false, onchange = () => {} } = $props();
	let rows = $state([]), edit = $state({}), plan = $state(null), busy = $state(false), err = $state('');

	// a limit as typed: 200G, 1.5T
	function short(n) {
		if (!n) return '';
		const T = 2 ** 40, G = 2 ** 30, M = 2 ** 20;
		if (n % T === 0) return `${n / T}T`;
		if (n % G === 0) return `${n / G}G`;
		if (n < G) return `${Math.round(n / M)}M`;
		return `${(n / G).toFixed(1)}G`;
	}
	let generation = 0;
	async function load(limits = {}) {
		const ticket = generation;
		try {
			const data = await api.userQuotas(user);
			if (ticket !== generation) return;
			rows = data;
			edit = Object.fromEntries(rows.filter((r) => !r.why).map((r) => {
				const value = limits[r.share];
				return [r.share, value === 'none' ? '' : value ?? short(r.limit)];
			}));
		} catch (e) { if (ticket === generation) err = e.message; }
	}
	$effect(() => {
		user;
		generation++;
		plan = null; rows = []; edit = {}; err = ''; busy = false;
		load();
	});

	const norm = (v) => v.toUpperCase().replace(/\s+/g, '').replace(/I?B$/, '');
	const changed = $derived(rows.filter((r) => !r.why && norm(edit[r.share] ?? '') !== norm(short(r.limit))));
	function request() {
		return { user, limits: Object.fromEntries(changed.map((r) => [r.share, (edit[r.share] ?? '').trim() || 'none'])) };
	}
	async function review() {
		busy = true; err = '';
		const q = request(), ticket = generation;
		try {
			const result = await api.planQuota(q);
			if (ticket === generation) plan = { ...result, q };
		} catch (e) { if (ticket === generation) err = e.message; }
		finally { if (ticket === generation) busy = false; }
	}
	async function save() {
		busy = true; err = '';
		const ticket = generation, q = plan.q;
		try {
			const { replanned, gone } = await applyReviewed(api.planQuota, api.applyQuota, q, plan);
			if (ticket !== generation) return;
			plan = replanned ? { ...replanned, q } : null;
			if (replanned || gone) {
				err = gone ?? '';
				await load(q.limits);
				return;
			}
			await load();
			if (ticket === generation) onchange();
		} catch (e) { if (ticket === generation) err = e.message; }
		finally { if (ticket === generation) busy = false; }
	}
	const pct = (r) => (r.limit ? Math.min(100, Math.round((r.used * 100) / r.limit)) : 0);
</script>

<section aria-labelledby="ud-space-h">
	<div class="row" style="align-items: baseline; gap: 8px; margin-bottom: 6px">
		<h3 id="ud-space-h" style="margin: 0; flex: 1">Space</h3>
		<span class="small muted">what {user}'s files take in each share, and the most they may</span>
	</div>
	{#if err}<p class="note err" role="alert">{err}</p>{/if}
	{#each rows as r (r.share)}
		<div class="sr">
			<span class="col"><strong class="mono">{r.share}</strong><span class="small muted">{r.dataset || r.fstype || '—'}{r.dataset ? ' · ZFS' : ''}</span></span>
			{#if r.why}
				<span class="small muted" style="grid-column: span 2; line-height: 1.45">{r.why}</span>
			{:else}
				<span class="col">
					<span class="bar"><span class:warn={pct(r) >= 90} style="width: {r.limit ? pct(r) : Math.min(100, r.used ? 2 : 0)}%"></span></span>
					<span class="small" style="color: var(--t2)">{bytes(r.used)}{r.limit ? ` of ${bytes(r.limit)} (${pct(r)}%)` : ' · no limit'}{r.shared?.length ? ` · the limit covers ${r.shared.join(', ')} too` : ''}</span>
				</span>
				<input class="mono" placeholder="no limit" bind:value={edit[r.share]} disabled={busy || readOnly} aria-label="Limit for {user} in {r.share}" oninput={() => (plan = null)} />
			{/if}
		</div>
	{:else}
		{#if !err}<p class="small muted" style="margin: 0">{user} can't open any share yet.</p>{/if}
	{/each}
	{#if rows.some((r) => !r.why)}
		<p class="note plain">A full limit stops {user}'s new files in that share over SMB, NFS, WebDAV and Files alike; others' files don't count. Windows shows the share's free space, not {user}'s: the limit shows when it's reached.</p>
	{/if}
	{#if plan}
		<div class="plan">
			<strong>Save: the plan</strong>
			{#if plan.replanned}<p class="note warn" role="status">{changedNote}</p>{/if}
			<pre class="code mono">{plan.commands.join('\n')}</pre>
			{#each plan.notes as n, i (i)}<p class="note info">{n}</p>{/each}
			{#each plan.warnings as w, i (i)}<p class="note warn">{w}</p>{/each}
			<div class="row" style="gap: 8px; align-items: center; flex-wrap: wrap">
				<span class="mono small muted" style="flex: 1">{plan.pkr}</span>
				<button class="btn" disabled={busy} onclick={() => (plan = null)}>Cancel</button>
				<button class="primary" disabled={busy || readOnly} onclick={save}>{busy ? 'Saving…' : 'Save'}</button>
			</div>
		</div>
	{:else if changed.length}
		<div class="row" style="gap: 8px; margin-top: 8px"><button class="primary" disabled={busy} onclick={review}>Review the limits</button><button class="btn" disabled={busy} onclick={() => { err = ''; load(); }}>Undo</button></div>
	{/if}
</section>

<style>
	.sr { display: grid; grid-template-columns: 1fr 1.4fr 120px; gap: 12px; align-items: center; padding: 10px 0; border-top: 1px solid var(--bd); }
	.col { display: flex; flex-direction: column; gap: 4px; min-width: 0; }
	.bar { display: block; height: 8px; border-radius: 999px; background: var(--sb); overflow: hidden; }
	.bar > span { display: block; height: 100%; border-radius: 999px; background: var(--ac); }
	.bar > span.warn { background: var(--wn); }
	input { min-height: 40px; padding: 0 10px; border-radius: 8px; border: 1px solid var(--bd); background: var(--bg); color: var(--tx); font-size: 13px; width: 100%; box-sizing: border-box; }
	.plan { display: flex; flex-direction: column; gap: 8px; margin-top: 10px; padding: 14px; border-radius: 10px; border: 1px solid var(--bd); }
	.code { margin: 0; padding: 10px 12px; border-radius: 8px; background: var(--code); color: var(--code-tx); font-size: 12px; line-height: 1.6; white-space: pre-wrap; word-break: break-all; }
	.primary { min-height: 44px; padding: 0 16px; border-radius: 8px; border: 0; background: var(--ac); color: var(--on); font: inherit; font-weight: 600; cursor: pointer; }
	.primary:disabled { opacity: 0.55; cursor: not-allowed; }
	.note { margin: 8px 0 0; padding: 10px 12px; border-radius: 8px; font-size: 13px; line-height: 1.5; }
	.note.plain { background: var(--sb); color: var(--t2); }
	.note.info { background: var(--as); color: var(--at); margin: 0; }
	.note.warn { background: var(--ws); color: var(--wn); margin: 0; }
	.note.err { background: var(--es); color: var(--er); }
	@media (max-width: 640px) { .sr { grid-template-columns: 1fr; } }
</style>
