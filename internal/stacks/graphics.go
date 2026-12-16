package stacks

import (
	"slices"
	"strings"
)

// Graphics is a graphics chip a service has. Device is its render node
// (/dev/dri/renderD128), /dev/dri for all of them, the UUID or number of an
// NVIDIA card, or nvidia when the file does not say which card.
type Graphics struct {
	Service string `json:"service"`
	Device  string `json:"device"`
}

// composeGraphics reads from a compose file which graphics chips each
// service has.
func composeGraphics(data []byte) []Graphics {
	names, services := composeServices(data)
	var out []Graphics
	for _, n := range names {
		s := services[n]
		var devs []string
		for _, d := range s.Devices {
			if src := strings.TrimSuffix(deviceSource(d), "/"); isRender(src) {
				devs = append(devs, src)
			}
		}
		for _, d := range append(devs, nvidiaCards(s)...) {
			out = append(out, Graphics{Service: n, Device: d})
		}
	}
	return out
}

// isRender says whether a device is a chip's render node, or the folder with
// all of them.
func isRender(src string) bool {
	return src == "/dev/dri" || strings.HasPrefix(src, "/dev/dri/renderD")
}

// isCDI says whether a device is an NVIDIA card by its CDI name.
func isCDI(src string) bool { return strings.HasPrefix(src, "nvidia.com/gpu=") }

// isGraphics says whether a device is a graphics chip, in any of its nodes.
func isGraphics(src string) bool {
	return src == "/dev/dri" || strings.HasPrefix(src, "/dev/dri/") || isCDI(src)
}

// nvidiaCards are the NVIDIA cards a service has through NVIDIA's container
// toolkit, in any of the ways a compose file can ask for them.
func nvidiaCards(s composeService) []string {
	var out []string
	for _, d := range s.Deploy.Resources.Reservations.Devices {
		if d.Driver != "nvidia" && (d.Driver != "" || !slices.Contains(d.Capabilities, "gpu")) {
			continue
		}
		if len(d.DeviceIDs) == 0 {
			out = append(out, "nvidia")
		}
		out = append(out, d.DeviceIDs...)
	}
	cdi := slices.ContainsFunc(s.Devices, func(d any) bool { return isCDI(deviceSource(d)) })
	if s.Runtime == "nvidia" || s.GPUs != nil || cdi {
		out = append(out, "nvidia")
	}
	slices.Sort(out)
	return slices.Compact(out)
}
