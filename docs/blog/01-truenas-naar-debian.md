Toelichting (gaat niet mee): eerste bericht van de serie, over de overstap van 2026-12-10. Bronnen:
develop/infra/nas/plan-debian13.md en de scripts in develop/infra/nas/stick. Codeblokken met een taal
(```bash) komen via md2ceems.py als gekleurde blokken op de site. Lengte ongeveer 1100 woorden.

---

# Van TrueNAS naar kale Debian, zonder scherm

Onze NAS thuis draaide jaren op TrueNAS: zes schijven van 4 TB in RAIDZ1, een NVMe-schijf voor de apps en negen apps daarop, van Plex en Jellyfin tot de DNS-server voor het hele huis. Het werkte, maar het voelde steeds meer als een apparaat waar je omheen werkt in plaats van een computer die je beheert. De apps draaien op Docker Compose, alleen schrijft TrueNAS die compose-bestanden zelf en zet het er een eigen laag omheen. Wil je iets wat het menu niet kent, dan vecht je tegen het systeem.

Dus wilden we naar gewone Debian 13: ZFS, Docker Compose en verder niets wat we niet zelf kiezen. Er was een probleem: de NAS heeft geen monitor, geen toetsenbord en geen muis, en het moederbord heeft geen IPMI of andere beheerpoort. De kast wilden we ook dicht laten. Alles moest dus over het netwerk, en een vergissing in het opstartpad kon betekenen dat de NAS niet meer bereikbaar was.

## Wat er hetzelfde moest blijven

Het belangrijkste inzicht kwam vooraf: de apps houden al hun instellingen zolang vier dingen niet veranderen. Hetzelfde IP-adres, dezelfde poorten, dezelfde paden in de containers en dezelfde gebruiker (uid en gid 568). Alle data van de apps staat op de ZFS-pools, niet in de containers. Debian 13 levert OpenZFS 2.3, dezelfde versie als TrueNAS, dus de pools gaan mee zonder upgrade. Dat laatste is belangrijk: zolang je geen zpool upgrade doet, kun je altijd terug.

## Eerste poging: de installer blind starten

De voor de hand liggende route was de Debian-installer eenmalig laten starten via een UEFI-opstartitem en hopen dat hij met een voorgeprogrammeerd antwoordbestand vanzelf zijn werk deed. Dat ging mis: de installer kwam niet op het netwerk, en zonder scherm is niet te zien waarom. Pas na een paar keer hard uit- en aanzetten startte TrueNAS weer. Opstarten via het netwerk viel ook af, want dat staat uit in het BIOS, en het BIOS bereik je alleen met een scherm.

Les één: blind iets proberen in het opstartpad van een machine zonder scherm doe je één keer. Daarna bedenk je een route waarbij de firmware niets hoeft te weten.

## De route die wel werkte

Het idee: laat TrueNAS gewoon opstarten zoals altijd, en spring vanuit het draaiende systeem naar Debian. Linux kan dat met kexec: je laadt een nieuwe kernel in het geheugen en start die direct, zonder de firmware en zonder de opstartvolgorde aan te raken. Gaat het mis, dan brengt uit- en aanzetten TrueNAS gewoon terug.

1. **Een complete Debian-image bouwen, geen installer.** Op de werkplek bouwt een script met debootstrap in een container een kant-en-klare Debian 13: kernel, ZFS, Docker, SSH met onze sleutel, netwerk via DHCP op het MAC-adres van de NAS. Ook de SSH-host-keys en de ZFS-hostid van TrueNAS gaan erin, zodat SSH niet over een andere server klaagt en ZFS de pools als die van dezelfde machine ziet. De bootloader komt alleen op het pad voor verwisselbare media; de opstartvariabelen in de firmware blijven onaangeroerd.
2. **Eerst testen in een virtuele machine.** De image start in QEMU met UEFI voordat hij ooit in de NAS komt.
3. **Op een USB-stick zetten en controleren.** Na het schrijven vergelijkt het script de stick byte voor byte met de image.
4. **Vanuit TrueNAS naar de stick springen.** Kernel en initramfs van de stick laden met kexec en starten. Een halve minuut later draaide Debian, op dezelfde NAS, met de schijven er gewoon aan.

```bash
mount /dev/disk/by-uuid/<root-van-de-stick> /mnt/stick
kexec -l /mnt/stick/boot/vmlinuz --initrd=/mnt/stick/boot/initrd.img \
      --append="root=UUID=<root-van-de-stick> ro"
systemctl kexec
```
5. **De pools importeren.** Hier zat de eerste verrassing: de mountpoints van de datasets zijn relatief, en TrueNAS importeert de pools met een altroot van /mnt. Debian moet dat precies zo doen, anders komt alles op de verkeerde plek. Een kleine systemd-service regelt dat nu bij het opstarten, en Docker en NFS wachten erop.

```bash
zpool import -N -R /mnt storage
zpool import -N -R /mnt apps
zfs mount -a
```
6. **De apps overzetten.** Een script maakt van de compose-bestanden die TrueNAS genereert gewone compose-bestanden: zonder de hulpcontainer die rechten zet, met dezelfde images, poorten en paden.
7. **Naar de interne NVMe verhuizen.** Draaien vanaf een stick is geen eindstation. De oude TrueNAS-opstartpartitie werd ext4 en kreeg een kopie van het systeem. Debian's bootloader kwam op precies het pad waar het bestaande opstartitem in de firmware al naar wees. Zo hoefde er in de firmware niets te veranderen. Voor de echte herstart startten we de NVMe eerst in QEMU op de NAS zelf, met dat exacte opstartpad.

```bash
grub-install --target=x86_64-efi --efi-directory=/boot/efi \
    --bootloader-id=debian --uefi-secure-boot --no-nvram
```

Daarna één echte herstart, en de NAS kwam op Debian terug.

## Wat er misging

Een overstap zonder hobbels bestaat niet, en de hobbels zijn het leerzaamste deel.

- **De eerste USB-stick werd te heet.** Een kleine stick die tijdens het installeren van pakketten vol in gebruik was, gaf I/O-fouten. Oplossing: alle pakketten vooraf in de image zetten, zodat er op de NAS niets meer geïnstalleerd hoeft te worden, en een stick met betere koeling.
- **Een onderbroken schrijfactie, verborgen door een reparatie.** Een schrijfactie naar een stick werd halverwege afgebroken, en een filesystem-check met automatisch repareren maakte daarna het bestandssysteem weer "schoon". Dat verbergt juist dat de kopie kapot is. Sindsdien: na elke schrijfactie byte voor byte vergelijken, en een check alleen in alleen-lezen-modus.
- **Docker publiceerde geen poorten.** Twee oorzaken tegelijk: het iptables-pakket ontbrak in de minimale image, en de netwerkconfiguratie koppelde zich aan elke ethernet-interface, ook aan de virtuele interfaces van Docker. Nu matcht die alleen nog op de echte netwerkkaart.
- **Rechten op nieuwe volumes.** TrueNAS zette met een hulpcontainer de eigenaar van nieuwe Docker-volumes goed. Zonder die container waren ze van root, en Jellyfin weigerde te starten tot het transcode-volume de juiste eigenaar had.
- **Een DNS-lus.** De NAS vroeg DNS aan de router, en de router stuurt alles door naar de DNS-server die op de NAS zelf draait. Prima zolang die draait, maar bij het ophalen van een nieuw image niet. De NAS gebruikt nu zelf publieke resolvers.

## Het resultaat

De NAS draait Debian 13 vanaf de interne NVMe. Alle tien de containers zijn gezond, de GPU doet het transcoderen voor Plex en Jellyfin, NFS werkt, en de synchronisatie met Google Drive, de maandelijkse scrubs en de nachtelijke SMART-tests zijn systemd-timers geworden. Mocht het ooit nodig zijn, dan staat er een volledige kopie van de oude TrueNAS-opstartschijf op de pool.

Wat ontbreekt is een prettige beheeromgeving. Cockpit doet het, maar het is erg basaal, en ZFS, apps en shares zitten verspreid over losse plugins en tools. Daar beginnen we nu aan: byonas, Build Your Own NAS. Een open source beheerpaneel voor een NAS op gewone Debian, dat niets overneemt wat Debian al goed doet. In het volgende bericht: wat byonas moet worden, en wat het juist niet wordt.
