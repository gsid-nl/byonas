# Reach your NAS from outside

With the VPN of byonas, your phone and laptop reach your NAS, and everything else at home if you
like, from anywhere. It is WireGuard underneath; you do not have to know it. You set it up once on
the NAS, once in your router, and then once per device.

## 1. Turn it on

System, VPN, From outside to this NAS, Set up.

- **Name or address**: where your house is on the internet. That is a name that points to your
  internet address, or the address itself, which your router shows as WAN or internet address. Only
  the name: the port has its own field. A name that works only at home, such as `nas.home`, does not
  work here; the page warns you when it sees one.
- **Keep this name on my address**: for when your provider changes your internet address now and
  then (dynamic DNS). byonas changes the address of the name within about five minutes, when the domain
  is at ClouDNS and its login is filled in under System, HTTPS. It asks first when the name leads
  somewhere else now. With another DNS provider, look for dynamic DNS in your router. The ClouDNS user
  must not be limited to certain IP addresses, or it is locked out when yours changes.
- **UDP port**: leave it at 51820.
- **What devices reach**: the home network, or only this NAS.
- **DNS server**: empty, or the DNS server at home if you want to use names that exist only there.

## 2. Open the port in your router

Look for "port forwarding" in the router and add one rule: **UDP**, port **51820**, to the address
of your NAS, port 51820. The VPN page shows that address. It has to be UDP: TCP does not work.

## 3. Add a device

Add device, give it a name, and choose what it is. The page shows the steps for that device:

- **Phone or tablet**: install the app WireGuard and scan the QR code.
- **Linux computer**: save one file and run it with the command on the page. After that there is an
  entry in the applications menu that turns the VPN on and off. For desktops with NetworkManager:
  Ubuntu, Linux Mint, Fedora, Debian and most others.
- **Windows or Mac**: install WireGuard, and import the file.
- **Something else**: the plain WireGuard file, for a router or a server.

The code or file is shown once, because the NAS does not keep it. Lost it? New code makes another,
and the old one stops working.

### A computer that backs up with the byonas agent

That one needs no file and no command: Add device lists it, and Give access is all. The agent on the
computer does the rest, within a minute when the computer is on and at home.

- Away from home it turns the VPN on by itself, and at home off again. It knows it is at home when
  the NAS answers directly, with the NAS's own certificate.
- It only turns the VPN on when the NAS answers from where you are. On a network that lets nothing
  through, or before you passed the login page of a hotel, it stays off and the agent tries again.
- The menu of the tray icon has a switch, VPN when away from home. Without a tray icon:
  `byonas-agent vpn off` and `byonas-agent vpn auto`.
- Backups wait until the computer is home, as you may pay for the connection on the way. Change that
  per computer on the Backups page, or press Back up now. Synced folders do stay in sync.
- On Linux this needs NetworkManager. On Windows the agent installs WireGuard for Windows. On a Mac
  the agent cannot do it yet: use the steps above.

## 4. Try it

Not over your own Wi-Fi: turn the phone's Wi-Fi off, or use the phone as a hotspot for the laptop.
Turn the VPN on and open the address that the page shows, such as `https://10.75.1.1/`. The browser
warns about the certificate, as it is made for a name and not for this address. On the VPN page the
device now says Connected.

Turn the VPN off at home. A Linux computer that byonas set up does not mind when you forget.

## It does not work

The WireGuard app says "connected" or "active" as soon as you turn it on, also when nobody answers.
Look at the VPN page of byonas instead: it knows whether the device ever got in.

**The device says Never seen.** Nothing of it arrived. Check, in this order:

1. The rule in the router: UDP, the right port, the right address of the NAS.
2. The name: on a phone without Wi-Fi, does it lead to your internet address? Compare with what the
   router shows.
3. After a change under Settings, the device needs a new code: the old name is still in it. A computer
   with the byonas agent gets the change by itself, the next time it is home.
4. You are trying it at home. Many routers do not let you in from the inside. Use mobile data.
5. A firewall you set up on the NAS yourself: let the UDP port in.
6. The address your router shows starts with 10., 192.168., 172.16 to 172.31, or 100.64 to 100.127.
   Then your provider shares one address among customers, and nobody can reach you from outside. Ask
   the provider for an address of your own.

**The device is Connected, but a page does not open.**

1. Use the address from the VPN page, with the port if it shows one.
2. Other machines at home answer only when devices may reach the home network: see Settings.
3. The place where you are uses the same addresses as your home, often 192.168.1.x. The address from
   the VPN page always works; those of other machines may not.

**The laptop lost the home network.** The VPN is on while you are at home. Turn it off.

**Linux: I put the file in /etc/wireguard and see nothing.** The desktop does not look there. Use
New code, choose Linux computer, and run the file from there. Is that old tunnel on, then turn it off
first with `sudo wg-quick down nas`.

## Undo it

- One device: Remove on the VPN page. It is out at once.
- On a Linux computer: `sudo nas-vpn remove` (the command is named after your NAS). With the byonas
  agent, Remove on the VPN page is enough.
- The whole VPN: Turn off on the VPN page, and take the rule out of the router.
