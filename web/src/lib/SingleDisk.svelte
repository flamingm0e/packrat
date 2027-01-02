<script>
	// A disk in no pool, used on its own (Phase 10, owner 2026-12-12;
	// design DiskMount.dc.html): mount the filesystem on it as it is, or
	// format a blank one; a single disk mounted already can be unmounted.
	import { untrack } from 'svelte';
	import { api } from './api.js';
	import { bytes } from './format.js';

	let { disk, readOnly = false, onchange = () => {} } = $props();
	const MOUNTABLE = ['xfs', 'ext4', 'ext3', 'ext2', 'exfat', 'vfat'];

	let bd = $state(null), plan = $state(null), pending = $state(null), busy = $state(false), err = $state(''), result = $state(null);
	let mountAt = $state(''), access = $state('rw'), boot = $state(true), part = $state('');
	let fname = $state(''), fs = $state('xfs'), fmount = $state(''), serial = $state('');

	const single = $derived(disk.usage?.engine === 'filesystem' && /^\/(mnt|srv|media)\//.test(disk.usage.pool) && !disk.system);
	const free = $derived(!disk.usage && !disk.system);
	const parts = $derived((disk.partitions ?? []).filter((p) => MOUNTABLE.includes(p.fstype) && !(p.mountpoints?.length)));
	const others = $derived((disk.partitions ?? []).filter((p) => p.fstype && !MOUNTABLE.includes(p.fstype)));
	const slug = (s) => (s || '').toLowerCase().replace(/[ .]/g, '-').replace(/[^a-z0-9_-]/g, '').replace(/^-+|-+$/g, '');
	const chosen = $derived(parts.find((p) => p.name === part) ?? parts[0]);

	// The page reads the disk again every 30 seconds: only another disk, or
	// other filesystems on this one, start the forms over (#495). Names, not
	// objects: a refresh makes new ones.
	const diskName = $derived(disk.name), has = $derived(parts.map((p) => p.name).join()), blank = $derived(free && !parts.length);
	$effect(() => {
		diskName;
		plan = null; result = null; err = ''; bd = null; fname = ''; serial = '';
	});
	$effect(() => {
		const n = diskName;
		has;
		untrack(() => {
			part = parts[0]?.name ?? '';
			mountAt = '/mnt/disk/' + (slug(parts[0]?.label) || n);
		});
	});
	$effect(() => {
		const n = diskName;
		if (!blank) return;
		let on = true;
		api.builder().then((b) => { if (on) bd = b.disks.find((x) => x.name === n) ?? null; }).catch(() => {});
		return () => (on = false);
	});
	$effect(() => { fmount = '/mnt/disk/' + (fname || '…'); });

	function request(action) {
		if (action === 'mount-disk') return { action, disks: [disk.name], mount: mountAt.trim(), read_only: access === 'ro', persist: boot, partition: parts.length > 1 ? chosen?.name : '' };
		if (action === 'format-disk') {
			const q = { action, disks: [disk.name], pool: fname.trim(), fs, mount: fmount.trim() };
			if (bd?.state === 'old') q.wipe = { [disk.name]: serial.trim() };
			return q;
		}
		return { action, pool: disk.usage.pool };
	}
	async function review(action) {
		busy = true; err = ''; result = null;
		try { pending = request(action); plan = await api.planSingleDisk(pending); } catch (e) { err = e.message; plan = null; } finally { busy = false; }
	}
	async function apply() {
		busy = true; err = '';
		try {
			result = await api.applySingleDisk({ ...pending, revision: plan.revision });
			plan = null;
			if (result.ok) onchange();
		} catch (e) { err = e.message; } finally { busy = false; }
	}
	// mounted: the forms wait for the page to read the disk again; after an
	// unmount it can be mounted again
	const mounted = $derived(!!result?.ok && pending?.action !== 'unmount-disk');
	const verb = { 'mount-disk': 'Mount', 'format-disk': 'Format and mount', 'unmount-disk': 'Unmount' };
</script>

{#if single || free}
<section aria-labelledby="sd-h" class="card sd">
	{#if single}
		<div class="row" style="align-items: center; gap: 10px"><h2 id="sd-h" style="margin: 0">On its own</h2><span class="pill ok">Mounted</span></div>
		<p class="lead">A single disk, mounted at <span class="mono">{disk.usage.pool}</span> ({disk.usage.role}). It can be shared, opened in Files and used for backups. Unmounting it changes nothing on it, and it can be unplugged afterwards.</p>
		{#if !plan}<div><button class="btn" disabled={busy || readOnly} onclick={() => review('unmount-disk')}>Unmount…</button></div>{/if}
	{:else}
		<div class="row" style="align-items: center; gap: 10px"><h2 id="sd-h" style="margin: 0">Not in a pool</h2><span class="pill idle">Unassigned</span></div>
		<dl class="facts">
			<dt>By ID</dt><dd class="mono">{disk.by_id || '—'}</dd>
			<dt>On it</dt><dd class="mono">{#each disk.partitions ?? [] as p (p.name)}<div>{p.name}{p.fstype ? ` · ${p.fstype}` : ''}{p.label ? ` · LABEL=${p.label}` : ''}{p.fs_used_bytes ? ` · ${bytes(p.fs_used_bytes)} of ${bytes(p.fs_size_bytes)} used` : ''}{p.mountpoints?.length ? ` · at ${p.mountpoints[0]}` : ' · not mounted'}</div>{:else}nothing: no partitions, no filesystem{/each}</dd>
		</dl>
		{#if parts.length && !plan && !mounted}
			<p class="lead">This disk has a filesystem with files on it. Mount it to use it on its own: copy from it in Files, share it, or back up to it. Nothing on it changes, and it can join a pool later.</p>
			<div class="grid">
				{#if parts.length > 1}<label>Filesystem<select bind:value={part}>{#each parts as p (p.name)}<option value={p.name}>{p.name} · {p.fstype}{p.label ? ` · ${p.label}` : ''}</option>{/each}</select></label>{/if}
				<label>Mount at<input class="mono" bind:value={mountAt} /></label>
				<label>Access<select bind:value={access}><option value="rw">Read-write</option><option value="ro">Read-only (look, copy off)</option></select></label>
				<label>At boot<select bind:value={boot}><option value={true}>Mount it again (if it's there)</option><option value={false}>Only until restart</option></select></label>
			</div>
			<div><button class="primary" disabled={busy || readOnly || !mountAt.trim()} onclick={() => review('mount-disk')}>Mount…</button></div>
		{:else if others.length && !plan}
			<p class="lead">{others.map((p) => `${p.name} holds ${p.fstype}`).join('; ')}. Packrat mounts {MOUNTABLE.join(', ')} from a single disk; Btrfs, an array member or a pool member comes in through <a href="/storage/import">Import</a>. NTFS isn't supported.</p>
		{:else if bd && (bd.state === 'blank' || bd.state === 'old') && !plan && !mounted}
			<p class="lead">{bd.state === 'blank' ? 'Nothing is on this disk.' : `This disk had something on it before (${bd.old}).`} Format it as one filesystem to use it on its own: a backup target, a scratch disk, a disk to swap out. No redundancy: if it fails, what's on it is lost.</p>
			<div class="grid">
				<label>Name<input class="mono" placeholder="scratch" bind:value={fname} /></label>
				<label>Filesystem<select bind:value={fs}><option value="xfs">XFS (Linux)</option><option value="ext4">ext4 (Linux)</option><option value="exfat">exFAT (also Windows and macOS)</option></select></label>
				<label>Mount at<input class="mono" bind:value={fmount} /></label>
			</div>
			{#if bd.state === 'old'}
				<p class="note err">Formatting erases what's on it for good. Type the disk's serial to go on: <input class="mono serial" placeholder={bd.confirm} bind:value={serial} aria-label="The disk's serial" /></p>
			{/if}
			<div><button class="btn danger" disabled={busy || readOnly || !fname.trim() || (bd.state === 'old' && !serial.trim())} onclick={() => review('format-disk')}>Format and mount…</button></div>
		{:else if bd?.state === 'in-use' && !plan}
			<p class="lead">It can't be used on its own: {bd.reason}.</p>
		{/if}
		{#if !plan}<p class="small muted" style="margin: 0">Or use it in a pool: <a href="/storage/new">New pool…</a> or add it to a pool from the pool's page.</p>{/if}
	{/if}

	{#if err}<p class="note err" role="alert">{err}</p>{/if}
	{#if plan}
		<div class="plan">
			<strong>{verb[plan.action]}: the plan</strong>
			<pre class="code mono">{plan.text}</pre>
			{#each plan.warnings ?? [] as w, i (i)}<p class="note warn">{w}</p>{/each}
			{#each plan.notes ?? [] as n, i (i)}<p class="note info">{n}</p>{/each}
			<div class="row" style="gap: 8px; align-items: center; flex-wrap: wrap">
				<span class="mono small muted" style="flex: 1">{plan.pkr}</span>
				<button class="btn" onclick={() => (plan = null)}>Cancel</button>
				<button class={plan.action === 'format-disk' ? 'btn danger' : 'primary'} disabled={busy || readOnly} onclick={apply}>{busy ? 'Working…' : verb[plan.action]}</button>
			</div>
			{#if readOnly}<p class="small muted" style="margin: 0">Read-only mode: switch to managing to apply it.</p>{/if}
		</div>
	{/if}
	{#if result}
		<div class="plan">
			<strong>{result.ok ? 'Done' : 'It stopped'}</strong>
			<pre class="code mono">{result.log.map((l) => (l.error ? 'FAIL ' : 'ok   ') + l.op + (l.error ? '\n     ' + l.error : '')).join('\n')}</pre>
			{#if result.summary}<p class="note {result.ok ? 'info' : 'warn'}">{result.summary}</p>{/if}
		</div>
	{/if}
</section>
{/if}

<style>
	.sd { display: flex; flex-direction: column; gap: 12px; }
	.lead { margin: 0; font-size: 13px; color: var(--t2); line-height: 1.55; max-width: 860px; }
	.grid { display: grid; grid-template-columns: repeat(auto-fill, minmax(220px, 1fr)); gap: 12px; }
	label { display: flex; flex-direction: column; gap: 6px; font-size: 13px; font-weight: 500; }
	input, select { min-height: 44px; padding: 0 12px; border-radius: 8px; border: 1px solid var(--bd); background: var(--bg); color: var(--tx); font: inherit; font-size: 13px; }
	.serial { width: 200px; min-height: 36px; margin-left: 6px; }
	.plan { display: flex; flex-direction: column; gap: 8px; padding: 14px; border-radius: 10px; border: 1px solid var(--bd); }
	.code { margin: 0; padding: 10px 12px; border-radius: 8px; background: var(--code); color: var(--code-tx); font-size: 12px; line-height: 1.6; white-space: pre-wrap; word-break: break-all; }
	.primary { min-height: 44px; padding: 0 16px; border-radius: 8px; border: 0; background: var(--ac); color: var(--on); font: inherit; font-weight: 600; cursor: pointer; }
	.primary:disabled, .btn:disabled { opacity: 0.55; cursor: not-allowed; }
	.danger { color: var(--er); }
	.note { margin: 0; padding: 10px 12px; border-radius: 8px; font-size: 13px; line-height: 1.5; }
	.note.info { background: var(--as); color: var(--at); }
	.note.warn { background: var(--ws); color: var(--wn); }
	.note.err { background: var(--es); color: var(--er); }
</style>
