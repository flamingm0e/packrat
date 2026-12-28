<script>
	// A disk's spin-down (Phase 22; design: canvas/disk-spindown/Disk.dc.html):
	// its pool's time, or for a disk in no pool a time of its own.
	import { api } from './api.js';
	import { clock, flag, setting, woken } from './spindown.js';

	// s: the disk in GET /api/v1/spindown; view: all of it.
	let { s, view, readOnly = false, onchange = () => {} } = $props();
	let busy = $state(false), err = $state('');
	const LABEL = { 0: 'Never', 60: '1 hour', 120: '2 hours' };
	const single = $derived(s.can && !s.pool_id);

	async function save(e) {
		busy = true; err = '';
		try { await api.setDiskSpindown(s.name, Number(e.target.value)); } catch (x) { err = x.message; e.target.value = String(s.after_minutes); } finally { busy = false; }
		await onchange();
	}
	const cmd = $derived(!s.can ? `pkr disk show ${s.name}` : single ? `pkr disk spindown ${s.name} --after ${flag(s.after_minutes)}` : `pkr disk spindown ${s.name}`);
	const foot = $derived(
		!s.can ? `It can’t be spun down: ${s.reason}.`
			: s.power === 'asleep' ? 'It isn’t woken just to look. If its readings get close to 7 days old, Packrat wakes it once, in the maintenance window, to read new ones.'
			: s.together?.length > 1 ? `${s.pool}’s disks sleep together, because almost any access needs them all.`
			: 'It stays awake while a job or a self-test uses it.'
	);
</script>

<section aria-labelledby="sd-spin" class="card spin">
	<div class="row"><h2 id="sd-spin" style="flex: 1">Spin-down</h2>{#if s.can && s.pool_id}<a class="small" href="/storage">Change for {s.pool}…</a>{/if}</div>
	{#if single}
		<label>After no use for
			<select value={String(s.after_minutes)} disabled={busy || readOnly || (!!view.other && !s.after_minutes)} onchange={save}>
				{#each view.times as t (t)}<option value={String(t)} disabled={!!view.other && t !== 0}>{LABEL[t] ?? `${t} minutes`}</option>{/each}
			</select>
		</label>
	{/if}
	{#if view.other && s.can}<p class="warnbox">{view.other.name} already spins disks down here. {view.other.what} To let Packrat do it: <span class="mono">{view.other.fix}</span></p>{/if}
	<dl class="facts">
		{#if !s.can}<dt>Setting</dt><dd>Not available</dd>{:else if s.pool_id}<dt>Setting</dt><dd>{s.after_minutes ? `${setting(s.after_minutes)}, for all of ${s.pool}` : 'Never'}</dd>{/if}
		{#if s.power}<dt>Now</dt><dd>{s.power}{s.since ? ` since ${clock(s.since)}` : ''}</dd>{/if}
		{#if s.can && s.power && (s.after_minutes || s.wakes)}<dt>Woken</dt><dd>{s.wakes ? woken(s.wakes) : 'not in the last 24 hours'}</dd>{/if}
	</dl>
	{#if s.note}<p class="warnbox" role="status">{s.note}</p>{/if}
	{#if s.ignored}<p>It took the last command but stayed awake.</p>{/if}
	{#if err}<p class="err" role="alert">{err}</p>{/if}
	<p>{foot}</p>
	<p>From a terminal: <span class="mono cmd">{cmd}</span></p>
</section>

<style>
	.spin { display: flex; flex-direction: column; gap: 12px; }
	label { display: flex; flex-direction: column; gap: 6px; font-size: 13px; font-weight: 600; }
	select { min-height: 44px; padding: 0 12px; border-radius: 8px; border: 1px solid var(--bd); background: var(--sf); color: var(--tx); font: inherit; font-size: 14px; width: 100%; }
	.facts { font-size: 13px; gap: 8px 16px; }
	p { margin: 0; font-size: 13px; line-height: 1.5; color: var(--mu); overflow-wrap: anywhere; }
	p.err { color: var(--er); }
	.cmd { color: var(--tx); }
	.warnbox { padding: 10px 12px; border-radius: 8px; background: var(--ws); color: var(--wn); }
</style>
