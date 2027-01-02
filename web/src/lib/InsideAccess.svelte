<script>
	// Shares: what was in a share's folder before keeps its own permissions.
	// This checks who is refused inside, and after a review adds the share's
	// access there, as a job (owner, 2027-01-02). Also takes the last one back.
	import { api } from './api.js';
	import { watchJob } from './watchJob.js';

	let { name, readOnly = false, dirty = false } = $props();
	let plan = $state(null), undo = $state(false), checking = $state(false), starting = $state(false), error = $state(''), jobId = $state(0), job = $state(null);
	let stop = null;

	const ready = $derived(plan && !plan.problem && (plan.undo || plan.found.change_folders + plan.found.change_files > 0));
	const going = $derived(job && (job.state === 'waiting' || job.state === 'running'));
	$effect(() => { if (jobId) return watchJob(jobId, api.job, (j) => (job = j)); });
	$effect(() => () => stop?.abort()); // leaving ends the check

	async function look(u) {
		stop?.abort();
		const mine = (stop = new AbortController());
		undo = u; checking = true; error = ''; plan = null; job = null; jobId = 0;
		try { const p = await api.planInside({ name, undo: u }, mine.signal); if (stop === mine) plan = p; }
		catch (e) { if (stop === mine) error = e.message; }
		if (stop === mine) checking = false;
	}
	function close() { stop?.abort(); stop = null; checking = false; plan = null; error = ''; job = null; jobId = 0; }
	async function start() {
		starting = true; error = '';
		try {
			const j = await api.applyInside({ name, undo, revision: plan.revision, of: plan.found ? plan.found.folders + plan.found.files : 0 });
			job = j; jobId = j.id; plan = null;
		} catch (e) { error = e.message; }
		starting = false;
	}
</script>

<div class="inside">
	{#if !plan && !checking}
		<div class="row" style="gap: 12px">
			<span class="small muted" style="flex: 1">What was in the folder before it was shared keeps its own permissions, and may refuse users the share lets in.</span>
			<button class="btn" disabled={dirty || going} title={dirty ? 'Save or cancel your changes first' : undefined} onclick={() => look(false)}>Apply to everything inside…</button>
		</div>
	{/if}
	{#if checking}
		<div class="row" style="gap: 12px" role="status"><span class="small" style="flex: 1">Checking every folder in {name}. This can take a few minutes in a large share; nothing is changed.</span><button class="btn" onclick={close}>Stop</button></div>
	{/if}
	{#if error}<p class="note err" role="alert">{error}</p>{/if}
	{#if plan}
		<h4>{undo ? 'Undo the last change inside?' : 'Apply to everything inside'}</h4>
		{#if plan.problem}<p class="note warn">{plan.problem}</p>{/if}
		{#if plan.summary.length}<ul>{#each plan.summary as s, i (i)}<li>{s}</li>{/each}</ul>{/if}
		{#if ready}
			{#each plan.warnings ?? [] as w, i (i)}<p class="note warn">{w}</p>{/each}
			{#each plan.notes ?? [] as w, i (i)}<p class="note info">{w}</p>{/each}
			<div>
				<div class="small muted" style="margin-bottom: 6px">What Packrat will run</div>
				<pre class="mono code">{#if !undo}# folders get  {plan.folders}  (and new files in them)
# files get    {plan.files}
{/if}{plan.commands.join('\n')}</pre>
			</div>
		{/if}
		<div class="mono small muted">Same thing from a terminal: <span style="color: var(--tx)">{plan.pkr}</span></div>
		<div class="row" style="gap: 8px">
			<button class="btn" onclick={close}>{ready ? 'Cancel' : 'Close'}</button>
			{#if !undo && plan.undo_at}<button class="btn" onclick={() => look(true)}>Undo the last one…</button>{/if}
			{#if ready}<button class="primary" disabled={readOnly || dirty || starting} title={readOnly ? 'Read-only mode' : undefined} onclick={start}>{starting ? 'Starting…' : undo ? 'Put the permissions back' : 'Apply to everything inside'}</button>{/if}
		</div>
	{/if}
	{#if job}
		<div class="note {job.state === 'failed' ? 'err' : 'info'}" role="status">
			<strong>{going ? (job.state === 'waiting' ? 'Waiting to start' : 'Working') : job.state === 'done' ? 'Done.' : job.result}</strong>
			{#if going && job.progress > 0}&nbsp;{Math.round(job.progress)}%{/if}
			&nbsp;<a href="/jobs?job={job.id}">Job {job.id}</a>
		</div>
	{/if}
</div>

<style>
	.inside { display: flex; flex-direction: column; gap: 12px; margin-top: 8px; padding-top: 12px; border-top: 1px solid var(--bd); }
	h4 { margin: 0; font-size: 14px; font-weight: 600; }
	ul { margin: 0; padding-left: 18px; font-size: 13px; line-height: 1.5; overflow-wrap: anywhere; }
	.note { margin: 0; padding: 10px 12px; border-radius: 8px; font-size: 13px; line-height: 1.45; }
	.note.warn { background: var(--ws); color: var(--wn); }
	.note.info { background: var(--as); color: var(--at); }
	.note.err { background: var(--es); color: var(--er); }
	.code { margin: 0; padding: 12px 14px; border-radius: 8px; background: var(--code); color: var(--code-tx); font-size: 12px; line-height: 1.6; overflow-x: auto; white-space: pre-wrap; word-break: break-word; }
	.primary { min-height: 40px; padding: 0 16px; border-radius: 8px; border: 0; background: var(--ac); color: var(--on); font: inherit; font-weight: 600; cursor: pointer; }
	.primary:disabled, .btn:disabled { opacity: 0.5; cursor: not-allowed; }
</style>
