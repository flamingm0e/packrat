<script>
	import { onMount } from 'svelte';
	import { api, linked } from '#lib/api.js';
	import FileTab from './FileTab.svelte';
	import { available, preferences, touches } from './workspace.js';

	let places = $state(), error = $state(''), key;
	let prefs = $state({ split: false, hidden: false, pins: [] });
	let locations = $state(true), active = $state(0);
	let next = 0;
	const tab = (share, dir = '', snap = '') => ({ id: ++next, share, dir, snap });
	let panes = $state([]), refs = $state({}), all = $state([]);
	const pins = $derived(available(prefs.pins, all));
	const current = (side) => refs[panes[side]?.selected]?.ui();
	const focused = $derived(current(active));
	const transfers = $derived(Object.values(refs).reduce((n, ref) => n + (ref?.ui().transfersCount ?? 0), 0));

	onMount(async () => {
		try {
			const data = await api.filesPlaces();
			all = [...data.shares, ...(data.pools ?? []), ...(data.disks ?? []), ...data.remotes];
			const want = new URL(location.href).searchParams.get('share');
			const first = all.find((p) => p.id === want || p.name === want) ?? all[0];
			key = JSON.stringify(['packrat-files', linked?.name, data.admin, data.user]);
			try { prefs = preferences(localStorage.getItem(key)); } catch { /* storage disabled */ }
			locations = !matchMedia('(max-width: 760px)').matches;
			const left = tab(first?.id ?? '');
			panes = [{ tabs: [left], selected: left.id }];
			places = data;
			if (prefs.split) addPane();
		} catch (e) { error = e.message; }
	});

	function save() {
		try { localStorage.setItem(key, JSON.stringify(prefs)); } catch { /* session only */ }
	}
	function pin(share, dir) {
		const i = prefs.pins.findIndex((p) => p.share === share && p.dir === dir);
		if (i < 0) prefs.pins.push({ share, dir });
		else prefs.pins.splice(i, 1);
		save();
	}
	function addPane() {
		if (panes.length > 1) return;
		const { share, dir, snap } = current(0) ?? panes[0].tabs[0];
		const right = tab(share, dir, snap);
		panes.push({ tabs: [right], selected: right.id });
	}
	function toggle() {
		prefs.split = !prefs.split;
		if (prefs.split) addPane();
		else active = 0;
		save();
	}
	function addTab(side) {
		const { share, dir, snap } = current(side);
		const t = tab(share, dir, snap);
		panes[side].tabs.push(t);
		panes[side].selected = t.id;
		active = side;
	}
	function close(pane, i) {
		const [closed] = pane.tabs.splice(i, 1);
		if (closed.id === pane.selected) pane.selected = pane.tabs[Math.max(0, i - 1)].id;
	}
	// A tab changed the folders at these paths: the others showing them
	// read their lists again.
	function changed(from, paths) {
		for (const [id, ref] of Object.entries(refs)) {
			if (Number(id) !== from && touches(ref?.folder(), paths)) ref.reload();
		}
	}
	// Files dropped beside a list: the browser would leave Files to open them.
	function stray(ev) {
		if (ev.defaultPrevented || !ev.dataTransfer?.types.includes('Files')) return;
		ev.preventDefault();
		ev.dataTransfer.dropEffect = 'none';
	}
</script>

<svelte:window ondragover={stray} ondrop={stray} />

<div class="page">
	{#if error}<p class="banner err" role="alert">{error}</p>{/if}
	{#if places}
		{#if focused}
			{@render focused.header()}
			<div class="card tools">
				<button class="btn" aria-expanded={locations} onclick={() => locations = !locations}>Locations</button>
				{@render focused.actions()}
				<button class="btn hid" aria-pressed={prefs.hidden} title="Files and folders whose name starts with a dot" onclick={() => { prefs.hidden = !prefs.hidden; save(); }}>Hidden files</button>
				<button class="btn split" aria-pressed={prefs.split} onclick={toggle}>
					<svg width="17" height="17" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" aria-hidden="true"><rect x="3" y="4" width="18" height="16" rx="2" /><path d="M12 4v16" /></svg>
					Split view
				</button>
			</div>
		{/if}
		<div class="workspace">
			{#if locations && focused}
				<div class="locations">{@render focused.sidebar()}</div>
			{/if}
			<div class="panes">
				{#each panes as pane, side (side)}
					<!-- Keep tabs mounted so switching views preserves selection, history and uploads. -->
					<section hidden={side === 1 && !prefs.split} aria-label={side ? 'Right pane' : 'Left pane'}
						class:active={prefs.split && active === side}
						onfocuscapture={() => active = side} onpointerdowncapture={() => active = side}>
						<div class="tabs">
							{#each pane.tabs as t, i (t.id)}
								{@const ui = refs[t.id]?.ui()}
								<div class:chosen={pane.selected === t.id}>
									<button aria-pressed={pane.selected === t.id} title={ui?.path} onclick={() => { active = side; pane.selected = t.id; }}>{ui?.label || 'Files'}</button>
									{#if pane.tabs.length > 1}
										<button aria-label="Close {ui?.label} tab" disabled={ui?.locked} onclick={() => close(pane, i)}>×</button>
									{/if}
								</div>
							{/each}
							<button aria-label="New tab" onclick={() => addTab(side)}>+</button>
						</div>
						{#each pane.tabs as t (t.id)}
							<div hidden={pane.selected !== t.id}>
								<FileTab bind:this={refs[t.id]} {places} initial={t} {pin} {pins}
									active={active === side && pane.selected === t.id} split={prefs.split} hidden={prefs.hidden}
									other={prefs.split ? current(1 - side) : null} {changed} />
							</div>
						{/each}
					</section>
				{/each}
			</div>
		</div>
		{#if transfers}
		<details class="transfers" open>
			<summary>Transfers ({transfers})</summary>
		{#each panes as pane, side (side)}
			{#each pane.tabs as t (t.id)}
				{#if refs[t.id]}
					{@render refs[t.id].ui().transfers(() => {
						if (side && !prefs.split) toggle();
						pane.selected = t.id;
						active = side;
					})}
				{/if}
			{/each}
		{/each}
		</details>
		{/if}
	{/if}
</div>

<style>
	.page { gap: 14px; }
	.transfers { position: sticky; bottom: 8px; z-index: 2; display: grid; gap: 8px; max-height: 40vh; overflow: auto; background: var(--popover); border-radius: 12px; }
	summary { cursor: pointer; padding: 8px 14px; color: var(--t2); }
	.tools, .tabs, .tabs div, .split { display: flex; align-items: center; gap: 6px; }
	.tools { padding: 6px; flex-wrap: wrap; }
	.hid { margin-left: auto; }
	.hid[aria-pressed=true], .split[aria-pressed=true], .chosen { background: var(--as); color: var(--at); }
	.workspace, .panes { display: flex; align-items: flex-start; gap: 14px; }
	.locations { flex: 0 0 184px; min-width: 0; }
	.panes, section { flex: 1; min-width: 0; }
	.panes { flex-wrap: wrap; }
	section { flex-basis: min(100%, 355px); border: 1px solid var(--bd); border-radius: 12px; background: var(--sf); container-type: inline-size; }
	.active { border-color: var(--ac); }
	.tabs { margin: 0; padding: 6px; overflow: auto; border-bottom: 1px solid var(--bd); }
	.tabs div { border-radius: 6px; gap: 0; }
	.tabs button { max-width: 160px; text-overflow: ellipsis; white-space: nowrap; overflow: hidden; flex: none; min-height: 34px; padding: 0 10px; border: none; background: transparent; color: inherit; font: inherit; cursor: pointer; }
	.tabs button:hover { background: var(--sb); }
	.tabs button:disabled { opacity: .45; }
	@media (max-width: 1000px) {
		.workspace { flex-direction: column; align-items: stretch; }
		.locations { flex-basis: auto; max-height: 36vh; overflow: auto; }
	}
</style>
