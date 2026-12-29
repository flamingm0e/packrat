<script>
	// The form that copies a restic repository to a second one, or edits
	// that copy (Phase 24; design canvas/more-backups/Main): the second
	// repository is picked or set up right here, made to match the first.
	import { api } from '#lib/api.js';
	import ResticRepo from './ResticRepo.svelte';

	// copy: the one to edit (null: a new one, from the repository `from`)
	let { copy = null, from = '', repos = [], copies = [], readOnly = true, onclose, onsaved, onrepo, onpassword } = $props();

	const KEEPS = [['frequent', 'Most recent'], ['hourly', 'Hourly'], ['daily', 'Daily'], ['weekly', 'Weekly'], ['monthly', 'Monthly'], ['yearly', 'Yearly']];
	const WHEN = [['after', `After each backup`], ['hourly', 'Every hour'], ['daily', 'Daily'], ['manual', 'Manual']];
	const DEFAULT_KEEP = { frequent: 0, hourly: 0, daily: 7, weekly: 8, monthly: 12, yearly: 2 };
	// svelte-ignore state_referenced_locally
	const source = copy?.from ?? from;
	// svelte-ignore state_referenced_locally
	let form = $state(copy
		? { name: copy.name, to: copy.to, pick: copy.plans?.length > 0, plans: [...(copy.plans ?? [])], every: copy.every, time: copy.time || '05:30', enabled: copy.enabled, keep: Object.values(copy.keep).some((n) => n > 0) ? { ...copy.keep } : { ...DEFAULT_KEEP } }
		: { name: '', to: '', pick: false, plans: [], every: 'after', time: '05:30', enabled: true, keep: { ...DEFAULT_KEEP } });
	let adding = $state(false), named = $state(false);
	let preview = $state(null), planned = null, planErr = $state(''), planning = $state(false), busy = $state(false), result = $state(null);

	const plans = $derived(repos.find((r) => r.name === source)?.plans ?? []);
	// a repository takes copies of one other, and never of itself
	const others = $derived(repos.filter((r) => r.name !== source && !r.repo.program && (r.name === copy?.to || !copies.some((c) => c.to === r.name))));
	const target = $derived(repos.find((r) => r.name === form.to));
	const kindName = (r) => ({ local: 'Folder', s3: 'S3', b2: 'Backblaze B2', rclone: 'rclone remote', rest: 'REST server' })[r.repo.kind];
	function choose(name) {
		form.to = name; adding = false;
		if (!copy && !named) form.name = `${source}-${name}`;
	}
	const togglePlan = (p) => (form.plans = form.plans.includes(p) ? form.plans.filter((x) => x !== p) : [...form.plans, p]);

	function request() {
		if (!form.name.trim() || !form.to || (form.pick && !form.plans.length)) return null;
		return {
			action: copy ? 'set' : 'create', name: form.name.trim(), from: source, to: form.to, plans: form.pick ? [...form.plans] : [],
			every: form.every, time: form.every === 'daily' ? form.time : '', enabled: form.enabled,
			keep: Object.fromEntries(Object.entries(form.keep).map(([a, b]) => [a, Math.max(0, parseInt(b) || 0)]))
		};
	}
	let timer, seq = 0;
	$effect(() => {
		const q = request();
		clearTimeout(timer);
		if (!q) { seq++; preview = null; planned = null; planErr = ''; planning = false; return; }
		const n = ++seq;
		planning = true;
		timer = setTimeout(async () => {
			try { const p = await api.planResticCopy(q); if (n === seq) { preview = p; planned = q; planErr = ''; } }
			catch (e) { if (n === seq) { preview = null; planned = null; planErr = e.message; } }
			if (n === seq) planning = false;
		}, 400);
		return () => clearTimeout(timer);
	});
	async function apply() {
		busy = true; result = null;
		try {
			const r = await api.applyResticCopy({ ...planned, revision: preview.revision });
			result = r;
			if (r.ok) onsaved?.(planned.to);
		} catch (e) { result = { ok: false, log: [], error: e.message }; }
		busy = false;
	}
</script>

<section class="card stack" aria-labelledby="rc-h">
	<h2 id="rc-h">{copy ? `Edit ${copy.name}` : `Copy ${source} to another repository`}</h2>
	<p class="muted" style="margin: 0; font-size: 13px">What's in <span class="mono">{source}</span> is copied to a second repository. The folders aren't read again, and the copy has its own password.</p>
	<div class="fld">Copy it to
		<div class="repos" role="radiogroup" aria-label="Copy it to">
			{#each others as r (r.name)}
				<button role="radio" aria-checked={form.to === r.name} class:on={form.to === r.name} onclick={() => choose(r.name)}>
					<span class="dot" aria-hidden="true"></span>
					<span class="what"><span><span class="mono" style="font-weight: 600">{r.name}</span> <span class="small muted">{kindName(r)}</span></span>
						<span class="mono small" style="color: var(--t2); overflow-wrap: anywhere">{r.where.split(' · ').slice(1).join(' · ') || r.where}</span>
						{#if form.to === r.name && preview?.matched === true}<span class="small muted">Matches {source}: what two snapshots share is stored once there too.</span>
						{:else if form.to === r.name && preview?.matched === false}<span class="small muted">Not made to match {source}: the first copy can take up to twice the space of files it has already.</span>{/if}</span>
				</button>
			{/each}
			<button role="radio" aria-checked={adding} class:on={adding} onclick={() => { adding = true; form.to = ''; }}>
				<span class="dot" aria-hidden="true"></span>
				<span class="what"><strong>A new repository…</strong><span class="small muted">Made to match {source}, so what two snapshots share is stored once there too.</span></span>
			</button>
		</div>
	</div>
	{#if adding}
		<ResticRepo editing={null} embedded match={source} {readOnly} onclose={() => (adding = false)} onsaved={(name, r) => { onrepo?.(name); choose(name); if (r.password) onpassword?.(r.password); }} />
	{/if}
	{#if !copy}
		<label class="fld">Name<input class="mono" value={form.name} oninput={(e) => { form.name = e.currentTarget.value; named = true; }} placeholder="e.g. {source}-offsite" spellcheck="false" autocomplete="off" /></label>
	{/if}
	<div class="fld">Which snapshots
		<div class="seg" role="group" aria-label="Which snapshots">
			<button aria-pressed={!form.pick} onclick={() => (form.pick = false)}>All plans on {source}</button>
			<button aria-pressed={form.pick} onclick={() => (form.pick = true)}>Pick plans</button>
		</div>
		{#if form.pick}
			<div class="picks">
				{#each [...plans, ...form.plans.filter((p) => !plans.includes(p))] as p (p)}<label class="check"><input type="checkbox" checked={form.plans.includes(p)} onchange={() => togglePlan(p)} /><span class="mono">{p}</span></label>{/each}
			</div>
		{/if}
	</div>
	<div class="fields">
		<div class="fld">When
			<div class="seg" role="group" aria-label="When">
				{#each WHEN as [k, l] (k)}<button aria-pressed={form.every === k} onclick={() => (form.every = k)}>{k === 'after' ? `${l} to ${source}` : l}</button>{/each}
			</div>
		</div>
		{#if form.every === 'daily'}<label class="fld">At<input class="mono" type="time" bind:value={form.time} /></label>{/if}
	</div>
	{#if target?.repo.append_only}
		<div class="fld">Keep<span class="hint">Every snapshot: {form.to} is on an append-only server, which refuses deletes.</span></div>
	{:else}
		<div class="fld">Keep{form.to ? ` on ${form.to}` : ''}
			<div class="keeps">{#each KEEPS as [k, l] (k)}<label class="fld small">{l}<input inputmode="numeric" bind:value={form.keep[k]} /></label>{/each}</div>
			<span class="hint">Its own rule: {form.to || 'the copy'} can keep more or fewer than {source}. Snapshots {source} has already removed stay until this rule removes them.</span>
		</div>
	{/if}
	<label class="check"><input type="checkbox" bind:checked={form.enabled} /> Copy on</label>
	{#if planErr}<p class="note err">{planErr}</p>{/if}
	{#if preview}
		{#each preview.warnings ?? [] as w, i (i)}<p class="note warn">{w}</p>{/each}
		{#each preview.notes ?? [] as w, i (i)}<p class="note info">{w}</p>{/each}
		{#if preview.commands.length}<pre class="mono code" class:stale={planning}>{preview.commands.join('\n')}</pre>{/if}
		<div class="mono small muted">Same thing from a terminal: <span style="color: var(--tx)">{preview.pkr}</span></div>
	{/if}
	{#if result && !result.ok}<div class="note err" role="status"><strong>Failed: {result.error}</strong></div>{/if}
	<div class="row" style="gap: 8px">
		<button class="btn big" onclick={() => onclose?.()}>Cancel</button>
		<button class="primary big2" disabled={readOnly || !preview || planning || busy} onclick={apply}>{busy ? 'Working…' : copy ? 'Save changes' : 'Create the copy'}</button>
	</div>
	{#if readOnly}<p class="small muted" style="margin: 0">Read-only mode: you can see the plan; saving needs managing mode.</p>{/if}
</section>

<style>
	h2 { margin: 0; font-size: 16px; font-weight: 600; }
	.stack { display: flex; flex-direction: column; gap: 14px; }
	.fields { display: flex; flex-wrap: wrap; gap: 16px; align-items: flex-end; }
	.fld { display: flex; flex-direction: column; gap: 6px; font-size: 13px; font-weight: 500; }
	.fld input { min-height: 40px; box-sizing: border-box; padding: 0 10px; border-radius: 8px; border: 1px solid var(--bd); background: var(--sf); color: var(--tx); font: inherit; font-size: 14px; }
	.fld.small input { width: 84px; }
	.hint { font-size: 12px; font-weight: 400; color: var(--mu); }
	.keeps { display: flex; flex-wrap: wrap; gap: 12px; }
	.picks { display: flex; flex-wrap: wrap; gap: 4px 18px; }
	.check { display: flex; align-items: center; gap: 8px; font-size: 13px; font-weight: 400; min-height: 32px; }
	.check input { min-height: 0; }
	.note { margin: 0; padding: 10px 12px; border-radius: 8px; font-size: 13px; line-height: 1.45; }
	.note.warn { background: var(--ws); color: var(--wn); }
	.note.info { background: var(--as); color: var(--at); }
	.note.err { background: var(--es); color: var(--er); }
	.code { margin: 0; padding: 12px 14px; border-radius: 8px; background: var(--code); color: var(--code-tx); font-size: 12px; line-height: 1.6; overflow-x: auto; white-space: pre-wrap; word-break: break-word; }
	.code.stale { opacity: 0.6; }
	.primary { display: inline-flex; align-items: center; justify-content: center; border-radius: 8px; border: 0; background: var(--ac); color: var(--on); font: inherit; font-weight: 600; cursor: pointer; }
	.primary:disabled, .btn:disabled { opacity: 0.5; cursor: not-allowed; }
	.big { min-height: 44px; flex: 1; }
	.big2 { flex: 2; min-height: 44px; }
	.repos { display: flex; flex-direction: column; gap: 8px; }
	.repos button { display: flex; gap: 12px; align-items: flex-start; width: 100%; padding: 12px 14px; border-radius: 10px; text-align: left; font: inherit; font-weight: 400; color: var(--tx); cursor: pointer; background: var(--sf); border: 1px solid var(--bd); }
	.repos button.on { background: var(--as); border-color: var(--ac); }
	.repos .dot { flex: none; margin-top: 3px; width: 14px; height: 14px; border-radius: 50%; box-sizing: border-box; border: 2px solid var(--pa); }
	.repos button.on .dot { border: 4px solid var(--ac); }
	.repos .what { display: flex; flex-direction: column; gap: 3px; min-width: 0; }
	@media (max-width: 760px) { .fld.small input { width: 72px; } }
</style>
