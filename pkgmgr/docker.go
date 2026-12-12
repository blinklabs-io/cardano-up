// Copyright 2025 Blink Labs Software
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
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/docker/go-connections/nat"
	"github.com/moby/moby/api/pkg/stdcopy"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/network"
	dockerclient "github.com/moby/moby/client"
)

const (
	dockerInstallError = `could not contact Docker daemon

Docker is required to be already installed and running. Please refer to the following pages for more information
about how to install Docker.

 * https://docs.docker.com/get-docker/
 * https://docs.docker.com/engine/install/

If Docker is already installed but the socket is not in a standard location, you can use the DOCKER_HOST environment
variable to point to it.
`
)

type DockerService struct {
	client        *dockerclient.Client
	logger        *slog.Logger
	ContainerId   string
	ContainerName string
	Image         string
	Env           map[string]string
	Command       []string
	Args          []string
	Binds         []string
	Ports         []string
}

func NewDockerServiceFromContainerName(
	containerName string,
	logger *slog.Logger,
) (*DockerService, error) {
	ret := &DockerService{
		logger: logger,
	}
	client, err := ret.getClient()
	if err != nil {
		return nil, err
	}
	tmpContainers, err := client.ContainerList(
		context.Background(),
		dockerclient.ContainerListOptions{
			All: true,
		},
	)
	if err != nil {
		return nil, err
	}
	for _, tmpContainer := range tmpContainers.Items {
		for _, tmpContainerName := range tmpContainer.Names {
			tmpContainerName = strings.TrimPrefix(tmpContainerName, `/`)
			if tmpContainerName == containerName {
				ret.ContainerId = tmpContainer.ID
				if err := ret.refresh(); err != nil {
					return nil, err
				}
				return ret, nil
			}
		}
	}
	return nil, ErrContainerNotExists
}

func (d *DockerService) Running() (bool, error) {
	container, err := d.inspect()
	if err != nil {
		return false, err
	}
	if container.State == nil {
		return false, errors.New("docker inspect returned no container state")
	}
	return container.State.Running, nil
}

// Start reports whether it sent a start request. The SDK treats an
// already-started response during a concurrent start as success.
func (d *DockerService) Start() (bool, error) {
	running, err := d.Running()
	if err != nil {
		return false, err
	}
	if running {
		return false, nil
	}
	client, err := d.getClient()
	if err != nil {
		return false, err
	}
	d.logger.Debug("starting container " + d.ContainerName)
	if _, err := client.ContainerStart(
		context.Background(),
		d.ContainerId,
		dockerclient.ContainerStartOptions{},
	); err != nil {
		return false, err
	}
	return true, nil
}

// Stop reports whether it sent a stop request. A concurrent stop can
// complete after the state check and before the request reaches Docker.
func (d *DockerService) Stop() (bool, error) {
	running, err := d.Running()
	if err != nil {
		return false, err
	}
	if !running {
		return false, nil
	}
	client, err := d.getClient()
	if err != nil {
		return false, err
	}
	d.logger.Debug("stopping container " + d.ContainerName)
	stopTimeout := 60
	if _, err := client.ContainerStop(
		context.Background(),
		d.ContainerId,
		dockerclient.ContainerStopOptions{
			Timeout: &stopTimeout,
		},
	); err != nil {
		return false, err
	}
	return true, nil
}

func parseDockerPorts(specs []string) ([]nat.PortMapping, error) {
	var bindings []nat.PortMapping
	for _, spec := range specs {
		mappings, err := nat.ParsePortSpec(spec)
		if err != nil {
			return nil, err
		}
		bindings = append(bindings, mappings...)
	}
	return bindings, nil
}

// Docker accepts ranges and multiple bindings for one container port.
// Keep the existing CLI syntax and convert each binding to the SDK types.
func dockerPorts(specs []string) (network.PortSet, network.PortMap, error) {
	exposed := make(network.PortSet)
	bindings := make(network.PortMap)
	mappings, err := parseDockerPorts(specs)
	if err != nil {
		return nil, nil, err
	}
	for _, m := range mappings {
		port, err := network.ParsePort(string(m.Port))
		if err != nil {
			return nil, nil, err
		}
		binding := network.PortBinding{HostPort: m.Binding.HostPort}
		if m.Binding.HostIP != "" {
			binding.HostIP, err = netip.ParseAddr(m.Binding.HostIP)
			if err != nil {
				return nil, nil, err
			}
		}
		exposed[port] = struct{}{}
		bindings[port] = append(bindings[port], binding)
	}
	return exposed, bindings, nil
}

func (d *DockerService) Create() error {
	client, err := d.getClient()
	if err != nil {
		return err
	}
	if err := d.pullImage(); err != nil {
		return err
	}
	// Convert env
	tmpEnv := []string{}
	for k, v := range d.Env {
		tmpEnv = append(
			tmpEnv,
			fmt.Sprintf("%s=%s", k, v),
		)
	}
	sort.Strings(tmpEnv)
	exposePorts, tmpPorts, err := dockerPorts(d.Ports)
	if err != nil {
		return err
	}

	// Set the desired user ID and group ID
	userID := os.Getuid()
	groupID := os.Getgid()
	userAndGroup := fmt.Sprintf("%d:%d", userID, groupID)
	// Create container
	d.logger.Debug("creating container " + d.ContainerName)
	resp, err := client.ContainerCreate(
		context.Background(),
		dockerclient.ContainerCreateOptions{
			Name: d.ContainerName,
			Config: &container.Config{
				Hostname:     d.ContainerName,
				Image:        d.Image,
				Entrypoint:   d.Command,
				Cmd:          d.Args,
				Env:          tmpEnv[:],
				User:         userAndGroup,
				ExposedPorts: exposePorts,
			},
			HostConfig: &container.HostConfig{
				RestartPolicy: container.RestartPolicy{
					Name: container.RestartPolicyUnlessStopped,
				},
				Binds:        d.Binds[:],
				PortBindings: tmpPorts,
			},
		},
	)
	if err != nil {
		return err
	}
	d.ContainerId = resp.ID
	for _, warning := range resp.Warnings {
		d.logger.Warn(warning)
	}
	return nil
}

func (d *DockerService) Remove() error {
	running, err := d.Running()
	if err != nil {
		return err
	}
	if running {
		return errors.New("can't remove a running container")
	}
	client, err := d.getClient()
	if err != nil {
		return err
	}
	d.logger.Debug("removing container " + d.ContainerName)
	if _, err := client.ContainerRemove(
		context.Background(),
		d.ContainerId,
		dockerclient.ContainerRemoveOptions{},
	); err != nil {
		return err
	}
	return nil
}

func (d *DockerService) Logs(
	follow bool,
	tail string,
	stdoutWriter io.Writer,
	stderrWriter io.Writer,
) error {
	client, err := d.getClient()
	if err != nil {
		return err
	}
	logsOut, err := client.ContainerLogs(
		context.Background(),
		d.ContainerName,
		dockerclient.ContainerLogsOptions{
			Follow:     follow,
			Tail:       tail,
			ShowStdout: true,
			ShowStderr: true,
		},
	)
	if err != nil {
		return err
	}
	defer logsOut.Close()
	if _, err := stdcopy.StdCopy(stdoutWriter, stderrWriter, logsOut); err != nil {
		if !errors.Is(err, io.EOF) {
			return err
		}
	}
	return nil
}

func (d *DockerService) pullImage() error {
	client, err := d.getClient()
	if err != nil {
		return err
	}
	out, err := client.ImagePull(
		context.Background(),
		d.Image,
		dockerclient.ImagePullOptions{},
	)
	if err != nil {
		return err
	}
	for msg, err := range out.JSONMessages(context.Background()) {
		if err != nil {
			return err
		}
		if msg.Error != nil {
			return msg.Error
		}
		if msg.Progress != nil && (msg.Progress.Current != 0 || msg.Progress.Total != 0) {
			continue
		}
		if msg.ID == "" {
			d.logger.Info(msg.Status)
		} else {
			d.logger.Info(msg.ID + ": " + msg.Status)
		}
	}
	return nil
}

func (d *DockerService) inspect() (container.InspectResponse, error) {
	client, err := d.getClient()
	if err != nil {
		return container.InspectResponse{}, err
	}
	containerResponse, err := client.ContainerInspect(
		context.Background(),
		d.ContainerId,
		dockerclient.ContainerInspectOptions{},
	)
	if err != nil {
		return container.InspectResponse{}, err
	}
	return containerResponse.Container, nil
}

func (d *DockerService) refresh() error {
	container, err := d.inspect()
	if err != nil {
		return err
	}
	if container.Config == nil {
		return errors.New("docker inspect returned no container config")
	}
	d.ContainerName = strings.TrimPrefix(container.Name, `/`)
	d.Image = container.Config.Image
	d.Env = make(map[string]string)
	for _, tmpEnv := range container.Config.Env {
		if key, value, ok := strings.Cut(tmpEnv, "="); ok {
			d.Env[key] = value
		}
	}
	d.Command = container.Config.Entrypoint[:]
	d.Args = container.Config.Cmd[:]
	tmpBinds := []string{}
	for _, mount := range container.Mounts {
		if mount.Type != "bind" {
			continue
		}
		tmpRoRwFlag := "ro"
		if mount.RW {
			tmpRoRwFlag = "rw"
		}
		tmpBind := fmt.Sprintf(
			"%s:%s:%s",
			mount.Source,
			mount.Destination,
			tmpRoRwFlag,
		)
		tmpBinds = append(tmpBinds, tmpBind)
	}
	d.Binds = tmpBinds[:]
	d.Ports = nil
	if container.NetworkSettings != nil {
		for port, bindings := range container.NetworkSettings.Ports {
			for _, binding := range bindings {
				// Routed bindings have no host port. Treating them as
				// shorthand specs would invent a mapping to the container port.
				if binding.HostPort == "" {
					continue
				}
				ip := ""
				if binding.HostIP.IsValid() {
					ip = binding.HostIP.String()
					if binding.HostIP.Is6() {
						ip = "[" + ip + "]"
					}
				}
				d.Ports = append(d.Ports, formatPortSpec(
					ip, binding.HostPort, port.Port(), string(port.Proto()),
				))
			}
		}
		sort.Strings(d.Ports)
	}
	return nil
}

// The template registry has one host port per numeric container port.
// Use the first binding in the sorted inspection results for dual-stack ports.
func (d *DockerService) mappedPorts() (ServicePortMap, error) {
	mappings, err := parseDockerPorts(d.Ports)
	if err != nil {
		return nil, err
	}
	ports := make(ServicePortMap)
	for _, m := range mappings {
		port := m.Port.Port()
		if _, exists := ports[port]; !exists {
			ports[port] = mappedHostPort(m)
		}
	}
	return ports, nil
}

func mappedHostPort(m nat.PortMapping) string {
	if m.Binding.HostPort == "" {
		return m.Port.Port()
	}
	return m.Binding.HostPort
}

// Status retains each protocol and distinct host port. Dual-stack bindings
// with the same displayed endpoints need only one line.
func (d *DockerService) portSummary() (string, error) {
	mappings, err := parseDockerPorts(d.Ports)
	if err != nil {
		return "", err
	}
	lines := make([]string, 0, len(mappings))
	for _, m := range mappings {
		lines = append(lines, fmt.Sprintf("%-5s (host) => %-5s (container)\n", mappedHostPort(m), m.Port))
	}
	sort.Strings(lines)
	return strings.Join(slices.Compact(lines), ""), nil
}

func (d *DockerService) getClient() (*dockerclient.Client, error) {
	if d.client == nil {
		tmpClient, err := NewDockerClient()
		if err != nil {
			return nil, err
		}
		d.client = tmpClient
	}
	return d.client, nil
}

func NewDockerClient() (*dockerclient.Client, error) {
	clientOpts := []dockerclient.Opt{dockerclient.FromEnv}
	// Determine Docker socket path if env override isn't set
	if _, ok := os.LookupEnv("DOCKER_HOST"); !ok {
		// Determine fallback path for socket on Docker Desktop for Mac
		userHomeDir, err := os.UserHomeDir()
		if err != nil {
			return nil, err
		}
		fallbackSocketPath := filepath.Join(
			userHomeDir,
			".docker",
			"run",
			"docker.sock",
		)
		defaultPath := strings.TrimPrefix(dockerclient.DefaultDockerHost, "unix://")
		if _, err := os.Stat(defaultPath); os.IsNotExist(err) {
			if _, err := os.Stat(fallbackSocketPath); err == nil {
				clientOpts = append(clientOpts, dockerclient.WithHost("unix://"+fallbackSocketPath))
			}
		}
	}
	return dockerclient.New(clientOpts...)
}

func CheckDockerConnectivity() error {
	client, err := NewDockerClient()
	if err != nil {
		return errors.New(dockerInstallError) //nolint:staticcheck
	}
	defer client.Close()
	if _, err := client.Ping(context.Background(), dockerclient.PingOptions{}); err != nil {
		return errors.New(dockerInstallError) //nolint:staticcheck
	}
	return nil
}

func RemoveDockerImage(imageName string) error {
	client, err := NewDockerClient()
	if err != nil {
		return err
	}
	defer client.Close()
	_, err = client.ImageRemove(
		context.Background(),
		imageName,
		dockerclient.ImageRemoveOptions{},
	)
	if err != nil {
		return err
	}
	return nil
}
