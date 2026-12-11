Notes (not published): third post, asked for by Guido on 2026-12-11 after Cockpit and Dockge came
off the NAS and byonas left read-only mode. Covers everything since post 2 (94519e9): alerts, the
system page, network (ports, bonds, WireGuard, OpenVPN, rollback), SMB with accounts and groups,
HTTPS through Let's Encrypt, the first install on the real NAS, byonas's own alert mails. First
person singular, English, about 1700 words.

Screenshots still to take (on the NAS or the VM, no internal addresses or host names in view):
- 03-network.png: System > Network, the port list, ideally with the dialog open on the "Kept as they
  are" list
- 03-rollback.png: the banner that counts down to the rollback after a network change
- 03-smb-accounts.png: Shares > Accounts with a share-only account and a group
- 03-alerts.png: Alerts > Who mails, with byonas itself as a sender
- 03-overview.png: the overview with the board, memory modules and the charts

The link to post 2 guesses its address (byonas-where-byonas-stands): check it once post 2 is published.

---

# Build Your Own NAS: byonas runs my NAS

In the [previous post](https://gsid.nl/en/blog/byonas-where-byonas-stands) byonas could manage storage, disks, apps and NFS shares, and only on a test machine. Today it took over my own NAS. Cockpit and Dockge are gone, and byonas no longer runs read-only. This post covers what it took to get there: alerts, the network, SMB, HTTPS, and the step from a test VM to the machine that holds my data.

## Read-only first

I didn't want to point a brand new panel with root rights at my real pools on day one. So byonasd got a switch: `-read-only`. With it, byonasd answers every question and refuses every change. The pages look the same, but every button that would change something gets a polite refusal, and the automatic snapshot timer does nothing.

```bash
# /etc/default/byonasd
BYONASD_ARGS="-read-only"
```

The check is in one place: a list of actions that only read. Anything not on that list is refused before its handler runs, so a new action is read-only-safe by default, not by remembering to add a check.

That let me look at my NAS through byonas while Cockpit and Dockge still did the work, and it found real things. The network port byonas cared about most was the one it refused to touch, because of a few settings it didn't understand (more on that below). The overview's first version listed every snapshot on the machine to check the schedule, which took most of a minute on a pool with years of them; now it only lists the datasets that have a schedule. None of that was dangerous, but all of it would have been annoying to find with write access.

## Alerts that arrive

A NAS that doesn't tell you when something breaks isn't safe; it's just quiet. Debian already has the programs that notice problems: zed for ZFS events, smartd for disks, mdadm for RAID arrays, and the monthly scrub. They all mail root. What's usually missing is the way out.

byonas sets up msmtp as the system's sendmail, so root's mail goes through your own mail server to your own address, and then checks each sender. Does zed have an address to mail? Is smartd running, and does its config say `-m root`? Is the `mail` command installed that both of them call? Each sender shows up with what it mails, or why it doesn't, plus the command that fixes it. A test button sends a mail the same way the alerts go.

Some problems no Debian program mails about: a pool filling up, automatic snapshots that stopped, a disk that has shown warnings for days. byonasd now mails those itself. Once an hour it reads what the overview reads and sends one mail when an alert opens and one when it is solved. It keeps the open ones in a small state file, so nothing is mailed twice. Two details mattered. A pool at 90% opens an alert, but it only closes below 85%, otherwise a pool hovering around the line mails every hour. And a disk that is asleep doesn't count as healthy: byonas doesn't wake disks to read their SMART data, so an alert for a sleeping disk stays open until the disk can be read again.

## The network, with a way back

Changing the network of a headless machine from a web page on that same machine is the fastest way to lose it. One wrong address and the page that could fix it is gone.

So every network change in byonas comes with a rollback that is armed before anything changes. byonasd writes the new files, keeps the old ones, and starts two transient systemd units: one that applies the change two seconds later, and one that puts the old setup back after two minutes. The page then reconnects at the new address and asks you to confirm. If you can't reach it, because the address is wrong or the gateway is gone, you don't have to do anything. Two minutes later the old setup is back.

![The countdown after a network change: confirm from the new address, or the old setup comes back by itself.](img/03-rollback.png)

The units run outside byonasd, so the rollback also happens if byonasd crashes or is restarted halfway. The same undo timer now protects VPN connections: a WireGuard or OpenVPN tunnel that routes all traffic can cut you off just as well.

Debian has three common ways to set up a network port, and byonas writes all of them: systemd-networkd files, netplan, and ifupdown's /etc/network/interfaces. It also handles bonds in all three. The hard part wasn't writing those files, it was reading them honestly. My own NAS has a networkd file with a few settings byonas doesn't edit:

```ini
[DHCPv4]
ClientIdentifier=mac
UseDNS=no

[IPv6AcceptRA]
UseDNS=no
```

The first version refused to touch the port. That was safe, but useless on the one machine that mattered. Now byonas keeps every setting it doesn't handle exactly where it was, and lists them in the dialog under "Kept as they are". It still refuses files where an unknown setting changes what the port is, such as a bridge or VLAN member, or a route it can't show.

![The network dialog with the settings byonas keeps as they are.](img/03-network.png)

**NetworkManager next to networkd.** Some machines have both, often because a desktop package pulled NetworkManager in. If both set up the same port, you get two default routes and a network that works until it doesn't. byonas now shows such a port as set up twice, with both setups and which default route each one created. One button releases the port from NetworkManager: a small drop-in file that marks the port unmanaged, so the other setup is left on its own.

**VPN clients.** WireGuard was first: paste the config your provider or your other server gives you, and byonas keeps it in /etc/wireguard with a toggle and the undo timer. OpenVPN followed, because many providers still hand out `.ovpn` files: you import the file with its inline certificates, plus the username and password if it asks for them. byonas refuses configs that would run scripts or plugins of their own.

## SMB, Time Machine and accounts

NFS is what Linux and media players speak, but the laptops in my house want SMB. byonas edits /etc/samba/smb.conf the same way it edits /etc/exports: it only touches sections it fully understands, lets testparm check the result, and leaves [global] alone. A share can be for everyone with a Samba password, for a list of accounts, or for a group, and it can act as a Time Machine target with a size limit.

SMB logs in with an account name and a password Samba keeps itself. Until today that meant creating a Linux account over SSH for everyone who needs to open a share. byonas now makes accounts that are for the shares only: no home folder, no shell, no admin rights, just a Samba password and the groups you tick. Those are the only accounts it will ever delete. Accounts that can log in on the machine stay as they are; byonas can give them a Samba password, and that's all. Groups work the same way, so a share for `@family` covers everyone in it.

![Shares > Accounts: an account for the shares only, and the groups shares can be for.](img/03-smb-accounts.png)

## HTTPS with a real certificate

Passkeys need HTTPS and a stable name, and a self-signed certificate makes every browser complain. byonas now gets a Let's Encrypt certificate by itself. Most home NAS machines can't be reached from the internet, so the usual HTTP challenge doesn't work. byonas uses the DNS challenge instead: it puts a TXT record in your domain's DNS through your DNS provider's API (ClouDNS for now), Let's Encrypt checks it, and the record goes away again. The NAS never has to be reachable from outside. byonasd checks every day and renews when the certificate has less than 30 days left.

The page also checks what the name points to on your own network. A certificate for a name that leads somewhere else is useless, and "it works from my phone but not from my laptop" usually means one device uses a different DNS server.

## Smaller things that make it feel finished

The overview now shows the machine itself: the board, the BIOS version, the memory modules per slot, and charts of processor load, memory use and temperature over the last hour or day. Every page keeps itself current, so the page you left open in a tab doesn't lie. Where a page used to say "run `apt install samba`", it now has an Install button. byonasd only installs names from a fixed list, in a systemd unit of its own, and the page follows the job. Your profile page lets you change your name and your login password, after checking the current one through PAM. And the browser tab finally has an icon.

## What went wrong

**A build that failed, and a NAS that didn't notice.** I built the package with a script that skipped the web build. When a change broke the TypeScript compile, the package simply shipped the previous web bundle, and the NAS ran old pages for a while without anyone noticing. Now the package is always built through `make deb`, which builds the web app first and stops when it fails.

**Two connections with the same name.** NetworkManager names new connections "Wired connection 1", "Wired connection 2", and so on, but nothing stops two of them from having the same name. My first rollback restored a connection by name and brought up the wrong port. It now restores by UUID.

**"Connected" that wasn't.** `nmcli` reports a port another program manages as "connected (externally)". My first check treated that as NetworkManager managing the port and flagged ports that were fine. Only "connected" and "connecting" count now.

**A VPN that was active while it failed.** systemd reports an OpenVPN client as active as soon as the process runs, even while the TLS handshake fails every few seconds. byonas now reads OpenVPN's own log since the last restart and only calls a tunnel connected after "Initialization Sequence Completed".

**A form that reformatted files.** The compose form edits the YAML document instead of generating a new one, but the YAML library still re-indented lists and re-flowed long lines whenever it wrote the file. Now the form compares the document before and after, writes nothing if nothing changed, and detects the file's own list indentation. All nine compose files on my NAS round-trip byte for byte.

## Next

byonas is now the only panel on my NAS, which means every rough edge is mine to live with. Next on the list is support for more than Debian. Ubuntu comes first, because it shares the packaging and already uses netplan. The Red Hat family is a bigger step: rpm, NetworkManager only, SELinux, and ZFS outside the kernel. FreeBSD would be a port rather than a new distribution, and comes last, if at all.
