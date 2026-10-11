package auth

import (
	"context"
	"errors"
	"os"

	"charm.land/huh/v2"
	"charm.land/lipgloss/v2"
	"golang.org/x/term"

	"github.com/AndreiD108/slack-cli/internal/failure"
)

func (t *terminal) Select(ctx context.Context, title, description string, options []string) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	out, ok := t.out.(*os.File)
	if !ok || !term.IsTerminal(int(out.Fd())) || os.Getenv("TERM") == "dumb" {
		return 0, failure.New(failure.Usage, "login selection requires an interactive terminal", "run slack-cli auth login in a regular terminal without redirecting stderr")
	}
	choices := make([]huh.Option[int], len(options))
	for i, option := range options {
		choices[i] = huh.NewOption(option, i)
	}
	keys := huh.NewDefaultKeyMap()
	keys.Select.Filter.SetEnabled(false)
	selected := 0
	form := huh.NewForm(huh.NewGroup(
		huh.NewSelect[int]().Title(title).Description(description).Options(choices...).Value(&selected),
	)).WithInput(t.in).WithOutput(t.out).WithKeyMap(keys).WithTheme(huh.ThemeFunc(func(dark bool) *huh.Styles {
		theme := huh.ThemeBase(dark)
		theme.Focused.Base = theme.Focused.Base.BorderLeft(false).PaddingLeft(0)
		theme.Focused.SelectedOption = theme.Focused.SelectedOption.Foreground(lipgloss.Color("6"))
		theme.Focused.SelectSelector = theme.Focused.SelectSelector.Foreground(lipgloss.Color("6"))
		return theme
	}))
	err := form.RunWithContext(ctx)
	if ctx.Err() != nil {
		return 0, ctx.Err()
	}
	if errors.Is(err, huh.ErrUserAborted) {
		return 0, context.Canceled
	}
	return selected, err
}
