# Contributing

**Issues are welcome. Pull requests aren't taken for now.** Packrat is developed in a private repository, and each release's source is published here, so there's nowhere for a pull request to be merged. That may change.

## Reporting a bug

Say what you did, what you expected and what happened, and include:

- `pkr version`, and your distribution and its version
- the storage engine involved (ZFS, mdadm, SnapRAID with mergerfs, Btrfs)
- the job's log (`pkr job show ID`) or packratd's (`journalctl -u packratd`), if there's an error

**Read what you paste before you post it.** Logs and plans can hold host names, user names, addresses, disk serial numbers and folder names. Replace what you don't want public.

If data is at risk, stop and don't run repair commands because of an answer in an issue before you understand them.

## Suggesting a feature

Describe what you're trying to do rather than only the button you'd like. [ROADMAP.md](ROADMAP.md) lists what isn't planned.

## Security problems

Don't open an issue: see [SECURITY.md](SECURITY.md).
