<script>
	// Docker › Images, Volumes, Networks (Phase 10, owner 2026-12-12;
	// design DockerResources.dc.html). Removing goes through a plan; a
	// volume only one at a time, unused, with its name typed.
	import { api, applyReviewed, changedNote } from './api.js';
	import { bytes } from './format.js';
	import { hidden, poll, SLOW_LIMIT } from './poll.js';

	let { tab, readOnly = false } = $props();
	let loadErr = $state(''), r = $state(null), err = $state(''), plan = $state(null), pending = $state(null), busy = $state(false), typed = $state(''), done = $state('');

	async function load(signal) {
		try { r = await api.dockerResources(signal); loadErr = ''; } catch (e) { loadErr = e.message; }
	}
	$effect(() => poll(load, () => 30000, hidden, SLOW_LIMIT));
	$effect(() => { tab; plan = null; done = ''; err = ''; });

	async function review(q) {
		busy = true; err = ''; done = ''; typed = '';
		try { pending = q; plan = await api.planDockerResource(q); } catch (e) { err = e.message; plan = null; } finally { busy = false; }
	}
	async function apply() {
		busy = true; err = '';
		try {
			const { replanned, gone } = await applyReviewed(api.planDockerResource, api.applyDockerResource, pending, plan, { confirm: typed.trim() });
			if (replanned || gone) { typed = ''; plan = replanned ?? null; err = gone ?? ''; await load(); return; }
			done = plan.lost; plan = null;
			await load();
		} catch (e) { err = e.message; } finally { busy = false; }
	}
	const ago = (t) => {
		const d = (Date.now() - new Date(t)) / 86400000;
		return d < 1 ? 'today' : d < 2 ? 'yesterday' : d < 60 ? `${Math.round(d)} days ago` : d < 730 ? `${Math.round(d / 30)} months ago` : `${Math.round(d / 365)} years ago`;
	};
	const usesText = (us) => us.map((u) => (u.stack ? u.stack + (u.service ? ` · ${u.service}` : '') : u.container) + (u.state !== 'running' ? ` (${u.state})` : '')).join(', ');
	const untagged = $derived((r?.images ?? []).filter((i) => !i.used.length && !i.tags.length));
	const unusedImages = $derived((r?.images ?? []).filter((i) => !i.used.length));
	const unusedNets = $derived((r?.networks ?? []).filter((n) => !n.builtin && !n.used.length));
	const short = (id) => id.replace(/^sha256:/, '').slice(0, 12);
</script>

{#if r?.running}
	<div class="tiles">
		<div class="card tile"><span class="k">Images</span><span class="v">{bytes(r.space.images)}</span><span class="s">{bytes(r.space.images_unused)} unused</span></div>
		<div class="card tile"><span class="k">Volumes</span><span class="v">{bytes(r.space.volumes)}</span><span class="s">{r.space.volumes_unused ? `${bytes(r.space.volumes_unused)} in unused volumes` : 'all in use'}</span></div>
		<div class="card tile"><span class="k">Containers</span><span class="v">{bytes(r.space.containers)}</span><span class="s">their writable layers</span></div>
		<div class="card tile"><span class="k">Build cache</span><span class="v">{bytes(r.space.build_cache)}</span><span class="s">{#if r.space.build_cache > 0}<button class="linkish" disabled={busy || readOnly} onclick={() => review({ action: 'build-cache' })}>Clear it…</button>{:else}empty{/if}</span></div>
	</div>
{/if}
{#if err || loadErr}<p class="note err" role="alert">{err || loadErr}</p>{/if}
{#if done}<p class="note ok" role="status">Removed: {done}</p>{/if}
{#if plan}
	<section class="card plan" class:dangerous={plan.action === 'volume-rm'}>
		<strong>Remove: the plan</strong>
		{#if plan.replanned}<p class="note warn" role="status">{changedNote}</p>{/if}
		<pre class="code mono">{plan.commands.join('\n')}</pre>
		<p class="note {plan.action === 'volume-rm' ? 'err' : 'warn'}">{plan.lost}</p>
		{#each plan.notes as n, i (i)}<p class="small muted" style="margin: 0">{n}</p>{/each}
		{#if plan.action === 'volume-rm'}<label class="typed"><span>Type <span class="mono">{pending.name}</span> to remove it</span><input class="mono" bind:value={typed} autocomplete="off" spellcheck="false" /></label>{/if}
		<div class="row" style="gap: 8px; align-items: center; flex-wrap: wrap">
			<span class="mono small muted" style="flex: 1">{plan.pkr}</span>
			<button class="btn" onclick={() => (plan = null)}>Cancel</button>
			<button class="btn danger" disabled={busy || readOnly || (plan.action === 'volume-rm' && typed.trim() !== pending.name)} onclick={apply}>{busy ? 'Removing…' : 'Remove'}</button>
		</div>
		{#if readOnly}<p class="small muted" style="margin: 0">Read-only mode: switch to managing to remove anything.</p>{/if}
	</section>
{/if}

{#if r && !r.running}
	<p class="note info">Docker isn't running.</p>
{:else if r && tab === 'images'}
	<section class="card list" aria-labelledby="im-h">
		<div class="row hd"><h2 id="im-h">Images</h2><span class="spacer"></span>
			<button class="btn" disabled={busy || readOnly || !untagged.length} onclick={() => review({ action: 'images-untagged' })}>Remove untagged ({untagged.length})…</button>
			<button class="btn" disabled={busy || readOnly || !unusedImages.length} onclick={() => review({ action: 'images-unused' })}>Remove unused ({unusedImages.length})…</button>
		</div>
		<div class="tw"><table>
			<thead><tr><th>Image</th><th>ID</th><th>Size</th><th>Created</th><th>Used by</th><th></th></tr></thead>
			<tbody>{#each r.images as i (i.id)}
				<tr><td class="mono small">{i.tags.join(', ') || '<untagged>'}</td><td class="mono small muted">{short(i.id)}</td><td>{bytes(i.size)}</td><td class="muted">{ago(i.created)}</td>
					<td class:warnc={!i.used.length}>{i.used.length ? usesText(i.used) : 'unused'}</td>
					<td><button class="btn danger sm" disabled={busy || readOnly || i.used.length > 0} onclick={() => review({ action: 'image-rm', id: i.id })}>Remove…</button></td></tr>
			{:else}<tr><td colspan="6" class="muted">No images.</td></tr>{/each}</tbody>
		</table></div>
		<p class="small muted" style="margin: 0">An image a container uses can't be removed. Unused means no container uses it, running or stopped: a stack that's down with no containers pulls its images again at its next start. New versions come with Update stack on the stack's page.</p>
	</section>
{:else if r && tab === 'volumes'}
	<section class="card list" aria-labelledby="vo-h">
		<div class="row hd"><h2 id="vo-h">Volumes</h2></div>
		<div class="tw"><table>
			<thead><tr><th>Volume</th><th>Size</th><th>Where</th><th>Used by</th><th></th></tr></thead>
			<tbody>{#each r.volumes as v (v.name)}
				<tr><td class="mono small">{v.name}</td><td>{v.size >= 0 ? bytes(v.size) : '–'}</td><td class="small muted">{v.where || v.mountpoint}</td>
					<td class:warnc={!v.used.length}>{v.used.length ? usesText(v.used) : 'unused'}</td>
					<td><button class="btn danger sm" disabled={busy || readOnly || v.used.length > 0} onclick={() => review({ action: 'volume-rm', name: v.name })}>Remove…</button></td></tr>
			{:else}<tr><td colspan="5" class="muted">No volumes.</td></tr>{/each}</tbody>
		</table></div>
		<p class="small muted" style="margin: 0">Volumes hold data, so they're removed one at a time, with the name typed, and only when no container or stack uses them. A stack with no containers still needs its volumes at its next start. There's no "remove all unused" here.</p>
	</section>
{:else if r && tab === 'networks'}
	<section class="card list" aria-labelledby="nw-h">
		<div class="row hd"><h2 id="nw-h">Networks</h2><span class="spacer"></span>
			<button class="btn" disabled={busy || readOnly || !unusedNets.length} onclick={() => review({ action: 'networks-unused' })}>Remove unused ({unusedNets.length})…</button>
		</div>
		<div class="tw"><table>
			<thead><tr><th>Network</th><th>Driver</th><th>Subnet</th><th>Containers</th><th></th></tr></thead>
			<tbody>{#each r.networks as n (n.id)}
				<tr><td class="mono small">{n.name}</td><td class="muted">{n.driver}</td><td class="mono small">{n.subnet || '–'}</td>
					<td class:warnc={!n.builtin && !n.used.length} class:errc={!!n.clash}>{n.builtin ? 'Docker’s own' : n.used.length ? usesText(n.used) : 'unused'}{n.clash ? ` · ${n.clash}` : ''}</td>
					<td><button class="btn danger sm" disabled={busy || readOnly || n.builtin || n.used.length > 0} onclick={() => review({ action: 'network-rm', id: n.id })}>Remove…</button></td></tr>
			{/each}</tbody>
		</table></div>
		<p class="small muted" style="margin: 0">Docker's own (bridge, host, none) stay. A stack's network comes back when the stack starts.</p>
	</section>
{/if}

<style>
	.tiles { display: grid; grid-template-columns: repeat(auto-fill, minmax(200px, 1fr)); gap: 12px; }
	.tile { display: flex; flex-direction: column; gap: 4px; }
	.tile .k { font-size: 12px; color: var(--mu); }
	.tile .v { font-size: 22px; font-weight: 700; }
	.tile .s { font-size: 12px; color: var(--t2); }
	.linkish { background: none; border: 0; padding: 0; color: var(--ac); font: inherit; font-size: 12px; cursor: pointer; }
	.linkish:disabled { color: var(--mu); cursor: not-allowed; }
	.list { display: flex; flex-direction: column; gap: 10px; }
	.hd { align-items: center; gap: 8px; flex-wrap: wrap; }
	.hd h2 { margin: 0; }
	.tw { overflow-x: auto; }
	table { width: 100%; border-collapse: collapse; font-size: 13px; }
	th { text-align: left; font-size: 12px; font-weight: 500; color: var(--mu); padding: 8px 10px 8px 0; border-bottom: 1px solid var(--bd); }
	td { padding: 8px 10px 8px 0; border-bottom: 1px solid var(--bd); vertical-align: middle; }
	.warnc { color: var(--wn); }
	.errc { color: var(--er); }
	.sm { min-height: 36px; font-size: 13px; }
	.danger { color: var(--er); }
	.btn:disabled { opacity: 0.45; cursor: not-allowed; }
	.plan { display: flex; flex-direction: column; gap: 8px; }
	.plan.dangerous { border-color: var(--er); }
	.code { margin: 0; padding: 10px 12px; border-radius: 8px; background: var(--code); color: var(--code-tx); font-size: 12px; line-height: 1.6; white-space: pre-wrap; word-break: break-all; }
	.typed { display: flex; flex-direction: column; gap: 6px; font-size: 13px; max-width: 360px; }
	.typed input { min-height: 40px; padding: 0 10px; border-radius: 8px; border: 1px solid var(--bd); background: var(--bg); color: var(--tx); }
	.note { margin: 0; padding: 10px 12px; border-radius: 8px; font-size: 13px; line-height: 1.5; }
	.note.info { background: var(--as); color: var(--at); }
	.note.warn { background: var(--ws); color: var(--wn); }
	.note.err { background: var(--es); color: var(--er); }
	.note.ok { background: var(--os); color: var(--ok); }
</style>
