Notes (not published): sixth post, about the folder sync built on 2026-12-14 (card "Agent: map near
realtime synchroniseren met de NAS"). Decision that day: a sync of byonas's own in the agent, not
Syncthing and not rclone bisync. Commits 1333c96 (plan), a23c6c6 (NAS side), 372c8e5 (agent rounds),
38e7547 (watchers), and the page after that. Numbers are from the dev VM: about 2.3 s for a change
to reach the other side, a 61-path delete held until allowed. First person singular, English,
about 1900 words. The opening follows the card: Linux has no Google Drive app, so laptop to NAS
(this sync) and NAS to Google Drive (cloud sync). The ending says nothing about Guido's own use yet:
add that once it runs on a real machine.

Screenshot: 06-folder-sync.png (2026-12-15, the Folder sync card with the test sync on the dev VM,
light and dark side by side, like the screenshots of posts 2 to 5).

---

# Build Your Own NAS: keeping a folder in sync with the NAS

Google Drive has an app for Windows and macOS that keeps a folder on your computer the same as your Drive. It has never had one for Linux. byonas already syncs the NAS with Google Drive, Dropbox or OneDrive (that was in the post about backups and cloud sync), so the missing piece was the step between a Linux machine and the NAS. That's what byonas does now: it keeps a folder on a machine the same as a folder on the NAS, both ways, within a few seconds of a change. Point the cloud sync at the same folder on the NAS, and the laptop's folder ends up in Google Drive.

## Why not Syncthing

The obvious answer is Syncthing. It's mature, it's open source, and it does exactly this. I looked at it seriously, and at `rclone bisync`, which byonas already has through its cloud sync. I still wrote my own, and the reasons are specific to byonas.

Every machine that backs up to the NAS already runs the byonas agent. It's paired with the NAS, it pins the NAS's certificate, and it has a check-in that reaches it within a second (the post about backups explains how). Syncthing would add a second program with its own device IDs, its own pairing, its own web interface and its own idea of which machines exist. You'd manage your machines in two places that don't know about each other. rclone bisync is a batch job: it compares two listings when you run it, and it's careful, but it isn't meant to run every few seconds. And when its state gets confused, the way out is a resync that I wouldn't want to explain to anyone.

The sync itself isn't the hard part. Deciding what a change means is. That logic is a few hundred lines, and in byonas I can test it as a function.

## Three sides, not two

A sync that looks only at the two folders can't tell a new file from a deleted one. If a file is on the laptop and not on the NAS, was it just made on the laptop, or deleted on the NAS? Get that wrong and the sync either brings back everything you deleted or deletes everything you made.

So the agent keeps a third side: the archive. For every path it records what both sides had after the last round: kind, size, modification time, and the sha256 once it's known. Each side keeps its own entry, because the NAS and the machine don't always store times with the same precision. A round then compares the machine, the NAS and the archive path by path:

- changed on one side and not on the other: copy it over;
- deleted on one side and unchanged on the other: delete it on the other side too;
- changed on both sides: compare the content. If the sha256 is the same, nothing happened. If it isn't, it's a conflict;
- changed on one side and deleted on the other: the change wins. A sync shouldn't throw away work.

A conflict keeps both versions. The machine's version gets a new name, `report (conflict laptop 2026-12-14 1629).odt`, the NAS's version keeps the original name, and the next round copies the renamed file to the NAS as well. Nothing is lost, and the file name tells you what to look at.

The plan of a round is a pure function: three maps in, a list of actions out, sorted so folders are made top-down before the files in them, and deletes happen deepest first. That's the part with the most tests, because it's the part where a mistake deletes things.

## Deleting carefully

Deletes are where syncs hurt people, so byonas is careful in four ways.

A deleted file isn't deleted. It's moved into `.byonas-trash/<date>/` inside the synced folder, on the NAS and on the machine alike, and stays there for 30 days. If you delete the wrong folder on the laptop, the NAS copy is in the trash on the NAS, with its path intact.

The first round deletes nothing. With an empty archive every difference looks like a new file, so the first round copies what's missing to each side and only records the rest.

A missing folder isn't an empty folder. If the synced folder isn't there (a USB disk that isn't mounted, a home folder on a share that's down), the round stops instead of concluding that you deleted everything.

And a large delete waits for you. If a round would delete more than half of what was synced (from 50 paths up), or more than 1000 paths, it stops and the Backups page asks. An unmounted disk or a folder emptied by mistake looks exactly like that. In my test I deleted a folder of 60 files on the machine; the round stopped at 61 paths (the files plus the folder), the page showed "Allow 61 deletes", and only after I pressed it did the folder go to the trash on the NAS. The approval counts once: the next large delete asks again.

## Files whole, or not at all

A round can take a while, and people keep working while it runs. So every step checks first that its side still has what the plan saw. Before an upload, the agent checks the file still has the size and time it planned with, sends it, and checks again afterwards: a file written while it was sent goes again next round. The NAS checks the other side. The agent sends what it expects to find there, and if the file on the NAS changed in the meantime, byonasd refuses with "changed" and the round leaves that file for the next one.

A file never appears half written. It goes to a temporary name next to the target (`.byonas-tmp-…`). When it's complete, the size and the sha256 are checked and the data is flushed to disk. Only then does the rename put it in place. A connection that drops halfway leaves a temporary file that the next round ignores and that is removed after a day.

On the NAS, byonas-web takes the HTTPS requests and byonasd does every file operation. byonasd runs as root, so it opens the synced folder with Go's `os.Root`, which refuses any path that leads outside it, through `..` or a symbolic link. New files and folders get the owner of the synced folder, so a share on top of it keeps working. The file data itself never passes through JSON. byonasd's socket speaks JSON for requests, and for downloads it already had a stream of length-prefixed frames, which let a backup's file come out of byonasd without loading it in memory. Uploads now use the same frames the other way.

## Within seconds

A round every minute is simple and it works, but a minute is long when you save a file on the laptop and open it on the desktop. So both sides watch.

On the machine, the agent watches the synced folder with inotify: one watch per folder, added as folders appear. On the NAS, byonasd does the same for every synced folder, and sends each change over its socket to byonas-web. byonas-web then wakes the agent's held check-in. The answer tells the agent the folder changed, and the round starts. Its own temporary files and the trash don't count as changes, or every round would trigger the next.

Changes come in bursts. Saving a document can touch a file three times, and copying a folder touches hundreds. So a change waits until nothing else has changed for two seconds, but never more than ten seconds after the first change, and then one round handles the lot. On my test VM a file made on the NAS was on the machine 2.3 seconds later, and the other way round took the same.

The watchers can fail. inotify has a limit on how many folders one user can watch, a folder can disappear, and macOS and Windows don't have inotify at all. Whenever either side can't watch, the agent falls back to a round every minute, and the page says so. When both sides watch, a full round still runs every hour as a safety net.

## On the page

The Backups page has a Folder sync card. Add folder picks the machine, then the folder on it from the same folder tree the backup settings use (now with a single choice instead of ticks), then the folder on the NAS. byonas makes that folder if it isn't there yet. Two syncs can't share a folder, and one can't sit inside another, on either side.

Each sync shows when something last changed, what the rounds did since the agent started (so many files to the NAS, from the NAS, deleted, conflicts), and how quickly it sees changes. A file that couldn't be copied is listed with the reason. Pause stops a sync without forgetting anything, so it picks up where it was when you resume. Remove stops syncing and leaves the files on both sides alone.

![The Folder sync card on my test VM, a moment after I saved two files in the folder on the machine.](img/06-folder-sync.png)

## What went wrong

Two things are worth mentioning.

The first was in the upload protocol. A request on byonasd's socket is a line of JSON, followed by the frames of the file. The first test failed with "upload frame too large": the JSON decoder had already read ahead past the end of the line, and the newline after the request ended up being read as the start of a frame length. The fix was to look at what the decoder had buffered and skip that newline before reading frames.

The second was mine to catch later. The agent now uses byonas's own sync code, and that pulled in the package for byonasd's socket. That package asked the kernel for the user on the other end of the socket, which only exists on Linux, so the Windows and macOS builds of the agent broke. I only noticed when I cross-compiled for the watcher step. Those calls now live in Linux-only files. Folder sync itself is Linux-only for now, and an agent on another system simply doesn't offer it.

## What's next

v1 syncs regular files and folders on Linux machines. Symbolic links are skipped. Windows and macOS are next for the agent as a whole, and folder sync will come along with them; the planner doesn't care which system it runs on. After that I'd like to sync a folder between two machines through the NAS, which is mostly a matter of letting two agents share one folder. Until then, the best thing I can say about a sync is that it's boring, and that's what I'm aiming for.
