// Copyright 2026 Blink Labs Software
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package pkgmgr

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	dockerclient "github.com/moby/moby/client"
)

func dockerTestService(t *testing.T, handler http.HandlerFunc) *DockerService {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	c, err := dockerclient.New(dockerclient.WithHost("tcp://"+srv.Listener.Addr().String()), dockerclient.WithAPIVersion("1.48"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return &DockerService{client: c, ContainerName: "node", Image: "node:test", logger: slog.New(slog.DiscardHandler)}
}

func TestDockerCreateRequest(t *testing.T) {
	service := dockerTestService(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.Method + " " + r.URL.Path {
		case "POST /v1.48/images/create":
			if r.URL.Query().Get("tag") != "test" {
				t.Errorf("pull query = %s", r.URL.RawQuery)
			}
			fmt.Fprintln(w, `{"status":"downloaded"}`)
		case "POST /v1.48/containers/create":
			var request struct {
				Image        string
				Env          []string
				ExposedPorts map[string]struct{}
				HostConfig   struct {
					Binds        []string
					PortBindings map[string][]struct {
						HostIP   string `json:"HostIp"`
						HostPort string
					}
					RestartPolicy struct{ Name string }
				}
			}
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
				t.Error(err)
				return
			}
			if r.URL.Query().Get("name") != "node" || request.Image != "node:test" || !slices.Equal(request.Env, []string{"A=1", "Z=2"}) ||
				!slices.Equal(request.HostConfig.Binds, []string{"/tmp/data:/data:ro"}) || request.HostConfig.RestartPolicy.Name != "unless-stopped" {
				t.Errorf("create request = %+v", request)
			}
			udp := request.HostConfig.PortBindings["3001/udp"]
			if len(udp) != 2 || udp[0].HostIP != "127.0.0.1" || udp[0].HostPort != "4001" || udp[1].HostIP != "::1" || udp[1].HostPort != "4002" {
				t.Errorf("UDP bindings = %+v", udp)
			}
			for _, p := range []string{"3001/udp", "3002/tcp", "3003/tcp"} {
				if _, ok := request.ExposedPorts[p]; !ok || len(request.HostConfig.PortBindings[p]) == 0 {
					t.Errorf("missing port %s", p)
				}
			}
			w.WriteHeader(http.StatusCreated)
			fmt.Fprintln(w, `{"Id":"created"}`)
		default:
			t.Errorf("unexpected request %s", r.URL)
			w.WriteHeader(http.StatusNotFound)
		}
	})
	service.Env = map[string]string{"Z": "2", "A": "1"}
	service.Binds = []string{"/tmp/data:/data:ro"}
	service.Ports = []string{"127.0.0.1:4001:3001/udp", "[::1]:4002:3001/udp", "4003-4004:3002-3003"}
	if err := service.Create(); err != nil {
		t.Fatal(err)
	}
	if service.ContainerId != "created" {
		t.Fatalf("container ID = %q", service.ContainerId)
	}
}

func TestDockerPullErrorPreventsCreate(t *testing.T) {
	service := dockerTestService(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1.48/images/create" {
			t.Errorf("unexpected request %s", r.URL)
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintln(w, `{"errorDetail":{"message":"pull rejected"}}`)
	})
	if err := service.Create(); err == nil || !strings.Contains(err.Error(), "pull rejected") {
		t.Fatalf("pull error = %v", err)
	}
}

func TestDockerInspectAndLogs(t *testing.T) {
	service := dockerTestService(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1.48/containers/id/json":
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprintln(w, `{"Name":"/node","State":{"Running":true},"Config":{"Image":"node:test","Env":["A=1=2","UNSET"]},
  "NetworkSettings":{"Ports":{"3001/udp":[{"HostIp":"127.0.0.1","HostPort":"4001"},{"HostIp":"::1","HostPort":"4002"}],"3002/tcp":null}}}`)
		case "/v1.48/containers/node/logs":
			w.Header().Set("Content-Type", "application/vnd.docker.multiplexed-stream")
			io.WriteString(w, "\x01\x00\x00\x00\x00\x00\x00\x03out\x02\x00\x00\x00\x00\x00\x00\x03err")
		default:
			t.Errorf("unexpected request %s", r.URL)
			w.WriteHeader(http.StatusNotFound)
		}
	})
	service.ContainerId = "id"
	if err := service.refresh(); err != nil {
		t.Fatal(err)
	}
	if service.Env["A"] != "1=2" || !slices.Equal(service.Ports, []string{"127.0.0.1:4001:3001/udp", "[::1]:4002:3001/udp"}) {
		t.Errorf("environment %v, ports %v", service.Env, service.Ports)
	}
	if started, err := service.Start(); err != nil || started {
		t.Fatalf("start on running container = %v, %v", started, err)
	}
	var out, stderr bytes.Buffer
	if err := service.Logs(false, "all", &out, &stderr); err != nil {
		t.Fatal(err)
	}
	if out.String() != "out" || stderr.String() != "err" {
		t.Fatalf("got stdout %q stderr %q", out.String(), stderr.String())
	}
}

func TestDockerInspectRoutedBindings(t *testing.T) {
	service := dockerTestService(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v1.48/containers/id/json" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintln(w, `{"Config":{},"NetworkSettings":{"Ports":{
  "80/tcp":[{"HostIp":"0.0.0.0","HostPort":"8080"},{"HostIp":"::","HostPort":""}],
  "443/tcp":[{"HostIp":"::","HostPort":""}]
}}}`)
	})
	service.ContainerId = "id"
	if err := service.refresh(); err != nil {
		t.Fatal(err)
	}
	ports, err := service.mappedPorts()
	if err != nil {
		t.Fatal(err)
	}
	if !maps.Equal(ports, ServicePortMap{"80": "8080"}) {
		t.Errorf("mapped ports = %v, want only 80 mapped to 8080", ports)
	}
	summary, err := service.portSummary()
	if err != nil {
		t.Fatal(err)
	}
	if summary != "8080  (host) => 80/tcp (container)\n" {
		t.Errorf("unexpected port summary %q", summary)
	}
}

func TestDockerLookupAndStop(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.Method + " " + r.URL.Path {
		case "HEAD /_ping":
			w.Header().Set("API-Version", "1.48")
		case "GET /v1.48/containers/json":
			if r.URL.Query().Get("all") != "1" {
				t.Errorf("expected all containers: %s", r.URL.RawQuery)
			}
			fmt.Fprintln(w, `[{"Id":"other","Names":["/other"]},{"Id":"id","Names":["/node"]}]`)
		case "GET /v1.48/containers/id/json":
			fmt.Fprintln(w, `{"Name":"/node","State":{"Running":true},"Config":{"Image":"node:test"}}`)
		case "POST /v1.48/containers/id/stop":
			if r.URL.Query().Get("t") != "60" {
				t.Errorf("timeout = %s", r.URL.Query().Get("t"))
			}
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	t.Setenv("DOCKER_HOST", "tcp://"+srv.Listener.Addr().String())
	t.Setenv("DOCKER_TLS_VERIFY", "")
	t.Setenv("DOCKER_CERT_PATH", "")
	t.Setenv("DOCKER_API_VERSION", "")
	service, err := NewDockerServiceFromContainerName("node", slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	defer service.client.Close()
	if stopped, err := service.Stop(); err != nil || !stopped {
		t.Fatalf("stop = %v, %v", stopped, err)
	}
}

func TestDockerMappedPorts(t *testing.T) {
	service := DockerService{Ports: []string{
		"0.0.0.0:4001:3001/tcp", "[::]:4001:3001/tcp",
		"[::1]:4002:3002/udp", "4003:3003", "3004",
		"127.0.0.1:4005:3005/tcp", "[::1]:5005:3005/tcp",
	}}
	got, err := service.mappedPorts()
	if err != nil {
		t.Fatal(err)
	}
	want := ServicePortMap{"3001": "4001", "3002": "4002", "3003": "4003", "3004": "3004", "3005": "4005"}
	if !maps.Equal(got, want) {
		t.Fatalf("mapped ports = %v, want %v", got, want)
	}
	service.Ports = []string{"bad-port"}
	if _, err := service.mappedPorts(); err == nil {
		t.Fatal("invalid port accepted")
	}
}

func TestDockerPortSummary(t *testing.T) {
	service := DockerService{Ports: []string{
		"0.0.0.0:4001:3001/tcp", "[::]:4001:3001/tcp",
		"[::1]:4002:3001/udp", "127.0.0.1:4003:3001/tcp",
	}}
	got, err := service.portSummary()
	if err != nil {
		t.Fatal(err)
	}
	want := "4001  (host) => 3001/tcp (container)\n" +
		"4002  (host) => 3001/udp (container)\n" +
		"4003  (host) => 3001/tcp (container)\n"
	if got != want {
		t.Fatalf("port summary = %q, want %q", got, want)
	}
}
