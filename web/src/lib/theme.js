// App themes (design: Appearance › Themes). The look lives in app.css;
// this file only lists the names and remembers the browser's choice.
export const themes = [
	{ id: 'aurora', label: 'Aurora', glows: ['#14B8A6', '#7C3AED'] },
	{ id: 'ocean', label: 'Ocean', glows: ['#06B6D4', '#2563EB'] },
	{ id: 'ember', label: 'Ember', glows: ['#F97316', '#E11D48'] },
	{ id: 'forest', label: 'Forest', glows: ['#10B981', '#0D9488'] },
	{ id: 'midnight', label: 'Midnight', glows: ['#2457D6', '#4338CA'] },
	{ id: 'light', label: 'Light', plain: '#F5F6F8' },
	{ id: 'dark', label: 'Dark', plain: '#0F1216' },
	// Phase 10 (owner, 2026-12-11)
	{ id: 'dusk', label: 'Dusk', glows: ['#EC4899', '#8B5CF6'] },
	{ id: 'sand', label: 'Sand', plain: '#F4EFE6' },
	{ id: 'contrast', label: 'High contrast', short: 'Contrast', plain: '#000000', ring: '#FFD60A' }
];

// The font pairs for everyone (System › Appearance; owner, 2026-12-11).
export const fontPairs = [
	{ id: 'inter', label: 'Inter + JetBrains Mono', sans: 'Inter', mono: "'JetBrains Mono'" },
	{ id: 'plex', label: 'IBM Plex Sans + Mono', sans: "'IBM Plex Sans'", mono: "'IBM Plex Mono'" },
	{ id: 'atkinson', label: 'Atkinson Hyperlegible + JetBrains Mono', sans: "'Atkinson Hyperlegible'", mono: "'JetBrains Mono'", note: 'easiest to read' },
	{ id: 'source', label: 'Source Sans 3 + Source Code Pro', sans: "'Source Sans 3'", mono: "'Source Code Pro'" }
];
const FONTS = 'packrat-fonts';

/** Use the admin's fonts, and remember them for the next first paint. */
export function applyFonts(f) {
	if (!fontPairs.some((x) => x.id === f)) return;
	document.documentElement.dataset.fonts = f;
	try { localStorage.setItem(FONTS, f); } catch { /* private mode */ }
}

const KEY = 'packrat-theme';
const valid = (t) => themes.some((x) => x.id === t);

/** The theme in use right now (set on <html> before first paint). */
export function currentTheme() {
	return document.documentElement.dataset.theme || 'aurora';
}

/** Has this browser picked a theme itself? */
export function hasChoice() {
	return valid(localStorage.getItem(KEY));
}

/** The phone's status bar (and the home-screen app's title bar) takes the
 * theme's background (the --bg token). */
export function syncThemeColor() {
	const bg = getComputedStyle(document.documentElement).getPropertyValue('--bg').trim();
	const meta = document.querySelector('meta[name="theme-color"]');
	if (bg && meta) meta.setAttribute('content', bg);
}

/** Pick a theme for this browser. */
export function setTheme(t) {
	if (!valid(t)) return;
	localStorage.setItem(KEY, t);
	document.documentElement.dataset.theme = t;
	syncThemeColor();
}

/** Apply the admin default, unless this browser chose its own. */
export function applyDefault(t) {
	if (!hasChoice() && valid(t)) document.documentElement.dataset.theme = t;
	syncThemeColor();
}

/** CSS for a small round swatch of a theme. */
export function swatch(t) {
	const th = themes.find((x) => x.id === t) ?? themes[0];
	return th.plain
		? `background:${th.plain}${th.ring ? `;box-shadow:inset 0 0 0 2px ${th.ring}` : ''}`
		: `background:radial-gradient(circle at 30% 30%, ${th.glows[0]}, transparent 60%), radial-gradient(circle at 75% 70%, ${th.glows[1]}, transparent 60%), #07080D`;
}
