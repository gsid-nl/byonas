package nextcloud

// templates are the stack's files, besides .env and the secret. They are
// meant to be read and changed by hand as well: a plain compose stack.
var templates = map[string]file{
	"compose.yaml": {0o644, `# Nextcloud, set up by byonas. A plain compose file: it runs without byonas
# too. The passwords are in .env and secrets/, next to this file; the
# certificate in certs/, which byonas renews.
#
# Nextcloud goes up one major version at a time: change {{index .Images "app"}}
# to the next major only after this one runs, and read its release notes.
services:
  nextcloud:
    image: {{index .Images "app"}}
    restart: unless-stopped
    # Joins www-data to the groups below (group_add), then the image's own
    # start: see byonas/join-groups.sh.
    entrypoint: ["/byonas/join-groups.sh", "/entrypoint.sh"]
    command: ["apache2-foreground"]
    depends_on:
      db:
        condition: service_healthy
      redis:
        condition: service_started
    environment:
      MYSQL_HOST: db
      MYSQL_DATABASE: nextcloud
      MYSQL_USER: nextcloud
      MYSQL_PASSWORD: ${DB_PASSWORD}
      REDIS_HOST: redis
      REDIS_HOST_PASSWORD: ${REDIS_PASSWORD}
      NEXTCLOUD_ADMIN_USER: ${ADMIN_USER}
      NEXTCLOUD_ADMIN_PASSWORD_FILE: /run/secrets/admin_password
      NEXTCLOUD_TRUSTED_DOMAINS: ${NEXTCLOUD_HOST}
      OVERWRITEPROTOCOL: https
      # Only the proxy reaches Nextcloud: it is not published.
      TRUSTED_PROXIES: 10.0.0.0/8 172.16.0.0/12 192.168.0.0/16
      PHP_UPLOAD_LIMIT: 16G
      PHP_MEMORY_LIMIT: 1G
    secrets:
      - admin_password
    volumes:
      - {{.HTML}}:/var/www/html
      - {{.Data}}:/var/www/html/data
      - ./hooks:/docker-entrypoint-hooks.d/post-installation:ro
      - ./byonas:/byonas:ro

  # Nextcloud's background jobs, every 5 minutes.
  cron:
    image: {{index .Images "app"}}
    restart: unless-stopped
    entrypoint: ["/byonas/join-groups.sh", "/cron.sh"]
    depends_on:
      - nextcloud
    volumes:
      - {{.HTML}}:/var/www/html
      - {{.Data}}:/var/www/html/data
      - ./byonas:/byonas:ro

  db:
    image: {{index .Images "db"}}
    restart: unless-stopped
    command: --transaction-isolation=READ-COMMITTED
    environment:
      MARIADB_RANDOM_ROOT_PASSWORD: "1"
      MARIADB_DATABASE: nextcloud
      MARIADB_USER: nextcloud
      MARIADB_PASSWORD: ${DB_PASSWORD}
      MARIADB_AUTO_UPGRADE: "1"
    volumes:
      - {{.DB}}:/var/lib/mysql
      # byonas dumps the database here before an update.
      - {{.Dumps}}:/dumps
    healthcheck:
      test: ["CMD", "healthcheck.sh", "--connect", "--innodb_initialized"]
      interval: 10s
      timeout: 5s
      retries: 30

  # A cache and Nextcloud's file locks: nothing to keep.
  redis:
    image: {{index .Images "redis"}}
    restart: unless-stopped
    command: redis-server --requirepass ${REDIS_PASSWORD} --save "" --appendonly no

  # HTTPS on a port of its own: 443 is byonas's.
  proxy:
    image: {{index .Images "proxy"}}
    restart: unless-stopped
    depends_on:
      - nextcloud
    ports:
      - "{{.Port}}:443"
    volumes:
      - ./Caddyfile:/etc/caddy/Caddyfile:ro
      - ./certs:/certs:ro

secrets:
  admin_password:
    file: ./secrets/admin_password
`},

	"Caddyfile": {0o644, `# The way in to Nextcloud, set up by byonas: HTTPS with the certificate in
# certs/. byonas renews it and restarts this proxy to load it.
{
	admin off
	auto_https disable_redirects
	servers {
		# HTTP/3 would be offered on the container's port, not the NAS's.
		protocols h1 h2
	}
}

https://{{.Host}} {
	tls /certs/fullchain.pem /certs/privkey.pem
	header Strict-Transport-Security "max-age=31536000"
	redir /.well-known/carddav /remote.php/dav/ 301
	redir /.well-known/caldav /remote.php/dav/ 301
	reverse_proxy nextcloud:80
}
`},

	"byonas/join-groups.sh": {0o755, `#!/bin/sh
# Set up by byonas. Docker gives the groups of group_add (the groups of
# the NAS folders in Nextcloud) to the container's first process only;
# Apache and cron switch to www-data with the groups /etc/group gives it.
# So each of those groups goes into /etc/group with www-data in it, and
# then the image's own entrypoint runs.
set -e
for gid in $(id -G); do
	[ "$gid" = 0 ] && continue
	name=$(getent group "$gid" | cut -d: -f1)
	if [ -z "$name" ]; then
		name="nas$gid"
		groupadd -g "$gid" "$name"
	fi
	usermod -a -G "$name" www-data
done
exec "$@"
`},

	"hooks/byonas.sh": {0o755, `#!/bin/sh
# Run once by the nextcloud image, as www-data, right after Nextcloud
# installed itself. Set up by byonas.
set -e
occ() { php /var/www/html/occ "$@"; }
# The cron container runs the background jobs.
occ background:cron
# Heavy background jobs at night (UTC).
occ config:system:set maintenance_window_start --type=integer --value=1
# For the NAS's own folders as external storage.
occ app:enable files_external
# New files 664, folders 775: what Nextcloud writes in a NAS folder stays
# changeable for its group (SMB, NFS). Its own data folder is 0770.
occ config:system:set localstorage.umask --type=integer --value=2
`},
}
