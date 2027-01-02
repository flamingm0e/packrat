<script>
	// A ZFS pool's datasets: tree, properties with presets, snapshots, and
	// new / rename / destroy (design: Datasets.dc.html). Every change is a
	// plan first; apply sends the reviewed plan's revision.
	import { page } from '$app/state';
	import { api } from '#lib/api.js';
	import { bytes } from '#lib/format.js';
	import SnapshotRemove from '#lib/SnapshotRemove.svelte';

	const pool = $derived(page.params.pool);
	let list = $state([]), presets = $state([]), error = $state(''), mode = $state('read-only');
	let sel = $state(''), snaps = $state([]), panel = $state('props'); // props | create | rename | destroy
	let edits = $state({}), plan = $state(null), planErr = $state(''), planning = $state(false), busy = $state(false), result = $state(null);
	let form = $state({ leaf: '', type: 'fs', preset: 'general', quota: '', volume: '32G', encrypt: '', pass: '', pass2: '', newName: '', confirm: '' });

	async function load(keep = true) {
		try {
			const [r, a] = await Promise.all([api.datasets(pool), api.authState()]);
			list = r.datasets; presets = r.presets; mode = a.mode; error = '';
			if (!keep || !list.some((d) => d.name === sel)) sel = list.find((d) => d.name.includes('/'))?.name ?? list[0]?.name ?? '';
		} catch (e) { error = e.message; }
	}
	$effect(() => { pool; load(false); });
	$effect(() => {
		const on = (e) => { mode = e.detail; };
		window.addEventListener('packrat:mode', on);
		return () => window.removeEventListener('packrat:mode', on);
	});
	// Snapshots: the ones ticked, and the review of removing them
	let ticked = $state({}), removing = $state(null), allSnaps = $state(false);
	const loadSnaps = (n) => api.snapshots(n).then((r) => { if (sel === n) snaps = r.snapshots ?? []; }).catch(() => {});
	$effect(() => {
		const n = sel;
		snaps = []; ticked = {}; removing = null; allSnaps = false;
		if (n) loadSnaps(n);
	});
	const shownSnaps = $derived(allSnaps ? snaps : snaps.slice(0, 50));
	const tickedNames = $derived(snaps.filter((s) => ticked[s.name]).map((s) => s.name));
	const allTicked = $derived(shownSnaps.length > 0 && shownSnaps.every((s) => ticked[s.name]));
	function tickAll(on) { const t = { ...ticked }; for (const s of shownSnaps) t[s.name] = on; ticked = t; }
	async function snapsRemoved() { ticked = {}; await load(); loadSnaps(sel); }

	const cur = $derived(list.find((d) => d.name === sel));
	const P = (k) => cur?.props?.[k] ?? { value: '-', source: '-' };
	const isRoot = $derived(sel && !sel.includes('/'));
	const isVol = $derived(cur?.type === 'volume');
	const readOnly = $derived(mode === 'read-only');
	const n = (v) => (/^\d+$/.test(v) ? Number(v) : 0);
	const sz = (v) => (v === '0' || v === 'none' ? 'none' : /^\d+$/.test(v) ? bytes(Number(v)) : v);
	const human = (v) => { // 1048576 → 1M for recordsize
		const x = n(v); if (!x) return v;
		for (const [u, m] of [['M', 1 << 20], ['K', 1 << 10]]) if (x % m === 0) return x / m + u;
		return v;
	};

	function pick(name) { sel = name; panel = 'props'; edits = {}; plan = null; result = null; }
	function depth(name) { return name.split('/').length - 1; }

	// Properties: the value shown is the edit, else the current one.
	const FIELDS = [
		['compression', 'Compression', (v) => v, 'lz4 is fast; zstd packs more'],
		['recordsize', 'Record size', human, 'large files read whole: 1M'],
		['atime', 'Access times (atime)', (v) => v, 'off: fewer writes'],
		['quota', 'Quota', sz, 'the most it may use'],
		['reservation', 'Reservation', sz, 'space kept for it'],
		['mountpoint', 'Mount point', (v) => v, 'where its files appear']
	];
	const PRESET = {
		general: { compression: 'lz4', recordsize: '128K', atime: 'on' },
		media: { compression: 'lz4', recordsize: '1M', atime: 'off' },
		db: { compression: 'lz4', recordsize: '16K', atime: 'off', logbias: 'throughput' },
		backup: { compression: 'zstd', recordsize: '1M', atime: 'off' }
	};
	function applyPreset(k) {
		const e = {};
		for (const [p, v] of Object.entries(PRESET[k])) if (human(P(p).value) !== v) e[p] = v;
		edits = e;
	}
	const shown = (k, fmt) => (k in edits ? edits[k] : fmt(P(k).value));
	const inherited = (k) => !(k in edits) && !/^local/.test(P(k).source);
	function setField(k, fmt, v) {
		const e = { ...edits };
		if (v.trim() === '' || v === fmt(P(k).value)) delete e[k]; else e[k] = v.trim();
		edits = e;
	}

	// Live plan for the open panel.
	function request() {
		if (panel === 'props') return Object.keys(edits).length ? { action: 'set', name: sel, props: { ...edits } } : null;
		if (panel === 'create') {
			const parent = form.parentTop ? pool : sel;
			if (!form.leaf) return null;
			const q = { action: 'create', name: `${parent}/${form.leaf}` };
			if (form.type === 'vol') q.volume = form.volume; else q.preset = form.preset;
			if (form.quota) q.quota = form.quota;
			if (form.encrypt) q.encrypt = form.encrypt;
			return q;
		}
		if (panel === 'rename') return form.newName && form.newName !== sel ? { action: 'rename', name: sel, new_name: form.newName } : null;
		if (panel === 'destroy') { recheck; return { action: 'destroy', name: sel }; }
		return null;
	}
	let timer, seq = 0, planned = null;
	// Destroy: what uses the dataset, and stopping a share on it first.
	let recheck = $state(0), stopPlan = $state(null), stopping = $state(false), stopErr = $state(''), reviewing = $state('');
	const holderKind = { share: 'Share', smb: 'SMB client', export: 'NFS export', container: 'Container', process: 'Process' };
	async function reviewStop(name) {
		stopErr = ''; reviewing = name;
		try { stopPlan = await api.planShare({ action: 'delete', name }); } catch (e) { stopErr = e.message; }
		reviewing = '';
	}
	async function stopShare() {
		stopping = true; stopErr = '';
		try {
			const r = await api.applyShare({ action: 'delete', name: stopPlan.name, revision: stopPlan.revision });
			if (r.ok === false) stopErr = r.error || 'Stopping the share failed';
			else { stopPlan = null; recheck++; }
		} catch (e) { stopErr = e.message; }
		stopping = false;
	}
	$effect(() => {
		const q = request();
		clearTimeout(timer);
		if (!q) { seq++; plan = null; planned = null; planErr = ''; planning = false; return; }
		const mine = ++seq;
		planning = true;
		timer = setTimeout(async () => {
			try { const p = await api.planDataset(q); if (mine === seq) { plan = p; planned = q; planErr = ''; } }
			catch (e) { if (mine === seq) { plan = null; planned = null; planErr = e.message; } }
			if (mine === seq) planning = false;
		}, 250);
		return () => clearTimeout(timer);
	});

	function open(p, top = false) {
		panel = p; plan = null; result = null; planErr = '';
		recheck++; // Destroy… again makes its plan again (#496)
		form = { ...form, leaf: '', parentTop: top, newName: p === 'rename' ? sel : '', confirm: '', pass: '', pass2: '' };
	}
	const passOk = $derived(form.encrypt !== 'passphrase' || (form.pass.length >= 8 && form.pass === form.pass2));
	const canApply = $derived(!readOnly && plan && planned && !planning && !busy && !plan.blocked && (panel !== 'destroy' || form.confirm === sel) && (panel !== 'create' || passOk));

	async function apply() {
		busy = true; result = null;
		const q = { ...planned, revision: plan.revision };
		if (panel === 'destroy') q.confirm = form.confirm;
		if (panel === 'create' && form.encrypt === 'passphrase') q.passphrase = form.pass;
		try {
			result = await api.applyDataset(q);
			if (!result.ok && result.in_use?.length) recheck++; // show what holds it now
			if (result.ok) {
				const next = panel === 'create' ? q.name : panel === 'rename' ? q.new_name : panel === 'destroy' ? sel.slice(0, sel.lastIndexOf('/')) : sel;
				edits = {}; panel = 'props'; plan = null;
				await load(); sel = next; await load();
			}
		} catch (e) { result = { ok: false, log: [], error: e.message }; }
		busy = false;
	}
	const createVerb = $derived(form.type === 'vol' ? 'Create volume' : 'Create');
	const parentName = $derived(form.parentTop ? pool : sel);
</script>

<div class="page">
	<header class="row" style="align-items: flex-end">
		<div style="flex: 1 1 400px">
			<a href="/storage" class="small">← Storage</a>
			<div class="row" style="gap: 8px; margin-top: 6px">
				<h1 class="mono" style="font-weight: 500">{pool}</h1>
				<span class="tag">ZFS</span>
			</div>
			<p class="muted" style="margin: 6px 0 0">{list.filter((d) => d.type === 'filesystem').length} datasets, {list.filter((d) => d.type === 'volume').length} volumes{list[0] ? ` · ${bytes(n(list[0].props.used?.value))} used, ${bytes(n(list[0].props.available?.value))} free` : ''}</p>
		</div>
		<button class="primary" disabled={readOnly} title={readOnly ? 'Read-only mode: switch to managing to create datasets' : ''} onclick={() => open('create', true)}>New dataset</button>
	</header>

	{#if error}<div class="banner err" role="alert">{error}</div>{/if}

	<div class="cols">
		<nav aria-label="Datasets in {pool}" class="card tree">
			<div class="th small muted"><span>Dataset</span><span>Used</span></div>
			{#each list as d (d.name)}
				<button class="node" aria-current={d.name === sel ? 'true' : undefined} onclick={() => pick(d.name)}>
					<span style="width: {depth(d.name) * 16}px; flex: none"></span>
					<span aria-hidden="true" class="muted" style="width: 16px; flex: none">{d.type === 'volume' ? '▣' : '▸'}</span>
					<span class="mono leaf">{depth(d.name) ? d.name.split('/').pop() : d.name}</span>
					{#if d.props.encryption && d.props.encryption.value !== 'off' && d.props.encryption.value !== '-'}<span class="small muted">encrypted</span>{/if}
					<span class="mono small muted">{bytes(n(d.props.used?.value))}</span>
				</button>
			{/each}
		</nav>

		{#if cur}
			<section aria-labelledby="ds-h" class="detail">
				<div class="row" style="align-items: flex-end; gap: 16px">
					<div style="min-width: 0">
						<div class="small muted">{isVol ? 'Volume (zvol)' : 'Filesystem'} · {isVol ? `/dev/zvol/${sel}` : `mounted at ${P('mountpoint').value}`}</div>
						<h2 id="ds-h" class="mono" style="margin: 6px 0 0; font-size: 24px; font-weight: 500">{sel}</h2>
					</div>
					<div class="row spacer" style="gap: 24px">
						<div><div class="small muted">Used</div><div class="figure">{bytes(n(P('used').value))}</div></div>
						<div><div class="small muted">Snapshots</div><div class="figure">{cur.snapshots}</div></div>
						{#if P('keystatus').value !== '-'}<div><div class="small muted">Encrypted</div><div class="figure">{P('keystatus').value === 'available' ? 'Unlocked' : 'Locked'}</div></div>{/if}
					</div>
				</div>
				<div class="row" style="gap: 8px">
					{#if !isVol}<button class="btn" disabled={readOnly} onclick={() => open('create')}>New dataset inside</button>{/if}
					{#if !isRoot}
						<button class="btn" disabled={readOnly} onclick={() => open('rename')}>Rename…</button>
						<button class="btn danger spacer" disabled={readOnly} onclick={() => open('destroy')}>Destroy…</button>
					{/if}
				</div>
				{#if readOnly}<p class="note info">Read-only mode: you can look around and see every plan; switch to managing to change datasets.</p>{/if}

				{#if panel === 'props'}
					<section aria-labelledby="pr-h" class="card stack">
						<div class="row" style="gap: 12px; align-items: baseline">
							<h3 id="pr-h">Properties</h3>
							<span class="small muted">Inherited values are grey; change one to set it on this dataset</span>
						</div>
						{#if !isVol}
							<div class="row" role="group" aria-label="Tuned for" style="gap: 8px">
								<span style="font-size: 13px; font-weight: 500; margin-right: 4px">Tuned for</span>
								{#each presets as [k, label] (k)}<button class="chip" disabled={readOnly} onclick={() => applyPreset(k)}>{label}</button>{/each}
							</div>
						{/if}
						<div class="fields">
							{#each isVol ? [['volsize', 'Size', sz, 'set when created'], ['volblocksize', 'Block size', human, 'set when created'], ['compression', 'Compression', (v) => v, 'lz4 is fast; zstd packs more']] : FIELDS as [k, label, fmt, hint] (k)}
								<label>{label}
									<input class="mono" class:inh={inherited(k)} value={shown(k, fmt)} disabled={readOnly || (isVol && k !== 'compression')} onchange={(e) => setField(k, fmt, e.currentTarget.value)} />
									<span class="small">{hint}{inherited(k) && P(k).source.startsWith('inherited') ? ` · ${P(k).source}` : ''}</span>
								</label>
							{/each}
						</div>
					</section>
					<section aria-labelledby="sn-h" class="card">
						<div class="row" style="gap: 12px; align-items: baseline; margin-bottom: 8px">
							<h3 id="sn-h">Snapshots</h3>
							<span class="small muted">{cur.snapshots} · newest first · take them on a schedule with a <a href="/backups">snapshot plan</a></span>
						</div>
						{#if snaps.length}
							<div class="tablewrap"><table>
								<thead><tr><th style="width: 28px"><input type="checkbox" checked={allTicked} onchange={(e) => tickAll(e.currentTarget.checked)} aria-label="Select every snapshot shown" /></th><th>Snapshot</th><th>Taken</th><th style="text-align: right">Unique</th><th style="text-align: right">Referenced</th></tr></thead>
								<tbody>{#each shownSnaps as s (s.name)}<tr><td><input type="checkbox" checked={!!ticked[s.name]} onchange={(e) => (ticked = { ...ticked, [s.name]: e.currentTarget.checked })} aria-label="Select {s.name}" /></td><td class="mono">{s.name}</td><td style="color: var(--t2)">{new Date(s.created).toLocaleString()}</td><td class="mono" style="text-align: right">{s.used_bytes ? bytes(s.used_bytes) : '0 B'}</td><td class="mono muted" style="text-align: right">{bytes(s.referenced_bytes)}</td></tr>{/each}</tbody>
							</table></div>
							<div class="row" style="gap: 12px; margin-top: 10px">
								{#if snaps.length > 50 && !allSnaps}<button class="linkish small" onclick={() => (allSnaps = true)}>Show all {snaps.length}</button>{/if}
								<span class="small muted">{tickedNames.length ? `${tickedNames.length} selected` : 'Tick snapshots to remove them'}</span>
								<button class="btn danger spacer" disabled={!tickedNames.length || tickedNames.length > 500} title={tickedNames.length > 500 ? 'At most 500 at a time' : ''} onclick={() => (removing = { snapshots: tickedNames })}>Remove…</button>
							</div>
						{:else}<p class="small muted" style="margin: 0">No snapshots.</p>{/if}
					</section>
					{#if removing}<SnapshotRemove request={removing} {readOnly} onclose={() => (removing = null)} ondone={snapsRemoved} />{/if}
				{:else if panel === 'create'}
					<section aria-labelledby="cr-h" class="card stack edit">
						<h3 id="cr-h">New {form.type === 'vol' ? 'volume' : 'dataset'} in <span class="mono">{parentName}</span></h3>
						<div class="row" style="gap: 12px; align-items: flex-end">
							<label class="fl" style="flex: 2 1 260px">Name
								<span class="prefix"><span class="mono muted">{parentName}/</span><input class="mono" bind:value={form.leaf} spellcheck="false" aria-label="Name" /></span>
							</label>
							<div class="seg" role="group" aria-label="Type">
								<button aria-pressed={form.type === 'fs'} onclick={() => (form.type = 'fs')}>Filesystem</button>
								<button aria-pressed={form.type === 'vol'} onclick={() => (form.type = 'vol')}>Volume (zvol)</button>
							</div>
						</div>
						{#if form.type === 'fs'}
							<div class="row" role="group" aria-label="Tuned for" style="gap: 8px">
								<span style="font-size: 13px; font-weight: 500; margin-right: 4px">Tuned for</span>
								{#each presets as [k, label] (k)}<button class="chip" aria-pressed={form.preset === k} onclick={() => (form.preset = k)}>{label}</button>{/each}
							</div>
						{/if}
						<div class="fields">
							{#if form.type === 'vol'}<label>Size<input class="mono" bind:value={form.volume} /></label>{/if}
							<label>Quota (empty: none)<input class="mono" bind:value={form.quota} placeholder="e.g. 2T" /></label>
							<label>Encryption
								<select bind:value={form.encrypt}>
									<option value="">None</option>
									<option value="passphrase">Passphrase (asked after every restart)</option>
									<option value="keyfile">Key file Packrat creates (unlocks by itself)</option>
								</select>
							</label>
						</div>
						{#if form.encrypt === 'passphrase'}
							<div class="fields">
								<label>Passphrase (8+ characters)<input type="password" autocomplete="new-password" bind:value={form.pass} /></label>
								<label>Repeat it<input type="password" autocomplete="new-password" bind:value={form.pass2} /></label>
							</div>
							{#if form.pass2 && form.pass !== form.pass2}<p class="note err">The passphrases don't match.</p>{/if}
						{/if}
					</section>
				{:else if panel === 'rename'}
					<section aria-labelledby="rn-h" class="card stack edit">
						<h3 id="rn-h">Rename <span class="mono">{sel}</span></h3>
						<label class="fl">New name<input class="mono" bind:value={form.newName} spellcheck="false" /></label>
					</section>
				{:else if panel === 'destroy'}
					<section aria-labelledby="de-h" class="card stack edit danger-edge">
						<h3 id="de-h" style="color: var(--er)">Destroy <span class="mono">{sel}</span>?</h3>
						<p class="lead">This deletes the data for good. Snapshots go with it, so nothing can be restored from them afterwards.</p>
						{#if plan?.loses}
							<ul>
								<li><strong>{bytes(plan.loses.used_bytes)}</strong> in <span class="mono">{sel}</span></li>
								{#if plan.loses.children.length}<li><strong>{plan.loses.children.length} {plan.loses.children.length === 1 ? 'dataset' : 'datasets'} inside it</strong>: <span class="mono">{plan.loses.children.join(', ')}</span></li>{/if}
								{#if plan.loses.snapshots}<li><strong>{plan.loses.snapshots} {plan.loses.snapshots === 1 ? 'snapshot' : 'snapshots'}</strong>{plan.loses.oldest_snapshot ? `, the oldest from ${new Date(plan.loses.oldest_snapshot).toLocaleDateString()}` : ''}</li>{/if}
							</ul>
						{/if}
						{#if plan?.in_use?.length}
							<div class="inuse">
								<div class="row" style="gap: 8px"><strong style="font-size: 13px">In use by</strong><button class="linkish small spacer" onclick={() => recheck++}>Check again</button></div>
								{#each plan.in_use as h, i (i)}
									<div class="hold">
										<span class="tag">{holderKind[h.kind] ?? h.kind}</span>
										<span class="hm"><span class="mono">{h.name}</span>{#if h.detail}<span class="small muted" style="display: block">{h.detail}</span>{/if}</span>
										{#if h.share}<button class="btn" disabled={readOnly || !!reviewing} onclick={() => reviewStop(h.share)}>{reviewing === h.share ? 'Working out…' : 'Stop sharing…'}</button>
										{:else if h.href}<a class="small" href={h.href}>Open</a>{/if}
									</div>
								{/each}
								{#if stopPlan}
									<div class="note warn stack">
										<strong>Stop sharing {stopPlan.name}?</strong>
										{#each stopPlan.warnings ?? [] as w, i (i)}<span>{w}</span>{/each}
										{#each stopPlan.notes ?? [] as n, i (i)}<span>{n}</span>{/each}
										<pre class="mono code">{stopPlan.commands.join('\n')}</pre>
										<div class="row" style="gap: 8px"><button class="btn" onclick={() => (stopPlan = null)}>Cancel</button><button class="primary" disabled={readOnly || stopping} onclick={stopShare}>{stopping ? 'Stopping…' : `Stop sharing ${stopPlan.name}`}</button></div>
									</div>
								{/if}
								{#if stopErr}<p class="note err">{stopErr}</p>{/if}
							</div>
						{/if}
						{#if plan?.blocked}<p class="note err">{plan.blocked}</p>{/if}
						{#each (plan?.warnings ?? []).filter((w) => w.startsWith('In use now')) as w, i (i)}<p class="note warn">{w}</p>{/each}
						<label class="fl"><span>Type <span class="mono">{sel}</span> to confirm</span><input class="mono danger-in" bind:value={form.confirm} spellcheck="false" autocomplete="off" aria-label="Type the dataset name to confirm" /></label>
					</section>
				{/if}

				{#if planErr}<p class="note err">{planErr}</p>{/if}
				{#each plan?.warnings ?? [] as w, i (i)}{#if panel !== 'destroy'}<p class="note warn">{w}</p>{/if}{/each}
				{#each plan?.notes ?? [] as w, i (i)}<p class="note info">{w}</p>{/each}
				{#if plan}
					<div>
						<div class="small muted" style="margin-bottom: 6px">What Packrat will run</div>
						<pre class="mono code" class:stale={planning}>{plan.commands.join('\n')}</pre>
						<div class="mono small muted" style="margin-top: 8px">Same thing from a terminal: <span style="color: var(--tx)">{plan.pkr}</span></div>
					</div>
				{/if}
				{#if result}
					<div class="note {result.ok ? 'info' : 'err'}" role="status">
						<strong>{result.ok ? 'Done.' : `Failed: ${result.error}`}</strong>
						{#each result.log ?? [] as l, i (i)}<div class="mono small">{l}</div>{/each}
					</div>
				{/if}
				{#if panel !== 'props' || plan}
					<div class="row" style="gap: 8px">
						<button class="btn big" onclick={() => { panel = 'props'; edits = {}; plan = null; }}>{panel === 'destroy' ? 'Keep it' : 'Cancel'}</button>
						<button class="primary big2" class:danger-btn={panel === 'destroy'} disabled={!canApply} onclick={apply}>
							{busy ? 'Working…' : panel === 'props' ? `Save ${Object.keys(edits).length} ${Object.keys(edits).length === 1 ? 'change' : 'changes'}` : panel === 'create' ? `${createVerb} ${parentName}/${form.leaf || '…'}` : panel === 'rename' ? 'Rename' : `Destroy ${sel}`}
						</button>
					</div>
				{/if}
			</section>
		{/if}
	</div>
</div>

<style>
	.cols { display: flex; flex-wrap: wrap; gap: 24px; align-items: flex-start; }
	.tree { flex: 1 1 300px; min-width: 0; padding: 8px; }
	.th { display: grid; grid-template-columns: 1fr auto; gap: 0 12px; padding: 6px 10px; }
	.node { width: 100%; display: flex; align-items: center; gap: 6px; min-height: 36px; padding: 0 10px; border: 0; border-radius: 8px; background: transparent; color: var(--tx); font: inherit; font-size: 13px; cursor: pointer; text-align: left; }
	.node[aria-current='true'] { background: var(--as); color: var(--at); }
	.leaf { flex: 1; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
	.detail { flex: 3 1 560px; min-width: 0; display: flex; flex-direction: column; gap: 16px; }
	.figure { font-size: 20px; font-weight: 700; }
	.stack { display: flex; flex-direction: column; gap: 14px; }
	h3 { margin: 0; font-size: 16px; font-weight: 600; }
	.edit { border: 2px solid var(--ac); }
	.danger-edge { border-color: var(--er); }
	.fields { display: grid; grid-template-columns: repeat(auto-fit, minmax(200px, 1fr)); gap: 12px; }
	.fields label, .fl { display: flex; flex-direction: column; gap: 6px; font-size: 12px; color: var(--mu); }
	.fields input, .fields select, .fl > input { min-height: 40px; box-sizing: border-box; padding: 0 10px; border-radius: 8px; border: 1px solid var(--bd); background: var(--sf); color: var(--tx); font-size: 13px; }
	.fields input.inh { color: var(--mu); }
	.prefix { display: flex; align-items: center; min-height: 40px; border-radius: 8px; border: 1px solid var(--bd); background: var(--sf); overflow: hidden; }
	.prefix span { padding: 0 4px 0 10px; font-size: 13px; }
	.prefix input { flex: 1; min-width: 60px; min-height: 38px; border: 0; background: transparent; color: var(--tx); font-size: 13px; }
	.chip { min-height: 34px; padding: 0 12px; border-radius: 999px; border: 1px solid var(--bd); background: var(--sf); color: var(--t2); font: inherit; font-size: 13px; cursor: pointer; }
	.chip[aria-pressed='true'] { background: var(--tx); color: var(--bg); border-color: var(--tx); }
	.lead { margin: 0; color: var(--t2); line-height: 1.5; }
	ul { margin: 0; padding-left: 20px; line-height: 1.7; }
	.danger-in { border-color: var(--er) !important; min-height: 44px !important; font-size: 14px !important; }
	.note { margin: 0; padding: 10px 12px; border-radius: 8px; font-size: 13px; line-height: 1.45; }
	.note.warn { background: var(--ws); color: var(--wn); }
	.note.info { background: var(--as); color: var(--at); }
	.note.err { background: var(--es); color: var(--er); }
	.code { margin: 0; padding: 12px 14px; border-radius: 8px; background: var(--code); color: var(--code-tx); font-size: 12px; line-height: 1.6; overflow-x: auto; white-space: pre; }
	.code.stale { opacity: 0.6; }
	.primary { min-height: 40px; padding: 0 16px; border-radius: 8px; border: 0; background: var(--ac); color: var(--on); font: inherit; font-weight: 600; cursor: pointer; }
	.primary:disabled, .btn:disabled, .chip:disabled { opacity: 0.5; cursor: not-allowed; }
	.danger { color: var(--er); }
	.danger-btn { background: var(--es); color: var(--er); border: 1px solid var(--er); }
	.big { min-height: 44px; }
	.btn.big { flex: 1; }
	.big2 { flex: 2; min-height: 44px; }
	.inuse { display: flex; flex-direction: column; gap: 6px; padding: 12px; border-radius: 10px; border: 1px solid var(--bd); }
	.hold { display: flex; flex-wrap: wrap; align-items: center; gap: 8px 10px; padding: 6px 0; border-top: 1px solid var(--bd); }
	.hold .hm { flex: 1 1 220px; min-width: 0; overflow-wrap: anywhere; }
	.linkish { min-height: 32px; padding: 0; border: 0; background: transparent; color: var(--ac); font: inherit; cursor: pointer; }
</style>
