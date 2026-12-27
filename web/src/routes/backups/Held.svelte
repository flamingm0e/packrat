<script>
	// This NAS's copies on a linked system that no plan here sends (Phase
	// 20): after a reinstall, or once a plan was deleted. Each can be
	// brought back, as from a plan's restore points.
	import { size } from '#lib/format.js';

	let { held, when = (t) => t ?? '—', onback = () => {} } = $props();
	const list = $derived(held.datasets.filter((d) => !d.plan));
	let all = $state({});
</script>

<section class="card detail" aria-labelledby="hd-h">
	<div><div class="small muted">This NAS's copies, sent by no plan here</div><h2 id="hd-h" class="mono big-name">{held.system}</h2></div>
	{#if held.waits}<p class="note warn">{held.reason}</p>{:else}<p class="small muted" style="margin: 0">{held.system} has them from an earlier plan, or from before this NAS was reinstalled. They stay there as they are. To go on with one, bring its newest copy back, then make a replication plan with the plan's old name.</p>{/if}
	{#each list as d (d.name)}
		<div>
			<h3><span class="mono">{d.source || d.name}</span> <span class="small muted">· {d.copies.length}{d.encrypted ? ' · encrypted' : ''}</span></h3>
			{#each all[d.name] ? d.copies : d.copies.slice(0, 3) as c (c.name)}
				<div class="point"><span>{when(c.created)}</span><span class="mono small muted">{size(c.size_bytes)}</span><button class="btn sm spacer" aria-label="Bring back the copy of {d.name}, {when(c.created)}" onclick={() => onback({ dataset: d.name, copy: c.name })}>Bring back…</button></div>
			{/each}
			{#if d.copies.length > 3 && !all[d.name]}<button class="btn sm" onclick={() => (all[d.name] = true)}>Show all {d.copies.length}</button>{/if}
		</div>
	{/each}
</section>

<style>
	.detail { display: flex; flex-direction: column; gap: 14px; }
	h3 { margin: 0 0 6px; font-size: 14px; font-weight: 600; }
	.big-name { margin: 0; font-size: 22px; font-weight: 500; }
	.point { display: flex; flex-wrap: wrap; gap: 6px 12px; align-items: center; padding: 8px 0; border-top: 1px solid var(--bd); font-size: 13px; }
	.note { margin: 0; padding: 10px 12px; border-radius: 8px; font-size: 13px; line-height: 1.5; background: var(--ws); color: var(--wn); }
	.sm { min-height: 32px; padding: 0 10px; font-size: 13px; }
</style>
