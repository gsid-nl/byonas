Notes (not published): eighth post, about Spotlight search on SMB shares, built on 2026-12-16 (card
"SMB: Spotlight-zoeken voor Macs"). Numbers are from the dev VM: 300,000 empty files in 3,000 folders
on ext4, on an NVMe disk, with Samba's own mdsearch playing the Mac. Guido has no Mac, so the post
says it was not tried with one. Released in 0.5.0. First person singular, English, about 900
words. Screenshot to make: the SMB card with the line about the search, and the choice in the form.

---

# Build Your Own NAS: searching a share from a Mac

Open a share in the Finder, type a word in the search field, and wait. And wait. On its own disk a Mac has Spotlight, which knows every file. On a share it has nothing, so it asks the NAS for the contents of every folder, one by one, over the network. With a few hundred folders that's slow. With a few hundred thousand files it's a reason to stop searching.

byonas can now answer that question itself. The Mac asks, the NAS knows.

## Samba can do it, if you run Elasticsearch

Samba has supported this for years. A Mac sends its search to the server, and Samba passes it on to a search engine: Elasticsearch. That's a fine product for searching through the logs of a data center. It's also a Java program that likes to have a few gigabytes of memory for itself. On a NAS at home it would use more than everything else together, to find a PDF by its name.

So I looked at what Samba really asks for. I put a small program in the place of Elasticsearch that wrote down every request, and searched in all the ways I could think of. It turned out to be one kind of request: search in this folder, for this expression, give me fifty results starting at number so many. From the answer, Samba uses the number of hits and the path of each file. That's all.

That's not a search engine, that's a list. byonas now keeps that list, in one SQLite file, and answers Samba the way Elasticsearch would.

I was glad I recorded real traffic instead of only reading the source. I had read the source of Samba 4.22.0, and Debian ships 4.22.11, where the request looks completely different.

## Keeping the list current

Making a list is easy. Keeping it right is the harder part, because files on a NAS don't only change through Samba. An app saves a download, NFS writes a backup, I move a folder over SSH.

The usual way on Linux is inotify, which needs a watch on every single folder, and memory for each of them. The newer fanotify can watch a whole file system at once and tells you which name changed in which folder. It works on ZFS too, which I tested before I built anything on it. A new file can be found after two or three seconds, however it got there.

After a restart, byonas has to catch up with what it missed. A folder has a time of change, which moves when a name in it comes or goes. If that time is the same as last time, byonas doesn't read the folder again.

In my test, going through 300,000 files for the first time took four seconds, on a fast disk. The list is 36 MB, and the byonas daemon uses about 40 MB of memory in total. On hard disks the first time takes a lot longer, but it happens once.

## Who may see what

A list with the names of everyone's files is sensitive. "Letter to the lawyer.docx" says enough without opening it.

Samba does the most important part: it looks at every result as the account that searches, and leaves out what that account can't read. I checked that with two accounts and a folder that only one of them may open.

But the list is also there for Samba to ask, on a port of the NAS itself, and any app or account on the machine can open a connection to a port. So byonas looks at who's on the other end, and only answers when that's Samba's own search process. Everyone else gets a refusal.

## What it finds

You type a part of a name, and it doesn't matter which part. Spotlight itself looks at the beginnings of words. In Dutch we glue words together, and then "rapport" doesn't find "jaarrapport.pdf". Mine does. Capitals and accents don't matter either: "cafe" finds "Café". The filters in the Finder for kind, size and date work as well.

It doesn't look inside files. That needs a program that can read every kind of document, and it would have to read all your files once, so I'm leaving that for later, if I miss it at all.

## What went wrong

**The same search gave an old answer.** Samba fetches results fifty at a time, so I kept the answer for a minute to serve the next page from. Then I moved a file, searched again, and found nothing: I got the old answer, with a path that no longer existed, and Samba left it out. Now only a next page comes from memory. A new search is always a new search.

**A new share couldn't be searched.** After turning the search on for a second share, Samba said it couldn't connect. Its search process reads the settings when it starts and never again, and it keeps running as long as someone's connected. The usual "read your settings again" signal does nothing for it. byonas now ends that process after a change, and Samba starts a fresh one by itself.

## Turning it on

It's off until you want it: Shares, SMB, edit a share, and choose that the NAS does the searching. A Mac that has the share open needs to connect again before it notices. When the last share with the search on goes, the list is deleted and the two lines byonas added to the general part of `smb.conf` go with it.

There's one thing I have to admit: I don't have a Mac. I tested all of this with the search client that comes with Samba, which speaks the same language as the Finder. If you have a Mac and try it, tell me how it goes.

No Mac in the house either? Then you don't need any of this. Windows, phones and TVs search the way they always did.
