<script>
	import { api } from '../api.js';
	import { visiblePoll } from '../poll.js';
	import { bytes, smartState } from '../format.js';
	import { drawingOf, rackCase, toCheck } from '../enclosure.js';
	import EnclosureDrawing from '../EnclosureDrawing.svelte';

	let { occupied, size, opacity, paused, disks = $bindable(null), onopen } = $props();
	let layout = $state.raw(null), models = $state.raw(null), error = $state(''), picked = $state(null);
	const enc = $derived(layout?.enclosure);
	const model = $derived(enc?.rack ? rackCase(enc, layout.drawing) : drawingOf(enc, models));
	const byId = $derived(Object.fromEntries((disks ?? []).map((d) => [d.by_id, d])));
	const useOf = (d) => d.system ? 'System' : d.usage?.pool || d.usage?.role || 'Unused';
	const watched = $derived(toCheck(enc, byId));
	const slot = $derived.by(() => {
		if (!picked) return null;
		const [g, s] = picked.split(':');
		return enc?.groups[g]?.slots[s];
	});
	const disk = $derived(slot && byId[slot.disk]);

	// The desktop widgets use these same disk readings. Fetch the catalog
	// only for a known case, once per mounted desktop layer.
	$effect(() => {
		if (paused) return;
		let live = true;
		const stop = visiblePoll(async (signal) => {
			try {
				const [inventory, next] = await Promise.allSettled([api.disks(signal), api.enclosure(signal)]);
				if (!live) return;
				if (inventory.status === 'rejected') {
					disks = null;
					throw inventory.reason;
				}
				disks = inventory.value.disks ?? [];
				if (next.status === 'rejected') throw next.reason;
				if (next.value.enclosure?.model && !models) {
					const catalog = await api.enclosureModels(signal);
					if (!live) return;
					models = catalog.models;
				}
				// A bay key is only meaningful within the layout it came from.
				if (JSON.stringify(next.value) !== JSON.stringify(layout)) {
					picked = null;
					layout = next.value;
				}
				error = '';
			} catch (e) {
				if (live) error = e.message;
			}
		}, 15000);
		return () => { live = false; stop(); };
	});
</script>

<svelte:window onkeydown={(e) => { if (e.key === 'Escape') picked = null; }} />
<div class="layer" style:left={occupied + 'px'}>
	{#if error || (layout && !enc?.groups.length)}
		<button class="btn" onclick={() => onopen('storage', '/storage/disks')}>{error ? 'Enclosure unavailable · Open Disks' : 'Set up an enclosure in Storage › Disks'}</button>
	{:else if enc}
		<div class="drawing" class:selected={!!disk} style:--opacity={opacity / 100} style:width={size + '%'}
			style:max-width={model ? `min(1020px, ${(model.drawing.width / model.drawing.height) * size * 0.68}vh)` : '900px'}>
			{#if model}
				<EnclosureDrawing desktop {model} {enc} {byId} {useOf} bind:picked />
			{:else}
				{#each enc.groups as group, gi}
					<strong>{group.label}</strong>
					<div class="slots" style:grid-template-columns="repeat({group.columns}, minmax(64px, 1fr))">
						{#each group.slots as bay, si}
							{@const d = byId[bay.disk]}
							{@const key = gi + ':' + si}
							<button class="btn" disabled={!d} aria-pressed={picked === key} onclick={() => picked = picked === key ? null : key}>
								{bay.label}
								{#if d}
									<span class="mono">{d.name}</span>
									<span class="pill {smartState(d.smart).cls}">{smartState(d.smart).label}</span>
								{:else}{bay.disk ? 'Missing' : 'Empty'}{/if}
							</button>
						{/each}
					</div>
				{/each}
			{/if}
		</div>
		<div class="selection">
			{#if disk}
				<div class="info" aria-live="polite">
					<div><b>{slot.label} · <span class="mono">{disk.name}</span></b><br /><span class="small muted">{bytes(disk.size_bytes)} · {useOf(disk)}</span></div>
					<span class="pill {smartState(disk.smart).cls}">{smartState(disk.smart).label}</span>
					{#if disk.smart?.temperature_c && !disk.smart.standby}<span class="mono">{disk.smart.temperature_c} °C</span>{/if}
					<button class="btn" onclick={() => onopen('storage', '/storage/disks/' + encodeURIComponent(disk.name))}>Open disk →</button>
					<button class="btn" aria-label="Clear bay selection" onclick={() => picked = null}>×</button>
				</div>
			{:else}
				<button class="caption small" onclick={() => onopen('storage', '/storage/disks')}>{enc.name || 'Enclosure'}{#if watched} · <span>{watched} to check</span>{/if}</button>
			{/if}
		</div>
	{/if}
</div>

<style>
	.layer { position: absolute; inset: 0 12px 0 auto; min-width: 300px; display: flex; flex-direction: column; align-items: center; justify-content: safe center; gap: 18px; pointer-events: none; }
	.layer > * { pointer-events: auto; }
	.drawing { opacity: var(--opacity); flex: none; }
	.drawing:hover, .drawing:focus-within, .drawing.selected { opacity: 1; }
	.slots { display: grid; gap: 6px; overflow: auto; margin: 6px 0 12px; }
	.slots button { flex-direction: column; white-space: normal; overflow-wrap: anywhere; }
	.slots button[aria-pressed=true] { border-color: var(--ac); }
	/* Reserve the details row so picking a bay doesn't move the drawing. */
	.selection { display: grid; place-items: center; min-height: 70px; max-width: 100%; flex: none; }
	.info { display: flex; align-items: center; justify-content: center; flex-wrap: wrap; gap: 12px; padding: 12px 16px; border-radius: 16px; border: 1px solid var(--bd); background: var(--glass, var(--popover)); backdrop-filter: var(--blur); overflow-wrap: anywhere; }
	.caption { border: 0; background: none; color: var(--t2); cursor: pointer; }
	.caption span { color: var(--wn); }
	.caption:hover { text-decoration: underline; }
</style>
