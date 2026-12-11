# Blogserie op gsid.nl

Concepten van de byonas-serie voor https://gsid.nl/blog, in het Nederlands. Een concept staat hier
als markdown; na review gaat het via `python3 /home/gesmit/develop/gsid/md2ceems.py <bestand>` naar
HTML om in CeeMS te plakken. Publiceren in CeeMS doet Guido.

Alles boven de eerste `---` in een concept is toelichting en gaat niet mee; de H1 wordt de titel.
Codeblokken met een taal na de backticks (```go, ```bash, ```yaml) worden gekleurde blokken op de site;
de taal blijft in de CeeMS-editor te wijzigen.

## Werkwijze

- Elke stap die het lezen waard is krijgt een bericht, ook wat misging.
- Geen interne IP-adressen, hostnamen van klanten of wachtwoorden in een bericht.
- Elk bericht heeft een kaart op het byonas-board: concept in Review, na publicatie naar Done.

## Serie

1. Van TrueNAS naar kale Debian, zonder scherm (concept: 01-truenas-naar-debian.md)
2. Waarom byonas: wat Cockpit en Dockge niet doen
3. Het ontwerp: een kleine root-daemon en een webkant zonder rechten
4. Ontwikkelen tegen ZFS zonder je data te riskeren
5. Pools, datasets en snapshots in de browser
6. Docker Compose-apps beheren zonder Dockge
7. Meldingen die echt aankomen
8. Inloggen met passkeys op je eigen NAS
