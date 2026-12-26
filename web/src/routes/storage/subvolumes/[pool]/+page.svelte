<script>
	// A Btrfs pool's subvolumes and snapshots (design: BtrfsSubvolumes.dc.html):
	// tree, settings, snapshots, and snapshot / new / rename / delete. Every
	// change is a plan first; apply sends the reviewed plan's revision.
	import { page } from '$app/state';
	import { goto } from '$app/navigation';
	import { api } from '#lib/api.js';
	import { bytes } from '#lib/format.js';

	const pool = $derived(page.params.pool);
	let ov = $state(null), presets = $state([]), shares = $state([]), error = $state(''), mode = $state('read-only');
	let sel = $state(''), panel = $state('props'); // props | snap | create | rename | delete
	let edits = $state({}), plan = $state(null), planErr = $state(''), planning = $state(false), busy = $state(false), result = $state(null);
	let form = $state({ leaf: '', top: false, preset: 'general', share: false, name: '', newPath: '', confirm: '', withSnaps: false });

	async function load(keep = true) {
		try {
			const [r, a, s] = await Promise.all([api.subvolumes(pool), api.authState(), api.shares().catch(() => ({ shares: [] }))]);
			ov = r.overview; presets = r.presets; mode = a.mode; shares = s.shares ?? []; error = '';
			if (!keep || !ov.subvolumes.some((d) => d.path === sel)) sel = ov.subvolumes[0]?.path ?? '';
		} catch (e) { error = e.message; }
	}
	$effect(() => { pool; load(false); });
	$effect(() => {
		const on = (e) => { mode = e.detail; };
		window.addEventListener('packrat:mode', on);
		return () => window.removeEventListener('packrat:mode', on);
	});

	const cur = $derived(ov?.subvolumes.find((d) => d.path === sel));
	const abs = (p) => `${ov?.mount}/${p}`;
	const snapsOf = $derived((ov?.snapshots ?? []).filter((s) => s.of === sel));
	const sharedAs = $derived(shares.filter((s) => cur && (s.path === abs(sel))).map((s) => s.name));
	const readOnly = $derived(mode === 'read-only' || !!ov?.read_only_reason);
	const when = (t) => {
		if (!t) return '–';
		const d = new Date(t), now = new Date();
		const hm = d.toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' });
		return d.toDateString() === now.toDateString() ? `today ${hm}` : `${d.toLocaleDateString([], { day: 'numeric', month: 'short', year: d.getFullYear() === now.getFullYear() ? undefined : 'numeric' })} ${hm}`;
	};
	const depth = (p) => p.split('/').length - 1;
	function pick(p) { sel = p; panel = 'props'; edits = {}; plan = null; result = null; }

	// Settings: compression ("" = from the mount) and read-only; copy-on-write is set when created.
	const COMP = [['', 'from the mount'], ['none', 'none'], ['zstd:1', 'zstd:1'], ['zstd:3', 'zstd:3'], ['lzo', 'lzo']];
	const shownComp = $derived('compression' in edits ? edits.compression : cur?.compression ?? '');
	const shownRO = $derived('read_only' in edits ? edits.read_only : cur?.read_only ?? false);
	function setEdit(k, v, was) {
		const e = { ...edits };
		if (v === was) delete e[k]; else e[k] = v;
		edits = e;
	}

	function request() {
		if (!cur && panel !== 'create') return null;
		const base = { pool };
		if (panel === 'props') return Object.keys(edits).length ? { ...base, action: 'set', path: sel, ...edits } : null;
		if (panel === 'snap') return { ...base, action: 'snapshot', path: sel, name: form.name.trim() };
		if (panel === 'create') { const parent = form.top ? '' : sel; return form.leaf.trim() ? { ...base, action: 'create', path: (parent ? parent + '/' : '') + form.leaf.trim(), preset: form.preset } : null; }
		if (panel === 'rename') return form.newPath.trim() && form.newPath.trim() !== sel ? { ...base, action: 'rename', path: sel, new_path: form.newPath.trim() } : null;
		if (panel === 'delete') { recheck; return { ...base, action: 'delete', path: sel, with_snapshots: form.withSnaps }; }
		return null;
	}
	let timer, seq = 0, planned = null;
	$effect(() => {
		const q = request();
		clearTimeout(timer);
		if (!q) { seq++; plan = null; planned = null; planErr = ''; planning = false; return; }
		const mine = ++seq;
		planning = true;
		timer = setTimeout(async () => {
			try { const p = await api.planSubvol(q); if (mine === seq) { plan = p; planned = q; planErr = ''; } }
			catch (e) { if (mine === seq) { plan = null; planned = null; planErr = e.message; } }
			if (mine === seq) planning = false;
		}, 250);
		return () => clearTimeout(timer);
	});

	// Delete: what uses it, and stopping a share on it first (as for ZFS datasets).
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

	function open(p, top = false) {
		panel = p; plan = null; result = null; planErr = '';
		form = { ...form, leaf: '', top, share: false, name: p === 'snap' ? 'manual-' + new Date().toISOString().slice(0, 16).replace('T', '-').replace(':', '') : '', newPath: p === 'rename' ? sel : '', confirm: '', withSnaps: false };
	}
	const label = $derived(`${ov?.name ?? pool}/${sel}`);
	const canApply = $derived(!readOnly && plan && planned && !planning && !busy && !plan.blocked && (panel !== 'delete' || form.confirm === label));

	async function apply() {
		busy = true; result = null;
		const q = { ...planned, revision: plan.revision };
		if (panel === 'delete') q.confirm = form.confirm;
		try {
			result = await api.applySubvol(q);
			if (!result.ok && panel === 'delete') recheck++;
			if (result.ok) {
				const next = panel === 'create' ? q.path : panel === 'rename' ? q.new_path : panel === 'delete' ? '' : sel;
				const shareIt = panel === 'create' && form.share;
				edits = {}; panel = 'props'; plan = null;
				await load(); if (next) sel = next; await load();
				if (shareIt) goto('/shares/new?folder=' + encodeURIComponent(abs(next)));
			}
		} catch (e) { result = { ok: false, log: [], error: e.message }; }
		busy = false;
	}
	const parentLabel = $derived(form.top ? ov?.name ?? pool : label);
	const parentPath = $derived(form.top ? ov?.mount : abs(sel));
</script>

<div class="page">
	<header class="row" style="align-items: flex-end">
		<div style="flex: 1 1 400px">
			<a href="/storage" class="small">← Storage</a>
			<div class="row" style="gap: 8px; margin-top: 6px">
				<h1 class="mono" style="font-weight: 500">{ov?.name ?? pool}</h1>
				<span class="tag">Btrfs</span>
			</div>
			{#if ov}<p class="muted" style="margin: 6px 0 0">{ov.layout} · {bytes(ov.used_bytes)} used of {bytes(ov.size_bytes)} · mounted at <span class="mono">{ov.mount}</span> · {ov.subvolumes.length} {ov.subvolumes.length === 1 ? 'subvolume' : 'subvolumes'}, {ov.snapshots.length} {ov.snapshots.length === 1 ? 'snapshot' : 'snapshots'}</p>{/if}
		</div>
		<button class="primary" disabled={readOnly} title={readOnly ? 'Read-only: switch to managing to create subvolumes' : ''} onclick={() => open('create', true)}>New subvolume</button>
	</header>

	{#if error}<div class="banner err" role="alert">{error}</div>{/if}
	{#if ov?.read_only_reason}<p class="note info">{ov.read_only_reason}</p>{/if}

	{#if ov}
		<div class="cols">
			<div class="treecol">
				<nav aria-label="Subvolumes in {ov.name}" class="card tree">
					<div class="th small muted"><span>Subvolume</span><span>Snapshots</span></div>
					{#each ov.subvolumes as d (d.path)}
						<button class="node" aria-current={d.path === sel ? 'true' : undefined} onclick={() => pick(d.path)}>
							<span style="width: {depth(d.path) * 16}px; flex: none"></span>
							<span aria-hidden="true" class="muted" style="width: 16px; flex: none">▸</span>
							<span class="mono leaf">{d.path.split('/').pop()}</span>
							{#if d.nocow}<span class="tag small">no CoW</span>{/if}
							<span class="mono small muted">{d.snapshots}</span>
						</button>
					{:else}<p class="small muted" style="padding: 8px 10px; margin: 0">No subvolumes yet: the files sit at the top of the pool.</p>{/each}
				</nav>
				<p class="small muted" style="margin: 8px 4px 0; line-height: 1.5">Snapshots live in <span class="mono">{ov.mount}/.snapshots</span>, read-only. Btrfs can't show a subvolume's size without quotas (coming later), so the pool's total is shown instead.</p>
			</div>

			{#if cur || panel === 'create'}
				<section aria-labelledby="sv-h" class="detail">
					{#if cur}
						<div class="row" style="align-items: flex-end; gap: 16px">
							<div style="min-width: 0">
								<div class="small muted">Subvolume · at <span class="mono">{abs(sel)}</span></div>
								<h2 id="sv-h" class="mono" style="margin: 6px 0 0; font-size: 24px; font-weight: 500">{sel}</h2>
							</div>
							<div class="row spacer" style="gap: 24px">
								<div><div class="small muted">Snapshots</div><div class="figure">{cur.snapshots}</div></div>
								<div><div class="small muted">Newest</div><div class="figure">{when(cur.newest)}</div></div>
								<div><div class="small muted">Shared as</div><div class="figure">{sharedAs.join(', ') || '–'}</div></div>
							</div>
						</div>
						<div class="row" style="gap: 8px">
							<button class="btn" disabled={readOnly} onclick={() => open('snap')}>Snapshot now</button>
							<button class="btn" disabled={readOnly} onclick={() => open('create')}>New subvolume inside</button>
							<button class="btn" disabled={readOnly} onclick={() => open('rename')}>Rename…</button>
							<a class="btn linkbtn" href="/shares/new?folder={encodeURIComponent(abs(sel))}">Share it…</a>
							<button class="btn danger spacer" disabled={readOnly} onclick={() => open('delete')}>Delete…</button>
						</div>
					{:else}<h2 id="sv-h" class="visually-hidden">New subvolume</h2>{/if}
					{#if mode === 'read-only'}<p class="note info">Read-only mode: you can look around and see every plan; switch to managing to change subvolumes.</p>{/if}

					{#if panel === 'props' && cur}
						<section aria-labelledby="st-h" class="card stack">
							<div class="row" style="gap: 12px; align-items: baseline">
								<h3 id="st-h">Settings</h3>
								<span class="small muted">Values from the pool's mount options are shown in grey</span>
							</div>
							<div class="fields">
								<label>Compression
									<select class:inh={!shownComp} value={shownComp} disabled={readOnly} onchange={(e) => setEdit('compression', e.currentTarget.value, cur.compression)}>
										{#each COMP as [v, l] (v)}<option value={v}>{v ? l : `${ov.mount_compression || 'none'} (from the mount)`}</option>{/each}
									</select>
									<span class="small">{shownComp ? 'set here' : 'from the mount options'}{cur.compression && 'compression' in edits && !edits.compression ? ` (was ${cur.compression})` : ''}</span>
								</label>
								<label>Copy-on-write
									<input class="mono inh" value={cur.nocow ? 'off' : 'on'} disabled />
									<span class="small">{cur.nocow ? 'off: VM disks and databases' : 'on: checksums, snapshots'} · set when created</span>
								</label>
								<label>Read-only
									<select class:inh={!shownRO} value={shownRO ? 'yes' : 'no'} disabled={readOnly} onchange={(e) => setEdit('read_only', e.currentTarget.value === 'yes', cur.read_only)}><option value="no">no</option><option value="yes">yes</option></select>
									<span class="small">a read-only subvolume refuses writes</span>
								</label>
							</div>
						</section>
						<section aria-labelledby="sn-h" class="card">
							<div class="row" style="gap: 12px; align-items: baseline; margin-bottom: 8px">
								<h3 id="sn-h">Snapshots</h3>
								<span class="small muted">{cur.snapshots} · newest first · read-only</span>
							</div>
							{#if snapsOf.length}
								<div class="tablewrap"><table>
									<thead><tr><th>Snapshot</th><th>Taken</th><th>Browse files at</th></tr></thead>
									<tbody>{#each snapsOf.slice(0, 50) as s (s.path)}<tr><td class="mono">{sel}@{s.path.split('/').pop()}</td><td style="color: var(--t2)">{when(s.created)}</td><td class="mono small muted">{abs(s.path)}</td></tr>{/each}</tbody>
								</table></div>
							{:else}<p class="small muted" style="margin: 0">No snapshots yet.</p>{/if}
						</section>
					{:else if panel === 'snap'}
						<section aria-labelledby="sp-h" class="card stack edit">
							<h3 id="sp-h">Snapshot <span class="mono">{sel}</span> now</h3>
							<label class="fl">Name<input class="mono" bind:value={form.name} spellcheck="false" /></label>
						</section>
					{:else if panel === 'create'}
						<section aria-labelledby="cr-h" class="card stack edit">
							<h3 id="cr-h">New subvolume in <span class="mono">{parentLabel}</span></h3>
							<label class="fl">Name
								<span class="prefix"><span class="mono muted">{parentPath}/</span><input class="mono" bind:value={form.leaf} spellcheck="false" aria-label="Name" /></span>
							</label>
							<div class="row" role="group" aria-label="Tuned for" style="gap: 8px">
								<span style="font-size: 13px; font-weight: 500; margin-right: 4px">Tuned for</span>
								{#each presets as [k, l] (k)}<button class="chip" aria-pressed={form.preset === k} onclick={() => (form.preset = k)}>{l}</button>{/each}
							</div>
							<p class="small muted" style="margin: 0">{({ general: 'Documents and mixed files: compressed like the rest of the pool.', media: 'Already-compressed files (photos, video): compression off, so nothing is wasted trying.', vm: 'Large files rewritten in place (VM disks, Postgres): copy-on-write off, so they don’t fragment.', backup: 'Written once, read rarely: stronger zstd:3 compression.' })[form.preset]}</p>
							<label class="check"><input type="checkbox" bind:checked={form.share} /><span>Share it over the network<span class="small muted" style="display: block">Opens New share with this subvolume filled in.</span></span></label>
						</section>
					{:else if panel === 'rename'}
						<section aria-labelledby="rn-h" class="card stack edit">
							<h3 id="rn-h">Rename <span class="mono">{sel}</span></h3>
							<label class="fl">New name
								<span class="prefix"><span class="mono muted">{ov.mount}/</span><input class="mono" bind:value={form.newPath} spellcheck="false" aria-label="New name" /></span>
							</label>
							{#if plan?.shares?.length || plan?.following?.length}
								<div class="note info stack" style="gap: 4px">
									<strong>These follow it to the new path</strong>
									{#each plan.shares ?? [] as n (n)}<span>Share <span class="mono">{n}</span></span>{/each}
									{#each plan.following ?? [] as l (l)}<span>{l}</span>{/each}
								</div>
							{/if}
						</section>
					{:else if panel === 'delete'}
						<section aria-labelledby="de-h" class="card stack edit danger-edge">
							<h3 id="de-h" style="color: var(--er)">Delete <span class="mono">{label}</span>?</h3>
							<p class="lead">This deletes the files for good. Its own snapshots are listed: keep them to still have a copy, or delete them with it.</p>
							{#if plan?.deletes}
								<ul>
									<li>Everything in <span class="mono">{abs(sel)}</span></li>
									{#if plan.deletes.filter((d) => d.startsWith(label + '/')).length}<li><strong>{plan.deletes.filter((d) => d.startsWith(label + '/')).length} inside it</strong>: <span class="mono">{plan.deletes.filter((d) => d.startsWith(label + '/')).join(', ')}</span> (deleted with it)</li>{/if}
								</ul>
							{/if}
							{#if snapsOf.length}<label class="check"><input type="checkbox" bind:checked={form.withSnaps} /><span><strong>{snapsOf.length} {snapsOf.length === 1 ? 'snapshot' : 'snapshots'}</strong> of it{snapsOf.at(-1)?.created ? `, the oldest from ${new Date(snapsOf.at(-1).created).toLocaleDateString()}` : ''}: delete them too</span></label>{/if}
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
											<pre class="mono code">{stopPlan.commands.join('\n')}</pre>
											<div class="row" style="gap: 8px"><button class="btn" onclick={() => (stopPlan = null)}>Cancel</button><button class="primary" disabled={readOnly || stopping} onclick={stopShare}>{stopping ? 'Stopping…' : `Stop sharing ${stopPlan.name}`}</button></div>
										</div>
									{/if}
									{#if stopErr}<p class="note err">{stopErr}</p>{/if}
								</div>
							{/if}
							{#if plan?.blocked}<p class="note err">{plan.blocked}</p>{/if}
							<label class="fl"><span>Type <span class="mono">{label}</span> to confirm</span><input class="mono danger-in" bind:value={form.confirm} spellcheck="false" autocomplete="off" aria-label="Type the subvolume to confirm" /></label>
						</section>
					{/if}

					{#if planErr}<p class="note err">{planErr}</p>{/if}
					{#each plan?.warnings ?? [] as w, i (i)}{#if panel !== 'delete' || !w.startsWith('This deletes')}<p class="note warn">{w}</p>{/if}{/each}
					{#each plan?.notes ?? [] as w, i (i)}<p class="note info">{w}</p>{/each}
					{#if plan}
						<div>
							<div class="small muted" style="margin-bottom: 6px">What Packrat will run</div>
							<pre class="mono code" class:stale={planning}>{plan.commands.join('\n')}</pre>
							<div class="mono small muted" style="margin-top: 8px">Same thing from a terminal: <span style="color: var(--tx)">{plan.pkr}</span>{panel === 'delete' ? ' (asks you to type the name)' : ''}</div>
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
							<button class="btn big" onclick={() => { panel = 'props'; edits = {}; plan = null; }}>{panel === 'delete' ? 'Keep it' : 'Cancel'}</button>
							<button class="primary big2" class:danger-btn={panel === 'delete'} disabled={!canApply} onclick={apply}>
								{busy ? 'Working…' : panel === 'props' ? `Save ${Object.keys(edits).length} ${Object.keys(edits).length === 1 ? 'change' : 'changes'}` : panel === 'snap' ? 'Take the snapshot' : panel === 'create' ? `Create ${parentLabel}/${form.leaf || '…'}` : panel === 'rename' ? 'Rename' : (plan?.deletes?.length ?? 1) > 1 ? `Delete ${plan.deletes.length} subvolumes and snapshots` : `Delete ${label}`}
							</button>
						</div>
					{/if}
				</section>
			{/if}
		</div>
	{/if}
</div>

<style>
	.cols { display: flex; flex-wrap: wrap; gap: 24px; align-items: flex-start; }
	.treecol { flex: 1 1 300px; min-width: 0; }
	.tree { padding: 8px; }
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
	.fields .inh { color: var(--mu); }
	.prefix { display: flex; align-items: center; min-height: 40px; border-radius: 8px; border: 1px solid var(--bd); background: var(--sf); overflow: hidden; }
	.prefix span { padding: 0 4px 0 10px; font-size: 13px; }
	.prefix input { flex: 1; min-width: 60px; min-height: 38px; border: 0; background: transparent; color: var(--tx); font-size: 13px; }
	.chip { min-height: 34px; padding: 0 12px; border-radius: 999px; border: 1px solid var(--bd); background: var(--sf); color: var(--t2); font: inherit; font-size: 13px; cursor: pointer; }
	.chip[aria-pressed='true'] { background: var(--tx); color: var(--bg); border-color: var(--tx); }
	.check { display: flex; align-items: flex-start; gap: 10px; font-size: 13px; cursor: pointer; }
	.check input { width: 18px; height: 18px; margin: 1px 0 0; flex: none; accent-color: var(--ac); }
	.linkbtn { display: inline-flex; align-items: center; text-decoration: none; }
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
	.visually-hidden { position: absolute; width: 1px; height: 1px; overflow: hidden; clip: rect(0 0 0 0); }
</style>
