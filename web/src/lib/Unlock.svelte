<script>
	// Unlock a ZFS pool's locked encrypted datasets: zfs load-key (key file,
	// or the passphrase typed here, sent on stdin and never stored), then
	// zfs mount -R. Same as `pkr pool unlock <pool>`.
	import { api } from '#lib/api.js';

	let { pool, ondone = () => {} } = $props();
	let keys = $state({}), busy = $state(false), result = $state(null), readOnly = $state(false);
	$effect(() => { api.authState().then((a) => { readOnly = a.mode === 'read-only'; }).catch(() => {}); });
	$effect(() => {
		const on = (e) => { readOnly = e.detail === 'read-only'; };
		window.addEventListener('packrat:mode', on);
		return () => window.removeEventListener('packrat:mode', on);
	});


	const ds = (name) => pool.datasets?.find((d) => d.name === name) ?? {};
	const fileKey = (name) => (ds(name).key_location ?? '').startsWith('file://');
	const ready = $derived(pool.locked.every((n) => fileKey(n) || keys[n]));

	async function unlock() {
		busy = true; result = null;
		try {
			const req = { action: 'unlock', pool: pool.name, keys: $state.snapshot(keys) };
			const pl = await api.planImport(req); // apply exactly this plan
			result = await api.applyImport({ ...req, revision: pl.revision });
			if (result.ok) { keys = {}; ondone(); }
		} catch (e) {
			result = { ok: false, log: [], error: e.message };
		}
		busy = false;
	}
</script>

<form class="unlock" onsubmit={(e) => { e.preventDefault(); unlock(); }}>
	<div class="row" style="gap: 8px">
		<svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" aria-hidden="true"><rect x="5" y="11" width="14" height="10" rx="2" /><path d="M8 11V7a4 4 0 0 1 8 0v4" /></svg>
		<strong style="font-size: 13px">{pool.locked.length} encrypted {pool.locked.length === 1 ? 'dataset is' : 'datasets are'} locked</strong>
	</div>
	{#each pool.locked as n (n)}
		<label>
			<span class="mono">{n}</span>
			{#if fileKey(n)}
				<span class="small muted">Key file {ds(n).key_location.replace('file://', '')}</span>
			{:else}
				<input type="password" autocomplete="off" placeholder="Passphrase" bind:value={keys[n]} aria-label="Passphrase for {n}" />
			{/if}
		</label>
	{/each}
	<p class="small muted" style="margin: 0">Runs <span class="mono">zfs load-key</span> and <span class="mono">zfs mount -R</span>. Passphrases go straight to zfs and are never stored. They stay loaded until the pool is exported or the system restarts.</p>
	{#if readOnly}<p class="small" style="margin: 0; color: var(--at)">Read-only mode: switch to managing to unlock.</p>{/if}
	{#if result}
		<div role="status" class="small">
			<strong style="color: {result.ok ? 'var(--ok)' : 'var(--er)'}">{result.ok ? 'Unlocked.' : result.error ?? 'Not unlocked. A wrong passphrase leaves the dataset locked.'}</strong>
			{#each result.log as l, i (i)}<div class="mono"><span style="color: {l.error ? 'var(--er)' : 'var(--ok)'}">{l.error ? '✗' : '✓'}</span> {l.op}{#if l.error}<div style="color: var(--er); margin-left: 16px">{l.output || l.error}</div>{/if}</div>{/each}
		</div>
	{/if}
	<div><button class="primary" type="submit" disabled={readOnly || busy || !ready}>{busy ? 'Unlocking…' : 'Unlock'}</button></div>
</form>

<style>
	.unlock { display: flex; flex-direction: column; gap: 10px; padding: 14px; border-radius: 10px; border: 1px solid var(--bd); background: var(--sb); }
	label { display: flex; flex-direction: column; gap: 6px; font-size: 13px; }
	input { min-height: 40px; box-sizing: border-box; padding: 0 10px; border-radius: 8px; border: 1px solid var(--bd); background: var(--sf); color: var(--tx); font: inherit; }
	.primary { min-height: 40px; padding: 0 16px; border-radius: 8px; border: 0; font: inherit; font-weight: 600; background: var(--ac); color: var(--on); cursor: pointer; }
	.primary:disabled { opacity: 0.5; cursor: not-allowed; }
</style>
