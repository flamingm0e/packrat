# Security

## Reporting a problem

Please report a vulnerability privately, not in an issue: on GitHub, **Security › Report a vulnerability** in this repository. Say which version, what an attacker needs, and how to reproduce it.

Fixes go into the newest Stable release. Older versions don't get fixes of their own.

## What to know

- packratd runs as root, since it manages disks, mounts and services. Every command it runs and every file it writes goes through an allowlist (`internal/sys`).
- The web UI is meant for your own network or a VPN. If you publish it on the internet, put a sign-in in front of it.
- Releases are signed (ed25519). packratd checks the signature and each file's checksum before it installs an update. The public key is in `internal/release/pubkey.go`, and its fingerprint is on the [download page](https://packrat.jmf.tech/download/).
- `dev/vm/` sets up throwaway virtual machines and test servers. Don't use any of it on a real system.
