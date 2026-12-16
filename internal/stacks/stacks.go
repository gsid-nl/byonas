// Package stacks manages Docker Compose stacks the way Dockge keeps them: one
// directory per stack in /opt/stacks, holding its compose file. byonas adds
// no files of its own, so every stack stays usable with plain docker compose,
// and a machine that ran Dockge needs no migration.
//
// What runs is read from the Docker socket (one call for all containers);
// changes go through docker compose itself, so they mean exactly what they
// mean on the command line. Anything that can take long (pulling images)
// runs as a job in the background: the request returns at once, and the
// stack shows the job and its output until the next one.
package stacks

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// Dir is where the stacks live.
const Dir = "/opt/stacks"

// DockerSocket is the Docker Engine API.
const DockerSocket = "/var/run/docker.sock"

// composeFiles are the names docker compose looks for, in its order.
var composeFiles = []string{"compose.yaml", "compose.yml", "docker-compose.yaml", "docker-compose.yml"}

// stackName is what Dockge allows and docker compose keeps as the project
// name unchanged: lower case, digits, - and _.
var stackName = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,62}$`)

// ValidName reports whether name can be a stack.
func ValidName(name string) bool { return stackName.MatchString(name) }

// Stack is one compose project.
type Stack struct {
	Name string `json:"name"`
	// Dir is the stack's directory; File its compose file, "" if it has
	// none (yet).
	Dir  string `json:"dir"`
	File string `json:"file,omitempty"`
	// Managed is false for a compose project running from elsewhere than
	// /opt/stacks: shown, but byonas does not touch it.
	Managed bool `json:"managed"`
	// State is running (all containers up, or restarting), partial,
	// stopped (containers exist, none runs) or down (no containers).
	State      string      `json:"state"`
	Containers []Container `json:"containers"`
	// Problems are containers that restart over and over, are unhealthy,
	// or stopped with an error while the rest runs.
	Problems []string `json:"problems"`
	// Access is what the services may do on the NAS beyond their own
	// containers, read from the compose file.
	Access []Access `json:"access,omitempty"`
	// Graphics are the graphics chips the services have, from the same file.
	Graphics []Graphics `json:"graphics,omitempty"`
	Job      *Job       `json:"job,omitempty"`
}

// Container is one container of a stack.
type Container struct {
	Name    string `json:"name"`
	Service string `json:"service"`
	// Image is the image as the compose file names it; Version what the
	// image says its version is, "" when it does not say.
	Image   string `json:"image"`
	Version string `json:"version,omitempty"`
	State   string `json:"state"`  // running, exited, restarting, paused, created, dead
	Status  string `json:"status"` // Docker's own words: "Up 3 hours (healthy)"
	// Started is when the container last started, Finished when it last
	// stopped, in unix seconds; 0 when not known or when it never did.
	Started  int64    `json:"started,omitempty"`
	Finished int64    `json:"finished,omitempty"`
	Health   string   `json:"health,omitempty"`
	Ports    []string `json:"ports"` // published ports: "8080->80/tcp"
	// Endpoints are the addresses a reverse proxy (Traefik, Caddy) serves
	// the container on, read from the container's labels.
	Endpoints []string `json:"endpoints"`
	// Memory in bytes and CPU in percent of one core, while it runs;
	// MemoryLimit is 0 without a limit. CPU is left out until there are two
	// readings to compare.
	Memory      int64    `json:"memory,omitempty"`
	MemoryLimit int64    `json:"memory_limit,omitempty"`
	CPU         *float64 `json:"cpu,omitempty"`
	// Update says whether the registry has a newer image: see the Update*
	// constants. UpdateError says why a check failed; Checked is when the
	// registry was last asked.
	Update      string `json:"update"`
	UpdateError string `json:"update_error,omitempty"`
	Checked     int64  `json:"checked,omitempty"`

	id, imageID string
}

const (
	labelProject = "com.docker.compose.project"
	labelService = "com.docker.compose.service"
	labelDir     = "com.docker.compose.project.working_dir"
)

var exitedWith = regexp.MustCompile(`^Exited \((\d+)\)`)

// build joins the stack directories with the containers Docker runs.
// dirs maps a stack name to its compose file ("" for none).
func build(root string, dirs map[string]string, containers []rawContainer) []Stack {
	byName := map[string]*Stack{}
	for name, file := range dirs {
		byName[name] = &Stack{Name: name, Dir: filepath.Join(root, name), File: file, Managed: true}
	}
	for _, c := range containers {
		project := c.Labels[labelProject]
		if project == "" {
			continue
		}
		s, ok := byName[project]
		if !ok || (c.Labels[labelDir] != "" && c.Labels[labelDir] != s.Dir) {
			// A project of the same name elsewhere is not this stack.
			key := project
			if ok {
				key = project + "@" + c.Labels[labelDir]
			}
			if s, ok = byName[key]; !ok {
				s = &Stack{Name: project, Dir: c.Labels[labelDir]}
				byName[key] = s
			}
		}
		s.Containers = append(s.Containers, container(c))
	}

	list := make([]Stack, 0, len(byName))
	for _, s := range byName {
		finish(s)
		list = append(list, *s)
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].Managed != list[j].Managed {
			return list[i].Managed
		}
		return list[i].Name < list[j].Name
	})
	return list
}

func container(c rawContainer) Container {
	out := Container{
		Service: c.Labels[labelService], Image: c.Image, State: c.State, Status: c.Status, Ports: []string{},
		Endpoints: endpoints(c.Labels), Update: UpdateUnchecked, id: c.ID, imageID: c.ImageID,
	}
	if len(c.Names) > 0 {
		out.Name = strings.TrimPrefix(c.Names[0], "/")
	}
	switch {
	case strings.Contains(c.Status, "(unhealthy)"):
		out.Health = "unhealthy"
	case strings.Contains(c.Status, "(healthy)"):
		out.Health = "healthy"
	case strings.Contains(c.Status, "(health: starting)"):
		out.Health = "starting"
	}
	seen := map[string]bool{}
	for _, p := range c.Ports {
		if p.PublicPort == 0 {
			continue
		}
		s := fmt.Sprintf("%d->%d/%s", p.PublicPort, p.PrivatePort, p.Type)
		if !seen[s] { // once for IPv4 and once for IPv6
			seen[s] = true
			out.Ports = append(out.Ports, s)
		}
	}
	return out
}

// finish works out a stack's state and problems.
func finish(s *Stack) {
	s.Problems = []string{}
	if s.Containers == nil {
		s.Containers = []Container{}
	}
	sort.Slice(s.Containers, func(i, j int) bool { return s.Containers[i].Name < s.Containers[j].Name })
	// A restarting container is one Docker means to run: it counts as up,
	// and shows as a problem below.
	running := 0
	for _, c := range s.Containers {
		if c.State == "running" || c.State == "restarting" {
			running++
		}
	}
	switch {
	case len(s.Containers) == 0:
		s.State = "down"
	case running == len(s.Containers):
		s.State = "running"
	case running == 0:
		s.State = "stopped"
	default:
		s.State = "partial"
	}
	for _, c := range s.Containers {
		switch {
		case c.State == "restarting":
			s.Problems = append(s.Problems, fmt.Sprintf("%s keeps restarting", c.Name))
		case c.Health == "unhealthy":
			s.Problems = append(s.Problems, fmt.Sprintf("%s is unhealthy", c.Name))
		case running > 0 && c.State == "exited":
			if m := exitedWith.FindStringSubmatch(c.Status); m != nil && m[1] != "0" {
				s.Problems = append(s.Problems, fmt.Sprintf("%s stopped with exit code %s", c.Name, m[1]))
			}
		}
	}
}

// readDirs lists the stack directories under root with their compose file.
func readDirs(root string) (map[string]string, error) {
	entries, err := os.ReadDir(root)
	if errors.Is(err, os.ErrNotExist) {
		return map[string]string{}, nil
	}
	if err != nil {
		return nil, err
	}
	dirs := map[string]string{}
	for _, e := range entries {
		if !e.IsDir() || !ValidName(e.Name()) {
			continue
		}
		dirs[e.Name()] = composeFile(filepath.Join(root, e.Name()))
	}
	return dirs, nil
}

// composeFile is the compose file in dir, "" when there is none.
func composeFile(dir string) string {
	for _, f := range composeFiles {
		if fi, err := os.Lstat(filepath.Join(dir, f)); err == nil && fi.Mode().IsRegular() {
			return f
		}
	}
	return ""
}
