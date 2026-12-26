<script>
	// Where a stack goes on the picked pool, for New stack and for moving one
	// (owner, 2026-12-26): a new dataset or subvolume inside any of the
	// pool's, an existing one (its top when it's empty, or a directory in it),
	// or a folder. place is what the plan takes: dir, and new_dataset or
	// new_subvolume; dir is empty until there is a place.
	import { api } from '#lib/api.js';
	import { hasBtrfs } from '#lib/format.js';
	import { newIn, parents, unitsOf, usualParent } from '#lib/stackplace.js';

	let { pool, stackName, whole = false, place = $bindable({ dir: '' }) } = $props();
	let units = $state({}), unit = $state('new'), sub = $state('');
	let browsing = $state(false), bdir = $state(''), bsub = $state([]), bErr = $state(''), bitems = $state(null);

	// the datasets or subvolumes of the picked pool
	$effect(() => {
		const p = pool;
		if (!p || units[p.name] || !(p.engine === 'zfs' || hasBtrfs(p))) return;
		(p.engine === 'zfs' ? api.datasets(p.name) : api.subvolumes(p.name))
			.then((r) => {
				const list = unitsOf(p, p.engine === 'zfs' ? 'dataset' : 'subvolume', r);
				units = { ...units, [p.name]: list };
			})
			.catch(() => { units = { ...units, [p.name]: [] }; });
	});
	const kind = $derived(pool?.engine === 'zfs' ? 'dataset' : hasBtrfs(pool) ? 'subvolume' : '');
	const list = $derived(units[pool?.name] ?? []);
	const usable = $derived(list.filter((u) => u.use));

	// a new one goes in the pool or in any dataset or subvolume of it: in apps
	// when the pool has it, unless another is picked (owner, 2026-12-26)
	let parent = $state(null), newName = $state('');
	$effect(() => { void pool?.name; parent = null; unit = 'new'; });
	$effect(() => { newName = stackName; });
	const inside = $derived(!pool ? '' : parent ?? usualParent(pool, list));
	const newUnit = $derived(pool && kind && newName ? newIn(pool, list, inside, newName) : null);
	const base = $derived(!pool ? '' : !kind ? pool.mountpoint.replace(/\/$/, '') : unit === 'new' ? newUnit?.path ?? '' : list.find((u) => u.id === unit)?.path ?? '');
	// the folder: empty means the top of the dataset or subvolume
	$effect(() => { void pool?.name; void unit; sub = kind ? '' : stackName; });
	// what an existing one holds: its top takes the stack only when it's
	// empty (null: not known yet, or it can't be read; the plan checks too)
	let holds = $state(null), hseq = 0;
	$effect(() => {
		const b = kind && unit !== 'new' ? base : '';
		const n = ++hseq;
		holds = null;
		if (b) api.folders(b).then((r) => { if (n === hseq) holds = r.items; }).catch(() => {});
	});
	const full = $derived(!!kind && unit !== 'new' && !sub.trim() && holds > 0);
	const dir = $derived(!base || full ? '' : sub.trim() ? `${base}/${sub.trim().replace(/^\/+|\/+$/g, '')}` : base);
	$effect(() => {
		place = { dir, ...(dir && kind && unit === 'new' && newUnit ? { [kind === 'dataset' ? 'new_dataset' : 'new_subvolume']: newUnit.id } : {}) };
	});

	// Browse…: folders inside the base
	let bseq = 0;
	$effect(() => {
		const d = bdir;
		if (!browsing || !d) return;
		const n = ++bseq;
		api.folders(d).then((r) => { if (n === bseq) { bsub = r.folders; bitems = r.items; bErr = ''; } }).catch((e) => { if (n === bseq) { bsub = []; bitems = null; bErr = e.message; } });
	});
	const crumbs = $derived.by(() => {
		if (!base || !bdir.startsWith(base)) return [];
		const rest = bdir.slice(base.length).split('/').filter(Boolean);
		return [{ label: base, to: base }, ...rest.map((n, i) => ({ label: n, to: base + '/' + rest.slice(0, i + 1).join('/') }))];
	});
	function browse() { browsing = !browsing; bitems = null; bdir = base; }
	// an empty folder is used as it is (not the top of a pool or disk), one
	// with files in it gets a directory
	const bhere = $derived(bitems === 0 && (!!kind || bdir !== base));
	function useHere() { const rel = bdir.slice(base.length).replace(/^\/+/, ''); sub = bhere ? rel : (rel ? rel + '/' : '') + stackName; browsing = false; }
	$effect(() => { void base; browsing = false; });
</script>

{#if kind}
	<div class="stack" style="gap: 8px">
		<span class="lab">{kind === 'dataset' ? 'Dataset' : 'Subvolume'}</span>
		<div role="radiogroup" aria-label={kind === 'dataset' ? 'Dataset' : 'Subvolume'} class="units">
			<div class="unit new" class:on={unit === 'new'}>
				<button role="radio" aria-checked={unit === 'new'} onclick={() => (unit = 'new')}>
					<span class="radio" aria-hidden="true"></span>
					<span class="col"><span>A new {kind}</span>
					<span class="small muted">{kind === 'dataset' ? 'Recommended: its own dataset, tuned for apps (recordsize 16K, lz4), with its own snapshots and quota' : 'Recommended: its own subvolume, with its own snapshots'}</span></span>
				</button>
				{#if unit === 'new'}
					<div class="newin">
						<label class="fl">Inside
							<select class="mono" value={inside} onchange={(e) => (parent = e.currentTarget.value)}>{#each parents(pool, list) as p (p.id)}<option value={p.id}>{p.label}</option>{/each}</select>
						</label>
						<label class="fl">Name
							<input class="mono" bind:value={newName} spellcheck="false" autocomplete="off" />
						</label>
					</div>
				{/if}
			</div>
			{#if usable.length}
				<div class="unit" class:on={unit !== 'new'}>
					<button role="radio" aria-checked={unit !== 'new'} onclick={() => { if (unit === 'new') unit = (usable.find((u) => /(^|\/)apps$/.test(u.id)) ?? usable[0]).id; }}>
						<span class="radio" aria-hidden="true"></span>
						<span class="col"><span>An existing {kind} <span class="tag">existing</span></span>
						<span class="small muted">{whole ? 'The stacks go' : 'The stack goes'} to the top of it when it's empty, or in a folder of {whole ? 'their' : 'its'} own</span></span>
					</button>
					{#if unit !== 'new'}
						<select class="mono" aria-label="Which {kind}" bind:value={unit}>{#each usable as u (u.id)}<option value={u.id}>{u.id}</option>{/each}</select>
					{/if}
				</div>
			{/if}
		</div>
	</div>
{/if}
{#if full}
	<div class="note warn row" style="gap: 8px 12px">
		<span style="flex: 1 1 260px"><span class="mono">{unit}</span> already holds {holds} {holds === 1 ? 'item' : 'items'}, so {whole ? 'the stacks need a directory of their own' : `${stackName} needs a directory of its own`} there.</span>
		<button class="btn" onclick={() => (sub = stackName)}>Create directory <span class="mono">{stackName}</span></button>
	</div>
{/if}
<div class="fl">
	<label for="sub">{kind ? 'Folder in it (optional)' : 'Folder'}</label>
	<span class="path"><span class="mono base">{base}/</span><input id="sub" class="mono" bind:value={sub} placeholder="(the top of it)" spellcheck="false" autocomplete="off" /></span>
	<span class="hint">{kind && !sub.trim() ? (unit === 'new' ? `Empty: it lives at the top of its new ${kind}.` : full ? 'Create a directory above, or name one here.' : holds === 0 ? `Empty: it lives at the top of ${unit}, which has nothing in it.` : '') : 'A new or empty folder: Packrat makes it.'} {#if !kind || unit !== 'new'}<button class="linkish" onclick={browse} aria-expanded={browsing}>Browse…</button>{/if}</span>
</div>
{#if browsing}
	<div class="browser">
		<div class="crumbs">
			{#each crumbs as c, i (c.to)}{#if i}<span class="muted">/</span>{/if}<button class="mono linkish" onclick={() => (bdir = c.to)}>{c.label}</button>{/each}
			<span class="small muted" style="margin-left: auto">{bsub.length ? `Folders only · ${bsub.length} here` : 'Folders only · none here yet'}</span>
		</div>
		{#if bErr}<p class="note err" style="margin: 8px">{bErr}</p>{/if}
		{#each bsub as f (f.name)}
			<button class="folder" onclick={() => (bdir = bdir.replace(/\/$/, '') + '/' + f.name)}><span class="muted" aria-hidden="true">▸</span><span class="mono" style="flex: 1">{f.name}</span><span class="small muted">{f.items < 0 ? '' : `${f.items} ${f.items === 1 ? 'item' : 'items'}`}</span></button>
		{/each}
		<div class="row" style="gap: 10px; padding: 12px 14px; border-top: 1px solid var(--bd)">
			<button class="btn" onclick={useHere}>{#if bhere}Use this folder{:else}Create directory {stackName}{/if}</button>
			<span class="small muted">{#if bhere}It's empty{:else}Makes <span class="mono">{bdir.replace(/\/$/, '')}/{stackName}</span>{/if}</span>
		</div>
	</div>
{/if}

<style>
	.stack { display: flex; flex-direction: column; gap: 14px; }
	.fl { display: flex; flex-direction: column; gap: 6px; font-size: 13px; font-weight: 500; }
	.fl > input, .fl > select { min-height: 40px; box-sizing: border-box; padding: 0 10px; border-radius: 8px; border: 1px solid var(--bd); background: var(--sf); color: var(--tx); font-size: 14px; }
	.hint { font-size: 12px; font-weight: 400; color: var(--mu); }
	.lab { font-size: 13px; font-weight: 500; }
	.units button[aria-checked='true'] { border: 2px solid var(--ac); margin: 0; }
	.units { display: flex; flex-direction: column; gap: 8px; }
	.unit { display: flex; flex-wrap: wrap; align-items: center; gap: 8px 12px; border-radius: 10px; border: 1px solid var(--bd); margin: 1px; padding-right: 12px; }
	.unit.on { border: 2px solid var(--ac); margin: 0; }
	.unit button { flex: 1 1 260px; border: 0 !important; margin: 0 !important; background: transparent !important; }
	.unit select { flex: 1 1 220px; min-height: 36px; padding: 0 10px; border-radius: 8px; border: 1px solid var(--bd); background: var(--sf); color: var(--tx); font-size: 13px; margin: 6px 0; }
	.newin { flex: 1 1 100%; display: grid; grid-template-columns: repeat(auto-fit, minmax(200px, 1fr)); gap: 12px; padding: 0 0 12px 38px; }
	.newin .fl > select, .newin .fl > input { flex: none; width: 100%; min-width: 0; min-height: 40px; margin: 0; font-size: 13px; }
	.note.row { display: flex; flex-wrap: wrap; align-items: center; }
	.units button { display: flex; align-items: flex-start; gap: 10px; padding: 10px 12px; border-radius: 10px; background: var(--sf); color: var(--tx); font: inherit; text-align: left; cursor: pointer; border: 1px solid var(--bd); margin: 1px; }
	.radio { flex: none; width: 16px; height: 16px; border-radius: 50%; box-sizing: border-box; margin-top: 2px; border: 2px solid var(--pa); }
	.units button[aria-checked='true'] .radio { border: 5px solid var(--ac); }
	.col { display: flex; flex-direction: column; gap: 2px; min-width: 0; }
	.path { display: flex; align-items: center; min-height: 40px; border-radius: 8px; border: 1px solid var(--bd); background: var(--sf); overflow: hidden; }
	.path .base { padding: 0 4px 0 10px; color: var(--mu); font-size: 13px; white-space: nowrap; }
	.path input { flex: 1; min-width: 60px; min-height: 38px; border: 0; background: transparent; color: var(--tx); font-size: 13px; }
	.linkish { padding: 0 2px; border: 0; background: transparent; color: var(--ac); font: inherit; font-size: inherit; cursor: pointer; }
	.browser { border: 1px solid var(--bd); border-radius: 10px; overflow: hidden; }
	.crumbs { display: flex; flex-wrap: wrap; align-items: center; gap: 4px; padding: 10px 14px; background: var(--sb); font-size: 13px; }
	.crumbs .linkish { min-height: 32px; }
	.folder { width: 100%; display: flex; align-items: center; gap: 10px; min-height: 42px; padding: 0 14px; border: 0; border-top: 1px solid var(--bd); background: var(--sf); color: var(--tx); font: inherit; font-size: 13px; cursor: pointer; text-align: left; }
	.folder:hover { background: var(--sb); }
	.note { margin: 0; padding: 10px 12px; border-radius: 8px; font-size: 13px; line-height: 1.45; }
	.note.warn { background: var(--ws); color: var(--wn); }
	.note.err { background: var(--es); color: var(--er); }
</style>
