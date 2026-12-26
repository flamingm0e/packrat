# The Beszel agent

[Beszel](https://beszel.dev) is a small monitoring server: its **hub** keeps the history of all your machines on one page and sends alerts. Each machine runs an **agent** that reports to the hub. Packrat can install and run that agent on the NAS, so you don't need a container for it. The hub itself isn't part of Packrat: run it in Docker, on this NAS or on another machine.

It's under **System › Monitoring › Beszel agent**, or [`pkr beszel`](cli.md#pkr-beszel) in a terminal.

![The Beszel agent, connected](images/system-beszel.png)

## Connect

1. In Beszel, choose **Add system** and give the NAS a name. Beszel shows a **public key** and a **token**. The other fields there (host and port) don't matter: the agent calls the hub, not the other way around.
2. In Packrat, open **System › Beszel agent** and choose **Connect to Beszel…**.
3. Enter the hub's address, the public key and the token. For a hub in Docker on this NAS, the address is `http://localhost:` and the port its stack publishes, usually `8090`.
4. **Review…** shows what Packrat will do. **Connect** starts it as a job: Packrat downloads the agent from Beszel's GitHub releases, checks it against the checksum it carries, and runs it as `packrat-beszel-agent.service`.

A few seconds later the panel says **Connected**, and the NAS is up in Beszel.

![The plan](images/system-beszel-plan.png)

From a terminal, `pkr` asks for the public key and the token:

```console
$ pkr beszel connect --hub http://localhost:8090
```

### Coming from the agent's container

Stop the container first, or the NAS reports twice. Then connect with **the same token** (in Beszel: **Settings › Tokens & Fingerprints**), and the NAS keeps its system and its history. Beszel ties a token to the machine's fingerprint, and Packrat gives its agent the same one the container used.

If the container kept its data in a volume that came from another machine, or was made on another board, the fingerprints differ and the panel says so: delete the system's fingerprint on that same page in Beszel, and the agent connects.

### Coming from an agent on the host

An agent you set up on the NAS yourself, such as with Beszel's install script, keeps working. Packrat finds it, shows which hub it reports to, and offers **Take it over…** (`pkr beszel take-over`). Packrat then runs its own agent in its place, with no privileges and updated with Packrat:

![An agent set up outside Packrat](images/system-beszel-outside.png)

1. It copies the hub's address, the public key, the token and the fingerprint, so the NAS keeps its system and its history in Beszel.
2. If Packrat's agent isn't there yet, it's downloaded as a job, while yours keeps reporting.
3. Your service is stopped and turned off at boot, and so is the timer that updates it. If it didn't end cleanly, its failed state is cleared, so Beszel doesn't report a failed service. Then `packrat-beszel-agent.service` starts. The NAS is away from Beszel for a few seconds.

**What changes in Beszel:** your pools are reported under their names in Packrat, and disk health isn't sent. Containers aren't shown unless you turn on **Show containers in Beszel** (`--containers`), even if your agent showed them. The plan lists the settings of your agent that Packrat's doesn't use, such as `EXTRA_FILESYSTEMS`.

**To go back:** your service, its program and its settings stay where they are. **Remove…** the agent here, then run `systemctl enable --now beszel-agent.service`. If you use its update timer, turn that on again too: `systemctl enable --now beszel-agent-update.timer`.

**When Packrat can't take it over,** it says why:

- The agent has no hub address or no token, because the hub calls it. Copy the system's token from Beszel (**Settings › Tokens & Fingerprints**), stop the service, and connect here.
- The service's name doesn't have *beszel* in it: Packrat doesn't stop services it can't be sure of. Stop it yourself, then connect here.

If a take-over stops halfway, such as when the download fails, your agent goes on, and Packrat offers it again.

If you took an agent over with Packrat v1.11.2 and Beszel reports the old service as failed, clear it once: `systemctl reset-failed beszel-agent.service`.

## What it reports

- CPU, load, memory, network, temperatures and system services, and the system disk.
- **Your pools**, by name, with the space used and free. When you create, import, unlock, rename or remove a pool, Packrat updates the agent's list within a minute or two and restarts it (in managing mode; in [read-only mode](read-only-mode.md) the list stays as it is). A pool whose path has a comma, a quote or two underscores in a row can't be reported, and the panel says so.
- **Containers**, only if you turn on **Show containers in Beszel**.

Disk health isn't sent: Packrat looks after it, under **Storage › Disks**. The agent can't open the disks at all, so it doesn't wake sleeping ones. Waiting system updates aren't sent either: they're under [System updates](updates.md).

### Show containers in Beszel

Off by default. To list containers, the agent needs Docker's socket, and that is as good as root: whoever controls the agent could control the NAS through Docker. Turn it on only if you want that list in Beszel. After you turn it off, Beszel drops the list within about 10 minutes. If turning it off fails, it still shows as on for as long as the agent may have the socket: turn it off again.

## When it isn't connected

The agent keeps trying by itself, every 10 seconds. The panel, and `pkr beszel`, say why it can't connect:

| It says | What to do |
|---|---|
| The agent can't reach the hub | Check that the hub's stack is running, and its address and port |
| The hub refused the token | Copy the token again from **Settings › Tokens & Fingerprints** in Beszel, and enter it with **Change…** |
| The public key is wrong | Copy the key again from **Add system** in Beszel, and enter it with **Change…** |
| The hub takes this NAS for another system | Delete the system's fingerprint in Beszel, or add the NAS as a new system and use its token |
| The agent isn't running | **Restart**, then **Show the log** |

Packrat doesn't send alerts about the agent: Beszel does that itself when a system stops reporting.

## Change, update and remove

- **Change…** moves the NAS to another hub, or enters a new key or token. For the same hub, a field left empty keeps what's saved. For another hub, give both again.
- A newer agent comes with a newer Packrat. The panel then offers **Update…**; the agent never updates itself.
- **Remove…** stops the agent and removes it with its service, key, token and fingerprint. The system and its history stay in Beszel until you delete them there.

## How it runs

The agent connects out to the hub and its own SSH server is off, so **no port is opened** on the NAS. It runs as a user of its own with no privileges, sees the system read-only, and of all the devices gets only `/dev/zfs`, which answers questions about pool sizes. The key and token are in `/etc/packrat/secrets/beszel.env`, readable by root only. The hub's address and the containers switch are in [`beszel.toml`](configuration.md#beszeltoml).

A [settings backup](restore-settings.md) doesn't bring the agent back: connect it again on the new system.

## Not yet supported

- More than one hub at a time.
- Single disks outside a pool: the agent reports pools and the system disk.
