<script>
	// One square per pool member; each links to its disk page.
	import { smartState } from './format.js';
	// bays: where each disk sits (by-id path → the enclosure's name for its
	// slot), shown over the disk's name when the enclosure is laid out.
	let { pool, disks, labels = false, bays = {} } = $props();

	const byName = $derived(Object.fromEntries((disks ?? []).map((d) => [d.name, d])));
	const items = $derived(
		pool.members
			.filter((m) => m.disk)
			.map((m) => {
				const d = byName[m.disk];
				const s = d?.smart;
				const cls = ['sq', m.role === 'parity' ? 'parity' : '', s?.standby ? 'standby' : '', s?.health === 'watch' ? 'watch' : '', s?.health === 'failing' ? 'failing' : '']
					.filter(Boolean)
					.join(' ');
				const title = `${m.disk} · ${m.role}${m.group && m.group !== m.role ? ' ' + m.group : ''} · ${smartState(s).label}: open disk details`;
				return { m, d, cls, title };
			})
	);
</script>

<div class="disks" role="group" aria-label="Disks in {pool.name}">
	{#each items as it (it.m.device)}
		{#if labels}
			<a class="lab" href="/storage/disks/{it.m.disk}" title={it.title} aria-label={it.title}>
				<span class={it.cls}></span>
				{#if bays[it.d?.by_id]}<span class="small bay">{bays[it.d.by_id]}</span>{/if}
				<span class="mono small">{it.m.disk}</span>
				<span class="small muted">{it.m.group && it.m.role !== 'mirror' ? it.m.group : ''}</span>
			</a>
		{:else}
			<a class={it.cls} href="/storage/disks/{it.m.disk}" title={it.title} aria-label={it.title}></a>
		{/if}
	{/each}
</div>

<style>
	.lab { display: flex; flex-direction: column; align-items: center; gap: 3px; min-width: 52px; padding: 6px 4px; border-radius: 8px; color: var(--t2); text-decoration: none; }
	.lab:hover { background: var(--sb); }
	.bay { font-weight: 600; color: var(--tx); }
	.lab .sq { width: 24px; height: 32px; }
</style>
