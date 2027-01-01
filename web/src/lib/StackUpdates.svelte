<script>
	// Update all, and the updates under way (docker-updates: UpdateAll,
	// Updating). Each stack is a job of its own; they run one after the
	// other, so one that doesn't come up doesn't stop the rest.
	import { onMount, untrack } from 'svelte';
	import { SvelteMap } from 'svelte/reactivity';
	import { api } from '#lib/api.js';

	let { stacks, readOnly, open = $bindable(false), onchange } = $props();

	// the review: a plan for each running stack with a newer image
	let rows = $state([]), loading = $state(false), busy = $state(false), err = $state('');
	const picked = $derived(rows.filter((r) => r.on && r.plan));
	const possible = $derived(rows.filter((r) => r.plan).length);
	// once per opening: the stacks refresh in the background, and what is
	// ticked stays
	$effect(() => { if (open) untrack(review); });
	async function review() {
		err = ''; rows = []; loading = true;
		const list = stacks.filter((s) => s.managed && s.update === 'newer');
		const out = await Promise.all(list.map(async (s) => {
			const r = { name: s.name, images: [...new Set(s.containers.filter((c) => c.update === 'newer').map((c) => c.image))] };
			if (!s.running) return { ...r, off: 'Left out: it’s stopped. Update it from its own page.' };
			if (s.job) return { ...r, off: `Left out: job ${s.job.id} is working on it.` };
			try { return { ...r, plan: await api.planStack({ action: 'redeploy', name: s.name }), on: true }; }
			catch (e) { return { ...r, off: `Left out: ${e.message}` }; }
		}));
		rows = out; loading = false;
	}
	const snap = (u) => !u.snapshot ? `No snapshot: ${u.no_snapshot}.` : `Snapshot of ${u.snapshot} first.${u.not_in?.length ? ` Not in it: ${u.not_in.join(', ')}.` : ''}`;
	const pkr = $derived('pkr stack update ' + (picked.length === possible ? '--all' : picked.map((r) => r.name).join(' ')));
	async function start() {
		busy = true; err = '';
		const bad = [];
		for (const r of picked) {
			try { const x = await api.applyStack({ action: 'redeploy', name: r.name, revision: r.plan.revision }); follow(x.job.id, r.name); }
			catch (e) { bad.push(`${r.name}: ${e.message}`); }
		}
		busy = false; open = false; err = bad.join('. ');
		onchange?.();
	}

	// the updates followed here: started from this page, or found running
	const jobs = new SvelteMap();
	export function follow(id, name) { if (!jobs.has(id)) { jobs.set(id, { id, name, state: 'waiting', progress: -1 }); poll(); } }
	$effect(() => {
		for (const s of stacks) if (s.job?.task === 'update-stack' || s.job?.task === 'rollback-stack') follow(s.job.id, s.name);
	});
	const active = (j) => j.state === 'waiting' || j.state === 'running';
	let polling = false;
	async function poll() {
		if (polling) return;
		polling = true;
		let ended = false;
		for (const j of [...jobs.values()].filter(active)) {
			try { const x = await api.job(j.id); jobs.set(j.id, { ...x, name: j.name }); if (!active(x)) ended = true; } catch { /* asked again in 3 s */ }
		}
		polling = false;
		if (ended) onchange?.();
	}
	onMount(() => { const t = setInterval(() => { if (!document.hidden && [...jobs.values()].some(active)) poll(); }, 3000); return () => clearInterval(t); });
	const list = $derived([...jobs.values()].sort((a, b) => a.id - b.id));
	const going = $derived(list.filter(active));
	const back = (j) => j.task === 'rollback-stack';
	const cancelable = $derived(going.filter((j) => j.state === 'waiting' || /^Download/.test(j.progress_text ?? '')));
	const title = $derived.by(() => {
		const what = list.length === 1 ? list[0].name : `${list.length} stacks`;
		if (list.length === 1 && back(list[0])) return going.length ? `Taking ${what} back to its previous images` : `${what}: back to its previous images`;
		return going.length ? `Updating ${what}` : `Update of ${what}`;
	});
	function text(j) {
		if (j.state === 'waiting') return j.waiting_for && !j.waiting_for.startsWith('stack updates') ? `Waiting for ${j.waiting_for}` : 'Waiting';
		if (j.state === 'running') return j.progress_text || 'Starting';
		if (j.state === 'done') return back(j) ? 'Runs its previous images again' : 'Updated';
		if (j.state === 'canceled') return 'Canceled: its containers weren’t touched';
		return j.result || 'Failed';
	}
	const tone = (j) => j.state === 'done' ? 'good' : j.state === 'failed' ? 'bad' : j.state === 'running' ? '' : 'muted';
	async function cancelAll() {
		err = '';
		// the waiting ones first, so none starts when the running one stops
		for (const j of [...cancelable].sort((a, b) => b.id - a.id)) { try { await api.cancelJob(j.id); } catch (e) { err = e.message; } }
		await poll(); onchange?.();
	}
</script>

{#if err && !open}<p class="note err" role="alert">{err}</p>{/if}
{#if open}
	<section class="card col" aria-labelledby="ua-h">
		<h2 id="ua-h">Update all</h2>
		<p>One after the other. If one doesn’t come up, the rest still go on, and that stack says so.</p>
		{#if loading}<p class="muted small" role="status">Reading what each update changes…</p>{/if}
		<div class="col" style="gap: 8px">
			{#each loading ? [] : rows as r (r.name)}
				<label class="pick" class:off={!r.plan}>
					<input type="checkbox" bind:checked={r.on} disabled={!r.plan || busy} />
					<span><strong class="mono">{r.name}</strong>{#if r.plan?.update.database}{' '}<span class="tag">Database</span>{/if}
						<span class="mono small sub">{r.images.join(', ')}</span>
						<span class="small muted sub">{r.off || snap(r.plan.update)}{r.plan?.update.no_back ? ` Can’t go back afterwards: ${r.plan.update.no_back}.` : ''}</span>
						{#each (r.plan?.warnings ?? []).filter((w) => w.includes('no longer has')) as w, i (i)}<span class="small sub" style="color: var(--wn)">{w}</span>{/each}</span>
				</label>
			{/each}
		</div>
		<p class="note warn">Going back later restores an app’s program, not its data. Untick a stack with a database if you’d rather watch its update yourself.</p>
		{#if picked.length}<div class="mono small muted">Same thing from a terminal: <span style="color: var(--tx)">{pkr}</span></div>{/if}
		<div class="row" style="gap: 8px">
			<button class="btn big" disabled={busy} onclick={() => (open = false)}>Cancel</button>
			<button class="go" disabled={readOnly || busy || loading || !picked.length} onclick={start}>{busy ? 'Starting…' : picked.length === 1 ? 'Update 1 stack' : `Update ${picked.length} stacks`}</button>
		</div>
	</section>
{/if}
{#if list.length}
	<section class="card col" aria-labelledby="up-h">
		<h2 id="up-h">{title}</h2>
		{#each list as j (j.id)}
			<div class="job">
				<strong class="mono">{j.name}</strong><span class={tone(j)} role="status">{text(j)}</span><a class="small" href="/jobs?job={j.id}">job {j.id}</a>
				{#if j.state === 'running'}<div class="bar" role="progressbar" aria-label="{j.name} progress" aria-valuenow={j.progress >= 0 ? Math.round(j.progress) : undefined} aria-valuemin="0" aria-valuemax="100"><i style="width: {Math.max(0, j.progress)}%"></i></div>{/if}
			</div>
		{/each}
		{#if going.length}
			<p class="small muted">It goes on if you close this page. While images download, the containers keep running and canceling changes nothing.</p>
			{#if cancelable.length}<div><button class="btn" disabled={readOnly} onclick={cancelAll}>{cancelable.length < going.length ? 'Cancel the ones not started' : going.length === 1 ? 'Cancel the update' : 'Cancel the updates'}</button></div>{/if}
		{:else}
			<div><button class="btn" onclick={() => jobs.clear()}>Close</button></div>
		{/if}
	</section>
{/if}

<style>
	h2 { margin: 0; font-size: 16px; font-weight: 600; }
	p { margin: 0; line-height: 1.5; }
	.col { display: flex; flex-direction: column; gap: 14px; }
	.pick { display: flex; align-items: flex-start; gap: 10px; padding: 10px 12px; border: 1px solid var(--bd); border-radius: 10px; cursor: pointer; }
	.pick.off { cursor: default; opacity: 0.75; }
	.pick input { width: 18px; height: 18px; margin: 1px 0 0; flex: none; accent-color: var(--ac); }
	.pick > span { min-width: 0; }
	.sub { display: block; margin-top: 3px; overflow-wrap: anywhere; }
	.note { padding: 10px 12px; border-radius: 8px; font-size: 13px; }
	.note.warn { background: var(--ws); color: var(--wn); }
	.note.err { background: var(--es); color: var(--er); }
	.big { flex: 1; min-height: 44px; }
	.go { flex: 2; min-height: 44px; border: 0; border-radius: 8px; background: var(--ac); color: var(--on); font: inherit; font-weight: 600; cursor: pointer; }
	.go:disabled { opacity: 0.5; cursor: not-allowed; }
	.job { display: grid; grid-template-columns: minmax(90px, auto) minmax(0, 1fr) auto; gap: 6px 14px; align-items: baseline; padding-top: 12px; border-top: 1px solid var(--bd); }
	.job span { overflow-wrap: anywhere; }
	.job .bar { grid-column: 1 / -1; }
	.good { color: var(--ok); }
	.bad { color: var(--er); }
</style>
