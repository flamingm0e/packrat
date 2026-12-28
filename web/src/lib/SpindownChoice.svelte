<script>
	// The spin-down box for a new or imported SnapRAID pool (Phase 22; design:
	// canvas/disk-spindown/NewPool.dc.html). Off unless ticked (Q65).
	import { api } from './api.js';
	import { LENGTHS, whyNot } from './spindown.js';

	// minutes: 0 is off; disks: the names of the pool's.
	let { minutes = $bindable(0), disks = [] } = $props();
	let view = $state(null), last = $state(20);
	$effect(() => { api.spindown().then((v) => (view = v)).catch(() => {}); });
	const why = $derived(whyNot(view, disks));
	// what was ticked goes when the disks picked since can't
	$effect(() => { if (why && minutes) minutes = 0; });
</script>

<div class="spin">
	<label class="tick"><input type="checkbox" checked={minutes > 0} disabled={!!why} onchange={(e) => (minutes = e.target.checked ? last : 0)} />
		<span>Spin down idle disks<span class="hint">{why || 'Lets each disk sleep when nothing uses it. Less power, heat and noise, but more starts and a wait at the first access.'}</span></span></label>
	{#if minutes}
		<div class="more">
			<label class="time">After no use for
				<select value={String(minutes)} onchange={(e) => (minutes = last = Number(e.target.value))}>
					{#each (view?.times ?? [0, 10, 20, 30, 60, 120]).filter(Boolean) as t (t)}<option value={String(t)}>{LENGTHS(t)}</option>{/each}
				</select>
			</label>
			<p>The first access after a sleep waits while a disk starts, often 10 seconds or more. You can change this later on the pool.</p>
		</div>
	{/if}
</div>

<style>
	.spin { display: flex; flex-direction: column; gap: 6px; font-size: 13px; }
	.tick { display: flex; align-items: flex-start; gap: 10px; padding: 4px 0; cursor: pointer; font-size: inherit; }
	.tick input { width: 18px; height: 18px; margin: 1px 0 0; flex: none; accent-color: var(--ac); }
	.tick input:disabled { cursor: not-allowed; }
	.hint { display: block; font-size: 12px; color: var(--mu); }
	.more { margin: 0 0 8px 28px; display: flex; flex-direction: column; gap: 10px; }
	.time { display: flex; flex-wrap: wrap; align-items: center; gap: 6px 12px; font-size: 13px; font-weight: 600; }
	select { width: auto; min-height: 44px; padding: 0 12px; border-radius: 8px; border: 1px solid var(--bd); background: var(--sf); color: var(--tx); font: inherit; font-size: 14px; font-weight: 400; }
	p { margin: 0; padding: 10px 12px; border-radius: 8px; background: var(--as); color: var(--at); font-size: 13px; line-height: 1.5; }
</style>
