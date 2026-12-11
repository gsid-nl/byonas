# make test   go vet and go test
# make web    build the Vue app into web/dist (embedded into byonas-web)
# make deb    the .deb in build/, web app included
#
# Development, in two terminals (byonasd as yourself: read-only zpool calls
# work without root on Debian, writes will not):
#   make dev-daemon
#   make dev-web          then open http://localhost:8090 (passkeys work on localhost)
# For live reload of the app, a third: cd web && npm run dev (port 5203).

DEV_SOCKET ?= $(or $(XDG_RUNTIME_DIR),/tmp)/byonasd-dev.sock
DEV_STATE ?= $(HOME)/.local/state/byonas-dev

.PHONY: test web deb clean dev-daemon dev-web

test:
	go vet ./...
	go test ./...

web/node_modules: web/package-lock.json
	cd web && npm ci --no-fund --no-audit
	touch $@

web: web/node_modules
	cd web && npm run build

deb: web
	scripts/build-deb.sh

clean:
	rm -rf build
	find web/dist -mindepth 1 ! -name .keep -delete

dev-daemon:
	go run ./cmd/byonasd -socket $(DEV_SOCKET)

dev-web:
	mkdir -p $(DEV_STATE)
	go run ./cmd/byonas-web -listen 127.0.0.1:8090 -socket $(DEV_SOCKET) -state-dir $(DEV_STATE)
