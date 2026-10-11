package cli

import (
	"bytes"
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/cli/command"
)

// denyAllDependencies fills every Dependencies field with a function that
// fails the test when called.
func denyAllDependencies(t *testing.T) Dependencies {
	t.Helper()
	var deps Dependencies
	v := reflect.ValueOf(&deps).Elem()
	for i := range v.NumField() {
		field := v.Type().Field(i)
		require.Equal(t, reflect.Func, field.Type.Kind(),
			"Dependencies.%s must be a function so help and tree construction cannot trigger it", field.Name)
		fnType := field.Type
		v.Field(i).Set(reflect.MakeFunc(fnType, func([]reflect.Value) []reflect.Value {
			t.Errorf("dependency %s called", field.Name)
			out := make([]reflect.Value, fnType.NumOut())
			for j := range out {
				out[j] = reflect.Zero(fnType.Out(j))
				if fnType.Out(j) == reflect.TypeFor[error]() {
					out[j] = reflect.ValueOf(errors.New("denied")).Convert(fnType.Out(j))
				}
			}
			return out
		}))
	}
	return deps
}

// allCommandPaths returns the argument path of every command, hidden included.
func allCommandPaths(t *testing.T) [][]string {
	t.Helper()
	root := NewRoot(Options{Deps: denyAllDependencies(t)})
	var paths [][]string
	var walk func(cmd *cobra.Command, path []string)
	walk = func(cmd *cobra.Command, path []string) {
		paths = append(paths, path)
		for _, child := range cmd.Commands() {
			walk(child, append(append([]string{}, path...), child.Name()))
		}
	}
	walk(root, nil)
	return paths
}

func TestHelpIsInertPlainText(t *testing.T) {
	for _, path := range allCommandPaths(t) {
		for _, flag := range []string{"--help", "-h"} {
			args := append(append([]string{}, path...), flag)
			t.Run(strings.Join(args, " "), func(t *testing.T) {
				var stdout, stderr bytes.Buffer
				code := Execute(context.Background(), Options{
					Args: args, Stdout: &stdout, Stderr: &stderr, Deps: denyAllDependencies(t),
				})
				assert.Equal(t, 0, code)
				assert.Empty(t, stderr.String())
				assert.Contains(t, stdout.String(), "Usage:")
				assert.NotContains(t, stdout.String(), "\x1b", "help must carry no terminal escapes")
				assert.False(t, strings.HasPrefix(stdout.String(), "{"), "help is not a JSON document")
			})
		}
	}
}

func TestHelpSubcommandIsInert(t *testing.T) {
	for _, path := range allCommandPaths(t) {
		args := append([]string{"help"}, path...)
		var stdout, stderr bytes.Buffer
		code := Execute(context.Background(), Options{
			Args: args, Stdout: &stdout, Stderr: &stderr, Deps: denyAllDependencies(t),
		})
		assert.Equal(t, 0, code, args)
		assert.Empty(t, stderr.String(), args)
		assert.Contains(t, stdout.String(), "Usage:", args)
	}
}

// fullReads are the commands whose records have a full form.
var fullReads = []string{"slack-cli messages list", "slack-cli messages history", "slack-cli messages get", "slack-cli messages around", "slack-cli threads replies"}

func TestEveryRunnableCommandDeclaresOutputMode(t *testing.T) {
	root := NewRoot(Options{Deps: denyAllDependencies(t)})
	modes := map[string]bool{command.ModeFinite: true, command.ModeStream: true, command.ModeService: true, command.ModeHuman: true}
	var walk func(cmd *cobra.Command)
	walk = func(cmd *cobra.Command) {
		if !cmd.HasSubCommands() && cmd.Name() != "help" {
			mode := cmd.Annotations[command.OutputAnnotation]
			assert.True(t, modes[mode],
				"%s: declare its mode with command.Finite, Stream, Service, or Human", cmd.CommandPath())
			if mode == command.ModeHuman {
				assert.Equal(t, "auth", cmd.Parent().Name(), "%s: human text is for the auth group only", cmd.CommandPath())
			}
		}
		if command.IsMutation(cmd) {
			assert.NotNil(t, cmd.Flags().Lookup(command.ConsentFlag), cmd.CommandPath())
		} else {
			assert.Nil(t, cmd.Flags().Lookup(command.ConsentFlag),
				"%s: only command.RequireConsent may register --consent-code", cmd.CommandPath())
		}
		if command.AcceptsFull(cmd) {
			assert.Contains(t, fullReads, cmd.CommandPath(), "%s: --full is for reads with a compact and a full record", cmd.CommandPath())
			assert.NotNil(t, cmd.Flags().Lookup(command.FullFlag), cmd.CommandPath())
		} else {
			assert.Nil(t, cmd.Flags().Lookup(command.FullFlag),
				"%s: only command.AcceptFull may register --full", cmd.CommandPath())
		}
		for _, child := range cmd.Commands() {
			walk(child)
		}
	}
	walk(root)
}
