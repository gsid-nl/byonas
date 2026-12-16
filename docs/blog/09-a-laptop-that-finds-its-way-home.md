Notes (not published): ninth post, about the VPN in byonas-agent, built on 2026-12-16 (card "Agent: the
VPN from the tray icon, on by itself when away from home"). Not in 0.5.0: publish after the release
that has it. Numbers are from virtual machines: a Linux laptop and a Windows 11 machine, with a second
network playing the hotel. Not tried on a real laptop in a real hotel yet: add that once it has been.
First person singular, English, about 900 words. Screenshots to make: the tray menu with the switch, and
Add device with the list of machines.

---

# Build Your Own NAS: a laptop that finds its way home

In an earlier post, the NAS became a WireGuard server. For my phone that was the end of the story: scan a code, done. For my laptop it was not.

I downloaded the file, put it in `/etc/wireguard`, and looked for a button. There was none. Linux doesn't show a VPN because there's a file in a folder. I build this thing, and I couldn't find out how to turn it on. Then I tried it from my own couch and it didn't work, because my router doesn't let me in from the inside.

I could have written a better manual. I did that too. But a laptop that backs up to the NAS already has a program of mine on it. That program knows the NAS, and the NAS knows the laptop. So why was I carrying files around?

## One button, on the NAS

In byonas, under VPN, Add device now lists the computers that already back up. You press Give access, and that's all. There's nothing to do on the laptop itself.

The agent on the laptop makes its own key and sends only the public half. The private half never leaves the laptop, not even to the NAS. If you remove the laptop in byonas, it's out, and the next time it's home it forgets its key as well.

## Am I home?

The VPN should be on when you're away and off when you're home. That means the laptop has to know where it is.

The name of the Wi-Fi is no good: anybody can call a network "Home", and a laptop on a cable has no Wi-Fi name. The address is no good either, because half the world uses 192.168.1.something.

So the agent asks the only one who really knows. It knocks on the NAS's door, at its address at home, and looks at the certificate it gets back. Is that the NAS it was paired with? Then you're home. Anything else, and you're not. It does that every minute, and right after the network changes.

## Try first, then turn it on

The second question is whether the VPN will work from here. A VPN that's on but doesn't work is worse than no VPN: the laptop sends its questions for names through it, gets no answers, and then nothing works. Think of a hotel where you first have to accept something on a login page. With a broken VPN on, you never get to see that page.

So the agent tries before it changes anything. It builds a WireGuard connection inside its own program, without touching the network of the laptop, and waits for an answer from the NAS. Only then does it turn on the real one. And when the NAS goes silent, it turns it off again.

In my test a Linux laptop had its VPN 13 to 18 seconds after leaving home, and a Windows machine after four. Back home it was off within four seconds. When I pulled the plug on the NAS, it took the laptop about half a minute to notice and give up.

## Linux and Windows

On Linux the agent asks NetworkManager, so you see the VPN where you see your other networks. The connection lives in memory, so nothing stays behind when the laptop restarts or the agent crashes.

Windows has no WireGuard of its own. The agent downloads the official installer, checks that it's exactly the file I tested with, and installs it. You don't have to open that program.

On a Mac it doesn't work yet. I don't have one, and what I can't test I'd rather not turn on by itself. There you still use the WireGuard app with a code or a file.

## A switch for who's holding the laptop

The icon of the agent has a menu, and it now has one switch: VPN when away from home. Anyone who uses the laptop can turn it off, without being an administrator, because you're the one in the train with bad reception. There's nothing else that switch can do.

## Backups wait

With the VPN on, the laptop could also back up from the hotel. It doesn't, unless you say so. A first backup is easily a hundred gigabytes, and you may be on your phone's data plan. If a backup is running when you leave home, it stops, and goes on when you're back.

You can change that for each computer, and the button Back up now always works. If I press it, I mean it. Synced folders do stay in sync on the way, because those are the files you're working on.

## What went wrong

**It took 45 seconds to notice that the NAS was gone.** That's a long time to look at a page that doesn't load. The agent was careful twice: it looked every half minute, and it also tried the direct way in between. Now it looks more often while you're away, and skips what it doesn't need.

**The button that stopped itself.** I pressed Back up now from outside, the connection dropped for a moment, and the agent stopped the backup because "this machine left home". It had never been home. A backup somebody asked for is now left alone.

**The laptop kept its way in.** I removed the laptop in byonas while it was away. The tunnel was gone within half a minute, as it should be. But back home, the agent still thought it had a VPN, because it had asked the NAS for news just before it left and was waiting for an answer to a question that got lost. Now it asks again as soon as it's home.

## Did it help?

There's still one thing you do yourself, once: sending a port from your router to the NAS. After that, a laptop that backs up needs one click, and whoever uses it doesn't need to know what WireGuard is.

That was the part I got wrong the first time. I had built a VPN server, and what I wanted was to open my laptop somewhere and have everything work.
