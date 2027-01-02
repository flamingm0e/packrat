<script>
	// Copy to… in Files (admins; Phase 16, design files-copy/Main.dc.html):
	// pick a share, pool, disk or remote and a folder in it, then follow the
	// job. The review between the two is CopyReview.svelte, above the list.
	import { onMount } from 'svelte';
	import { watchCopy } from './watchCopy.js';
	import { api } from '#lib/api.js';
	import { size } from '#lib/format.js';

	// cp: { step: pick | review | copying | done, place, paths, to, sub, job, msg, error }
	let { cp = $bindable(), places, hidden = false, busy = false, engine, onreview, onremote, oncancel, onclose, onopen } = $props();

	const all = $derived([...places.shares, ...(places.pools ?? []), ...(places.disks ?? []), ...places.remotes]);
	const from = $derived(all.find((p) => p.id === cp.place));
	const target = $derived(all.find((p) => p.id === cp.to));
	const rem = $derived(target?.kind === 'remote');
	const items = $derived(`${cp.paths.length} ${cp.paths.length === 1 ? 'item' : 'items'}`);
	const off = (p) => p.can_write === false || !!p.mount_read_only;
	const label = (p) => p.kind === 'share' ? `${p.name} · ${p.pool ?? 'share'}${off(p) ? ' · read-only' : ''}`
		: p.kind === 'remote' ? `${p.name} · ${p.engine}`
		: `${p.name} · ${p.mount_read_only ? 'mounted read-only' : engine(p.engine) + (p.free != null ? ` · ${size(p.free)} free` : '')}`;
	// between two remotes nothing is copied, and from one only into a share
	const groups = $derived((from?.kind === 'remote' ? [['Shares', places.shares]]
		: [['Shares', places.shares], ['Pools', places.pools ?? []], ['Mounted disks', places.disks ?? []], ['Remotes', places.remotes]]).filter(([, l]) => l.length));

	// the folder picker
	let creating = $state(false), folders = $state([]), listErr = $state(''), loading = $state(false), naming = $state(false), newName = $state('');
	let seq = 0;
	async function list(to, sub) {
		const s = ++seq;
		loading = true; listErr = '';
		try { const r = await api.filesList(to, sub, '', hidden); if (s === seq) folders = r.entries.filter((e) => e.dir); }
		catch (e) { if (s === seq) { folders = []; listErr = e.message; } }
		if (s === seq) loading = false;
	}
	$effect(() => { if (cp.step === 'pick' && cp.to) { folders = []; naming = false; list(cp.to, cp.sub); } });
	const join = (a, b) => (a ? a + '/' + b : b);
	const abs = (p, rel) => p.root.replace(/\/$/, '') + (rel ? '/' + rel : '');
	const here = $derived(from ? abs(from, cp.paths[0]?.split('/').slice(0, -1).join('/')) : '');
	const picked = $derived(from ? cp.paths.map((p) => abs(from, p)) : []);
	async function mkdir() {
		const name = newName.trim();
		if (busy || creating || !name || name.includes('/')) return;
		creating = true;
		listErr = '';
		try { await api.filesMkdir(cp.to, join(cp.sub, name)); newName = ''; naming = false; cp.sub = join(cp.sub, name); }
		catch (e) { listErr = e.message; }
		finally { creating = false; }
	}

	const id = $props.id();
	// beside the list, or below it in split view
	let el = $state();
	onMount(() => el?.scrollIntoView({ block: 'nearest', behavior: 'smooth' }));
	// Each response updates the job without restarting the two-second timer.
	$effect(() => {
		if (cp.step === 'copying') return watchCopy(cp, places.admin ? api.job : api.filesJob);
	});

	const j = $derived(cp.job);
	const res = $derived.by(() => { try { return JSON.parse(j?.params?.result ?? 'null'); } catch { return null; } });
	const itemsOf = (x) => `${n(x)} ${x === 1 ? 'item' : 'items'}`;
	const n = (x) => (x ?? 0).toLocaleString('en-US');
	const files = (x) => `${n(x)} ${x === 1 ? 'file' : 'files'}`;
	const took = $derived.by(() => {
		if (!j?.started || !j?.finished) return '';
		const s = (new Date(j.finished) - new Date(j.started)) / 1000, m = Math.round(s / 60);
		return s < 60 ? 'less than a minute' : m < 60 ? `${m} ${m === 1 ? 'minute' : 'minutes'}` : `${Math.floor(m / 60)} h ${String(m % 60).padStart(2, '0')} min`;
	});
</script>

{#snippet left(title, names, count)}
	<div class="box warn">
		<strong>{title}</strong>
		<ul class="mono">{#each names as f, i (i)}<li>{f}</li>{/each}</ul>
		{#if count > names.length}<span>… and {n(count - names.length)} more</span>{/if}
	</div>
{/snippet}

{#if cp.step === 'pick'}
	<section class="card cp" aria-labelledby="{id}-cp-h" bind:this={el}>
		<h2 id="{id}-cp-h">Copy {items}</h2>
		<label class="fl">To
			<select disabled={busy || creating} value={cp.to} onchange={(e) => { cp.to = e.currentTarget.value; cp.sub = ''; cp.msg = cp.error = ''; }}>
				{#each groups as [name, list] (name)}<optgroup label={name}>{#each list as p (p.id)}<option value={p.id} disabled={off(p)}>{label(p)}</option>{/each}</optgroup>{/each}
			</select>
		</label>
		{#if target}
			<div class="fl">
				<div>Into the folder</div>
				<div class="tree">
					<div class="mono top"><button class="mono" disabled={busy || creating} onclick={() => (cp.sub = '')}>{target.kind === 'share' ? target.name : target.root}</button>{#if cp.sub}<span>/ {cp.sub}</span>{/if}</div>
					{#each folders as f (f.name)}
						{@const p = abs(target, join(cp.sub, f.name))}
						<button class="fold" disabled={busy || creating || (!rem && picked.includes(p))} onclick={() => (cp.sub = join(cp.sub, f.name))}>
							<svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linejoin="round" aria-hidden="true"><path d="M3 7a2 2 0 0 1 2-2h4l2 2h8a2 2 0 0 1 2 2v8a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2z" /></svg>
							<span class="nm">{f.name}</span>{#if !rem && p === here}<span class="cap">the files are here</span>{/if}
						</button>
					{/each}
					{#if listErr}<div class="none bad" role="alert">{listErr}</div>{:else if !folders.length}<div class="none">{loading ? 'Loading…' : 'No folders in here.'}</div>{/if}
					{#if naming}
						<form class="new" onsubmit={(e) => { e.preventDefault(); mkdir(); }}>
							<!-- svelte-ignore a11y_autofocus -->
							<input class="mono" bind:value={newName} aria-label="Name of the new folder" spellcheck="false" autofocus />
							<button class="btn" type="submit" disabled={busy || creating || !newName.trim() || newName.includes('/')}>Create</button>
						</form>
					{:else}<button class="fold add" disabled={busy} onclick={() => (naming = true)}>New folder here…</button>{/if}
				</div>
			</div>
		{/if}
		<p class="cap">{rem || from?.kind === 'remote' ? 'Runs as a job with rclone, as before. Files already there unchanged are skipped, and changed ones are replaced for good (the old ones are not kept). Nothing else is deleted at the destination.'
			: 'The originals stay: Move to… moves them. A file whose name is taken there is skipped, unless you choose to replace it in the next step, which shows the size and the room before anything is written.'}</p>
		{#if cp.msg}<p class="box info" role="status">{cp.msg}</p>{/if}
		{#if cp.error}<p class="box err" role="alert">{cp.error}</p>{/if}
		<div class="btns">
			<button class="btn" onclick={onclose}>Close</button>
			{#if rem || from?.kind === 'remote'}<button class="primary" disabled={busy || creating || !target} onclick={onremote}>Copy as a job</button>
			{:else}<button class="primary" disabled={busy || creating || !target} onclick={onreview}>{busy ? 'Looking at the files…' : 'Review…'}</button>{/if}
		</div>
	</section>
{:else if cp.step === 'copying'}
	<section class="card cp running" aria-labelledby="{id}-run-h">
		<h2 id="{id}-run-h">{cp.move ? 'Moving' : 'Copying'} {items} to {target?.name}</h2>
		<div class="bar" role="progressbar" aria-label="Copied so far" aria-valuenow={Math.max(0, Math.round(j.progress ?? 0))} aria-valuemin="0" aria-valuemax="100"><div style="width: {Math.max(0, j.progress ?? 0)}%"></div></div>
		<div class="prog"><span>{j.state === 'waiting' ? (j.waiting_for ? `Waiting for ${j.waiting_for}` : 'Starting') : j.progress_text || 'Starting'}</span>{#if j.eta}<span class="mu">{j.eta}</span>{/if}</div>
		{#if places.admin}<a href="/jobs" title="The job continues if you close Files">Jobs</a>{/if}
		{#if cp.error}<p class="box err" role="alert">{cp.error}</p>{/if}
		<button class="btn" disabled={busy} onclick={oncancel}>Cancel the {cp.move ? 'move' : 'copy'}</button>
	</section>
{:else if cp.step === 'done' && j.state === 'done'}
	<section class="card cp" aria-labelledby="{id}-done-h">
		<h2 id="{id}-done-h">{!cp.move ? 'Copied' : res?.stays?.length ? 'Not everything moved' : 'Moved'} to {target?.name}</h2>
		{#if cp.move}
			<p class="txt">{#if res && j.outcome !== 'error'}{itemsOf(res.moved)} moved{took ? ` in ${took}` : ''}.{res.origin_bins?.length ? ' The originals are in the recycle bin for 14 days: restore them there to undo it.' : ''}{:else}{j.result}.{/if}{res?.replaced ? ` ${files(res.replaced)} replaced: the old ones are in the recycle bin too.` : ''}</p>
			{#if res?.stays?.length}{@render left(`${itemsOf(res.stays.length)} not moved: still where ${res.stays.length === 1 ? 'it was' : 'they were'}`, res.stays, res.stays.length)}{:else if j.outcome === 'warn'}<p class="box warn">{j.result}.</p>{/if}
		{:else}<p class="txt">{#if res}{files(res.copied)}{res.replaced ? ` copied and ${n(res.replaced)} replaced` : ''}, {size(+(j.params?.copied_bytes ?? 0))}{took ? ` in ${took}` : ''}.{:else}{j.result}.{/if} The originals are still in <span class="mono">{from?.name}</span>.{res?.replaced ? ' The files replaced are in the recycle bin for 14 days.' : ''}</p>{/if}
		{#if res?.differ_count}{@render left(`${files(res.differ_count)} not copied: a different file has the name`, res.differ ?? [], res.differ_count)}{/if}
		{#if res?.missing_count}{@render left(`${files(res.missing_count)} couldn't be copied`, res.missing ?? [], res.missing_count)}{/if}
		{#if res?.links}<p class="box warn">{n(res.links)} {res.links === 1 ? 'link' : 'links'} left out: {target?.name} can't keep links.</p>{/if}
		{#if j.outcome === 'warn' && places.admin}<p class="cap">The job's log on the <a href="/jobs">Jobs</a> page has the details.</p>{/if}
		<div class="btns"><button class="btn" onclick={onclose}>Close</button><button class="primary" onclick={onopen}>Open the folder</button></div>
	</section>
{:else if cp.step === 'done'}
	<section class="card cp" aria-labelledby="{id}-can-h">
		<h2 id="{id}-can-h">{j.state === 'canceled' ? (cp.move ? 'Move canceled' : 'Copy canceled') : `The ${cp.move ? 'move' : 'copy'} didn't finish`}</h2>
		{#if cp.move}<p class="txt">{j.result}.</p>
		{:else if j.state === 'canceled' && j.params?.copied_bytes}
			<p class="txt">{size(+j.params.copied_bytes)} is in <span class="mono">{j.params.into}</span>, every file complete. Copy again to carry on: they're skipped.</p>
		{:else if j.state === 'canceled' && j.params?.replaced}<p class="txt">Every file is complete. Copy again to carry on.</p>
		{:else if j.state === 'canceled'}<p class="txt">Nothing was copied yet.</p>
		{:else}<p class="box err">{j.result}</p>{/if}
		{#if j.state === 'canceled' && j.params?.replaced}<p class="txt">{files(+j.params.replaced)} replaced so far: the old ones are in the recycle bin.</p>{/if}
		{#if cp.error}<p class="box err" role="alert">{cp.error}</p>{/if}
		<div class="btns"><button class="btn" onclick={onclose}>Close</button><button class="primary" disabled={busy} onclick={onreview}>{cp.move ? 'Move' : 'Copy'} again…</button></div>
	</section>
{/if}

<style>
	.cp { border: 2px solid var(--ac); padding: 16px; display: flex; flex-direction: column; gap: 14px; }
	h2 { margin: 0; font-size: 16px; font-weight: 600; overflow-wrap: anywhere; }
	p { margin: 0; }
	.fl { display: flex; flex-direction: column; gap: 6px; min-width: 0; font-size: 12px; color: var(--mu); }
	select, input { min-height: 44px; min-width: 0; box-sizing: border-box; padding: 0 10px; border-radius: 8px; border: 1px solid var(--bd); background: var(--sf); color: var(--tx); font-size: 14px; }
	select { font-family: inherit; }
	.tree { border: 1px solid var(--bd); border-radius: 8px; overflow: hidden auto; max-height: 420px; }
	.top { display: flex; flex-wrap: wrap; align-items: center; gap: 0 6px; min-height: 44px; padding: 0 12px; background: var(--sb); color: var(--tx); font-size: 13px; }
	.top button { min-height: 44px; padding: 0; border: 0; background: transparent; color: var(--ac); font-size: 13px; cursor: pointer; overflow-wrap: anywhere; text-align: left; }
	.top span { overflow-wrap: anywhere; }
	.fold { width: 100%; display: flex; align-items: center; gap: 10px; min-height: 44px; padding: 0 12px; border: 0; border-top: 1px solid var(--bd); background: transparent; color: var(--tx); font: inherit; font-size: 13px; text-align: left; cursor: pointer; }
	.fold:hover:not(:disabled) { background: var(--sb); }
	.fold:disabled { opacity: .45; cursor: not-allowed; }
	.fold svg { flex: none; color: var(--ac); }
	.fold.add { color: var(--ac); }
	.nm { flex: 1; min-width: 0; overflow-wrap: anywhere; }
	.none { padding: 12px; border-top: 1px solid var(--bd); font-size: 13px; }
	.none.bad { background: var(--es); color: var(--er); }
	.new { display: flex; gap: 8px; padding: 8px; border-top: 1px solid var(--bd); }
	.new input { flex: 1; }
	.cap { font-size: 12px; line-height: 1.5; color: var(--mu); }
	.txt { font-size: 13px; line-height: 1.5; overflow-wrap: anywhere; }
	.mu { color: var(--mu); }
	.running { flex-direction: row; align-items: center; flex-wrap: wrap; padding: 10px 14px; }
	.running .bar { flex: 1 1 140px; }
	.running .box { flex-basis: 100%; }
	.bar { height: 8px; border-radius: 4px; background: var(--sb); }
	.bar div { height: 100%; border-radius: inherit; background: var(--ac); }
	.prog { display: flex; flex-wrap: wrap; justify-content: space-between; gap: 4px 12px; font-size: 13px; }
	.box { padding: 12px; border-radius: 8px; font-size: 13px; line-height: 1.5; display: flex; flex-direction: column; gap: 8px; overflow-wrap: anywhere; }
	.box.warn { background: var(--ws); color: var(--wn); }
	.box.err { background: var(--es); color: var(--er); }
	.box.info { background: var(--as); color: var(--at); }
	ul { margin: 0; padding-left: 18px; font-size: 12px; }
	.btns { display: flex; flex-wrap: wrap; gap: 8px; }
	.btns button { flex: 1 1 auto; min-height: 44px; }
	.primary { min-height: 44px; padding: 0 16px; border-radius: 8px; border: 0; background: var(--ac); color: var(--on); font: inherit; font-weight: 600; cursor: pointer; display: inline-flex; align-items: center; justify-content: center; gap: 8px; }
	.primary:disabled, .btn:disabled { opacity: 0.45; cursor: not-allowed; }
	.btns .btn { min-height: 44px; }
</style>
