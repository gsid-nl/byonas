# Blog series on gsid.nl

Drafts of the byonas series for https://gsid.nl/en/blog, in English so it reaches more than a Dutch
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

## Series

1. Build Your Own NAS: a control panel for plain Debian (draft: 01-a-control-panel-for-plain-debian.md)
2. Build Your Own NAS: where byonas stands (draft: 02-where-byonas-stands.md), an interim report on
   everything up to NFS shares; the posts below go deeper on each part
3. The skeleton: a root daemon, a socket and a first screen
4. Developing against ZFS without risking your data
5. Pools, datasets and snapshots in the browser
6. Docker Compose apps without Dockge
7. Alerts that actually arrive
8. Logging in to your own NAS with passkeys
9. Shipping it as one .deb
