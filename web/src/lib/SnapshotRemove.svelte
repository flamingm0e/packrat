<script>
	// Deleting ZFS snapshots someone picked (owner, 2026-12-18): the review
	// of a removal (what goes per dataset, what stays and why, the commands),
	// the typed confirmation, and the result. request is { snapshots } or
	// { group, dataset }; used on Backups (a group of another tool's) and on
	// a dataset's snapshot list (the ones ticked).
	import { api } from '#lib/api.js';
	import { bytes } from '#lib/format.js';

	let { request, readOnly = false, onclose = () => {}, ondone = () => {} } = $props();
	let plan = $state(null), error = $state(''), confirm = $state(''), busy = $state(false), result = $state(null);

	let seq = 0;
	$effect(() => {
		const q = request, mine = ++seq;
		plan = null; error = ''; confirm = ''; result = null;
		if (q) api.planSnapshotRemove(q).then((p) => { if (mine === seq) plan = p; }).catch((e) => { if (mine === seq) error = e.message; });
	});
	const many = $derived((plan?.count ?? 0) > 1);
	const day = (t) => new Date(t).toLocaleDateString(undefined, { year: 'numeric', month: 'short', day: 'numeric' });
	const canApply = $derived(!readOnly && plan && !plan.blocked && !busy && confirm.trim() === plan.confirm);

	async function apply() {
		busy = true; error = '';
		try {
			result = await api.applySnapshotRemove({ ...request, confirm: plan.confirm, revision: plan.revision });
			if (result.removed) ondone(result);
		} catch (e) { error = e.message; }
		busy = false;
	}
</script>

<section aria-labelledby="sr-h" class="card stack edge">
	<h3 id="sr-h">{#if request?.group}Remove every <span class="mono">{request.group}…</span> snapshot{request.dataset ? ` of ${request.dataset}` : ''}?{:else if request?.snapshots?.length === 1}Remove <span class="mono">{request.snapshots[0]}</span>?{:else}Remove {request?.snapshots?.length ?? 0} snapshots?{/if}</h3>
	{#if error}<p class="note err" role="alert">{error}</p>{/if}
	{#if result}
		<div class="note {result.ok ? 'info' : 'err'}" role="status">
			<strong>{result.ok ? `Removed ${result.removed} ${result.removed === 1 ? 'snapshot' : 'snapshots'}.` : `Removed ${result.removed} of ${result.plan.count}. ${result.failed.length} couldn't be removed:`}</strong>
			{#each result.failed ?? [] as f (f)}<div class="mono small">{f}</div>{/each}
		</div>
		<pre class="mono code">{result.log.join('\n')}</pre>
		<div class="row" style="gap: 8px"><button class="btn big" onclick={onclose}>Close</button></div>
	{:else if plan}
		{#each plan.warnings ?? [] as w, i (i)}<p class="note warn">{w}</p>{/each}
		{#if plan.count}
			<div class="tablewrap"><table>
				<thead><tr><th>Dataset</th><th style="text-align: right">Snapshots</th><th>From</th><th>To</th><th style="text-align: right">Unique</th></tr></thead>
				<tbody>
					{#each plan.datasets as d (d.name)}<tr><td class="mono">{d.name}</td><td class="mono" style="text-align: right">{d.count}</td><td style="color: var(--t2)">{day(d.oldest)}</td><td style="color: var(--t2)">{day(d.newest)}</td><td class="mono" style="text-align: right">{d.used_bytes ? bytes(d.used_bytes) : '0 B'}</td></tr>{/each}
					{#if plan.datasets.length > 1}<tr class="sum"><td>{plan.datasets.length} datasets</td><td class="mono" style="text-align: right">{plan.count}</td><td></td><td></td><td class="mono" style="text-align: right">{plan.used_bytes ? bytes(plan.used_bytes) : '0 B'}</td></tr>{/if}
				</tbody>
			</table></div>
		{/if}
		{#if plan.kept.length}
			<div class="kept">
				<strong style="font-size: 13px">{plan.kept.length === 1 ? 'This one stays' : `These ${plan.kept.length} stay`}</strong>
				{#each plan.kept as k (k.name)}<div class="small"><span class="mono">{k.name}</span><span class="muted"> · {k.why}</span></div>{/each}
			</div>
		{/if}
		{#if plan.blocked}<p class="note err">{plan.blocked}</p>{/if}
		{#each plan.notes ?? [] as n, i (i)}<p class="note info">{n}</p>{/each}
		{#if plan.count}
			<div>
				<div class="small muted" style="margin-bottom: 6px">What Packrat will run</div>
				<pre class="mono code">{plan.commands.join('\n')}</pre>
				<div class="mono small muted" style="margin-top: 8px">Same thing from a terminal: <span style="color: var(--tx)">{plan.pkr}</span></div>
			</div>
			<label class="fl"><span>Type <span class="mono">{plan.confirm}</span>{many ? ', the number of snapshots,' : ''} to confirm</span>
				<input class="mono danger-in" bind:value={confirm} spellcheck="false" autocomplete="off" disabled={readOnly} aria-label={many ? 'Type the number of snapshots to confirm' : "Type the snapshot's name to confirm"} /></label>
		{/if}
		{#if readOnly}<p class="small muted" style="margin: 0">Read-only mode: you can see the review; removing snapshots needs managing mode.</p>{/if}
		<div class="row" style="gap: 8px">
			<button class="btn big" onclick={onclose}>{!plan.count ? 'Close' : many ? 'Keep them' : 'Keep it'}</button>
			{#if plan.count}<button class="primary big2 danger-btn" disabled={!canApply} onclick={apply}>{busy ? 'Removing…' : `Remove ${plan.count} ${plan.count === 1 ? 'snapshot' : 'snapshots'}`}</button>{/if}
		</div>
	{:else if !error}
		<p class="small muted" style="margin: 0">Working out what this removes…</p>
	{:else}
		<div class="row" style="gap: 8px"><button class="btn big" onclick={onclose}>Close</button></div>
	{/if}
</section>

<style>
	.stack { display: flex; flex-direction: column; gap: 14px; }
	.edge { border: 2px solid var(--er); }
	h3 { margin: 0; font-size: 16px; font-weight: 600; color: var(--er); overflow-wrap: anywhere; }
	.note { margin: 0; padding: 10px 12px; border-radius: 8px; font-size: 13px; line-height: 1.45; overflow-wrap: anywhere; }
	.note.warn { background: var(--ws); color: var(--wn); }
	.note.info { background: var(--as); color: var(--at); }
	.note.err { background: var(--es); color: var(--er); }
	.code { margin: 0; padding: 12px 14px; border-radius: 8px; background: var(--code); color: var(--code-tx); font-size: 12px; line-height: 1.6; max-height: 260px; overflow: auto; white-space: pre-wrap; word-break: break-word; }
	.kept { display: flex; flex-direction: column; gap: 6px; padding: 12px; border-radius: 10px; border: 1px solid var(--bd); overflow-wrap: anywhere; }
	.sum td { font-weight: 600; }
	.fl { display: flex; flex-direction: column; gap: 6px; font-size: 12px; color: var(--mu); }
	.danger-in { min-height: 44px; box-sizing: border-box; padding: 0 10px; border-radius: 8px; border: 1px solid var(--er); background: var(--sf); color: var(--tx); font-size: 14px; }
	.primary { min-height: 44px; padding: 0 16px; border-radius: 8px; border: 0; font: inherit; font-weight: 600; cursor: pointer; }
	.primary:disabled, .btn:disabled { opacity: 0.5; cursor: not-allowed; }
	.danger-btn { background: var(--es); color: var(--er); border: 1px solid var(--er); }
	.big { min-height: 44px; flex: 1; }
	.big2 { flex: 2; }
</style>
