Notes (not published): tenth post, about the failure tests of 2026-12-16 (card "Faaltests"). The repairs
are in 0.5.1, replacing a disk in 0.6.0: publish once 0.6.0 is out, because the post names a fault in 0.5.0 that empties the
Samba settings on a full system disk. All of it was done on a virtual machine, not on the real
NAS. The cases and how to recover are in docs/failures.md. First person singular, English, about 900
words. Screenshot to make: the overview with a full pool.

---

# Build Your Own NAS: pulling the plug

Everything in byonas works when everything works. That's the easy half. A NAS is a machine you buy for the day a disk dies, so this week I spent a day breaking mine.

Not the real one, to be clear. I made a copy of my test machine, a virtual one, and did to it what you hope never happens: disks pulled out, pools filled to the last byte, and the power cut at the worst moments I could think of.

I wrote down first what byonas should do in each case, and then went to look. That order matters. If you look first, whatever happens soon seems reasonable.

## The one that scared me

I filled the system disk completely and then added a shared folder. byonas said: saved.

It had not saved anything. It had emptied the file with all my Samba settings, from 8,603 bytes to zero. Every share gone, with a green tick.

byonas writes a new file first and then puts it in the place of the old one, so that you never end up with half a file. A good plan, but look at the second line:

```go
tmp, err := os.CreateTemp(dir, ".byonas-*")
if _, err := tmp.Write(data); err == nil {
	err = tmp.Chmod(mode)
}
if err != nil {
	return err
}
return os.Rename(tmp.Name(), file)
```

That `:=` makes a second `err`, which only exists inside the `if`. The disk is full, the writing fails, and the error is thrown away one line later. The `err` that gets checked is the first one, and that one is fine. So byonas took an empty file and neatly put it in the place of the good one. The same lines were in the part that writes the network settings.

It was there in version 0.5.0, and all my tests passed. None of them had a full disk.

Now there's one piece of code that writes files, and everything uses it. It checks every step, makes sure the file is really on the disk, and only then swaps it. With a full disk you get an error, and you keep what you had.

## Power cut during a network change

When you change the network in byonas, you have two minutes to confirm. If you don't, the old settings come back. That's there so that a typing mistake can't lock you out.

But what if the power goes out within those two minutes? I gave the NAS an address that could never work, waited three seconds and pulled the plug. After the restart it was back on the old address.

It does take a while. Debian waits up to two minutes at startup for a network that isn't coming, and byonas only starts after that. So if this ever happens to you: get a coffee first, and the screen and keyboard after.

## Power cut during an update

I cut the power while byonas was replacing itself, once while unpacking and once while setting up. Both times the NAS started and byonas came up.

After the first one I pressed the update button again, and it failed. Debian's package manager knew it had been interrupted and wanted somebody to type a command first. That's fine if you're a system administrator. If you have a NAS with a button that says Update, you expect the button to work. Now byonas gives that command itself, before every update.

## A pool that's full, at 93%

I filled a pool until nothing fit any more, not even one letter. byonas said it was 93% full.

That's correct, in a way. ZFS always keeps a bit of room for itself, so that you can still delete something when it's full. But if nothing can be written, it's full, and that's what byonas says now. It also tells you what to do, because that's not obvious: if you delete a file that's also in a snapshot, you get no space back. You have to remove the snapshot.

## A disk that's gone

A mirror that loses a disk went as it should. The overview turned red, everything kept working, and when the disk came back, ZFS caught up by itself.

With a pool on a single disk, ZFS stops everything and waits for the disk to come back. The rest of byonas kept working, but when I asked for a check of that pool, the page waited too. Forever. Now it refuses, and tells you to connect the disk and which command to run.

There I also found something that was simply missing: byonas could tell you a disk was broken, but it couldn't replace one for you. That came next. Since 0.6.0, Storage names the broken disk by model and serial number, so you pull out the right one, and a Replace button puts a new disk in its place.

## And byonas itself

I also killed byonas while it was busy: making a pool, saving shares, starting an app. It was back in about two seconds each time, and nothing was half done. Your shares and apps don't notice, because they don't run inside byonas. That was a choice I made at the start, and it was nice to see it pay off.

## What I wrote down

There's now a page that says for each case what byonas does and how you get going again: [when something breaks](https://github.com/gsid-nl/byonas/blob/main/docs/failures.md). You'll want to read it before you need it, because by then it may be on the NAS that won't start.

There's one thing I can't test like this: a disk that dies slowly, with a wrong byte here and there. That's what the checksums of ZFS are for, and the monthly check. And a backup somewhere else, because no amount of pulling plugs on a virtual machine makes a second copy for you.
