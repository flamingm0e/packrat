// Where signing in goes (owner, 2026-12-21). A page someone opened while
// signed out comes first, as /login?next=PATH: only a path on this NAS.
// Then their desktop's start ("desktop"), when the window is wide enough
// for the desktop; else the classic view, or Files for a share user.

// the desktop's own narrow layout starts below this (desktop/+page.svelte)
const DESKTOP_MIN = '(min-width: 761px)';

export function loginHref(path) {
	return path && path !== '/' && !path.startsWith('/login') ? '/login?next=' + encodeURIComponent(path) : '/login';
}

function nextPath(search) {
	const n = new URLSearchParams(search).get('next') ?? '';
	if (!n.startsWith('/') || n.startsWith('//') || n.startsWith('/\\') || n.startsWith('/login') || n.startsWith('/setup')) return '';
	return n;
}

// afterSignIn: role (user: a share user), start, and setup ("wizard" while
// first-run setup isn't finished).
export function afterSignIn({ role, start, setup }) {
	const user = role === 'user';
	if (!user && setup === 'wizard') return '/setup';
	const next = nextPath(location.search);
	if (next && (!user || next.startsWith('/files') || next.startsWith('/desktop'))) return next;
	if (start === 'desktop' && window.matchMedia(DESKTOP_MIN).matches) return '/desktop';
	return user ? '/files' : '/';
}
