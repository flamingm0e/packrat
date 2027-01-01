<script>
	// Shut the NAS down (owner, 2026-12-23): asked for on System, in the
	// classic view or a desktop window, and in the desktop's account menu.
	// It names the system, since a window may show a linked one, and stays
	// open to say when the NAS has stopped answering.
	import Modal from '#lib/Modal.svelte';
	import { api } from '#lib/api.js';

	let { open = $bindable(false) } = $props();
	let host = $state(''), phase = $state('ask'), err = $state(''), busy = $state(false);

	$effect(() => {
		if (!open) return;
		phase = 'ask';
		err = '';
		api.authState().then((a) => (host = (a.hostname ?? '').split('.')[0]), () => {});
	});
	const name = $derived(host || 'the NAS');

	async function shutDown() {
		busy = true;
		err = '';
		try { await api.shutdownNAS(); phase = 'going'; } catch (e) { err = e.message; }
		busy = false;
	}
	// Two checks in a row without an answer: packratd has stopped. It then
	// takes the system a little longer to power off.
	$effect(() => {
		if (!open || phase === 'ask') return;
		let missed = 0;
		const t = setInterval(async () => {
			try {
				await api.authState();
				if (phase === 'gone') location.reload(); // on again
				missed = 0;
			} catch { if (++missed >= 2) phase = 'gone'; }
		}, 3000);
		return () => clearInterval(t);
	});
</script>

<Modal bind:open labelledby="sd-h">
	{#if open}
		<div class="dlg">
			{#if phase === 'ask'}
				<h2 id="sd-h">Shut down {name}?</h2>
				<p>Shares disconnect and containers stop. It stays off until you turn it on again: with its power button, a remote console, or Wake-on-LAN if you set that up. Scheduled backups, syncs and scrubs don't run while it's off.</p>
				<p class="small muted">Refused while a scrub, sync, rebuild, backup, file copy or SMART test runs.</p>
				{#if err}<div class="banner err" role="alert">{err}</div>{/if}
				<div class="actions">
					<button class="btn" onclick={() => (open = false)}>Cancel</button>
					<button class="dangerbtn" disabled={busy} onclick={shutDown}>Shut down</button>
				</div>
			{:else}
				<h2 id="sd-h">{phase === 'gone' ? `${name[0].toUpperCase() + name.slice(1)} no longer answers` : `Shutting down ${name}…`}</h2>
				<p role="status">{phase === 'gone' ? 'It may need another minute to turn off: wait for its power light to go out before you unplug it. This page reloads once it is on again.' : 'Services and containers stop first, which can take a few minutes.'}</p>
				<div class="actions"><button class="btn" onclick={() => (open = false)}>Close</button></div>
			{/if}
		</div>
	{/if}
</Modal>

<style>
	.dlg { width: min(460px, calc(100vw - 32px)); box-sizing: border-box; background: var(--popover); color: var(--tx); border: 1px solid var(--bd); border-radius: 14px; padding: 24px; display: flex; flex-direction: column; gap: 14px; box-shadow: var(--dialog-shadow); }
	h2 { font-size: 20px; font-weight: 700; overflow-wrap: anywhere; }
	p { margin: 0; line-height: 1.5; }
	.actions { display: flex; flex-wrap: wrap; justify-content: flex-end; gap: 8px; }
	.btn, .dangerbtn { min-height: 44px; padding: 0 18px; border-radius: 8px; font: inherit; font-weight: 600; cursor: pointer; }
	.btn { border: 1px solid var(--bd); background: var(--sf); color: var(--tx); }
	.dangerbtn { border: 0; background: var(--er); color: var(--on); }
	.dangerbtn:disabled { opacity: 0.6; cursor: default; }
	@media (max-width: 760px) {
		.dlg { width: 100vw; min-height: 100vh; border-radius: 0; justify-content: center; }
	}
</style>
