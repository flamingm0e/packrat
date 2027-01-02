<script>
	const id = $props.id();
	// The recycle bin in Files (owner, 2026-12-19): what each delete put in a
	// share's recycle bins (its own, and each inner dataset's), to restore or
	// delete for good before Packrat empties it after 14 days. A share user
	// sees their own deletes; an admin everyone's.
	import { api } from '#lib/api.js';
	import Modal from '#lib/Modal.svelte';

	let { place, admin = false, readOnly = false, snapshots = false, onclose, onrestored } = $props();

	let bin = $state(null), err = $state(''), actErr = $state(''), busy = $state(''), msg = $state(null), who = $state('');
	let confirm = $state(null), cOpen = $state(false);
	$effect(() => { cOpen = !!confirm; });
	$effect(() => { if (!cOpen) confirm = null; });

	export const reload = () => load();
	let seq = 0;
	async function load() {
		const p = place.id, n = ++seq;
		try { const r = await api.filesBin(p); if (n === seq) { bin = r; err = ''; } }
		catch (e) { if (n === seq) { bin = { deletes: [], days: 14 }; err = e.message; } }
	}
	$effect(() => { place.id; bin = null; msg = null; who = ''; actErr = ''; load(); });

	const users = $derived([...new Set((bin?.deletes ?? []).map((d) => d.user))].sort());
	const shown = $derived((bin?.deletes ?? []).filter((d) => !who || d.user === who));
	const userLabel = (u) => (u.startsWith('admin-') ? `${u.slice(6)} (admin)` : u);
	const when = (t) => new Date(t).toLocaleString(undefined, { month: 'short', day: 'numeric', year: 'numeric', hour: '2-digit', minute: '2-digit' });
	function emptiedIn(t) {
		const h = (new Date(t) - Date.now()) / 36e5;
		if (h < 24) return 'Emptied within a day';
		const d = Math.floor(h / 24) + 1;
		return `Emptied in ${d} days`;
	}
	const count = (d) => d.items.length + (d.more ?? 0);
	const what = (d) => (count(d) === 1 ? d.items[0] : `${count(d)} items`);

	async function run(label, fn) {
		busy = label; actErr = ''; msg = null;
		try { await fn(); } catch (e) { actErr = e.message; } // the load after it clears err (#496)
		busy = '';
		confirm = null;
		await load();
	}
	const restore = (d) => run(d.id, async () => {
		const r = await api.filesBinRestore(place.id, [d.id]);
		msg = { kind: r.left?.length ? 'warn' : 'ok', text: `Restored ${r.done} ${r.done === 1 ? 'item' : 'items'} to where ${r.done === 1 ? 'it was' : 'they were'}.`, left: r.left ?? [] };
		onrestored?.();
	});
	const remove = (d) => run(d.id, async () => {
		await api.filesBinDelete(place.id, [d.id]);
		msg = { kind: 'ok', text: `Deleted ${what(d)} for good.`, left: [] };
	});
	const empty = () => run('empty', async () => {
		const r = await api.filesBinEmpty(place.id, who);
		msg = { kind: 'ok', text: `Emptied: ${r.done} ${r.done === 1 ? 'delete' : 'deletes'} removed for good.`, left: [] };
	});
	const shq = (v) => (/^[A-Za-z0-9_\/.:@%+=,-]+$/.test(v) ? v : `'${v.replaceAll("'", `'\\''`)}'`);
	const pkr = $derived(`pkr files bin ${shq(place.id)}${who ? ' --user ' + shq(who) : ''}`);
</script>

<section class="card bin" aria-labelledby="{id}-bin-h">
	<div class="row top">
		<div class="col">
			<h2 id="{id}-bin-h">Recycle bin</h2>
			<span class="small muted">{place.name} · deleted items stay {bin?.days ?? 14} days, then Packrat deletes them for good{admin ? ' · as an admin you see everyone’s' : ' · you see what you deleted'}</span>
		</div>
		<span style="margin-left: auto"></span>
		{#if admin && users.length > 1}
			<label class="small muted row" style="gap: 8px">Deleted by
				<select bind:value={who}><option value="">Everyone</option>{#each users as u (u)}<option value={u}>{userLabel(u)}</option>{/each}</select>
			</label>
		{/if}
		<button class="btn danger" disabled={readOnly || !shown.length || !!busy} onclick={() => (confirm = { kind: 'empty' })}>Empty recycle bin</button>
		<button class="btn" onclick={onclose}>Back to files</button>
	</div>
	{#if actErr || err}<p class="note err" role="alert">{actErr || err}</p>{/if}
	{#if msg}
		<div class="note {msg.kind}" role="status">
			{msg.text}
			{#if msg.left.length}<div>Left in the bin, as something has their place now (rename it, then restore again):</div><ul class="mono small">{#each msg.left.slice(0, 8) as l (l)}<li>{l}</li>{/each}{#if msg.left.length > 8}<li>… and {msg.left.length - 8} more</li>{/if}</ul>{/if}
		</div>
	{/if}
	{#if !bin}
		<p class="muted empty">Loading…</p>
	{:else if !shown.length}
		<p class="muted empty">{err ? '' : 'The recycle bin is empty.'}</p>
	{:else}
		<ul class="list">
			{#each shown as d (d.id)}
				<li class="row item">
					<svg width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M4 7h16M9 7V4h6v3M6 7l1 13h10l1-13" /></svg>
					<div class="col grow">
						<span class="mono wrap">{what(d)}</span>
						{#if count(d) > 1}<span class="mono tiny muted wrap">{d.items.slice(0, 4).join(', ')}{count(d) > 4 ? `, … ${count(d) - 4} more` : ''}</span>{/if}
						<span class="small muted">Deleted {when(d.deleted)}{admin ? ` by ${userLabel(d.user)}` : ''}{d.dataset ? ` · in the bin of ${d.dataset}` : ''} · {emptiedIn(d.expires)}</span>
					</div>
					<div class="row acts">
						<button class="btn" disabled={readOnly || !!busy} onclick={() => restore(d)}>{busy === d.id ? 'Restoring…' : 'Restore'}</button>
						<button class="btn danger" disabled={readOnly || !!busy} onclick={() => (confirm = { kind: 'one', d })}>Delete for good</button>
					</div>
				</li>
			{/each}
		</ul>
	{/if}
	<div class="mono pkr">$ {pkr}</div>
</section>

<Modal bind:open={cOpen} labelledby="{id}-bin-c">
	<div class="card dlg">
		{#if confirm?.kind === 'one'}
			<h2 id="{id}-bin-c">Delete {what(confirm.d)} for good?</h2>
			<ul class="small">{#each confirm.d.items.slice(0, 8) as n (n)}<li class="mono">{n}</li>{/each}{#if count(confirm.d) > 8}<li>… and {count(confirm.d) - 8} more</li>{/if}</ul>
		{:else if confirm?.kind === 'empty'}
			<h2 id="{id}-bin-c">Empty {who ? `${userLabel(who)}’s part of ` : ''}{place.name}’s recycle bin?</h2>
			<p class="small" style="margin: 0">{shown.length} {shown.length === 1 ? 'delete' : 'deletes'}, {shown.reduce((a, d) => a + count(d), 0)} items{admin && !who && users.length > 1 ? `, by ${users.length} people` : ''}.</p>
		{/if}
		<p class="small muted" style="margin: 0">This can’t be undone.{snapshots ? ' Snapshots taken before the delete still hold them until those snapshots are removed, so the space comes back only then.' : ''}</p>
		{#if err}<p class="note err">{err}</p>{/if}
		<div class="row" style="gap: 8px"><button class="btn grow" onclick={() => (confirm = null)}>Keep {confirm?.kind === 'empty' ? 'them' : 'it'}</button><button class="primary grow danger-fill" disabled={!!busy} onclick={() => (confirm?.kind === 'empty' ? empty() : remove(confirm.d))}>{busy ? 'Deleting…' : confirm?.kind === 'empty' ? 'Empty recycle bin' : 'Delete for good'}</button></div>
	</div>
</Modal>

<style>
	.bin { padding: 16px; display: flex; flex-direction: column; gap: 14px; flex: 1 1 100%; min-width: 0; }
	.top { flex-wrap: wrap; gap: 10px; }
	h2 { margin: 0; font-size: 16px; font-weight: 600; }
	.col { display: flex; flex-direction: column; gap: 2px; min-width: 0; }
	.grow { flex: 1 1 auto; }
	.list { list-style: none; margin: 0; padding: 0; border-top: 1px solid var(--bd); }
	.item { gap: 12px; padding: 12px 4px; border-bottom: 1px solid var(--bd); flex-wrap: wrap; }
	.item > svg { flex: none; color: var(--mu); }
	.acts { gap: 8px; flex-wrap: wrap; }
	.wrap { overflow-wrap: anywhere; }
	.tiny { font-size: 12px; }
	.empty { padding: 32px 12px; text-align: center; margin: 0; }
	select { min-height: 36px; padding: 0 8px; border-radius: 8px; border: 1px solid var(--bd); background: var(--sf); color: var(--tx); font: inherit; font-size: 13px; }
	.btn:disabled, .primary:disabled { opacity: 0.45; cursor: not-allowed; }
	.danger { color: var(--er); }
	.primary { min-height: 40px; padding: 0 16px; border-radius: 8px; border: 0; background: var(--ac); color: var(--on); font: inherit; font-weight: 600; cursor: pointer; display: inline-flex; align-items: center; justify-content: center; }
	.danger-fill { background: var(--er); color: var(--on-er); }
	.note { margin: 0; padding: 10px 12px; border-radius: 8px; font-size: 13px; line-height: 1.45; }
	.note.err { background: var(--es); color: var(--er); }
	.note.ok { background: var(--os); color: var(--ok); }
	.note.warn { background: var(--ws); color: var(--wn); }
	.note ul { margin: 4px 0 0; padding-left: 18px; }
	.pkr { padding: 10px 12px; border-radius: 8px; background: var(--sb); color: var(--t2); font-size: 12px; overflow-wrap: anywhere; }
	.dlg { width: min(460px, calc(100vw - 32px)); display: flex; flex-direction: column; gap: 14px; padding: 20px; }
	.dlg h2 { font-size: 17px; overflow-wrap: anywhere; }
	.dlg ul { margin: 0; padding-left: 18px; line-height: 1.6; }
</style>
