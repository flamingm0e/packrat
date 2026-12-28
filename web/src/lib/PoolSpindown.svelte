<script>
	// When a pool's idle disks are spun down (Phase 22; design:
	// canvas/disk-spindown/Main.dc.html).
	import { api } from './api.js';
	import { choice, flag, poolLine, expect } from './spindown.js';

	// p: the pool in GET /api/v1/spindown; times and other: from there too.
	let { p, times, other = null, syncAt = '', readOnly = false, onchange = () => {} } = $props();
	let open = $state(false), pick = $state(0), busy = $state(false), err = $state('');

	function edit() { pick = p.after_minutes; err = ''; open = true; }
	async function save() {
		busy = true; err = '';
		try { await api.setPoolSpindown(p.id, pick); open = false; await onchange(); } catch (e) { err = e.message; } finally { busy = false; }
	}
	// with something else doing it, only Never can be chosen
	const locked = (t) => !!other && t !== 0;
</script>

<section class="spin" aria-label="Spin-down of {p.name}">
	<div class="row line"><strong>Spin-down</strong><span class="muted now">{poolLine(p)}</span>{#if p.can && !open}<button class="btn" onclick={edit}>Change…</button>{/if}</div>
	{#if p.note && !open}<p class="warnbox" role="status">{p.note}</p>{/if}
	{#if other && p.can && (open || p.after_minutes)}
		<div class="warnbox"><strong>{other.name} already spins disks down here</strong>{other.what} Two timers would get in each other’s way, so turn it off first: <span class="mono">{other.fix}</span></div>
	{/if}
	{#if open}
		<div class="times" role="group" aria-label="Spin down after">
			{#each times as t (t)}<button class="time" aria-pressed={pick === t} disabled={locked(t)} onclick={() => (pick = t)}>{choice(t)}</button>{/each}
		</div>
		<p>{p.together
			? 'The whole pool sleeps, or none of it: almost any access needs all of its disks. Packrat never stops it during a job or a self-test, or while it isn’t healthy.'
			: 'Each disk sleeps on its own, parity too, when nothing has read or written it for that long. Packrat never stops one during a job or a self-test, or while the pool isn’t healthy.'}</p>
		<ul>{#each expect(p, syncAt) as e (e)}<li>{e}</li>{/each}</ul>
		<p>Same thing from a terminal: <span class="mono cmd">pkr pool spindown {p.name} --after {flag(pick)}</span></p>
		{#if err}<p class="err" role="alert">{err}</p>{/if}
		{#if readOnly}<p>Read-only mode: switch to managing to change it.</p>{/if}
		<div class="row" style="justify-content: flex-end; gap: 8px">
			<button class="btn" onclick={() => (open = false)}>Cancel</button>
			<button class="btn primary" disabled={busy || readOnly || locked(pick)} onclick={save}>{busy ? 'Saving…' : 'Save'}</button>
		</div>
	{/if}
</section>

<style>
	.spin { flex: 1 1 100%; border-top: 1px solid var(--bd); padding-top: 14px; display: flex; flex-direction: column; gap: 12px; }
	.line { gap: 6px 14px; align-items: center; flex-wrap: wrap; }
	.now { flex: 1 1 220px; font-size: 13px; }
	.times { display: flex; flex-wrap: wrap; gap: 8px; }
	.time { min-height: 44px; padding: 0 14px; border-radius: 8px; font: inherit; font-weight: 500; cursor: pointer; border: 1px solid var(--bd); background: var(--sf); color: var(--tx); }
	.time[aria-pressed='true'] { border-color: var(--ac); background: var(--as); color: var(--at); font-weight: 600; }
	.time:disabled { opacity: 0.45; cursor: not-allowed; }
	p { margin: 0; font-size: 13px; line-height: 1.5; color: var(--mu); overflow-wrap: anywhere; }
	p.warnbox { color: var(--wn); }
	p.err { color: var(--er); }
	.cmd { color: var(--tx); }
	ul { margin: 0; padding-left: 18px; display: flex; flex-direction: column; gap: 6px; font-size: 13px; line-height: 1.5; color: var(--t2); }
	.warnbox { padding: 10px 12px; border-radius: 8px; background: var(--ws); color: var(--wn); font-size: 13px; line-height: 1.5; }
	.warnbox strong { display: block; margin-bottom: 4px; }
	.btn { min-height: 44px; }
</style>
