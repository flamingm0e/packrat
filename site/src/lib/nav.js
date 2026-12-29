// The guide's sections, in the order the side list shows them. Every page
// in docs/ must be in one: the build stops on a page that isn't, or a
// name here that isn't a page (src/lib/server/content.js).
export const GROUPS = [
	['Start here', 'Install, set up, find your way around.', ['getting-started', 'setup', 'read-only-mode', 'web-ui', 'desktop']],
	['Storage', 'Pools, disks and datasets.', ['create-pool', 'single-disk', 'disks', 'pool-disks', 'spin-down', 'datasets', 'subvolumes', 'import-and-adopt', 'destroy-pool']],
	['Protect your data', 'Snapshots, backups, copies and checks.', ['backups', 'restore-settings', 'sync', 'remotes', 'maintenance', 'jobs']],
	['Share and use files', 'Who can reach what, and how.', ['shares', 'files', 'users']],
	['Apps and monitoring', 'What runs on the box, and how it is doing.', ['apps', 'docker', 'monitor', 'logs', 'beszel', 'notifications', 'systems']],
	['System and reference', 'The box itself, the command line and the files.', ['network', 'updates', 'kernel-guard', 'cli', 'configuration']]
];

// The site's address, in links that leave the page (the canonical link).
export const SITE = 'https://packrat.jmf.tech';
