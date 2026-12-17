# Blog series on gsid.nl

Drafts of the byonas series for https://gsid.nl/en/blog/tag/byonas, in English so it reaches more than a Dutch
audience. A draft lives here as markdown in the format of `md2ceems.py`; after review it goes into
CeeMS as an unpublished article, and is published from there.

Everything above the first `---` in a draft is notes and is not published; the H1 becomes the title.
Code blocks with a language after the backticks (```go, ```bash, ```yaml) become highlighted blocks
on the site; the language can still be changed in the CeeMS editor.

## How I write them

- First person singular ("I"), never "we": it is my NAS and my build.
- About the development: what is built and why. The history (what was there, what was tried) gets a sentence, not a section.
- Every step worth reading about gets a post, including what went wrong.
- No internal IP addresses, customer hostnames or passwords in a post.
- Every post has a card on the byonas board: draft in Review, Done once published.
- A finished draft goes into CeeMS as an unpublished article straight away, and Guido is told in so many
  words that it waits there for review. A draft only in this folder is a draft nobody knows about.

## Series

1. Build Your Own NAS: a control panel for plain Debian (draft: 01-a-control-panel-for-plain-debian.md)
2. Build Your Own NAS: the first steps (draft: 02-where-byonas-stands.md, live as byonas-where-it-stands), an interim report on
   everything up to NFS shares; the posts below go deeper on each part
3. Build Your Own NAS: byonas runs my NAS (draft: 03-byonas-runs-my-nas.md, live as byonas-runs-my-nas), from read-only on the
   real NAS to the only panel on it: alerts, network with rollback, VPN clients, SMB accounts, HTTPS
4. Build Your Own NAS: backups of every machine, and the cloud (draft: 04-backups-and-cloud-sync.md, live as
   byonas-backups-and-cloud-sync),
   restic's REST server append-only on the NAS, byonas-agent with progress, folder tree and Stop,
   and cloud sync through rclone
5. Build Your Own NAS: installing byonas, on a new machine or the one you have (draft:
   05-installing-byonas.md, live as byonas-installing), Debian 13 with ZFS on a new machine, or
   an existing Debian 13 or TrueNAS SCALE machine with its pools and apps
6. Build Your Own NAS: keeping a folder in sync with the NAS (draft: 06-folder-sync.md, unpublished in CeeMS as byonas-folder-sync), byonas's
   own two-way sync in the agent: three-way compare with an archive, trash and delete guard,
   inotify on both sides, the Folder sync card
7. Build Your Own NAS: reaching it from outside (draft: 07-reach-the-nas-from-outside.md, unpublished in CeeMS as
   byonas-reaching-it-from-outside), the NAS as a
   WireGuard server: why not Headscale, a QR code per device, rules that hold next to Docker's
8. Build Your Own NAS: searching a share from a Mac (draft: 08-searching-from-a-mac.md, unpublished in CeeMS as
   byonas-searching-from-a-mac), Spotlight search
   without Elasticsearch: the one request Samba makes, a list in SQLite, fanotify on ZFS
9. Build Your Own NAS: a laptop that finds its way home (draft: 09-a-laptop-that-finds-its-way-home.md, unpublished in
   CeeMS as byonas-a-laptop-that-finds-its-way-home),
   the VPN in byonas-agent: one button on the NAS, knowing when you are home, trying before turning on
10. Build Your Own NAS: pulling the plug (draft: 10-pulling-the-plug.md, unpublished in CeeMS as byonas-pulling-the-plug), the failure tests: full disks,
    power cuts during a network change and an update, pulled disks, and the save that emptied smb.conf

Topic posts, still to write:

- The skeleton: a root daemon, a socket and a first screen
- Developing against ZFS without risking your data
- Pools, datasets and snapshots in the browser
- Docker Compose apps without Dockge
- Alerts that actually arrive
- Logging in to your own NAS with passkeys
- Shipping it as one .deb
