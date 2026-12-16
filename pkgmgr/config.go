// Copyright 2024 Blink Labs Software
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
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
)

var checkDockerConnectivity = CheckDockerConnectivity

// NoDockerEnvVar disables Docker support entirely when set to any
// non-empty value: the daemon connectivity check is skipped and the
// "docker" package tag is never added, hiding Docker-tagged packages
// regardless of whether a Docker daemon is actually reachable.
const NoDockerEnvVar = "NO_DOCKER"

type Config struct {
	BinDir              string
	CacheDir            string
	ConfigDir           string
	ContextDir          string
	DataDir             string
	Logger              *slog.Logger
	Template            *Template
	RequiredPackageTags []string
	// RegistryUrl and RegistryDir are a single-repository fallback, used
	// only when Repositories is empty (e.g. NewDefaultConfig's result,
	// which always populates Repositories, never falls through to these).
	// To point a Config built from NewDefaultConfig at just one directory
	// or URL instead of the built-in repository list, set Repositories to
	// nil in addition to RegistryDir/RegistryUrl.
	RegistryUrl string
	RegistryDir string
	// Repositories are ordered from highest to lowest priority. A package
	// name found in an earlier repository hides packages with the same name
	// in later repositories, which allows a repository to overlay the
	// default package set.
	Repositories []Repository
}

// Repository identifies a package repository. Set exactly one of URL or Dir.
// Repositories are searched in declaration order.
type Repository struct {
	URL string
	Dir string
	// SubDir restricts the repository scan to a subdirectory, relative to
	// Dir or the root of the fetched URL archive. Leave empty to scan the
	// whole repository. Required for a repository that keeps non-package
	// YAML files (e.g. lint config) alongside its packages/ directory.
	SubDir string
}

func NewDefaultConfig() (Config, error) {
	userHomeDir, err := os.UserHomeDir()
	if err != nil {
		return Config{}, fmt.Errorf(
			"could not determine user home directory: %w",
			err,
		)
	}
	userBinDir := userHomeDir + "/.local/bin"
	userDataDir := userHomeDir + "/.local/share"
	userCacheDir, err := os.UserCacheDir()
	if err != nil {
		return Config{}, fmt.Errorf(
			"could not determine user cache directory: %w",
			err,
		)
	}
	userConfigDir, err := os.UserConfigDir()
	if err != nil {
		return Config{}, fmt.Errorf(
			"could not determine user config directory: %w",
			err,
		)
	}
	requiredPackageTags := []string{
		runtime.GOOS,
		runtime.GOARCH,
	}
	if os.Getenv(NoDockerEnvVar) == "" {
		if checkDockerConnectivity() == nil {
			requiredPackageTags = append(requiredPackageTags, "docker")
		}
	}
	ret := Config{
		BinDir: userBinDir,
		CacheDir: filepath.Join(
			userCacheDir,
			"cardano-up",
		),
		ConfigDir: filepath.Join(
			userConfigDir,
			"cardano-up",
		),
		DataDir: filepath.Join(
			userDataDir,
			"cardano-up",
		),
		Logger:              slog.Default(),
		RequiredPackageTags: requiredPackageTags,
		// cardano-up hosts its own package first, so new releases take effect
		// without waiting on a sync to cardano-up-packages, which remains the
		// registry for every other package.
		Repositories: []Repository{
			{
				URL:    "https://github.com/blinklabs-io/cardano-up/archive/refs/heads/main.zip",
				SubDir: "packages",
			},
			{
				URL: "https://github.com/blinklabs-io/cardano-up-packages/archive/refs/heads/main.zip",
			},
		},
	}
	return ret, nil
}
