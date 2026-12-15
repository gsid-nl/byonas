Notes (not published): interim post, asked for by Guido on 2026-12-11 after the NFS shares step
(commit 8972b07). Covers everything up to there: skeleton, login, storage, disks, apps, shares. The
topic posts in the series outline can still go deeper on each part. First person singular,
English. About 1500 words.

Screenshots retaken on 2026-12-15 in the new style (Tailwind + shadcn-vue): light on the left, dark on the right, in one image.

---

# Build Your Own NAS: the first steps

In the [first post](https://gsid.nl/en/blog/byonas-a-control-panel-for-plain-debian) I described what byonas should become: a control panel for a NAS on plain Debian 13 that answers one question first, "is my data safe?", and leaves the machine a normal Debian system. Since then most of it has been built. This post is the interim report: what works, the one rule that shaped almost every screen, and the things that went wrong on the way.

## What works now

**The overview** is the first screen: pool health, disk health, the last scrub, capacity and anything that needs attention. It works without ZFS too. A machine with mdadm arrays or plain filesystems gets the same overview, read-only.

![The overview on the virtual machine I test in, so the disks are small and the pools have dull names. The warning is real: one of the test apps is made to crash.](img/02-overview.png)

**Logging in** uses your Linux account. byonas-web never sees the password file: it hands the password to byonasd, which checks it through PAM, so account locks and expiry work as they do for any login. After a password login you can add passkeys, and every passkey login asks byonasd again whether the account may still log in. Lock the account, or take it out of the admin group, and its passkeys stop working too. Sessions survive a restart of the web process; what is kept on disk are hashes of the session tokens, never the tokens themselves. HTTPS uses your own certificate, or a self-signed one until you have one.

**Storage** covers pools, datasets and snapshots. A pool shows its layout as a tree, the errors per disk and the last scrub. New pools are made, and existing pools grown, only from free disks, in the ways the layout allows: another mirror pair, a disk attached to a mirror, RAID-Z expansion (new in OpenZFS 2.3), or cache, log and spare devices. Datasets get their quota, compression and atime in the same place.

Automatic snapshots needed a schedule, and a schedule normally means a database. I didn't want one, so the schedule is a ZFS user property. ZFS inherits it like any other property, so setting it on a pool covers every dataset in it:

```bash
zfs set byonas:snapshots=hourly=24,daily=14,weekly=8,monthly=12 tank
zfs set byonas:snapshots=off tank/scratch
zfs get -r byonas:snapshots tank
```

The last command shows the whole schedule. A systemd timer runs every hour, takes what is due and removes the oldest automatic snapshots past the number to keep. It only ever removes snapshots it made itself, recognisable by their name.

![Storage: each pool as a tree down to the disks, here one pool on files and one mirror with a cache. The datasets, with their compression and snapshot schedule, have a tab of their own.](img/02-storage.png)

**Disks** shows every physical disk: model, size, SMART health and test results, and what the disk is used for, down to the pool and the vdev. A failing disk is a name and a slot, not a guess. SMART is read at most every ten minutes, and a disk that is asleep is not woken up just to be looked at.

![Disks: what each disk is used for, its temperature and its last self-test. The virtual disk the system runs on gives no SMART data, and the page says so.](img/02-disks.png)

**Apps** are Docker Compose stacks, one folder per app in /opt/stacks, the layout Dockge uses. A machine that ran Dockge needs no migration, and every folder still works with plain `docker compose`. The apps page is a table with filters: name, image, the version that actually runs, the address it is served on, memory, CPU and whether an update is waiting. That last one doesn't pull anything. byonasd asks the registry, through Docker and its logins, which image the tag points to now, and compares that with the image the container runs. It does that every six hours while someone looks at the page, or when you press the button.

![Apps: one row per Compose stack and whether an update waits. Open a row for the image, the version that runs, its address and the log.](img/02-apps.png)

**Shares** are NFS exports, kept in /etc/exports where they have always been.

## One rule: explain the choice where it is made

A NAS panel is full of choices with consequences you only discover later. Mirror or RAID-Z. lz4 or zstd. Root squash or not. sync or async. Most panels give you a dropdown and leave the consequences to a forum thread.

My first attempt put the explanations in separate panels next to the forms, comparing the options. That was the wrong place. Nobody reads a comparison table before filling in a form; you read about the option you are about to pick. The second attempt put what the chosen option is good at and what it costs right under each choice. Right content, cramped place: the forms became pages of text with a few fields in between. So now the explanation sits in a panel to the right of the form and follows you through it. Click a choice or a field and the panel shows that part: the option you picked, its pros and cons, and the other options in a line each. On a narrow screen there is no room beside the form, so every part gets a question mark that opens its explanation in place. Where it helps, the form gives numbers for your case: choose RAID-Z2 for five disks and it says how much space you get and how many disks may fail.

The same goes for the NFS form. "Root stays root" (no_root_squash) is sometimes needed, for some backup tools, but the form says plainly that anyone with root on an allowed machine then owns the share. Pick it for a whole network instead of one machine, and you get a warning on top.

![The NFS form with a whole network set to keep root: the panel explains the choice, the warning in the form says what it means here.](img/02-share-form.png)

## Leaving files the way you wrote them

The first post promised that the truth stays where it already is. That is easy for ZFS properties. It is harder for files that people also edit by hand.

The compose form is a good example. You can edit a compose file as text or part by part in a form, with fields for the image, ports, folders and environment; byonas remembers which you prefer. The form doesn't generate a new file. It edits the YAML document you have, so comments, ordering and every setting the form doesn't show stay as they were.

/etc/exports works the same way. byonas changes only the line of the share you change, and writes it in full, defaults included, so the line reads the same to anyone who opens the file later:

```
/tank/media 192.168.1.0/24(rw,sync,root_squash,no_subtree_check)
```

A line it would not write back exactly as it is, with a comment at the end or an option byonas doesn't know, is shown as read-only, with the reason and the line number, and left alone. After every change `exportfs -ra` loads the new file. If exportfs refuses it, the old file goes back.

## What went wrong

**Pools that only the daemon could see.** byonasd runs as a systemd service, and I had given it the usual hardening, including `PrivateTmp=yes`. That option gives the service its own mount namespace. So when byonasd created a pool, ZFS mounted it inside byonasd's private view of the filesystem, and nowhere else. The host saw empty directories, and destroying the pool from a shell failed with "pool is busy", because the mount it was busy with was invisible. The fix was to remove that line, with a comment so it doesn't come back:

```ini
[Service]
NoNewPrivileges=yes
# No PrivateTmp, nor any other option that gives byonasd a mount namespace
# of its own: the pools and datasets it creates would be mounted in there
# only, invisible to the rest of the system and "busy" to zpool destroy.
```

The lesson is broader than the option. A daemon whose job is to mount things has to live in the same mount namespace as everyone else, and hardening options that look harmless can change that.

**A host name that was an option.** In /etc/exports, a client written as `-ro` isn't a host at all: exportfs reads a word that starts with a dash as default options for the rest of the line. My first host check accepted it. byonasd never builds shell commands from input, but a config file that another program parses is just as much an interface. Host names starting with a dash are now refused, with a test that keeps it that way.

**A form that rewrote the whole file.** The first version of the compose form wrote every value back on every change. The result was valid YAML, but quotes changed, comments moved and a one-character edit became a diff of the whole file. Now the form only writes the values that actually changed.

**A destroyed pool still owns its disks.** After `zpool destroy`, the disks still carry ZFS labels, and byonas refuses to use them for a new pool. That is on purpose: a destroyed pool can be imported again, and a panel that quietly reuses such a disk can make that impossible. It does mean you need a way to say "yes, wipe this disk", so an explicit erase action is on the list.

## How I test it

Every step runs against a Debian 13 virtual machine with ZFS 2.3 and a pool made of files, so a bug costs a few gigabytes of sparse files and not my photos. Unit tests replace the commands with fakes, so I can check what byonas would run without running it. After that, each feature has to survive the real tools in the VM: create the pool, share the folder, start the app, and check that removing it leaves the system exactly as it was. For /etc/exports, that means byte for byte.

## Next

What is missing is the part that makes a NAS safe in practice: alerts. Today, nothing on my NAS tells me when a disk starts failing or a scrub finds errors. The next step sets up mail through msmtp, lets ZFS, smartd and the monthly scrub mail their findings, and shows what is still wrong as open alerts in byonas. After that comes the system page (services, apt updates, network), and then the first install on my own NAS.
