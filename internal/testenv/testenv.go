// SPDX-License-Identifier: MPL-2.0

// Package testenv keeps the machines the agents test on (a PC or a VM over
// SSH, an Android device, a Docker container, anything a command reaches),
// the projects that may use each, and the line of the chats waiting for
// them: one chat at a time on each, cleaned in between. The design is in
// docs/TEST-ENVIRONMENTS.md.
package testenv

import (
	"bytes"
	"fmt"
	"io"
	"net"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"1loop/internal/sshmachine"
)

// The kinds of environment.
const (
	SSH     = "ssh"
	Android = "android"
	Docker  = "docker"
	Command = "command"
)

// Environment is a machine to test on, as Settings saves it. Its password
// and key passphrase are kept apart (Secrets).
type Environment struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Kind string `json:"kind"`

	// SSH.
	Host    string `json:"host,omitempty"`
	Port    int    `json:"port,omitempty"`
	User    string `json:"user,omitempty"`
	Auth    string `json:"auth,omitempty"`    // "password", "key" or "agent"
	KeyPath string `json:"keyPath,omitempty"` // a key file of the computer 1loop runs on
	HostKey string `json:"hostKey,omitempty"` // "type SHA256:…", once the user trusted it

	// Android: a network address (host:port) or a USB serial number.
	Serial string `json:"serial,omitempty"`

	// Docker: a container made from Image for each turn, or the one named
	// Container, which is already there.
	Image     string `json:"image,omitempty"`
	Container string `json:"container,omitempty"`
	Memory    string `json:"memory,omitempty"`  // as docker run --memory
	CPUs      string `json:"cpus,omitempty"`    // as docker run --cpus
	Options   string `json:"options,omitempty"` // more docker run options
	Slots     int    `json:"slots,omitempty"`   // containers at once

	// Command: the words before a program to run it there ("podman exec -i box").
	Command string `json:"command,omitempty"`

	Notes      string `json:"notes,omitempty"`  // what the agent should know
	Before     string `json:"before,omitempty"` // run on 1loop's computer before each turn
	After      string `json:"after,omitempty"`  // and after it
	Minutes    int    `json:"minutes,omitempty"`
	MaxMinutes int    `json:"maxMinutes,omitempty"`
	NoApproval bool   `json:"noApproval,omitempty"` // commands skip the chat's approval mode

	System string `json:"system,omitempty"` // what answered last: "Linux", "Windows"…
}

// Secrets are what an environment's sign-in needs.
type Secrets struct {
	Password   string `json:"password,omitempty"`
	Passphrase string `json:"passphrase,omitempty"`
}

const (
	defaultMinutes = 30
	defaultMax     = 120
	limitMinutes   = 24 * 60
	maxSlots       = 16
)

// KindInfo is a kind as the settings offer it.
type KindInfo struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	// Missing says what this computer lacks to use the kind, "" when ready.
	Missing string `json:"missing,omitempty"`
}

// minutes is how long a turn lasts when the agent does not say.
func (env Environment) minutes() int {
	if env.Minutes > 0 {
		return min(env.Minutes, env.maxMinutes())
	}
	return min(defaultMinutes, env.maxMinutes())
}

func (env Environment) maxMinutes() int {
	if env.MaxMinutes > 0 {
		return env.MaxMinutes
	}
	return max(defaultMax, env.Minutes)
}

// slots is how many chats can use it at once: one, but for containers made
// for each turn.
func (env Environment) slots() int {
	if env.Kind == Docker && env.Container == "" {
		return max(1, env.Slots)
	}
	return 1
}

// Address says where it is, for its owner's eyes only.
func (env Environment) Address() string {
	switch env.Kind {
	case SSH:
		address := env.User + "@" + env.Host
		if env.Port != 0 && env.Port != 22 {
			address += ":" + strconv.Itoa(env.Port)
		}
		return address
	case Android:
		return env.Serial
	case Docker:
		if env.Container != "" {
			return env.Container
		}
		return env.Image
	}
	return env.Command
}

func (env Environment) ssh() sshmachine.Settings {
	return sshmachine.Settings{ID: env.ID, Name: env.Name, Host: env.Host, Port: env.Port, User: env.User, Auth: env.Auth, KeyPath: env.KeyPath, Projects: "~"}
}

// serialForm is what adb takes after -s: no option, no space.
var serialForm = regexp.MustCompile(`^[A-Za-z0-9\[][A-Za-z0-9._:\[\]%-]*$`)

// dockerName is an image or a container: never an option.
var dockerName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/:@-]*$`)

// tidy trims what was typed and drops what the kind does not use.
func (env Environment) tidy() Environment {
	for _, field := range []*string{&env.Name, &env.Host, &env.User, &env.KeyPath, &env.Serial, &env.Image, &env.Container, &env.Memory, &env.CPUs, &env.Options, &env.Command, &env.Notes, &env.Before, &env.After} {
		*field = strings.TrimSpace(*field)
	}
	kept := Environment{ID: env.ID, Name: env.Name, Kind: env.Kind, Notes: env.Notes, Before: env.Before, After: env.After, Minutes: env.Minutes, MaxMinutes: env.MaxMinutes, NoApproval: env.NoApproval, System: env.System}
	switch env.Kind {
	case SSH:
		kept.Host, kept.Port, kept.User, kept.Auth, kept.HostKey = env.Host, env.Port, env.User, env.Auth, env.HostKey
		if env.Auth == "key" {
			kept.KeyPath = env.KeyPath
		}
	case Android:
		kept.Serial = env.Serial
	case Docker:
		if env.Container != "" {
			kept.Container = env.Container
		} else {
			kept.Image, kept.Memory, kept.CPUs, kept.Options, kept.Slots = env.Image, env.Memory, env.CPUs, env.Options, env.Slots
		}
	case Command:
		kept.Command = env.Command
	}
	return kept
}

// Check says what an environment still needs before it can be saved.
func (env Environment) Check() error {
	switch {
	case env.Name == "":
		return fmt.Errorf("Enter a name")
	case len([]rune(env.Name)) > 60 || strings.ContainsAny(env.Name, "\r\n\"“”"):
		return fmt.Errorf("Use a shorter name, on one line and without quotes")
	case env.Minutes < 0 || env.MaxMinutes < 0 || env.Minutes > limitMinutes || env.MaxMinutes > limitMinutes:
		return fmt.Errorf("A turn lasts from 1 minute to %d hours", limitMinutes/60)
	case env.MaxMinutes > 0 && env.Minutes > env.MaxMinutes:
		return fmt.Errorf("A turn's usual time cannot be more than its limit")
	case len(env.Notes) > 4000:
		return fmt.Errorf("Keep the notes under 4000 characters")
	}
	switch env.Kind {
	case SSH:
		return env.ssh().Check()
	case Android:
		if env.Serial == "" {
			return fmt.Errorf("Enter the device's address (host:port) or its serial number")
		}
		if !serialForm.MatchString(env.Serial) {
			return fmt.Errorf("Enter the address or the serial number alone, as adb devices lists it")
		}
	case Docker:
		if env.Image == "" && env.Container == "" {
			return fmt.Errorf("Enter an image, or the name of a container")
		}
		if !dockerName.MatchString(env.Image + env.Container) {
			return fmt.Errorf("Enter the image or the container's name alone")
		}
		if env.Slots < 0 || env.Slots > maxSlots {
			return fmt.Errorf("Choose from 1 to %d containers at once", maxSlots)
		}
		if _, err := splitWords(env.Options); err != nil {
			return fmt.Errorf("The Docker options: %w", err)
		}
	case Command:
		words, err := splitWords(env.Command)
		if err != nil {
			return fmt.Errorf("The command: %w", err)
		}
		if len(words) == 0 {
			return fmt.Errorf("Enter the command that runs a program there, such as podman exec -i box")
		}
	default:
		return fmt.Errorf("Choose the kind of environment")
	}
	return nil
}

// sameMachine tells whether two settings reach the same machine the same
// way: a change of anything else keeps the trusted host key and the secrets.
func (env Environment) sameMachine(other Environment) bool {
	return env.Kind == other.Kind && env.Host == other.Host && env.Port == other.Port
}

var ipAddress = regexp.MustCompile(`(?:\b(?:\d{1,3}\.){3}\d{1,3}|\[[0-9a-fA-F:.]*:[0-9a-fA-F:.%\w]*\])(?::\d+)?\b`)

// redactedWriter takes a device's address out of what adb itself says
// ("device '192.168.1.20:5555' not found"), which comes with the output of
// the command it runs.
type redactedWriter struct {
	io.Writer
	env Environment
}

func (writer redactedWriter) Write(data []byte) (int, error) {
	if !bytes.Contains(data, []byte(writer.env.Serial)) {
		return writer.Writer.Write(data)
	}
	if _, err := writer.Writer.Write(bytes.ReplaceAll(data, []byte(writer.env.Serial), []byte(writer.env.Name))); err != nil {
		return 0, err
	}
	return len(data), nil
}

// saying is where an environment's errors go on their way to the agent.
func (env Environment) saying(stderr io.Writer) io.Writer {
	if env.Kind != Android || env.Serial == "" {
		return stderr
	}
	return redactedWriter{stderr, env}
}

// redact takes out of an error what the model must not read: the address,
// the user and the secrets.
func (env Environment) redact(secrets Secrets, text string) string {
	if env.Host != "" && env.Port != 0 {
		text = strings.ReplaceAll(text, net.JoinHostPort(env.Host, strconv.Itoa(env.Port)), env.Name)
	}
	for _, secret := range []string{secrets.Password, secrets.Passphrase} {
		if len(secret) > 2 {
			text = strings.ReplaceAll(text, secret, "•••")
		}
	}
	for _, private := range []string{env.Host, env.Serial, env.KeyPath, env.Command} {
		if private != "" {
			text = strings.ReplaceAll(text, private, env.Name)
		}
	}
	if env.Kind == SSH { // the address its host name led to
		text = ipAddress.ReplaceAllLiteralString(text, env.Name)
	}
	if env.User != "" {
		text = regexp.MustCompile(`\b`+regexp.QuoteMeta(env.User)+`\b`).ReplaceAllLiteralString(text, "the user")
	}
	return text
}

// splitWords cuts a command line as a shell does, quotes included, without
// anything else a shell does.
func splitWords(line string) ([]string, error) {
	var words []string
	var word strings.Builder
	inWord := false
	quote := rune(0)
	runes := []rune(line)
	for i := 0; i < len(runes); i++ {
		r := runes[i]
		switch {
		case quote != 0:
			if r == quote {
				quote = 0
			} else if r == '\\' && quote == '"' && i+1 < len(runes) && (runes[i+1] == '"' || runes[i+1] == '\\') {
				i++
				word.WriteRune(runes[i])
			} else {
				word.WriteRune(r)
			}
		case r == '\'' || r == '"':
			quote, inWord = r, true
		case r == ' ' || r == '\t' || r == '\n' || r == '\r':
			if inWord {
				words = append(words, word.String())
				word.Reset()
				inWord = false
			}
		default:
			word.WriteRune(r)
			inWord = true
		}
	}
	if quote != 0 {
		return nil, fmt.Errorf("a quote is not closed")
	}
	if inWord {
		words = append(words, word.String())
	}
	return words, nil
}

// quote is a word for a POSIX shell, as it is when nothing needs quoting.
func quote(word string) string {
	if word != "" && !strings.ContainsFunc(word, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || slices.Contains([]rune("/._-+=:,@%"), r))
	}) {
		return word
	}
	return "'" + strings.ReplaceAll(word, "'", `'\''`) + "'"
}
