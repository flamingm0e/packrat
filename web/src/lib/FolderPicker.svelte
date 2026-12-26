<script>
	// A folder picker (the share picker's pattern, #113, ShareFolderPicker.dc.html),
	// for forms that need a folder: a pool card, then its folders; or, with
	// `remote`, the folders on an rclone remote (#115, admins). Only pools
	// and disks mounted on their own are offered, never system folders.
	//   remote:   a remote's name: browse it instead of the pools
	//   value:    the folder picked so far (opens there when it can)
	//   allowNew: offer "New folder here" (a name typed under the folder looked at)
	//   write:    files go into the folder: a disk mounted read-only is off
	//   owners:   and they keep their owners: exFAT and FAT disks are off too
	//   action:   the pick button's label
	//   onpick(path): an absolute path (pools) or a path on the remote ("" is its top)
	import { onMount } from 'svelte';
	import { api } from '#lib/api.js';
	import { bytes } from '#lib/format.js';
	import { singleDisks } from '#lib/singledisks.js';

	let { remote = '', value = '', allowNew = false, write = allowNew, owners = false, action = 'Use this folder', onpick, oncancel } = $props();

	let pools = $state([]), pool = $state(''), dir = $state(''), sub = $state([]), err = $state(''), loading = $state(false);
	let mode = $state('use'), newName = $state('');

	const join = (a, b) => (a ? a.replace(/\/$/, '') + '/' + b : b);
	const engineName = (e) => ({ zfs: 'ZFS', btrfs: 'Btrfs', mdadm: 'mdadm', snapraid: 'SnapRAID + mergerfs', mergerfs: 'mergerfs', rclone: 'rclone', disk: 'Single disk' })[e] ?? e;
	const usedPct = (p) => Math.round((p.used_bytes / Math.max(p.size_bytes, 1)) * 100);
	const under = (p, root) => p === root || p.startsWith(root.replace(/\/$/, '') + '/');

	onMount(async () => {
		if (remote) { dir = (value || '').replace(/^\/+|\/+$/g, ''); return; }
		// the pools first; single disks and mounted remotes join them after
		const place = () => {
			const owner = value ? pools.filter((x) => !x.no && under(value, x.mountpoint)).sort((a, b) => b.mountpoint.length - a.mountpoint.length)[0] : null;
			const first = owner ?? pools.find((x) => !x.no);
			if (first && (!pool || (owner && owner.name !== pool))) { pool = first.name; dir = owner ? value : first.mountpoint; }
		};
		try {
			const p = await api.pools();
			pools = p.pools.filter((x) => x.imported && x.mountpoint);
			place();
		} catch (e) { err = e.message; return; }
		const disks = (await singleDisks(pools)).map((d) => ({ ...d, no: write && d.ro ? 'Mounted read-only' : owners && d.fat ? 'exFAT and FAT can\'t keep the files\' owners' : '' }));
		if (disks.length) { pools = [...pools, ...disks]; place(); }
		const rm = await api.remotes().catch(() => null);
		const mounts = (rm?.mounts ?? []).filter((m) => m.active).map((m) => ({ name: m.remote, engine: 'rclone', mountpoint: m.at, size_bytes: 0, used_bytes: 0, imported: true }));
		if (mounts.length) { pools = [...pools, ...mounts]; place(); }
	});

	// the folders inside dir; only the newest request's answer counts
	let seq = 0;
	$effect(() => {
		const d = dir, r = remote;
		if (!r && !d) return;
		const n = ++seq;
		loading = true;
		const req = r ? api.filesList('remote:' + r, d).then((x) => x.entries.filter((e) => e.dir).map((e) => ({ name: e.name, items: e.items ?? -1 })))
			: api.folders(d).then((x) => x.folders);
		req.then((f) => { if (n === seq) { sub = f; err = ''; } })
			.catch((e) => {
				if (n !== seq) return;
				sub = [];
				// a folder typed earlier that isn't there yet: start at the top
				if (r && d) { dir = ''; return; }
				err = e.message;
			})
			.finally(() => { if (n === seq) loading = false; });
	});

	const fp = $derived(pools.find((p) => p.name === pool));
	const crumbs = $derived.by(() => {
		if (remote) {
			const rest = dir.split('/').filter(Boolean);
			return [{ label: remote + ':', to: '' }, ...rest.map((n, i) => ({ label: n, to: rest.slice(0, i + 1).join('/') }))];
		}
		if (!fp) return [];
		const rest = dir.slice(fp.mountpoint.length).split('/').filter(Boolean);
		return [{ label: fp.mountpoint, to: fp.mountpoint }, ...rest.map((n, i) => ({ label: n, to: join(fp.mountpoint, rest.slice(0, i + 1).join('/')) }))];
	});
	const okName = (s) => s && !s.includes('/') && s !== '.' && s !== '..';
	const picked = $derived(mode === 'new' ? (okName(newName.trim()) ? join(dir, newName.trim()) : '') : dir);
	const shown = $derived(remote ? remote + ':' + picked : picked);
</script>

<div class="picker">
	{#if !remote}
		<div role="radiogroup" aria-label="Pool or disk" class="poolcards">
			{#each pools as p (p.name)}
				<button role="radio" aria-checked={p.name === pool} disabled={!!p.no} onclick={() => { pool = p.name; dir = p.mountpoint; }}>
					<span class="row" style="gap: 8px"><strong class="mono" style="font-weight: 500">{p.name}</strong><span class="tag">{engineName(p.engine)}</span></span>
					<span class="mono small" style="color: var(--t2)">{p.mountpoint}</span>
					{#if p.engine === 'rclone'}<span class="small muted">rclone remote, mounted</span>{:else if p.no}<span class="small muted">{p.no}</span>{:else}{#if p.engine === 'disk'}<span class="small" style="color: var(--wn)">No redundancy</span>{/if}<span class="small muted">{bytes(p.size_bytes - p.used_bytes)} free of {bytes(p.size_bytes)}</span>
					<span class="bar thin"><i style="width: {usedPct(p)}%"></i></span>{/if}
				</button>
			{:else}
				<p class="small muted" style="margin: 0">{err || 'No pools or single disks are mounted yet.'}</p>
			{/each}
		</div>
	{/if}
	{#if remote || fp}
		<div class="browser">
			<nav class="crumbs" aria-label="Folder">
				{#each crumbs as c, i (c.to)}{#if i}<span class="muted" aria-hidden="true">/</span>{/if}<button class="mono linkish" onclick={() => (dir = c.to)}>{c.label}</button>{/each}
				<span class="small muted" style="margin-left: auto">{loading ? 'Loading…' : sub.length ? `Folders only · ${sub.length} here` : 'Folders only · none here'}</span>
			</nav>
			{#if err}<p class="note err" style="margin: 8px">{err}</p>{/if}
			<div class="list">
				{#each sub as f (f.name)}
					<button class="folder" onclick={() => (dir = join(dir, f.name))}>
						<span class="muted" aria-hidden="true">▸</span>
						<span class="mono" style="flex: 1">{f.name}</span>
						<span class="small muted" style="min-width: 80px; text-align: right">{f.items < 0 ? '' : `${f.items} ${f.items === 1 ? 'item' : 'items'}`}</span>
					</button>
				{/each}
			</div>
			<div class="row foot">
				{#if allowNew}
					<div class="seg" role="group" aria-label="Use or create">
						<button aria-pressed={mode === 'use'} onclick={() => (mode = 'use')}>This folder</button>
						<button aria-pressed={mode === 'new'} onclick={() => (mode = 'new')}>New folder here</button>
					</div>
					{#if mode === 'new'}<input class="mono newname" aria-label="New folder name" bind:value={newName} placeholder="folder name" spellcheck="false" />{/if}
				{/if}
				<span class="spacer"></span>
				{#if oncancel}<button class="btn" onclick={() => oncancel()}>Cancel</button>{/if}
				<button class="primary" disabled={mode === 'new' ? !picked : !remote && !picked} onclick={() => onpick?.(picked)}>{action}</button>
			</div>
		</div>
		<div class="result">Picked: <strong class="mono">{shown || (remote ? remote + ': (its top)' : '…')}</strong>{#if mode === 'new' && picked}<span class="small">(a new folder: made when it's first used)</span>{/if}</div>
	{/if}
</div>

<style>
	.picker { display: flex; flex-direction: column; gap: 12px; }
	.poolcards { display: grid; grid-template-columns: repeat(auto-fit, minmax(200px, 1fr)); gap: 10px; }
	.poolcards button { display: flex; flex-direction: column; align-items: flex-start; gap: 6px; padding: 12px 14px; border-radius: 10px; font: inherit; text-align: left; cursor: pointer; color: var(--tx); background: var(--sf); border: 1px solid var(--bd); margin: 1px; }
	.poolcards button[aria-checked='true'] { border: 2px solid var(--ac); background: var(--as); margin: 0; }
	.poolcards button:disabled { opacity: 0.5; cursor: not-allowed; }
	.poolcards .bar { width: 100%; }
	.browser { border: 1px solid var(--bd); border-radius: 10px; overflow: hidden; }
	.crumbs { display: flex; flex-wrap: wrap; align-items: center; gap: 4px; padding: 10px 14px; background: var(--sb); font-size: 13px; }
	.list { max-height: 300px; overflow-y: auto; }
	.folder { width: 100%; display: flex; align-items: center; gap: 10px; min-height: 42px; padding: 0 14px; border: 0; border-top: 1px solid var(--bd); background: var(--sf); color: var(--tx); font: inherit; font-size: 13px; cursor: pointer; text-align: left; }
	.folder:hover { background: var(--sb); }
	.foot { gap: 10px; padding: 12px 14px; border-top: 1px solid var(--bd); flex-wrap: wrap; }
	.linkish { min-height: 32px; padding: 0 2px; border: 0; background: transparent; color: var(--ac); font: inherit; font-size: 13px; cursor: pointer; }
	.newname { min-height: 36px; padding: 0 10px; border-radius: 8px; border: 1px solid var(--bd); background: var(--sf); color: var(--tx); font-size: 13px; width: 200px; }
	.result { display: flex; flex-wrap: wrap; align-items: baseline; gap: 8px; padding: 10px 14px; border-radius: 8px; background: var(--as); color: var(--at); font-size: 13px; }
	.note { margin: 0; padding: 10px 12px; border-radius: 8px; font-size: 13px; }
	.note.err { background: var(--es); color: var(--er); }
	.primary { min-height: 40px; padding: 0 16px; border-radius: 8px; border: 0; background: var(--ac); color: var(--on); font: inherit; font-weight: 600; cursor: pointer; }
	.primary:disabled { opacity: 0.5; cursor: not-allowed; }
</style>
