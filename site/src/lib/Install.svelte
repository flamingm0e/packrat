<script>
	// The install commands, one tab per system, with a copy button.
	let { systems } = $props();
	let at = $state(0);
	let copied = $state('');
	const sys = $derived(systems[at]);

	async function copy() {
		try {
			await navigator.clipboard.writeText(sys.lines.join('\n'));
			copied = 'Copied';
		} catch {
			copied = "Couldn't copy";
		}
		setTimeout(() => (copied = ''), 1600);
	}
	function key(e, i) {
		const n = systems.length;
		if (e.key === 'ArrowRight' || e.key === 'ArrowLeft') {
			at = (i + (e.key === 'ArrowRight' ? 1 : n - 1)) % n;
			e.currentTarget.parentElement.children[at].focus();
		}
	}
</script>

{#if sys}
	<div class="box">
		<div class="tabs" role="tablist" aria-label="Your system">
			{#each systems as s, i (s.name)}
				<button role="tab" aria-selected={i === at} tabindex={i === at ? 0 : -1} onclick={() => (at = i)} onkeydown={(e) => key(e, i)}>{s.name}</button>
			{/each}
		</div>
		<div class="cmd" role="tabpanel" aria-label={sys.name}>
			<pre>{#each sys.lines as l}<span class="p">$ </span>{l}{'\n'}{/each}</pre>
			<button class="copy" onclick={copy} aria-label="Copy the commands">{copied || 'Copy'}</button>
		</div>
	</div>
{/if}

<style>
	.box { border-radius: 12px; border: 1px solid var(--bd); background: var(--code); }
	.tabs { display: flex; flex-wrap: wrap; gap: 4px; padding: 8px 8px 0; }
	.tabs button { min-height: 36px; padding: 0 12px; border-radius: 8px; border: none; background: transparent; color: var(--code-mu); font-size: 13px; }
	.tabs button[aria-selected='true'] { background: var(--code-tab); color: var(--code-tab-tx); font-weight: 600; }
	.cmd { display: flex; align-items: flex-start; gap: 12px; padding: 12px 10px 12px 16px; }
	pre { flex: 1; min-width: 0; margin: 0; overflow-x: auto; font-size: 13.5px; line-height: 1.7; color: var(--code-tx); }
	.p { color: var(--code-mu); user-select: none; }
	.copy { flex: none; min-height: 36px; padding: 0 12px; border-radius: 8px; border: 1px solid var(--code-bd); background: transparent; color: var(--code-tx); font-size: 13px; }
</style>
