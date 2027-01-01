<script>
	// Picks a known case in two steps (owner, 2027-01-01: "another dropdown
	// that picks the vendor and then a list of the supported enclosures"):
	// the vendor, then its enclosures. A 10-inch rack you build is listed
	// with the vendors and has no second step.
	import { vendorsOf } from './enclosure.js';

	// label: the first list's; none: what its first option says; vendor: the vendor picked, or 'rack';
	// value: the case's id, 'rack', or '' until one is picked; onpick: called
	// with the value once there is one.
	let { models, rack = false, label = 'Vendor', none = 'Choose…', vendor = $bindable(''), value = $bindable(''), onpick = () => {} } = $props();
	const list = $derived(models.filter((m) => m.maker === vendor));
	function pickVendor(v) {
		vendor = v;
		value = v === 'rack' ? 'rack' : '';
		if (value) onpick(value);
	}
	function pickCase(id) {
		value = id;
		if (id) onpick(id);
	}
</script>

<label class="fl small">{label}
	<select value={vendor} onchange={(e) => pickVendor(e.currentTarget.value)}>
		<option value="">{none}</option>
		{#each vendorsOf(models) as v (v)}<option value={v}>{v}</option>{/each}
		{#if rack}<option value="rack">A 10-inch rack you build</option>{/if}
	</select>
</label>
{#if list.length}
	<label class="fl small">Enclosure
		<select value={value} onchange={(e) => pickCase(e.currentTarget.value)}>
			<option value="">Choose…</option>
			{#each list as m (m.id)}<option value={m.id}>{m.name}</option>{/each}
		</select>
	</label>
{/if}

<style>
	.fl { display: flex; flex-direction: column; gap: 4px; }
	.fl select { min-height: 34px; padding: 0 8px; border-radius: 8px; border: 1px solid var(--bd); background: var(--sf); color: var(--tx); font: inherit; min-width: 0; }
</style>
