package auth

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"strings"
)

// Machine identity sources. The source is recorded in the envelope, so a
// registry always reopens with the identity it was sealed with.
const (
	sourceLinuxMachineID = "linux-machine-id"
	sourceLinuxDBus      = "linux-dbus-machine-id"
	sourceMacOSUUID      = "macos-ioplatformuuid"
)

// MachineID binds the registry key to this machine.
type MachineID struct {
	Source string
	Value  string
}

// MachineResolver finds a machine identity: preferred picks the source for a
// new registry, pinned reopens an existing one.
type MachineResolver interface {
	Preferred(ctx context.Context) (MachineID, error)
	Pinned(ctx context.Context, source string) (MachineID, error)
}

// SystemMachine reads the identity of the running OS.
type SystemMachine struct{}

var linuxFiles = map[string]string{
	sourceLinuxMachineID: "/etc/machine-id",
	sourceLinuxDBus:      "/var/lib/dbus/machine-id",
}

// Preferred returns the first available identity for this platform.
func (SystemMachine) Preferred(ctx context.Context) (MachineID, error) {
	switch runtime.GOOS {
	case "linux":
		var errs []error
		for _, source := range []string{sourceLinuxMachineID, sourceLinuxDBus} {
			id, err := readMachineFile(source)
			if err == nil {
				return id, nil
			}
			errs = append(errs, err)
		}
		return MachineID{}, errors.Join(errs...)
	case "darwin":
		return macOSUUID(ctx)
	}
	return MachineID{}, fmt.Errorf("no machine identity source on %s", runtime.GOOS)
}

// Pinned returns the identity from one named source.
func (SystemMachine) Pinned(ctx context.Context, source string) (MachineID, error) {
	if source == sourceMacOSUUID {
		return macOSUUID(ctx)
	}
	if _, ok := linuxFiles[source]; ok {
		return readMachineFile(source)
	}
	return MachineID{}, fmt.Errorf("unknown machine identity source %q", source)
}

func readMachineFile(source string) (MachineID, error) {
	raw, err := os.ReadFile(linuxFiles[source])
	if err != nil {
		return MachineID{}, err
	}
	value := strings.TrimSpace(string(raw))
	if value == "" {
		return MachineID{}, fmt.Errorf("%s is empty", linuxFiles[source])
	}
	return MachineID{Source: source, Value: value}, nil
}

var ioPlatformUUID = regexp.MustCompile(`"IOPlatformUUID"\s*=\s*"([^"]+)"`)

func macOSUUID(ctx context.Context) (MachineID, error) {
	var out bytes.Buffer
	cmd := exec.CommandContext(ctx, "/usr/sbin/ioreg", "-rd1", "-c", "IOPlatformExpertDevice")
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		return MachineID{}, fmt.Errorf("ioreg: %w", err)
	}
	m := ioPlatformUUID.FindSubmatch(out.Bytes())
	if m == nil {
		return MachineID{}, errors.New("ioreg printed no IOPlatformUUID")
	}
	return MachineID{Source: sourceMacOSUUID, Value: string(m[1])}, nil
}
