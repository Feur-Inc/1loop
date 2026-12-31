// SPDX-License-Identifier: MPL-2.0

package testenv

import (
	"context"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// dockerLink is a container: one made from an image for the turn and
// removed after it, or one that is already there, shared in turns.
type dockerLink struct {
	posixLink
	env  Environment
	name string // the container commands run in, once there is one
}

// containerLife is how long a turn's container lives if 1loop never comes
// back to remove it.
const containerLife = "86400"

func newDockerLink(env Environment) *dockerLink {
	docker := &dockerLink{env: env, name: env.Container}
	docker.exec = func(ctx context.Context, words []string, stdin io.Reader, stdout, stderr io.Writer) (func() (int, error), error) {
		return startLocal(ctx, append([]string{"docker", "exec", "-i", docker.name}, words...), stdin, stdout, stderr)
	}
	return docker
}

func (docker *dockerLink) fresh() bool { return docker.env.Container == "" }

func (docker *dockerLink) connect(ctx context.Context) (string, error) {
	if out, _, err := outputOf(ctx, "", "docker", "version", "--format", "{{.Server.Os}}"); err != nil {
		return "", failure("Docker does not answer", out, err)
	}
	if !docker.fresh() {
		return docker.posixLink.connect(ctx)
	}
	return "Linux", nil
}

func (docker *dockerLink) lock(ctx context.Context, me, stale string) (string, error) {
	if docker.fresh() {
		return "", nil // the turn's own container: nobody else's
	}
	return docker.posixLink.lock(ctx, me, stale)
}

func (docker *dockerLink) beat(ctx context.Context, me string, count int) (bool, error) {
	if !docker.fresh() {
		return docker.posixLink.beat(ctx, me, count)
	}
	out, _, err := outputOf(ctx, "", "docker", "inspect", "--format", "{{.State.Running}}", docker.name)
	if err != nil && !strings.Contains(strings.ToLower(out), "no such") {
		return false, failure("Docker does not answer", out, err)
	}
	return out == "true", nil
}

func (docker *dockerLink) unlock(ctx context.Context, me string) error {
	if docker.fresh() {
		return nil
	}
	return docker.posixLink.unlock(ctx, me)
}

// prepare makes the turn's container, unless it is there already: 1loop
// closed during the turn.
func (docker *dockerLink) prepare(ctx context.Context, turn string) ([]string, error) {
	if !docker.fresh() {
		return docker.posixLink.prepare(ctx, turn)
	}
	docker.name = turn
	if running, _, _ := outputOf(ctx, "", "docker", "inspect", "--format", "{{.State.Running}}", turn); running != "true" {
		_, _, _ = outputOf(ctx, "", "docker", "rm", "-f", turn)
		argv := []string{"docker", "run", "-d", "--rm", "--init", "--name", turn, "--label", "1loop.test-environment=" + docker.env.ID}
		if docker.env.Memory != "" {
			argv = append(argv, "--memory", docker.env.Memory)
		}
		if docker.env.CPUs != "" {
			argv = append(argv, "--cpus", docker.env.CPUs)
		}
		options, err := splitWords(docker.env.Options)
		if err != nil {
			return nil, err
		}
		argv = append(append(argv, options...), "--entrypoint", "sleep", docker.env.Image, containerLife)
		if out, _, err := outputOf(ctx, "", argv...); err != nil {
			return nil, failure("The container could not be started", out, err)
		}
	}
	if _, err := docker.posixLink.connect(ctx); err != nil {
		return nil, err
	}
	return docker.posixLink.prepare(ctx, turn)
}

func (docker *dockerLink) put(ctx context.Context, local, remote string) error {
	info, err := os.Stat(local)
	if err != nil {
		return err
	}
	folder := path.Dir(remote)
	if info.IsDir() {
		folder, local = remote, local+string(filepath.Separator)+"."
	}
	if out, err := docker.script(ctx, "mkdir -p "+quote(folder)+"\n"); err != nil {
		return failure(folder+" could not be made", out, err)
	}
	if out, _, err := outputOf(ctx, "", "docker", "cp", local, docker.name+":"+remote); err != nil {
		return failure(remote+" could not be written", out, err)
	}
	return nil
}

func (docker *dockerLink) get(ctx context.Context, remote, local string) error {
	if out, _, err := outputOf(ctx, "", "docker", "cp", docker.name+":"+remote, local); err != nil {
		return failure(remote+" could not be read", out, err)
	}
	return nil
}

func (docker *dockerLink) clean(ctx context.Context, turn string, before []string) error {
	if !docker.fresh() {
		return docker.posixLink.clean(ctx, turn, before)
	}
	out, _, err := outputOf(ctx, "", "docker", "rm", "-f", "-v", turn)
	if err != nil && !strings.Contains(strings.ToLower(out), "no such container") && !strings.Contains(out, "already in progress") {
		return fmt.Errorf("its container could not be removed: %s", out)
	}
	return nil
}
