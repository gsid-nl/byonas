Notes (not published): fourth post, asked for by Guido on 2026-12-13 ("maak even een nieuwe blog
met de huidige status"). Covers everything since post 3: backups of the other machines in the house
(restic REST server on the NAS, byonas-agent with pairing, progress, the folder tree, Stop, held
check-ins) and cloud sync through rclone, including taking over the hand-made Google Drive job on
the NAS. Commits cfe3539, 92434ac, e4a65dc, 74fb316, 379db3f (backups) and 4404148, 4e3e4b3 (cloud
sync). First person singular, English, about 2200 words.

Screenshots (added 2026-12-14, headless Chromium): 04-backups.png and 04-folders.png on the dev VM
(test folders under /home/dev, upload limit so the bar moves), 04-cloudsync.png is the Cloud sync
page of the dev VM rendered with the real status of the NAS (cloudsync.status read from its
byonasd), because the VM has no Google account.

Screenshots retaken on 2026-12-15 in the new style (Tailwind + shadcn-vue): light on the left, dark on the right, in one image.

---

# Build Your Own NAS: backups of every machine, and the cloud

In the [previous post](https://gsid.nl/en/blog/byonas-runs-my-nas) byonas took over my NAS, and I said Ubuntu support would come next. Then I looked at what was still missing on the machine itself. The NAS keeps its own data safe: ZFS snapshots, scrubs, alerts that arrive. The laptops and the desktop around it don't, and those are where the work happens. My Google Drive lived on the NAS too, through a systemd timer I had written by hand and nobody could see. So this post is about backups of the other machines, a small agent that runs on them, and cloud sync. All of it runs on my NAS now, and my own desktop was backing up while I wrote this.

## Why restic

What I wanted was simple to say. It should work on Linux, Windows and macOS. It should keep versions, not a mirror that faithfully copies a deleted or encrypted file. After the first run it should only send what changed. It should not make the machine unusable while it runs. And it should be clear, at a glance, which machine is fine and which one hasn't backed up for a week.

rsync was the first thing that came to mind, and the first thing to go: no real Windows support, and a copy is not a version. Borg has no native Windows version either. That left Kopia and restic, which are both good. Kopia has the nicer desktop app, but it isn't in Debian. restic 0.18 and its REST server 0.13 are in Debian 13, in main, and byonas has one rule it doesn't bend: Debian stays Debian. Packages come from apt, settings go where the package expects them. With an agent and the byonas pages on top, Kopia's desktop app was no longer an advantage.

## The NAS side: append-only

restic can back up to plain storage, but then every machine needs the password to all of it. restic's REST server is better: it serves repositories over HTTPS, and it can run append-only. A machine can add backups, but it cannot remove or change them. A laptop that gets hacked or hit by ransomware cannot take its own backups with it.

byonas sets the server up the Debian way. It writes `BACKUP_DIR` and the options into `/etc/default/restic-rest-server`, the file Debian's unit already reads:

```bash
# /etc/default/restic-rest-server (written by byonas)
LISTEN=:8000
BACKUP_DIR=/mnt/storage/backups
ARGS="--htpasswd-file /etc/restic-rest-server/users.htpasswd --append-only --private-repos --tls --tls-cert /etc/restic-rest-server/byonas/cert.pem --tls-key /etc/restic-rest-server/byonas/key.pem"
```

`--private-repos` means each account only reaches its own repository. The certificate is a copy of the one byonas itself serves, Let's Encrypt or self-signed, and it is renewed along with it.

Each machine gets an account and a repository with two keys: the machine's own, and one for byonas. With its key byonas reads the snapshots for the page and the overview, and once a day it runs the retention: one backup per day for a week, per week for five weeks, per month for a year. An append-only machine can't do that, which is the whole point. byonas runs restic as the server's own account, so every file in a repository keeps the right owner.

The backups live in a dataset of their own on the big pool, with a 2 TB quota, so a machine that suddenly backs up a video collection cannot fill the pool. The overview warns when a machine is a day late, and byonas mails when one hasn't backed up for three days.

## An agent, installed from the NAS

Pointing restic at the server works, and the Backups page shows the settings for anyone who wants to do it by hand. But nobody wants to write a systemd timer on every laptop, and most people with a Windows machine never open a terminal. So byonas has an agent: a small Go program that runs restic for you and checks in with the NAS. The byonas package carries it, and byonas-web serves it to the machines in the house.

Adding a machine gives you a pairing code and the commands to run on it:

```bash
sudo apt install restic
curl -fsS https://nas.example/agent/byonas-agent-linux-amd64 -o byonas-agent
echo "<sha256 shown on the page>  byonas-agent" | sha256sum -c
chmod +x byonas-agent
sudo ./byonas-agent install -url https://nas.example -code KX4PM-7RWQN
```

The code is ten characters without the ones that look alike, and it is valid for an hour. The checksum proves the download is the agent this NAS offers. When the NAS has a self-signed certificate, the page adds its fingerprint and the agent pins it, so it talks to this NAS and nothing else. `install` pairs, copies itself to `/usr/local/bin`, and installs a systemd service with the lowest priority for processor and disk (`Nice=19`, idle I/O, a small CPU weight). That last part matters more than it sounds: a backup you notice is a backup you turn off.

From then on everything is set on the NAS: which folders, what to skip, every how many hours, and an upload limit. The agent gets the settings when it checks in and runs restic when a backup is due. The data goes straight from restic to the REST server; the agent only decides when, and reports how it went.

## Seeing what it does

A first backup of a busy home folder takes hours, and "Backing up for 2h" is not an answer. restic can report its progress as JSON, one status line per second, so the agent reads restic's output while it runs and sends the last status line along when it checks in. The page shows a bar with how much is done, how many files, the time left, and the file restic is at.

![A backup on my test VM: how much is done, the time left and the file restic is at. The second machine was added but never paired.](img/04-backups.png)

At first the agent checked in once a minute. That was fine for settings, but not for a "Back up now" button that seems to do nothing for a minute, and it ruled out anything interactive. Now byonas-web holds a check-in for up to 25 seconds until it has something for the agent, and the agent checks in again the moment it gets an answer. A button on the page reaches the agent within a second. An agent from before this change still checks in once a minute and gets an answer straight away, so nothing broke for machines that hadn't been updated yet.

That made two things possible. The first is a folder tree. Typing paths into a text field is how you end up backing up the wrong thing, so the settings now show the folders of the machine itself. Opening a folder asks the agent for its subfolders. It sends names only, never file contents, and skips links and folders like /proc that hold no files. Ticking a folder backs it up with everything in it. Unticking a folder inside a ticked one turns it into an exclude, and folders that are skipped by name, like `node_modules`, show up greyed out.

![The settings of a machine: the folders come from the machine itself, and what it skips is listed below them.](img/04-folders.png)

The second is a Stop button. Stopping a backup sends restic an interrupt, so it cleans up its lock in the repository, and the next backup reuses everything it already sent. A backup you stopped doesn't start again an hour later: it waits for its next regular time, unless you press "Back up now".

## Cloud sync

When the NAS still ran TrueNAS, its Cloud Sync task copied my Google Drive to the NAS and back. When I moved to plain Debian I replaced it with a systemd timer that ran `rclone copy` every hour, once down and once up. It worked, but only I knew it was there, and it would have failed quietly.

byonas now has a Cloud sync page. The accounts are the remotes in `/etc/rclone/rclone.conf`, which only root can read. Logging in to Google Drive, Dropbox or OneDrive needs a web browser, and a NAS doesn't have one. rclone already solves that: you run `rclone authorize "drive"` on a computer that does, log in, and paste the token it prints into byonas. byonas then runs `rclone config` non-interactively, answers its questions (no browser here, this token, the defaults for the rest), and checks the login with `rclone about`, which also gives the page how full the account is.

Each task is a systemd service and timer named `byonas-sync-<name>`, so it keeps running without byonas, and `systemctl` shows it like any other unit. A task goes one of three ways. To the cloud: the NAS is the original, and the cloud gets an exact copy. From the cloud: the other way around. Both ways: whatever is new or changed on either side is copied to the other, and nothing is deleted. Proper two-way sync with deletes needs a newer rclone than the 1.60 in Debian, and I would rather say so on the page than have it delete the wrong file.

For the progress I didn't want a wrapper around rclone. rclone logs JSON stats every five seconds to the journal, and systemd tags every log line with the invocation of the run it belongs to. byonas looks up the invocation ID of the current or last run and reads exactly those lines. That gives a progress bar while it runs, and afterwards the totals and rclone's own error message when a run fails. A failed run shows up in the overview and in the hourly mail.

Units someone wrote by hand that run rclone show up as well, marked as set up by hand. byonas starts them when asked and mails when they fail, but leaves the file alone. My own timer was the first one it found. It's a byonas task now, with the same folder and the same two copy steps, and the old unit file is kept aside in case I want it back.

![Cloud > Sync on my NAS: the Google Drive account with its space, and the task that used to be my hand-made timer.](img/04-cloudsync.png)

## What went wrong

**The first backup took all of /home.** I paired my desktop and then narrowed its folders down to my development folder. The agent had already started its first backup with the default, all of /home, one minute earlier, and settings only apply to the next run. The progress bar didn't show either, because the desktop still ran an agent from before the progress existed. To stop it I had to log in to the desktop and kill restic by hand. That is where the Stop button came from, and why updating the agent from the NAS is high on the list.

**The retention would have thrown the first backup away.** That stopped backup had sent 66 GB, but there was no snapshot yet. restic's prune removes data that no snapshot uses, so the daily retention run would have deleted all of it, and the next backup would have started from zero again. The retention now skips repositories without a snapshot. A first backup that takes several evenings on a laptop gets to finish.

**Google Docs in a two-way sync.** Google Docs only exist in Drive; rclone downloads them as Word, Excel and PowerPoint files. My first version told rclone to skip Docs whenever it uploaded, so a sync to the cloud wouldn't delete them. In a two-way task that also hid them from the upload step, which would then have uploaded every downloaded .docx as a second copy. The old hand-made job had done the right thing all along, by accident. Now Docs are skipped only when syncing to the cloud.

**Totals that were cut off.** byonas read the last 300 journal lines of a run. My Drive has a few files with the same name in one folder, which rclone mentions on every run, and those notices pushed the first of the two steps out of view. The totals only covered the second one. It now reads up to 5000 lines, and the page shows both steps: 10,630 files checked, which is my Drive twice.

**A date where I asked for a number.** `systemctl show --timestamp=unix` prints timestamps as Unix seconds, except for a timer's next run, which it prints as a date anyway. The next run is also in `TimersCalendar` as `next_elapse=@<seconds>`, so byonas reads it from there.

**`[2K` in an error message.** restic clears its progress line with a terminal code, and the agent passed restic's last line on as the error, code and all. The page showed "Last try failed: [2Ksignal interrupt received". Both the agent and the page drop those codes now.

## Next

The Linux agent works; Windows and macOS come next, with restic shipped next to the agent so nobody has to install it separately. After that comes restoring from byonas: browse a machine's backups on the NAS, download a folder, or have the agent put files back on the machine itself. The agent should also update itself from the NAS, because this week showed how quickly an old agent gets in the way. For cloud sync, the next step is near real time: watching for changes on the NAS and at the provider instead of waiting for the timer. And Linux machines, which have no Google Drive app, will get their Drive through the NAS: the agent keeps a folder in step with the NAS, and the NAS keeps it in step with Google.

Ubuntu hasn't gone away. It just had to wait until the NAS was looking after more than itself.
