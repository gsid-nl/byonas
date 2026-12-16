Notes (not published): seventh post, about the NAS as a WireGuard server, built on 2026-12-16 (card
"Remote access: the NAS as a WireGuard server"). The card started as Headscale; Guido chose WireGuard
that day, after Headscale's own FAQ turned out to advise against running it on a machine that is also
in the tailnet. Numbers and behaviour are from the dev VM, with a phone and a machine at home played
by network namespaces. First person singular, English, about 1000 words. Says nothing about my own use
yet: add that once it runs on the real NAS. No screenshot yet (the QR code in one has to be of a
removed device).

---

# Build Your Own NAS: reaching it from outside

At home, everything works. The trouble starts in a hotel, when you want that one document, or want to see why the backup failed. You can open a port in your router for every app, but then each of those apps is on the internet, with its login page and its bugs. A VPN is the better answer: one closed door, and behind it everything looks like home.

byonas already had WireGuard, but only the other way around: the NAS as a client that connects to a VPN provider or an office. Now it's also the server. You add your phone, scan a QR code, and you're home.

## Why not Headscale

My first plan was Headscale, the open source version of the server behind Tailscale. Tailscale is very good at connecting devices that are all over the place, and with Headscale you don't depend on somebody else's account for it.

Then I read the documentation before writing code, which is the cheapest way to find out you're wrong. Headscale's FAQ says that running it on a machine that's also part of the network it manages can cause problems, and isn't supported. That was my whole plan: one NAS that does both. It also wants to be reachable on port 443 from the internet, so at home you'd still open ports in the router, and neither Headscale nor the Tailscale client is in Debian.

What I wanted was simpler: from my phone to my own house. Plain WireGuard does that with one UDP port, with software that's already in Debian. If your devices are in five places, or your provider doesn't let you open a port, Headscale on a server somewhere else is still the better choice.

## One device, one key

In byonas you fill in the name or address your house has on the internet, and choose what devices may reach: only the NAS, or the home network too. After that, every device gets its own entry and its own keys.

The private key of a device is made on the NAS, shown once as a QR code and as a file, and then forgotten. The NAS keeps only the public half. If you lose the code, you make a new one, and the old one stops working. If you lose the phone, you remove it from the list, and it's out at once.

WireGuard can change its list of devices while it runs (`wg syncconf`), so adding or removing one doesn't interrupt the others.

## Only home goes through it

A phone with this VPN on doesn't send everything through your house. Only traffic for the NAS and the networks you named goes into the tunnel, and the rest goes straight to the internet. At home you turn it off: there's nothing to tunnel to.

That list is in the file on the phone, and whoever has the phone can change it. So the NAS doesn't trust it. The limits are in firewall rules on the NAS, and a phone that asks for more than it may have gets nothing. In my test I gave a phone a file that sends all its traffic to the NAS: the rest of the world stayed out of reach, and so did the containers of the apps. The ports those apps publish on the NAS do work, because that's how you use them at home.

## Docker and the firewall

The firewall rules took the most thought, because of Docker. On a machine with Docker, the kernel passes on no traffic that Docker doesn't know: its default for forwarded packets is to drop them. A WireGuard server on such a machine looks healthy, with a handshake and all, and still nothing at home answers.

byonas puts its rules in a chain of its own, which is looked at before that default. It also means that turning the VPN off is simple: the chain goes, whatever was in it. I restarted Docker in the middle of the test to be sure, because Docker writes its own rules again when it starts. Both the machine at home and the app on the NAS still answered.

For the machines at home, the NAS stands in for the phone: a printer sees a request from the NAS and answers the NAS. Otherwise you'd have to teach every device, or your router, the way to the VPN.

## What went wrong

**The VPN looked broken after every change.** My first test changed a setting, waited three seconds and found nobody home. The settings were fine. Changing them restarts the tunnel, the NAS forgets its sessions, and the phone only notices when it gets no answers. Then it makes a new connection by itself. I had to fix the test and the text on the page, not the code.

**Packets that were too large.** The tool that brings the tunnel up, wg-quick, takes the packet size from your home network. My test machine uses jumbo frames, so the tunnel got packets of 8920 bytes, which don't fit through any internet connection in one piece. byonas now sets 1420, the usual size for WireGuard.

**"RTNETLINK answers: Address already in use."** That's what you got when another program had the port. Now byonas looks first and says so in words.

## What you still do yourself

byonas can't open the port in your router, because every router is different. The page tells you which port to send where, and the message goes away once the first device has connected. The other thing is a name for your house. If your provider changes your address now and then, you need dynamic DNS, which many routers can do.

And some providers put several houses behind one address. Then there's no port to open, and no VPN server at home will work, this one included. You can often ask them for an address of your own.
