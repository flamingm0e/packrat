<script>
	// The text editor in Files (owner, 2027-01-02), on CodeMirror. Loaded by
	// Viewer.svelte only when a text file is opened. Saving is refused when
	// the file isn't the one that was opened anymore; the old content goes to
	// the recycle bin.
	import { onMount } from 'svelte';
	import { basicSetup } from 'codemirror';
	import { Compartment, EditorState } from '@codemirror/state';
	import { EditorView, keymap } from '@codemirror/view';
	import { HighlightStyle, LanguageDescription, syntaxHighlighting } from '@codemirror/language';
	import { languages } from '@codemirror/language-data';
	import { tags as t } from '@lezer/highlight';
	import { filesSave, filesText, filesUpload } from '#lib/api.js';
	import { closeText, copyName, openText, TEXT_MAX } from './workspace.js';

	let { place, dir, snap, writable, bin, onchanged, dirty = $bindable(false), name = $bindable() } = $props();
	let host = $state(), err = $state(''), msg = $state(''), busy = $state(false), ready = $state(false);
	// conflict: someone else saved it meanwhile
	let conflict = $state(false), file = $state.raw({ bom: false, eol: '\n', mixed: false }), lang = $state('');
	let view, etag = '', saved;
	// svelte-ignore state_referenced_locally
	let own = name;
	const full = (n) => (dir ? dir + '/' + n : n);

	// Colors from the theme's own, so every theme has them.
	const look = EditorView.theme({
		'&': { height: '100%', backgroundColor: 'transparent', color: 'var(--tx)', fontSize: '13px' },
		'&.cm-focused': { outline: 'none' },
		'.cm-scroller': { fontFamily: "var(--font-mono), ui-monospace, 'SF Mono', Menlo, Consolas, monospace", lineHeight: '1.55' },
		'.cm-content': { caretColor: 'var(--tx)' },
		'.cm-cursor, .cm-dropCursor': { borderLeftColor: 'var(--tx)' },
		'.cm-gutters': { backgroundColor: 'var(--popover)', color: 'var(--mu)', borderRight: '1px solid var(--bd)' },
		'.cm-activeLine, .cm-activeLineGutter': { backgroundColor: 'var(--sb)' },
		'&.cm-focused > .cm-scroller > .cm-selectionLayer .cm-selectionBackground, .cm-selectionBackground': { backgroundColor: 'var(--as)' },
		'.cm-selectionMatch, .cm-searchMatch': { backgroundColor: 'var(--ws)' },
		'.cm-searchMatch-selected': { backgroundColor: 'var(--as)', outline: '1px solid var(--ac)' },
		'&.cm-focused .cm-matchingBracket': { backgroundColor: 'var(--as)', outline: '1px solid var(--ac)' },
		'.cm-foldPlaceholder': { backgroundColor: 'var(--sb)', border: '1px solid var(--bd)', color: 'var(--mu)' },
		'.cm-panels': { backgroundColor: 'var(--popover)', color: 'var(--tx)' },
		'.cm-panels.cm-panels-top': { borderBottom: '1px solid var(--bd)' },
		'.cm-panels.cm-panels-bottom': { borderTop: '1px solid var(--bd)' },
		'.cm-textfield': { backgroundColor: 'var(--sf)', border: '1px solid var(--bd)', borderRadius: '6px', color: 'var(--tx)', padding: '4px 8px' },
		'.cm-button': { backgroundImage: 'none', backgroundColor: 'var(--sb)', border: '1px solid var(--bd)', borderRadius: '6px', color: 'var(--tx)' },
		'.cm-panel button[name=close]': { color: 'var(--tx)' },
		'.cm-tooltip': { backgroundColor: 'var(--popover)', border: '1px solid var(--bd)', color: 'var(--tx)' },
		'.cm-tooltip-autocomplete ul li[aria-selected]': { backgroundColor: 'var(--as)', color: 'var(--at)' }
	});
	const colors = syntaxHighlighting(HighlightStyle.define([
		{ tag: [t.comment, t.meta, t.processingInstruction], color: 'var(--mu)' },
		{ tag: [t.keyword, t.operatorKeyword, t.modifier, t.tagName, t.heading], color: 'var(--ac)' },
		{ tag: [t.string, t.special(t.string), t.regexp, t.inserted], color: 'var(--ok)' },
		{ tag: [t.number, t.bool, t.null, t.atom, t.escape], color: 'var(--wn)' },
		{ tag: [t.propertyName, t.attributeName, t.definition(t.variableName), t.function(t.variableName), t.link, t.url], color: 'var(--at)' },
		{ tag: [t.invalid, t.deleted], color: 'var(--er)' },
		{ tag: [t.heading, t.strong], fontWeight: '600' },
		{ tag: t.emphasis, fontStyle: 'italic' },
		{ tag: t.link, textDecoration: 'underline' }
	]));

	const syntax = new Compartment();
	async function highlight() {
		const d = LanguageDescription.matchFilename(languages, own) ?? (/\.(conf|cfg|cnf|service|timer|socket|mount|env|desktop|repo)$|^\.env/i.test(own) ? LanguageDescription.matchLanguageName(languages, 'properties') : null);
		if (!d) return;
		try { const s = await d.load(); view?.dispatch({ effects: syntax.reconfigure(s) }); lang = d.name; } catch { /* without colors */ }
	}
	async function open(signal) {
		const r = await filesText({ place, path: full(own), snapshot: snap }, signal);
		file = openText(r.raw); etag = r.etag;
		return file.text;
	}
	const stateOf = (doc) => EditorState.create({ doc, extensions: [
		basicSetup, look, colors, syntax.of([]), EditorState.readOnly.of(!writable),
		EditorView.contentAttributes.of({ 'aria-label': own }),
		keymap.of([{ key: 'Mod-s', preventDefault: true, run: () => { save(); return true; } }]),
		EditorView.updateListener.of((u) => { if (u.docChanged) { dirty = !u.state.doc.eq(saved); msg = ''; } })
	] });

	onMount(() => {
		const stop = new AbortController();
		open(stop.signal).then((doc) => {
			if (stop.signal.aborted) return;
			const state = stateOf(doc);
			saved = state.doc;
			view = new EditorView({ state, parent: host });
			ready = true;
			view.focus();
			highlight();
		}).catch((e) => { if (!stop.signal.aborted) err = e.message; });
		return () => { stop.abort(); view?.destroy(); dirty = false; };
	});

	// What would be written, or null if it's over the limit.
	function written(doc) {
		const text = closeText(doc.toString(), file);
		if (new Blob([text]).size > TEXT_MAX) { err = 'The file would be over 2 MiB, the most that opens here. Nothing was saved.'; return null; }
		return text;
	}
	function done(doc, tag, what) {
		etag = tag; saved = doc; conflict = false; file = { ...file, mixed: false };
		dirty = !view.state.doc.eq(doc); // typed while it was saving
		msg = what;
		onchanged();
	}
	async function save() {
		if (!writable || busy || !dirty || conflict) return;
		const doc = view.state.doc, text = written(doc);
		if (text === null) return;
		busy = true; err = msg = '';
		try { done(doc, (await filesSave(place, full(own), text, etag)).etag, `Saved. The version before is in ${bin}'s recycle bin for 14 days.`); }
		catch (e) { if (e.code === 'changed') conflict = true; err = e.message; }
		busy = false;
	}
	// Beside it, under a free name; the editor goes on with the copy.
	async function saveCopy() {
		const doc = view.state.doc, text = written(doc);
		if (text === null) return;
		busy = true; err = msg = '';
		try {
			for (let n = 1; ; n++) {
				const to = copyName(own, n);
				try {
					const r = await filesUpload(place, full(to), new Blob([text]));
					own = name = to;
					done(doc, r.etag, `Saved as ${to}. You're editing the copy now.`);
					break;
				} catch (e) { if (e.code !== 'exists' || n >= 50) throw e; }
			}
		} catch (e) { err = e.message; }
		busy = false;
	}
	async function reload() {
		busy = true; err = '';
		try {
			const state = stateOf(await open());
			saved = state.doc;
			view.setState(state);
			conflict = dirty = false;
			msg = 'This is the file as it is now.';
			highlight();
		} catch (e) { err = e.message; }
		busy = false;
	}
</script>

<div class="wrap">
	{#if err}
		<div class="strip err" role="alert"><span>{err}{conflict ? '. Your changes are still here.' : ''}</span>
			{#if conflict}<button class="btn" disabled={busy} onclick={saveCopy}>Save mine as a copy</button><button class="btn" disabled={busy} onclick={reload}>Discard mine and reload</button>{/if}</div>
	{/if}
	{#if !ready && !err}<p class="wait">Loading…</p>{/if}
	<div class="ed" bind:this={host}></div>
	{#if ready}
		<div class="strip foot">
			<span role="status">{busy ? 'Saving…' : msg || (!writable ? 'Read-only' : dirty ? 'Changed' : 'No changes')}</span>
			<span class="muted">{[lang, file.mixed ? 'mixed line endings: saving makes them all ' + (file.eol === '\r\n' ? 'CRLF' : file.eol === '\r' ? 'CR' : 'LF') : file.eol === '\r\n' ? 'CRLF' : '', file.bom ? 'UTF-8 with BOM' : 'UTF-8'].filter(Boolean).join(' · ')}</span>
			{#if writable}<button class="primary" title="Ctrl+S" disabled={!dirty || busy || conflict} onclick={save}>Save</button>{/if}
		</div>
	{/if}
</div>

<style>
	.wrap { flex: 1; min-width: 0; display: flex; flex-direction: column; }
	.ed { flex: 1 1 0; min-height: 0; overflow: hidden; }
	.wait { margin: auto; color: var(--t2); }
	.strip { flex: none; display: flex; flex-wrap: wrap; align-items: center; gap: 8px 16px; padding: 8px 16px; font-size: 13px; overflow-wrap: anywhere; }
	.strip span:first-child { flex: 1 1 200px; }
	.err { background: var(--es); color: var(--er); }
	.foot { border-top: 1px solid var(--bd); background: var(--popover); }
	.primary { min-height: 36px; padding: 0 18px; border: 0; border-radius: 8px; background: var(--ac); color: var(--on); font: inherit; font-weight: 600; cursor: pointer; }
	.primary:disabled, .btn:disabled { opacity: .45; cursor: not-allowed; }
</style>
