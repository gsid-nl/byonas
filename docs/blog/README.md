# Blog series on gsid.nl

Drafts of the byonas series for https://gsid.nl/en/blog, in English so it reaches more than a Dutch
audience. A draft lives here as markdown in the format of `md2ceems.py`; after review it goes into
CeeMS as an unpublished article, and is published from there.

Everything above the first `---` in a draft is notes and is not published; the H1 becomes the title.
Code blocks with a language after the backticks (```go, ```bash, ```yaml) become highlighted blocks
on the site; the language can still be changed in the CeeMS editor.

## How I write them

- First person singular ("I"), never "we": it is my NAS and my build.
- Every step worth reading about gets a post, including what went wrong.
- No internal IP addresses, customer hostnames or passwords in a post.
- Every post has a card on the byonas board: draft in Review, Done once published.

## Series

1. From TrueNAS to plain Debian, without a screen (draft: 01-truenas-to-debian.md)
2. Why byonas: what Cockpit and Dockge don't do
3. The design: a small root daemon and an unprivileged web side
4. Developing against ZFS without risking your data
5. Pools, datasets and snapshots in the browser
6. Managing Docker Compose apps without Dockge
7. Alerts that actually arrive
8. Logging in to your own NAS with passkeys
