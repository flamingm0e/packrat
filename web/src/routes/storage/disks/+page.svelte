<script>
	// Storage › Disks (design: canvas/desktop-rail/StorageDisks.dc.html;
	// owner, 2026-12-17): every disk, and the enclosure: where each one sits,
	// laid out once by hand (GET/POST /api/v1/enclosure, a file of Packrat's
	// own, so it can be changed in read-only mode too).
	import { api } from '#lib/api.js';
	import { bytes, smartState, years } from '#lib/format.js';
	import { caseOf, casesFor, drawingOf, rackCase, rackDraft, rackGroups, rackOnly, seenFrom } from '#lib/enclosure.js';
	import EnclosureDrawing from '#lib/EnclosureDrawing.svelte';
	import RackBuilder from '#lib/RackBuilder.svelte';

	let disks = $state([]), pools = $state([]), enc = $state(null), encDrawing = $state(null), loaded = $state(false), error = $state('');
	async function load() {
		try {
			const [d, p, e] = await Promise.all([api.disks(), api.pools(), api.enclosure().catch(() => null)]);
			disks = d.disks ?? []; pools = p.pools ?? [];
			if (!draft) { enc = e?.enclosure ?? null; encDrawing = e?.drawing ?? null; }
			error = '';
		} catch (e) { error = e.message; }
		loaded = true;
	}
	$effect(() => {
		load();
		const t = setInterval(load, 30000);
		return () => clearInterval(t);
	});

	const byId = $derived(Object.fromEntries(disks.map((d) => [d.by_id, d])));
	const useOf = (d) => (d.system ? 'System' : d.usage ? [d.usage.pool, d.usage.role].filter(Boolean).join(' · ') : 'Unused');
	// in no pool and not mounted: its page offers to format or mount it
	const unassigned = (d) => !d.usage && !d.system;
	const temp = (d) => (d.smart?.temperature_c ? `${d.smart.temperature_c} °C` : '');
	const placed = $derived(new Set((enc?.groups ?? []).flatMap((g) => g.slots.map((s) => s.disk)).filter(Boolean)));
	const loose = $derived(disks.filter((d) => !placed.has(d.by_id)));

	// Worth knowing: what a look at the disks should not miss.
	const notes = $derived([
		...pools.filter((p) => p.imported && p.health !== 'healthy').map((p) => ({ cls: p.health === 'failed' ? 'err' : 'warn', text: `Pool ${p.name} is ${p.health}.` })),
		...disks.filter((d) => ['watch', 'failing'].includes(d.smart?.health)).map((d) => ({ cls: d.smart.health === 'failing' ? 'err' : 'warn', text: `Disk ${d.name}: ${d.smart.notes?.[0] ?? d.smart.health}.` })),
		...disks.filter((d) => d.usage?.engine === 'filesystem').map((d) => ({ cls: 'warn', text: `${d.name} (${d.usage.role || d.usage.pool}) is used on its own, with no redundancy: if it fails, its data is lost.` })),
		...(enc?.groups ?? []).flatMap((g) => g.slots.filter((s) => s.disk && !byId[s.disk]).map((s) => ({ cls: 'warn', text: `${s.label}: the disk laid out there is missing.` })))
	]);

	// The bay picked in the drawing.
	let picked = $state(null); // 'group:slot'
	const pickedDisk = $derived.by(() => {
		if (!picked || !enc) return null;
		const [g, s] = picked.split(':').map(Number);
		const slot = enc.groups[g]?.slots[s];
		return slot?.disk ? { slot, group: enc.groups[g], d: byId[slot.disk] ?? null } : null;
	});
	let led = $state(''), ledOn = $state(false);
	async function locate(d) {
		led = '';
		try { led = (await api.locateDisk(d.name, !ledOn)).message; ledOn = !ledOn; } catch (e) { led = e.message; }
	}
	$effect(() => { picked; led = ''; ledOn = false; });

	// Laying it out: a copy to change, saved whole.
	let draft = $state(null), saveErr = $state(''), busy = $state(false);
	let bayCount = $state(0), bayCols = $state(4);
	const dataDisks = $derived(disks.filter((d) => !d.system));
	// Known cases (owner, 2026-12-17: the Jonsbo N series): a layout to
	// start from, its bays filled with the disks in name order, spinning
	// disks in the 3.5-inch bays and SATA SSDs in the 2.5-inch ones.
	let models = $state([]), model = $state(''), rackKinds = $state([]);
	// The catalog: the cases and the rack modules. Editing a saved rack
	// waits for it (#383), as its disks are matched to its modules by it.
	let catalog = $state('loading'), editErr = $state('');
	let catalogLoad = null;
	function loadCatalog() {
		catalog = 'loading';
		catalogLoad = api.enclosureModels().then((m) => { models = m.models ?? []; rackKinds = m.rack_modules ?? []; catalog = 'ok'; }).catch((e) => { catalog = 'failed'; editErr = e.message; });
		return catalogLoad;
	}
	$effect(() => { loadCatalog(); });
	// A 10-inch rack you build (owner, 2026-12-19): the builder holds the
	// rack; its groups come from the server's lay-out when it is saved.
	let rackLayout = $state(null);
	function newRack() {
		draft = { name: '10-inch rack', rack: { units: 4, modules: [{ key: 1, kind: 'ssd4', disks: [] }, { key: 2, kind: 'vent', disks: [] }] }, groups: [] };
		rackLayout = null; saveErr = ''; picked = null;
	}
	// the case lists, by maker (owner, 2026-12-19: UGREEN beside Jonsbo)
	const makers = $derived([...new Set(models.map((m) => m.maker))]);
	const inOrder = (list) => [...list].sort((a, b) => a.name.localeCompare(b.name, undefined, { numeric: true }));
	function fromModel(id) {
		if (id === 'rack') return newRack();
		const m = models.find((x) => x.id === id);
		if (!m) return;
		const hdd = inOrder(dataDisks.filter((d) => d.rotational)), ssd = inOrder(dataDisks.filter((d) => !d.rotational && d.transport !== 'nvme')), nvme = inOrder(dataDisks.filter((d) => d.transport === 'nvme'));
		// spinning disks in the 3.5-inch bays, SATA SSDs in the 2.5-inch
		// ones, NVMe disks in the M.2 slots (owner, 2026-12-19: UGREEN's)
		const from = (g) => (g.label.startsWith('2.5') ? ssd : g.label === 'M.2' ? nvme : hdd);
		draft = { name: m.enclosure.name, model: m.id, groups: m.enclosure.groups.map((g) => ({ label: g.label, columns: g.columns, slots: g.slots.map((s) => ({ label: s.label, disk: from(g).shift()?.by_id ?? '' })) })) };
		saveErr = ''; picked = null;
	}
	function start() {
		if (model) return fromModel(model);
		const n = Math.min(64, Math.max(1, Math.round(bayCount) || dataDisks.length || 4));
		const sorted = [...dataDisks].sort((a, b) => a.name.localeCompare(b.name, undefined, { numeric: true }));
		draft = { name: 'A layout of my own', groups: [{ label: 'Front', columns: Math.min(24, Math.max(1, Math.round(bayCols) || 4)), slots: Array.from({ length: n }, (_, i) => ({ label: `Bay ${i + 1}`, disk: sorted[i]?.by_id ?? '' })) }] };
		saveErr = '';
	}
	async function editIt() {
		editErr = '';
		if (enc.rack) {
			if (catalog !== 'ok') await (catalog === 'loading' && catalogLoad ? catalogLoad : loadCatalog());
			if (catalog !== 'ok') { editErr = `Couldn't load the rack modules (${editErr || 'no answer'}), so the rack can't be edited without losing which disk is in each bay.`; return; }
			let rack;
			try { rack = rackDraft(enc, rackKinds); } catch (e) { editErr = `Can't edit the rack: ${e.message}.`; return; }
			draft = { ...JSON.parse(JSON.stringify(enc)), rack };
		} else draft = JSON.parse(JSON.stringify(enc));
		rackLayout = null; saveErr = ''; picked = null;
	}
	function addGroup() { if (draft.groups.length < 12) draft.groups.push({ label: 'M.2', columns: 4, slots: [{ label: 'M.2 1', disk: '' }] }); }
	function addSlot(g) { if (g.slots.length < 64) g.slots.push({ label: `${g.label === 'Front' ? 'Bay' : g.label} ${g.slots.length + 1}`, disk: '' }); }
	// A known case drawn as the case (owner, 2026-12-18): the saved layout's
	// case, when it has a drawing. A layout keeps its case only while it has
	// the case's bays: the editor drops it when a bay or group is added or
	// removed, and offers the cases the bays match.
	const drawn = $derived(draft ? null : (enc?.rack ? rackCase(enc, encDrawing) : drawingOf(enc, models)));
	const draftCases = $derived(draft && !draft.rack ? casesFor(draft, models) : []);
	const draftCase = $derived(draft && !draft.rack ? caseOf(draft, models) : null);
	const usedIn = (disk, slot) => !!disk && draft.groups.some((g) => g.slots.some((s) => s !== slot && s.disk === disk));
	async function save() {
		busy = true; saveErr = '';
		try {
			if (draft.rack) {
				// laid out again now, so the groups are the rack's as saved
				const rack = rackOnly(draft.rack), l = await api.rackLayout(rack);
				await api.saveEnclosure({ name: draft.name.trim(), rack, groups: rackGroups(draft.rack, rackKinds, l.enclosure.groups) });
				draft = null;
				await load();
				return;
			}
			await api.saveEnclosure({ name: draft.name.trim(), ...(draftCase ? { model: draftCase.id } : {}), groups: draft.groups.map((g) => ({ label: g.label.trim(), columns: Math.round(g.columns) || 1, slots: g.slots.map((s) => ({ label: s.label.trim(), disk: s.disk })) })) });
			draft = null;
			await load();
		} catch (e) { saveErr = e.message; } finally { busy = false; }
	}
	let clearAsk = $state(false);
	async function clear() {
		if (!clearAsk) { clearAsk = true; return; }
		clearAsk = false; busy = true;
		try { await api.clearEnclosure(); draft = null; enc = null; picked = null; await load(); } catch (e) { saveErr = e.message; } finally { busy = false; }
	}

	// All disks
	let filter = $state('All');
	const group = (d) => (d.usage?.engine === 'system' ? 'System' : !d.usage ? 'Unassigned' : ['filesystem'].includes(d.usage.engine) ? 'Other' : d.usage.pool);
	const filters = $derived(['All', ...pools.map((p) => p.name), 'Other', 'System', 'Unassigned'].filter((f) => f === 'All' || disks.some((d) => group(d) === f)));
	const shown = $derived(disks.filter((d) => filter === 'All' || group(d) === filter));
</script>

<div class="page">
	<header class="row">
		<div>
			<h1>Disks</h1>
			<p class="muted" style="margin: 6px 0 0">{disks.length} {disks.length === 1 ? 'disk' : 'disks'}: where each one sits, its health and what it is used for.</p>
		</div>
		<div class="row spacer" style="gap: 8px"><button class="btn" onclick={load}>Refresh</button></div>
	</header>
	<nav class="seg tabs" aria-label="Storage"><a class="segl" href="/storage">Pools</a><a class="segl" aria-current="page" href="/storage/disks">Disks</a><a class="segl" href="/storage/remotes">Remotes</a></nav>

	{#if error}<div class="banner err" role="alert">Can't reach packratd: {error}</div>{/if}
	{#if notes.length}
		<section class="card know" aria-label="Worth knowing">
			<b>Worth knowing</b>
			{#each notes as n (n.text)}<div class="kn"><span class="dot {n.cls}"></span><span>{n.text}</span></div>{/each}
		</section>
	{/if}

	<section class="card" aria-labelledby="enc-h" style="display: flex; flex-direction: column; gap: 12px">
		<div class="row">
			<div>
				<h2 id="enc-h">Enclosure</h2>
				{#if enc && !draft}<p class="small muted" style="margin: 2px 0 0">{enc.name || 'A layout of my own'}{drawn ? ` · ${seenFrom(drawn.drawing.view)}` : ''} · {enc.groups.reduce((n, g) => n + g.slots.length, 0)} slots</p>{/if}
			</div>
			{#if enc && !draft}<div class="row spacer"><button class="btn" onclick={editIt}>Edit enclosure</button></div>{/if}
		</div>
		{#if editErr && enc && !draft}<div class="row" style="gap: 10px; flex-wrap: wrap"><p class="small err-t" role="alert">{editErr}</p><button class="btn" onclick={editIt}>Try again</button></div>{/if}

		{#if draft}
			<div class="row" style="gap: 10px; flex-wrap: wrap; align-items: flex-end">
				<label class="fl small" style="flex: 1; min-width: 200px">Name<input bind:value={draft.name} maxlength="60" /></label>
				{#if draftCases.length}
					<label class="fl small">Case
						<select value={draftCase?.id ?? ''} onchange={(e) => (draft.model = e.currentTarget.value)}>
							<option value="">A layout of my own</option>
							{#each draftCases as m (m.id)}<option value={m.id}>{m.maker} {m.name}</option>{/each}
						</select>
					</label>
				{/if}
				{#if models.length}
					<label class="fl small">Start again from a case
						<select value="" onchange={(e) => { fromModel(e.currentTarget.value); e.currentTarget.value = ''; }}>
							<option value="">Choose…</option>
							{#each makers as mk (mk)}<optgroup label={mk}>{#each models.filter((x) => x.maker === mk) as m (m.id)}<option value={m.id}>{m.maker} {m.name}</option>{/each}</optgroup>{/each}
							{#if rackKinds.length}<option value="rack">A 10-inch rack you build</option>{/if}
						</select>
					</label>
				{/if}
			</div>
			{#if draft.rack}
				<RackBuilder bind:rack={draft.rack} kinds={rackKinds} {disks} {byId} {useOf} bind:layout={rackLayout} />
			{:else}
			{#each draft.groups as g, gi (gi)}
				<div class="grp">
					<div class="row" style="gap: 10px; flex-wrap: wrap">
						<label class="fl small">Group<input bind:value={g.label} maxlength="40" style="width: 140px" /></label>
						<label class="fl small">Bays in a row<input type="number" min="1" max="24" bind:value={g.columns} style="width: 90px" /></label>
						<span class="spacer"></span>
						<button class="btn" disabled={g.slots.length >= 64} onclick={() => addSlot(g)}>Add a bay</button>
						{#if draft.groups.length > 1}<button class="btn" onclick={() => draft.groups.splice(gi, 1)}>Remove group</button>{/if}
					</div>
					<div class="bays" style="--cols: {Math.min(24, Math.max(1, Math.round(g.columns) || 1))}">
						{#each g.slots as s, si (si)}
							<div class="bay edit">
								<div class="row" style="gap: 4px"><input class="bl" aria-label="Name of slot {si + 1}" bind:value={s.label} maxlength="40" /><button class="xb" aria-label="Remove {s.label}" disabled={g.slots.length < 2} onclick={() => g.slots.splice(si, 1)}>×</button></div>
								<select aria-label="Disk in {s.label}" bind:value={s.disk}>
									<option value="">Empty</option>
									{#if s.disk && !byId[s.disk]}<option value={s.disk}>Missing disk</option>{/if}
									{#each disks as d (d.by_id)}<option value={d.by_id} disabled={usedIn(d.by_id, s)}>{d.name} · {bytes(d.size_bytes)}{d.model ? ` · ${d.model}` : ''}</option>{/each}
								</select>
							</div>
						{/each}
					</div>
				</div>
			{/each}
			{/if}
			<div class="row" style="gap: 8px; flex-wrap: wrap">
				{#if !draft.rack}<button class="btn" disabled={draft.groups.length >= 12} onclick={addGroup}>Add a group</button>{/if}
				<span class="spacer"></span>
				{#if enc}<button class="btn danger" disabled={busy} onclick={clear} onblur={() => (clearAsk = false)}>{clearAsk ? 'Click again to remove' : 'Remove the layout'}</button>{/if}
				<button class="btn" disabled={busy} onclick={() => (draft = null)}>Cancel</button>
				<button class="btn primary" disabled={busy} onclick={save}>{busy ? 'Saving…' : 'Save'}</button>
			</div>
			{#if saveErr}<p class="small err-t" role="alert">{saveErr}</p>{/if}
			{#if draftCase?.drawing}<p class="small muted" style="margin: 0">Saved as the {draftCase.maker} {draftCase.name}, this layout is drawn as the case, each disk in its bay. Adding or removing a bay or a group makes it a layout of your own, drawn as a grid.</p>{/if}
			<p class="small muted" style="margin: 0">Kept by this NAS in <span class="mono">/etc/packrat/enclosure.toml</span>. Nothing on the disks changes.</p>
		{:else if enc}
			{#snippet grid(g, gi, cols)}
				<div class="small muted">{g.label}</div>
				<div class="bays" style="--cols: {cols}">
					{#each g.slots as s, si (si)}
						{@const d = byId[s.disk]}
						{@const st = d ? smartState(d.smart) : null}
						{#if !s.disk}
							<div class="bay empty"><b>{s.label}</b><span class="small muted">Empty</span></div>
						{:else if !d}
							<div class="bay missing"><i class="strip warn"></i><b>{s.label}</b><span class="small" style="color: var(--wn)">Missing</span><span class="small muted mono ell">{s.disk.replace('/dev/disk/by-id/', '')}</span></div>
						{:else}
							<button class="bay" class:on={picked === `${gi}:${si}`} aria-pressed={picked === `${gi}:${si}`} aria-label="{s.label}: {d.name}, {useOf(d)}, {st.label}" onclick={() => (picked = picked === `${gi}:${si}` ? null : `${gi}:${si}`)}>
								<i class="strip {st.cls}"></i>
								<b>{s.label}</b>
								<span class="mono small dev">{d.name}</span>
								<span class="small muted">{bytes(d.size_bytes)}{temp(d) ? ` · ${temp(d)}` : ''}</span>
								<span class="small muted ell">{useOf(d)}</span>
							</button>
						{/if}
					{/each}
				</div>
			{/snippet}
			{#snippet looseDisks()}
			{#if loose.length}
				<div class="row small" style="gap: 6px; flex-wrap: wrap"><span class="muted">In no slot of the enclosure:</span>{#each loose as d (d.name)}<a class="tag mono" href="/storage/disks/{d.name}">{d.name}</a>{/each}</div>
			{/if}
			{/snippet}
			{#if drawn}
				<div class="drawn">
					<EnclosureDrawing model={drawn} {enc} {byId} {useOf} bind:picked />
					<div class="side">
						{#if pickedDisk?.d}
							{@const d = pickedDisk.d}
							{@const st = smartState(d.smart)}
							<div class="detail card-d">
								<div class="row" style="gap: 8px; align-items: baseline"><b style="font-size: 15px">{pickedDisk.slot.label}</b><span class="mono" style="color: var(--t2)">{d.name}</span><span class="spacer"></span><span class="pill {st.cls}">{st.label}</span></div>
								<span style="color: var(--t2)">{[d.model, bytes(d.size_bytes), temp(d)].filter(Boolean).join(' · ')}</span>
								<span class="muted">{pickedDisk.group.label}</span>
								<span class="muted">Used for: <span style="color: var(--tx)">{useOf(d)}</span></span>
								<span class="mono small muted" style="overflow-wrap: anywhere">{d.by_id}</span>
								<div class="row" style="gap: 8px; flex-wrap: wrap; margin-top: 4px">
									<button class="btn" onclick={() => locate(d)}>{ledOn ? 'Stop blinking' : 'Blink bay LED'}</button>
									<a class="btn linkbtn" class:primary={unassigned(d)} href="/storage/disks/{d.name}">{unassigned(d) ? 'Format or mount…' : 'Open disk'}</a>
								</div>
								{#if led}<p class="small muted" style="margin: 0" role="status">{led}</p>{/if}
							</div>
						{:else}
							<p class="small muted" style="margin: 0">Pick a bay to see its disk.</p>
						{/if}
						{#each enc.groups as g, gi (gi)}
							{#if !drawn.drawing.bays[gi].length}{@render grid(g, gi, 2)}{/if}
						{/each}
						{#if drawn.note}<p class="small muted" style="margin: 0">{drawn.note}</p>{/if}
						{@render looseDisks()}
						<div class="legend small">
							<span><i class="strip ok"></i>OK</span><span><i class="strip warn"></i>Watch</span><span><i class="strip err"></i>Failing</span><span><i class="strip"></i>Standby or unknown</span><span><i class="lg-empty"></i>Empty</span>
						</div>
					</div>
				</div>
			{:else}
				{#each enc.groups as g, gi (gi)}{@render grid(g, gi, g.columns)}{/each}
			{#if pickedDisk?.d}
				{@const d = pickedDisk.d}
				{@const st = smartState(d.smart)}
				<div class="detail">
					<span><b>{pickedDisk.slot.label}</b> · <span class="mono">{d.name}</span></span>
					<span style="color: var(--t2)">{d.model || ''}</span>
					<span class="mono small muted ell">{d.by_id}</span>
					<span class="pill {st.cls}">{st.label}</span>
					<span class="spacer"></span>
					<button class="btn" onclick={() => locate(d)}>{ledOn ? 'Stop blinking' : 'Blink bay LED'}</button>
					<a class="btn linkbtn" class:primary={unassigned(d)} href="/storage/disks/{d.name}">{unassigned(d) ? 'Format or mount…' : 'Open disk'}</a>
				</div>
				{#if led}<p class="small muted" style="margin: 0" role="status">{led}</p>{/if}
			{/if}
				{@render looseDisks()}
			{/if}
		{:else if loaded}
			<p class="muted" style="margin: 0">Draw your NAS once, and every disk shows in its bay: on this page, on each pool, and when one needs replacing.</p>
			<div class="row" style="gap: 10px; flex-wrap: wrap; align-items: flex-end">
				{#if models.length}
					<label class="fl small">Case
						<select bind:value={model}>
							<option value="">A layout of my own</option>
							{#each makers as mk (mk)}<optgroup label={mk}>{#each models.filter((x) => x.maker === mk) as m (m.id)}<option value={m.id}>{m.maker} {m.name}</option>{/each}</optgroup>{/each}
							{#if rackKinds.length}<option value="rack">A 10-inch rack you build</option>{/if}
						</select>
					</label>
				{/if}
				{#if model === 'rack'}
					<span class="small muted" style="align-self: center">Its height, then the modules that fill it from the top: hot-swap bays, shelves and plates.</span>
					<span class="spacer"></span>
					<button class="btn primary" onclick={start}>Build the rack</button>
				{:else if model}
					{@const m = models.find((x) => x.id === model)}
					<span class="small muted" style="align-self: center">{m.enclosure.groups.map((g) => `${g.label}: ${g.slots.length}`).join(' · ')}{m.note ? ` · ${m.note}` : ''}</span>
					<span class="spacer"></span>
					<button class="btn primary" onclick={start}>Lay out the enclosure</button>
				{:else}
				<label class="fl small">Bays<input type="number" min="1" max="64" placeholder={String(dataDisks.length || 4)} bind:value={bayCount} style="width: 90px" /></label>
				<label class="fl small">Bays in a row<input type="number" min="1" max="24" bind:value={bayCols} style="width: 90px" /></label>
				<button class="btn primary" onclick={start}>Lay out the enclosure</button>
				{/if}
			</div>
			<p class="small muted" style="margin: 0">The bays start filled with the disks in name order; move each to where it really sits (Blink bay LED on a disk's page finds it), then save.</p>
		{/if}
	</section>

	<section aria-labelledby="disks-h" class="card">
		<div class="row" style="margin-bottom: 10px">
			<h2 id="disks-h">All disks</h2>
			<div class="chips spacer" role="group" aria-label="Filter disks">
				{#each filters as f (f)}
					<button aria-pressed={filter === f} onclick={() => (filter = f)}>{f} <span style="opacity: .7">{f === 'All' ? disks.length : disks.filter((d) => group(d) === f).length}</span></button>
				{/each}
			</div>
		</div>
		<div class="rows only-phone">
			{#each shown as d (d.name)}
				{@const st = smartState(d.smart)}
				<a class="rowcard" href="/storage/disks/{d.name}">
					<span class="main">
						<span><span class="mono" style="font-weight: 500">{d.name}</span> <span class="small muted">{bytes(d.size_bytes)}</span></span>
						<span class="sub">{d.usage ? `${d.usage.pool} · ${d.usage.role}` : unassigned(d) ? 'Unassigned · Format or mount…' : 'Unassigned'}</span>
					</span>
					<span class="mono small" style="color: var(--t2)">{temp(d) || '–'}</span>
					<span class="pill {st.cls}">{st.label}</span>
					<svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" aria-hidden="true" style="color: var(--mu); flex: none"><path d="M9 6l6 6-6 6" /></svg>
				</a>
			{/each}
		</div>
		<div class="tablewrap only-desk">
			<table>
				<thead><tr><th>Disk</th><th>Model</th><th class="num">Size</th><th>Pool · role</th><th class="num">Temp</th><th class="num">Power-on</th><th>Health</th></tr></thead>
				<tbody>
					{#each shown as d (d.name)}
						{@const st = smartState(d.smart)}
						<tr>
							<td class="mono"><a href="/storage/disks/{d.name}">{d.name}</a></td>
							<td style="color: var(--t2)">{d.model || '–'}</td>
							<td class="num mono">{bytes(d.size_bytes)}</td>
							<td>{d.usage ? `${d.usage.pool} · ${d.usage.role}` : 'Unassigned'}{#if unassigned(d)}{' · '}<a href="/storage/disks/{d.name}" aria-label="Format or mount {d.name}">Format or mount…</a>{/if}</td>
							<td class="num mono" style="color: var(--{d.smart?.temperature_c >= 45 ? 'wn' : 'tx'})">{temp(d) || '–'}</td>
							<td class="num mono muted">{d.smart?.power_on_hours != null ? years(d.smart.power_on_hours) : '–'}</td>
							<td><span class="pill {st.cls}">{st.label}</span></td>
						</tr>
					{/each}
				</tbody>
			</table>
		</div>
	</section>
</div>

<style>
	.know { display: flex; flex-direction: column; gap: 8px; background: var(--ws); }
	.kn { display: flex; align-items: baseline; gap: 10px; }
	.dot { width: 8px; height: 8px; border-radius: 50%; flex: none; background: var(--wn); }
	.dot.err { background: var(--er); }
	.bays { display: grid; grid-template-columns: repeat(var(--cols), minmax(0, 1fr)); gap: 8px; }
	.bay { position: relative; display: flex; flex-direction: column; gap: 2px; min-height: 92px; min-width: 0; box-sizing: border-box; padding: 12px 10px 8px; border: 1px solid var(--bd); border-radius: 10px; background: var(--sf); color: var(--tx); font: inherit; text-align: left; overflow: hidden; }
	button.bay { cursor: pointer; }
	button.bay:hover { border-color: var(--pa); }
	button.bay:focus-visible { outline: 2px solid var(--ac); outline-offset: 2px; }
	.bay.on { border-color: var(--ac); box-shadow: inset 0 0 0 1px var(--ac); background: var(--as); }
	.bay.empty, .bay.missing { border-style: dashed; background: none; justify-content: center; }
	.bay b { font-size: 12px; }
	.bay .dev { color: var(--t2); }
	.strip { position: absolute; left: 0; right: 0; top: 0; height: 4px; background: var(--pa); }
	.strip.ok { background: var(--ok); }
	.strip.warn { background: var(--wn); }
	.strip.err { background: var(--er); }
	.ell { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; min-width: 0; }
	.detail { display: flex; align-items: center; gap: 12px; flex-wrap: wrap; padding: 8px 8px 8px 16px; border: 1px solid var(--bd); border-radius: 12px; background: var(--sf); }
	.drawn { display: flex; gap: 24px; align-items: flex-start; flex-wrap: wrap; }
	.side { flex: 1 1 280px; min-width: 0; display: flex; flex-direction: column; gap: 12px; }
	.detail.card-d { flex-direction: column; align-items: stretch; gap: 8px; padding: 14px 16px; }
	.legend { display: flex; flex-wrap: wrap; gap: 6px 16px; color: var(--t2); }
	.legend span { display: flex; align-items: center; gap: 6px; }
	.legend .strip { position: static; width: 14px; height: 5px; border-radius: 2px; }
	.lg-empty { width: 14px; height: 10px; box-sizing: border-box; border-radius: 2px; border: 1px dashed var(--mu); }
	.linkbtn { display: inline-flex; align-items: center; color: var(--tx); text-decoration: none; }
	.grp { display: flex; flex-direction: column; gap: 10px; padding: 12px; border: 1px solid var(--bd); border-radius: 12px; }
	.fl { display: flex; flex-direction: column; gap: 4px; }
	.fl input, .fl select, .bay select, .bl { min-height: 34px; padding: 0 8px; border-radius: 8px; border: 1px solid var(--bd); background: var(--sf); color: var(--tx); font: inherit; min-width: 0; }
	.bay.edit { gap: 6px; padding: 8px; min-height: 0; }
	.bl { flex: 1; width: 100%; font-weight: 600; font-size: 12px; }
	.bay select { width: 100%; font-size: 12px; }
	.xb { flex: none; width: 28px; height: 34px; border: 0; border-radius: 8px; background: none; color: var(--mu); font: inherit; cursor: pointer; }
	.xb:hover:not(:disabled) { background: var(--er); color: var(--on-er); }
	.xb:disabled { opacity: 0.35; cursor: default; }
	.btn.primary, .linkbtn.primary { background: var(--ac); border-color: var(--ac); color: var(--on); font-weight: 600; }
	.btn.danger { color: var(--er); }
	.err-t { color: var(--er); margin: 0; }
	@media (max-width: 760px) { .bays { grid-template-columns: repeat(2, minmax(0, 1fr)); } }
</style>
