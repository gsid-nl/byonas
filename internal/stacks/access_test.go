package stacks

import (
	"fmt"
	"strings"
	"testing"
)

func TestComposeAccess(t *testing.T) {
	for _, tc := range []struct {
		yaml string
		want string
	}{
		{"services:\n  web:\n    image: nginx\n    volumes:\n      - /tank/media:/media:ro\n      - data:/data\n", ""},
		{"services:\n  web:\n    privileged: true\n", "web full runs privileged: it can do anything root can on the NAS"},
		{"services:\n  p:\n    volumes:\n      - /var/run/docker.sock:/var/run/docker.sock\n", "p full controls Docker (/var/run/docker.sock), and with it the whole NAS"},
		{"services:\n  p:\n    volumes:\n      - type: bind\n        source: /run/docker.sock\n        target: /s\n", "p full controls Docker (/run/docker.sock), and with it the whole NAS"},
		{"services:\n  b:\n    volumes:\n      - /:/host:ro\n", "b full sees every file of the NAS (/)"},
		{"services:\n  b:\n    volumes:\n      - /etc/ssh/:/x\n      - /etcetera:/y\n", "b full sees the system folder /etc/ssh"},
		{"services:\n  b:\n    volumes:\n      - /x/../etc:/x\n", "b full sees the system folder /etc"},
		{"services:\n  b:\n    volumes:\n      - /etc\n", ""},
		{"services:\n  b:\n    pid: host\n", "b full sees and can signal every process on the NAS (pid: host)"},
		{"services:\n  b:\n    cap_add: [NET_ADMIN]\n", "b note has extra powers: NET_ADMIN"},
		{"services:\n  b:\n    cap_add: [net_admin, CAP_SYS_ADMIN]\n", "b full has extra powers: NET_ADMIN, SYS_ADMIN"},
		{"services:\n  b:\n    security_opt: [\"seccomp:unconfined\", \"no-new-privileges:true\"]\n", "b full runs without the kernel's limits on containers (seccomp:unconfined)"},
		{"services:\n  b:\n    network_mode: host\n", "b note uses the NAS's network directly, not just the ports it publishes"},
		{"services:\n  b:\n    devices:\n      - /dev/dri:/dev/dri\n      - source: /dev/ttyUSB0\n        target: /dev/ttyUSB0\n", "b note uses the devices /dev/dri, /dev/ttyUSB0"},
		{"services:\n  z:\n    privileged: true\n  a:\n    network_mode: host\n", "a note uses the NAS's network directly, not just the ports it publishes; z full runs privileged: it can do anything root can on the NAS"},
		{"not: [valid", ""},
	} {
		var got []string
		for _, a := range composeAccess([]byte(tc.yaml)) {
			kind := "note"
			if a.Full {
				kind = "full"
			}
			got = append(got, fmt.Sprintf("%s %s %s", a.Service, kind, a.What))
		}
		if g := strings.Join(got, "; "); g != tc.want {
			t.Errorf("%q:\n got %s\nwant %s", tc.yaml, g, tc.want)
		}
	}
}
