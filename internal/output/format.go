package output

import (
	"fmt"

	"github.com/spf13/pflag"
)

// Format selects how a finite command renders its result.
type Format string

// Formats. JSON is the default and the only one every command supports.
const (
	FormatJSON  Format = "json"
	FormatProse Format = "prose"
)

// FormatFlag is the global flag name.
const FormatFlag = "format"

// ProseAnnotation marks a command that implements --format prose.
const ProseAnnotation = "slack-cli/prose"

// RegisterFormatFlag adds --format to flags, bound to f, defaulting to json.
func RegisterFormatFlag(flags *pflag.FlagSet, f *Format) {
	*f = FormatJSON
	flags.Var(f, FormatFlag, "output format: json, or prose on commands whose help says they support it")
}

func (f *Format) String() string { return string(*f) }

// Set implements pflag.Value.
func (f *Format) Set(v string) error {
	switch Format(v) {
	case FormatJSON, FormatProse:
		*f = Format(v)
		return nil
	}
	return fmt.Errorf("must be json or prose, got %q", v)
}

// Type implements pflag.Value.
func (f *Format) Type() string { return "json|prose" }
