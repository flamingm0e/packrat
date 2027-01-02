<script>
	// Users › a user's WebDAV passwords, one per device (Phase 10, owner
	// 2026-12-12; design SharesWebDAV.dc.html). A new one is shown once.
	import { api } from './api.js';

	let { user, readOnly = false, count = $bindable(0) } = $props();
	let list = $state([]), device = $state(''), shown = $state(null), busy = $state(false), err = $state(''), copied = $state(false);

	async function load() {
		const u = user;
		try { const l = await api.davPasswords(u); if (u === user) { list = l; count = l.length; err = ''; } } catch (e) { if (u === user) err = e.message; }
	}
	// another user: nothing of the one before stays, and an answer that
	// comes late for them isn't shown
	$effect(() => { user; list = []; shown = null; device = ''; err = ''; busy = false; load(); });

	async function add() {
		const u = user;
		busy = true; err = '';
		try {
			const r = await api.addDavPassword(u, device.trim().toLowerCase());
			if (u !== user) return;
			shown = r; device = '';
			await load();
		} catch (e) { if (u === user) err = e.message; } finally { if (u === user) busy = false; }
	}
	async function remove(name) {
		const u = user;
		busy = true; err = '';
		try { const l = await api.removeDavPassword(u, name); if (u === user) { list = l; count = l.length; if (shown?.name === name) shown = null; } } catch (e) { if (u === user) err = e.message; } finally { if (u === user) busy = false; }
	}
	async function copy() {
		try { await navigator.clipboard.writeText(shown.password); copied = true; setTimeout(() => (copied = false), 2000); } catch { /* select it */ }
	}
	const ago = (t) => {
		if (!t) return 'never used';
		const s = (Date.now() - new Date(t)) / 1000;
		return 'last used ' + (s < 120 ? 'just now' : s < 3600 ? `${Math.round(s / 60)} min ago` : s < 86400 ? `${Math.round(s / 3600)} h ago` : new Date(t).toLocaleDateString());
	};
</script>

<section aria-labelledby="ud-dav-h">
	<h3 id="ud-dav-h" style="margin: 0 0 8px">WebDAV passwords</h3>
	{#if err}<p class="note err" role="alert">{err}</p>{/if}
	{#each list as p (p.name)}
		<div class="pw">
			<span class="col" style="flex: 1; min-width: 0"><strong class="mono">{p.name}</strong><span class="small muted">made {p.added} · {ago(p.last_used)}</span></span>
			<button class="btn danger" disabled={readOnly || busy} aria-label="Remove the WebDAV password {p.name}" onclick={() => remove(p.name)}>Remove</button>
		</div>
	{:else}
		<p class="small muted" style="margin: 0 0 8px">No WebDAV passwords. Make one per device that opens shares over WebDAV.</p>
	{/each}
	<div class="add">
		<input class="mono" placeholder="Device, like {user}-phone" bind:value={device} disabled={readOnly} aria-label="Device name" onkeydown={(e) => e.key === 'Enter' && device.trim() && add()} />
		<button class="primary" disabled={readOnly || busy || !device.trim()} onclick={add}>Make a password</button>
	</div>
	{#if shown}
		<div class="shown" role="status">
			<div style="font-weight: 600; color: var(--at)">{shown.name}'s password, shown this once</div>
			<div class="mono pwtext">{shown.password}</div>
			<div class="small" style="color: var(--t2); line-height: 1.5">Sign in as <span class="mono">{user}</span> with it in the device's file app. Packrat keeps only a hash of it; remove it here if the device is lost.</div>
			<div class="row" style="gap: 8px"><button class="btn" onclick={copy}>{copied ? 'Copied' : 'Copy'}</button><button class="btn" onclick={() => (shown = null)}>Done</button></div>
		</div>
	{/if}
	<p class="mono small muted" style="margin: 8px 0 0">pkr user webdav add {user} DEVICE</p>
</section>

<style>
	.pw { display: flex; align-items: center; gap: 12px; padding: 10px 0; border-top: 1px solid var(--bd); }
	.col { display: flex; flex-direction: column; gap: 2px; }
	.add { display: flex; gap: 8px; margin-top: 8px; }
	.add input { flex: 1; min-width: 0; min-height: 44px; padding: 0 12px; border-radius: 8px; border: 1px solid var(--bd); background: var(--bg); color: var(--tx); font-size: 13px; }
	.primary { min-height: 44px; padding: 0 16px; border-radius: 8px; border: 0; background: var(--ac); color: var(--on); font: inherit; font-weight: 600; cursor: pointer; }
	.primary:disabled, .btn:disabled { opacity: 0.55; cursor: not-allowed; }
	.danger { color: var(--er); }
	.shown { display: flex; flex-direction: column; gap: 8px; margin-top: 10px; padding: 14px; border-radius: 10px; border: 1px solid var(--ac); background: var(--as); }
	.pwtext { font-size: 18px; letter-spacing: 0.04em; padding: 8px 12px; border-radius: 8px; background: var(--sf); user-select: all; }
	.note { margin: 0 0 8px; padding: 10px 12px; border-radius: 8px; font-size: 13px; }
	.note.err { background: var(--es); color: var(--er); }
</style>
