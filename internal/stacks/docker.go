package stacks

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"syscall"
	"time"

	"github.com/gsid-nl/byonas/internal/rpc"
)

// The Docker Engine API, over its unix socket. byonas reads from it; every
// change goes through docker compose.

type rawContainer struct {
	ID      string            `json:"Id"`
	Names   []string          `json:"Names"`
	Image   string            `json:"Image"`
	ImageID string            `json:"ImageID"`
	State   string            `json:"State"`
	Status  string            `json:"Status"`
	Labels  map[string]string `json:"Labels"`
	Ports   []struct {
		IP          string `json:"IP"`
		PrivatePort int    `json:"PrivatePort"`
		PublicPort  int    `json:"PublicPort"`
		Type        string `json:"Type"`
	} `json:"Ports"`
}

// rawImage is an image as GET /images/json lists it.
type rawImage struct {
	ID          string            `json:"Id"`
	RepoTags    []string          `json:"RepoTags"`
	RepoDigests []string          `json:"RepoDigests"`
	Labels      map[string]string `json:"Labels"`
}

func dockerGet(ctx context.Context, socket, path string, v any) error {
	client := &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", socket)
		},
	}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://docker"+path, nil)
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if errors.Is(err, syscall.ENOENT) || errors.Is(err, syscall.ECONNREFUSED) {
		return rpc.Unavailable("Docker is not installed or not running")
	}
	if err != nil {
		return fmt.Errorf("docker: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		var e struct {
			Message string `json:"message"`
		}
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		if json.Unmarshal(b, &e) != nil || e.Message == "" {
			e.Message = resp.Status + ": " + string(b)
		}
		return errors.New(strings.TrimSpace(e.Message))
	}
	if err := json.NewDecoder(resp.Body).Decode(v); err != nil {
		return fmt.Errorf("docker: %w", err)
	}
	return nil
}

// containers asks Docker for every container of a compose project.
func containers(ctx context.Context, socket string) ([]rawContainer, error) {
	filters, _ := json.Marshal(map[string][]string{"label": {labelProject}})
	var list []rawContainer
	err := dockerGet(ctx, socket, "/containers/json?all=1&filters="+url.QueryEscape(string(filters)), &list)
	return list, err
}

// images lists the images on this machine.
func images(ctx context.Context, socket string) ([]rawImage, error) {
	var list []rawImage
	err := dockerGet(ctx, socket, "/images/json", &list)
	return list, err
}

// imageEnv returns the environment an image sets: many official images
// name their version there (NGINX_VERSION=1.27.3).
func imageEnv(ctx context.Context, socket, id string) ([]string, error) {
	var img struct {
		Config struct {
			Env []string `json:"Env"`
		} `json:"Config"`
	}
	err := dockerGet(ctx, socket, "/images/"+url.PathEscape(id)+"/json", &img)
	return img.Config.Env, err
}

// containerImage returns the image a container was created from, as its
// compose file names it. The list of containers shows an image ID instead
// once the name points to a newer image.
func containerImage(ctx context.Context, socket, id string) (string, error) {
	var c struct {
		Config struct {
			Image string `json:"Image"`
		} `json:"Config"`
	}
	err := dockerGet(ctx, socket, "/containers/"+url.PathEscape(id)+"/json", &c)
	return c.Config.Image, err
}

// containerTimes returns when a container last started and last stopped,
// in unix seconds.
func containerTimes(ctx context.Context, socket, id string) (started, finished int64, err error) {
	var c struct {
		State struct {
			StartedAt  time.Time `json:"StartedAt"`
			FinishedAt time.Time `json:"FinishedAt"`
		} `json:"State"`
	}
	if err := dockerGet(ctx, socket, "/containers/"+url.PathEscape(id)+"/json", &c); err != nil {
		return 0, 0, err
	}
	return unixOrZero(c.State.StartedAt), unixOrZero(c.State.FinishedAt), nil
}

// unixOrZero is 0 for the time Docker gives what never happened
// (0001-01-01T00:00:00Z).
func unixOrZero(t time.Time) int64 {
	if t.Year() < 2000 {
		return 0
	}
	return t.Unix()
}

// remoteDigest asks the registry, through Docker and with its logins, for
// the digest an image name points to now.
func remoteDigest(ctx context.Context, socket, ref string) (string, error) {
	var d struct {
		Descriptor struct {
			Digest string `json:"digest"`
		} `json:"Descriptor"`
	}
	if err := dockerGet(ctx, socket, "/distribution/"+ref+"/json", &d); err != nil {
		return "", err
	}
	if d.Descriptor.Digest == "" {
		return "", errors.New("the registry gave no digest")
	}
	return d.Descriptor.Digest, nil
}
