# Packrat

A NAS operating layer for homelabs. *Keep everything.*

Packrat looks after every storage engine a homelab actually uses, side by side on one box, and the file services around them:

- **ZFS** pools, **mdadm** software RAID, **SnapRAID + mergerfs** arrays of mixed-size disks, and **Btrfs** (RAID1-family profiles)
- SMB, NFS, SFTP and rsync shares; users and groups
- Scheduled maintenance, snapshots, restic and Borg backups, rsync and rclone sync jobs, notifications
- Docker / Compose apps, network settings with rollback, system updates

It adopts and imports existing arrays without reformatting them. A fresh install starts in read-only mode, and operations such as pool creation and network changes show a plan before applying it. The web UI and the command-line tool, **`pkr`**, use the same API.

Packrat installs from an RPM package on AlmaLinux 10, Rocky Linux 10 and Fedora 45, and from a Debian package on Debian 13.

## Using it

[Download Packrat](https://packrat.jmf.tech/download/) and read the [user guide](https://packrat.jmf.tech/docs/latest/). The guide's source is in [docs/](docs/README.md).

Found a bug, or something the guide doesn't explain? [Open an issue](https://github.com/flamingm0e/packrat/issues). For a security problem, see [SECURITY.md](SECURITY.md) first.

## Building it

You need Go (the version in `go.mod`), Node 22 or later with npm, and make. On Linux:

```sh
make build      # packratd, with the web UI in it, and pkr, into bin/
make ci         # lint, tests, and the application and site builds
make package    # an unsigned .rpm and .deb, into dist/pkg/
```

`make help` lists every target. `make run` starts packratd on `127.0.0.1:8484` without installing it.

**Test storage changes in a virtual machine, never on a computer with data you care about.** `make vm` makes one with libvirt and virtual disks: see [dev/vm/README.md](dev/vm/README.md).

packratd installs only updates signed with the key built into it, so a build of your own offers the official releases as updates. `pkr update set --feed none` turns that off.

## About this repository

Packrat is developed in a private repository. Each Stable release's source is published here as one commit. Issues are welcome; pull requests aren't taken for now. See [CONTRIBUTING.md](CONTRIBUTING.md).

[ARCHITECTURE.md](ARCHITECTURE.md) explains how Packrat is built, and [ROADMAP.md](ROADMAP.md) what's done and what may come.

```
api/        the OpenAPI spec: the contract between packratd, the web UI and pkr
cmd/        packratd (the daemon) and pkr (the CLI)
internal/   Go packages
web/        the SvelteKit web UI, embedded in packratd
site/       the public site
docs/       the user guide
dev/        the dev VM, packaging, release signing, docs screenshots
```

## License

Copyright © 2026 the Packrat authors.

Packrat is free software: you can redistribute it and/or modify it under the terms of the GNU General Public License as published by the Free Software Foundation, either version 3 of the License, or (at your option) any later version. It is distributed in the hope that it will be useful, but WITHOUT ANY WARRANTY; without even the implied warranty of MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See [LICENSE](LICENSE) for the full text.

Packrat includes software by others under their own licenses: `make web` lists them in `third-party-notices.txt`, which ships in the packages (`/usr/share/doc/packrat/`) and in the web UI (System › Packrat).
