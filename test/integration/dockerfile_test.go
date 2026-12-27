//go:build integration

package integration

import (
	"runtime"

	"github.com/testcontainers/testcontainers-go"
)

// dockerfile builds the image of the project. Testcontainers uses the classic
// builder, which does not set BUILDPLATFORM.
func dockerfile() testcontainers.FromDockerfile {
	platform := "linux/" + runtime.GOARCH
	return testcontainers.FromDockerfile{Context: "../..", Dockerfile: "Dockerfile", BuildArgs: map[string]*string{"BUILDPLATFORM": &platform}}
}
