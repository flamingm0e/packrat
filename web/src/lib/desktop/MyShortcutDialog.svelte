<script>
	// A shortcut of your own (share users, owner 2026-12-14): a name and an
	// address on your desktop only. Overview › Apps is the admins' list for
	// everyone; this one isn't in it. It is kept with their desktop on the NAS.
	import Modal from '../Modal.svelte';

	let { open = $bindable(false), cut = null, onsave = () => {}, ondelete = () => {} } = $props();
	let f = $state({ name: '', url: '' }), err = $state(''), sure = $state(false);

	$effect(() => {
		if (!open) return;
		f = cut ? { name: cut.name, url: cut.url } : { name: '', url: '' };
		err = '';
		sure = false;
	});
	const initials = (n) => (n ?? '').split(/[\s\-_.]+/).filter(Boolean).map((w) => w[0]).join('').slice(0, 2).toUpperCase() || '?';

	function save(e) {
		e.preventDefault();
		let url = f.url.trim();
		if (!/^[a-z][a-z0-9+.-]*:\/\//i.test(url)) url = `https://${url}`;
		try {
			const u = new URL(url);
			if (!['http:', 'https:'].includes(u.protocol)) throw new Error();
		} catch {
			return (err = 'Use a web address, such as https://router.home.lan or 192.168.1.1:8080.');
		}
		onsave({ id: cut?.id ?? `c${Date.now().toString(36)}`, name: f.name.trim(), url });
		open = false;
	}
	function remove() {
		if (!sure) return (sure = true);
		ondelete(cut);
		open = false;
	}
</script>

<Modal bind:open labelledby="msc-h">
	{#if open}
		<form class="dlg" onsubmit={save}>
			<div class="head">
				<span class="prev" aria-hidden="true">{initials(f.name)}<span class="arrow"><svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.6" stroke-linecap="round"><path d="M7 17L17 7M9 7h8v8" /></svg></span></span>
				<div>
					<h2 id="msc-h">{cut ? `Edit shortcut: ${cut.name}` : 'New shortcut'}</h2>
					<p class="small muted">A link on your desktop: a website, your router, another server. Only you see it.</p>
				</div>
			</div>
			<label>Name<!-- svelte-ignore a11y_autofocus --><input bind:value={f.name} required maxlength="60" autofocus /></label>
			<label>Address<input class="mono" bind:value={f.url} required placeholder="https://router.home.lan" /></label>
			{#if err}<div class="banner err" role="alert">{err}</div>{/if}
			<p class="small muted" style="margin: 0">It opens in a new tab. Its icon is its initials.</p>
			<div class="actions">
				{#if cut}<button type="button" class="btn danger" onclick={remove}>{sure ? 'Delete it? Yes, delete' : 'Delete shortcut'}</button><span class="spacer"></span>{/if}
				<button type="button" class="btn" onclick={() => (open = false)}>Cancel</button>
				<button class="primary">{cut ? 'Save' : 'Add shortcut'}</button>
			</div>
		</form>
	{/if}
</Modal>

<style>
	.dlg { width: min(460px, calc(100vw - 32px)); box-sizing: border-box; background: var(--popover); color: var(--tx); border: 1px solid var(--bd); border-radius: 14px; padding: 22px; display: flex; flex-direction: column; gap: 14px; box-shadow: var(--dialog-shadow); }
	.head { display: flex; gap: 14px; align-items: flex-start; }
	.head h2 { font-size: 20px; font-weight: 700; overflow-wrap: anywhere; }
	.head p { margin: 4px 0 0; line-height: 1.45; }
	.prev { position: relative; flex: none; width: 52px; height: 52px; border-radius: 14px; display: grid; place-items: center; background: var(--sf); border: 1px solid var(--bd); font-weight: 700; font-size: 18px; }
	.arrow { position: absolute; right: -4px; bottom: -4px; width: 18px; height: 18px; display: grid; place-items: center; border-radius: 6px; background: var(--popover); border: 1px solid var(--bd); }
	.arrow svg { width: 11px; height: 11px; }
	label { display: flex; flex-direction: column; gap: 6px; font-size: 13px; font-weight: 500; }
	input { min-height: 40px; padding: 0 12px; border-radius: 8px; border: 1px solid var(--bd); background: var(--sf); color: var(--tx); font: inherit; }
	.actions { display: flex; flex-wrap: wrap; justify-content: flex-end; gap: 8px; }
	.spacer { margin-left: auto; }
	.btn { min-height: 40px; padding: 0 16px; border-radius: 8px; border: 1px solid var(--bd); background: var(--sf); color: var(--tx); font: inherit; font-weight: 600; cursor: pointer; }
	.btn.danger { color: var(--er); }
	.primary { min-height: 40px; padding: 0 16px; border-radius: 8px; border: 0; font: inherit; font-weight: 600; background: var(--ac); color: var(--on); cursor: pointer; }
</style>
